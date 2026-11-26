# pn-device-sim

!!! danger "Not a PROFINET device. For higher education and teaching only."
    pn-device-sim is a teaching and laboratory tool of a university. It is not a PROFINET device
    and not a product: it is not certified by PROFIBUS & PROFINET International (PI), and it is
    not meant for production systems or production networks. A simulated station identifies
    itself on the network with the vendor ID and device ID of the GSDML file it is built from, so
    to a PLC it looks like that manufacturer's device: run it only in closed laboratory networks.

pn-device-sim simulates PROFINET IO devices (remote I/O stations) from their GSDML files. A PLC
finds a simulated station on the network, connects to it, writes its parameters and exchanges
data with it, as it would with the real hardware. Use it to commission and test a PLC program
without the I/O, or to couple a PLC to a process simulation.

![The Stations page with a running example station](img/stations.png)

## The intended setup: a soft PLC on the same computer

pn-device-sim is made for a PLC runtime (a soft PLC) and its engineering tool on the **same
computer** as the simulated stations: one PC is the whole laboratory, with the PLC, its
program and the remote I/O. The stations have addresses of their own on the computer's network
interface; the computer's own address is the PLC's. A hardware PLC or a PLC on another computer
works as well, through the interface that leads to it.

- Load a GSDML file, choose the head module, plug modules into slots.
- Watch the PLC's connection, every module's LEDs and analog values in the browser; set inputs by
  a click or a slider.
- See each module's parameters as the PLC wrote them, decoded with the file's descriptions.
- Read and set analog channels raw, normalized or in mA and V; the range comes from the
  channel's parameters.
- Raise a wire break or a short circuit on a channel: the PLC gets a real diagnosis alarm.
- Do all of it from a script through the REST API; keep a rig in a JSON file.

## How this manual is organized

| Part | For | Start with |
|---|---|---|
| [Tutorials](tutorials/first-station.md) | learning the tool step by step | [Your first simulated station](tutorials/first-station.md) |
| [How-to guides](how-to/network.md) | getting a particular job done | [Run on a network interface](how-to/network.md) |
| [Reference](reference/cli.md) | looking up commands, files, the API | [REST API](reference/api.md) |
| [Explanation](explanation/station.md) | understanding how and why it works | [How a simulated station works](explanation/station.md) |
