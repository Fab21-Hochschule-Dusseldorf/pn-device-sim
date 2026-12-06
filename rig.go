package main

// The configuration (a rig: a network interface and the stations on it) and the running rig,
// started anew whenever its configuration changes.

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/otfabric/go-profinet/controller"
	"github.com/otfabric/go-profinet/dcp"
	"github.com/otfabric/go-profinet/device"
	"github.com/otfabric/go-profinet/ethernet"
	"github.com/otfabric/go-profinet/l2"
	"github.com/otfabric/go-profinet/l2/osport"
	"github.com/otfabric/go-profinet/netstack"
	"github.com/otfabric/go-profinet/pnio"
	"github.com/otfabric/go-profinet/vnet"
)

// Demo is the interface name of a virtual network with a PLC of the tool's own, which drives the
// outputs (a running light on bits, waves on 16-bit values): to try a configuration without a PLC.
const Demo = "demo"

// StationConfig is a station: its name (the PLC's "device name"), its address on a real
// interface ("ip": empty, the interface's own; "dcp", none until the PLC sets one; or an address
// "192.168.0.50/24") with a MAC address of its own (made from its name when "mac" is empty), the
// GSDML file describing it
// (relative to the configuration file), its head module (empty: the file's first), the modules
// by slot number, by their catalog names (modules the file fixes in a slot are plugged without),
// the port submodules by subslot number, by their IDs ("" leaves a subslot empty; not named: the
// file's choice), and channel scalings of its own.
type StationConfig struct {
	Name       string            `json:"name"`
	IP         string            `json:"ip,omitempty"`
	MAC        string            `json:"mac,omitempty"`
	GSDML      string            `json:"gsdml"`
	DAP        string            `json:"dap,omitempty"`
	Slots      map[string]string `json:"slots"`
	Ports      map[string]string `json:"ports,omitempty"`
	Submodules map[string]string `json:"submodules,omitempty"` // "slot.subslot": GSDML SubmoduleItem ID
	// Channels overrides channels' scaling, by channel ID ("3.1.in.0"): for a file whose analog
	// values do not follow the 27648 convention, or a range its parameters do not tell.
	Channels map[string]Scale `json:"channels,omitempty"`
	// FullScale is the raw value at the end of a module's nominal range, by slot ("3": 30000),
	// for a module whose analog values do not follow the 27648 convention: its analog channels
	// scale on it (-it..it around zero). A channel's own scaling wins.
	FullScale map[string]float64 `json:"fullScale,omitempty"`

	key string // the station's key in the page and the API: its name, or unnamed-N without one
	idx int    // its place in the rig
}

// keyOf is the key of the i-th station sc of a rig: its name, or unnamed-N for a station without
// one (a new device, which a PLC or an engineering tool names by DCP).
func keyOf(sc StationConfig, i int) string {
	if sc.Name != "" {
		return sc.Name
	}
	return fmt.Sprintf("unnamed-%d", i+1)
}

// Config is a rig: the network interface the stations are on, and the stations.
type Config struct {
	Interface   string             `json:"interface"`
	Stations    []StationConfig    `json:"stations"`
	IOLinkPorts []IOLinkPortConfig `json:"ioLinkPorts,omitempty"`
}

// version counts the changes of the running rig's state, for the page and the event stream.
var version atomic.Uint64

func changed() { version.Add(1) }

type rig struct {
	mu       sync.Mutex
	cfg      Config
	path     atomic.Pointer[string] // the configuration's file: Save writes it, GSDML paths are relative to its folder
	stations []*station
	iolink   map[string]*iolinkPort // by "station/port"
	stop     func()
	err      string // why the configuration does not run
	gen      uint64 // counts the configurations applied (the page reloads its layout on a new one)
	runs     uint64 // counts the rigs started (gen also counts a station's DCP Set kept in the rig, not a start again)
}

