package main

// A running station: its PROFINET device, the inputs the simulation sets, the outputs the PLC
// writes, the parameter records it wrote, and the state of the PLC's connection.

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/otfabric/go-profinet"
	"github.com/otfabric/go-profinet/dcp"
	"github.com/otfabric/go-profinet/device"
	"github.com/otfabric/go-profinet/gsdml"
	"github.com/otfabric/go-profinet/l2"
	"github.com/otfabric/go-profinet/model"
	"github.com/otfabric/go-profinet/pnio"
)

var outMu sync.Mutex

// emit writes an event as a JSON line to standard output (a log a program can read).
func emit(v map[string]any) {
	outMu.Lock()
	defer outMu.Unlock()
	b, _ := json.Marshal(v)
	os.Stdout.Write(append(b, '\n'))
}

// output is what the PLC last wrote to a submodule, and whether it marked it valid (IOPS good).
type output struct {
	Data string `json:"data"`
	Good bool   `json:"good"`
}

// connection is the state of the PLC's application relationship.
type connection struct {
	State      string  `json:"state"`
	Controller string  `json:"controller,omitempty"`
	CycleMs    float64 `json:"cycleMs,omitempty"`
	Timing     *timing `json:"timing,omitempty"`
	Gaps       *gapsMs `json:"gaps,omitempty"` // since the connection started (on a real interface)
}

// gapsMs are the longest gaps between two cyclic frames of a connection, in milliseconds: the
// PLC's outputs as they reached the station, the station's inputs as they left it. A gap near the
// data hold time ends the connection; the side whose gap grew is the late one.
type gapsMs struct {
	PLC     float64 `json:"plc"`
	Station float64 `json:"station"`
}

// timing is how often the PLC sends its outputs and how long the station waits for them, as the
// PLC asked for it when it connected.
type timing struct {
	SendClockMs    float64 `json:"sendClockMs"`
	ReductionRatio uint16  `json:"reductionRatio"`
	CycleMs        float64 `json:"cycleMs"` // send clock × reduction ratio
	WatchdogFactor uint16  `json:"watchdogFactor"`
	DataHoldFactor uint16  `json:"dataHoldFactor"`
	DataHoldMs     float64 `json:"dataHoldMs"` // data hold factor × cycle: the longest gap the station accepts
}

func timingOf(ar device.ARInfo) *timing {
	if ar.ReductionRatio == 0 {
		return nil
	}
	clock := float64(ar.SendClockFactor) * 0.03125
	cycle := clock * float64(ar.ReductionRatio)
	return &timing{clock, ar.ReductionRatio, cycle, ar.WatchdogFactor, ar.DataHoldFactor, cycle * float64(ar.DataHoldFactor)}
}

// loss is the last time the PLC's connection ended abnormally, why, and what helps.
type loss struct {
	At      time.Time `json:"at"`
	Reason  string    `json:"reason"`
	Measure string    `json:"measure,omitempty"`
	Count   int       `json:"count"` // since First
	First   time.Time `json:"first"`
	Gaps    *gapsMs   `json:"gaps,omitempty"` // up to the end
}

// measure is what helps against a connection's abnormal end; "" for an end that is normal (the
// PLC released it, stopped or reconnected).
func measure(r pnio.AbortReason, t *timing, g *gapsMs) (string, bool) {
	switch r {
	case 0, pnio.AbortUser, pnio.AbortRerun, pnio.AbortDeactivated, pnio.AbortRemoved, pnio.AbortDCPNameChanged, pnio.AbortDCPReset:
		return "", false
	case pnio.AbortConsumerDHT:
		if t != nil && g != nil && g.PLC > 0 && g.PLC < 0.75*t.DataHoldMs { // (they came in time until then: the gap that ended it is not among them)
			return fmt.Sprintf("The PLC's outputs stayed away, after they had come in time (the longest gap until then %g ms, the data hold time %g ms). Either the PLC stopped sending (it was stopped or got a download, or the network was cut), or it stalled once (a busy PC, a virtual machine): then raise the reduction ratio or the watchdog factor in the PLC's configuration of this device.", g.PLC, t.DataHoldMs), true
		}
		now := ""
		if t != nil {
			now = fmt.Sprintf(" (now %g ms × %d = %g ms cycle, × %d = %g ms)", t.SendClockMs, t.ReductionRatio, t.CycleMs, t.DataHoldFactor, t.DataHoldMs)
		}
		return "The PLC's outputs stayed away for longer than the data hold time" + now + ". In the PLC's configuration of this device, raise the reduction ratio or the watchdog factor: a PLC in a virtual machine or on a busy PC needs some 40 ms or more.", true
	case pnio.AbortCMITimeout:
		return "The PLC did not finish setting up the connection in time. Check that its application runs, and the network between it and the station.", true
	case pnio.AbortAlarmOpen, pnio.AbortAlarmSend, pnio.AbortAlarmAckSend, pnio.AbortAlarmInd, pnio.AbortAlarmDataTooLong:
		return "The alarm exchange with the PLC failed. Check the network between it and the station for lost frames.", true
	}
	return "", true
}

