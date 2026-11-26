# Your first simulated station

In this tutorial you build a simulated remote I/O station, watch a PLC exchange data with it and
set its inputs. You need no PLC and no network access: the tool's **demo network** brings a PLC of
its own. It takes about ten minutes.

You need:

- `pn-device-sim` (see [Command line](../reference/cli.md) to build it),
- a GSDML file of a PROFINET device with I/O modules. Manufacturers publish the files of their
  devices; take the one of a remote I/O station you know. The screenshots show a made-up
  "Example remote IO" with four modules.

## 1. Start the tool

Start the installed app ([Install the app](../how-to/install.md)): it opens its page in the
browser. Or run it in a terminal:

```sh
./pn-device-sim
```

It prints the address of its page, `http://127.0.0.1:8099/`. Open it in a browser. With no rig
yet, the page says that no station runs.

## 2. Configure a station

Click **Configure**.

1. Under **Interface**, choose **demo** (a virtual network with a PLC of the tool's own).
2. Click **Add station**. Name it `rio-1`.
3. Click **Upload GSDML…** and choose your file (an `.xml`, or the manufacturer's `.zip` with
   it). Choose it under **GSDML**.
4. Choose the **head module** you want.
5. Click **Add module** and choose a module for slot 1, for example a digital input module. Add a
   digital output module, an analog input module and an analog output module in the next slots.
   The list offers only the modules the file allows in a slot.
6. Click **Apply**.

![The Configure tab](../img/configure.png)

## 3. Watch the station run

Click **Stations**. The head module card turns green and says **exchanging data**: the demo PLC
found the station, connected and is now exchanging data with it every few milliseconds.

- The digital output module's LEDs run: the demo PLC writes a running light.
- The analog output channels move: the demo PLC writes waves. Each channel shows its value in
  its unit (mA, V) and the raw value the PLC wrote.

## 4. Set inputs

- Click an LED of the digital input module. It lights up: the PLC now reads that input as 1.
- Drag the slider of an analog input channel. The value is in the channel's unit, for example
  12 mA; the raw value next to it is what the PLC reads.

## 5. Look at a module's parameters

Click the name of the analog input module. A panel opens with its parameters: the measuring
range of each channel, the diagnostics enabled, and so on. They are the GSDML file's defaults
until a PLC writes its own; the panel says which.

![A module's parameters](../img/parameters.png)

The measuring range is what gives each channel its unit and scale: a channel set to
"Current 4..20 mA" shows 4 mA at raw 0 and 20 mA at raw 27648.

## 6. Save the rig

Back under **Configure**, click **Save** and give a file name, for example `rig.json`. Next time,
start the tool with it:

```sh
./pn-device-sim rig.json
```

## What you did

You simulated a station from a GSDML file, watched a PLC exchange data with it, set its inputs
and read its parameters. Next, [connect a soft PLC on the same computer](connect-plc.md).
