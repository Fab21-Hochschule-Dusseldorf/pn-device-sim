# Raise a channel fault or a process alarm

Test how a PLC program reacts to a wire break, a short circuit or an overflow without causing
one: the station reports the fault to the PLC as a channel diagnosis alarm, as the real module
would, and goes back to normal when you clear it.

## In the page

1. On the Stations page, click the module's name. Its panel opens.
2. Under **Faults**, choose the channel and the fault, and click **Raise**.

The channel turns red; the PLC gets the alarm and lists the fault in its diagnosis. Click
**Clear** next to the fault to clear it; the PLC gets the alarm that it went.

## Through the API

```sh
curl -X POST http://127.0.0.1:8099/api/stations/rio-1/diagnoses \
  -d '{"channel": "3.1.in.0", "fault": "wire break", "on": true}'
```

`"on": false` clears it. `GET /api/stations/rio-1/diagnoses` lists the faults the station
reports; [Faults](../reference/faults.md) lists the faults there are.

A fault raised while no PLC is connected is kept: the PLC sees it when it connects. When the PLC
does not acknowledge the alarm, the request answers 502, but the station keeps the fault.

!!! note
    One submodule can have the same fault on its input and its output channel with the same
    number only once at a time. The tool refuses the second and says why.

## Send a process alarm

A process alarm is a module's hardware interrupt: a limit crossed, an edge at an input. The PLC
runs its alarm handling and acknowledges it.

In the module's panel, under **process alarm**, choose the subslot and click **Send**. An alarm
item is optional: its USI (user structure identifier, 0..0x7FFF) and its data in hex, as the
module's manual describes the alarm. Through the API:

```sh
curl -X POST http://127.0.0.1:8099/api/stations/rio-1/alarms \
  -d '{"slot": 3, "subslot": 1, "usi": 1, "data": "0102"}'
```

It answers 409 when no PLC is connected, 502 when the PLC did not acknowledge the alarm.

## Find a station on the network: flash its LED

An engineering tool's *flash LED* or *signal* function (DCP Signal) finds a device on the
network: the head module card's LED of the station flashes for 3 s.
