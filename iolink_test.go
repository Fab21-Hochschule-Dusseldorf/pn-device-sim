package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-profinet/gsdml"
	"github.com/otfabric/go-profinet/model"
	"github.com/otfabric/go-profinet/pnio"
)

// An IODD gives the device's identity and its process data's channels: record items by their
// data type (also through a DatatypeRef), with the scale, unit and range its user interface gives;
// in a vendor's zip too.
func TestIODD(t *testing.T) {
	d, err := parseIODD([]byte(demoSensorIODD), "demo-sensor.xml")
	if err != nil {
		t.Fatal(err)
	}
	if d.VendorID != testVendorID || d.DeviceID != 5666980 || d.DeviceName != "Demo temperature and distance sensor" || d.ProductID != "DEMO-TD-1" || len(d.Variants) != 1 {
		t.Fatalf("identity %+v", d)
	}
	v := d.Variants[0]
	if v.ID != "PD_Sensor" || v.InBits != 32 || v.OutBits != 0 || len(v.Channels) != 4 {
		t.Fatalf("variant %+v", v)
	}
	temp, dist, ssc2 := v.Channels[0], v.Channels[1], v.Channels[2]
	if temp.ID != "in.0" || temp.Name != "Temperature" || temp.kind() != "int" || temp.BitOffset != 16 || temp.BitLength != 16 || *temp.Scale != 0.1 || temp.Unit != "°C" || *temp.Min != -400 {
		t.Fatalf("temperature %+v", temp)
	}
	if dist.kind() != "uint" || dist.BitOffset != 2 || dist.BitLength != 14 || dist.Unit != "mm" || *dist.Max != 10000 {
		t.Fatalf("distance %+v", dist)
	}
	if ssc2.kind() != "bool" || ssc2.BitOffset != 1 || ssc2.Name != "Switching output 2" {
		t.Fatalf("switching output 2 (a DatatypeRef) %+v", ssc2)
	}
	valve, err := parseIODD([]byte(demoValveIODD), "demo-valve.xml")
	if err != nil {
		t.Fatal(err)
	}
	if v := valve.Variants[0]; v.InBits != 16 || v.OutBits != 16 || len(v.Channels) != 4 || v.Channels[2].Dir != "out" || v.Channels[2].ID != "out.0" || v.Channels[2].Unit != "%" {
		t.Fatalf("valve %+v", v)
	}
	// a vendor's zip: the IODD among its translations and pictures
	raw := []byte(demoSensorIODD)
	var zb bytes.Buffer
	zw := zip.NewWriter(&zb)
	for name, data := range map[string][]byte{"Demo-IODD1.1-de.xml": []byte(`<IODDStandardUnitDefinitions/>`), "Demo-IODD1.1.xml": raw, "demo-pic.png": {1, 2}} {
		w, _ := zw.Create(name)
		w.Write(data)
	}
	zw.Close()
	if z, err := parseIODD(zb.Bytes(), "demo.zip"); err != nil || z.DeviceID != d.DeviceID {
		t.Fatalf("zip: %+v %v", z, err)
	}
	// a float's range of -INF..INF (xsd:float has them) is no range: JSON has no infinities
	inf := strings.Replace(string(raw), `<ValueRange lowerValue="-400" upperValue="1500"/>`, `<ValueRange lowerValue="-INF" upperValue="INF"/>`, 1)
	if d, err := parseIODD([]byte(inf), "inf.xml"); err != nil || d.Variants[0].Channels[0].Min != nil {
		t.Fatalf("an infinite range: %v", err)
	} else if _, err := json.Marshal(d); err != nil {
		t.Fatal(err)
	}
	if _, err := parseIODD([]byte(`<ISO15745Profile/>`), "x.xml"); err == nil {
		t.Fatal("a GSDML file taken for an IODD")
	}
}

// A channel's raw value in its bits (bit 0: the last byte's least significant), and back.
func TestIOLinkValues(t *testing.T) {
	ch := IOLinkSignal{ID: "s", BitOffset: 4, BitLength: 12, Signed: true}
	if got := ch.value([]byte{0xff, 0xe7}); got != -2 {
		t.Fatalf("signed 12 bits at offset 4: %g", got)
	}
	f := IOLinkSignal{ID: "f", BitLength: 32, Type: "float32"}
	b, err := f.bits(21.5)
	data := make([]byte, 4)
	setField(data, 0, 32, b)
	if err != nil || f.value(data) != 21.5 || !bytes.Equal(data, []byte{0x41, 0xac, 0, 0}) {
		t.Fatalf("float32 %x %v", data, err)
	}
	if _, err := ch.bits(2048); err == nil {
		t.Fatal("2048 in a signed 12-bit field")
	}
	if b, err := ch.bits(-1); err != nil || b != 0xFFF {
		t.Fatalf("-1: %x %v", b, err)
	}
}

