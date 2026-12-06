# Simulate IO-Link devices

An IO-Link master is a PROFINET station whose ports each carry an IO-Link device: a sensor, a
valve, an actuator. pn-device-sim simulates the master and, behind each port, a device described by
its **IODD** (the device description its manufacturer publishes, as a GSDML file describes a
PROFINET device). The PLC sees the master's process data as with the real hardware; on the page you
set the devices' values in their units, and see what the PLC sends them.

It simulates the master's process image and the devices' process data. It does not simulate the
IO-Link wire, the devices' parameters (ISDU), Data Storage or events.

## What you need

- **A master's GSDML file**: of a real IO-Link master that follows the PROFINET IO-Link profile,
  from its manufacturer's download (pn-device-sim has no master of its own and ships no device
  description).
- **An IODD per kind of device**: from the device manufacturer (most publish them on
  [ioddfinder.io-link.com](https://ioddfinder.io-link.com)), as the XML file or the zip they come
  in. Devices of different manufacturers mix freely: each port has its own IODD.

## Configure the master and its devices

1. On the page, **Configure**, **Upload GSDML…** with the master's file, then **Add station**;
   choose the master's file in the station's **GSDML** list, and plug its IO-Link module as the real
   master has it (a file that fixes it in its slot plugs it by itself).
2. **Upload IODD…** for each kind of device (or choose **Upload an IODD…** in a port's list).
3. In the station's **IO-Link ports** table, choose the device for each port that has one. The
   **Port submodule** follows by itself: the smallest that fits the device's process data (the
   input data with the port qualifier byte, PQI). The **Process data** column shows how much the
   device has; an IODD with several layouts offers them there. A larger submodule chosen by hand
   works as well (the device leaves the other bytes unused) and stays when you choose another
   device it fits, or none; for a device, the **Process data** column marks a submodule chosen by
   hand, with **Follow the device** to go back to the smallest that fits. The submodule is the master's reservation for the port, not a property of the
   device: the PLC plugs the same.
4. Give the master a **Name** and an **Address** as for any station (see
   [Run on a network interface](network.md)), and **Apply**.

The **Stations** page shows the master and, next to it, a card per device: its values in the
units of its IODD (switches for switching outputs and flags), what the PLC sends it, and its state
at the port: **Device connected** (unplug it), **Process data valid**, **Device error**.
A port whose submodule has data but no device (no IODD) has a card as well: the submodule's data as
they are.

## Configure the PLC

The PLC's configuration must match the master's, port by port. In the PLC's engineering tool:

1. Install the master's GSDML file: the same file the simulated master is made from.
2. Under the PROFINET controller, add the master. Give it the station name and IP address of the
   simulated master.
3. Plug into each port of its IO-Link module the submodule pn-device-sim chose (the **Port
   submodule** column names it, and the device's card on the **Stations** page).
4. Set the timing generously for a soft PLC (see [Timing](../explanation/timing.md)): a
   reduction ratio of 16 or more, a data hold time of some 40 ms or more.
5. Download and start the application.

At start-up the PLC writes each port's parameters (record 0xB100): the station takes them.

## Use the device's values in the PLC program

The port's input data are the device's process data, bytes as IO-Link sends them, followed by the
PQI byte (bit 5: device connected, bit 6: device error, bit 7: data valid); its output data are the
device's output process data. A device card's **Function block for the PLC** link exports a
function block (PLCopen XML) that decodes them:

1. Import it with the engineering tool's PLCopen XML import.
2. Call it in a task, with its `InByte0`, `InByte1`, … inputs from the port's input bytes in order,
   and its `OutByte0`, … outputs to the port's output bytes; `BaseOutByte` inputs keep the output
   bits no channel has (0 when the device has no others).
3. Its outputs are the device's values in their units (`LREAL`) or as they are (`BOOL`, `UDINT`,
   `DINT`, `REAL`), and `Connected`, `DataValid` and `EventPending`; its `Set_…` inputs are the
   values the PLC sends.

For example, with the sensor on port 1 of the source's `examples/iolink-master` in a submodule of
four data bytes and the PQI, which the PLC maps to the input bytes `%IB4` to `%IB8` (the widths
and addresses depend on the master and the submodule):

```iecst
VAR
    sensor : FB_IOL_Temperature_and_distance_sensor_P1;
    port1 AT %IB4 : ARRAY[0..4] OF BYTE;
END_VAR

sensor(InByte0 := port1[0], InByte1 := port1[1], InByte2 := port1[2], InByte3 := port1[3], InByte4 := port1[4]);
temperature := sensor.Temperature_1; (* °C *)
```

## From a script

`GET /api/iolink/ports` lists the ports with their devices, channels and values;
`POST /api/iolink/ports/{station}/{port}/device` sets a device (`{station}`: the master's station
name): `{"engineering": {"1.in.0": 23.4}}` sets a
channel in its unit, `{"values": {...}}` raw, `{"connected": false}` unplugs it (see the
[REST API](../reference/api.md)).

## A rig file of ports

A rig names the master as a station and the IODD of each port's device:

```json
{
  "interface": "demo",
  "stations": [
    {"name": "iolm-1", "ip": "dcp", "gsdml": "gsdml/master.xml", "slots": {"1": "<the IO-Link module's name>"}}
  ],
  "ioLinkPorts": [
    {"port": 1, "iodd": "iodd/sensor.xml"},
    {"port": 2, "iodd": "iodd/valve.xml"}
  ]
}
```

The station takes the file's first head module (`dap` names another) and the modules the file
fixes; `slots` names the IO-Link module when the file does not fix it. A port belongs to the rig's
only station; with several stations it names its `station`. It may name
its `slot` and `subslot` (port n: subslot n+1 of the master's IO-Link module), the IODD's process
data layout (`variant`), or its channels itself (`channels`, as an IODD tool writes them) instead of
an IODD: the source's `examples/iolink-master` has two devices that way.

A rig of ports only, as an IODD tool writes it, does not run: add the master. The page lists such
ports with a button that adds the master they name (**Add station** for ports that name none); then
choose its GSDML file.
