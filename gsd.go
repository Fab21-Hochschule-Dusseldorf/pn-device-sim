package main

// The GSDML side: a file's head modules (device access points), the module catalog of one with
// the slots each module may take, a station's device model, and where a submodule's channels lie
// in its IO data.

import (
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/otfabric/go-profinet/gsdml"
	"github.com/otfabric/go-profinet/model"
)

// Parsed files by path, as long as the file is unchanged: a vendor's file can be tens of
// megabytes, and the configuration page asks for its head modules and modules again and again.
var (
	docsMu sync.Mutex
	docs   = map[string]cachedDoc{}
)

type cachedDoc struct {
	mod time.Time
	doc *gsdml.Document
}

func parseFile(path string) (*gsdml.Document, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	docsMu.Lock()
	defer docsMu.Unlock()
	if c, ok := docs[path]; ok && c.mod.Equal(st.ModTime()) {
		return c.doc, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	doc, err := gsdml.Parse(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(docs) >= 4 { // ponytail: drops every file when a fifth comes; an LRU if people juggle more
		clear(docs)
	}
	docs[path] = cachedDoc{st.ModTime(), doc}
	return doc, nil
}

// DAP is a head module of a file.
type DAP struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Slots string `json:"slots"` // the slot numbers it has, a GSDML value list ("0..81 100..115")
}

func daps(doc *gsdml.Document) []DAP {
	var out []DAP
	for _, d := range doc.ProfileBody.ApplicationProcess.DeviceAccessPointList.DeviceAccessPointItems {
		name := d.ID
		if d.ModuleInfo != nil && d.ModuleInfo.Name != nil {
			name = doc.Text(d.ModuleInfo.Name.TextID)
		}
		out = append(out, DAP{ID: d.ID, Name: name, Slots: d.PhysicalSlots})
	}
	return out
}

// Module is a module of a head module's catalog.
type Module struct {
	Name  string `json:"name"`
	Ident uint32 `json:"ident"`
	Slots string `json:"slots"`           // the slots it may take, a GSDML value list
	Fixed string `json:"fixed,omitempty"` // the slots it is fixed in
	In    int    `json:"in"`              // IO data bytes, all submodules
	Out   int    `json:"out"`
	Info  string `json:"info,omitempty"`
}

// Catalog is a head module's identity, the modules it takes and its pluggable port submodules.
type Catalog struct {
	Station string   `json:"station"`
	Vendor  string   `json:"vendor"`
	Order   string   `json:"order"`
	Modules []Module `json:"modules"`
	Ports   []Port   `json:"ports,omitempty"`
}

// Port is a port submodule a head module may take in a subslot (0x8001 and up): the ports a
// station gets from its bus adapter. A controller expects the one its configuration names.
type Port struct {
	Subslot uint16 `json:"subslot"`
	ID      string `json:"id"`
	Ident   uint32 `json:"ident"`
	Default bool   `json:"default,omitempty"` // the file's choice (UsedInSubslots, FixedInSubslots)
}

// ports are a head module's pluggable port submodules (its UseableSubmodules naming port
// submodules of the file's SubmoduleList). go-profinet's model has only the head module's fixed
// ports; without these a controller finds its station's ports missing.
func ports(doc *gsdml.Document, d *gsdml.DeviceAccessPointItem) []Port {
	if d.UseableSubmodules == nil {
		return nil
	}
	idents := map[string]uint32{}
	if sl := doc.ProfileBody.ApplicationProcess.SubmoduleList; sl != nil {
		for _, n := range sl.Unknown { // (go-profinet keeps the list's port submodules as unknown elements)
			if n.XMLName.Local != "PortSubmoduleItem" {
				continue
			}
			var id, ident string
			for _, a := range n.Attrs {
				switch a.Name.Local {
				case "ID":
					id = a.Value
				case "SubmoduleIdentNumber":
					ident = a.Value
				}
			}
			if v, err := gsdml.ParseUint32(ident); err == nil && id != "" {
				idents[id] = v
			}
		}
	}
	var out []Port
	for _, r := range d.UseableSubmodules.SubmoduleItemRefs {
		ident, ok := idents[r.SubmoduleItemTarget]
		if !ok {
			continue
		}
		var subs []uint32
		for _, list := range []string{r.AllowedInSubslots, r.UsedInSubslots, r.FixedInSubslots} {
			if vals, err := gsdml.ParseValueList(list, 0x1000); err == nil {
				subs = append(subs, vals...)
			}
		}
		seen := map[uint32]bool{}
		for _, s := range subs {
			if s < 0x8001 || s > 0x8FFF || seen[s] {
				continue
			}
			seen[s] = true
			out = append(out, Port{Subslot: uint16(s), ID: r.SubmoduleItemTarget, Ident: ident,
				Default: inValueList(r.UsedInSubslots, int(s)) || inValueList(r.FixedInSubslots, int(s))})
		}
	}
	return out
}

// inValueList tells whether a GSDML value list ("1..32 40") holds n; a list it cannot read (as
// go-profinet's ParseValueList cannot) holds nothing. It does not expand the ranges.
func inValueList(list string, n int) bool {
	found := false
	for _, tok := range strings.Fields(list) {
		lo, hi, ok := strings.Cut(tok, "..")
		if !ok {
			hi = lo
		}
		a, err1 := strconv.ParseUint(lo, 10, 16)
		b, err2 := strconv.ParseUint(hi, 10, 16)
		if err1 != nil || err2 != nil || b < a {
			return false
		}
		found = found || uint64(n) >= a && uint64(n) <= b
	}
	return found
}

// plugPorts adds a head module's pluggable ports to a model's head module: per subslot the
// configuration's choice (by ID; "" leaves it empty), else the file's; a subslot neither chooses
// stays empty (a PLC configured from the file expects no port there).
func plugPorts(dap *model.Module, all []Port, chosen map[string]string) error {
	bySub := map[uint16][]Port{}
	var order []uint16
	for _, p := range all {
		if _, ok := bySub[p.Subslot]; !ok {
			order = append(order, p.Subslot)
		}
		bySub[p.Subslot] = append(bySub[p.Subslot], p)
	}
	for k := range chosen {
		n, err := strconv.Atoi(k)
		if err != nil || strconv.Itoa(n) != k || n < 0 || n > 0xFFFF || bySub[uint16(n)] == nil {
			return fmt.Errorf("ports: %q is no subslot the head module takes a port submodule in (decimal, 32769 and up)", k)
		}
	}
	for _, s := range order {
		if _, ok := dap.Submodule(s); ok {
			continue // (the head module has a fixed one there)
		}
		want, named := chosen[strconv.Itoa(int(s))]
		if named && want == "" {
			continue
		}
		var pick *Port
		for _, p := range bySub[s] {
			if named && p.ID == want || !named && p.Default {
				pick = &p
				break
			}
		}
		switch {
		case pick != nil:
			dap.Submodules = append(dap.Submodules, model.Submodule{Name: pick.ID, IdentNumber: pick.Ident, Subslot: s})
		case named:
			return fmt.Errorf("subslot %d: no port submodule %q", s, want)
		}
	}
	return nil
}

func dapItem(doc *gsdml.Document, id string) (*gsdml.DeviceAccessPointItem, error) {
	for _, d := range doc.ProfileBody.ApplicationProcess.DeviceAccessPointList.DeviceAccessPointItems {
		if id == "" || d.ID == id {
			return d, nil
		}
	}
	return nil, fmt.Errorf("no head module %q", id)
}

func catalog(doc *gsdml.Document, dap string) (*Catalog, error) {
	m, err := gsdml.ToModel(doc, dap)
	if err != nil {
		return nil, err
	}
	d, err := dapItem(doc, dap)
	if err != nil {
		return nil, err
	}
	c := &Catalog{Station: m.Identity.TypeOfStation, Vendor: m.Identity.VendorName, Order: m.Identity.OrderID, Ports: ports(doc, d)}
	refs, err := catalogRefs(d, m)
	if err != nil {
		return nil, err
	}
	seen := map[string]int{}
	for i, mod := range m.Catalog {
		e := Module{Name: mod.Name, Ident: mod.IdentNumber, Info: mod.Info}
		for _, s := range mod.Submodules {
			e.In += int(s.InputLen)
			e.Out += int(s.OutputLen)
		}
		e.Slots, e.Fixed = refs[i].AllowedInSlots, refs[i].FixedInSlots
		if e.Slots == "" {
			e.Slots = strings.TrimSpace(refs[i].UsedInSlots + " " + e.Fixed)
		}
		if j, ok := seen[e.Name]; ok { // (a module several references name: their slots together)
			if c.Modules[j].Slots == "" || e.Slots == "" {
				c.Modules[j].Slots = "" // (one of them lets it anywhere)
			} else {
				c.Modules[j].Slots += " " + e.Slots
			}
			c.Modules[j].Fixed = strings.TrimSpace(c.Modules[j].Fixed + " " + e.Fixed)
			continue
		}
		seen[e.Name] = len(c.Modules)
		c.Modules = append(c.Modules, e)
	}
	return c, nil
}

// Item is one data item of a submodule's IO data, where it lies in the submodule's bytes.
type Item struct {
	Dir      string         `json:"dir"` // "in": the PLC reads it (the simulation sets it), "out": the PLC writes it
	Type     string         `json:"type"`
	Text     string         `json:"text"`
	Offset   int            `json:"offset"`
	Size     int            `json:"size"`
	Bits     bool           `json:"bits"`               // a channel per bit (bit 0 the least significant)
	First    int            `json:"first"`              // the channel number of its bit 0: bit items of one text count on
	BitTexts map[int]string `json:"bitTexts,omitempty"` // names of single bits, by bit offset
}

// Sub is a plugged submodule with its data items.
type Sub struct {
	Subslot uint16 `json:"subslot"`
	In      int    `json:"in"`
	Out     int    `json:"out"`
	Items   []Item `json:"items"`
}

// View is a plugged slot as the page shows it.
type View struct {
	Slot   uint16 `json:"slot"`
	Module string `json:"module"`
	Subs   []Sub  `json:"subs"`
}

type ioItems struct{ in, out []*gsdml.DataItem }

// virtualSubmodules are the submodules of the file's modules, by module and submodule ident.
func virtualSubmodules(doc *gsdml.Document) map[[2]uint32]*gsdml.VirtualSubmoduleItem {
	out := map[[2]uint32]*gsdml.VirtualSubmoduleItem{}
	ml := doc.ProfileBody.ApplicationProcess.ModuleList
	if ml == nil {
		ml = &gsdml.ModuleList{}
	}
	for _, mi := range ml.ModuleItems {
		if mi.VirtualSubmoduleList == nil {
			continue
		}
		mid, _ := gsdml.ParseUint32(mi.ModuleIdentNumber)
		for _, vs := range mi.VirtualSubmoduleList.VirtualSubmoduleItems {
			id, _ := gsdml.ParseUint32(vs.SubmoduleIdentNumber)
			out[[2]uint32{mid, id}] = vs
		}
	}
	return out
}

// dapSubmodules are a head module's own submodules (a station's slot 0), keyed as a module's.
func dapSubmodules(d *gsdml.DeviceAccessPointItem) map[[2]uint32]*gsdml.VirtualSubmoduleItem {
	out := map[[2]uint32]*gsdml.VirtualSubmoduleItem{}
	if d.VirtualSubmoduleList == nil {
		return out
	}
	did, _ := gsdml.ParseUint32(d.ModuleIdentNumber)
	for _, vs := range d.VirtualSubmoduleList.VirtualSubmoduleItems {
		id, _ := gsdml.ParseUint32(vs.SubmoduleIdentNumber)
		out[[2]uint32{did, id}] = vs
	}
	return out
}

// dataItems are the IO data items of every submodule of the file's modules, by module and
// submodule ident number.
func dataItems(doc *gsdml.Document) map[[2]uint32]ioItems { return itemsOf(virtualSubmodules(doc)) }

// itemsOf are submodules' IO data items.
func itemsOf(vss map[[2]uint32]*gsdml.VirtualSubmoduleItem) map[[2]uint32]ioItems {
	items := map[[2]uint32]ioItems{}
	for k, vs := range vss {
		if vs.IOData == nil {
			continue
		}
		var it ioItems
		if vs.IOData.Input != nil {
			it.in = vs.IOData.Input.DataItems
		}
		if vs.IOData.Output != nil {
			it.out = vs.IOData.Output.DataItems
		}
		items[k] = it
	}
	return items
}

// layout places a direction's data items in its bytes; items it cannot place (a size it does not
// know, a sum that is not the length) make one item of all the bytes.
func layout(doc *gsdml.Document, dir string, dis []*gsdml.DataItem, length int) []Item {
	if length == 0 {
		return nil
	}
	var items []Item
	off := 0
	next := map[string]int{} // the next channel number of a text's bit items
	for _, di := range dis {
		n, err := gsdml.DataItemSize(di.DataType, di.Length)
		if err != nil {
			off = -1
			break
		}
		it := Item{Dir: dir, Type: di.DataType, Text: doc.Text(di.TextID), Offset: off, Size: n, Bits: gsdml.ParseBool(di.UseAsBits, false)}
		if it.Bits {
			it.First = next[it.Text]
			next[it.Text] += 8 * n
			for _, b := range di.BitDataItems {
				if o, err := strconv.Atoi(b.BitOffset); err == nil {
					if it.BitTexts == nil {
						it.BitTexts = map[int]string{}
					}
					it.BitTexts[o] = doc.Text(b.TextID)
				}
			}
		}
		items = append(items, it)
		off += n
	}
	if off != length {
		return []Item{{Dir: dir, Type: "OctetString", Text: "data", Size: length}}
	}
	return items
}

// catalogRefs are the module references of a head module, one per entry of its model's catalog
// (go-profinet's catalog follows them one by one).
func catalogRefs(d *gsdml.DeviceAccessPointItem, m *model.Device) ([]*gsdml.ModuleItemRef, error) {
	var refs []*gsdml.ModuleItemRef
	if d.UseableModules != nil {
		refs = d.UseableModules.ModuleItemRefs
	}
	if len(refs) != len(m.Catalog) {
		return nil, fmt.Errorf("%s: %d module references, %d catalog entries: the catalog no longer follows the references", d.ID, len(refs), len(m.Catalog))
	}
	return refs, nil
}

// slotAllowed tells whether a module reference lets its module into a slot (a reference naming no
// slots leaves them all to the head module).
func slotAllowed(r *gsdml.ModuleItemRef, slot int) bool {
	list := r.AllowedInSlots
	if list == "" {
		list = strings.TrimSpace(r.UsedInSlots + " " + r.FixedInSlots)
	}
	return list == "" || inValueList(list, slot)
}

// allowedSlots are the slots a module may take, as the file lists them.
func allowedSlots(refs []*gsdml.ModuleItemRef, cat []model.Module, name string) string {
	var lists []string
	for j := range cat {
		if cat[j].Name == name {
			lists = append(lists, strings.TrimSpace(refs[j].AllowedInSlots+" "+refs[j].UsedInSlots+" "+refs[j].FixedInSlots))
		}
	}
	return strings.Join(lists, " ")
}

// plugView is the view of a module in a slot; it notes the module's parameter records in defs.
func plugView(doc *gsdml.Document, slot uint16, mod model.Module, items map[[2]uint32]ioItems, recs map[[2]uint32][]*gsdml.ParameterRecordDataItem, defs map[string][]*gsdml.ParameterRecordDataItem) View {
	v := View{Slot: slot, Module: mod.Name}
	for _, sm := range mod.Submodules {
		it := items[[2]uint32{mod.IdentNumber, sm.IdentNumber}]
		sub := Sub{Subslot: sm.Subslot, In: int(sm.InputLen), Out: int(sm.OutputLen)}
		sub.Items = append(layout(doc, "in", it.in, sub.In), layout(doc, "out", it.out, sub.Out)...)
		v.Subs = append(v.Subs, sub)
		if r := recs[[2]uint32{mod.IdentNumber, sm.IdentNumber}]; r != nil {
			defs[key(slot, sm.Subslot)] = r
		}
	}
	return v
}

func hasIO(v View) bool {
	for _, s := range v.Subs {
		if s.In > 0 || s.Out > 0 {
			return true
		}
	}
	return false
}

// built is a station built from its configuration: its device model, the views of its slots,
// its file, and the parameter records of its plugged submodules (by "slot.subslot").
type built struct {
	m     *model.Device
	views []View
	doc   *gsdml.Document
	defs  map[string][]*gsdml.ParameterRecordDataItem
}

// build makes a station's device model from its configuration, and the views of its slots.
func build(sc StationConfig) (*built, error) {
	doc, err := parseFile(sc.GSDML)
	if err != nil {
		return nil, err
	}
	m, err := gsdml.ToModel(doc, sc.DAP)
	if err != nil {
		return nil, err
	}
	d, err := dapItem(doc, sc.DAP)
	if err != nil {
		return nil, err
	}
	if err := plugPorts(&m.DAP, ports(doc, d), sc.Ports); err != nil {
		return nil, fmt.Errorf("station %q: %w", sc.Name, err)
	}
	items, recs := dataItems(doc), recordDefs(doc)
	defs := map[string][]*gsdml.ParameterRecordDataItem{}
	refs, err := catalogRefs(d, m)
	if err != nil {
		return nil, err
	}
	plugged, fixedBy := map[int]string{}, map[int]string{}
	for k, name := range sc.Slots {
		n, err := strconv.Atoi(k)
		if err != nil || n < 1 || n > 0x7FFF || strconv.Itoa(n) != k {
			return nil, fmt.Errorf("station %q: slot %q is no slot number (1..32767)", sc.Name, k)
		}
		plugged[n] = name
	}
	// The modules the file fixes in a slot are there whether the configuration names them or not
	// (a clash of two of them is the file's, whatever the configuration names).
	for j, r := range refs {
		if r.FixedInSlots == "" {
			continue
		}
		vals, err := gsdml.ParseValueList(r.FixedInSlots, 0x8000)
		if err != nil {
			return nil, fmt.Errorf("%s: fixed slots %q: %w", d.ID, r.FixedInSlots, err)
		}
		for _, v := range vals {
			s := int(v)
			if s < 1 || s > 0x7FFF {
				continue // (as go-profinet's model leaves them out)
			}
			want := m.Catalog[j].Name
			if other, ok := fixedBy[s]; ok && other != want {
				return nil, fmt.Errorf("%s: the file fixes both %q and %q in slot %d", d.ID, other, want, s)
			}
			fixedBy[s] = want
		}
	}
	for s, want := range fixedBy {
		if name, ok := plugged[s]; ok && name != want {
			return nil, fmt.Errorf("station %q: slot %d: the configuration puts %q there, the file fixes %q there", sc.Name, s, name, want)
		}
		plugged[s] = want
	}
	_, perr := gsdml.ParseValueList(d.PhysicalSlots, 0x8000)
	physical := d.PhysicalSlots != "" && perr == nil // (a list it cannot read checks nothing)
	var slots []int
	for s := range plugged {
		slots = append(slots, s)
	}
	sort.Ints(slots)
	m.Slots = nil
	var views []View
	for _, s := range slots {
		name := plugged[s]
		i, named := -1, false
		for j := range m.Catalog {
			if m.Catalog[j].Name != name {
				continue
			}
			named = true
			if slotAllowed(refs[j], s) {
				i = j
				break
			}
		}
		switch {
		case physical && fixedBy[s] == "" && !inValueList(d.PhysicalSlots, s): // (a slot the file fixes is the file's affair)
			return nil, fmt.Errorf("station %q: %s has no slot %d (its slots: %s)", sc.Name, d.ID, s, d.PhysicalSlots)
		case !named:
			return nil, fmt.Errorf("station %q, slot %d: no module %q for %s", sc.Name, s, name, m.Identity.TypeOfStation)
		case i < 0:
			return nil, fmt.Errorf("station %q: module %q may not go into slot %d (the file allows it in %s)", sc.Name, name, s, allowedSlots(refs, m.Catalog, name))
		}
		mod := m.Catalog[i]
		m.Slots = append(m.Slots, model.Slot{Number: uint16(s), Module: mod})
		views = append(views, plugView(doc, uint16(s), mod, items, recs, defs))
	}
	// The head module is slot 0: its parameter records and, when it has IO data, its channels.
	d0 := dapSubmodules(d)
	if v := plugView(doc, 0, m.DAP, itemsOf(d0), recordsOf(d0), defs); hasIO(v) {
		var subs []Sub
		for _, sub := range v.Subs {
			if sub.In > 0 || sub.Out > 0 {
				subs = append(subs, sub)
			}
		}
		v.Subs = subs
		views = append([]View{v}, views...)
	}
	if err := m.Validate(); err != nil {
		return nil, fmt.Errorf("station %q: %w", sc.Name, err)
	}
	return &built{m: m, views: views, doc: doc, defs: defs}, nil
}