type station struct {
	name      string
	mac       string // its MAC address
	m         *model.Device
	plugged   []model.Slot // the slots, with the head module's as slot 0
	views     []View
	dev       *device.Device
	doc       *gsdml.Document
	defs      map[string][]*gsdml.ParameterRecordDataItem // by "slot.subslot"
	texts     map[string]map[string]string                // the file's value lists
	ranged    map[string]bool                             // its value items that name ranges
	overrides map[string]Scale
	full      map[uint16]float64         // a module's full scale, by slot
	own       bool                       // it has an address (and MAC) of its own, not the interface's
	port      *vport                     // its port on a real interface (nil: the demo network), which measures the gaps
	keep      func(func(*StationConfig)) // writes a permanent DCP Set into the rig (nil: nowhere)

	mu          sync.Mutex
	in          map[string][]byte // by "slot.subslot"
	iolinkSlots map[string]bool   // inputs owned by simulated IO-Link devices
	out         map[string]output
	records     map[string]string // the parameter records the PLC wrote, hex by "slot.subslot.index"
	conn        connection
	frames      [2]uint16 // the connection's cyclic FrameIDs: the PLC's outputs, the station's inputs
	lost        *loss     // the last abnormal end of the PLC's connection
	notice      string    // what the station refused the PLC (an address it cannot take)
	signal      time.Time // the last DCP Signal: a real device flashes its LEDs then
	chans       []Channel // without values: they come from in and out
	dirty       bool      // a record was written: the channels' ranges may have changed

	relayoutMu sync.Mutex // one relayout at a time, so that the last one stored is the newest
	diagMu     sync.Mutex // one fault raised or cleared at a time
}

func key(slot, subslot uint16) string { return fmt.Sprintf("%d.%d", slot, subslot) }

type handler struct {
	device.NopHandler
	s *station
}

func (h handler) StateChanged(ar device.ARInfo, from, to device.ARState) {
	h.s.mu.Lock()
	if from == device.ARStateNone && to != device.ARStateClosed && ar.OutputFrameID != 0 { // (a new connection, not a supervisor's)
		h.s.frames = [2]uint16{ar.OutputFrameID, ar.InputFrameID}
		if h.s.port != nil {
			h.s.port.rx.reset(ar.OutputFrameID)
			h.s.port.tx.reset(ar.InputFrameID)
		}
	}
	h.s.conn = connection{State: to.String()}
	if to == device.ARStateData {
		h.s.notice = "" // (connected: what it refused is no longer in the way)
	}
	if to != device.ARStateClosed {
		h.s.conn.Controller = ar.ControllerName
		if ar.ControllerAddr != nil {
			h.s.conn.Controller += " " + ar.ControllerAddr.String()
		}
		h.s.conn.CycleMs = float64(ar.CycleNanos) / 1e6
		h.s.conn.Timing = timingOf(ar)
	} else if m, bad := measure(ar.CloseReason, timingOf(ar), h.s.gapsLocked()); bad && from != device.ARStateNone {
		l := loss{At: time.Now(), Reason: ar.CloseReason.String(), Measure: m, Count: 1, Gaps: h.s.gapsLocked()}
		l.First = l.At
		if h.s.lost != nil {
			l.Count, l.First = h.s.lost.Count+1, h.s.lost.First
		}
		h.s.lost = &l
	}
	h.s.mu.Unlock()
	changed()
	emit(map[string]any{"event": "state", "station": h.s.name, "from": from.String(), "to": to.String(), "controller": ar.ControllerName})
}

// Signal is a DCP Signal (an engineering tool's "flash the LED", to find a device on the
// network): the page flashes the station's LED.
func (h handler) Signal() {
	h.s.mu.Lock()
	h.s.signal = time.Now()
	h.s.mu.Unlock()
	changed()
	emit(map[string]any{"event": "signal", "station": h.s.name})
}