// A rig with an IO-Link master: each port gets the smallest submodule its device fits, in subslot
// port+1, for the run only; the device's channels come from its IODD, and its process data with
// the PQI byte go to the PLC. A rig of ports only (as an IODD tool writes one) needs its master.
func TestIOLinkMaster(t *testing.T) {
	r, c := ioLinkRig(t)
	if err := r.apply(c); err != nil {
		t.Fatal(err)
	}
	defer r.apply(Config{})
	if len(r.cfg.Stations) != 1 || len(r.cfg.Stations[0].Submodules) != 0 {
		t.Fatalf("the rig's master (its ports' submodules chosen for the run, not kept): %+v", r.cfg.Stations)
	}
	if len(r.cfg.IOLinkPorts[0].Channels) != 0 {
		t.Fatal("the IODD's channels written into the rig")
	}
	// ports only: no master of pn-device-sim's own
	if _, _, err := r.prepareIOLink(Config{Interface: Demo, IOLinkPorts: c.IOLinkPorts}); err == nil || !strings.Contains(err.Error(), "IO-Link master") {
		t.Fatalf("a rig of ports only: %v", err)
	}
	// a port without a station joins the only one; port numbers in 1..255
	named := c
	named.IOLinkPorts = []IOLinkPortConfig{{Port: 1, Station: "iol-master-1", IODD: "demo-sensor.xml"}, {Port: 2, IODD: "demo-valve.xml"}}
	if run, ports, err := r.prepareIOLink(named); err != nil || len(run.Stations) != 1 || ports[1].Station != "iol-master-1" {
		t.Fatalf("ports with and without the station's name: %v", err)
	}
	named.IOLinkPorts[0].Port = 0
	if _, _, err := r.prepareIOLink(named); err == nil || !strings.Contains(err.Error(), "1..255") {
		t.Fatalf("port 0: %v", err)
	}
	ports := r.iolinkStates()
	if len(ports) != 2 || ports[0].Submodule != "IO-Link 4 bytes in" || ports[1].Submodule != "IO-Link 2 bytes in/out" || ports[0].Device != "Rig Demo · DEMO-TD-1" || ports[0].Layout != "pqi" || len(ports[0].Channels) != 4 || ports[0].Channels[0].ID != "1.in.0" {
		t.Fatalf("ports: %+v", ports)
	}
	s := r.stations[0]
	if err := r.updateIOLinkPort("iol-master-1", "1", IOLinkDeviceUpdate{Engineering: map[string]float64{"1.in.0": -12.3, "1.in.1": 1234}, Bits: []IOLinkBitUpdate{{Channel: "1.in.3", On: true}}}); err != nil {
		t.Fatal(err)
	}
	// -123 = 0xFF85 in the high word; 1234 << 2 | switching output 1 = 0x1349; PQI: DC and PQ
	if got := s.state().In["1.2"]; got != "ff851349a0" {
		t.Fatalf("process image %s", got)
	}
	if p := r.iolink["iol-master-1/1"].state(); p.Engineering["1.in.0"] != -12.3 || p.Values["1.in.1"] != 1234 || p.Values["1.in.3"] != 1 {
		t.Fatalf("port state %+v", p)
	}
	if err := r.updateIOLinkPort("iol-master-1", "1", IOLinkDeviceUpdate{Values: map[string]float64{"1.in.1": 20000}}); err == nil {
		t.Fatal("a value beyond 14 bits taken")
	}
	off := false
	if err := r.updateIOLinkPort("iol-master-1", "1", IOLinkDeviceUpdate{Connected: &off}); err != nil {
		t.Fatal(err)
	}
	if got := s.state().In["1.2"]; !strings.HasSuffix(got, "00") {
		t.Fatalf("a disconnected device's PQI: %s", got)
	}
	for deadline := time.Now().Add(5 * time.Second); s.state().Conn.State != "Data"; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the demo PLC does not connect: %+v", s.state().Conn)
		}
	}
}

