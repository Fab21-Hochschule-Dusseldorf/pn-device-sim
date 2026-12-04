package main

// The HTTP side: the page (embedded), the REST API, and the event stream. Everything the page
// does goes through the API, so a program (a simulation, a test) can do the same.

import (
	"archive/zip"
	"bytes"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/otfabric/go-profinet/l2/osport"
)

//go:embed ui.html
var page []byte

// manual is the built manual (docs/, mkdocs.yml: `mkdocs build` writes it).
//
//go:embed manual
var manual embed.FS

type api struct {
	r            *rig
	mu           sync.Mutex
	library      string // the folder uploaded GSDML files go to (under mu)
	libraryFixed bool   // given by -gsdml; else it follows the rig's file
	autosave     bool   // every rig applied is saved to its file (the app: no rig is lost at a restart)
}

func (a *api) lib() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.library
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) { http.Error(w, err.Error(), code) }

func (a *api) routes() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(page)
	})
	man, _ := fs.Sub(manual, "manual")
	mux.Handle("GET /manual/", http.StripPrefix("/manual/", http.FileServerFS(man)))
	mux.HandleFunc("GET /api/about", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, about()) })
	mux.HandleFunc("GET /api/config", a.getConfig)
	mux.HandleFunc("PUT /api/config", a.putConfig)
	mux.HandleFunc("POST /api/config/save", a.saveConfig)
	mux.HandleFunc("GET /api/interfaces", func(w http.ResponseWriter, _ *http.Request) {
		ifs, err := osport.Interfaces()
		if err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		writeJSON(w, map[string]any{"backend": osport.Backend(), "interfaces": ifs})
	})
	mux.HandleFunc("GET /api/gsdml", a.listGSDML)
	mux.HandleFunc("POST /api/gsdml", a.uploadGSDML)
	mux.HandleFunc("GET /api/gsdml/daps", func(w http.ResponseWriter, q *http.Request) {
		doc, err := parseFile(a.r.resolve(q.URL.Query().Get("file")))
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, daps(doc))
	})
	mux.HandleFunc("GET /api/gsdml/catalog", func(w http.ResponseWriter, q *http.Request) {
		doc, err := parseFile(a.r.resolve(q.URL.Query().Get("file")))
		var c *Catalog
		if err == nil {
			c, err = catalog(doc, q.URL.Query().Get("dap"))
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		writeJSON(w, c)
	})
	mux.HandleFunc("GET /api/stations", a.listStations)
	mux.HandleFunc("GET /api/stations/{name}/state", func(w http.ResponseWriter, q *http.Request) {
		if s := a.running(w, q); s != nil {
			writeJSON(w, s.state())
		}
	})
	mux.HandleFunc("POST /api/stations/{name}/inputs", a.setInputs)
	mux.HandleFunc("GET /api/stations/{name}/parameters", func(w http.ResponseWriter, q *http.Request) {
		if s := a.running(w, q); s != nil {
			writeJSON(w, s.params())
		}
	})
	mux.HandleFunc("GET /api/stations/{name}/channels", func(w http.ResponseWriter, q *http.Request) {
		if s := a.running(w, q); s != nil {
			writeJSON(w, s.state().Channels)
		}
	})
	mux.HandleFunc("POST /api/stations/{name}/channels", func(w http.ResponseWriter, q *http.Request) {
		s := a.running(w, q)
		if s == nil {
			return
		}
		var vs map[string]Value
		err := json.NewDecoder(http.MaxBytesReader(w, q.Body, 1<<20)).Decode(&vs)
		if err == nil {
			err = s.setChannels(vs)
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/stations/{name}/diagnoses", func(w http.ResponseWriter, q *http.Request) {
		if s := a.running(w, q); s != nil {
			writeJSON(w, s.diagnoses(nil))
		}
	})
	mux.HandleFunc("POST /api/stations/{name}/diagnoses", func(w http.ResponseWriter, q *http.Request) {
		s := a.running(w, q)
		if s == nil {
			return
		}
		var d DiagRequest
		err := json.NewDecoder(http.MaxBytesReader(w, q.Body, 1<<16)).Decode(&d)
		if err == nil {
			err = s.diagnose(q.Context(), d)
		}
		if errors.Is(err, errAlarm) {
			fail(w, http.StatusBadGateway, err)
			return
		}
		if err != nil {
			fail(w, http.StatusBadRequest, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("POST /api/stations/{name}/alarms", func(w http.ResponseWriter, q *http.Request) {
		s := a.running(w, q)
		if s == nil {
			return
		}
		var al AlarmRequest
		err := json.NewDecoder(http.MaxBytesReader(w, q.Body, 1<<16)).Decode(&al)
		if err == nil {
			err = s.processAlarm(q.Context(), al)
		}
		switch {
		case errors.Is(err, errAlarm):
			fail(w, http.StatusBadGateway, err)
		case errors.Is(err, errNoPLC):
			fail(w, http.StatusConflict, err)
		case err != nil:
			fail(w, http.StatusBadRequest, err)
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
	mux.HandleFunc("GET /api/faults", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, faultNames()) })
	mux.HandleFunc("GET /api/events", a.events)
	return mux
}

func (a *api) getConfig(w http.ResponseWriter, _ *http.Request) {
	a.r.mu.Lock()
	defer a.r.mu.Unlock()
	writeJSON(w, map[string]any{"config": a.r.cfg, "path": a.r.getPath(), "error": a.r.err, "gen": a.r.gen})
}

// putConfig applies a configuration. One that does not run is kept all the same (422 with why).
func (a *api) putConfig(w http.ResponseWriter, q *http.Request) {
	var c Config
	if err := json.NewDecoder(http.MaxBytesReader(w, q.Body, 1<<20)).Decode(&c); err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	expect := int64(-1) // (X-Rig-Expect: apply only over the rig of this number, else 409)
	if h := q.Header.Get("X-Rig-Expect"); h != "" {
		n, err := strconv.ParseUint(h, 10, 63)
		if err != nil {
			fail(w, http.StatusBadRequest, fmt.Errorf("X-Rig-Expect %q: %w", h, err))
			return
		}
		expect = int64(n)
	}
	gen, err := a.r.applyGen(c, expect)
	w.Header().Set("X-Rig-Gen", strconv.FormatUint(gen, 10)) // (the number this rig got: a page tells its own rig from another's)
	if errors.Is(err, errStale) {
		fail(w, http.StatusConflict, fmt.Errorf("the rig was changed elsewhere (it is number %d now)", gen))
		return
	}
	if a.autosave { // (also a rig that does not run: it is kept all the same)
		a.r.mu.Lock()
		if err := a.r.saveLocked(); err != nil {
			log.Printf("save %s: %v", a.r.getPath(), err)
		}
		a.r.mu.Unlock()
	}
	if err != nil {
		fail(w, http.StatusUnprocessableEntity, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// saveConfig writes the configuration to its file, or to ?path= (which becomes its file; the
// GSDML paths relative to the old file's folder are made relative to the new one's). With
// X-Rig-Expect it saves only the rig of that number (else 409).
func (a *api) saveConfig(w http.ResponseWriter, q *http.Request) {
	a.r.mu.Lock()
	defer a.r.mu.Unlock()
	w.Header().Set("X-Rig-Gen", strconv.FormatUint(a.r.gen, 10))
	if h := q.Header.Get("X-Rig-Expect"); h != "" && h != strconv.FormatUint(a.r.gen, 10) {
		fail(w, http.StatusConflict, fmt.Errorf("the rig was changed elsewhere (it is number %d now): not saved", a.r.gen))
		return
	}
	old := a.r.getPath()
	path := old
	if p := q.URL.Query().Get("path"); p != "" {
		path = p
	}
	if path == "" {
		fail(w, http.StatusBadRequest, errors.New("no file to save to: give ?path="))
		return
	}
	path, err := filepath.Abs(path)
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	c := a.r.cfg
	moved := old == "" || filepath.Dir(path) != filepath.Dir(old)
	if moved { // (the GSDML paths keep naming the same files from the new folder)
		c.Stations = append([]StationConfig(nil), c.Stations...)
		for i := range c.Stations {
			if abs := a.r.resolve(c.Stations[i].GSDML); abs != "" {
				c.Stations[i].GSDML = relIfInside(filepath.Dir(path), abs)
			}
		}
	}
	b, _ := json.MarshalIndent(c, "", "  ")
	if err := os.WriteFile(path, append(b, '\n'), 0o644); err != nil {
		fail(w, http.StatusInternalServerError, err)
		return
	}
	a.r.cfg = c
	a.r.setPath(path)
	a.mu.Lock()
	if !a.libraryFixed { // (uploads go to the gsdml folder next to the rig's file)
		a.library = filepath.Join(filepath.Dir(path), "gsdml")
	}
	a.mu.Unlock()
	if moved {
		a.r.gen++ // (the page shows the configuration as it now reads)
		changed()
	}
	writeJSON(w, map[string]string{"path": path})
}

// listGSDML lists the files of the library and those the configuration names, as the
// configuration would name them (relative to its folder when inside it).
func (a *api) listGSDML(w http.ResponseWriter, _ *http.Request) {
	seen := map[string]bool{}
	var out []string
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	a.r.mu.Lock()
	for _, s := range a.r.cfg.Stations {
		add(s.GSDML)
	}
	dir := ""
	if p := a.r.getPath(); p != "" {
		dir = filepath.Dir(p)
	}
	a.r.mu.Unlock()
	library := a.lib()
	entries, _ := os.ReadDir(library)
	for _, e := range entries {
		if e.IsDir() || !strings.EqualFold(filepath.Ext(e.Name()), ".xml") {
			continue
		}
		f := filepath.Join(library, e.Name())
		if dir != "" {
			f = relIfInside(dir, f)
		}
		add(f)
	}
	sort.Strings(out)
	writeJSON(w, out)
}

// uploadGSDML stores a GSDML file (?name=...xml, the body) or the .xml files of a zip (a
// vendor's download) in the library: all of them, or none when one fails.
func (a *api) uploadGSDML(w http.ResponseWriter, q *http.Request) {
	name := filepath.Base(q.URL.Query().Get("name"))
	body, err := io.ReadAll(http.MaxBytesReader(w, q.Body, 256<<20))
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	files := map[string][]byte{}
	switch {
	case strings.EqualFold(filepath.Ext(name), ".zip"):
		zr, zerr := zip.NewReader(bytes.NewReader(body), int64(len(body)))
		if zerr != nil {
			fail(w, http.StatusBadRequest, zerr)
			return
		}
		left := int64(128 << 20) // (what the zip's .xml files may unpack to, together)
		for _, f := range zr.File {
			if !strings.EqualFold(filepath.Ext(f.Name), ".xml") {
				continue
			}
			rc, oerr := f.Open()
			if oerr != nil {
				err = errors.Join(err, oerr)
				continue
			}
			data, rerr := io.ReadAll(io.LimitReader(rc, left+1))
			rc.Close()
			err = errors.Join(err, rerr)
			if left -= int64(len(data)); left < 0 {
				err = errors.Join(err, errors.New("the zip's .xml files unpack to more than 128 MB"))
				break
			}
			files[filepath.Base(f.Name)] = data
		}
		if err == nil && len(files) == 0 {
			err = errors.New("the zip holds no .xml file")
		}
	case strings.EqualFold(filepath.Ext(name), ".xml"):
		files[name] = body
	default:
		err = fmt.Errorf("%q: a GSDML file (.xml) or a zip of one is expected", name)
	}
	library := a.lib()
	if err == nil {
		err = os.MkdirAll(library, 0o755)
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	var saved []string
	for n, data := range files {
		p := filepath.Join(library, n)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			fail(w, http.StatusInternalServerError, err)
			return
		}
		saved = append(saved, p)
	}
	sort.Strings(saved)
	writeJSON(w, map[string]any{"saved": saved})
}

// StationInfo is a running station as the API describes it: its identity and its plugged slots.
type StationInfo struct {
	Name    string `json:"name"`
	Station string `json:"station"`
	Vendor  string `json:"vendor"`
	Order   string `json:"order"`
	Slots   []View `json:"slots"`
}

func (a *api) listStations(w http.ResponseWriter, _ *http.Request) {
	a.r.mu.Lock()
	defer a.r.mu.Unlock()
	out := []StationInfo{}
	for _, s := range a.r.stations {
		id := s.m.Identity
		out = append(out, StationInfo{Name: s.name, Station: id.TypeOfStation, Vendor: id.VendorName, Order: id.OrderID, Slots: s.views})
	}
	writeJSON(w, out)
}

// Input is a write to a station's inputs: Data (hex) at Offset of a submodule's input bytes, or
// one bit (0: the least significant) of the Size bytes at Offset.
type Input struct {
	Slot    uint16 `json:"slot"`
	Subslot uint16 `json:"subslot"`
	Offset  int    `json:"offset"`
	Data    string `json:"data,omitempty"`
	Size    int    `json:"size,omitempty"`
	Bit     *int   `json:"bit,omitempty"`
	On      bool   `json:"on,omitempty"`
}

// running is the running station a request names; else it answers 404.
func (a *api) running(w http.ResponseWriter, q *http.Request) *station {
	s := a.r.station(q.PathValue("name"))
	if s == nil {
		fail(w, http.StatusNotFound, fmt.Errorf("no running station %q", q.PathValue("name")))
	}
	return s
}

// setInputs takes one Input or a list of them.
func (a *api) setInputs(w http.ResponseWriter, q *http.Request) {
	s := a.running(w, q)
	if s == nil {
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, q.Body, 1<<20))
	var ins []Input
	if err == nil {
		if t := bytes.TrimSpace(body); len(t) > 0 && t[0] == '[' {
			err = json.Unmarshal(t, &ins)
		} else {
			var in Input
			err = json.Unmarshal(t, &in)
			ins = []Input{in}
		}
	}
	var ws []write
	for _, in := range ins {
		if err != nil {
			break
		}
		if in.Bit != nil {
			ws = append(ws, bitAt(in.Slot, in.Subslot, in.Offset, in.Size, *in.Bit, in.On))
			continue
		}
		var data []byte
		if data, err = hex.DecodeString(in.Data); err == nil {
			ws = append(ws, bytesAt(in.Slot, in.Subslot, in.Offset, data))
		}
	}
	if err == nil {
		err = s.apply(ws...) // (all or nothing)
	}
	if err != nil {
		fail(w, http.StatusBadRequest, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// events streams the rig's state (server-sent events) whenever it changes, at most every 50 ms:
// {"gen": the configuration's number, "runs": the rigs started, "error": why it does not run,
// "stations": {name: State}}.
func (a *api) events(w http.ResponseWriter, q *http.Request) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	fl, _ := w.(http.Flusher)
	last := ^uint64(0)
	t := time.NewTicker(50 * time.Millisecond)
	defer t.Stop()
	for {
		if v := version.Load(); v != last {
			last = v
			a.r.mu.Lock()
			ev := map[string]any{"gen": a.r.gen, "runs": a.r.runs, "error": a.r.err}
			running := a.r.stations
			a.r.mu.Unlock()
			sts := map[string]State{}
			for _, s := range running { // (outside the rig's lock: a state may lay channels out anew)
				sts[s.name] = s.state()
			}
			ev["stations"] = sts
			b, err := json.Marshal(ev)
			if err != nil {
				log.Printf("event stream: %v", err)
				b, _ = json.Marshal(map[string]any{"gen": ev["gen"], "runs": ev["runs"], "error": "the state cannot be shown: " + err.Error(), "stations": map[string]State{}})
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", b); err != nil {
				return
			}
			if fl != nil {
				fl.Flush()
			}
		}
		select {
		case <-q.Context().Done():
			return
		case <-t.C:
		}
	}
}