func (h handler) NameChanged(name string, permanent bool) {
	changed()
	emit(map[string]any{"event": "name", "station": h.s.name, "name": name, "permanent": permanent})
	if permanent {
		h.s.remember(func(sc *StationConfig) { sc.Name = name })
	}
}

func (h handler) IPChanged(ip dcp.IPSuite, permanent bool) {
	changed()
	emit(map[string]any{"event": "ip", "station": h.s.name, "ip": ip.String(), "permanent": permanent})
	if permanent && h.s.own { // (a station on the interface's address keeps that one)
		h.s.remember(func(sc *StationConfig) {
			sc.IP = "dcp" // (no address: the PLC sets one)
			if hasAddr(ip.Addr) {
				bits, _ := net.IPMask(ip.Mask.AsSlice()).Size()
				sc.IP = netip.PrefixFrom(ip.Addr, bits).String()
			}
		})
	}
}

// remember keeps a permanent DCP Set in the rig, as a real device keeps it across a restart. A
// station with a MAC of its own keeps that too: the MAC made from its name would change with it.
func (s *station) remember(change func(*StationConfig)) {
	if s.keep == nil {
		return
	}
	go s.keep(func(sc *StationConfig) { // (not on go-profinet's goroutine: the rig may be restarting it)
		change(sc)
		if s.own && sc.MAC == "" {
			sc.MAC = s.mac
		}
	})
}

func (h handler) WriteRecord(_ context.Context, r device.RecordRequest, data []byte) error {
	k := fmt.Sprintf("%d.%d.%d", r.Slot, r.Subslot, uint16(r.Index))
	h.s.mu.Lock()
	h.s.records[k] = hex.EncodeToString(data)
	h.s.dirty = true // (a range may have changed: the channels are laid out anew when next shown)
	h.s.mu.Unlock()
	changed()
	emit(map[string]any{"event": "record", "station": h.s.name, "slot": r.Slot, "subslot": r.Subslot, "index": uint16(r.Index), "data": hex.EncodeToString(data)})
	return nil // (every parameter record is taken: the simulation has no hardware to set)
}

// ResetToFactory forgets the parameter records the PLC wrote (go-profinet resets its own), so the
// page shows the file's defaults and the ranges they give again.
func (h handler) ResetToFactory(mode uint16) dcp.BlockError {
	// (the modes resetting application data, read as go-profinet reads them: bit 0 aside)
	if m := mode >> 1; m == dcp.ResetApplicationData>>1 || m >= dcp.ResetEngineering>>1 {
		h.s.mu.Lock()
		clear(h.s.records)
		h.s.dirty = true
		h.s.mu.Unlock()
		changed()
	}
	if mode>>1 >= 2 { // (communication parameters too: go-profinet forgets the name, and sets no address)
		h.s.remember(func(sc *StationConfig) { sc.Name = "" })
	}
	emit(map[string]any{"event": "reset", "station": h.s.name, "mode": mode})
	return dcp.BlockErrorNone
}

// ReadRecord serves the records go-profinet leaves to the application: APIData (the device's APIs,
// read by an engineering tool's scan; only API 0 here). Every other one is refused, and reported.
func (h handler) ReadRecord(_ context.Context, r device.RecordRequest) ([]byte, error) {
	if r.Index == pnio.IndexAPIData {
		// BlockType 0x001A, BlockLength 8, version 1.0, NumberOfAPIs 1, API 0
		return []byte{0x00, 0x1A, 0x00, 0x08, 0x01, 0x00, 0x00, 0x01, 0, 0, 0, 0}, nil
	}
	emit(map[string]any{"event": "read refused", "station": h.s.name, "slot": r.Slot, "subslot": r.Subslot, "index": fmt.Sprintf("0x%04X", uint16(r.Index))})
	return nil, device.RecordError(pnio.RWInvalidIndex, 0)
}

