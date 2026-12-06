package main

// A simulated IO-Link device sits behind a port of an IO-Link master: a PROFINET station whose
// port submodule carries the device's process data. As the IO-Link integration profile has it, the
// port's input data are the device's process data followed
// by the port qualifier (PQI: bit 5 device connected, 6 device error, 7 data valid), its output data
// the device's output process data. A port submodule outside the profile (API 0) has the status
// first (bit 0 connected, 1 data valid, 2 event). This models the master's process image and the
// device's process data from its IODD, not the IO-Link wire protocol.

import (
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/otfabric/go-profinet/gsdml"
)

// IOLinkSignal is a field of a device's process data: a channel of the port.
type IOLinkSignal struct {
	ID        string   `json:"id"`
	Name      string   `json:"name"`
	Dir       string   `json:"dir,omitempty"` // "in" (default: to the PLC) or "out"
	BitOffset int      `json:"bitOffset"`     // from the least significant bit of the last byte (as IODDs count)
	BitLength int      `json:"bitLength"`
	Signed    bool     `json:"signed"`
	Type      string   `json:"type,omitempty"`  // bool, uint, int or float32 ("": from bitLength and signed)
	Scale     *float64 `json:"scale,omitempty"` // engineering value = raw * scale + offset
	Offset    float64  `json:"offset,omitempty"`
	Unit      string   `json:"unit,omitempty"`
	Min       *float64 `json:"min,omitempty"` // the raw value range the IODD gives
	Max       *float64 `json:"max,omitempty"`
	OPCNode   string   `json:"opcNode,omitempty"` // (an IODD tool's OPC UA node name, kept in the rig; unique)
}

func (s IOLinkSignal) kind() string {
	switch {
	case s.Type != "":
		return s.Type
	case s.BitLength == 1 && !s.Signed:
		return "bool"
	case s.Signed:
		return "int"
	}
	return "uint"
}

// IOLinkPortConfig is a simulated device on a master's port. With an IODD and no channels, the
// IODD tells the rest (identity, process data, channels); the station is the rig's only one when
// not named, and the port's submodule the one in subslot port+1 of the master's IO-Link module.
type IOLinkPortConfig struct {
	Name      string         `json:"name"`
	Port      int            `json:"port"`
	Station   string         `json:"station,omitempty"`
	Slot      uint16         `json:"slot,omitempty"`
	Subslot   uint16         `json:"subslot,omitempty"`
	IODD      string         `json:"iodd,omitempty"`
	VendorID  uint16         `json:"vendorId,omitempty"`
	DeviceID  uint32         `json:"deviceId,omitempty"`
	Variant   string         `json:"variant,omitempty"` // the IODD's ProcessData id ("": its first)
	Format    string         `json:"format,omitempty"`  // "pqi": data then PQI, whatever the submodule's API
	PDInBits  int            `json:"pdInBits,omitempty"`
	PDOutBits int            `json:"pdOutBits,omitempty"`
	Channels  []IOLinkSignal `json:"channels,omitempty"`
	device    string         // (the IODD's vendor and product, for the run)
	submodule string         // (the port submodule's name, for the run)
}

type iolinkPort struct {
	cfg          IOLinkPortConfig // completed from the IODD
	device       string           // the IODD's vendor and device name
	station      *station
	pqi          bool // data then PQI (else status then data)
	inLen        int  // the submodule's input and output data
	outLen       int
	mu           sync.Mutex
	connected    bool
	pdValid      bool
	eventPending bool
	pdIn         []byte
}

// IOLinkPortState is a port as the API shows it.
type IOLinkPortState struct {
	IOLinkPortConfig
	Device       string             `json:"device,omitempty"` // vendor and product from the IODD
	Submodule    string             `json:"submodule"`        // the port's submodule, as the PLC must have it
	Layout       string             `json:"layout"`           // "pqi" or "status"
	Connected    bool               `json:"connected"`
	PDValid      bool               `json:"pdValid"`
	EventPending bool               `json:"eventPending"`
	PDIn         string             `json:"pdIn"`
	PDOut        string             `json:"pdOut"`
	OutputGood   bool               `json:"outputGood"`
	Values       map[string]float64 `json:"values,omitempty"`      // raw, by channel ID
	Engineering  map[string]float64 `json:"engineering,omitempty"` // raw * scale + offset
}

