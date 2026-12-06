# Events

## The event stream

`GET /api/events` is a stream of server-sent events. Each event is the whole picture, as JSON:

```json
{ "gen": 3, "runs": 5, "error": "", "stations": { "rio-1": { "conn": { "state": "Data" }, "in": {}, "out": {} } } }
```

`stations` holds each station's [state](api.md#a-stations-state), `iolink` each IO-Link port's state
as `GET /api/iolink/ports` gives it (an empty list without ports). An event comes on every change,
at most every 50 ms. A new `gen` means a new rig. A new `runs` alone means the same rig started
again: its interface was not ready or went away, and the stations are tried again every 3 s.

## Standard output

The tool writes one line of JSON per event to standard output, for a log or another program:

| `event` | when |
|---|---|
| `listening` | the page is up: `ui` |
| `ready` | a station runs: `station`, `type`, `mac`, `ip`; on the demo network `interface` and `stations` |
| `state` | the PLC's connection changed: `station`, `from`, `to`, `controller` |
| `output` | the PLC's outputs of a submodule changed: `station`, `slot`, `subslot`, `data`, `good` |
| `record` | the PLC wrote a parameter record: `station`, `slot`, `subslot`, `index`, `data` |
| `name`, `ip` | the PLC set the device name or the IP address: `station`, `name` or `ip`, `permanent` |
| `reset` | the PLC reset the station to its factory settings: `station`, `mode` |
| `diagnosis` | a fault was raised or cleared: `station`, `channel`, `fault`, `on`, `acknowledged`, `connected` |
| `alarm` | a process alarm was sent: `station`, `slot`, `subslot`, `usi`, `data`, `acknowledged` |
| `signal` | an engineering tool asked the station to flash its LED (DCP Signal): `station` |
| `refused`, `read refused` | the station refused the PLC something: `station`, `error` |
| `error` | the rig does not run: `error` |
