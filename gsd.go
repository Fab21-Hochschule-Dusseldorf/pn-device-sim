package main

// The GSDML side: a file's head modules (device access points), the module catalog of one with
// the slots each module may take, a station's device model, and where a submodule's channels lie
// in its IO data.

import (
	"cmp"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/otfabric/go-profinet/gsdml"
	"github.com/otfabric/go-profinet/model"
	"github.com/otfabric/go-profinet/pnio"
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

// removedMaster is the GSDML path of 0.2.0's own IO-Link master, in rigs of 0.2.0.
const removedMaster = "builtin:iolink-master"

func parseFile(path string) (*gsdml.Document, error) {
	if path == "" {
		return nil, errors.New("no GSDML file chosen")
	}
	if path == removedMaster {
		return nil, errors.New("pn-device-sim's own IO-Link master is gone since 0.2.1 (its GSDML file had another's vendor ID): use the GSDML file of a real IO-Link master")
	}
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
	Name       string            `json:"name"`
	Ident      uint32            `json:"ident"`
	Slots      string            `json:"slots"`           // the slots it may take, a GSDML value list
	Fixed      string            `json:"fixed,omitempty"` // the slots it is fixed in
	In         int               `json:"in"`              // IO data bytes, all submodules
	Out        int               `json:"out"`
	Info       string            `json:"info,omitempty"`
	Submodules []SubmoduleChoice `json:"submodules,omitempty"`
}

// SubmoduleChoice is a selectable submodule of a module (its GSDML UseableSubmodules): one IO-Link
// port's process data width, for example (an eight-port master takes them in subslots 2..9).
type SubmoduleChoice struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Subslots string `json:"subslots"`        // the subslots it may take, a GSDML value list
	Fixed    string `json:"fixed,omitempty"` // the subslots the file fixes it in
	Used     string `json:"used,omitempty"`  // the subslots it takes when the configuration names none
	In       int    `json:"in"`              // IO data bytes
	Out      int    `json:"out"`
	IOLink   bool   `json:"iolink,omitempty"` // an IO-Link port (API 0x4E01, the profile's): data, then the PQI byte
}

// apiIOLink is the API of IO-Link ports in PROFINET (the IO-Link integration profile).
const apiIOLink = 0x4E01

// subChoice is a selectable submodule with its GSDML item.
type subChoice struct {
	SubmoduleChoice
	item *gsdml.SubmoduleItem
}

// useable are the selectable submodules of the module with the ident (none for a module without
// UseableSubmodules). A reference the file cannot resolve, or an item whose IO data it cannot
// size, is left out: the module's other choices stay usable.
func useable(doc *gsdml.Document, moduleIdent uint32) []subChoice {
	ap := doc.ProfileBody.ApplicationProcess
	if ap.ModuleList == nil || ap.SubmoduleList == nil {
		return nil
	}
	var mi *gsdml.ModuleItem
	for _, candidate := range ap.ModuleList.ModuleItems {
		if ident, _ := gsdml.ParseUint32(candidate.ModuleIdentNumber); ident == moduleIdent {
			mi = candidate
			break
		}
	}
	if mi == nil || mi.UseableSubmodules == nil {
		return nil
	}
	byID := map[string]*gsdml.SubmoduleItem{}
	for _, si := range ap.SubmoduleList.SubmoduleItems {
		byID[si.ID] = si
	}
	size := func(dis []*gsdml.DataItem) (int, bool) {
		n := 0
		for _, di := range dis {
			k, err := gsdml.DataItemSize(di.DataType, di.Length)
			if err != nil {
				return 0, false
			}
			n += k
		}
		return n, true
	}
	var out []subChoice
	for _, ref := range mi.UseableSubmodules.SubmoduleItemRefs {
		si := byID[ref.SubmoduleItemTarget]
		if si == nil {
			continue
		}
		c := subChoice{SubmoduleChoice{ID: si.ID, Name: si.ID, Subslots: ref.AllowedInSubslots, Fixed: ref.FixedInSubslots, Used: ref.UsedInSubslots}, si}
		if c.Subslots == "" { // (not given: where it is used or fixed, else any of the module's subslots)
			c.Subslots = strings.Trim(ref.UsedInSubslots+" "+ref.FixedInSubslots, " ")
		}
		if c.Subslots == "" {
			c.Subslots = cmp.Or(mi.PhysicalSubslots, "1..32767")
		}
		if si.ModuleInfo != nil && si.ModuleInfo.Name != nil {
			c.Name = cmp.Or(doc.Text(si.ModuleInfo.Name.TextID), si.ID)
		}
		if si.IOData != nil {
			ok := true
			if si.IOData.Input != nil {
				c.In, ok = size(si.IOData.Input.DataItems)
			}
			if si.IOData.Output != nil && ok {
				c.Out, ok = size(si.IOData.Output.DataItems)
			}
			if !ok {
				continue
			}
		}
		api, _ := gsdml.ParseUint32(cmp.Or(si.API, "0"))
		c.IOLink = api == apiIOLink
		out = append(out, c)
	}
	return out
}

