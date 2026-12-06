# pn-device-sim

> **Not a PROFINET device. For higher education and teaching only.**
> pn-device-sim is a teaching and laboratory tool of a university. It is not a PROFINET device and
> not a product: it is not certified by PROFIBUS & PROFINET International (PI), and it is not meant
> for production systems or production networks. A simulated station identifies itself on the
> network with the vendor ID and device ID of the GSDML file it is built from, so to a PLC it looks
> like that manufacturer's device: run it only in closed laboratory networks.

Simulates PROFINET IO devices (remote I/O stations) described by their GSDML files. A PLC finds a
simulated station, connects to it and exchanges data with it as with the real hardware: commission
and test a PLC program without the I/O, or couple the PLC to a process simulation.

**Intended setup: a soft PLC on the same computer.** pn-device-sim is made for a PLC runtime (a
soft PLC) and its engineering tool on the **same computer** as the simulated stations: one PC is
the whole laboratory, with the PLC, its program and the remote I/O. The stations have addresses of
their own on the computer's network interface; the computer's own address is the PLC's. A
hardware PLC or a PLC on another computer works as well, through the interface that leads to it.

- Load a vendor's GSDML file, choose the head module, plug modules into slots.
- A page in the browser shows the stations: the PLC's connection, every module with its channels'
  LEDs and values. Inputs (to the PLC) are set by a click or a slider.
- A module's parameters are shown as the PLC set them (decoded with the file's descriptions:
  potential group, diagnostics, input delay, measuring range, ...), the file's defaults until it
  writes them.
- Every channel has a meaning: digital, or analog with a kind and range from its parameters
  (current 4..20 mA, voltage +/-10 V, a temperature); analog values are read and set raw,
  normalized or in physical units.
- A channel's fault (wire break, short circuit, ...) can be raised and cleared: the PLC gets a
  real diagnosis alarm, to test how its program reacts to faults.
- IO-Link masters with simulated IO-Link devices behind their ports, from the devices' IODDs.
- Everything the page does goes through a REST API, for a process simulation or an automated test.
- The configuration of a rig is a JSON file: load it, change it in the page, save it.

Built on [go-profinet](https://github.com/otfabric/go-profinet) (MIT): RT class 1, conformance
class A. Not certified, no IRT, no PROFIsafe.

## IO-Link devices

A simulated IO-Link master (from a real master's GSDML file: pn-device-sim ships no device
description) carries a simulated IO-Link device on each port, described by its **IODD**:
choose a device's IODD for a port, and the port takes the submodule that fits it; the page shows
the device's values in its units, and exports a function block for the PLC (PLCopen XML) that decodes them. Devices
of different manufacturers mix freely. See the manual's
[Simulate IO-Link devices](docs/how-to/iolink.md); the
[IO-Link master example](examples/iolink-master) runs with the demo PLC once a master's GSDML file
is in place.

## Install

The installers (`packaging/build.sh` builds them into `dist/`) install pn-device-sim as an app with an
icon in the menu bar (macOS) or notification area (Windows); see the manual, Install the app.

## Run

```sh
go build .
./pn-device-sim rig.json          # the page: http://127.0.0.1:8099/
./pn-device-sim                   # no rig yet: configure one in the page (Configure), Save
./pn-device-sim daps GSDML.xml    # a file's head modules
./pn-device-sim catalog GSDML.xml "HEAD MODULE ID" [FILTER]   # its modules and their channels
./pn-device-sim ifaces            # the network interfaces
```

Raw Ethernet needs: on Linux `CAP_NET_RAW` (`sudo setcap cap_net_raw,cap_net_admin+ep pn-device-sim`),
on macOS read and write access to `/dev/bpf*` (a group such as `access_bpf` that owns them) or root,
on Windows a packet capture driver that provides `wpcap.dll` (not part of pn-device-sim: observe its
license, which may limit the number of computers).

Build for Windows on any system with `GOOS=windows GOARCH=amd64 go build .` (`GOARCH=arm64` for
Windows on ARM).

The interface `demo` is a virtual network with a PLC of the tool's own: it connects to the
stations and drives their outputs (a running light, waves), to try a configuration without a PLC.

A station's address on a real interface (`ip` in the rig). With a soft PLC on the same computer,
the intended setup, give it `dcp` or an address: the computer's own address is the PLC's.

- empty: the interface's own address (the operating system's IP stack serves PROFINET's RPC).
  Give the PLC that address for the station; a PLC setting another one by DCP is refused. One
  such station per interface.
- `dcp`: an address of its own that the PLC sets by DCP, as a real station gets one.
- an address with its prefix, e.g. `192.168.0.50/24`: an address of its own from the start.

A station with an address of its own also has a MAC address of its own (`mac`, else one made
from its name), so several stations share one interface; the interface then runs in promiscuous
mode. Its address must not be the interface's.

## The rig file

```json
{
  "interface": "en5",
  "stations": [
    {
      "name": "rio-1",
      "ip": "dcp",
      "gsdml": "gsdml/GSDML-V2.45-Vendor-Station-20250101.xml",
      "dap": "HEAD MODULE ID",
      "slots": { "1": "DI 8x24VDC", "2": "AI 4xI" }
    }
  ]
}
```

`name` is the device name the PLC knows the station by; empty for a new device that the PLC or an
engineering tool names by DCP. A permanent DCP Set of the name or address is kept in the rig (and
its file), as a real device keeps it; a factory reset clears them. `gsdml` is relative to the rig file's
folder; uploaded files go to its `gsdml` folder. `dap` is a head module's ID (`daps` lists them;
empty: the file's first). `slots` names the modules by their catalog names (`catalog` lists them,
with the slots each may take).

