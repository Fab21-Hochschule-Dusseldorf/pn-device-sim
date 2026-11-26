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
| `channels` | scaling overrides by channel ID, see below |
| `fullScale` | the raw value at the end of a module's nominal range, by slot, for example `{"3": 30000}`; default 27648. A channel's own scaling in `channels` wins |

## Channels

An override of an analog channel's scaling (see [Change an analog channel's scaling](../how-to/scaling.md)):

| Field | |
|---|---|
| `kind` | `current`, `voltage`, `temperature`, `resistance`, `analog` (no unit), `raw` (no scaling) or `off` |
| `unit` | the unit shown and used for `physical` values |
| `lo`, `hi` | the nominal range in the unit |
| `rawLo`, `rawHi` | the raw values at `lo` and `hi` |
| `range` | a text for the page |
