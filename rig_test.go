package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-profinet/dcp"
	"github.com/otfabric/go-profinet/gsdml"
	"github.com/otfabric/go-profinet/model"
	"github.com/otfabric/go-profinet/pnio"
)

// testVendorID is the tests' vendor ID: no manufacturer's in PI's table (pn-device-sim ships no
// device description, and its tests' files claim no one's ID).
const testVendorID = 0xFFFE

// A GSDML file of a remote I/O station with four module types, none plugged, its channels described
// as vendors do: digital ones as bytes used as bits, analog ones as a 16-bit integer each.
func vendorFile(t *testing.T, dir string) string {
	return writeDoc(t, remoteIODoc(t, model.Identity{VendorID: testVendorID, DeviceID: 0x0042, VendorName: "Test", TypeOfStation: "Test remote IO", OrderID: "T-1", HardwareRevision: 1,
		SoftwareRevision: pnio.SoftwareRevision{Prefix: 'V', FunctionalEnhance: 1}}), filepath.Join(dir, "GSDML-test.xml"))
}

// remoteIODoc is the station of vendorFile with the identity id.
func remoteIODoc(t *testing.T, id model.Identity) *gsdml.Document {
	sub := func(in, out uint16) []model.Submodule {
		return []model.Submodule{{Name: "Channels", IdentNumber: uint32(in)<<8 | uint32(out), Subslot: 1, InputLen: in, OutputLen: out}}
	}
	m := &model.Device{
		Identity:     id,
		Capabilities: model.Capabilities{MaxARs: 1, MinDeviceInterval: 32, ConformanceClass: "A", Ports: 1, LLDP: true},
		DAP:          model.StandardDAP("Head module", 0x100, 1),
		Catalog: []model.Module{
			{Name: "DI 8", IdentNumber: 0x1001, Submodules: sub(1, 0)},
			{Name: "DQ 8", IdentNumber: 0x1002, Submodules: sub(0, 1)},
			{Name: "AI 4", IdentNumber: 0x1003, Submodules: sub(8, 0)},
			{Name: "AQ 2", IdentNumber: 0x1004, Submodules: sub(0, 4)},
		},
	}
	doc, err := gsdml.FromModel(m, gsdml.GenerateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	doc.ProfileBody.ApplicationProcess.DeviceAccessPointList.DeviceAccessPointItems[0].PhysicalSlots = "0..8" // (as a vendor's head module has slots)
	// (the generator writes each direction as one octet string: the channels as a vendor's file has them)
	for _, mi := range doc.ProfileBody.ApplicationProcess.ModuleList.ModuleItems {
		for _, vs := range mi.VirtualSubmoduleList.VirtualSubmoduleItems {
			for _, d := range []*gsdml.IOData{vs.IOData} {
				for _, io := range []*[]*gsdml.DataItem{inItems(d), outItems(d)} {
					if io == nil || len(*io) != 1 {
						continue
					}
					di := (*io)[0]
					n, _ := gsdml.ParseUint16(di.Length)
					var items []*gsdml.DataItem
					for i := 0; i < int(n); {
						if n%2 == 0 && n > 1 { // analog: a 16-bit integer per channel
							items = append(items, &gsdml.DataItem{DataType: "Integer16", TextID: di.TextID})
							i += 2
						} else {
							items = append(items, &gsdml.DataItem{DataType: "Unsigned8", TextID: di.TextID, UseAsBits: "true"})
							i++
						}
					}
					*io = items
				}
			}
		}
	}
	return doc
}

func writeDoc(t *testing.T, doc *gsdml.Document, path string) string {
	b, err := gsdml.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func inItems(d *gsdml.IOData) *[]*gsdml.DataItem {
	if d == nil || d.Input == nil {
		return nil
	}
	return &d.Input.DataItems
}

func outItems(d *gsdml.IOData) *[]*gsdml.DataItem {
	if d == nil || d.Output == nil {
		return nil
	}
	return &d.Output.DataItems
}

func call(t *testing.T, srv *httptest.Server, method, path, body string, want int, into any) {
	t.Helper()
	req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(resp.Body)
	if resp.StatusCode != want {
		t.Fatalf("%s %s: %d %s, want %d", method, path, resp.StatusCode, buf.String(), want)
	}
	if into != nil {
		if err := json.Unmarshal(buf.Bytes(), into); err != nil {
			t.Fatalf("%s %s: %v in %s", method, path, err, buf.String())
		}
	}
}

// A rig configured through the API runs its station on the demo network: the demo PLC connects,
// inputs set through the API are the station's, the PLC's outputs reach it; a configuration that
// does not run is kept with why; the rig saves to a file; a vendor's zip uploads into the library.
func TestARigThroughTheAPI(t *testing.T) {
	dir := t.TempDir()
	file := vendorFile(t, dir)
	r := &rig{}
	r.setPath(filepath.Join(dir, "rig.json"))
	srv := httptest.NewServer((&api{r: r, library: filepath.Join(dir, "gsdml")}).routes())
	defer srv.Close()
	defer r.apply(Config{})

	var daps []DAP
	call(t, srv, "GET", "/api/gsdml/daps?file=GSDML-test.xml", "", 200, &daps) // (relative to the rig's folder)
	var cat Catalog
	call(t, srv, "GET", "/api/gsdml/catalog?file="+file, "", 200, &cat)
	if len(daps) != 1 || len(cat.Modules) != 4 || cat.Modules[2].Name != "AI 4" || cat.Modules[2].In != 8 {
		t.Fatalf("daps %+v, catalog %+v", daps, cat)
	}

	rigJSON := `{"interface":"demo","stations":[{"name":"rio-1","gsdml":"GSDML-test.xml","slots":{"1":"DI 8","2":"DQ 8","3":"AI 4","4":"AQ 2"}}]}`
	call(t, srv, "PUT", "/api/config", rigJSON, 204, nil)
	var sts []StationInfo
	call(t, srv, "GET", "/api/stations", "", 200, &sts)
	if len(sts) != 1 || len(sts[0].Slots) != 4 || len(sts[0].Slots[2].Subs[0].Items) != 4 || sts[0].Slots[2].Subs[0].Items[3].Offset != 6 {
		t.Fatalf("stations %+v", sts)
	}
	call(t, srv, "POST", "/api/stations/rio-1/inputs", `[{"slot":1,"subslot":1,"offset":0,"size":1,"bit":3,"on":true},{"slot":3,"subslot":1,"offset":6,"data":"6c00"}]`, 204, nil)
	call(t, srv, "POST", "/api/stations/rio-1/inputs", `{"slot":3,"subslot":1,"offset":7,"data":"0102"}`, 400, nil)
	// a batch with a write to a submodule without inputs changes nothing
	call(t, srv, "POST", "/api/stations/rio-1/inputs", `[{"slot":3,"subslot":1,"offset":0,"data":"0102"},{"slot":2,"subslot":1,"offset":0,"data":""}]`, 400, nil)
	deadline := time.Now().Add(10 * time.Second)
	for {
		var st State
		call(t, srv, "GET", "/api/stations/rio-1/state", "", 200, &st)
		if st.Conn.State == "Data" && st.In["1.1"] == "08" && st.In["3.1"] == "0000000000006c00" && st.Out["2.1"].Good && st.Out["2.1"].Data != "00" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("state %+v", st)
		}
		time.Sleep(50 * time.Millisecond)
	}

	// a refused channel request changes nothing; a channel set normalized lands raw
	call(t, srv, "POST", "/api/stations/rio-1/channels", `{"3.1.in.0":{"raw":5},"9.9.in.0":{"raw":1}}`, 400, nil)
	call(t, srv, "POST", "/api/stations/rio-1/channels", `{"3.1.in.1":{"normalized":0.5},"1.1.in.0":{"on":true}}`, 204, nil)
	var chans []Channel
	call(t, srv, "GET", "/api/stations/rio-1/channels", "", 200, &chans)
	for _, c := range chans {
		switch c.ID {
		case "3.1.in.0":
			if *c.Raw != 0 {
				t.Fatalf("a refused request set %s to %v", c.ID, *c.Raw)
			}
		case "3.1.in.1":
			if *c.Raw != 13824 || c.Kind != "analog" {
				t.Fatalf("%s %+v", c.ID, c)
			}
		case "1.1.in.0", "1.1.in.3":
			if !*c.On {
				t.Fatalf("%s off", c.ID)
			}
		}
	}
	call(t, srv, "PUT", "/api/config", `{"interface":"demo","stations":[{"name":"rio-1","gsdml":"GSDML-test.xml","slots":{"1":"DI 8"},"channels":{"1.1.in.0":{"unit":"V","hi":10,"rawHi":27648}}}]}`, 422, nil)

	call(t, srv, "PUT", "/api/config", `{"interface":"demo","stations":[{"name":"rio-1","gsdml":"GSDML-test.xml","slots":{"1":"DI 99"}}]}`, 422, nil)
	var got struct {
		Config Config `json:"config"`
		Error  string `json:"error"`
	}
	call(t, srv, "GET", "/api/config", "", 200, &got)
	if !strings.Contains(got.Error, "DI 99") || got.Config.Stations[0].Slots["1"] != "DI 99" {
		t.Fatalf("config after a failed apply %+v", got)
	}
	call(t, srv, "GET", "/api/stations", "", 200, &sts)
	if len(sts) != 0 {
		t.Fatalf("stations of a configuration that does not run: %+v", sts)
	}

	call(t, srv, "PUT", "/api/config", `{"interface":"demo","stations":[{"name":"rio-1","gsdml":"GSDML-test.xml","slots":{"01":"DI 8"}}]}`, 422, nil)
	// a PUT expecting another rig than the one running is refused, and tells the current number
	req, _ := http.NewRequest("PUT", srv.URL+"/api/config", strings.NewReader(rigJSON))
	req.Header.Set("X-Rig-Expect", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict || resp.Header.Get("X-Rig-Gen") == "1" || resp.Header.Get("X-Rig-Gen") == "" {
		t.Fatalf("a stale PUT: %d, rig %q", resp.StatusCode, resp.Header.Get("X-Rig-Gen"))
	}
	req, _ = http.NewRequest("POST", srv.URL+"/api/config/save", nil)
	req.Header.Set("X-Rig-Expect", "1")
	if resp, err = http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("a stale save: %d", resp.StatusCode)
	}
	call(t, srv, "PUT", "/api/config", rigJSON, 204, nil)
	// saved into another folder, the file's path is rewritten so it still finds the file
	call(t, srv, "POST", "/api/config/save?path="+filepath.Join(dir, "elsewhere", "rig2.json"), "", 500, nil) // (no such folder)
	_ = os.Mkdir(filepath.Join(dir, "elsewhere"), 0o755)
	call(t, srv, "POST", "/api/config/save?path="+filepath.Join(dir, "elsewhere", "rig2.json"), "", 200, nil)
	if c, err := readConfig(filepath.Join(dir, "elsewhere", "rig2.json")); err != nil || c.Stations[0].GSDML != file {
		t.Fatalf("saved elsewhere: %+v %v", c, err)
	}
	r.setPath(filepath.Join(dir, "rig.json")) // (back to the first folder, the rig's GSDML relative to it)
	call(t, srv, "PUT", "/api/config", rigJSON, 204, nil)
	call(t, srv, "POST", "/api/config/save", "", 200, nil)
	saved, err := readConfig(r.getPath())
	if err != nil || saved.Interface != Demo || saved.Stations[0].Slots["3"] != "AI 4" {
		t.Fatalf("saved %+v %v", saved, err)
	}

	var zbuf bytes.Buffer
	zw := zip.NewWriter(&zbuf)
	w, _ := zw.Create("vendor/GSDML-V2.4-Test-1.xml")
	b, _ := os.ReadFile(file)
	_, _ = w.Write(b)
	w, _ = zw.Create("vendor/GSDML-Test-1.bmp")
	_, _ = w.Write([]byte("BM"))
	_ = zw.Close()
	call(t, srv, "POST", "/api/gsdml?name=vendor.zip", zbuf.String(), 200, nil)
	var files []string
	call(t, srv, "GET", "/api/gsdml", "", 200, &files)
	if strings.Join(files, ",") != "GSDML-test.xml,gsdml/GSDML-V2.4-Test-1.xml" {
		t.Fatalf("library %v", files)
	}
	call(t, srv, "POST", "/api/gsdml?name=UPPER.XML", string(b), 200, nil)
	call(t, srv, "GET", "/api/gsdml", "", 200, &files)
	if !strings.Contains(strings.Join(files, ","), "gsdml/UPPER.XML") {
		t.Fatalf("an upper-case .XML is not listed: %v", files)
	}
}

// A module the file fixes in a slot is plugged without the configuration naming it, and no other
// module goes there.
func TestFixedModules(t *testing.T) {
	dir := t.TempDir()
	file := vendorFile(t, dir)
	doc, err := parseFile(file)
	if err != nil {
		t.Fatal(err)
	}
	d, _ := dapItem(doc, "")
	for _, r := range d.UseableModules.ModuleItemRefs {
		r.AllowedInSlots = "1..8"
	}
	d.UseableModules.ModuleItemRefs[0].FixedInSlots = "5" // DI 8
	out, _ := gsdml.Marshal(doc)
	fixedFile := filepath.Join(dir, "GSDML-fixed.xml")
	if err := os.WriteFile(fixedFile, out, 0o600); err != nil {
		t.Fatal(err)
	}
	b, err := build(StationConfig{Name: "s", GSDML: fixedFile, Slots: map[string]string{"1": "AI 4"}})
	if err != nil || len(b.m.Slots) != 2 || b.m.Slots[1].Number != 5 || b.m.Slots[1].Module.Name != "DI 8" {
		t.Fatalf("fixed module: %+v %v", b, err)
	}
	if _, err := build(StationConfig{Name: "s", GSDML: fixedFile, Slots: map[string]string{"5": "AI 4"}}); err == nil {
		t.Fatal("another module took a fixed slot")
	}
	if _, err := build(StationConfig{Name: "s", GSDML: fixedFile, Slots: map[string]string{"9": "AI 4"}}); err == nil {
		t.Fatal("a module went into a slot its reference does not allow")
	}

	// two modules the file fixes in one slot: the file's fault, whatever the configuration names
	d.UseableModules.ModuleItemRefs[1].FixedInSlots = "5" // DQ 8
	// and a module one reference lets anywhere stays allowed anywhere
	d.UseableModules.ModuleItemRefs = append(d.UseableModules.ModuleItemRefs, &gsdml.ModuleItemRef{ModuleItemTarget: d.UseableModules.ModuleItemRefs[2].ModuleItemTarget})
	out, _ = gsdml.Marshal(doc)
	clashFile := filepath.Join(dir, "GSDML-clash.xml")
	if err := os.WriteFile(clashFile, out, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := build(StationConfig{Name: "s", GSDML: clashFile, Slots: map[string]string{"5": "DI 8"}}); err == nil || !strings.Contains(err.Error(), "fixes both") {
		t.Fatalf("a clash of fixed modules: %v", err)
	}
	clash, _ := parseFile(clashFile)
	cat, err := catalog(clash, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range cat.Modules {
		if m.Name == "AI 4" && m.Slots != "" {
			t.Fatalf("AI 4, let anywhere by one reference, is limited to %q", m.Slots)
		}
	}
}

// On a real interface a PLC may set only the address the station has.
func TestKeepAddr(t *testing.T) {
	own := dcp.IPSuite{Addr: netip.MustParseAddr("192.168.0.2"), Mask: netip.MustParseAddr("255.255.255.0")}
	if err := keepAddr(own)(own, false); err != nil {
		t.Fatal(err)
	}
	other := own
	other.Addr = netip.MustParseAddr("192.168.0.50")
	if err := keepAddr(own)(other, true); err == nil {
		t.Fatal("another address taken")
	}
	if err := keepAddr(own)(dcp.IPSuite{}, false); err != nil {
		t.Fatalf("a factory reset to no address: %v", err)
	}
}

// A host's address needs a mask of 1 to 30 bits, and is not its network's own or broadcast one.
func TestHostAddr(t *testing.T) {
	a := netip.MustParseAddr("192.168.0.21")
	if err := hostAddr(a, netip.MustParseAddr("255.255.255.0")); err != nil {
		t.Fatal(err)
	}
	for _, m := range []string{"255.255.255.255", "255.255.255.254", "0.0.0.0", "255.0.255.0"} {
		if hostAddr(a, netip.MustParseAddr(m)) == nil {
			t.Errorf("mask %s taken", m)
		}
	}
	if hostAddr(netip.MustParseAddr("192.168.0.0"), netip.MustParseAddr("255.255.255.0")) == nil || hostAddr(netip.MustParseAddr("192.168.0.255"), netip.MustParseAddr("255.255.255.0")) == nil {
		t.Error("a network's own or broadcast address taken")
	}
}
