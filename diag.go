package main

// Diagnoses: a channel's fault raised on purpose (a wire break, a short circuit, an overflow, ...)
// reaches the PLC as a real channel diagnosis alarm, and goes again when cleared: to test how a
// PLC program reacts to faults without causing them.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"github.com/otfabric/go-profinet/device"
	"strings"
	"time"

	"github.com/otfabric/go-profinet"
	"github.com/otfabric/go-profinet/pnio"
)

// faults are the channel error types by the names the API and the page use (IEC 61158-6-10).
var faults = []struct {
	name string
	typ  uint16
}{
	{"short circuit", pnio.ChannelErrShortCircuit},
	{"undervoltage", pnio.ChannelErrUndervoltage},
	{"overvoltage", pnio.ChannelErrOvervoltage},
	{"overload", pnio.ChannelErrOverload},
	{"overtemperature", pnio.ChannelErrOvertemp},
	{"wire break", pnio.ChannelErrLineBreak},
	{"upper limit exceeded", pnio.ChannelErrUpperLimit},
	{"lower limit exceeded", pnio.ChannelErrLowerLimit},
	{"error", pnio.ChannelErrError},
}

func faultName(t uint16) string {
	for _, f := range faults {
		if f.typ == t {
			return f.name
		}
	}
	return fmt.Sprintf("error type 0x%04X", t)
}

func faultType(name string) (uint16, error) {
	for _, f := range faults {
		if strings.EqualFold(f.name, name) {
			return f.typ, nil
		}
	}
	return 0, fmt.Errorf("fault %q: one of %s", name, strings.Join(faultNames(), ", "))
}

// Diag is a diagnosis a station reports.
type Diag struct {
	Channel string `json:"channel,omitempty"` // the channel's ID; empty for the whole submodule
	Slot    uint16 `json:"slot"`
	Subslot uint16 `json:"subslot"`
	Number  uint16 `json:"number"` // the PROFINET channel number (0x8000: the submodule)
	Fault   string `json:"fault"`
}

// DiagRequest raises (on) or clears a fault of a channel, by its ID.
type DiagRequest struct {
	Channel string `json:"channel"`
	Fault   string `json:"fault"`
	On      bool   `json:"on"`
}

// errAlarm marks a change the station took whose alarm the PLC did not acknowledge.
var errAlarm = errors.New("the station took the change, but the PLC did not acknowledge its alarm")

// diagnose raises or clears a fault of an input or output channel. The PLC gets a diagnosis
// alarm when it is connected; without a connection the diagnosis is kept for the next one.
func (s *station) diagnose(ctx context.Context, q DiagRequest) error {
	typ, err := faultType(q.Fault)
	if err != nil {
		return err
	}
	var c *Channel
	for _, ch := range s.layout() {
		if ch.ID == q.Channel {
			c = &ch
			break
		}
	}
	if c == nil {
		return fmt.Errorf("station %q has no channel %q", s.name, q.Channel)
	}
	dir := pnio.ChanDirInput
	if c.Dir == "out" {
		dir = pnio.ChanDirOutput
	}
	number := uint16(c.N)
	s.diagMu.Lock() // (one change at a time: a fault is raised once)
	defer s.diagMu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second) // (the PLC's acknowledgement may take its AR's alarm timeout; a client leaving ends the wait)
	defer cancel()
	for _, d := range s.dev.Diagnoses(c.Slot, c.Subslot) {
		if d.ChannelNumber != number || d.ErrorType != typ {
			continue
		}
		if d.ChannelProperties&pnio.ChanDirInOut != dir {
			// (go-profinet keeps one fault per channel number and type of a submodule: the input's and
			// the output's channel n cannot have the same one at once)
			return fmt.Errorf("channel %s: the %s channel %d of this submodule has %q already, and the station keeps one such fault per channel number", q.Channel, map[bool]string{true: "output", false: "input"}[dir == pnio.ChanDirInput], number, faultName(typ))
		}
		if q.On {
			return nil // (raised already)
		}
	}
	if q.On {
		err = s.dev.AddDiagnosis(ctx, c.Slot, c.Subslot, pnio.DiagnosisItem{ChannelNumber: number, ChannelProperties: dir, ErrorType: typ})
	} else if err = s.dev.RemoveDiagnosis(ctx, c.Slot, c.Subslot, number, typ); errors.Is(err, profinet.ErrNotFound) {
		return fmt.Errorf("channel %s has no %q", q.Channel, faultName(typ))
	}
	if errors.Is(err, profinet.ErrNotFound) {
		return fmt.Errorf("channel %s: %w", q.Channel, err) // (nothing recorded)
	}
	noPLC := errors.Is(err, profinet.ErrInvalidState) // (no PLC connected: kept, and reported with the station's diagnoses)
	if noPLC {
		err = nil
	}
	changed()
	emit(map[string]any{"event": "diagnosis", "station": s.name, "channel": q.Channel, "fault": faultName(typ), "on": q.On, "acknowledged": err == nil && !noPLC, "connected": !noPLC})
	if err != nil {
		return fmt.Errorf("%w: %v", errAlarm, err)
	}
	return nil
}