// start builds a station and starts its device on a port; it runs until ctx ends. applyIP takes
// a DCP Set of the station's address (an error refuses it).
func start(ctx context.Context, sc StationConfig, mux *l2.Mux, lp device.ListenPacketFunc, ip dcp.IPSuite, applyIP func(dcp.IPSuite, bool) error, keep func(func(*StationConfig))) (*station, error) {
	b, err := build(sc)
	if err != nil {
		return nil, err
	}
	m := b.m
	s := &station{name: sc.key, own: sc.IP != "", keep: keep, mac: mux.HardwareAddr().String(), m: m, views: b.views, doc: b.doc, defs: b.defs, texts: valueTexts(b.doc), overrides: sc.Channels,
		in: map[string][]byte{}, out: map[string]output{}, records: map[string]string{}, conn: connection{State: device.ARStateNone.String()}}
	s.plugged = append([]model.Slot{{Number: 0, Module: m.DAP}}, m.Slots...)
	s.ranged = rangedItems(s.texts)
	kinds := map[string]string{}
	for k, f := range sc.FullScale {
		n, err := strconv.ParseUint(k, 10, 16)
		if err != nil || !slices.ContainsFunc(s.plugged, func(sl model.Slot) bool { return uint64(sl.Number) == n }) {
			return nil, fmt.Errorf("station %q has no slot %q to give a full scale", sc.key, k)
		}
		if !(f >= 1 && f <= 32767) {
			return nil, fmt.Errorf("station %q: full scale %g of slot %s: 1..32767", sc.key, f, k)
		}
		if s.full == nil {
			s.full = map[uint16]float64{}
		}
		s.full[uint16(n)] = f
	}
	for _, c := range layoutChannels(s.views, s.params(), nil, nil) {
		kinds[c.ID] = c.Kind
	}
	for id, o := range sc.Channels {
		k, ok := kinds[id]
		switch {
		case !ok:
			return nil, fmt.Errorf("station %q has no channel %q to scale", sc.key, id)
		case k == "digital":
			return nil, fmt.Errorf("station %q: channel %s is digital, it has no scaling", sc.key, id)
		case o.Kind == "digital":
			return nil, fmt.Errorf("station %q: a scaling cannot make channel %s digital", sc.key, id)
		}
	}
	s.relayout()
	s.dev, err = device.New(device.Config{
		Model: m, Mux: mux, StationName: sc.Name, IP: ip, ListenPacket: lp, Handler: handler{s: s},
		// the data hold time from the PLC's first output frame: a soft PLC, its application
		// just started, sends its first outputs well after the connection is up
		HoldFromFirstFrame: true,
		// a PLC may connect with an AR of a system redundant set (IOCARSR with an SRInfoBlock) even
		// to a single device: one did to a remote I/O head of a second manufacturer
		SystemRedundancy: &device.SRConfig{},
		Logger:           profinet.NewStdLogger(nil), // (diagnostics on standard error)
		ApplyIP: func(ip dcp.IPSuite, permanent bool) error {
			err := applyIP(ip, permanent)
			if err != nil { // (go-profinet reports a Set it takes through IPChanged)
				s.mu.Lock()
				s.notice = err.Error()
				s.mu.Unlock()
				changed()
				emit(map[string]any{"event": "refused", "station": s.name, "error": err.Error()})
			}
			return err
		},
	})
	if err != nil {
		return nil, fmt.Errorf("station %q: %w", sc.key, err)
	}
	// Inputs start as zeros the PLC may use ("good"), not as a missing value.
	for _, sl := range s.plugged {
		for _, sm := range sl.Module.Submodules {
			_ = s.dev.SetInput(sl.Number, sm.Subslot, make([]byte, sm.InputLen), pnio.IOxSGood)
			if sm.InputLen > 0 { // (only submodules with inputs take writes)
				s.in[key(sl.Number, sm.Subslot)] = make([]byte, sm.InputLen)
			}
		}
	}
	go s.pollOutputs(ctx)
	return s, nil
}

// write is a change to a submodule's inputs.
type write struct {
	slot, subslot uint16
	fn            func([]byte) error
}

// bytesAt writes data into a submodule's inputs at an offset.
func bytesAt(slot, subslot uint16, offset int, data []byte) write {
	return write{slot, subslot, func(b []byte) error {
		if offset < 0 || offset+len(data) > len(b) {
			return fmt.Errorf("slot %d.%d: %d bytes at %d do not fit its %d input bytes", slot, subslot, len(data), offset, len(b))
		}
		copy(b[offset:], data)
		return nil
	}}
}