// resolve makes a GSDML path of the configuration absolute.
func (r *rig) resolve(p string) string {
	path := r.getPath()
	switch {
	case p == "" || filepath.IsAbs(p) || p == removedMaster: // (parseFile says it is gone)
		return p
	case path == "": // (no file yet: relative to the working folder)
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	return filepath.Join(filepath.Dir(path), p)
}

// getPath and setPath read and set the rig's file (atomically: a page asking about a GSDML file
// does not wait for a rig starting up).
func (r *rig) getPath() string {
	if p := r.path.Load(); p != nil {
		return *p
	}
	return ""
}

func (r *rig) setPath(p string) { r.path.Store(&p) }

// relIfInside is p relative to dir when p lies inside dir, else p.
func relIfInside(dir, p string) string {
	rel, err := filepath.Rel(dir, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return p
	}
	return rel
}

func readConfig(path string) (Config, error) {
	var c Config
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// apply stops the running stations and starts a configuration's; the configuration is kept even
// when it does not run (the page shows why, and lets it be corrected).
func (r *rig) apply(c Config) error {
	_, err := r.applyGen(c, -1)
	return err
}

// errStale is applyGen's answer to a rig changed since the number the caller expects.
var errStale = errors.New("the rig was changed since")

// applyGen is apply, telling the number the rig got. With expect >= 0 it applies only over the rig
// of that number (else errStale and the current number).
func (r *rig) applyGen(c Config, expect int64) (uint64, error) { return r.start(c, expect, true) }

// start is applyGen. A rig started again as it was (fresh false: after its interface failed)
// keeps its number: a page's draft of it is not stale for that, only runs counts the start.
func (r *rig) start(c Config, expect int64, fresh bool) (uint64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if expect >= 0 && uint64(expect) != r.gen {
		return r.gen, errStale
	}
	if r.stop != nil {
		r.stop()
		r.stop = nil
	}
	if fresh {
		r.gen++
	}
	r.runs++
	defer changed()
	run, ports, err := r.prepareIOLink(c) // (the ports' submodules for the run)
	r.cfg, r.stations, r.iolink, r.err = c, nil, nil, ""
	if err == nil {
		err = r.run(run)
	}
	if err == nil {
		err = r.startIOLink(ports)
	}
	if err != nil {
		if r.stop != nil {
			r.stop()
			r.stop = nil
			r.stations = nil
			r.iolink = nil
		}
		r.err = err.Error()
		emit(map[string]any{"event": "error", "error": r.err})
		if errors.Is(err, errRetrying) {
			go r.retry(r.runs)
		}
	}
	return r.gen, err
}

// errRetrying marks a rig whose interface is not ready (not there yet, no address yet: an adapter
// that comes up after the app, at logon): it is applied again every retryLost.
var errRetrying = errors.New("trying again")

// recover runs the rig c again after its interface ended under it (an adapter reset, a driver
// restart, a computer waking up): every 3 s until it runs, or another rig is applied.
func (r *rig) recover(run uint64, cause error) {
	r.mu.Lock()
	if r.runs != run || r.stop == nil {
		r.mu.Unlock()
		return
	}
	r.err = fmt.Sprintf("interface %s went away (%v): the stations are down, starting them again", r.cfg.Interface, cause)
	r.mu.Unlock()
	changed()
	emit(map[string]any{"event": "error", "error": r.err})
	r.retry(run)
}

// retry applies the rig of run again every retryLost until it runs, or another rig is applied.
func (r *rig) retry(run uint64) {
	for {
		time.Sleep(retryLost)
		r.mu.Lock()
		if r.runs != run { // (another rig was applied meanwhile)
			r.mu.Unlock()
			return
		}
		c, gen := r.cfg, r.gen
		r.mu.Unlock()
		_, err := r.start(c, int64(gen), false)
		if err == nil || errors.Is(err, errStale) || errors.Is(err, errRetrying) { // (errRetrying: that attempt retries)
			return
		}
		r.mu.Lock()
		run = r.runs // (the failed attempt is the rig now)
		r.mu.Unlock()
	}
}

// keep writes a station's permanent DCP Set (its name, its address, a factory reset) into the rig
// of the run it belongs to, and saves the rig to its file: the rig is the simulated devices'
// memory, as a real device keeps such a Set across a restart.
func (r *rig) keep(run uint64, idx int, change func(*StationConfig)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.runs != run || idx >= len(r.cfg.Stations) {
		return
	}
	st := append([]StationConfig(nil), r.cfg.Stations...)
	change(&st[idx])
	if reflect.DeepEqual(st[idx], r.cfg.Stations[idx]) { // (a PLC may set the same at every start)
		return
	}
	// a station named anew keeps its IO-Link ports (they name it)
	if from, to := keyOf(r.cfg.Stations[idx], idx), keyOf(st[idx], idx); from != to {
		ports := slices.Clone(r.cfg.IOLinkPorts)
		for i := range ports {
			if ports[i].Station == from || ports[i].Station == r.cfg.Stations[idx].Name && ports[i].Station != "" {
				ports[i].Station = to
			}
		}
		r.cfg.IOLinkPorts = ports
	}
	r.cfg.Stations = st
	r.gen++ // (a page shows the rig as it now is)
	changed()
	if err := r.saveLocked(); err != nil {
		log.Printf("keep the DCP Set in %s: %v", r.getPath(), err)
	}
}

// saveLocked writes the rig to its file, if it has one (r.mu held).
func (r *rig) saveLocked() error {
	path := r.getPath()
	if path == "" {
		return nil
	}
	b, err := json.MarshalIndent(r.cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o644)
}

// retryLost is how long the rig waits before it opens an interface again that went away.
var retryLost = 3 * time.Second

func (r *rig) run(c Config) error {
	names := map[string]bool{}
	for i, sc := range c.Stations {
		if k := keyOf(sc, i); names[k] {
			return fmt.Errorf("station %d: the name %q is taken (the PLC finds a station by its name)", i+1, k)
		} else {
			names[k] = true
		}
	}
	if len(c.Stations) == 0 {
		return nil
	}
	resolved := make([]StationConfig, len(c.Stations))
	for i, sc := range c.Stations {
		sc.GSDML = r.resolve(sc.GSDML)
		sc.key, sc.idx = keyOf(sc, i), i
		resolved[i] = sc
	}
	run := r.runs
	keep := func(idx int) func(func(*StationConfig)) {
		return func(change func(*StationConfig)) { r.keep(run, idx, change) }
	}
	ctx, cancel := context.WithCancel(context.Background())
	var closers []func()
	r.stop = func() {
		cancel()
		for i := len(closers) - 1; i >= 0; i-- {
			closers[i]()
		}
	}
	fail := func(err error) error { r.stop(); r.stop = nil; r.stations = nil; return err }
	if c.Interface == Demo {
		return r.runDemo(ctx, resolved, &closers, fail, keep)
	}
	if c.Interface == "" {
		return fail(errors.New("no network interface chosen"))
	}
	// A station without an address of its own ("ip" empty) answers with the interface's address
	// through the operating system: one such station at most. The others have a MAC and an IP
	// address of their own, on a network stack of their own.
	viaOS, own := 0, 0
	for _, sc := range resolved {
		if sc.IP == "" {
			viaOS++
		} else {
			own++
		}
	}
	if viaOS > 1 {
		return fail(errors.New(`on a real interface one station at most answers with the interface's address: give the others an "ip" of their own ("dcp", or an address)`))
	}
	port, err := openPort(c.Interface, own > 0)
	if err != nil {
		return fail(fmt.Errorf("interface %s: %w (%w)", c.Interface, err, errRetrying))
	}
	sh := newShared(port, func(err error) { r.recover(run, err) })
	closers = append(closers, func() { _ = sh.Close() })
	suite := ifaceAddr(c.Interface)
	// First every station's MAC and address, all reserved before any station starts (a PLC may set
	// an address by DCP as soon as one runs).
	type plan struct {
		sc  StationConfig
		mac ethernet.MAC
		ip  dcp.IPSuite
	}
	var plans []plan
	book := &addrBook{taken: map[netip.Addr]string{}, reserved: suite.Addr, whose: "the interface's own"}
	for _, sc := range resolved {
		p := plan{sc: sc, mac: port.HardwareAddr(), ip: suite}
		if sc.IP == "" {
			if sc.MAC != "" {
				return fail(fmt.Errorf("station %q: a MAC of its own goes with an address of its own (\"ip\": \"dcp\" or an address)", sc.key))
			}
			if !hasAddr(suite.Addr) {
				return fail(fmt.Errorf("interface %s has no IPv4 address for station %q to answer at: give it an \"ip\" of its own (%w)", c.Interface, sc.key, errRetrying))
			}
		} else {
			if p.mac, err = stationMAC(sc.MAC, port.HardwareAddr(), sc.key); err != nil {
				return fail(err)
			}
			if p.mac == port.HardwareAddr() {
				return fail(fmt.Errorf("station %q: %s is the interface's own MAC address", sc.key, p.mac))
			}
			if p.ip, err = stationIP(sc.IP); err != nil {
				return fail(fmt.Errorf("station %q: %w", sc.key, err))
			}
			if err := book.reserve(sc.key, p.ip.Addr); err != nil {
				return fail(err)
			}
		}
		plans = append(plans, p)
	}
	for _, p := range plans {
		sc, mac, ip := p.sc, p.mac, p.ip
		var lp device.ListenPacketFunc // (nil: the operating system's)
		apply := keepAddr(suite)
		vp, err := sh.open(mac)
		if err != nil {
			return fail(err)
		}
		mux := l2.NewMux(vp)
		closers = append(closers, func() { _ = mux.Close(); _ = vp.Close() })
		if sc.IP != "" {
			st, err := netstack.New(mux, netstack.Config{Addr: ip.Addr, Mask: ip.Mask, Gateway: ip.Gateway})
			if err != nil {
				return fail(fmt.Errorf("station %q: %w", sc.key, err))
			}
			closers = append(closers, func() { _ = st.Close() })
			lp = st.ListenPacket
			apply = book.setter(sc.key, ip.Addr, st)
		}
		s, err := start(ctx, sc, mux, lp, ip, apply, keep(sc.idx))
		if err != nil {
			return fail(err)
		}
		s.mu.Lock()
		s.port = vp
		s.mu.Unlock()
		closers = append(closers, func() { _ = s.dev.Close() })
		r.stations = append(r.stations, s)
		emit(map[string]any{"event": "ready", "station": s.name, "type": s.m.Identity.TypeOfStation, "mac": mac.String(), "ip": s.dev.IP().String(), "interface": c.Interface})
	}
	return nil
}

// addrBook keeps a rig's station addresses, so that a PLC's DCP Set gives no station the
// interface's (or the demo PLC's) address, another station's, or a network's own or broadcast
// address.
type addrBook struct {
	mu       sync.Mutex
	taken    map[netip.Addr]string
	reserved netip.Addr // the interface's, or the demo PLC's
	whose    string     // whose that is
}

// reserve notes a station's configured address.
func (b *addrBook) reserve(name string, a netip.Addr) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if !hasAddr(a) {
		return nil
	}
	if a == b.reserved {
		return fmt.Errorf("station %q: %s is %s address", name, a, b.whose)
	}
	if other, ok := b.taken[a]; ok {
		return fmt.Errorf("stations %q and %q both at %s", other, name, a)
	}
	b.taken[a] = name
	return nil
}

// setter takes a PLC's DCP Set of a station's address into its IP stack, when the address is free.
func (b *addrBook) setter(name string, held netip.Addr, st *netstack.Stack) func(dcp.IPSuite, bool) error {
	return func(s dcp.IPSuite, _ bool) error {
		b.mu.Lock()
		defer b.mu.Unlock()
		if hasAddr(s.Addr) {
			if s.Addr == b.reserved {
				return fmt.Errorf("refused the address %s the PLC set: it is %s", s.Addr, b.whose)
			}
			if other, ok := b.taken[s.Addr]; ok && other != name {
				return fmt.Errorf("refused the address %s the PLC set: station %q has it", s.Addr, other)
			}
			if err := hostAddr(s.Addr, s.Mask); err != nil {
				return fmt.Errorf("refused the address %s the PLC set: %w", s.Addr, err)
			}
		}
		if err := st.SetAddr(s.Addr, s.Mask, s.Gateway); err != nil {
			return err
		}
		delete(b.taken, held)
		if held = s.Addr; hasAddr(held) {
			b.taken[held] = name
		}
		return nil
	}
}

// hasAddr tells an address from none.
func hasAddr(a netip.Addr) bool { return a.IsValid() && !a.IsUnspecified() }

// hostAddr refuses a mask that is no prefix of 1 to 30 bits, and a network's own address and its
// broadcast address as a host's.
func hostAddr(addr, mask netip.Addr) error {
	if !addr.Is4() || !mask.Is4() {
		return fmt.Errorf("%s/%s is no IPv4 address with a mask", addr, mask)
	}
	mb := mask.As4()
	if ones, bits := net.IPMask(mb[:]).Size(); bits == 0 || ones < 1 || ones > 30 {
		return fmt.Errorf("the mask %s is no prefix of 1 to 30 bits", mask)
	}
	a, m := addr.As4(), mask.As4()
	host, ones := false, true
	for i := range a {
		host = host || a[i]&^m[i] != 0
		ones = ones && a[i]|m[i] == 0xFF
	}
	if !host || ones {
		return fmt.Errorf("%s is the network's own address or its broadcast address", addr)
	}
	return nil
}

// stationIP reads a station's own address: "dcp" (none until the PLC sets one), or an IPv4
// address with its prefix length ("192.168.0.50/24"; without one, /24).
func stationIP(s string) (dcp.IPSuite, error) {
	if strings.EqualFold(s, "dcp") {
		return dcp.IPSuite{}, nil
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		a, aerr := netip.ParseAddr(s)
		if aerr != nil {
			return dcp.IPSuite{}, fmt.Errorf(`ip %q: "dcp" or an IPv4 address ("192.168.0.50/24") is expected`, s)
		}
		p = netip.PrefixFrom(a, 24)
	}
	if !p.Addr().Is4() {
		return dcp.IPSuite{}, fmt.Errorf("ip %q: an IPv4 address is expected", s)
	}
	mask := netip.AddrFrom4([4]byte(net.CIDRMask(p.Bits(), 32)))
	if err := hostAddr(p.Addr(), mask); err != nil {
		return dcp.IPSuite{}, fmt.Errorf("ip %q: %w", s, err)
	}
	return dcp.IPSuite{Addr: p.Addr(), Mask: mask, Gateway: netip.IPv4Unspecified()}, nil
}

// runDemo puts the stations on a virtual network, at 192.168.0.10 and on, with a PLC at
// 192.168.0.1 configured from the same files.
func (r *rig) runDemo(ctx context.Context, scs []StationConfig, closers *[]func(), fail func(error) error, keep func(int) func(func(*StationConfig))) error {
	network := vnet.New(1)
	*closers = append(*closers, func() { _ = network.Close() })
	node := func(last byte) (*l2.Mux, *netstack.Stack, error) {
		ep, err := network.NewEndpoint(vnet.EndpointConfig{MAC: ethernet.MAC{0x02, 0, 0, 0, 0, last}})
		if err != nil {
			return nil, nil, err
		}
		mux := l2.NewMux(ep)
		st, err := netstack.New(mux, netstack.Config{Addr: netip.AddrFrom4([4]byte{192, 168, 0, last}), Mask: netip.MustParseAddr("255.255.255.0")})
		if err != nil {
			return nil, nil, err
		}
		*closers = append(*closers, func() { _ = st.Close(); _ = mux.Close(); _ = ep.Close() })
		return mux, st, nil
	}
	const first = 10 // (stations at 192.168.0.10 and on, the PLC at .1)
	if len(scs) > 254-first+1 {
		return fail(fmt.Errorf("the demo network takes %d stations, not %d", 254-first+1, len(scs)))
	}
	book := &addrBook{taken: map[netip.Addr]string{}, reserved: netip.AddrFrom4([4]byte{192, 168, 0, 1}), whose: "the demo PLC's"}
	cmux, cst, err := node(1)
	if err != nil {
		return fail(err)
	}
	ctrl, err := controller.New(controller.Config{Mux: cmux, ListenPacket: cst.ListenPacket, StationName: "demo-plc"})
	if err != nil {
		return fail(err)
	}
	*closers = append(*closers, func() { _ = ctrl.Close() })
	type plc struct {
		s   *station
		dev *controller.Device
	}
	var plcs []plc
	for i, sc := range scs { // (every address reserved before any station starts)
		if err := book.reserve(sc.key, netip.AddrFrom4([4]byte{192, 168, 0, byte(first + i)})); err != nil {
			return fail(err)
		}
	}
	for i, sc := range scs {
		last := byte(first + i)
		mux, st, err := node(last)
		if err != nil {
			return fail(err)
		}
		suite := dcp.IPSuite{Addr: netip.AddrFrom4([4]byte{192, 168, 0, last}), Mask: netip.MustParseAddr("255.255.255.0"), Gateway: netip.IPv4Unspecified()}
		s, err := start(ctx, sc, mux, st.ListenPacket, suite, book.setter(sc.key, suite.Addr, st), keep(sc.idx))
		if err != nil {
			return fail(err)
		}
		*closers = append(*closers, func() { _ = s.dev.Close() })
		expected, err := build(sc) // (the PLC's own copy, as an engineering tool makes it from the file)
		if err != nil {
			return fail(err)
		}
		r.stations = append(r.stations, s)
		if sc.Name == "" { // (a new device: the demo PLC knows none by name)
			continue
		}
		d, err := ctrl.AddDevice(controller.DeviceConfig{StationName: sc.Name, Model: expected.m})
		if err != nil {
			return fail(err)
		}
		plcs = append(plcs, plc{s, d})
	}
	go func() {
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		for tick := 0; ; tick++ {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			for _, p := range plcs {
				for _, v := range p.s.views {
					for _, sub := range v.Subs {
						if sub.Out == 0 {
							continue
						}
						b := make([]byte, sub.Out)
						for _, it := range sub.Items {
							switch {
							case it.Dir != "out":
							case it.Bits:
								bit := (tick / 3) % (8 * it.Size)
								b[it.Offset+it.Size-1-bit/8] = 1 << (bit % 8)
							case it.Type == "Integer16":
								x := 27648 * (0.5 + 0.5*math.Sin(float64(tick)/20+float64(it.Offset)))
								binary.BigEndian.PutUint16(b[it.Offset:], uint16(int16(x)))
							}
						}
						_ = p.dev.SetOutput(v.Slot, sub.Subslot, b, pnio.IOxSGood)
					}
				}
			}
		}
	}()
	emit(map[string]any{"event": "ready", "interface": Demo, "stations": len(plcs)})
	return nil
}

func (r *rig) station(name string) *station {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.stations {
		if s.name == name {
			return s
		}
	}
	return nil
}

// openPort and ifaceAddr open a network interface and tell its IPv4 address (variables: a test
// puts a virtual network in their place).
var (
	openPort = func(name string, promiscuous bool) (l2.Port, error) {
		return osport.Open(name, osport.Options{Promiscuous: promiscuous})
	}
	ifaceAddr = ifaceSuite
)

// keepAddr takes a DCP Set of the address a station already has, and refuses any other: the
// operating system owns the interface's address, and the station's RPC answers on it (a PLC that
// set another one would look for the station there).
// A reset to no address is recorded only (refusing it would leave a factory reset half done; the
// PLC sets the address again when it next connects).
func keepAddr(own dcp.IPSuite) func(dcp.IPSuite, bool) error {
	return func(s dcp.IPSuite, _ bool) error {
		if s.Addr == own.Addr || !hasAddr(s.Addr) {
			return nil
		}
		return fmt.Errorf("refused the address %s the PLC set: the station answers at its interface's %s, give the PLC that one", s.Addr, own.Addr)
	}
}

// ifaceSuite returns the first IPv4 address of the interface: the station's address.
func ifaceSuite(name string) dcp.IPSuite {
	ifi, err := net.InterfaceByName(name)
	if err != nil {
		return dcp.IPSuite{}
	}
	addrs, _ := ifi.Addrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			ip, _ := netip.AddrFromSlice(n.IP.To4())
			mask, _ := netip.AddrFromSlice(net.IP(n.Mask).To4())
			return dcp.IPSuite{Addr: ip, Mask: mask, Gateway: netip.IPv4Unspecified()}
		}
	}
	return dcp.IPSuite{}
}