// The page's view of a master: each submodule named; its ports, with a device or without, in the
// IO-Link API and numbered (port n in subslot n+1).
func TestIOLinkPortViews(t *testing.T) {
	r, c := ioLinkRig(t)
	c.Stations[0].Submodules = map[string]string{"1.4": "PORT_1I"}
	if err := r.apply(c); err != nil {
		t.Fatal(err)
	}
	defer r.apply(Config{})
	subs := map[uint16]Sub{}
	for _, v := range r.stations[0].views {
		for _, sub := range v.Subs {
			if v.Slot == 1 {
				subs[sub.Subslot] = sub
			}
		}
	}
	if s := subs[1]; s.Name != "IO-Link master" || s.IOLink || s.Port != 0 {
		t.Errorf("the module's own submodule: %+v", s)
	}
	if s := subs[2]; s.Name != "IO-Link 4 bytes in" || !s.IOLink || s.Port != 1 {
		t.Errorf("port 1 (a device): %+v", s)
	}
	if s := subs[4]; s.Name != "IO-Link 1 bytes in" || !s.IOLink || s.Port != 3 || len(s.Items) == 0 {
		t.Errorf("port 3 (no device): %+v", s)
	}
}

// An IO-Link master's GSDML file: eight ports, each a choice of IO-Link widths with PQI and port
// parameters.
func TestIOLinkMasterGSDML(t *testing.T) {
	if _, err := parseFile((&rig{}).resolve("builtin:iolink-master")); err == nil || !strings.Contains(err.Error(), "gone since 0.2.1") {
		t.Fatalf("a rig of 0.2.0 with its own master: %v", err)
	}
	path := testMasterFile(t, t.TempDir())
	doc, err := parseFile(path)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog(doc, "")
	if err != nil {
		t.Fatal(err)
	}
	m := cat.Modules[0]
	if len(cat.Modules) != 1 || m.Fixed != "1" || len(m.Submodules) != 19 {
		t.Fatalf("modules %+v", cat.Modules)
	}
	for _, c := range m.Submodules {
		if c.Subslots != "2..9" || c.ID != "PORT_OFF" && (!c.IOLink || c.In < 1) {
			t.Fatalf("choice %+v", c)
		}
	}
	b, err := build(StationConfig{Name: "m", GSDML: path, Slots: map[string]string{"1": testMasterModule}, Submodules: map[string]string{"1.9": "PORT_32IO"}})
	if err != nil {
		t.Fatal(err)
	}
	sm, ok := b.m.Submodule(1, 9)
	if rec, has := sm.Record(0xB100); !ok || sm.InputLen != 33 || sm.OutputLen != 32 || sm.API != apiIOLink || !has || rec.Default[2] != 11 {
		t.Fatalf("port 8: %+v", sm)
	}
}

// The example (examples/iolink-master) on the test master, and on a real master's GSDML when one is
// at hand (it is not in the repository): its ports take the devices' widths in the IO-Link profile.
func TestIOLinkMasterExample(t *testing.T) {
	path, _ := filepath.Abs("examples/iolink-master/rig.json")
	c, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	// (the rig in a folder of its own: a DCP Set kept writes it)
	r := &rig{}
	r.setPath(filepath.Join(t.TempDir(), "rig.json"))
	t.Cleanup(func() { r.apply(Config{}) })
	test := c
	test.Stations = []StationConfig{{Name: c.Stations[0].Name, GSDML: testMasterFile(t, t.TempDir()), Slots: map[string]string{"1": testMasterModule}}}
	if err := r.apply(test); err != nil {
		t.Fatal(err)
	}
	if p := r.iolink["iolm-1/1"]; p == nil || len(r.iolinkStates()) != 2 {
		t.Fatalf("the example's ports %+v", r.iolinkStates())
	} else if _, name, err := plcopenPort(p.cfg, p.pqi, p.inLen, p.outLen); err != nil || name != "FB_IOL_Temperature_and_distance_sensor_P1" { // (the manual's example)
		t.Fatalf("the function block of port 1: %s %v", name, err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(path), c.Stations[0].GSDML)); os.IsNotExist(err) {
		t.Skip("no master's GSDML in examples/iolink-master/gsdml")
	}
	r.setPath(path)
	if err := r.apply(c); err != nil {
		t.Fatalf("%v (does the rig name the master's IO-Link module? see examples/iolink-master/README.md)", err)
	}
	p := r.iolinkStates()
	if len(p) != 2 || p[0].Subslot != 2 || p[1].Subslot != 3 || p[0].Submodule == "" {
		t.Fatalf("ports %+v", p)
	}
	for _, q := range p {
		sm, ok := r.stations[0].m.Submodule(q.Slot, q.Subslot)
		if !ok {
			t.Fatalf("port %d: no submodule %d.%d", q.Port, q.Slot, q.Subslot)
		}
		if _, params := sm.Record(0xB100); !params || sm.API != apiIOLink || int(sm.InputLen) < (q.PDInBits+7)/8+1 || int(sm.OutputLen) < (q.PDOutBits+7)/8 {
			t.Fatalf("port %d's submodule %d.%d: %+v", q.Port, q.Slot, q.Subslot, sm)
		}
	}
	if err := r.updateIOLinkPort("iolm-1", "2", IOLinkDeviceUpdate{Engineering: map[string]float64{"2.in.0": 50}}); err != nil {
		t.Fatal(err)
	}
	sm, _ := r.stations[0].m.Submodule(p[1].Slot, p[1].Subslot)
	if got, want := r.stations[0].state().In[fmt.Sprintf("%d.%d", p[1].Slot, p[1].Subslot)], "03e8"+strings.Repeat("00", int(sm.InputLen)-3)+"a0"; got != want { // 500 << 1, the PQI last
		t.Fatalf("port 2's process image %s, not %s", got, want)
	}
}

