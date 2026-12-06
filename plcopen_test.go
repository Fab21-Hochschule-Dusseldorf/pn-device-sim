package main

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// fbST is the function block's structured text, from its PLCopen XML.
func fbST(t *testing.T, data []byte, name string) string {
	t.Helper()
	var project struct {
		XMLName xml.Name `xml:"project"`
		Pous    []struct {
			Name string `xml:"name,attr"`
			Type string `xml:"pouType,attr"`
			ST   string `xml:"body>ST>xhtml"`
		} `xml:"types>pous>pou"`
	}
	if err := xml.Unmarshal(data, &project); err != nil {
		t.Fatal(err)
	}
	if project.XMLName.Space != "http://www.plcopen.org/xml/tc6_0201" || len(project.Pous) != 1 || project.Pous[0].Name != name || project.Pous[0].Type != "functionBlock" {
		t.Fatalf("PLCopen document: %s", data)
	}
	return project.Pous[0].ST
}

// devicePort is a port completed from a demo IODD, as a rig's start completes it.
func devicePort(t *testing.T, port int, iodd string) IOLinkPortConfig {
	d, err := parseIODD([]byte(iodd), "demo.xml")
	if err != nil {
		t.Fatal(err)
	}
	v := d.Variants[0]
	pc := IOLinkPortConfig{Name: d.DeviceName, Port: port, PDInBits: v.InBits, PDOutBits: v.OutBits}
	pc.Channels = v.Channels
	return pc
}

// The function block reads each field from the bytes it spans, wherever it lies and whatever its
// type, and writes the output fields into the bytes the PLC sends, keeping the bits no field has.
func TestPLCopenPortExport(t *testing.T) {
	data, name, err := plcopenPort(devicePort(t, 1, demoSensorIODD), true, 5, 0)
	if err != nil {
		t.Fatal(err)
	}
	st := fbST(t, data, name)
	for _, want := range []string{
		"Connected := (InByte4 AND 16#20) <> 0;", "DataValid := (InByte4 AND 16#80) <> 0;",
		"FieldRaw := SHL(FieldRaw, 8) OR BYTE_TO_LWORD(InByte0);\nFieldRaw := SHL(FieldRaw, 8) OR BYTE_TO_LWORD(InByte1);\nFieldRaw := SHR(FieldRaw, 0) AND 16#FFFF;",
		"IF (FieldRaw AND 16#8000) <> 0 THEN SignedRaw := SignedRaw - 65536; END_IF;", "Temperature_1 := LINT_TO_LREAL(SignedRaw) * 0.1 + 0.0;",
		"FieldRaw := SHR(FieldRaw, 2) AND 16#3FFF;", "Switching_output_1_4 := FieldRaw <> 0;",
	} {
		if !strings.Contains(st, want) {
			t.Fatalf("sensor: no %q in\n%s", want, st)
		}
	}
	data, name, err = plcopenPort(devicePort(t, 2, demoValveIODD), true, 3, 4)
	if err != nil {
		t.Fatal(err)
	}
	st = fbST(t, data, name)
	for _, want := range []string{
		"OutByte0 := BaseOutByte0;", "OutByte3 := BaseOutByte3;",
		"OutSigned := LREAL_TO_LINT((Set_Setpoint_3 - 0.0) / 0.1);", "IF OutSigned < 0 THEN OutSigned := 0; ELSIF OutSigned > 32767 THEN OutSigned := 32767; END_IF;",
		"OutByte1 := (OutByte1 AND 16#01) OR (LWORD_TO_BYTE(SHL(OutFieldRaw, 1)) AND 16#FE);",
		"OutByte0 := (OutByte0 AND 16#00) OR (LWORD_TO_BYTE(SHR(OutFieldRaw, 7)) AND 16#FF);",
		"OutFieldRaw := BOOL_TO_LWORD(Set_Enable_4);", "OutByte1 := (OutByte1 AND 16#FE) OR (LWORD_TO_BYTE(SHR(OutFieldRaw, 0)) AND 16#01);",
	} {
		if !strings.Contains(st, want) {
			t.Fatalf("valve: no %q in\n%s", want, st)
		}
	}
	// a float, and the status byte first (a port outside the IO-Link profile)
	pc := IOLinkPortConfig{Name: "Flow meter", Port: 3, PDInBits: 32, Channels: []IOLinkSignal{{ID: "f", Name: "Flow", BitLength: 32, Type: "float32"}}}
	if data, name, err = plcopenPort(pc, false, 5, 0); err != nil {
		t.Fatal(err)
	}
	if st = fbST(t, data, name); !strings.Contains(st, "Connected := (InByte0 AND 16#01)") || !strings.Contains(st, "BYTE_TO_LWORD(InByte4)") || !strings.Contains(st, "Flow_1 := FloatPtr^;") || !strings.Contains(string(data), "<pointer><baseType><REAL/>") {
		t.Fatalf("float: %s", data)
	}
	// a scaled bit: its value times the scale, an LREAL
	sc := 2.5
	bit := IOLinkPortConfig{Name: "Bit", Port: 4, PDInBits: 8, Channels: []IOLinkSignal{{ID: "b", Name: "Level", BitLength: 1, Type: "bool", Scale: &sc}}}
	if data, name, err = plcopenPort(bit, true, 2, 0); err != nil {
		t.Fatal(err)
	}
	if st = fbST(t, data, name); !strings.Contains(st, "Level_1 := LWORD_TO_LREAL(FieldRaw) * 2.5 + 0.0;") || !strings.Contains(string(data), `<variable name="Level_1"><type><LREAL/>`) {
		t.Fatalf("a scaled bit: %s", data)
	}
	pc.Channels = append(pc.Channels, IOLinkSignal{ID: "g", BitOffset: 31, BitLength: 1})
	if _, _, err := plcopenPort(pc, true, 5, 0); err == nil {
		t.Fatal("overlapping fields exported")
	}
}

