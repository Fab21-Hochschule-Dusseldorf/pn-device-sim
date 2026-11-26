package main

// Channels: a station's IO data as channels with a meaning. A digital channel is a bit; an analog
// one a 16-bit value whose kind and range (current 4..20 mA, voltage +/-10 V, a temperature) come
// from the parameter the PLC set for it, with a scaling between the raw value and the physical
// one. Values are read and set raw, normalized (0..1, or -1..1 for a range around zero) or
// physical.

import (
	"encoding/binary"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// Scale is what an analog channel measures or puts out, and how its raw value maps onto it:
// raw RawLo..RawHi is Lo..Hi in Unit.
type Scale struct {
	Kind  string  `json:"kind"` // digital, current, voltage, temperature, resistance, analog (unknown range), off, raw
	Unit  string  `json:"unit,omitempty"`
	Lo    float64 `json:"lo"`
	Hi    float64 `json:"hi"`
	RawLo float64 `json:"rawLo"`
	RawHi float64 `json:"rawHi"`
	Range string  `json:"range,omitempty"` // the parameter text it comes from ("Current 4..20 mA")
}

// Channel is one channel of a station, with its value.
type Channel struct {
	ID      string `json:"id"` // "slot.subslot.dir.n": n counts the submodule's channels of a direction
	Slot    uint16 `json:"slot"`
	Subslot uint16 `json:"subslot"`
	Dir     string `json:"dir"` // in: the PLC reads it, the simulation sets it; out: the PLC writes it
	N       int    `json:"n"`
	Name    string `json:"name"`
	Type    string `json:"type"` // the data item's type
	Offset  int    `json:"offset"`
	Size    int    `json:"size"`
	Bit     int    `json:"bit,omitempty"` // a digital channel's bit in the item (0: the least significant)
	Scale

	On         *bool    `json:"on,omitempty"`
	Raw        *float64 `json:"raw,omitempty"`
	Normalized *float64 `json:"normalized,omitempty"`
	Physical   *float64 `json:"physical,omitempty"`
	Hex        string   `json:"hex,omitempty"` // a channel of no number type
	Good       bool     `json:"good"`          // an output the PLC marks valid; inputs always
}

// The common convention for 16-bit analog values: the nominal range is 0..27648 (or
// -27648..27648 around zero), a temperature is in tenths of a degree.
// ponytail: one convention for every file; other vendors' scaling comes from a channel's
// configuration ("channels" of a station) until a file shows a pattern worth detecting.
const fullScale = 27648

var (
	reSpan   = regexp.MustCompile(`(?i)([+-]?\d+(?:[.,]\d+)?)\s*(?:mA|µA|uA|mV|V)?\s*(?:\.\.\.?|…|to|bis)\s*\+?([+-]?\d+(?:[.,]\d+)?)\s*(mA|µA|uA|mV|V)\b`)
	reAround = regexp.MustCompile(`(?i)(?:\+/-|±|\+-)\s*(\d+(?:[.,]\d+)?)\s*(mA|µA|uA|mV|V)\b`)
	reTemp   = regexp.MustCompile(`(?i)thermo|\bRTD\b|\bPt\s?\d+|\bNi\s?\d+|\bCu\s?\d+|°C`)
	reOhm    = regexp.MustCompile(`(?i)(\d+(?:[.,]\d+)?)\s*(k?)(?:Ohm|Ω)`)
	reOff    = regexp.MustCompile(`(?i)^\s*(deactivated|disabled|deaktiviert|inactive|inaktiv|off)\s*$`)
	reChan   = regexp.MustCompile(`(?i)(?:\bchannel|\bkanal|\bch\.?|\bkan\.?)\s*(\d+)\b`)
	reOut    = regexp.MustCompile(`(?i)\boutput|\bausgang|\bAQ\b|\bAO\b`)
)

func num(s string) float64 {
	v, _ := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64)
	return v
}