var errNoIOLinkPort = errors.New("no running IO-Link port")

// prepareIOLink completes a rig with IO-Link ports. The rig to run gets, for each port that does not
// name its submodule, the smallest one the device's process data fit: chosen anew at each start (a
// device changed outside the page changes it), not kept in the rig. The ports come back completed
// from their IODDs, for the run only (the rig keeps naming the IODD).
func (r *rig) prepareIOLink(c Config) (run Config, _ []IOLinkPortConfig, _ error) {
	if len(c.IOLinkPorts) == 0 {
		return c, nil, nil
	}
	ports := slices.Clone(c.IOLinkPorts)
	if len(c.Stations) == 0 { // (a rig from an IODD tool: pn-device-sim has no master of its own)
		return c, nil, errors.New("IO-Link ports need their IO-Link master: add it as a station, with its GSDML file from its vendor")
	}
	for _, pc := range ports {
		if pc.Port < 1 || pc.Port > 255 {
			return c, nil, fmt.Errorf("IO-Link port %d: the number must be in 1..255", pc.Port)
		}
	}
	for i := range ports {
		pc := &ports[i]
		if pc.IODD == "" || len(pc.Channels) != 0 {
			continue
		}
		d, err := readIODD(r.resolve(pc.IODD))
		if err != nil {
			return c, nil, fmt.Errorf("IO-Link port %d: %w", pc.Port, err)
		}
		if pc.Variant != "" && !d.byID[pc.Variant] {
			return c, nil, fmt.Errorf("IO-Link port %d: the IODD %s has no process data %q", pc.Port, pc.IODD, pc.Variant)
		}
		v := d.variant(pc.Variant)
		pc.Variant = v.ID
		pc.VendorID, pc.DeviceID = cmp.Or(pc.VendorID, d.VendorID), cmp.Or(pc.DeviceID, d.DeviceID)
		pc.PDInBits, pc.PDOutBits = cmp.Or(pc.PDInBits, v.InBits), cmp.Or(pc.PDOutBits, v.OutBits)
		pc.Name = cmp.Or(pc.Name, d.DeviceName)
		for _, ch := range v.Channels {
			ch.ID = fmt.Sprintf("%d.%s", pc.Port, ch.ID)
			pc.Channels = append(pc.Channels, ch)
		}
		pc.device = strings.TrimSuffix(d.VendorName+" · "+d.ProductID, " · ")
	}
	run = c
	run.Stations = slices.Clone(c.Stations) // (the ports' submodules go into these only)
	for i := range ports {
		pc := &ports[i]
		si := -1
		for j, sc := range run.Stations {
			if pc.Station != "" && (sc.Name == pc.Station || keyOf(sc, j) == pc.Station) || pc.Station == "" && len(run.Stations) == 1 {
				si = j
			}
		}
		if si < 0 && pc.Station == "" {
			return c, nil, fmt.Errorf("IO-Link port %d: the rig has %d stations, name the port's", pc.Port, len(run.Stations))
		}
		if si < 0 {
			return c, nil, fmt.Errorf("IO-Link port %d: no station %q in the rig", pc.Port, pc.Station)
		}
		sc := &run.Stations[si]
		pc.Station = keyOf(*sc, si)
		if err := placePort(r, sc, pc); err != nil {
			return c, nil, fmt.Errorf("IO-Link port %d: %w", pc.Port, err)
		}
	}
	return run, ports, nil
}