// faultNames are the faults a channel can have, by name.
func faultNames() []string {
	var out []string
	for _, f := range faults {
		out = append(out, f.name)
	}
	return out
}

// diagnoses are the faults the station reports now (chans: its channels, nil to look them up).
func (s *station) diagnoses(chans []Channel) []Diag {
	out := []Diag{}
	var ids map[[4]uint16]string // (slot, subslot, channel number, direction): made when a fault needs it
	for _, sl := range s.plugged {
		for _, sm := range sl.Module.Submodules {
			for _, d := range s.dev.Diagnoses(sl.Number, sm.Subslot) {
				dg := Diag{Slot: sl.Number, Subslot: sm.Subslot, Number: d.ChannelNumber, Fault: faultName(d.ErrorType)}
				if d.ChannelNumber != 0x8000 {
					if ids == nil {
						ids = s.channelIDs(chans)
					}
					dg.Channel = ids[[4]uint16{sl.Number, sm.Subslot, d.ChannelNumber, d.ChannelProperties & pnio.ChanDirInOut}]
				}
				out = append(out, dg)
			}
		}
	}
	return out
}

// channelIDs are the channels' IDs by slot, subslot, channel number and direction.
func (s *station) channelIDs(chans []Channel) map[[4]uint16]string {
	if chans == nil {
		chans = s.layout()
	}
	ids := map[[4]uint16]string{}
	for _, c := range chans {
		dir := pnio.ChanDirInput
		if c.Dir == "out" {
			dir = pnio.ChanDirOutput
		}
		ids[[4]uint16{c.Slot, c.Subslot, uint16(c.N), dir}] = c.ID
	}
	return ids
}

// AlarmRequest sends a process alarm of a submodule (a module's hardware interrupt: a limit
// crossed, an edge at an input), with an optional alarm item: USI and data as the module's manual
// gives them.
type AlarmRequest struct {
	Slot    uint16 `json:"slot"`
	Subslot uint16 `json:"subslot"`
	USI     uint16 `json:"usi,omitempty"`  // the alarm item's user structure identifier (0..0x7FFF: the manufacturer's)
	Data    string `json:"data,omitempty"` // the alarm item's data, hex
}

// errNoPLC: no PLC is connected to take an alarm.
var errNoPLC = errors.New("no PLC is connected to the submodule")

// processAlarm sends a process alarm to the PLC and waits for its acknowledgement.
func (s *station) processAlarm(ctx context.Context, q AlarmRequest) error {
	data, err := hex.DecodeString(strings.ReplaceAll(q.Data, " ", ""))
	if err != nil {
		return fmt.Errorf("data %q: hex bytes", q.Data)
	}
	if q.USI > 0x7FFF {
		return fmt.Errorf("usi 0x%04X: 0..0x7FFF (the manufacturer's)", q.USI)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	err = s.dev.SendAlarm(ctx, device.Alarm{Type: pnio.AlarmProcess, Slot: q.Slot, Subslot: q.Subslot, HasItem: len(data) > 0 || q.USI != 0, USI: q.USI, Data: data})
	switch {
	case errors.Is(err, profinet.ErrNotFound):
		return fmt.Errorf("station %q has no submodule %d/%d", s.name, q.Slot, q.Subslot)
	case errors.Is(err, profinet.ErrInvalidState):
		return errNoPLC
	}
	emit(map[string]any{"event": "alarm", "station": s.name, "slot": q.Slot, "subslot": q.Subslot, "usi": q.USI, "data": q.Data, "acknowledged": err == nil})
	if err != nil {
		return fmt.Errorf("%w: %v", errAlarm, err)
	}
	return nil
}