// selectableSubmodules are the module's selectable submodules, for the configuration page.
func selectableSubmodules(doc *gsdml.Document, moduleIdent uint32) []SubmoduleChoice {
	var out []SubmoduleChoice
	for _, c := range useable(doc, moduleIdent) {
		out = append(out, c.SubmoduleChoice)
	}
	return out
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
		e.Submodules = selectableSubmodules(doc, mod.IdentNumber)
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
	Name    string `json:"name"`
	IOLink  bool   `json:"iolink,omitempty"` // in the IO-Link profile's API (from subslot 2 on, a master's port)
	Port    int    `json:"port,omitempty"`   // n in subslot n+1 of the station's first IO-Link module (where a port without a slot goes), by its place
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
	v := View{Slot: slot, Module: mod.Name, Subs: []Sub{}} // (none plugged: [], for the page)
	for _, sm := range mod.Submodules {
		it := items[[2]uint32{mod.IdentNumber, sm.IdentNumber}]
		sub := Sub{Subslot: sm.Subslot, Name: sm.Name, IOLink: sm.API == apiIOLink, In: int(sm.InputLen), Out: int(sm.OutputLen)}
		sub.Items = append(layout(doc, "in", it.in, sub.In), layout(doc, "out", it.out, sub.Out)...)
		v.Subs = append(v.Subs, sub)
		if r := recs[[2]uint32{mod.IdentNumber, sm.IdentNumber}]; r != nil {
			defs[key(slot, sm.Subslot)] = r
		}
	}
	return v
}

// plugSelectableSubmodules plugs a module's selectable submodules: those the file fixes, those the
// configuration selects by "slot.subslot" (an item ID; "" leaves the subslot empty), and in a subslot
// the configuration does not name, the one the file uses there by default.
func plugSelectableSubmodules(doc *gsdml.Document, slot uint16, mod *model.Module, selected map[string]string, items map[[2]uint32]ioItems, recs map[[2]uint32][]*gsdml.ParameterRecordDataItem) error {
	choices := useable(doc, mod.IdentNumber)
	if len(choices) == 0 {
		if len(selected) != 0 {
			return fmt.Errorf("slot %d: module %q has no selectable submodules", slot, mod.Name)
		}
		return nil
	}
	want, named := map[uint16]string{}, map[uint16]bool{}
	for position, id := range selected {
		parts := strings.Split(position, ".")
		sub, err := strconv.ParseUint(parts[len(parts)-1], 10, 16)
		if len(parts) != 2 || parts[0] != strconv.Itoa(int(slot)) || err != nil || sub == 0 {
			return fmt.Errorf("submodule %q: invalid slot.subslot", position)
		}
		want[uint16(sub)], named[uint16(sub)] = id, true
	}
	subslots := func(list string) []uint16 {
		vals, _ := gsdml.ParseValueList(list, 0x8000)
		var out []uint16
		for _, v := range vals {
			if v >= 1 && v <= 0x7FFF {
				out = append(out, uint16(v))
			}
		}
		return out
	}
	for _, c := range choices {
		for _, sub := range subslots(c.Fixed) {
			if named[sub] && want[sub] != c.ID {
				return fmt.Errorf("submodule %d.%d: the file fixes %q there", slot, sub, c.Name)
			}
			want[sub], named[sub] = c.ID, true
		}
	}
	for _, c := range choices {
		for _, sub := range subslots(c.Used) {
			if !named[sub] {
				want[sub], named[sub] = c.ID, true
			}
		}
	}
	mod.Submodules = slices.Clone(mod.Submodules) // (the catalog's module is shared by every slot it is plugged in)
	for sub, id := range want {
		if id == "" {
			continue
		}
		if _, ok := mod.Submodule(sub); ok {
			return fmt.Errorf("submodule %d.%d: the module has a submodule of its own there", slot, sub)
		}
		var c *subChoice
		for i := range choices {
			if choices[i].ID == id && inValueList(choices[i].Subslots, int(sub)) {
				c = &choices[i]
				break
			}
		}
		if c == nil {
			return fmt.Errorf("submodule %d.%d: %q may not go there", slot, sub, id)
		}
		ident, err := gsdml.ParseUint32(c.item.SubmoduleIdentNumber)
		if err != nil {
			return fmt.Errorf("submodule %q: ident %q", id, c.item.SubmoduleIdentNumber)
		}
		api, _ := gsdml.ParseUint32(cmp.Or(c.item.API, "0"))
		sm := model.Submodule{Name: c.Name, IdentNumber: ident, API: api, Subslot: sub, InputLen: uint16(c.In), OutputLen: uint16(c.Out)}
		var it ioItems
		if c.item.IOData != nil {
			if c.item.IOData.Input != nil {
				it.in = c.item.IOData.Input.DataItems
			}
			if c.item.IOData.Output != nil {
				it.out = c.item.IOData.Output.DataItems
			}
		}
		if c.item.RecordDataList != nil {
			defs := c.item.RecordDataList.ParameterRecordDataItems
			if sm.Records, err = records(defs); err != nil {
				return fmt.Errorf("submodule %q: %w", id, err)
			}
			recs[[2]uint32{mod.IdentNumber, ident}] = defs
		}
		mod.Submodules = append(mod.Submodules, sm)
		items[[2]uint32{mod.IdentNumber, ident}] = it
	}
	sort.Slice(mod.Submodules, func(i, j int) bool { return mod.Submodules[i].Subslot < mod.Submodules[j].Subslot })
	return nil
}

