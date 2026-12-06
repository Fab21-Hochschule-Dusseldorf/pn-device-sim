# IO-Link master example

A simulated IO-Link master with two made-up IO-Link devices, their channels in the rig (a real
device's port names its IODD instead). The master comes from a real master's GSDML file (one that
follows the PROFINET IO-Link profile), which is not part of pn-device-sim: get it from the
master's manufacturer and save it as `gsdml/master.xml` here. The rig takes the file's first head
module and the modules it fixes; if the master's IO-Link module is not fixed in its slot, name it
in the station's `slots` (`{"1": "<the module's name>"}`), and a head module other than the first
in `dap`. Then:

```sh
pn-device-sim examples/iolink-master/rig.json
```

See the manual's *Simulate IO-Link devices*.
