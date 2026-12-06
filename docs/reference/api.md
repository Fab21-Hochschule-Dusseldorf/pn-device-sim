# REST API

The API is at the page's address (`http://127.0.0.1:8099` by default). Bodies are JSON. `{name}`
is a station's name. A request the tool refuses answers 4xx with the reason as text.

## About

| | |
|---|---|
| `GET /api/about` | what it is: `{name, version, license, copyright, notice, source, components}`, each component `{name, version, license}` (the texts: [Licenses](../licenses.md)) |

## Rig

| | |
|---|---|
| `GET /api/config` | the rig: `{config, path, error, gen}`. `error` says why it does not run, `gen` counts the rigs applied |
| `PUT /api/config` | apply a rig (body as in the [rig file](rig.md)). 422 with the reason when it does not run (it is kept all the same). The answer's header `X-Rig-Gen` is the new rig's number. With the header `X-Rig-Expect: N` it applies only over rig number N, else 409 |
| `POST /api/config/save[?path=FILE]` | write the rig to its file, or to `FILE`, which becomes its file. `X-Rig-Expect` as above |
| `GET /api/interfaces` | the network interfaces and the raw Ethernet backend |

## GSDML files

| | |
|---|---|
| `GET /api/gsdml` | the GSDML files of the library and of the rig |
| `POST /api/gsdml?name=FILE` | upload a GSDML file (`.xml`), or a `.zip` with them (its `.xml` files only, all or none) |
| `GET /api/gsdml/daps?file=FILE` | a file's head modules: `[{id, name, slots}]` |
| `GET /api/gsdml/catalog?file=FILE&dap=ID` | a head module's identity, ports and modules: `{station, vendor, order, ports, modules: [{name, ident, slots, fixed, in, out, submodules}]}`; `submodules` are a module's selectable ones: `{id, name, subslots, fixed, used, in, out, iolink}` (`iolink`: an IO-Link port's) |

## Stations

| | |
|---|---|
| `GET /api/stations` | the running stations: identity and plugged slots, each submodule's `name`, `iolink` (the submodule is in the IO-Link profile's API; from subslot 2 on, a master's port), `port` (in the station's first IO-Link module, n for subslot n+1: the number by its place, a device there may have another) and data items (direction, type, text, byte offset, size, bits) |
| `GET /api/stations/{name}/state` | `{conn, lost, notice, mac, name, ip, in, out, records, channels, diagnoses}`, see below |
| `POST /api/stations/{name}/inputs` | set input bytes: `{slot, subslot, offset, data}` (hex at a byte offset), or one bit: `{slot, subslot, offset, size, bit, on}`; or a list of them, all or none. An IO-Link port's submodule is its device's: set it through `/api/iolink/ports` |
| `GET /api/stations/{name}/parameters` | each plugged submodule's parameter records: whether the PLC `written` them (else the file's defaults), the bytes, each parameter's name, menu, value and the value's text |
| `GET /api/stations/{name}/channels` | the [channels](channels.md) with their values |
| `POST /api/stations/{name}/channels` | set input channels by ID: `{"3.1.in.0": {"physical": 12}, "3.1.in.1": {"normalized": 0.5}, "3.1.in.2": {"raw": 13824}, "1.1.in.2": {"on": true}}`; all or none. An IO-Link port's channels are its device's: set them through `/api/iolink/ports` |
| `GET /api/stations/{name}/diagnoses` | the faults the station reports: `[{channel, slot, subslot, number, fault}]` |
| `POST /api/stations/{name}/diagnoses` | raise (`"on": true`) or clear a channel's fault: `{"channel": "3.1.in.0", "fault": "wire break", "on": true}`. 502 when the PLC did not acknowledge the alarm (the station keeps the change) |
| `POST /api/stations/{name}/alarms` | send a process alarm: `{"slot": 3, "subslot": 1, "usi": 1, "data": "0102"}` (`usi` and `data`, hex, are the optional alarm item). 409 when no PLC is connected, 502 when it did not acknowledge |
| `GET /api/faults` | the faults there are, by name (see [Faults](faults.md)) |

## IO-Link

| | |
|---|---|
| `GET /api/iolink/ports` | the running IO-Link ports: the port, station, slot and subslot, `submodule` (the port submodule's name, as the PLC must have it), the device (`device`: vendor and product; `channels`, `pdInBits`, `pdOutBits` from its IODD), `layout` (`pqi`: data then the PQI byte; `status`: the status byte first), `connected`, `pdValid`, `eventPending`, `pdIn` and `pdOut` (hex), `outputGood`, and each channel's `values` (raw) and `engineering` value |
| `GET /api/iolink/ports/{station}/{port}` | one of them: the master's station name and the port number |
| `POST /api/iolink/ports/{station}/{port}/device` | change the device: `connected`, `pdValid`, `eventPending` (true or false), `pdIn` (the input process data, hex), `values` and `engineering` (channels by ID: raw, or in their unit), `bits` (`[{"channel": "1.in.3", "bit": 0, "on": true}]`); a field left out stays. Output channels are the PLC's |
| `GET /api/iolink/ports/{station}/{port}/plcopen.xml` | a function block for the PLC (PLCopen XML) decoding the port's device |
| `GET /api/iodd` | the IODDs of the rig and of the library (an `iodd` folder beside the GSDML library, or in the folder `-gsdml` names), each with its identity and process data, or why it cannot be read |
| `POST /api/iodd?name=FILE` | add an IODD (the XML or the manufacturer's zip, the body) to the library, once it reads as one |
| `GET /api/events` | server-sent events, see [Events](events.md) |

## A station's state

| Field | |
|---|---|
| `conn` | the PLC's connection: `state` (`None`, `Parameterizing`, `ApplicationReadyPending`, `Data`, `Closed`), `controller`, `cycleMs`, and `timing`: `sendClockMs`, `reductionRatio`, `cycleMs`, `watchdogFactor`, `dataHoldFactor`, `dataHoldMs`; on a real interface `gaps`: the longest gap since the connection started between two cyclic frames, in ms, `plc` (the PLC's outputs as they reached the station) and `station` (its inputs as they left it), see [Timing](../explanation/timing.md) |
| `lost` | the last abnormal end of the connection: `at`, `reason`, `measure`, `count`, `first`, and `gaps` up to the end |
| `notice` | what the station refused the PLC, for example an address |
| `mac`, `name`, `ip` | the station's addresses and its current device name |
| `in` | the inputs as hex by `"slot.subslot"` |
| `out` | the outputs by `"slot.subslot"`: `{data, good}`; `good` is the PLC's provider status |
| `records` | the parameter records the PLC wrote, as hex by `"slot.subslot.index"` |
| `channels` | the [channels](channels.md) |
| `diagnoses` | the faults the station reports |
| `signal` | the last DCP Signal (an engineering tool's *flash LED*), in Unix milliseconds |
