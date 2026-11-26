# How a simulated station works

A PROFINET IO device is described by its GSDML file: its head modules, the modules that fit
into its slots, each submodule's input and output data, its parameters. A PLC's engineering
tool reads the same file to configure the device. pn-device-sim builds a station from it that
behaves on the network as the device does.

```text
GSDML file ──► head module, slots, submodules, I/O data, parameters
                 │
                 ▼
             a PROFINET IO device (go-profinet) on raw Ethernet
                 │  DCP: found by name, given an address
                 │  RPC: Connect, parameter records, PrmEnd, ApplicationReady
                 │  cyclic frames: inputs to the PLC, outputs from it
                 ▼
             the page and the REST API: inputs set, outputs shown, faults raised
```

## From the file to the station

When a rig is applied, the tool reads the station's GSDML file, takes the chosen head module and
plugs the configured modules into their slots, as one plugs modules into a real station. It checks
what a real station would refuse: a module that does not fit into a slot, a slot the head module
does not have. Modules the file fixes in a slot are plugged on their own, and so are the head
module's port submodules.

## The PLC connects

1. The PLC looks for the device name on the network (DCP) and gives the station its IP address.
2. It sends a **Connect** with the configuration it expects. The station answers which
   submodules match.
3. It writes each submodule's **parameter records**, then ends the parameterization.
4. The station reports that it is ready; from then on both sides exchange **cyclic data**: the
   station sends its inputs, the PLC its outputs, every cycle.

The station only takes part in this exchange; what its inputs say is up to you, on the page or
through the API. Outputs the PLC writes are shown as they come.

## What makes it a simulation

- The I/O data are values in memory, not signals: no electrical behaviour, no filtering, no
  conversion time.
- Parameters are stored and decoded, and give analog channels their range; other parameters
  (an input delay, a substitute value) have no effect on the values.
- Faults happen when you raise them.
