package main

import (
	"runtime"
	"runtime/debug"
	"strings"
)

// release is the version, set when the installers are built (packaging/build.sh); a build of
// one's own says dev.
var release = "dev"

// About is what pn-device-sim is: its version and license, and the components it is built from
// with theirs (the texts: the manual's Licenses page, the LICENSES folder of the source code).
type About struct {
	Name       string      `json:"name"`
	Version    string      `json:"version"`
	License    string      `json:"license"`
	Copyright  string      `json:"copyright"`
	Notice     string      `json:"notice"`
	Source     string      `json:"source"`
	Components []Component `json:"components"`
}

// Component is a part of the binary: its name, version (none: not known) and license.
type Component struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	License string `json:"license"`
}

func about() About {
	deps := map[string]string{}
	if bi, ok := debug.ReadBuildInfo(); ok {
		for _, d := range bi.Deps {
			deps[d.Path] = d.Version
			if r := d.Replace; r != nil { // (a fork of it: its version and where it is)
				deps[d.Path] = strings.TrimSpace(r.Version + " " + r.Path)
			}
		}
	}
	c := []Component{{"Go standard library and runtime", runtime.Version(), "BSD 3-Clause"}}
	// (the modules this binary has: x/sys and dbus not on every system)
	for _, m := range []Component{
		{"github.com/otfabric/go-profinet", "", "MIT"},
		{"fyne.io/systray", "", "Apache 2.0"},
		{"golang.org/x/sys", "", "BSD 3-Clause"},
		{"github.com/godbus/dbus/v5", "", "BSD 2-Clause"},
	} {
		if v, ok := deps[m.Name]; ok {
			c = append(c, Component{m.Name, v, m.License})
		}
	}
	return About{
		Name:       "pn-device-sim",
		Version:    release,
		License:    "MIT",
		Copyright:  "Copyright (c) 2026 Michael Protogerakis",
		Notice:     "Not a PROFINET device: a teaching and laboratory tool for higher education only. A station takes the identity of its GSDML file's device; run it only in closed laboratory networks.",
		Source:     "https://github.com/Fab21-Hochschule-Dusseldorf/pn-device-sim",
		Components: append(c, Component{"Material for MkDocs and its scripts (the manual)", "", "MIT, Apache 2.0, W3C, CC BY 4.0"}),
	}
}
