# Run several stations on one interface

Each station needs an address of its own to share an interface with others. Set the station's
**Address** in the page (or `ip` in the rig file) to one of:

| Address | The station's IP address |
|---|---|
| `dcp` | the PLC sets it by DCP when it connects, as it does for real devices |
| `192.168.0.50/24` | this address from the start (with its prefix length) |

A station with an address of its own also gets a MAC address of its own: the one under **MAC**
(`mac`), or one the tool makes from the interface's MAC and the station's name. The interface
then runs in promiscuous mode, so that the tool receives the frames for every station's MAC.

```json
{
  "interface": "eth1",
  "stations": [
    { "name": "rio-1", "ip": "dcp", "gsdml": "GSDML-example.xml", "slots": { "1": "DI 8" } },
    { "name": "rio-2", "ip": "dcp", "gsdml": "GSDML-example.xml", "slots": { "1": "AI 4" } }
  ]
}
```

Rules the tool checks before it starts the stations:

- No two stations have the same name, MAC or address.
- A station's address is not the interface's, and not the network or broadcast address of its
  subnet.
- At most one station uses the interface's own address (no `ip`).
- A PLC that sets an address by DCP gets it only when no other station has it.

See [Addresses and names](../explanation/addresses.md) for why.