// placePort finds a port's slot and subslot (subslot port+1 of the station's IO-Link module, as
// the profile numbers them) and, when the rig names none there, the smallest port submodule the
// device's process data fit (the input with the PQI byte).
func placePort(r *rig, sc *StationConfig, pc *IOLinkPortConfig) error {
	doc, err := parseFile(r.resolve(sc.GSDML))
	if err != nil {
		return fmt.Errorf("station %q: %w", pc.Station, err)
	}
	cat, err := catalog(doc, sc.DAP)
	if err != nil {
		return fmt.Errorf("station %q: %w", pc.Station, err)
	}
	modules := map[int]Module{} // (by slot: the fixed ones and those the rig plugs)
	for _, m := range cat.Modules {
		fixed, _ := gsdml.ParseValueList(m.Fixed, 0x8000)
		for _, s := range fixed {
			modules[int(s)] = m
		}
	}
	for k, name := range sc.Slots {
		n, _ := strconv.Atoi(k)
		for _, m := range cat.Modules {
			if m.Name == name {
				modules[n] = m
			}
		}
	}
	iolink := func(m Module) bool {
		return slices.ContainsFunc(m.Submodules, func(c SubmoduleChoice) bool { return c.IOLink })
	}
	if pc.Slot == 0 {
		var slots []int
		for s, m := range modules {
			if iolink(m) {
				slots = append(slots, s)
			}
		}
		if len(slots) == 0 {
			if pc.Subslot == 0 {
				return fmt.Errorf("station %q has no IO-Link module: name the port's slot and subslot", pc.Station)
			}
			return errors.New("name the port's slot")
		}
		sort.Ints(slots)
		pc.Slot = uint16(slots[0])
	}
	if pc.Subslot == 0 {
		pc.Subslot = uint16(pc.Port + 1)
	}
	m, ok := modules[int(pc.Slot)]
	if !ok || len(m.Submodules) == 0 {
		return nil // (a module of its own: its submodule is what it is)
	}
	pos := key(pc.Slot, pc.Subslot)
	if _, named := sc.Submodules[pos]; named {
		return nil
	}
	in, out := (pc.PDInBits+7)/8+1, (pc.PDOutBits+7)/8
	best := -1
	for i, c := range m.Submodules {
		if !c.IOLink || !inValueList(c.Subslots, int(pc.Subslot)) || c.In < in || c.Out < out {
			continue
		}
		if best < 0 || c.In+c.Out < m.Submodules[best].In+m.Submodules[best].Out {
			best = i
		}
	}
	if best < 0 {
		return fmt.Errorf("station %q has no port submodule for %d input and %d output bytes in subslot %d.%d", pc.Station, in, out, pc.Slot, pc.Subslot)
	}
	sc.Submodules = maps(sc.Submodules)
	sc.Submodules[pos] = m.Submodules[best].ID
	return nil
}

// maps copies a map (nil: a new one), so that a rig's copy does not change the original.
func maps(m map[string]string) map[string]string {
	out := make(map[string]string, len(m)+1)
	for k, v := range m {
		out[k] = v
	}
	return out
}

// startIOLink starts the rig's ports on its running stations.
func (r *rig) startIOLink(ports []IOLinkPortConfig) error {
	running := map[string]*iolinkPort{} // by "station/port"
	taken := map[string]bool{}
	nodes := map[string]bool{}
	for _, pc := range ports {
		if pc.Format != "" && pc.Format != "pqi" {
			return fmt.Errorf("IO-Link port %d: unknown process image format %q (\"pqi\": data then PQI)", pc.Port, pc.Format)
		}
		if pc.Port < 1 || pc.Port > 255 || running[portKey(pc.Station, pc.Port)] != nil {
			return fmt.Errorf("IO-Link port %d of %s: the number must be in 1..255, once per station", pc.Port, pc.Station)
		}
		if pc.PDInBits < 0 || pc.PDInBits > 256 || pc.PDOutBits < 0 || pc.PDOutBits > 256 {
			return fmt.Errorf("IO-Link port %d: process data of 0..32 bytes each way", pc.Port)
		}
		var s *station
		for _, candidate := range r.stations {
			if candidate.name == pc.Station {
				s = candidate
			}
		}
		if s == nil {
			return fmt.Errorf("IO-Link port %d: station %q is not running", pc.Port, pc.Station)
		}
		pos := key(pc.Slot, pc.Subslot)
		if taken[s.name+"/"+pos] {
			return fmt.Errorf("IO-Link port %d: %s %s has another port already", pc.Port, s.name, pos)
		}
		taken[s.name+"/"+pos] = true
		sm, ok := s.m.Submodule(pc.Slot, pc.Subslot)
		if !ok {
			return fmt.Errorf("IO-Link port %d: station %q has no submodule %s", pc.Port, s.name, pos)
		}
		pc.submodule = sm.Name
		p := &iolinkPort{cfg: pc, device: pc.device, station: s, pqi: sm.API == apiIOLink || pc.Format != "", inLen: int(sm.InputLen), outLen: int(sm.OutputLen),
			connected: true, pdValid: true, pdIn: make([]byte, (pc.PDInBits+7)/8)}
		if p.inLen < len(p.pdIn)+1 || p.outLen < (pc.PDOutBits+7)/8 {
			return fmt.Errorf("IO-Link port %d: submodule %s of %q has %d input and %d output bytes, the device needs %d (with the %s) and %d", pc.Port, pos, s.name,
				p.inLen, p.outLen, len(p.pdIn)+1, map[bool]string{true: "PQI", false: "status"}[p.pqi], (pc.PDOutBits+7)/8)
		}
		if err := checkChannels(pc, nodes); err != nil {
			return err
		}
		if err := p.publish(); err != nil {
			return err
		}
		s.mu.Lock()
		if s.iolinkSlots == nil {
			s.iolinkSlots = map[string]bool{}
		}
		s.iolinkSlots[pos] = true
		s.mu.Unlock()
		running[portKey(pc.Station, pc.Port)] = p
	}
	r.iolink = running
	return nil
}