// rangeOf reads a measuring or output range from a parameter's text.
func rangeOf(text string) (Scale, bool) {
	unipolar := func(kind, unit string, lo, hi float64) Scale {
		raw := 0.0
		if lo < 0 {
			raw = -fullScale
		}
		return Scale{Kind: kind, Unit: unit, Lo: lo, Hi: hi, RawLo: raw, RawHi: fullScale, Range: text}
	}
	unitOf := func(u string) string {
		switch strings.ToLower(u) {
		case "ua", "µa":
			return "µA"
		case "ma":
			return "mA"
		case "mv":
			return "mV"
		}
		return "V"
	}
	switch {
	case reOff.MatchString(text):
		return Scale{Kind: "off", Range: text}, true
	case reSpan.MatchString(text):
		m := reSpan.FindStringSubmatch(text)
		u := unitOf(m[3])
		return unipolar(kindOf(u), u, num(m[1]), num(m[2])), true
	case reAround.MatchString(text):
		m := reAround.FindStringSubmatch(text)
		u := unitOf(m[2])
		x := num(m[1])
		return unipolar(kindOf(u), u, -x, x), true
	case reTemp.MatchString(text):
		return Scale{Kind: "temperature", Unit: "°C", Lo: 0, Hi: 1, RawLo: 0, RawHi: 10, Range: text}, true
	case reOhm.MatchString(text):
		m := reOhm.FindStringSubmatch(text)
		x := num(m[1])
		if m[2] != "" {
			x *= 1000
		}
		return unipolar("resistance", "Ω", 0, x), true
	}
	return Scale{}, false
}

// kindOf is the kind of a unit's quantity.
func kindOf(unit string) string {
	switch unit {
	case "A", "mA", "µA":
		return "current"
	case "V", "mV":
		return "voltage"
	case "°C", "°F", "K":
		return "temperature"
	case "Ω":
		return "resistance"
	}
	return "analog"
}

// isAnalog tells the data items read as analog values.
func isAnalog(it Item) bool { return !it.Bits && it.Type == "Integer16" }

// layoutChannels makes a station's channels from its views and parameters, and the
// configuration's overrides of their scaling, and its full scale per slot.
func layoutChannels(views []View, params []SubParams, overrides map[string]Scale, full map[uint16]float64) []Channel {
	byKey := map[string]SubParams{}
	for _, p := range params {
		byKey[key(p.Slot, p.Subslot)] = p
	}
	var out []Channel
	for _, v := range views {
		for _, sub := range v.Subs {
			ranges := rangeParams(byKey[key(v.Slot, sub.Subslot)])
			both := hasAnalog(sub, "in") && hasAnalog(sub, "out")
			for _, dir := range []string{"in", "out"} {
				n, analog := 0, 0
				var items []Item
				for _, it := range sub.Items {
					if it.Dir == dir {
						items = append(items, it)
						if isAnalog(it) {
							analog++
						}
					}
				}
				k := 0
				for _, it := range items {
					base := Channel{Slot: v.Slot, Subslot: sub.Subslot, Dir: dir, Type: it.Type, Offset: it.Offset, Size: it.Size}
					switch {
					case it.Bits:
						for b := 0; b < 8*it.Size; b++ {
							c := base
							c.N, c.Bit, c.Kind = n, b, "digital"
							c.Name = it.BitTexts[b]
							if c.Name == "" {
								c.Name = fmt.Sprintf("%s %d", it.Text, it.First+b)
							}
							out = append(out, c)
							n++
						}
						continue
					case isAnalog(it):
						base.Scale = analogScale(ranges, dir, both, k, analog)
						if f := full[v.Slot]; f > 0 && base.Kind != "temperature" && base.Kind != "off" {
							base.RawLo, base.RawHi = base.RawLo*f/fullScale, base.RawHi*f/fullScale
						}
						k++
					default:
						base.Kind = "raw"
					}
					base.N, base.Name = n, it.Text
					out = append(out, base)
					n++
				}
			}
		}
	}
	for i := range out {
		c := &out[i]
		c.ID = fmt.Sprintf("%d.%d.%s.%d", c.Slot, c.Subslot, c.Dir, c.N)
		if o, ok := overrides[c.ID]; ok && c.Kind != "digital" { // (a bit has no scaling: start refuses one)
			if o.Kind == "" {
				o.Kind = kindOf(o.Unit)
			}
			c.Scale = o
		}
	}
	return out
}

