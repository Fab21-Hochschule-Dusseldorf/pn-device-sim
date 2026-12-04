package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/otfabric/go-profinet/controller"
	"github.com/otfabric/go-profinet/dcp"
	"github.com/otfabric/go-profinet/ethernet"
	"github.com/otfabric/go-profinet/l2"
	"github.com/otfabric/go-profinet/netstack"
	"github.com/otfabric/go-profinet/pnio"
	"github.com/otfabric/go-profinet/vnet"
)

// Stations on one interface with their own MAC and IP (one given, one set by the PLC through
// DCP): a PLC finds and connects to each, and each station's inputs reach it.
func TestStationsShareAnInterface(t *testing.T) {
	dir := t.TempDir()
	file := vendorFile(t, dir)
	network := vnet.New(1)
	defer network.Close()
	nic := ethernet.MAC{0x02, 0, 0, 0, 0, 0xAA}
	oldOpen, oldAddr := openPort, ifaceAddr
	defer func() { openPort, ifaceAddr = oldOpen, oldAddr }()
	openPort = func(string, bool) (l2.Port, error) {
		return network.NewEndpoint(vnet.EndpointConfig{MAC: nic, Promiscuous: true})
	}
	// (a station answering with the interface's address needs the operating system's IP stack,
	// which a virtual network does not have)
	ifaceAddr = func(string) dcp.IPSuite { return dcp.IPSuite{} }
	r := &rig{}
	r.setPath(filepath.Join(dir, "rig.json"))
	defer r.apply(Config{})
	slots := map[string]string{"1": "DI 8", "3": "AI 4"}
	c := Config{Interface: "nic0", Stations: []StationConfig{
		{Name: "rio-a", IP: "192.168.0.21/24", GSDML: "GSDML-test.xml", Slots: slots},
		{Name: "rio-b", IP: "dcp", MAC: "02:00:00:00:00:b1", GSDML: "GSDML-test.xml", Slots: slots},
	}}
	if err := r.apply(c); err != nil {
		t.Fatal(err)
	}
	// the PLC: its own node, connecting to both by name, giving rio-b its address
	ep, err := network.NewEndpoint(vnet.EndpointConfig{MAC: ethernet.MAC{0x02, 0, 0, 0, 0, 1}})
	if err != nil {
		t.Fatal(err)
	}
	mux := l2.NewMux(ep)
	st, err := netstack.New(mux, netstack.Config{Addr: netip.MustParseAddr("192.168.0.1"), Mask: netip.MustParseAddr("255.255.255.0")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = st.Close(); _ = mux.Close(); _ = ep.Close() }()
	// before the PLC connects: a DCP Set may not give a station another station's address; one
	// that moves frees its old address
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	dc, err := dcp.NewClient(mux, dcp.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer dc.Close()
	macOf := func(name string) ethernet.MAC { m, _ := ethernet.ParseMAC(r.station(name).mac); return m }
	suite := func(a string) dcp.IPSuite {
		return dcp.IPSuite{Addr: netip.MustParseAddr(a), Mask: netip.MustParseAddr("255.255.255.0"), Gateway: netip.IPv4Unspecified()}
	}
	if err := dc.SetIP(ctx, macOf("rio-b"), suite("192.168.0.21"), false); err == nil {
		t.Fatal("rio-b took rio-a's address")
	}
	if err := dc.SetIP(ctx, macOf("rio-a"), suite("192.168.0.30"), false); err != nil {
		t.Fatalf("a free address: %v", err)
	}
	if err := dc.SetIP(ctx, macOf("rio-b"), suite("192.168.0.21"), false); err != nil {
		t.Fatalf("rio-a's former address: %v", err)
	}
	if err := dc.SetIP(ctx, macOf("rio-a"), suite("192.168.0.255"), false); err == nil {
		t.Fatal("the broadcast address taken")
	}
	// a factory reset forgets the parameters the PLC wrote
	ra := r.station("rio-a")
	ra.mu.Lock()
	ra.records["1.1.128"] = "00"
	ra.mu.Unlock()
	if e := (handler{s: ra}).ResetToFactory(2); e != dcp.BlockErrorNone {
		t.Fatal(e)
	}
	ra.mu.Lock()
	n, dirty := len(ra.records), ra.dirty
	ra.mu.Unlock()
	if n != 0 || !dirty {
		t.Fatalf("after a reset: %d records, dirty %v", n, dirty)
	}
	ctrl, err := controller.New(controller.Config{Mux: mux, ListenPacket: st.ListenPacket, StationName: "plc"})
	if err != nil {
		t.Fatal(err)
	}
	defer ctrl.Close()
	devs := map[string]*controller.Device{}
	alarms := make(chan controller.AlarmEvent, 16)
	for _, sc := range c.Stations {
		sc.GSDML = file
		b, err := build(sc)
		if err != nil {
			t.Fatal(err)
		}
		dc := controller.DeviceConfig{StationName: sc.Name, Model: b.m, OnAlarm: func(ev controller.AlarmEvent) { alarms <- ev }}
		if sc.IP == "dcp" {
			dc.IP = dcp.IPSuite{Addr: netip.MustParseAddr("192.168.0.22"), Mask: netip.MustParseAddr("255.255.255.0"), Gateway: netip.IPv4Unspecified()}
			dc.AssignIP = true
		}
		if devs[sc.Name], err = ctrl.AddDevice(dc); err != nil {
			t.Fatal(err)
		}
	}
	for name, d := range devs {
		if err := d.WaitState(ctx, controller.StateRunning); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	// the station shows the timing the PLC asked for in its Connect
	ra.mu.Lock()
	tm := ra.conn.Timing
	ra.mu.Unlock()
	if tm == nil || tm.CycleMs <= 0 || tm.DataHoldMs <= 0 {
		t.Fatalf("timing %+v", tm)
	}
	for i, name := range []string{"rio-a", "rio-b"} {
		if err := r.station(name).setChannels(map[string]Value{"1.1.in.0": {On: ptr(true)}, "3.1.in.1": {Raw: ptr(float64(100 + i))}}); err != nil {
			t.Fatal(err)
		}
	}
	for name, d := range devs {
		for {
			di, _, _ := d.Input(1, 1)
			ai, iops, _ := d.Input(3, 1)
			if len(di) == 1 && di[0] == 1 && len(ai) == 8 && ai[3] >= 100 && iops == pnio.IOxSGood {
				break
			}
			select {
			case <-ctx.Done():
				t.Fatalf("%s: inputs % x % x", name, di, ai)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	// the station measures the longest gaps of the cyclic frames, both ways, from the connection on
	if g := ra.state().Conn.Gaps; g == nil || g.PLC <= 0 || g.Station <= 0 || g.PLC > 10*tm.DataHoldMs || g.Station > 10*tm.DataHoldMs {
		t.Fatalf("gaps %+v (data hold %g ms)", g, tm.DataHoldMs)
	}
	// a fault raised on a channel reaches the PLC as a diagnosis alarm, and its clearing too
	if err := ra.diagnose(ctx, DiagRequest{Channel: "3.1.in.1", Fault: "wire break", On: true}); err != nil {
		t.Fatal(err)
	}
	if ds := ra.diagnoses(nil); len(ds) != 1 || ds[0].Channel != "3.1.in.1" || ds[0].Fault != "wire break" || ds[0].Number != 1 {
		t.Fatalf("diagnoses %+v", ds)
	}
	waitAlarm := func(what string) {
		select {
		case ev := <-alarms:
			if ev.Device != "rio-a" || ev.Notification.Slot != 3 {
				t.Fatalf("%s: alarm %+v", what, ev)
			}
		case <-ctx.Done():
			t.Fatalf("%s: no alarm", what)
		}
	}
	waitAlarm("raised")
	if err := ra.diagnose(ctx, DiagRequest{Channel: "3.1.in.1", Fault: "wire break"}); err != nil {
		t.Fatal(err)
	}
	waitAlarm("cleared")
	if ds := ra.diagnoses(nil); len(ds) != 0 {
		t.Fatalf("after clearing: %+v", ds)
	}
	if err := ra.diagnose(ctx, DiagRequest{Channel: "3.1.in.1", Fault: "smoke"}); err == nil {
		t.Fatal("an unknown fault")
	}
	if ip := r.station("rio-b").dev.IP().Addr; ip != netip.MustParseAddr("192.168.0.22") {
		t.Fatalf("rio-b at %s after the PLC set its address", ip)
	}
	// a MAC of its own without an address of its own is refused
	if err := r.apply(Config{Interface: "nic0", Stations: []StationConfig{{Name: "x", MAC: "02:00:00:00:00:99", GSDML: "GSDML-test.xml", Slots: slots}}}); err == nil {
		t.Fatal("a MAC without an address of its own")
	}
}

// Addresses of a station's own: "dcp" or an IPv4 address with a prefix.
func TestStationIP(t *testing.T) {
	if s, err := stationIP("dcp"); err != nil || s.Addr.IsValid() {
		t.Fatal(s, err)
	}
	if s, err := stationIP("192.168.0.50/16"); err != nil || s.Addr.String() != "192.168.0.50" || s.Mask.String() != "255.255.0.0" {
		t.Fatal(s, err)
	}
	if s, err := stationIP("192.168.0.50"); err != nil || s.Mask.String() != "255.255.255.0" {
		t.Fatal(s, err)
	}
	for _, bad := range []string{"x", "10.0.0.1/0", "10.0.0.1/32", "fe80::1/64", "192.168.0.0/24", "192.168.0.255/24"} {
		if _, err := stationIP(bad); err == nil {
			t.Errorf("%q taken", bad)
		}
	}
	a, _ := stationMAC("", ethernet.MAC{2, 0, 0, 0, 0, 1}, "rio-a")
	b, _ := stationMAC("", ethernet.MAC{2, 0, 0, 0, 0, 1}, "rio-b")
	if a == b || a[0] != 0x02 {
		t.Fatalf("made MACs %s %s", a, b)
	}
	if _, err := stationMAC("01:00:5e:00:00:01", ethernet.MAC{}, "x"); err == nil {
		t.Fatal("a group address as a station's MAC")
	}
}

// A PLC's request as its computer's IP stack sent it, with the checksums the stack left to the
// network card unfinished, gets the checksums the stack would have computed (here: a real
// request, recorded with checksum offload off).
func TestSealChecksums(t *testing.T) {
	want, _ := hex.DecodeString("0203e132f85c001c421680950800450000c0b9b200008011fccc0ad337030ad33705faec889400ac68eb04002000100000000000a0de976cd111827100010313002a0100a0de976cd111827100a02442df7d8356e965d7317e40a7c0c66e9ce7180e0000000001000000010000000500ffffffff54000000000038410000400000003841000000000000400000000009003c010000010000000000000000000000000000000000000000000000010000f82100001000000000000000000000000000000000000000000000000000")
	f := append([]byte(nil), want...)
	f[24], f[25] = 0, 0       // the IPv4 header checksum
	f[40], f[41] = 0x12, 0x34 // the UDP checksum: a partial sum
	sealChecksums(f)
	if !bytes.Equal(f, want) {
		t.Fatalf("checksums % x, want % x", f[24:26], want[24:26])
	}
}

// An interface not ready when the rig starts (an adapter that comes up after the app), or one that
// goes away under the stations (an adapter reset), is reported, and the rig starts again on the
// interface opened anew. It keeps its number meanwhile: a page's draft of it does not go stale.
func TestLostInterface(t *testing.T) {
	dir := t.TempDir()
	vendorFile(t, dir)
	network := vnet.New(1)
	defer network.Close()
	oldOpen, oldAddr, oldRetry := openPort, ifaceAddr, retryLost
	defer func() { openPort, ifaceAddr, retryLost = oldOpen, oldAddr, oldRetry }()
	retryLost = 50 * time.Millisecond
	var mu sync.Mutex
	var opened []l2.Port
	notYet := true
	openPort = func(string, bool) (l2.Port, error) {
		mu.Lock()
		defer mu.Unlock()
		if notYet {
			notYet = false
			return nil, errors.New("no such network interface")
		}
		p, err := network.NewEndpoint(vnet.EndpointConfig{MAC: ethernet.MAC{0x02, 0, 0, 0, 0, byte(0xA0 + len(opened))}, Promiscuous: true})
		opened = append(opened, p)
		return p, err
	}
	ifaceAddr = func(string) dcp.IPSuite { return dcp.IPSuite{} }
	r := &rig{}
	r.setPath(filepath.Join(dir, "rig.json"))
	defer r.apply(Config{})
	c := Config{Interface: "nic0", Stations: []StationConfig{{Name: "rio-a", IP: "192.168.0.21/24", GSDML: "GSDML-test.xml", Slots: map[string]string{"1": "DI 8"}}}}
	if err := r.apply(c); !errors.Is(err, errRetrying) {
		t.Fatalf("an interface not ready: %v", err)
	}
	r.mu.Lock()
	gen := r.gen
	r.mu.Unlock()
	wait := func(what string, ok func(e string, opened int, running bool) bool) {
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			mu.Lock()
			n := len(opened)
			mu.Unlock()
			r.mu.Lock()
			e, running := r.err, len(r.stations) == 1
			r.mu.Unlock()
			if ok(e, n, running) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: opened %d, error %q, running %v", what, n, e, running)
			}
		}
	}
	wait("started once ready", func(e string, n int, running bool) bool { return n == 1 && e == "" && running })
	mu.Lock()
	opened[0].Close() // (the interface goes away under the rig)
	mu.Unlock()
	reported := false
	wait("started again", func(e string, n int, running bool) bool {
		reported = reported || strings.Contains(e, "went away")
		return reported && n >= 2 && e == "" && running
	})
	if r.mu.Lock(); r.gen != gen {
		t.Errorf("the rig's number went from %d to %d by starting again", gen, r.gen)
	}
	r.mu.Unlock()
}

// A frame a station sent comes back on some interfaces (Npcap hands its reader the frames sent
// through it): no station takes it, neither the sender nor a sibling. The computer's own frames
// (the interface's MAC) still reach the stations.
func TestOwnFramesDropped(t *testing.T) {
	network := vnet.New(1)
	defer network.Close()
	nic := ethernet.MAC{0x02, 0, 0, 0, 0, 0xAA}
	port, err := network.NewEndpoint(vnet.EndpointConfig{MAC: nic, Promiscuous: true})
	if err != nil {
		t.Fatal(err)
	}
	sh := newShared(port, nil)
	defer sh.Close()
	a, _ := sh.open(ethernet.MAC{0x02, 0, 0, 0, 0, 0xA1})
	b, _ := sh.open(ethernet.MAC{0x02, 0, 0, 0, 0, 0xB1})
	wire, err := network.NewEndpoint(vnet.EndpointConfig{MAC: ethernet.MAC{0x02, 0, 0, 0, 0, 1}})
	if err != nil {
		t.Fatal(err)
	}
	defer wire.Close()
	lldp := func(src ethernet.MAC) []byte {
		f := make([]byte, 60)
		copy(f, []byte{0x01, 0x80, 0xC2, 0, 0, 0x0E})
		copy(f[6:], src[:])
		f[12], f[13] = 0x88, 0xCC
		return f
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, src := range []ethernet.MAC{a.mac, b.mac, nic} { // (a's and b's own, then the computer's)
		if err := wire.WriteFrame(ctx, lldp(src)); err != nil {
			t.Fatal(err)
		}
	}
	for _, v := range []*vport{a, b} {
		buf := make([]byte, 1514)
		n, err := v.ReadFrame(ctx, buf)
		if err != nil || n < 12 || ethernet.MAC(buf[6:12]) != nic {
			t.Fatalf("station %s took a frame from %s (%v), want the computer's only", v.mac, ethernet.MAC(buf[6:12]), err)
		}
	}
}

// A new device (no name, no address) named and given an address by a permanent DCP Set keeps
// both in the rig and its file, with its MAC, and has them after a restart; a factory reset
// makes it new again.
func TestDCPSetKept(t *testing.T) {
	dir := t.TempDir()
	vendorFile(t, dir)
	network := vnet.New(1)
	defer network.Close()
	oldOpen, oldAddr := openPort, ifaceAddr
	defer func() { openPort, ifaceAddr = oldOpen, oldAddr }()
	openPort = func(string, bool) (l2.Port, error) {
		return network.NewEndpoint(vnet.EndpointConfig{MAC: ethernet.MAC{0x02, 0, 0, 0, 0, 0xAA}, Promiscuous: true})
	}
	ifaceAddr = func(string) dcp.IPSuite { return dcp.IPSuite{} }
	r := &rig{}
	path := filepath.Join(dir, "rig.json")
	r.setPath(path)
	defer r.apply(Config{})
	if err := r.apply(Config{Interface: "nic0", Stations: []StationConfig{{IP: "dcp", GSDML: "GSDML-test.xml", Slots: map[string]string{"1": "DI 8"}}}}); err != nil {
		t.Fatal(err)
	}
	s := r.station("unnamed-1")
	if s == nil || s.dev.StationName() != "" {
		t.Fatalf("a new device: %+v", s)
	}
	mac, _ := ethernet.ParseMAC(s.mac)
	ep, err := network.NewEndpoint(vnet.EndpointConfig{MAC: ethernet.MAC{0x02, 0, 0, 0, 0, 1}})
	if err != nil {
		t.Fatal(err)
	}
	mux := l2.NewMux(ep)
	defer func() { _ = mux.Close(); _ = ep.Close() }()
	dc, err := dcp.NewClient(mux, dcp.ClientOptions{})
	if err != nil {
		t.Fatal(err)
	}
	defer dc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	kept := func(want StationConfig) {
		t.Helper()
		for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			r.mu.Lock()
			got := r.cfg.Stations[0]
			r.mu.Unlock()
			file, _ := readConfig(path)
			if got.Name == want.Name && got.IP == want.IP && got.MAC == want.MAC && len(file.Stations) == 1 && file.Stations[0].Name == want.Name && file.Stations[0].IP == want.IP {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("kept %+v, file %+v, want %+v", got, file.Stations, want)
			}
		}
	}
	if err := dc.SetName(ctx, mac, "rio-new", true); err != nil {
		t.Fatal(err)
	}
	if err := dc.SetIP(ctx, mac, dcp.IPSuite{Addr: netip.MustParseAddr("192.168.0.40"), Mask: netip.MustParseAddr("255.255.255.0")}, true); err != nil {
		t.Fatal(err)
	}
	kept(StationConfig{Name: "rio-new", IP: "192.168.0.40/24", MAC: s.mac})

	// an engineering tool's "flash the LED" (DCP Signal) shows in the station's state
	if err := dc.Signal(ctx, mac); err != nil {
		t.Fatal(err)
	}
	if st := s.state(); st.Signal == 0 {
		t.Fatal("no signal in the state")
	}

	// a restart: the station has its name, address and MAC
	r.mu.Lock()
	c := r.cfg
	r.mu.Unlock()
	if err := r.apply(c); err != nil {
		t.Fatal(err)
	}
	s = r.station("rio-new")
	if s == nil || s.dev.StationName() != "rio-new" || s.dev.IP().Addr.String() != "192.168.0.40" || s.mac != mac.String() {
		t.Fatalf("after a restart: %+v", s)
	}

	// a factory reset of the communication parameters: a new device again
	if err := dc.ResetToFactory(ctx, mac, dcp.ResetCommunication); err != nil {
		t.Fatal(err)
	}
	kept(StationConfig{Name: "", IP: "dcp", MAC: mac.String()})
}

// A cyclic frame's FrameID, with and without a VLAN tag; no other frame counts. The longest gap
// is kept by FrameID and starts anew on a reset.
func TestGaps(t *testing.T) {
	rt := func(tag bool, id uint16) []byte {
		f := make([]byte, 12, 64)
		if tag {
			f = append(f, 0x81, 0x00, 0xC0, 0x00) // (priority 6, VLAN 0)
		}
		return append(f, 0x88, 0x92, byte(id>>8), byte(id), 0, 0)
	}
	for _, c := range []struct {
		f  []byte
		id uint16
		ok bool
	}{{rt(false, 0xC001), 0xC001, true}, {rt(true, 0x8000), 0x8000, true}, {rt(false, 0xFE01), 0, false}, {rt(false, 0x0100), 0, false}, {make([]byte, 60), 0, false}} {
		if id, ok := cyclicID(c.f); ok != c.ok || ok && id != c.id {
			t.Errorf("% x: %#x %v", c.f[12:], id, ok)
		}
	}
	var g gaps
	t0 := time.Now()
	for _, ms := range []int{0, 4, 8, 20, 24} {
		g.note(rt(true, 0xC001), t0.Add(time.Duration(ms)*time.Millisecond))
	}
	g.note(rt(false, 0xFE01), t0.Add(time.Second)) // (an alarm: no gap)
	if d := g.longest(0xC001); d != 12*time.Millisecond {
		t.Fatalf("longest %v", d)
	}
	g.reset(0xC001)
	g.note(rt(true, 0xC001), t0.Add(time.Minute))
	if d := g.longest(0xC001); d != 0 {
		t.Fatalf("after a reset %v", d)
	}
}