// bitAt sets or clears bit `bit` (0: the least significant) of the data item of `size` bytes at
// `offset` of a submodule's inputs.
func bitAt(slot, subslot uint16, offset, size, bit int, on bool) write {
	return write{slot, subslot, func(b []byte) error {
		if bit < 0 || bit >= 8*size || offset < 0 || offset+size > len(b) {
			return fmt.Errorf("slot %d.%d: no input bit %d of %d bytes at %d", slot, subslot, bit, size, offset)
		}
		i := offset + size - 1 - bit/8
		if on {
			b[i] |= 1 << (bit % 8)
		} else {
			b[i] &^= 1 << (bit % 8)
		}
		return nil
	}}
}

// apply makes writes to the inputs: all of them, or none when one fails. The writes to one
// submodule reach the device together.
func (s *station) apply(ws ...write) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	type sub struct {
		slot, subslot uint16
		b             []byte
	}
	next := map[string]*sub{}
	var order []*sub
	for _, w := range ws {
		k := key(w.slot, w.subslot)
		n, ok := next[k]
		if !ok {
			cur, ok := s.in[k]
			if !ok {
				return fmt.Errorf("no inputs in slot %d.%d", w.slot, w.subslot)
			}
			n = &sub{w.slot, w.subslot, bytes.Clone(cur)}
			next[k] = n
			order = append(order, n)
		}
		if err := w.fn(n.b); err != nil {
			return err
		}
	}
	defer changed()
	for _, n := range order {
		s.in[key(n.slot, n.subslot)] = n.b
		if err := s.dev.SetInput(n.slot, n.subslot, bytes.Clone(n.b), pnio.IOxSGood); err != nil {
			return err
		}
	}
	return nil
}

// pollOutputs takes the PLC's outputs every 10 ms until ctx ends, reporting each change.
func (s *station) pollOutputs(ctx context.Context) {
	t := time.NewTicker(10 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		for _, sl := range s.plugged {
			for _, sm := range sl.Module.Submodules {
				if sm.OutputLen == 0 {
					continue
				}
				data, iops, ok := s.dev.Output(sl.Number, sm.Subslot)
				if !ok {
					continue
				}
				o := output{Data: hex.EncodeToString(data), Good: iops == pnio.IOxSGood}
				k := key(sl.Number, sm.Subslot)
				s.mu.Lock()
				same := s.out[k] == o
				s.out[k] = o
				s.mu.Unlock()
				if !same {
					changed()
					emit(map[string]any{"event": "output", "station": s.name, "slot": sl.Number, "subslot": sm.Subslot, "data": o.Data, "good": o.Good})
				}
			}
		}
	}
}

// State is a station's state as the API and the page show it.
type State struct {
	Conn      connection        `json:"conn"`
	Notice    string            `json:"notice,omitempty"` // what the station refused the PLC
	Lost      *loss             `json:"lost,omitempty"`   // the last abnormal end of the PLC's connection
	MAC       string            `json:"mac"`
	Name      string            `json:"name"` // the station name the device has now (a PLC may set it)
	IP        string            `json:"ip"`
	In        map[string]string `json:"in"` // hex by "slot.subslot"
	Out       map[string]output `json:"out"`
	Records   map[string]string `json:"records"`
	Channels  []Channel         `json:"channels"`
	Diagnoses []Diag            `json:"diagnoses"`        // the faults it reports
	Signal    int64             `json:"signal,omitempty"` // the last DCP Signal, in Unix milliseconds: the page flashes the station's LED for 3 s
}

// gapsLocked are the connection's longest gaps so far (s.mu held); nil without a measurement.
func (s *station) gapsLocked() *gapsMs {
	if s.port == nil || s.frames[0] == 0 {
		return nil
	}
	ms := func(d time.Duration) float64 { return math.Round(float64(d)/1e5) / 10 } // (0.1 ms)
	return &gapsMs{ms(s.port.rx.longest(s.frames[0])), ms(s.port.tx.longest(s.frames[1]))}
}

func (s *station) state() State {
	chans := s.layout()
	diags := s.diagnoses(chans)
	s.mu.Lock()
	defer s.mu.Unlock()
	st := State{Diagnoses: diags, Conn: s.conn, Lost: s.lost, Notice: s.notice, Signal: unixMilli(s.signal), MAC: s.mac, Name: s.dev.StationName(), IP: addrString(s.dev.IP().Addr), In: map[string]string{}, Out: map[string]output{}, Records: map[string]string{}}
	if st.Conn.Timing != nil {
		st.Conn.Gaps = s.gapsLocked()
	}
	for k, b := range s.in {
		st.In[k] = hex.EncodeToString(b)
	}
	for k, o := range s.out {
		st.Out[k] = o
	}
	for k, r := range s.records {
		st.Records[k] = r
	}
	st.Channels = make([]Channel, len(chans))
	for i, c := range chans {
		k := key(c.Slot, c.Subslot)
		if c.Dir == "in" {
			c.fill(s.in[k], true)
		} else if o, ok := s.out[k]; ok {
			b, _ := hex.DecodeString(o.Data)
			c.fill(b, o.Good)
		}
		st.Channels[i] = c
	}
	return st
}