Optional: `ports` chooses a head module's port submodules (a bus adapter's) by subslot, e.g.
`{"32769": "PORT SUBMODULE ID"}` (the file's choice when left out; the catalog lists them).
`fullScale` sets the raw value at the end of a module's nominal range by slot, e.g. `{"3": 30000}`
(default 27648). `channels` overrides channels' scaling by channel ID, e.g.
`{"3.1.in.0": {"kind": "voltage", "unit": "V", "lo": 0, "hi": 10, "rawLo": 0, "rawHi": 27648}}`.

## Channels

A channel's ID is `slot.subslot.dir.n`: `dir` is `in` (the PLC reads it, the simulation sets it)
or `out` (the PLC writes it), `n` counts the submodule's channels of that direction (a bit each
for digital data, a value each for analog data). An analog channel's kind and range come from the
parameter that names its channel ("Channel 0 Type/range of measurement: Current 4..20 mA"),
scaled on the common convention for 16-bit analog values: the nominal range is raw 0..27648 (-27648..27648 around zero), a
temperature is in tenths of a degree. For a file that scales otherwise, override the channel's
scaling in the rig. Normalized values are 0..1 over the nominal range, -1..1 around zero.

## API

All JSON. `{name}` is a station's name.

| | |
|---|---|
| `GET /api/config` | the rig: `{config, path, error, gen}`; `error` says why it does not run |
| `PUT /api/config` | apply a rig (the body: as in the file); 422 with why when it does not run (it is kept all the same). The answer's `X-Rig-Gen` is the number the rig got; a request with `X-Rig-Expect: N` applies only over rig number N (else 409) |
| `POST /api/config/save[?path=]` | write the rig to its file (or to `path`, which becomes its file) |
| `GET /api/interfaces` | the network interfaces and the raw Ethernet backend |
| `GET /api/gsdml` | the GSDML files of the library and of the rig |
| `POST /api/gsdml?name=FILE` | upload a GSDML file (`.xml`), or a vendor's `.zip` of one |
| `GET /api/gsdml/daps?file=` | a file's head modules `[{id, name, slots}]` |
| `GET /api/gsdml/catalog?file=&dap=` | a head module's identity and modules `{station, vendor, order, modules: [{name, ident, slots, in, out}]}` |
| `GET /api/stations` | the running stations: identity and plugged slots, each submodule's data items (direction, type, text, byte offset, size, bits) |
| `GET /api/stations/{name}/state` | `{conn, name, ip, in, out, records, channels}`: inputs and outputs as hex by `"slot.subslot"`, outputs with `good` (the PLC's IOPS), the parameter records the PLC wrote, the channels |
| `POST /api/stations/{name}/inputs` | set inputs: `{slot, subslot, offset, data}` (hex bytes at a byte offset) or `{slot, subslot, offset, size, bit, on}` (one bit of the data item at offset), or a list of them |
| `GET /api/stations/{name}/parameters` | each plugged submodule's parameter records: `written` (by the PLC; else the file's defaults), the bytes, and each parameter's name, menus, value and the value's text |
| `GET /api/stations/{name}/channels` | the channels: ID, name, kind, unit, range, scaling, and the value (`on`; `raw`, `normalized`, `physical`), `good` for outputs |
| `POST /api/stations/{name}/channels` | set input channels: `{"3.1.in.0": {"physical": 12}, "3.1.in.1": {"normalized": 0.5}, "1.1.in.2": {"on": true}, "3.1.in.3": {"raw": 13824}}` |
| `GET /api/stations/{name}/diagnoses` | the faults the station reports: `[{channel, slot, subslot, number, fault}]` |
| `POST /api/stations/{name}/diagnoses` | raise or clear a channel's fault: `{"channel": "3.1.in.0", "fault": "wire break", "on": true}`; the PLC gets a diagnosis alarm (faults: wire break, short circuit, overload, undervoltage, overvoltage, overtemperature, upper limit exceeded, lower limit exceeded, error) |
| `POST /api/stations/{name}/alarms` | send a process alarm: `{"slot": 3, "subslot": 1, "usi": 1, "data": "0102"}` (item optional); 409 without a PLC, 502 unacknowledged |
| `GET /api/events` | server-sent events: `{gen, error, stations: {name: state}}` on every change (at most every 50 ms); a new `gen` is a new rig |

The page and the API listen on 127.0.0.1 by default (`-ui ADDR`): whoever reaches them controls
the stations.

## Manual

The manual (tutorials, how-to guides, reference, explanation) is part of the binary: the page
links to it under **Manual** (`/manual/`). Its sources are in `docs/`; `docs/build.sh` builds it
into `manual/` with MkDocs, `docs/shots.sh` retakes its screenshots of a made-up example device.

## License

MIT. The binary and the manual contain components under their own licenses; their texts are in
`LICENSES/` and in the manual. pn-device-sim ships no GSDML files: they are their manufacturers'
works, bring your own.

PROFINET® is a registered trademark of PROFIBUS Nutzerorganisation e.V. (PNO). pn-device-sim is
not affiliated with or certified by PNO.
