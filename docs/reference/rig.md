# Rig file

A rig is the interface and the stations on it, as JSON.

```json
{
  "interface": "eth1",
  "stations": [
    {
      "name": "rio-1",
      "ip": "dcp",
      "gsdml": "gsdml/GSDML-example.xml",
      "dap": "Head module",
      "slots": { "1": "DI 8", "2": "DQ 8", "3": "AI 4", "4": "AQ 2" },
      "channels": { "3.1.in.0": { "kind": "voltage", "unit": "V", "lo": 0, "hi": 10, "rawLo": 0, "rawHi": 27648 } }
    }
  ]
}
```

## Rig

| Field | |
|---|---|
| `interface` | a network interface's name (`ifaces` lists them), or `demo`: a virtual network with a PLC of the tool's own |
| `stations` | the stations |
| `ioLinkPorts` | the simulated IO-Link devices on the stations' master ports, see below; the master is a station of the rig, from its vendor's GSDML file (a rig with ports and no station does not run) |

## Station

| Field | |
|---|---|
| `name` | the device name the PLC knows the station by; empty for a new device, which the PLC or an engineering tool names by DCP (the page and the API call it `unnamed-N` meanwhile) |
| `ip` | the station's IP address: empty for the interface's own address; `dcp` for one the PLC sets; or an address with its prefix length, `192.168.0.50/24` |
| `mac` | a station's own MAC address (with an address of its own); default one made from the interface's MAC and the name |
| `gsdml` | the GSDML file, relative to the rig file's folder |
| `dap` | the head module's ID (`daps` lists them); default the file's first |
| `slots` | the modules by slot number, by their catalog names (`catalog` lists them). Modules the file fixes in a slot are plugged without being named |
| `ports` | a head module's pluggable port submodules by subslot, for example `{"32769": "PORT ID"}`; default the file's choice; `""` leaves the subslot empty |
| `submodules` | a module's selectable submodules (its file's UseableSubmodules) by `"slot.subslot"`, by their IDs, for example `{"1.2": "PORT_4I"}`; default the file's choice (the ones it fixes or uses there); `""` leaves the subslot empty. An IO-Link port's is chosen to fit its device unless named |
| `channels` | scaling overrides by channel ID, see below |
| `fullScale` | the raw value at the end of a module's nominal range, by slot, for example `{"3": 30000}`; default 27648. A channel's own scaling in `channels` wins |

## IO-Link ports

A simulated IO-Link device on a master's port (see [Simulate IO-Link devices](../how-to/iolink.md)):

| Field | |
|---|---|
| `port` | the port number, 1..255 |
| `iodd` | the device's IODD (XML, or the manufacturer's zip), relative to the rig file's folder: it gives the device's identity, process data and channels |
| `station` | the master's station name; may be left out with one station |
| `slot`, `subslot` | where the port's submodule is; default subslot port+1 of the station's IO-Link module |
| `variant` | the IODD's process data layout (its ProcessData ID); default its first |
| `name` | a name for the device; default the IODD's |
| `vendorId`, `deviceId`, `pdInBits`, `pdOutBits`, `channels` | the device without an IODD (as an IODD tool writes them): its identity, process data bits each way, and its channels (`id`, `name`, `dir` `in` or `out`, `bitOffset` from the last byte's least significant bit, `bitLength`, `signed` (true: a two's complement integer), `type` `bool`, `uint`, `int` or `float32`, `scale`, `offset`, `unit`) |
| `format` | `pqi`: the data then the PQI byte, also for a submodule outside the IO-Link profile (one in it, API 0x4E01, has it anyway) |

## Channels

An override of an analog channel's scaling (see [Change an analog channel's scaling](../how-to/scaling.md)):

| Field | |
|---|---|
| `kind` | `current`, `voltage`, `temperature`, `resistance`, `analog` (no unit), `raw` (no scaling) or `off` |
| `unit` | the unit shown and used for `physical` values |
| `lo`, `hi` | the nominal range in the unit |
| `rawLo`, `rawHi` | the raw values at `lo` and `hi` |
| `range` | a text for the page |
