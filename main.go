// pn-device-sim simulates PROFINET IO devices (remote I/O stations) described by GSDML files:
// a PLC finds them, connects and exchanges data with them as with the real hardware. A page in
// the browser shows and sets their channels and configures them; a REST API does the same for
// programs (a process simulation, an automated test).
//
//	pn-device-sim [-ui ADDR] [-gsdml DIR] [-tray] [RIG.json]   run a rig (none: configure one in the page)
//	pn-device-sim -version                             its version, license and components
//	pn-device-sim daps FILE                            a GSDML file's head modules
//	pn-device-sim catalog FILE [DAP] [FILTER]          the modules of one, with their channels
//	pn-device-sim ifaces                               the network interfaces it can use
package main

import (
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/otfabric/go-profinet/l2/osport"
)

func main() {
	log.SetFlags(0)
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "daps", "catalog", "ifaces":
			tool(os.Args[1], os.Args[2:])
			return
		}
	}
	addr := flag.String("ui", "127.0.0.1:8099", "the address of the page and the API (anyone reaching it controls the stations)")
	lib := flag.String("gsdml", "", "the folder uploaded GSDML files go to (default: a gsdml folder next to the rig's file, or in the user's configuration folder)")
	showVersion := flag.Bool("version", false, "say the version, the license and the components, and quit")
	tray := flag.Bool("tray", trayDefault == "1", "run with an icon in the menu bar or notification area instead of a terminal: the rig is rig.json in the user's configuration folder unless given, the log goes to a file there")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: pn-device-sim [-ui ADDR] [-gsdml DIR] [-tray] [RIG.json] | -version | daps FILE | catalog FILE [DAP] [FILTER] | ifaces")
		flag.PrintDefaults()
	}
	flag.Parse()
	if *showVersion {
		a := about()
		fmt.Printf("%s %s\n%s, %s License\n%s\n", a.Name, a.Version, a.Copyright, a.License, a.Notice)
		for _, c := range a.Components {
			fmt.Printf("  %s %s: %s\n", c.Name, c.Version, c.License)
		}
		return
	}
	path := flag.Arg(0)
	if *tray {
		logToFile()
		if path == "" {
			path = filepath.Join(appDir(), "rig.json")
		}
	}
	r := &rig{}
	if path != "" {
		abs, err := filepath.Abs(path)
		if err != nil {
			log.Fatal(err)
		}
		r.setPath(abs)
		c, err := readConfig(abs)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			log.Printf("%s does not exist yet: configure the rig in the page and save it", path)
		case err != nil:
			log.Fatal(err)
		default:
			if err := r.apply(c); err != nil {
				log.Printf("the rig does not run: %v", err)
			}
		}
	}
	libGiven := *lib != ""
	if *lib == "" {
		*lib = filepath.Join(filepath.Dir(r.getPath()), "gsdml")
		if r.getPath() == "" {
			dir, err := os.UserConfigDir()
			if err != nil {
				dir = "."
			}
			*lib = filepath.Join(dir, "pn-device-sim", "gsdml")
		}
	}
	if abs, err := filepath.Abs(*lib); err == nil {
		*lib = abs // (the page lists its files relative to the rig's folder)
	}
	ln, err := net.Listen("tcp", *addr)
	if err != nil {
		if *tray { // (it runs already: show that one)
			log.Printf("%s is in use (pn-device-sim runs already?): its page is shown, this one quits: %v", *addr, err)
			browse("http://" + *addr + "/")
			return
		}
		log.Fatal(err)
	}
	url := "http://" + ln.Addr().String() + "/"
	emit(map[string]any{"event": "listening", "ui": url})
	log.Printf("pn-device-sim: %s", url)
	serve := func() error {
		return http.Serve(ln, (&api{r: r, library: *lib, libraryFixed: libGiven, autosave: *tray}).routes())
	}
	if *tray {
		runTray(url, serve)
		r.apply(Config{}) // (the stations end their connections)
		return
	}
	log.Fatal(serve())
}

// tool runs the commands that only look at files and interfaces.
func tool(cmd string, args []string) {
	switch cmd {
	case "ifaces":
		ifs, err := osport.Interfaces()
		if err != nil {
			log.Fatal(err)
		}
		fmt.Println("raw Ethernet backend:", osport.Backend())
		for _, i := range ifs {
			fmt.Printf("%-12s %s up=%v %v\n", i.Name, i.MAC, i.Up, i.Addrs)
			if i.Up { // (whether the tool may send and receive frames there: driver, rights)
				if p, err := openPort(i.Name, true); err != nil { // (promiscuous, as a station of its own needs)
					fmt.Printf("%-12s raw Ethernet: %v\n", "", err)
				} else {
					p.Close()
					fmt.Printf("%-12s raw Ethernet: ok\n", "")
				}
			}
		}
		return
	}
	if len(args) < 1 {
		log.Fatalf("usage: pn-device-sim %s FILE", cmd)
	}
	doc, err := parseFile(args[0])
	if err != nil {
		log.Fatal(err)
	}
	if cmd == "daps" {
		for _, d := range daps(doc) {
			fmt.Printf("%-32s %s (slots %s)\n", d.ID, d.Name, d.Slots)
		}
		return
	}
	dap, filter := "", ""
	if len(args) > 1 {
		dap = args[1]
	}
	if len(args) > 2 {
		filter = args[2]
	}
	c, err := catalog(doc, dap)
	if err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%s (%s %s): %d modules\n", c.Station, c.Vendor, c.Order, len(c.Modules))
	items := dataItems(doc)
	b, err := build(StationConfig{GSDML: args[0], DAP: dap})
	if err != nil {
		log.Fatal(err)
	}
	m := b.m
	for _, mod := range c.Modules {
		if filter != "" && !strings.Contains(mod.Name, filter) {
			continue
		}
		fmt.Printf("%s  (slots %s)\n", mod.Name, mod.Slots)
		for _, cm := range m.Catalog {
			if cm.Name != mod.Name {
				continue
			}
			for _, sm := range cm.Submodules {
				it := items[[2]uint32{cm.IdentNumber, sm.IdentNumber}]
				for _, i := range append(layout(doc, "in", it.in, int(sm.InputLen)), layout(doc, "out", it.out, int(sm.OutputLen))...) {
					fmt.Printf("    %-3s %-11s %s\n", i.Dir, i.Type, i.Text)
				}
			}
			break
		}
	}
}