// layout is the station's channels (without values), laid out anew first when a record the PLC
// wrote may have changed their ranges.
func (s *station) layout() []Channel {
	s.mu.Lock()
	dirty := s.dirty
	s.mu.Unlock()
	if dirty {
		s.relayout()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.chans // (read only: a relayout replaces the slice)
}

// addrString is an address as the page shows it: nothing for none.
func addrString(a netip.Addr) string {
	if !hasAddr(a) {
		return ""
	}
	return a.String()
}

// relayout makes the station's channels anew from its parameters, unless another one just did.
func (s *station) relayout() {
	s.relayoutMu.Lock()
	defer s.relayoutMu.Unlock()
	s.mu.Lock()
	if s.chans != nil && !s.dirty {
		s.mu.Unlock()
		return
	}
	s.dirty = false // (a record written from here on marks it again)
	s.mu.Unlock()
	ch := layoutChannels(s.views, s.params(), s.overrides, s.full)
	s.mu.Lock()
	s.chans = ch
	s.mu.Unlock()
}

// params decodes the parameter records of the plugged submodules: those the PLC wrote, else
// the file's defaults.
func (s *station) params() []SubParams {
	s.mu.Lock()
	written := make(map[string]string, len(s.records))
	for k, v := range s.records {
		written[k] = v
	}
	s.mu.Unlock()
	var out []SubParams
	for _, sl := range s.plugged {
		for _, sm := range sl.Module.Submodules {
			sp := SubParams{Slot: sl.Number, Subslot: sm.Subslot, Module: sl.Module.Name, Records: []Record{}}
			for _, def := range s.defs[key(sl.Number, sm.Subslot)] {
				idx, err := strconv.ParseUint(def.Index, 0, 16)
				if err != nil {
					continue
				}
				r := Record{Index: uint16(idx)}
				if def.Name != nil {
					r.Name = s.doc.Text(def.Name.TextID)
				}
				var data []byte
				if h, ok := written[fmt.Sprintf("%d.%d.%d", sl.Number, sm.Subslot, idx)]; ok {
					data, _ = hex.DecodeString(h)
					r.Written = true
				} else if mr, ok := sm.Record(pnio.Index(idx)); ok {
					data = mr.Default
				}
				r.Data = hex.EncodeToString(data)
				r.Params = decodeRecord(s.doc, def, data, s.texts, s.ranged)
				sp.Records = append(sp.Records, r)
			}
			out = append(out, sp)
		}
	}
	return out
}

// setChannels sets input channels by ID, each to one of on, raw, normalized, physical.
func (s *station) setChannels(values map[string]Value) error {
	byID := map[string]Channel{}
	for _, c := range s.layout() {
		byID[c.ID] = c
	}
	// Every value is checked before any is set: a refused request changes nothing.
	var writes []write
	for id, v := range values {
		c, ok := byID[id]
		switch {
		case !ok:
			return fmt.Errorf("station %q has no channel %q", s.name, id)
		case c.Dir != "in":
			return fmt.Errorf("channel %s is an output: the PLC sets it", id)
		case s.isIOLinkSlot(c.Slot, c.Subslot):
			return fmt.Errorf("channel %s belongs to an IO-Link device: use /api/iolink/ports", id)
		case c.Kind == "digital":
			if v.On == nil {
				return fmt.Errorf("channel %s is digital: set it with on", id)
			}
			writes = append(writes, bitAt(c.Slot, c.Subslot, c.Offset, c.Size, c.Bit, *v.On))
			continue
		}
		raw, err := c.rawOf(v)
		if err != nil {
			return err
		}
		b, err := writeNumber(c.Type, raw)
		if err != nil {
			return fmt.Errorf("channel %s: %w", id, err)
		}
		writes = append(writes, bytesAt(c.Slot, c.Subslot, c.Offset, b))
	}
	return s.apply(writes...)
}

func (s *station) isIOLinkSlot(slot, subslot uint16) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.iolinkSlots[key(slot, subslot)]
}

func unixMilli(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}
