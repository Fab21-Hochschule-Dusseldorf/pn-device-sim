package main

// Parameters: a submodule's parameter records as the GSDML file describes them, decoded from the
// bytes the PLC wrote (or, until it writes them, the file's defaults): every parameter with its
// value, the value's meaning and its place in the file's menus.

import (
	"cmp"
	"encoding/binary"
	"encoding/hex"
	"math"
	"strconv"

	"github.com/otfabric/go-profinet/gsdml"
)

// Param is one parameter of a record.
type Param struct {
	ID    string   `json:"id,omitempty"`
	Name  string   `json:"name"`
	Menu  []string `json:"menu,omitempty"` // the menus it is in, outermost first
	Type  string   `json:"type"`
	Value any      `json:"value"`          // a number; a string for octet and visible strings
	Text  string   `json:"text,omitempty"` // what the value means, from the file's value list

	ranged bool // its value list holds ranges: it sets a channel's range
}

// Record is a parameter record of a submodule.
type Record struct {
	Index   uint16  `json:"index"`
	Name    string  `json:"name"`
	Written bool    `json:"written"` // the PLC wrote it (else: the file's defaults)
	Data    string  `json:"data"`    // hex
	Params  []Param `json:"params"`
}

// SubParams are a plugged submodule's records.
type SubParams struct {
	Slot    uint16   `json:"slot"`
	Subslot uint16   `json:"subslot"`
	Module  string   `json:"module"`
	Records []Record `json:"records"`
}

// recordDefs are the parameter records of every submodule of the file's modules, by module and
// submodule ident number.
func recordDefs(doc *gsdml.Document) map[[2]uint32][]*gsdml.ParameterRecordDataItem {
	return recordsOf(virtualSubmodules(doc))
}

// recordsOf are submodules' parameter records.
func recordsOf(vss map[[2]uint32]*gsdml.VirtualSubmoduleItem) map[[2]uint32][]*gsdml.ParameterRecordDataItem {
	out := map[[2]uint32][]*gsdml.ParameterRecordDataItem{}
	for k, vs := range vss {
		if vs.RecordDataList != nil {
			out[k] = vs.RecordDataList.ParameterRecordDataItems
		}
	}
	return out
}

// rangedItems are the value items whose values name ranges ("Current 4..20 mA").
func rangedItems(texts map[string]map[string]string) map[string]bool {
	out := map[string]bool{}
	for id, vals := range texts {
		for _, t := range vals {
			if s, ok := rangeOf(t); ok && s.Kind != "off" {
				out[id] = true
				break
			}
		}
	}
	return out
}

// valueTexts are the file's value lists: per value item, the text of each value.
func valueTexts(doc *gsdml.Document) map[string]map[string]string {
	out := map[string]map[string]string{}
	vl := doc.ProfileBody.ApplicationProcess.ValueList
	if vl == nil {
		return out
	}
	for _, vi := range vl.ValueItems {
		if vi.Assignments == nil {
			continue
		}
		m := map[string]string{}
		for _, a := range vi.Assignments.Assigns {
			m[a.Content] = doc.Text(a.TextID)
		}
		out[vi.ID] = m
	}
	return out
}

// menus are the menu paths of a record's parameters, by parameter ID.
func menus(doc *gsdml.Document, ml *gsdml.MenuList) map[string][]string {
	out := map[string][]string{}
	if ml == nil {
		return out
	}
	items := map[string]*gsdml.MenuItem{}
	referenced := map[string]bool{}
	for _, mi := range ml.MenuItems {
		items[mi.ID] = mi
		for _, r := range mi.MenuRefs {
			referenced[r.MenuTarget] = true
		}
	}
	var walk func(mi *gsdml.MenuItem, path []string, depth int)
	walk = func(mi *gsdml.MenuItem, path []string, depth int) {
		if depth > 16 { // (a file's menus referring to each other in a circle)
			return
		}
		if mi.Name != nil {
			path = append(path[:len(path):len(path)], doc.Text(mi.Name.TextID))
		}
		for _, p := range mi.ParameterRefs {
			if _, ok := out[p.ParameterTarget]; !ok {
				out[p.ParameterTarget] = path
			}
		}
		for _, r := range mi.MenuRefs {
			if sub := items[r.MenuTarget]; sub != nil {
				walk(sub, path, depth+1)
			}
		}
	}
	for _, mi := range ml.MenuItems {
		if !referenced[mi.ID] {
			walk(mi, nil, 0)
		}
	}
	return out
}