// A station the PLC names anew keeps its IO-Link ports: they name it.
func TestIOLinkStationRenamed(t *testing.T) {
	r, base := ioLinkRig(t)
	iodd := "demo-sensor.xml"
	master := StationConfig{GSDML: base.Stations[0].GSDML, Slots: base.Stations[0].Slots}
	a, b := master, master
	a.Name, b.Name = "master", "other"
	c := Config{Interface: Demo, Stations: []StationConfig{a, b}, IOLinkPorts: []IOLinkPortConfig{{Port: 1, Station: "master", IODD: iodd}}}
	if err := r.apply(c); err != nil {
		t.Fatal(err)
	}
	defer r.apply(Config{})
	r.keep(r.runs, 0, func(sc *StationConfig) { sc.Name = "iolm1" })
	if r.cfg.IOLinkPorts[0].Station != "iolm1" {
		t.Fatalf("ports %+v", r.cfg.IOLinkPorts)
	}
	if err := r.apply(r.cfg); err != nil {
		t.Fatalf("the rig after the rename: %v", err)
	}
	r.keep(r.runs, 0, func(sc *StationConfig) { sc.Name = "" }) // (a factory reset: a new device, unnamed-1)
	if err := r.apply(r.cfg); err != nil || r.cfg.IOLinkPorts[0].Station != "unnamed-1" {
		t.Fatalf("the rig after a factory reset: %v %+v", err, r.cfg.IOLinkPorts)
	}
	// two masters, a device on port 1 of each
	c = Config{Interface: Demo, Stations: []StationConfig{a, b}, IOLinkPorts: []IOLinkPortConfig{{Port: 1, Station: "master", IODD: iodd}, {Port: 1, Station: "other", IODD: iodd}}}
	if err := r.apply(c); err != nil || len(r.iolinkStates()) != 2 {
		t.Fatalf("port 1 of two masters: %v", err)
	}
	if err := r.updateIOLinkPort("other", "1", IOLinkDeviceUpdate{Values: map[string]float64{"1.in.1": 7}}); err != nil {
		t.Fatal(err)
	}
	if v := r.iolink["master/1"].state().Values["1.in.1"]; v != 0 {
		t.Fatalf("one master's port changed another's: %g", v)
	}
	c.IOLinkPorts[0].Variant = "PD_Missing"
	if err := r.apply(c); err == nil || !strings.Contains(err.Error(), "PD_Missing") {
		t.Fatalf("an unknown variant: %v", err)
	}
}

