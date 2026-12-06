package main

import (
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/otfabric/go-profinet/gsdml"
	"github.com/otfabric/go-profinet/model"
	"github.com/otfabric/go-profinet/pnio"
)

// exampleFile writes the manual's example device: the test station with parameters as a
// vendor's file has them (an input delay, a range per analog channel as a menu, a wire break
// diagnosis), made up here, so that the manual shows no vendor's device.
func exampleFile(t *testing.T, dir string) string {
	doc := remoteIODoc(t, model.Identity{VendorID: testVendorID, DeviceID: 0x0001, VendorName: "Example", TypeOfStation: "Example remote IO", OrderID: "EX-100", HardwareRevision: 1,
		SoftwareRevision: pnio.SoftwareRevision{Prefix: 'V', FunctionalEnhance: 1}})
	ap := doc.ProfileBody.ApplicationProcess
	lang := ap.ExternalTextList.PrimaryLanguage
	text := func(id, v string) string {
		lang.Texts = append(lang.Texts, &gsdml.Text{TextID: id, Value: v})
		return id
	}
	if ap.ValueList == nil {
		ap.ValueList = &gsdml.ValueList{}
	}
	menu := func(id string, items ...string) {
		vi := &gsdml.ValueItem{ID: id, Assignments: &gsdml.Assignments{}}
		for i, s := range items {
			vi.Assignments.Assigns = append(vi.Assignments.Assigns, &gsdml.Assign{Content: strconv.Itoa(i), TextID: text(fmt.Sprintf("%s_%d", id, i), s)})
		}
		ap.ValueList.ValueItems = append(ap.ValueList.ValueItems, vi)
	}
	menu("VI_Delay", "0.05 ms", "3 ms", "15 ms")
	menu("VI_AI", "Deactivated", "Voltage +/- 10 V", "Current 0..20 mA", "Current 4..20 mA")
	menu("VI_AQ", "Deactivated", "Voltage +/- 10 V", "Voltage 0..10 V", "Current 4..20 mA")
	for _, mi := range ap.ModuleList.ModuleItems {
		name := doc.Text(mi.ModuleInfo.Name.TextID)
		var refs []*gsdml.Ref
		ref := func(typ, vi, def, allowed, what string) {
			refs = append(refs, &gsdml.Ref{DataType: typ, ByteOffset: strconv.Itoa(len(refs)), ValueItemTarget: vi, DefaultValue: def, AllowedValues: allowed,
				TextID: text(fmt.Sprintf("T_%s_%d", name, len(refs)), what)})
		}
		switch name {
		case "DI 8":
			ref("Unsigned8", "VI_Delay", "1", "0..2", "Input delay")
		case "AI 4", "AQ 2":
			vi, what, n := "VI_AI", "Channel %d type/range of measurement", 4
			if name == "AQ 2" {
				vi, what, n = "VI_AQ", "Channel %d output type/range", 2
			}
			for ch := range n {
				ref("Unsigned8", vi, "3", "0..3", fmt.Sprintf(what, ch))
			}
			refs = append(refs, &gsdml.Ref{DataType: "Bit", ByteOffset: strconv.Itoa(n), BitOffset: "0", DefaultValue: "1", TextID: text("T_"+name+"_wb", "Diagnostics: wire break")})
		default:
			continue
		}
		length := len(refs)
		rec := &gsdml.ParameterRecordDataItem{Index: "128", Length: strconv.Itoa(length), Name: &gsdml.Name{TextID: text("T_"+name+"_prm", "Parameters")}, Refs: refs}
		for _, vs := range mi.VirtualSubmoduleList.VirtualSubmoduleItems {
			vs.RecordDataList = &gsdml.RecordDataList{ParameterRecordDataItems: []*gsdml.ParameterRecordDataItem{rec}}
		}
	}
	return writeDoc(t, doc, filepath.Join(dir, "GSDML-example.xml"))
}