type rangeParam struct {
	scale Scale
	ch    int  // the channel number its name or menus name, or -1
	out   bool // it is about an output
}

var unknownRange = Scale{Kind: "analog", Lo: 0, Hi: 1, RawLo: 0, RawHi: fullScale}

// hasAnalog tells whether a submodule has analog channels in a direction.
func hasAnalog(sub Sub, dir string) bool {
	for _, it := range sub.Items {
		if it.Dir == dir && isAnalog(it) {
			return true
		}
	}
	return false
}

// rangeParams are a submodule's range parameters: those whose value list holds ranges (a
// measuring range, an output type), not diagnostics that merely read "disabled", and whose
// value is one (a measuring type reading "Voltage" leaves the range to its range parameter).
func rangeParams(sp SubParams) []rangeParam {
	var out []rangeParam
	for _, r := range sp.Records {
		for _, p := range r.Params {
			if !p.ranged {
				continue
			}
			s, ok := rangeOf(p.Text)
			if !ok {
				continue
			}
			where := p.Name + " / " + strings.Join(p.Menu, " / ")
			rp := rangeParam{scale: s, ch: -1, out: reOut.MatchString(where)}
			if m := reChan.FindStringSubmatch(where); m != nil {
				rp.ch, _ = strconv.Atoi(m[1])
			}
			out = append(out, rp)
		}
	}
	return out
}

// analogScale finds the scaling of the k-th of a submodule's `of` analog channels of a direction:
// the range parameter naming its channel (counted from 0, or from 1 when the parameters name
// channels 1..of and no channel 0), else the k-th range parameter when there is one per channel,
// else an unknown range on the 27648 convention. When the submodule has analog inputs and outputs
// (both), the parameters about outputs go with the outputs, the others with the inputs.
func analogScale(ranges []rangeParam, dir string, both bool, k, of int) Scale {
	var cand []rangeParam
	zero, top := false, -1
	for _, r := range ranges {
		if both && r.out != (dir == "out") {
			continue
		}
		cand = append(cand, r)
		zero = zero || r.ch == 0
		top = max(top, r.ch)
	}
	base := 0
	if !zero && top == of {
		base = 1
	}
	for _, r := range cand {
		if r.ch == k+base {
			return r.scale
		}
	}
	if len(cand) == of && k < len(cand) {
		return cand[k].scale
	}
	return unknownRange
}

// fill gives a channel its value from its submodule's bytes.
func (c *Channel) fill(b []byte, good bool) {
	c.Good = good
	if c.Offset+c.Size > len(b) {
		return
	}
	switch {
	case c.Kind == "digital":
		on := (b[c.Offset+c.Size-1-c.Bit/8]>>(c.Bit%8))&1 == 1
		c.On = &on
		return
	}
	raw, ok := readNumber(c.Type, b[c.Offset:c.Offset+c.Size])
	if !ok || math.IsNaN(raw) || math.IsInf(raw, 0) { // (a Float32 NaN has no JSON number)
		c.Hex = fmt.Sprintf("%x", b[c.Offset:c.Offset+c.Size])
		return
	}
	c.Raw = &raw
	if c.Kind == "raw" || c.Kind == "off" || c.RawHi == c.RawLo {
		return
	}
	if c.Unit != "" {
		p := c.Lo + (raw-c.RawLo)*(c.Hi-c.Lo)/(c.RawHi-c.RawLo)
		c.Physical = &p
	}
	if c.Kind != "temperature" {
		x := (raw - c.RawLo) / (c.RawHi - c.RawLo)
		if c.Lo < 0 { // (a range around zero: -1..1)
			x = 2*x - 1
		}
		c.Normalized = &x
	}
}