// IEC 61131-3 names and literals: no two underscores in a row, a REAL with its point.
func TestPLCopenNamesAndLiterals(t *testing.T) {
	if got := plcIdent("Level_ %"); got != "Level" || plcIdent("sensor__-1") != "sensor_1" || plcIdent("1st") != "N_1st" {
		t.Fatalf("names %q %q", got, plcIdent("sensor__-1"))
	}
	if stFloat(0.000001) != "0.000001" || stFloat(2) != "2.0" || stFloat(-40) != "-40.0" {
		t.Fatalf("literals %s %s", stFloat(0.000001), stFloat(2))
	}
}

// The API: a port's function block, its device set by engineering value, the IODD library.
func TestIOLinkAPI(t *testing.T) {
	r, c := ioLinkRig(t)
	if err := r.apply(c); err != nil {
		t.Fatal(err)
	}
	defer r.apply(Config{})
	lib := t.TempDir()
	srv := httptest.NewServer((&api{r: r, library: filepath.Join(lib, "gsdml")}).routes())
	defer srv.Close()
	resp, err := http.Get(srv.URL + "/api/iolink/ports/iol-master-1/2/plcopen.xml")
	if err != nil {
		t.Fatal(err)
	}
	data, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(data), "FB_IOL_Demo_proportional_valve_P2") {
		t.Fatalf("PLCopen export: %d %s", resp.StatusCode, data)
	}
	call(t, srv, "POST", "/api/iolink/ports/iol-master-1/2/device", `{"engineering":{"2.in.0":25},"bits":[{"channel":"2.in.1","bit":0,"on":true}]}`, 204, nil)
	var p IOLinkPortState
	call(t, srv, "GET", "/api/iolink/ports/iol-master-1/2", "", 200, &p)
	if p.Values["2.in.0"] != 250 || p.Engineering["2.in.0"] != 25 || p.PDIn != "01f5" {
		t.Fatalf("engineering REST: %+v", p)
	}
	call(t, srv, "POST", "/api/iolink/ports/iol-master-1/2/device", `{"values":{"2.out.0":1}}`, 400, nil) // (an output: the PLC sets it)
	var files []IODDFile
	call(t, srv, "GET", "/api/iodd", "", 200, &files)
	if len(files) != 2 || files[0].IODD == nil || files[0].DeviceName != "Demo temperature and distance sensor" {
		t.Fatalf("the rig's IODDs: %+v", files)
	}
	call(t, srv, "POST", "/api/iodd?name=valve.xml", demoValveIODD, 200, nil)
	call(t, srv, "POST", "/api/iodd?name=bad.xml", "<x/>", 400, nil)
	call(t, srv, "GET", "/api/iodd", "", 200, &files)
	if len(files) != 3 || !slices.ContainsFunc(files, func(f IODDFile) bool { return strings.HasSuffix(f.Path, filepath.Join("iodd", "valve.xml")) }) {
		t.Fatalf("the library: %+v", files)
	}
	// saved into another folder, the rig's IODDs are the same files
	other := filepath.Join(t.TempDir(), "lab.json")
	call(t, srv, "POST", "/api/config/save?path="+other, "", 200, nil)
	saved, err := readConfig(other)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(other), saved.IOLinkPorts[0].IODD)); err != nil && !filepath.IsAbs(saved.IOLinkPorts[0].IODD) {
		t.Fatalf("the IODD from the new folder: %q", saved.IOLinkPorts[0].IODD)
	} else if d, err := readIODD(r.resolve(saved.IOLinkPorts[0].IODD)); err != nil || d.DeviceID != 5666980 {
		t.Fatalf("the IODD after the move: %v", err)
	}
	// no IODD and no GSDML at all: lists, not null
	empty := httptest.NewServer((&api{r: &rig{}, library: filepath.Join(t.TempDir(), "gsdml")}).routes())
	defer empty.Close()
	for _, path := range []string{"/api/iodd", "/api/gsdml"} {
		resp, _ := http.Get(empty.URL + path)
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if strings.TrimSpace(string(body)) != "[]" {
			t.Fatalf("%s: %s", path, body)
		}
	}
}