// Selectable submodules: the file's fixed ones are plugged, its used ones where the configuration
// names none, a reference without subslots may go into any of the module's; the catalog's module
// is not changed by plugging it.
func TestPlugSelectableSubmodules(t *testing.T) {
	item := func(id, ident string) *gsdml.SubmoduleItem {
		return &gsdml.SubmoduleItem{ID: id, SubmoduleIdentNumber: ident, IOData: &gsdml.IOData{Input: &gsdml.Input{DataItems: []*gsdml.DataItem{{DataType: "Unsigned8", TextID: "x"}}}}}
	}
	doc := &gsdml.Document{ProfileBody: &gsdml.ProfileBody{ApplicationProcess: &gsdml.ApplicationProcess{
		ModuleList: &gsdml.ModuleList{ModuleItems: []*gsdml.ModuleItem{{ID: "M", ModuleIdentNumber: "0x10", PhysicalSubslots: "1..4", UseableSubmodules: &gsdml.UseableSubmodules{SubmoduleItemRefs: []*gsdml.SubmoduleItemRef{
			{SubmoduleItemTarget: "FIX", AllowedInSubslots: "1", FixedInSubslots: "1"},
			{SubmoduleItemTarget: "USE", AllowedInSubslots: "2..3", UsedInSubslots: "2"},
			{SubmoduleItemTarget: "ANY"},
			{SubmoduleItemTarget: "MISSING"},
		}}}}},
		SubmoduleList: &gsdml.SubmoduleList{SubmoduleItems: []*gsdml.SubmoduleItem{item("FIX", "0x11"), item("USE", "0x12"), item("ANY", "0x13")}},
	}}}
	if c := selectableSubmodules(doc, 0x10); len(c) != 3 || c[2].Subslots != "1..4" {
		t.Fatalf("choices (the missing one left out) %+v", c)
	}
	catalogModule := model.Module{Name: "M", IdentNumber: 0x10, Submodules: make([]model.Submodule, 0, 4)}
	plug := func(sel map[string]string) (model.Module, error) {
		mod := catalogModule
		err := plugSelectableSubmodules(doc, 5, &mod, sel, map[[2]uint32]ioItems{}, map[[2]uint32][]*gsdml.ParameterRecordDataItem{})
		return mod, err
	}
	idents := func(m model.Module) (s []uint32) {
		for _, sm := range m.Submodules {
			s = append(s, uint32(sm.Subslot)<<8|sm.IdentNumber)
		}
		return s
	}
	a, err := plug(map[string]string{"5.4": "ANY"})
	if err != nil {
		t.Fatal(err)
	}
	b, err := plug(map[string]string{"5.2": "", "5.3": "USE"})
	if err != nil {
		t.Fatal(err)
	}
	if got := idents(a); len(got) != 3 || got[0] != 0x111 || got[1] != 0x212 || got[2] != 0x413 {
		t.Fatalf("fixed, used and chosen: %x", got)
	}
	if got := idents(b); len(got) != 2 || got[0] != 0x111 || got[1] != 0x312 {
		t.Fatalf("subslot 2 left empty: %x", got)
	}
	if got := idents(a); got[2] != 0x413 || len(catalogModule.Submodules) != 0 {
		t.Fatalf("one plugging changed another's: %x", got)
	}
	if _, err := plug(map[string]string{"5.1": "ANY"}); err == nil {
		t.Fatal("another submodule in the file's fixed subslot")
	}
}

func TestIOLinkRejectsOverlappingChannels(t *testing.T) {
	err := checkChannels(IOLinkPortConfig{Port: 1, PDInBits: 16, Channels: []IOLinkSignal{
		{ID: "a", BitOffset: 0, BitLength: 8}, {ID: "b", BitOffset: 7, BitLength: 2},
	}}, map[string]bool{})
	if err == nil || !strings.Contains(err.Error(), "overlaps") {
		t.Fatalf("overlap: %v", err)
	}
}

// testMasterModule is the test IO-Link master's module.
const testMasterModule = "IO-Link master, 8 ports"

