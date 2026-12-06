package main

// An IODD (IO Device Description) describes an IO-Link device: its identity and the layout of its
// process data. pn-device-sim reads both to simulate the device behind an IO-Link master port: the
// process data's width chooses the port's submodule, its fields become the port's channels.

import (
	"archive/zip"
	"bytes"
	"cmp"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// IODD is what pn-device-sim takes from a device description.
type IODD struct {
	VendorID   uint16          `json:"vendorId"`
	DeviceID   uint32          `json:"deviceId"`
	VendorName string          `json:"vendorName"`
	DeviceName string          `json:"deviceName"`
	ProductID  string          `json:"productId,omitempty"`
	Variants   []IODDVariant   `json:"variants"` // the process data layouts (the first: the device's default)
	Warnings   []string        `json:"warnings,omitempty"`
	byID       map[string]bool // (the variants by id)
}

// IODDVariant is one process data layout of a device (an IODD may have several, chosen by a
// parameter of the device).
type IODDVariant struct {
	ID       string         `json:"id"`
	InBits   int            `json:"inBits"`
	OutBits  int            `json:"outBits"`
	Channels []IOLinkSignal `json:"channels"` // IDs "in.N" and "out.N": a port prefixes its number
}

// xnode is an XML element with local names only: IODD versions differ in their namespace.
type xnode struct {
	name  string
	attrs map[string]string // "type" for xsi:type
	kids  []*xnode
}

func (n *xnode) kid(name string) *xnode {
	for _, k := range n.kids {
		if k.name == name {
			return k
		}
	}
	return nil
}

func (n *xnode) all(name string) []*xnode {
	var out []*xnode
	for _, k := range n.kids {
		if k.name == name {
			out = append(out, k)
		}
	}
	return out
}

// path follows kids by name; nil when one is missing.
func (n *xnode) path(names ...string) *xnode {
	for _, name := range names {
		if n == nil {
			return nil
		}
		n = n.kid(name)
	}
	return n
}

func parseXML(r io.Reader) (*xnode, error) {
	dec := xml.NewDecoder(r)
	var stack []*xnode
	var root *xnode
	for {
		t, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := t.(type) {
		case xml.StartElement:
			n := &xnode{name: t.Name.Local, attrs: map[string]string{}}
			for _, a := range t.Attr {
				n.attrs[a.Name.Local] = a.Value
			}
			if len(stack) > 0 {
				p := stack[len(stack)-1]
				p.kids = append(p.kids, n)
			} else {
				root = n
			}
			stack = append(stack, n)
		case xml.EndElement:
			stack = stack[:len(stack)-1]
		}
	}
	if root == nil {
		return nil, errors.New("no XML element")
	}
	return root, nil
}

// Parsed IODDs by path, as long as the file is unchanged: the configuration page lists them at
// every redraw, and a vendor's zip has pictures and translations to unpack.
var (
	iodds   = map[string]cachedIODD{}
	ioddsMu sync.Mutex
)

type cachedIODD struct {
	mod  time.Time
	size int64
	d    *IODD
}

// readIODD reads an IODD from its XML file or from the zip a vendor publishes it in.
func readIODD(path string) (*IODD, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	ioddsMu.Lock()
	c, ok := iodds[path]
	ioddsMu.Unlock()
	if ok && c.mod.Equal(st.ModTime()) && c.size == st.Size() {
		return c.d, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	d, err := parseIODD(b, filepath.Base(path))
	if err != nil {
		return nil, fmt.Errorf("IODD %s: %w", filepath.Base(path), err)
	}
	ioddsMu.Lock()
	if len(iodds) >= 64 { // ponytail: drops them all when the 65th comes; an LRU if libraries grow
		clear(iodds)
	}
	iodds[path] = cachedIODD{st.ModTime(), st.Size(), d}
	ioddsMu.Unlock()
	return d, nil
}

// ioddXML is the device description in data: the XML itself, or in a zip the XML file whose root
// is an IODevice (a zip also has the description's translations and pictures).
func ioddXML(data []byte, name string) ([]byte, error) {
	if !strings.EqualFold(filepath.Ext(name), ".zip") && !bytes.HasPrefix(data, []byte("PK\x03\x04")) {
		return data, nil
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	for _, f := range z.File {
		if !strings.EqualFold(filepath.Ext(f.Name), ".xml") || f.UncompressedSize64 > 32<<20 {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			continue
		}
		b, err := io.ReadAll(io.LimitReader(rc, 32<<20))
		rc.Close()
		if err != nil {
			continue
		}
		if root, err := parseXML(bytes.NewReader(b)); err == nil && root.name == "IODevice" && root.kid("ProfileBody") != nil {
			return b, nil
		}
	}
	return nil, errors.New("the zip has no IODD (an XML file with an IODevice)")
}

func parseIODD(data []byte, name string) (*IODD, error) {
	data, err := ioddXML(data, name)
	if err != nil {
		return nil, err
	}
	root, err := parseXML(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	if root.name != "IODevice" {
		return nil, fmt.Errorf("no IODD: its root is %s, not IODevice", root.name)
	}
	texts := map[string]string{}
	if pl := root.path("ExternalTextCollection", "PrimaryLanguage"); pl != nil {
		for _, t := range pl.kids {
			if t.name == "Text" || t.name == "TextRedefine" {
				texts[t.attrs["id"]] = t.attrs["value"]
			}
		}
	}
	text := func(n *xnode) string {
		if n == nil {
			return ""
		}
		return texts[n.attrs["textId"]]
	}
	id := root.path("ProfileBody", "DeviceIdentity")
	if id == nil {
		return nil, errors.New("no DeviceIdentity")
	}
	d := &IODD{VendorName: id.attrs["vendorName"], DeviceName: text(id.kid("DeviceName")), byID: map[string]bool{}}
	vendor, err1 := strconv.ParseUint(id.attrs["vendorId"], 10, 16) // (xsd unsigned integers: decimal)
	device, err2 := strconv.ParseUint(id.attrs["deviceId"], 10, 24)
	if err1 != nil || err2 != nil {
		return nil, fmt.Errorf("vendorId %q, deviceId %q", id.attrs["vendorId"], id.attrs["deviceId"])
	}
	d.VendorID, d.DeviceID = uint16(vendor), uint32(device)
	if v := id.path("DeviceVariantCollection", "DeviceVariant"); v != nil {
		d.ProductID = v.attrs["productId"]
		if d.DeviceName == "" {
			d.DeviceName = text(v.kid("Name"))
		}
	}
	d.DeviceName = cmp.Or(d.DeviceName, d.ProductID, fmt.Sprintf("Device %d", d.DeviceID))
	fn := root.path("ProfileBody", "DeviceFunction")
	types := map[string]*xnode{}
	for _, t := range fn.path("DatatypeCollection").kidsOrNil() {
		types[t.attrs["id"]] = t
	}
	// gradient, offset and unit by process data and subindex (0: the process data as a whole)
	type info struct {
		gradient, offset *float64
		unit             string
	}
	infos := map[string]map[string]info{}
	for _, ref := range fn.path("UserInterface", "ProcessDataRefCollection").kidsOrNil() {
		m := map[string]info{}
		for _, k := range ref.kids {
			in := info{unit: unitOf(k.attrs["unitCode"])}
			if g, ok := finite(k.attrs["gradient"]); ok && g != 0 {
				in.gradient = &g
			}
			if o, ok := finite(k.attrs["offset"]); ok {
				in.offset = &o
			}
			m[cmp.Or(k.attrs["subindex"], "0")] = in
		}
		infos[ref.attrs["processDataId"]] = m
	}
	resolve := func(n *xnode) *xnode { // (a Datatype, SimpleDatatype or DatatypeRef: the type itself)
		for i := 0; n != nil && n.name == "DatatypeRef" && i < 8; i++ {
			n = types[n.attrs["datatypeId"]]
		}
		return n
	}
	typeOf := func(holder *xnode) *xnode {
		for _, k := range holder.kids {
			switch k.name {
			case "Datatype", "SimpleDatatype", "DatatypeRef":
				return resolve(k)
			}
		}
		return nil
	}
	signals := func(pd *xnode, dir string) ([]IOLinkSignal, int) {
		if pd == nil {
			return nil, 0
		}
		bits, _ := strconv.Atoi(pd.attrs["bitLength"])
		t := typeOf(pd)
		if t == nil {
			d.Warnings = append(d.Warnings, fmt.Sprintf("%s: no data type", pd.attrs["id"]))
			return nil, bits
		}
		in := infos[pd.attrs["id"]]
		var out []IOLinkSignal
		add := func(t *xnode, offset int, subindex, name string) {
			s, ok := signalOf(t)
			if !ok {
				d.Warnings = append(d.Warnings, fmt.Sprintf("%s: %q, a %s, is left out", pd.attrs["id"], name, t.attrs["type"]))
				return
			}
			s.ID, s.Name, s.Dir, s.BitOffset = fmt.Sprintf("%s.%d", dir, len(out)), cmp.Or(name, "Process data"), dir, offset
			if i, ok := in[subindex]; ok {
				s.Scale, s.Unit = i.gradient, i.unit
				if i.offset != nil {
					s.Offset = *i.offset
				}
			}
			if s.BitOffset+s.BitLength > bits {
				d.Warnings = append(d.Warnings, fmt.Sprintf("%s: %q lies beyond its %d bits, it is left out", pd.attrs["id"], s.Name, bits))
				return
			}
			out = append(out, s)
		}
		if t.attrs["type"] == "RecordT" {
			for _, item := range t.all("RecordItem") {
				off, _ := strconv.Atoi(item.attrs["bitOffset"])
				it := typeOf(item)
				if it == nil {
					continue
				}
				add(it, off, item.attrs["subindex"], text(item.kid("Name")))
			}
		} else {
			add(t, 0, "0", text(pd.kid("Name")))
		}
		return out, bits
	}
	for _, pd := range fn.path("ProcessDataCollection").kidsOrNil() {
		if pd.name != "ProcessData" {
			continue
		}
		v := IODDVariant{ID: pd.attrs["id"]}
		var ins, outs []IOLinkSignal
		ins, v.InBits = signals(pd.kid("ProcessDataIn"), "in")
		outs, v.OutBits = signals(pd.kid("ProcessDataOut"), "out")
		v.Channels = append(ins, outs...)
		if v.InBits > 256 || v.OutBits > 256 {
			d.Warnings = append(d.Warnings, fmt.Sprintf("%s: more than 32 bytes of process data", v.ID))
			continue
		}
		d.Variants = append(d.Variants, v)
		d.byID[v.ID] = true
	}
	if len(d.Variants) == 0 {
		return nil, errors.New("no process data the simulation can take")
	}
	return d, nil
}

func (n *xnode) kidsOrNil() []*xnode {
	if n == nil {
		return nil
	}
	return n.kids
}

// signalOf is a channel of a simple data type (bit length, signedness, range); false for one a
// channel cannot carry (strings, octet strings, times).
func signalOf(t *xnode) (IOLinkSignal, bool) {
	var s IOLinkSignal
	n, _ := strconv.Atoi(t.attrs["bitLength"])
	switch t.attrs["type"] {
	case "BooleanT":
		s.BitLength, s.Type = 1, "bool"
	case "UIntegerT":
		s.BitLength, s.Type = n, "uint"
	case "IntegerT":
		s.BitLength, s.Type, s.Signed = n, "int", true
	case "Float32T":
		s.BitLength, s.Type, s.Signed = 32, "float32", true
	default:
		return s, false
	}
	if s.BitLength < 1 || s.BitLength > 32 {
		return s, false
	}
	if r := t.kid("ValueRange"); r != nil {
		lo, ok1 := finite(r.attrs["lowerValue"])
		hi, ok2 := finite(r.attrs["upperValue"])
		if ok1 && ok2 && lo <= hi {
			s.Min, s.Max = &lo, &hi
		}
	}
	return s, true
}

// finite is a number of an IODD attribute; false for none, and for INF and NaN (xsd:float has
// them, JSON has not).
func finite(attr string) (float64, bool) {
	v, err := strconv.ParseFloat(attr, 64)
	return v, err == nil && !math.IsInf(v, 0) && !math.IsNaN(v)
}

// unitOf is the symbol of an IO-Link unit code (IODD-StandardUnitDefinitions), for the codes a
// process value most often has; "" for the others (the value shows without a unit).
func unitOf(code string) string {
	return map[string]string{
		"1000": "K", "1001": "°C", "1002": "°F",
		"1010": "m", "1012": "cm", "1013": "mm",
		"1130": "Pa", "1132": "MPa", "1133": "kPa", "1137": "bar", "1138": "mbar",
		"1342": "%",
	}[code]
}

// variant is the process data layout of the given id ("" or unknown: the first).
func (d *IODD) variant(id string) IODDVariant {
	for _, v := range d.Variants {
		if v.ID == id {
			return v
		}
	}
	return d.Variants[0]
}