func checkChannels(pc IOLinkPortConfig, nodes map[string]bool) error {
	ids := map[string]bool{}
	used := [2][]bool{make([]bool, pc.PDInBits), make([]bool, pc.PDOutBits)}
	for _, ch := range pc.Channels {
		dir := 0
		if ch.Dir == "out" {
			dir = 1
		}
		bits := len(used[dir])
		if ch.ID == "" || ids[ch.ID] || ch.Dir != "" && ch.Dir != "in" && ch.Dir != "out" || ch.BitLength < 1 || ch.BitLength > 32 || ch.BitOffset < 0 || ch.BitOffset+ch.BitLength > bits ||
			!slices.Contains([]string{"bool", "uint", "int", "float32"}, ch.kind()) || ch.kind() == "float32" && ch.BitLength != 32 {
			return fmt.Errorf("IO-Link port %d: invalid channel %q", pc.Port, ch.ID)
		}
		if math.IsNaN(ch.Offset) || math.IsInf(ch.Offset, 0) || ch.Scale != nil && (*ch.Scale == 0 || math.IsNaN(*ch.Scale) || math.IsInf(*ch.Scale, 0)) {
			return fmt.Errorf("IO-Link port %d: invalid scale for channel %q", pc.Port, ch.ID)
		}
		for b := ch.BitOffset; b < ch.BitOffset+ch.BitLength; b++ {
			if used[dir][b] {
				return fmt.Errorf("IO-Link port %d: channel %q overlaps another %s channel", pc.Port, ch.ID, []string{"input", "output"}[dir])
			}
			used[dir][b] = true
		}
		ids[ch.ID] = true
		if ch.OPCNode != "" {
			if nodes[ch.OPCNode] {
				return fmt.Errorf("IO-Link node %q occurs twice", ch.OPCNode)
			}
			nodes[ch.OPCNode] = true
		}
	}
	return nil
}

// publish writes the port's input data into the station's process image.
func (p *iolinkPort) publish() error {
	var status byte
	frame := make([]byte, p.inLen)
	if p.pqi {
		for bit, on := range map[byte]bool{0x20: p.connected, 0x80: p.pdValid, 0x40: p.eventPending} { // (DC, PQ, DE)
			if on {
				status |= bit
			}
		}
		copy(frame, p.pdIn)
		frame[p.inLen-1] = status
	} else {
		for bit, on := range map[byte]bool{1: p.connected, 2: p.pdValid, 4: p.eventPending} {
			if on {
				status |= bit
			}
		}
		frame[0] = status
		copy(frame[1:], p.pdIn)
	}
	return p.station.apply(bytesAt(p.cfg.Slot, p.cfg.Subslot, 0, frame))
}

// field reads a channel's raw bits; set writes them (bit 0 is the last byte's least significant).
func field(data []byte, off, n int) uint64 {
	var v uint64
	for b := 0; b < n; b++ {
		if i := off + b; i/8 < len(data) && data[len(data)-1-i/8]&(1<<(i%8)) != 0 {
			v |= 1 << b
		}
	}
	return v
}