// decodeRecord reads a record's parameters from its bytes. Parameters the file marks invisible,
// and those the bytes do not hold, are left out.
func decodeRecord(doc *gsdml.Document, def *gsdml.ParameterRecordDataItem, data []byte, texts map[string]map[string]string, ranged map[string]bool) []Param {
	paths := menus(doc, def.MenuList)
	out := []Param{}
	for _, r := range def.Refs {
		if !gsdml.ParseBool(r.Visible, true) {
			continue
		}
		v, ok := refValue(r, data)
		if !ok {
			continue
		}
		p := Param{ID: r.ID, Name: doc.Text(r.TextID), Type: r.DataType, Value: v, Menu: paths[r.ID], ranged: ranged[r.ValueItemTarget]}
		if t, ok := texts[r.ValueItemTarget]; ok {
			p.Text = t[valueString(v)]
		}
		out = append(out, p)
	}
	return out
}

func valueString(v any) string {
	switch x := v.(type) {
	case int64:
		return strconv.FormatInt(x, 10)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case string:
		return x
	}
	return ""
}

// refValue reads one parameter (big-endian, as PROFINET has it). Bits count from the least
// significant bit of the byte at ByteOffset; a bit area wider than its byte from that of the
// 16-bit word there.
func refValue(r *gsdml.Ref, b []byte) (any, bool) {
	off, err := strconv.Atoi(r.ByteOffset)
	if err != nil || off < 0 {
		return nil, false
	}
	bit, _ := strconv.Atoi(r.BitOffset)
	need := func(n int) bool { return off+n <= len(b) }
	switch r.DataType {
	case "Bit":
		if !need(1) || bit < 0 || bit > 7 {
			return nil, false
		}
		return int64(b[off]>>bit) & 1, true
	case "BitArea":
		n, err := strconv.Atoi(cmp.Or(r.BitLength, "1")) // (published files leave it out: one bit, as go-profinet takes it)
		if err != nil || n < 1 || n > 15 || bit < 0 || bit+n > 16 {
			return nil, false
		}
		var w uint32
		if bit+n <= 8 {
			if !need(1) {
				return nil, false
			}
			w = uint32(b[off])
		} else {
			if !need(2) {
				return nil, false
			}
			w = uint32(binary.BigEndian.Uint16(b[off:]))
		}
		return int64(w>>bit) & (1<<n - 1), true
	case "Unsigned8", "Integer8", "Unsigned16", "Integer16", "Unsigned32", "Integer32", "Float32":
		n := 4
		switch r.DataType {
		case "Unsigned8", "Integer8":
			n = 1
		case "Unsigned16", "Integer16":
			n = 2
		}
		if !need(n) {
			return nil, false
		}
		x, _ := readNumber(r.DataType, b[off:off+n])
		if r.DataType == "Float32" {
			if math.IsNaN(x) || math.IsInf(x, 0) {
				return strconv.FormatFloat(x, 'g', -1, 64), true // (no JSON number)
			}
			return x, true
		}
		return int64(x), true
	case "OctetString", "VisibleString":
		n, err := strconv.Atoi(r.Length)
		if err != nil || n < 1 || !need(n) {
			return nil, false
		}
		if r.DataType == "VisibleString" {
			return string(b[off : off+n]), true
		}
		return hex.EncodeToString(b[off : off+n]), true
	}
	return nil, false
}