// testMasterFile writes the GSDML file of an IO-Link master as several vendors' masters are: one
// module with eight ports, fixed in slot 1; each port a submodule in subslot 2..9 (port n in subslot
// n+1, API 0x4E01) of the width its device needs, its input data followed by the port qualifier
// (PQI), and the port parameters in record 0xB100. (Made at runtime: pn-device-sim ships no device
// description.)
func testMasterFile(t *testing.T, dir string) string {
	t.Helper()
	m := &model.Device{
		Identity: model.Identity{VendorID: testVendorID, DeviceID: 0x494F, VendorName: "Test", TypeOfStation: "Test IO-Link master",
			OrderID: "T-IOLM8", HardwareRevision: 1, SoftwareRevision: pnio.SoftwareRevision{Prefix: 'V', FunctionalEnhance: 2}},
		Capabilities: model.Capabilities{MaxARs: 1, MinDeviceInterval: 32, ConformanceClass: "A", Ports: 1, LLDP: true},
		DAP:          model.StandardDAP("IO-Link master", 0x100, 1),
		Catalog: []model.Module{{Name: testMasterModule, IdentNumber: 0x494F0100,
			Submodules: []model.Submodule{{Name: "IO-Link master", IdentNumber: 0x494F0101, Subslot: 1}}}},
	}
	doc, err := gsdml.FromModel(m, gsdml.GenerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	ap := doc.ProfileBody.ApplicationProcess
	dap := ap.DeviceAccessPointList.DeviceAccessPointItems[0]
	dap.PhysicalSlots = "0..1"
	dap.IOConfigData.MaxInputLength, dap.IOConfigData.MaxOutputLength = "1440", "1440" // (eight ports of 32 bytes and PQI)
	ref := dap.UseableModules.ModuleItemRefs[0]
	ref.AllowedInSlots, ref.FixedInSlots = "1", "1"
	mod := ap.ModuleList.ModuleItems[0]
	texts := &ap.ExternalTextList.PrimaryLanguage.Texts
	text := func(id, value string) string {
		*texts = append(*texts, &gsdml.Text{TextID: id, Value: value})
		return id
	}
	mod.PhysicalSubslots = "2..9"
	mod.SubslotList = &gsdml.SubslotList{}
	for n := 1; n <= 8; n++ {
		mod.SubslotList.SubslotItems = append(mod.SubslotList.SubslotItems, &gsdml.SubslotItem{SubslotNumber: fmt.Sprint(n + 1), TextID: text(fmt.Sprintf("IOL_Port%d", n), fmt.Sprintf("Port %d", n))})
	}
	for id, value := range map[string]string{"IOL_In": "Input data", "IOL_Out": "Output data", "IOL_PQI": "Port qualifier (PQI)", "IOL_DC": "DC", "IOL_DE": "DE", "IOL_PQ": "PQ",
		"IOL_Params": "Port parameters", "IOL_PortMode": "Port mode", "IOL_VendorID": "Vendor ID", "IOL_DeviceID": "Device ID"} {
		text(id, value)
	}
	mod.UseableSubmodules = &gsdml.UseableSubmodules{}
	ap.SubmoduleList = &gsdml.SubmoduleList{}
	add := func(id, name string, ident uint32, in, outLen int, port bool) {
		si := &gsdml.SubmoduleItem{ID: id, SubmoduleIdentNumber: fmt.Sprintf("0x%08X", ident), API: "19969", MayIssueProcessAlarm: "false",
			ModuleInfo: &gsdml.ModuleInfo{Name: &gsdml.Name{TextID: text(id, name)}, InfoText: &gsdml.InfoText{TextID: id}},
			IOData:     &gsdml.IOData{}}
		if port {
			si.IOData = &gsdml.IOData{Input: &gsdml.Input{}}
			if in > 0 {
				si.IOData.Input.DataItems = append(si.IOData.Input.DataItems, &gsdml.DataItem{DataType: "OctetString", Length: fmt.Sprint(in), TextID: "IOL_In"})
			}
			si.IOData.Input.DataItems = append(si.IOData.Input.DataItems, &gsdml.DataItem{DataType: "Unsigned8", UseAsBits: "true", TextID: "IOL_PQI",
				BitDataItems: []*gsdml.BitDataItem{{BitOffset: "5", TextID: "IOL_DC"}, {BitOffset: "6", TextID: "IOL_DE"}, {BitOffset: "7", TextID: "IOL_PQ"}}})
			if outLen > 0 {
				si.IOData.Output = &gsdml.Output{DataItems: []*gsdml.DataItem{{DataType: "OctetString", Length: fmt.Sprint(outLen), TextID: "IOL_Out"}}}
			}
			si.RecordDataList = &gsdml.RecordDataList{ParameterRecordDataItems: []*gsdml.ParameterRecordDataItem{{
				Index: "45312", Length: "12", Name: &gsdml.Name{TextID: "IOL_Params"},
				Consts: []*gsdml.Const{{Data: "0x00,0x01,0x0B,0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x00,0x00"}},
				Refs: []*gsdml.Ref{
					{DataType: "BitArea", ByteOffset: "2", BitOffset: "0", BitLength: "4", DefaultValue: "11", AllowedValues: "11", TextID: "IOL_PortMode"},
					{DataType: "Unsigned16", ByteOffset: "5", DefaultValue: "0", AllowedValues: "0..65535", TextID: "IOL_VendorID"},
					{DataType: "Unsigned32", ByteOffset: "7", DefaultValue: "0", AllowedValues: "0..16777215", TextID: "IOL_DeviceID"},
				},
			}}}
		}
		ap.SubmoduleList.SubmoduleItems = append(ap.SubmoduleList.SubmoduleItems, si)
		mod.UseableSubmodules.SubmoduleItemRefs = append(mod.UseableSubmodules.SubmoduleItemRefs, &gsdml.SubmoduleItemRef{SubmoduleItemTarget: id, AllowedInSubslots: "2..9"})
	}
	add("PORT_OFF", "Port deactivated", 0x494F0200, 0, 0, false)
	for i, n := range []int{1, 2, 4, 8, 16, 32} {
		k := uint32(i + 1)
		add(fmt.Sprintf("PORT_%dI", n), fmt.Sprintf("IO-Link %d bytes in", n), 0x494F0210+k, n, 0, true)
		add(fmt.Sprintf("PORT_%dO", n), fmt.Sprintf("IO-Link %d bytes out", n), 0x494F0220+k, 0, n, true)
		add(fmt.Sprintf("PORT_%dIO", n), fmt.Sprintf("IO-Link %d bytes in/out", n), 0x494F0230+k, n, n, true)
	}
	return writeDoc(t, doc, filepath.Join(dir, "GSDML-test-iolink-master.xml"))
}

// ioLinkRig is a rig on demo with the test master and the demo devices on ports 1 and 2, its files
// in a temporary folder (the rig's path set, the rig not applied).
func ioLinkRig(t *testing.T) (*rig, Config) {
	t.Helper()
	dir := t.TempDir()
	for name, x := range map[string]string{"demo-sensor.xml": demoSensorIODD, "demo-valve.xml": demoValveIODD} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(x), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	master := testMasterFile(t, dir)
	r := &rig{}
	r.setPath(filepath.Join(dir, "rig.json"))
	return r, Config{Interface: Demo,
		Stations:    []StationConfig{{Name: "iol-master-1", IP: "dcp", GSDML: filepath.Base(master), Slots: map[string]string{"1": testMasterModule}}},
		IOLinkPorts: []IOLinkPortConfig{{Port: 1, IODD: "demo-sensor.xml"}, {Port: 2, IODD: "demo-valve.xml"}}}
}

// The demo devices' IODDs: made up, for the tests.
const demoSensorIODD = `<?xml version="1.0" encoding="UTF-8"?>
<!-- A made-up IO-Link sensor (not a real device): temperature in 0.1 °C, a distance in mm and two
     switching outputs, 4 bytes of input process data. -->
<IODevice xmlns="http://www.io-link.com/IODD/2010/10" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <ProfileBody>
    <DeviceIdentity vendorId="65534" vendorName="Rig Demo" deviceId="5666980">
      <VendorText textId="T_Vendor"/>
      <DeviceName textId="T_Device"/>
      <DeviceVariantCollection>
        <DeviceVariant productId="DEMO-TD-1"><Name textId="T_Device"/><Description textId="T_Description"/></DeviceVariant>
      </DeviceVariantCollection>
    </DeviceIdentity>
    <DeviceFunction>
      <DatatypeCollection>
        <Datatype id="DT_Switch" xsi:type="BooleanT"/>
      </DatatypeCollection>
      <ProcessDataCollection>
        <ProcessData id="PD_Sensor">
          <ProcessDataIn id="PDI" bitLength="32">
            <Datatype xsi:type="RecordT" bitLength="32" subindexAccessSupported="false">
              <RecordItem subindex="1" bitOffset="16">
                <SimpleDatatype xsi:type="IntegerT" bitLength="16"><ValueRange lowerValue="-400" upperValue="1500"/></SimpleDatatype>
                <Name textId="T_Temperature"/>
              </RecordItem>
              <RecordItem subindex="2" bitOffset="2">
                <SimpleDatatype xsi:type="UIntegerT" bitLength="14"><ValueRange lowerValue="0" upperValue="10000"/></SimpleDatatype>
                <Name textId="T_Distance"/>
              </RecordItem>
              <RecordItem subindex="3" bitOffset="1"><DatatypeRef datatypeId="DT_Switch"/><Name textId="T_SSC2"/></RecordItem>
              <RecordItem subindex="4" bitOffset="0"><DatatypeRef datatypeId="DT_Switch"/><Name textId="T_SSC1"/></RecordItem>
            </Datatype>
            <Name textId="T_PDI"/>
          </ProcessDataIn>
        </ProcessData>
      </ProcessDataCollection>
      <UserInterface>
        <ProcessDataRefCollection>
          <ProcessDataRef processDataId="PDI">
            <ProcessDataRecordItemInfo subindex="1" gradient="0.1" offset="0" unitCode="1001" displayFormat="Dec.1"/>
            <ProcessDataRecordItemInfo subindex="2" gradient="1" offset="0" unitCode="1013" displayFormat="Dec"/>
          </ProcessDataRef>
        </ProcessDataRefCollection>
      </UserInterface>
    </DeviceFunction>
  </ProfileBody>
  <ExternalTextCollection>
    <PrimaryLanguage xml:lang="en">
      <Text id="T_Vendor" value="Rig Demo (example vendor)"/>
      <Text id="T_Device" value="Demo temperature and distance sensor"/>
      <Text id="T_Description" value="Made-up sensor for pn-device-sim's tests"/>
      <Text id="T_PDI" value="Process data in"/>
      <Text id="T_Temperature" value="Temperature"/>
      <Text id="T_Distance" value="Distance"/>
      <Text id="T_SSC1" value="Switching output 1"/>
      <Text id="T_SSC2" value="Switching output 2"/>
    </PrimaryLanguage>
  </ExternalTextCollection>
</IODevice>
`

const demoValveIODD = `<?xml version="1.0" encoding="UTF-8"?>
<!-- A made-up IO-Link valve (not a real device): the PLC sends a position setpoint in 0.1 % and an
     enable bit, the valve reports its position and an error bit. -->
<IODevice xmlns="http://www.io-link.com/IODD/2010/10" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance">
  <ProfileBody>
    <DeviceIdentity vendorId="65534" vendorName="Rig Demo" deviceId="5666981">
      <DeviceName textId="T_Device"/>
      <DeviceVariantCollection>
        <DeviceVariant productId="DEMO-VP-1"><Name textId="T_Device"/></DeviceVariant>
      </DeviceVariantCollection>
    </DeviceIdentity>
    <DeviceFunction>
      <ProcessDataCollection>
        <ProcessData id="PD_Valve">
          <ProcessDataIn id="PDI" bitLength="16">
            <Datatype xsi:type="RecordT" bitLength="16">
              <RecordItem subindex="1" bitOffset="1">
                <SimpleDatatype xsi:type="UIntegerT" bitLength="15"><ValueRange lowerValue="0" upperValue="1000"/></SimpleDatatype>
                <Name textId="T_Position"/>
              </RecordItem>
              <RecordItem subindex="2" bitOffset="0"><SimpleDatatype xsi:type="BooleanT"/><Name textId="T_Error"/></RecordItem>
            </Datatype>
          </ProcessDataIn>
          <ProcessDataOut id="PDO" bitLength="16">
            <Datatype xsi:type="RecordT" bitLength="16">
              <RecordItem subindex="1" bitOffset="1">
                <SimpleDatatype xsi:type="UIntegerT" bitLength="15"><ValueRange lowerValue="0" upperValue="1000"/></SimpleDatatype>
                <Name textId="T_Setpoint"/>
              </RecordItem>
              <RecordItem subindex="2" bitOffset="0"><SimpleDatatype xsi:type="BooleanT"/><Name textId="T_Enable"/></RecordItem>
            </Datatype>
          </ProcessDataOut>
        </ProcessData>
      </ProcessDataCollection>
      <UserInterface>
        <ProcessDataRefCollection>
          <ProcessDataRef processDataId="PDI"><ProcessDataRecordItemInfo subindex="1" gradient="0.1" offset="0" unitCode="1342"/></ProcessDataRef>
          <ProcessDataRef processDataId="PDO"><ProcessDataRecordItemInfo subindex="1" gradient="0.1" offset="0" unitCode="1342"/></ProcessDataRef>
        </ProcessDataRefCollection>
      </UserInterface>
    </DeviceFunction>
  </ProfileBody>
  <ExternalTextCollection>
    <PrimaryLanguage xml:lang="en">
      <Text id="T_Device" value="Demo proportional valve"/>
      <Text id="T_Position" value="Position"/>
      <Text id="T_Error" value="Error"/>
      <Text id="T_Setpoint" value="Setpoint"/>
      <Text id="T_Enable" value="Enable"/>
    </PrimaryLanguage>
  </ExternalTextCollection>
</IODevice>
`