func setField(data []byte, off, n int, v uint64) {
	for b := 0; b < n; b++ {
		i := off + b
		if i/8 >= len(data) {
			return
		}
		if v&(1<<b) != 0 {
			data[len(data)-1-i/8] |= 1 << (i % 8)
		} else {
			data[len(data)-1-i/8] &^= 1 << (i % 8)
		}
	}
}

// value is a channel's raw value in data: the integer, or the float32's value.
func (s IOLinkSignal) value(data []byte) float64 {
	raw := field(data, s.BitOffset, s.BitLength)
	switch s.kind() {
	case "float32":
		return float64(math.Float32frombits(uint32(raw)))
	case "int":
		if raw&(1<<(s.BitLength-1)) != 0 {
			return float64(int64(raw) - 1<<s.BitLength)
		}
	}
	return float64(raw)
}

// bits are a raw value's bits for the channel, or why it does not fit.
func (s IOLinkSignal) bits(v float64) (uint64, error) {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("channel %q: no number", s.ID)
	}
	if s.kind() == "float32" {
		return uint64(math.Float32bits(float32(v))), nil
	}
	lo, hi := 0.0, math.Ldexp(1, s.BitLength)-1
	if s.kind() == "int" {
		lo, hi = -math.Ldexp(1, s.BitLength-1), math.Ldexp(1, s.BitLength-1)-1
	}
	if v = math.Round(v); v < lo || v > hi {
		return 0, fmt.Errorf("channel %q must be in %g..%g", s.ID, lo, hi)
	}
	return uint64(int64(v)) & (1<<s.BitLength - 1), nil
}

func (s IOLinkSignal) engineering(raw float64) float64 {
	if s.Scale != nil {
		raw *= *s.Scale
	}
	return raw + s.Offset
}

// IOLinkDeviceUpdate changes a simulated device: its state, its input process data as a whole
// (hex), or channels by raw or engineering value, or single bits.
type IOLinkDeviceUpdate struct {
	Connected    *bool              `json:"connected,omitempty"`
	PDValid      *bool              `json:"pdValid,omitempty"`
	PDIn         *string            `json:"pdIn,omitempty"`
	EventPending *bool              `json:"eventPending,omitempty"`
	Values       map[string]float64 `json:"values,omitempty"`
	Engineering  map[string]float64 `json:"engineering,omitempty"`
	Bits         []IOLinkBitUpdate  `json:"bits,omitempty"`
}

type IOLinkBitUpdate struct {
	Channel string `json:"channel"`
	Bit     int    `json:"bit"`
	On      bool   `json:"on"`
}

func (p *iolinkPort) channel(id string) (IOLinkSignal, error) {
	for _, ch := range p.cfg.Channels {
		if ch.ID == id {
			if ch.Dir == "out" {
				return ch, fmt.Errorf("port %d: channel %q is an output: the PLC sets it", p.cfg.Port, id)
			}
			return ch, nil
		}
	}
	return IOLinkSignal{}, fmt.Errorf("port %d: no input channel %q", p.cfg.Port, id)
}

