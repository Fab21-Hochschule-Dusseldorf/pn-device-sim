# Name a new device by DCP

A real station comes from the factory without a name; the engineering tool finds it by its MAC
address and gives it a name and an address (DCP Set), or the PLC gives it the address at start.
A simulated station does the same.

## Set up a new device

On the **Configure** page, leave the station's **Name** empty and give it **Address** `dcp`. Apply.
The station runs without a name: the page calls it `unnamed-1` (and the API too), its head
module card says *name: none (a new device)*.

## Name it

In the engineering tool, search the network for devices: the station shows up with its MAC
address and no name. Assign the name (and, if you like, an address) as for a real device.

A Set the tool marks as permanent (the usual case) is kept, as a real device keeps it in its
memory:

- the name and the address go into the rig and its file,
- the station keeps its MAC address (made from the name otherwise, it would change with it),
- after a restart the station has its name and address again.

A temporary Set is lost at a restart, as with a real device.

## Make it new again

A factory reset of the communication parameters (Reset to factory settings in the engineering
tool) clears the name and the address, in the rig too: the station is a new device again.

A station without an address of its own (Address empty: it answers with the computer's address)
keeps that address; a DCP Set of another one is refused.