// records are a submodule's parameter records as its file describes them, with their defaults
// (Consts, then the Refs' default values: as go-profinet's model takes them for the submodules it
// converts itself). A record outside the user range and the profiles' (0xB000..0xBFFF) is left out.
func records(defs []*gsdml.ParameterRecordDataItem) ([]model.Record, error) {
	var out []model.Record
	for _, def := range defs {
		idx, err := gsdml.ParseUint16(def.Index)
		if err != nil {
			return nil, fmt.Errorf("record index %q", def.Index)
		}
		if idx > 0x7FFF && (idx < 0xB000 || idx > 0xBFFF) {
			continue
		}
		n, err := gsdml.ParseUint32(def.Length)
		if err != nil || n > 0xFFFF {
			return nil, fmt.Errorf("record %d: length %q", idx, def.Length)
		}
		r := model.Record{Index: pnio.Index(idx), Length: uint16(n), Default: make([]byte, n)}
		for _, k := range def.Consts {
			off, _ := strconv.Atoi(cmp.Or(k.ByteOffset, "0"))
			var data []byte
			for _, f := range strings.FieldsFunc(k.Data, func(r rune) bool { return r == ',' || r == ' ' || r == '\t' || r == '\n' }) {
				v, err := strconv.ParseUint(f, 0, 8)
				if err != nil {
					return nil, fmt.Errorf("record %d: Const %q", idx, k.Data)
				}
				data = append(data, byte(v))
			}
			if off < 0 || off+len(data) > len(r.Default) {
				return nil, fmt.Errorf("record %d: Const beyond the record", idx)
			}
			copy(r.Default[off:], data)
		}
		for _, ref := range def.Refs {
			setRefDefault(ref, r.Default)
		}
		out = append(out, r)
	}
	return out, nil
}