// Value is a value to set a channel to: one of on (a digital channel), raw, normalized, physical.
type Value struct {
	On         *bool    `json:"on,omitempty"`
	Raw        *float64 `json:"raw,omitempty"`
	Normalized *float64 `json:"normalized,omitempty"`
	Physical   *float64 `json:"physical,omitempty"`
}

// rawOf turns a value into a channel's raw value.
func (c *Channel) rawOf(v Value) (float64, error) {
	span := c.RawHi - c.RawLo
	switch {
	case v.Raw != nil:
		return *v.Raw, nil
	case v.Physical != nil:
		if c.Unit == "" || c.Hi == c.Lo || span == 0 {
			return 0, fmt.Errorf("channel %s has no physical range: set it raw or normalized", c.ID)
		}
		return c.RawLo + (*v.Physical-c.Lo)*span/(c.Hi-c.Lo), nil
	case v.Normalized != nil:
		if c.Kind == "temperature" || span == 0 {
			return 0, fmt.Errorf("channel %s has no normalized range", c.ID)
		}
		x := *v.Normalized
		if c.Lo < 0 { // (a range around zero: -1..1)
			x = (x + 1) / 2
		}
		return c.RawLo + x*span, nil
	}
	return 0, fmt.Errorf("channel %s: a value is one of raw, normalized, physical", c.ID)
}

func readNumber(typ string, b []byte) (float64, bool) {
	switch typ {
	case "Unsigned8":
		return float64(b[0]), len(b) == 1
	case "Integer8":
		return float64(int8(b[0])), len(b) == 1
	case "Unsigned16":
		return float64(binary.BigEndian.Uint16(b)), len(b) == 2
	case "Integer16":
		return float64(int16(binary.BigEndian.Uint16(b))), len(b) == 2
	case "Unsigned32":
		return float64(binary.BigEndian.Uint32(b)), len(b) == 4
	case "Integer32":
		return float64(int32(binary.BigEndian.Uint32(b))), len(b) == 4
	case "Float32":
		return float64(math.Float32frombits(binary.BigEndian.Uint32(b))), len(b) == 4
	}
	return 0, false
}

// writeNumber encodes a raw value in a data item's type, rounded and clamped to the type's range.
func writeNumber(typ string, x float64) ([]byte, error) {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return nil, fmt.Errorf("%v is no value", x)
	}
	clamp := func(lo, hi float64) float64 { return math.Max(lo, math.Min(hi, math.Round(x))) }
	switch typ {
	case "Unsigned8":
		return []byte{byte(clamp(0, math.MaxUint8))}, nil
	case "Integer8":
		return []byte{byte(int8(clamp(math.MinInt8, math.MaxInt8)))}, nil
	case "Unsigned16":
		return binary.BigEndian.AppendUint16(nil, uint16(clamp(0, math.MaxUint16))), nil
	case "Integer16":
		return binary.BigEndian.AppendUint16(nil, uint16(int16(clamp(math.MinInt16, math.MaxInt16)))), nil
	case "Unsigned32":
		return binary.BigEndian.AppendUint32(nil, uint32(clamp(0, math.MaxUint32))), nil
	case "Integer32":
		return binary.BigEndian.AppendUint32(nil, uint32(int32(clamp(math.MinInt32, math.MaxInt32)))), nil
	case "Float32":
		return binary.BigEndian.AppendUint32(nil, math.Float32bits(float32(x))), nil
	}
	return nil, fmt.Errorf("a %s is set by its bytes (/inputs)", typ)
}