func (p *iolinkPort) update(u IOLinkDeviceUpdate) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	connected, valid, pending, pd := p.connected, p.pdValid, p.eventPending, slices.Clone(p.pdIn)
	if u.Connected != nil {
		connected = *u.Connected
		if connected && !p.connected && u.PDValid == nil {
			valid = true
		}
	}
	if u.PDValid != nil {
		valid = *u.PDValid
	}
	if u.EventPending != nil {
		pending = *u.EventPending
	}
	if u.PDIn != nil {
		b, err := hex.DecodeString(*u.PDIn)
		if err != nil || len(b) != len(p.pdIn) {
			return fmt.Errorf("port %d: pdIn must be %d bytes of hex", p.cfg.Port, len(p.pdIn))
		}
		pd = b
	}
	for id, e := range u.Engineering {
		if _, twice := u.Values[id]; twice {
			return fmt.Errorf("port %d: channel %q set twice", p.cfg.Port, id)
		}
		ch, err := p.channel(id)
		if err != nil {
			return err
		}
		raw := e - ch.Offset
		if ch.Scale != nil {
			raw /= *ch.Scale
		}
		v, err := ch.bits(raw)
		if err != nil {
			return fmt.Errorf("port %d: %w", p.cfg.Port, err)
		}
		setField(pd, ch.BitOffset, ch.BitLength, v)
	}
	for id, raw := range u.Values {
		ch, err := p.channel(id)
		if err != nil {
			return err
		}
		v, err := ch.bits(raw)
		if err != nil {
			return fmt.Errorf("port %d: %w", p.cfg.Port, err)
		}
		setField(pd, ch.BitOffset, ch.BitLength, v)
	}
	for _, b := range u.Bits {
		ch, err := p.channel(b.Channel)
		if err != nil {
			return err
		}
		if b.Bit < 0 || b.Bit >= ch.BitLength {
			return fmt.Errorf("port %d: channel %q has no bit %d", p.cfg.Port, b.Channel, b.Bit)
		}
		var v uint64
		if b.On {
			v = 1
		}
		setField(pd, ch.BitOffset+b.Bit, 1, v)
	}
	if !connected {
		valid, pending = false, false
	}
	old := [4]any{p.connected, p.pdValid, p.eventPending, p.pdIn}
	p.connected, p.pdValid, p.eventPending, p.pdIn = connected, valid, pending, pd
	if err := p.publish(); err != nil {
		p.connected, p.pdValid, p.eventPending, p.pdIn = old[0].(bool), old[1].(bool), old[2].(bool), old[3].([]byte)
		return err
	}
	return nil
}

func (p *iolinkPort) state() IOLinkPortState {
	p.station.mu.Lock()
	out := p.station.out[key(p.cfg.Slot, p.cfg.Subslot)]
	p.station.mu.Unlock()
	p.mu.Lock()
	defer p.mu.Unlock()
	data, _ := hex.DecodeString(out.Data)
	if n := (p.cfg.PDOutBits + 7) / 8; len(data) > n {
		data = data[:n]
	}
	st := IOLinkPortState{IOLinkPortConfig: p.cfg, Device: p.device, Submodule: p.cfg.submodule, Layout: map[bool]string{true: "pqi", false: "status"}[p.pqi], Connected: p.connected, PDValid: p.pdValid,
		EventPending: p.eventPending, PDIn: hex.EncodeToString(p.pdIn), PDOut: hex.EncodeToString(data), OutputGood: out.Good, Values: map[string]float64{}, Engineering: map[string]float64{}}
	for _, ch := range p.cfg.Channels {
		src := p.pdIn
		if ch.Dir == "out" {
			if len(data) < (p.cfg.PDOutBits+7)/8 {
				continue
			}
			src = data
		}
		v := ch.value(src)
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			st.Values[ch.ID], st.Engineering[ch.ID] = v, ch.engineering(v)
		}
	}
	return st
}

// portKey names a running port: a station's port number.
func portKey(station string, port int) string { return station + "/" + strconv.Itoa(port) }

func (r *rig) iolinkPort(station, number string) (*iolinkPort, error) {
	n, err := strconv.Atoi(number)
	if err != nil {
		return nil, fmt.Errorf("invalid IO-Link port %q", number)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	p := r.iolink[portKey(station, n)]
	if p == nil {
		return nil, fmt.Errorf("%w %d of %q", errNoIOLinkPort, n, station)
	}
	return p, nil
}

func (r *rig) updateIOLinkPort(station, number string, u IOLinkDeviceUpdate) error {
	p, err := r.iolinkPort(station, number)
	if err != nil {
		return err
	}
	return p.update(u)
}

func (r *rig) iolinkStates() []IOLinkPortState {
	r.mu.Lock()
	ports := make([]*iolinkPort, 0, len(r.iolink))
	for _, p := range r.iolink {
		ports = append(ports, p)
	}
	r.mu.Unlock()
	states := make([]IOLinkPortState, 0, len(ports))
	for _, p := range ports {
		states = append(states, p.state())
	}
	sort.Slice(states, func(i, j int) bool {
		return states[i].Station < states[j].Station || states[i].Station == states[j].Station && states[i].Port < states[j].Port
	})
	return states
}