// setRefDefault writes a Ref's default value into a record (big-endian; bits as refValue reads
// them). A default it cannot write is left as the Consts have it.
func setRefDefault(r *gsdml.Ref, b []byte) {
	v, err := strconv.ParseInt(strings.TrimSpace(r.DefaultValue), 0, 64)
	off, oerr := strconv.Atoi(r.ByteOffset)
	if err != nil || oerr != nil || off < 0 {
		return
	}
	bit, _ := strconv.Atoi(cmp.Or(r.BitOffset, "0"))
	switch r.DataType {
	case "Bit", "BitArea":
		n := 1
		if r.DataType == "BitArea" {
			n, _ = strconv.Atoi(cmp.Or(r.BitLength, "1"))
		}
		if n < 1 || bit < 0 || bit+n > 16 {
			return
		}
		width := 1
		if bit+n > 8 {
			width = 2
		}
		if off+width > len(b) {
			return
		}
		var w uint32
		if width == 1 {
			w = uint32(b[off])
		} else {
			w = uint32(binary.BigEndian.Uint16(b[off:]))
		}
		mask := uint32(1<<n-1) << bit
		w = w&^mask | uint32(v)<<bit&mask
		if width == 1 {
			b[off] = byte(w)
		} else {
			binary.BigEndian.PutUint16(b[off:], uint16(w))
		}
	case "Unsigned8", "Integer8":
		if off < len(b) {
			b[off] = byte(v)
		}
	case "Unsigned16", "Integer16":
		if off+2 <= len(b) {
			binary.BigEndian.PutUint16(b[off:], uint16(v))
		}
	case "Unsigned32", "Integer32":
		if off+4 <= len(b) {
			binary.BigEndian.PutUint32(b[off:], uint32(v))
		}
	}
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
	stationKey := cmp.Or(sc.key, sc.Name) // (in errors: as the rig keys it)
	wrap := func(err error) error {
		if stationKey == "" { // (the command line's listing)
			return err
		}
		return fmt.Errorf("station %q: %w", stationKey, err)
	}
	doc, err := parseFile(sc.GSDML)
	if err != nil {
		return nil, wrap(err)
	}
	m, err := gsdml.ToModel(doc, sc.DAP)
	if err != nil {
		return nil, wrap(err)
	}
	d, err := dapItem(doc, sc.DAP)
	if err != nil {
		return nil, wrap(err)
	}
	if err := plugPorts(&m.DAP, ports(doc, d), sc.Ports); err != nil {
		return nil, wrap(err)
	}
	items, recs := dataItems(doc), recordDefs(doc)
	defs := map[string][]*gsdml.ParameterRecordDataItem{}
	refs, err := catalogRefs(d, m)
	if err != nil {
		return nil, wrap(err)
	}
	plugged, fixedBy := map[int]string{}, map[int]string{}
	for k, name := range sc.Slots {
		n, err := strconv.Atoi(k)
		if err != nil || n < 1 || n > 0x7FFF || strconv.Itoa(n) != k {
			return nil, wrap(fmt.Errorf("slot %q is no slot number (1..32767)", k))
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
			return nil, wrap(fmt.Errorf("%s: fixed slots %q: %w", d.ID, r.FixedInSlots, err))
		}
		for _, v := range vals {
			s := int(v)
			if s < 1 || s > 0x7FFF {
				continue // (as go-profinet's model leaves them out)
			}
			want := m.Catalog[j].Name
			if other, ok := fixedBy[s]; ok && other != want {
				return nil, wrap(fmt.Errorf("%s: the file fixes both %q and %q in slot %d", d.ID, other, want, s))
			}
			fixedBy[s] = want
		}
	}
	for s, want := range fixedBy {
		if name, ok := plugged[s]; ok && name != want {
			return nil, wrap(fmt.Errorf("slot %d: the configuration puts %q there, the file fixes %q there", s, name, want))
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
	usedSubmodules, firstIOLink := map[string]bool{}, 0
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
			return nil, wrap(fmt.Errorf("%s has no slot %d (its slots: %s)", d.ID, s, d.PhysicalSlots))
		case !named:
			return nil, wrap(fmt.Errorf("slot %d: no module %q for %s", s, name, m.Identity.TypeOfStation))
		case i < 0:
			return nil, wrap(fmt.Errorf("module %q may not go into slot %d (the file allows it in %s)", name, s, allowedSlots(refs, m.Catalog, name)))
		}
		mod := m.Catalog[i]
		chosen := map[string]string{}
		for position, id := range sc.Submodules {
			if strings.HasPrefix(position, strconv.Itoa(s)+".") {
				chosen[position] = id
				usedSubmodules[position] = true
			}
		}
		if err := plugSelectableSubmodules(doc, uint16(s), &mod, chosen, items, recs); err != nil {
			return nil, wrap(err)
		}
		m.Slots = append(m.Slots, model.Slot{Number: uint16(s), Module: mod})
		v := plugView(doc, uint16(s), mod, items, recs, defs)
		if firstIOLink == 0 && slices.ContainsFunc(useable(doc, mod.IdentNumber), func(c subChoice) bool { return c.IOLink }) { // (as placePort finds it)
			firstIOLink = s
			for i := range v.Subs {
				if v.Subs[i].IOLink && v.Subs[i].Subslot > 1 {
					v.Subs[i].Port = int(v.Subs[i].Subslot) - 1
				}
			}
		}
		views = append(views, v)
	}
	for position := range sc.Submodules {
		if !usedSubmodules[position] {
			return nil, wrap(fmt.Errorf("submodule %q has no plugged slot", position))
		}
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
		return nil, wrap(err)
	}
	return &built{m: m, views: views, doc: doc, defs: defs}, nil
}
