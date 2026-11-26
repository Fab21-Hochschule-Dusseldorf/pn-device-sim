# Addresses and names

## The identity

A station answers the PLC's questions about what it is (DCP Identify, the identification
records) with what its GSDML file says: the manufacturer's vendor ID, the device ID, the order
number. That is what lets a PLC configured for the real device take the simulated one, and it is
why the station must stay in a closed laboratory network: to anything on the network it looks
like that manufacturer's device.

## The device name

A PLC knows a PROFINET device by its **device name** (station name), not by its address. It
finds the device by the name (DCP Identify) and then gives it its IP address (DCP Set). A
station's `name` in the rig is that name; set the same in the engineering tool.

## The interface's address

A station without an address of its own uses the interface's IP address. The operating system's
IP stack then carries the PLC's connection requests (RPC over UDP). This is the simplest set-up:
one station, the computer's address. The station cannot change the computer's address, so it
refuses when a PLC sets another one by DCP; the head module card says so. Give the PLC the
interface's address for the device.

## An address of its own

A station with `ip` set to `dcp` or to an address has an IP stack of its own, with a MAC address
of its own. The tool opens the interface in promiscuous mode, receives every frame, and hands
each to the station whose MAC address it is sent to; frames to a group address go to all
stations. This is how several stations share one interface, and how a PLC can give a station an
address by DCP, as it does with real devices.

The MAC address is made from the interface's MAC address and the station's name, so it stays the
same from run to run. It is a locally administered address (it starts with `02`).

## Checks

Two devices with one address break both, so the tool reserves every station's addresses before it
starts any: names, MAC and IP addresses are unique, and an address of a station is not the
interface's own. An address a PLC sets later by DCP is checked the same way.
