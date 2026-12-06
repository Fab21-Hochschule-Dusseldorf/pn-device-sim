package main

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/otfabric/go-profinet/device"
	"github.com/otfabric/go-profinet/gsdml"
	"github.com/otfabric/go-profinet/model"
	"github.com/otfabric/go-profinet/pnio"
)

// Ranges as vendors' parameter texts name them become a kind, a unit and a scaling on the common
// 27648 convention (0..27648, -27648..27648 around zero, tenths of a degree).
func TestRangesFromParameterTexts(t *testing.T) {
	for _, c := range []struct {
		text          string
		kind, unit    string
		lo, hi, rawLo float64
		rawHi         float64
	}{
		{"Current (4-wire transducer) 4..20 mA", "current", "mA", 4, 20, 0, 27648},
		{"Voltage +/- 10 V", "voltage", "V", -10, 10, -27648, 27648},
		{"Voltage 1..5 V", "voltage", "V", 1, 5, 0, 27648},
		{"Voltage +/- 80 mV", "voltage", "mV", -80, 80, -27648, 27648},
		{"Current 0..20 mA", "current", "mA", 0, 20, 0, 27648},
		{"Thermocouple type K", "temperature", "°C", 0, 1, 0, 10},
		{"RTD Pt100 Standard", "temperature", "°C", 0, 1, 0, 10},
		{"Resistance 600 Ohm", "resistance", "Ω", 0, 600, 0, 27648},
		{"Deactivated", "off", "", 0, 0, 0, 0},
		{"0 V ... 10 V", "voltage", "V", 0, 10, 0, 27648},
		{"-20 mA ... 20 mA", "current", "mA", -20, 20, -27648, 27648},
		{"4 mA ... 20 mA", "current", "mA", 4, 20, 0, 27648},
		{"Inactive", "off", "", 0, 0, 0, 0},
	} {
		s, ok := rangeOf(c.text)
		if !ok || s.Kind != c.kind || s.Unit != c.unit || s.Lo != c.lo || s.Hi != c.hi || s.RawLo != c.rawLo || s.RawHi != c.rawHi {
			t.Errorf("%q: %+v %v", c.text, s, ok)
		}
	}
	for _, text := range []string{"Use potential group of the left module", "3.2 ms", "50 Hz (60 ms)", "Shutdown"} {
		if s, ok := rangeOf(text); ok {
			t.Errorf("%q read as a range: %+v", text, s)
		}
	}
}

// A channel's range comes from the parameter naming its channel; values convert between raw,
// normalized and physical both ways.
func TestAnalogChannelScaling(t *testing.T) {
	cur, _ := rangeOf("Current 4..20 mA")
	volt, _ := rangeOf("Voltage +/- 10 V")
	ranges := []rangeParam{{cur, 0, false}, {volt, 1, false}}
	if s := analogScale(ranges, "in", false, 1, 4); s.Unit != "V" {
		t.Fatalf("channel 1: %+v", s)
	}
	if s := analogScale(ranges, "in", false, 3, 4); s.Kind != "analog" {
		t.Fatalf("channel 3 without a range: %+v", s)
	}
	if s := analogScale([]rangeParam{{cur, -1, false}, {volt, -1, false}}, "in", false, 1, 2); s.Unit != "V" {
		t.Fatalf("by order: %+v", s)
	}
	// (a file counting its channels from 1)
	if s := analogScale([]rangeParam{{cur, 1, false}, {volt, 2, false}}, "in", false, 0, 2); s.Unit != "mA" {
		t.Fatalf("counted from 1: %+v", s)
	}
	// (a submodule with inputs and outputs: an output's channel 0 is not the input's)
	both := []rangeParam{{volt, 0, false}, {cur, 0, true}}
	if s := analogScale(both, "out", true, 0, 1); s.Unit != "mA" {
		t.Fatalf("output channel 0: %+v", s)
	}
	if s := analogScale(both, "in", true, 0, 1); s.Unit != "V" {
		t.Fatalf("input channel 0: %+v", s)
	}
	// (an input-only submodule whose range parameters sit in a menu naming outputs)
	if s := analogScale([]rangeParam{{volt, 0, true}}, "in", false, 0, 1); s.Unit != "V" {
		t.Fatalf("input under an outputs menu: %+v", s)
	}
	// (a file counting from 0 without a range parameter for channel 0)
	if s := analogScale([]rangeParam{{cur, 1, false}, {volt, 2, false}}, "in", false, 1, 4); s.Unit != "mA" {
		t.Fatalf("0-based, channel 1: %+v", s)
	}
	if s, _ := rangeOf("0..500 µA"); s.Kind != "current" || s.Unit != "µA" {
		t.Fatalf("µA: %+v", s)
	}
	// (diagnostics reading "Disabled" are no ranges: their value lists name none)
	texts := map[string]map[string]string{"Diag": {"0": "Disabled", "1": "Enabled"}, "Range": {"0": "Deactivated", "515": "Current 4..20 mA"}}
	if r := rangedItems(texts); r["Diag"] || !r["Range"] {
		t.Fatalf("ranged %v", r)
	}
	c := Channel{ID: "3.1.in.0", Type: "Integer16", Size: 2, Scale: cur}
	for _, v := range []struct {
		in  Value
		raw float64
	}{
		{Value{Physical: ptr(12.0)}, 13824},
		{Value{Normalized: ptr(0.25)}, 6912},
		{Value{Raw: ptr(100.0)}, 100},
	} {
		if raw, err := c.rawOf(v.in); err != nil || raw != v.raw {
			t.Errorf("%+v: %v %v", v.in, raw, err)
		}
	}
	b, _ := writeNumber("Integer16", 13824)
	c.fill(b, true)
	if *c.Physical != 12 || *c.Normalized != 0.5 {
		t.Fatalf("filled %+v", c)
	}
	v := Channel{Type: "Integer16", Size: 2, Scale: volt}
	b, _ = writeNumber("Integer16", -13824)
	v.fill(b, true)
	if *v.Physical != -5 || *v.Normalized != -0.5 {
		t.Fatalf("bipolar %+v", v)
	}
	// (a range around zero on a raw range that is not: offset binary)
	ob := Channel{Type: "Unsigned16", Size: 2, Scale: Scale{Kind: "voltage", Unit: "V", Lo: -10, Hi: 10, RawLo: 0, RawHi: 65536}}
	b, _ = writeNumber("Unsigned16", 32768)
	ob.fill(b, true)
	if *ob.Physical != 0 || *ob.Normalized != 0 {
		t.Fatalf("offset binary %+v", ob)
	}
	if raw, _ := ob.rawOf(Value{Normalized: ptr(0.0)}); raw != 32768 {
		t.Fatalf("offset binary normalized 0 is raw %v", raw)
	}
	if b, _ := writeNumber("Integer16", 1e9); int16(uint16(b[0])<<8|uint16(b[1])) != math.MaxInt16 {
		t.Fatalf("not clamped: % x", b)
	}
	if _, err := (&Channel{Scale: Scale{Kind: "analog", RawHi: 27648}}).rawOf(Value{Physical: ptr(1.0)}); err == nil {
		t.Fatal("a physical value for a channel without a unit")
	}
}