// The example device's channels get their kind and range from its parameters, on the demo
// network. With PNSIM_EXAMPLE_DIR set, the file and a rig for it stay there (for the manual's
// screenshots, docs/shots.sh).
func TestExampleDevice(t *testing.T) {
	dir := os.Getenv("PNSIM_EXAMPLE_DIR")
	if dir == "" {
		dir = t.TempDir()
	}
	exampleFile(t, dir)
	rigJSON := `{"interface":"demo","stations":[{"name":"rio-1","gsdml":"GSDML-example.xml","slots":{"1":"DI 8","2":"DQ 8","3":"AI 4","4":"AQ 2"}}]}`
	if err := os.WriteFile(filepath.Join(dir, "rig.json"), []byte(rigJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	r := &rig{}
	r.setPath(filepath.Join(dir, "rig.json"))
	srv := httptest.NewServer((&api{r: r, library: dir}).routes())
	defer srv.Close()
	defer r.apply(Config{})
	call(t, srv, "PUT", "/api/config", rigJSON, 204, nil)
	deadline := time.Now().Add(10 * time.Second)
	for {
		var chans []Channel
		call(t, srv, "GET", "/api/stations/rio-1/channels", "", 200, &chans)
		kinds := map[string]string{}
		for _, c := range chans {
			kinds[c.ID] = fmt.Sprintf("%s %g..%g %s", c.Kind, c.Lo, c.Hi, c.Unit)
		}
		if kinds["3.1.in.0"] == "current 4..20 mA" && kinds["4.1.out.1"] == "current 4..20 mA" && kinds["1.1.in.0"] == "digital 0..0 " {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("channels %v", kinds)
		}
		time.Sleep(50 * time.Millisecond)
	}
	// the manual comes with the page
	call(t, srv, "GET", "/manual/", "", 200, nil)
	// what it is: its version, license and the components with theirs
	var ab About
	call(t, srv, "GET", "/api/about", "", 200, &ab)
	if ab.Name != "pn-device-sim" || ab.License != "MIT" || ab.Version == "" || !slices.ContainsFunc(ab.Components, func(c Component) bool { return c.Name == "github.com/otfabric/go-profinet" && c.License == "MIT" }) {
		t.Errorf("about: %+v", ab)
	}
	call(t, srv, "GET", "/manual/how-to/connection-losses.html", "", 200, nil)
}

// A BitArea parameter without a BitLength (as published files have it) is one bit wide, not a
// malformed record that makes the whole file unusable.
func TestBitAreaWithoutLength(t *testing.T) {
	doc := remoteIODoc(t, model.Identity{VendorID: testVendorID, DeviceID: 0x0002, VendorName: "Test", TypeOfStation: "Test remote IO", OrderID: "T-2", HardwareRevision: 1,
		SoftwareRevision: pnio.SoftwareRevision{Prefix: 'V', FunctionalEnhance: 1}})
	ap := doc.ProfileBody.ApplicationProcess
	ap.ExternalTextList.PrimaryLanguage.Texts = append(ap.ExternalTextList.PrimaryLanguage.Texts, &gsdml.Text{TextID: "T_used", Value: "Channel used"}, &gsdml.Text{TextID: "T_rec", Value: "Parameters"})
	for _, mi := range ap.ModuleList.ModuleItems {
		for _, vs := range mi.VirtualSubmoduleList.VirtualSubmoduleItems {
			vs.RecordDataList = &gsdml.RecordDataList{ParameterRecordDataItems: []*gsdml.ParameterRecordDataItem{{Index: "128", Length: "2", Name: &gsdml.Name{TextID: "T_rec"},
				Refs: []*gsdml.Ref{{DataType: "BitArea", ByteOffset: "1", BitOffset: "0", DefaultValue: "1", AllowedValues: "0 1", TextID: "T_used"}}}}}
		}
	}
	path := writeDoc(t, doc, filepath.Join(t.TempDir(), "GSDML-bitarea.xml"))
	if _, err := build(StationConfig{Name: "s", GSDML: path, Slots: map[string]string{"1": "AI 4"}}); err != nil {
		t.Fatal(err)
	}
}

// A module's full scale moves its analog channels' nominal range off 27648; a channel's own
// scaling still wins, and a slot the station does not have is refused.
func TestFullScale(t *testing.T) {
	dir := t.TempDir()
	exampleFile(t, dir)
	r := &rig{}
	r.setPath(filepath.Join(dir, "rig.json"))
	srv := httptest.NewServer((&api{r: r, library: dir}).routes())
	defer srv.Close()
	defer r.apply(Config{})
	const st = `{"interface":"demo","stations":[{"name":"rio-1","gsdml":"GSDML-example.xml","slots":{"3":"AI 4"},%s}]}`
	call(t, srv, "PUT", "/api/config", fmt.Sprintf(st, `"fullScale":{"5":30000}`), 422, nil)
	call(t, srv, "PUT", "/api/config", fmt.Sprintf(st, `"fullScale":{"3":30000},"channels":{"3.1.in.1":{"unit":"V","lo":0,"hi":10,"rawLo":0,"rawHi":27648}}`), 204, nil)
	call(t, srv, "POST", "/api/stations/rio-1/channels", `{"3.1.in.0":{"physical":20},"3.1.in.1":{"physical":10}}`, 204, nil)
	var chans []Channel
	call(t, srv, "GET", "/api/stations/rio-1/channels", "", 200, &chans)
	raw := map[string]float64{}
	for _, c := range chans {
		if c.Raw != nil {
			raw[c.ID] = *c.Raw
		}
	}
	if raw["3.1.in.0"] != 30000 || raw["3.1.in.1"] != 27648 {
		t.Fatalf("raw %v", raw)
	}
}

// The app saves every rig applied to its file: a restart finds it again.
func TestAutosave(t *testing.T) {
	dir := t.TempDir()
	exampleFile(t, dir)
	r := &rig{}
	r.setPath(filepath.Join(dir, "rig.json"))
	srv := httptest.NewServer((&api{r: r, library: dir, autosave: true}).routes())
	defer srv.Close()
	defer r.apply(Config{})
	call(t, srv, "PUT", "/api/config", `{"interface":"demo","stations":[{"name":"rio-9","gsdml":"GSDML-example.xml","slots":{"1":"DI 8"}}]}`, 204, nil)
	c, err := readConfig(filepath.Join(dir, "rig.json"))
	if err != nil || len(c.Stations) != 1 || c.Stations[0].Name != "rio-9" {
		t.Fatalf("saved %+v, %v", c, err)
	}
}

// A process alarm reaches the PLC (the demo PLC acknowledges it); without a PLC it is refused.
func TestProcessAlarm(t *testing.T) {
	dir := t.TempDir()
	exampleFile(t, dir)
	r := &rig{}
	r.setPath(filepath.Join(dir, "rig.json"))
	srv := httptest.NewServer((&api{r: r, library: dir}).routes())
	defer srv.Close()
	defer r.apply(Config{})
	call(t, srv, "PUT", "/api/config", `{"interface":"demo","stations":[{"name":"rio-1","gsdml":"GSDML-example.xml","slots":{"3":"AI 4"}},{"gsdml":"GSDML-example.xml","slots":{"3":"AI 4"}}]}`, 204, nil)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		var st State
		call(t, srv, "GET", "/api/stations/rio-1/state", "", 200, &st)
		if st.Conn.State == "Data" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("state %+v", st.Conn)
		}
	}
	call(t, srv, "POST", "/api/stations/rio-1/alarms", `{"slot":3,"subslot":1,"usi":1,"data":"0102"}`, 204, nil)
	call(t, srv, "POST", "/api/stations/rio-1/alarms", `{"slot":9,"subslot":1}`, 400, nil)
	call(t, srv, "POST", "/api/stations/rio-1/alarms", `{"slot":3,"subslot":1,"data":"xyz"}`, 400, nil)
	call(t, srv, "POST", "/api/stations/unnamed-2/alarms", `{"slot":3,"subslot":1}`, 409, nil) // (a new device: no PLC knows it)
}

// The page's script parses (with node, where there is one): a slip in it leaves the page empty.
func TestPageScriptParses(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("no node to check the page's script with")
	}
	s := string(page)
	i, j := strings.Index(s, "<script>"), strings.LastIndex(s, "</script>")
	if i < 0 || j < i {
		t.Fatal("no script in the page")
	}
	f := filepath.Join(t.TempDir(), "page.js")
	if err := os.WriteFile(f, []byte(s[i+len("<script>"):j]), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, "--check", f).CombinedOutput(); err != nil {
		t.Fatalf("the page's script: %v\n%s", err, out)
	}
}
