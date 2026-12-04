# Connect a soft PLC on the same computer

In this tutorial you connect a PLC runtime (a soft PLC) on your computer to a simulated station
on the same computer: the intended setup of pn-device-sim. The PLC configures the station from
the same GSDML file as it would the real device.

You need:

- the rig from [Your first simulated station](first-station.md), or any rig,
- a PLC runtime with a PROFINET controller and its engineering tool, on this computer,
- pn-device-sim installed ([Install the app](../how-to/install.md)), with access to the network
  interface the PLC runtime uses for PROFINET ([Run on a network interface](../how-to/network.md)).

## 1. Find the interface

The PLC runtime uses one of the computer's network interfaces for PROFINET. List them:

```sh
pn-device-sim ifaces
```

Each interface that is up shows whether pn-device-sim can send and receive frames there
(`raw Ethernet: ok`). Take the one the PLC runtime uses, for example `Ethernet` or `en0`. On
Windows, take a virtual adapter for both, not the network card (see
[Next to a soft PLC on the same computer](../how-to/network.md#next-to-a-soft-plc-on-the-same-computer-the-intended-setup)).

## 2. Move the station to the interface

On the page, click **Configure**, choose that interface instead of **demo**, and give the
station an **Address** of its own: `dcp` (the PLC sets it, as it does for real devices) or an
address in the interface's subnet, for example `192.168.0.50/24`. A new station has `dcp`
already. The computer's own address belongs to the PLC. Click **Apply**.

## 3. Configure the PLC

In the PLC's engineering tool:

1. Install the same GSDML file.
2. Add the device to the PLC's PROFINET network with the same head module.
3. Plug the same modules into the same slots.
4. Set the device name to the station's name (for example `station-1`) and give it an IP
   address in the interface's subnet that no one else has.
5. Set the modules' parameters as you like, for example an analog channel's measuring range.
6. Download the project and start the PLC.

## 4. Watch it connect

On the Stations page the head module card goes from **connecting** to **exchanging data**, and
shows the PLC's address and its timing, for example `cycle 16 ms (4 ms × 4), data hold 48 ms`.

Click the analog module's name: the parameter panel now says the parameters are as the PLC wrote
them, with the measuring ranges you set in the engineering tool. The channels show the matching
units and scales.

## 5. Exchange data

- Set an input on the page and watch the PLC read it (in the engineering tool's online view).
- Write an output in the PLC and watch it on the page.

If the connection drops again and again, see [Stop connection losses](../how-to/connection-losses.md).
If the PLC does not find the station, check the device name and that it uses the same interface.

## A PLC on another computer

A hardware PLC, or a soft PLC on another computer, connects the same way through the interface
that leads to it. There the station may also use the interface's own address (leave **Address**
empty); give the PLC that address for the device.

## What you did

Your PLC now treats the simulated station as its remote I/O. Drive its inputs from a process
simulation with the [REST API](../how-to/scripting.md), or test the PLC program's fault handling
by [raising channel faults](../how-to/faults.md).