// Parameters are read big-endian, bits from the least significant bit of their byte, a bit area
// past its byte from its 16-bit word.
func TestParameterValues(t *testing.T) {
	data := []byte{0x00, 0x02, 0x03, 0x14, 0xA5, 0x5A}
	for _, c := range []struct {
		ref  gsdml.Ref
		want any
	}{
		{gsdml.Ref{DataType: "Unsigned16", ByteOffset: "2"}, int64(0x0314)},
		{gsdml.Ref{DataType: "Bit", ByteOffset: "1", BitOffset: "1"}, int64(1)},
		{gsdml.Ref{DataType: "BitArea", ByteOffset: "4", BitOffset: "4", BitLength: "4"}, int64(0xA)},
		{gsdml.Ref{DataType: "BitArea", ByteOffset: "4", BitOffset: "6", BitLength: "4"}, int64(0xA55A>>6) & 0xF},
		{gsdml.Ref{DataType: "BitArea", ByteOffset: "4", BitOffset: "2"}, int64(1)}, // (no BitLength: one bit)
		{gsdml.Ref{DataType: "Integer8", ByteOffset: "4"}, int64(int8(-0x5B))},
		{gsdml.Ref{DataType: "OctetString", ByteOffset: "4", Length: "2"}, "a55a"},
	} {
		got, ok := refValue(&c.ref, data)
		if !ok || got != c.want {
			t.Errorf("%+v: %v %v, want %v", c.ref, got, ok, c.want)
		}
	}
	if _, ok := refValue(&gsdml.Ref{DataType: "Unsigned16", ByteOffset: "5"}, data); ok {
		t.Error("a value past the record's end")
	}
	if v, ok := refValue(&gsdml.Ref{DataType: "Float32", ByteOffset: "0"}, []byte{0x7F, 0xC0, 0, 0}); !ok || v != "NaN" {
		t.Errorf("a Float32 NaN: %v (no JSON number)", v)
	}
	def := &gsdml.ParameterRecordDataItem{Refs: []*gsdml.Ref{{DataType: "Unsigned8", ByteOffset: "0"}}}
	if ps := decodeRecord(&gsdml.Document{}, def, nil, nil, nil); ps == nil || len(ps) != 0 {
		t.Errorf("a record without bytes: %#v (an empty list, not null, for the page)", ps)
	}
}

func ptr[T any](v T) *T { return &v }

// A head module's port subslots get the file's choice or the configuration's; one neither
// chooses stays empty.
func TestPortsPlugged(t *testing.T) {
	all := []Port{
		{Subslot: 0x8001, ID: "P1 RJ45", Ident: 0xC000, Default: true},
		{Subslot: 0x8001, ID: "P1 FC", Ident: 0xC001},
		{Subslot: 0x8002, ID: "P2 RJ45", Ident: 0xC000},
	}
	var dap model.Module
	if err := plugPorts(&dap, all, nil); err != nil || len(dap.Submodules) != 1 || dap.Submodules[0].IdentNumber != 0xC000 {
		t.Fatalf("defaults: %+v %v", dap.Submodules, err)
	}
	dap = model.Module{}
	if err := plugPorts(&dap, all, map[string]string{"32769": "P1 FC", "32770": "P2 RJ45"}); err != nil || len(dap.Submodules) != 2 || dap.Submodules[0].IdentNumber != 0xC001 {
		t.Fatalf("chosen: %+v %v", dap.Submodules, err)
	}
	if err := plugPorts(&model.Module{}, all, map[string]string{"32769": "P9"}); err == nil {
		t.Fatal("an unknown port submodule was plugged")
	}
}

// A module goes only into the slots its reference allows.
func TestSlotAllowed(t *testing.T) {
	r := &gsdml.ModuleItemRef{AllowedInSlots: "1..32 40"}
	if !slotAllowed(r, 1) || !slotAllowed(r, 40) || slotAllowed(r, 33) || slotAllowed(r, 0) {
		t.Fatal("allowed slots")
	}
	if !slotAllowed(&gsdml.ModuleItemRef{}, 7) || !slotAllowed(&gsdml.ModuleItemRef{FixedInSlots: "3"}, 3) || slotAllowed(&gsdml.ModuleItemRef{FixedInSlots: "3"}, 4) {
		t.Fatal("slots of a reference naming none, or fixed ones")
	}
}

// A port choice names a subslot the head module takes ports in; "" leaves one empty.
func TestPortChoices(t *testing.T) {
	all := []Port{{Subslot: 0x8001, ID: "P1", Ident: 0xC000, Default: true}}
	for _, bad := range []map[string]string{{"0x8001": "P1"}, {"8001": "P1"}, {"32770": "P1"}} {
		if err := plugPorts(&model.Module{}, all, bad); err == nil {
			t.Errorf("%v taken", bad)
		}
	}
	var dap model.Module
	if err := plugPorts(&dap, all, map[string]string{"32769": ""}); err != nil || len(dap.Submodules) != 0 {
		t.Fatalf("left empty: %+v %v", dap.Submodules, err)
	}
	if !inValueList("1..32 40", 40) || inValueList("1..32 40", 33) || inValueList("x", 1) {
		t.Fatal("value lists")
	}
	if inValueList("1..4 9..5", 2) || inValueList("1..70000", 5) {
		t.Fatal("a value list go-profinet cannot read holds nothing")
	}
}

// Paths: a rig without a file resolves against the working folder; a file inside a folder whose
// name starts with two dots is inside it.
func TestPaths(t *testing.T) {
	wd, _ := os.Getwd()
	if got := (&rig{}).resolve("a.xml"); got != filepath.Join(wd, "a.xml") {
		t.Fatalf("resolve without a file: %s", got)
	}
	rr := &rig{}
	rr.setPath("/r/rig.json")
	if got := rr.resolve("g/a.xml"); got != "/r/g/a.xml" {
		t.Fatalf("resolve: %s", got)
	}
	if got := relIfInside("/r", "/r/..vendor.xml"); got != "..vendor.xml" {
		t.Fatalf("inside: %s", got)
	}
	if got := relIfInside("/r", "/x/a.xml"); got != "/x/a.xml" {
		t.Fatalf("outside: %s", got)
	}
}

func TestTimingAndMeasure(t *testing.T) {
	tm := timingOf(device.ARInfo{SendClockFactor: 32, ReductionRatio: 4, WatchdogFactor: 3, DataHoldFactor: 3})
	if tm == nil || tm.CycleMs != 4 || tm.DataHoldMs != 12 {
		t.Fatalf("timing %+v", tm)
	}
	if m, bad := measure(pnio.AbortConsumerDHT, tm, &gapsMs{PLC: 11.5}); !bad || !strings.Contains(m, "= 12 ms") {
		t.Fatalf("data hold, late outputs: %v %q", bad, m)
	}
	// outputs in time until then: a stopped PLC (a download, a cut network) or a single stall
	if m, bad := measure(pnio.AbortConsumerDHT, tm, &gapsMs{PLC: 4.2}); !bad || !strings.Contains(m, "stopped") || !strings.Contains(m, "stalled once") {
		t.Fatalf("data hold, outputs stopped: %v %q", bad, m)
	}
	if m, _ := measure(pnio.AbortConsumerDHT, tm, nil); !strings.Contains(m, "raise") {
		t.Fatalf("data hold, no gaps measured: %q", m)
	}
	if _, bad := measure(pnio.AbortUser, tm, nil); bad {
		t.Fatal("a PLC's own abort is no loss")
	}
	if timingOf(device.ARInfo{}) != nil {
		t.Fatal("timing without a cyclic CR")
	}
}
