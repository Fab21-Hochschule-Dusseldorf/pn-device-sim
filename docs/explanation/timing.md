# Timing and the data hold time

## The cycle

In a PROFINET connection, the station and the PLC send their cyclic data at a fixed rate. The
PLC chooses it in the Connect:

- the **send clock**, a multiple of 31.25 µs (often 1 ms),
- the **reduction ratio**: data go out every n-th send clock.

Send clock × reduction ratio is the **cycle** (the update time), for example 1 ms × 4 = 4 ms.
Every cycle the PLC sends the station its outputs, and the station sends the PLC its inputs: two
streams of frames, one each way.

## The data hold time

Each side watches the stream it receives: when no valid frame comes for **data hold factor**
cycles, it ends the connection. With a cycle of 4 ms and a factor of 3, a gap of 12 ms is enough.

- The station watches the PLC's outputs. When they stay away, the station ends the connection and
  its card says "consumer data hold timer expired". It starts watching with the PLC's first output
  frame: a soft PLC whose application was just started sends its first outputs a while after the
  connection is up.
- The PLC watches the station's inputs. When they stay away, the PLC ends the connection and shows
  the reason itself (in the engineering tool: the device's status and the log).

An engineering tool calls the factor the **watchdog factor** or sets a **watchdog time**
(cycle × factor). The station's card shows what the PLC asked for, for example
`cycle 4 ms (1 ms × 4), data hold 12 ms (× 3)`.

## Who is late: the longest gaps

On a real interface, the station measures both streams where the frames enter and leave
pn-device-sim, and its card shows the longest gap since the connection started:

```
longest gap PLC → station 5.2 ms, station → PLC 4.3 ms
```

- **PLC → station** is the longest time between two of the PLC's output frames. It includes the
  PLC's own delays, its computer's network stack, and the network.
- **station → PLC** is the longest time between two of the station's input frames as
  pn-device-sim sent them: its own delays.

Both should stay near the cycle. The line turns red when one comes within three quarters of the
data hold time. When the connection ends abnormally, the card keeps the gaps up to the end
("longest gap until then"). Read them so:

| What you see | Who is late |
|---|---|
| PLC → station near or above the data hold time, the station ended the connection | the PLC (or its computer) |
| station → PLC well above the cycle | pn-device-sim (or its computer) |
| PLC → station small, and still "consumer data hold timer expired" | the PLC stopped sending: it was stopped or got a download, or the network was cut; else frames lost on the way |
| both small, and the PLC ends the connection | the PLC receives late: its own scheduling |

The gaps are measured at the interface: what the operating system delays before a frame reaches
pn-device-sim, or after pn-device-sim sends it, is not in them.

## Why a PC is late

Windows, macOS and Linux without a real-time kernel do not promise when a program runs: a
program that waits for its next cycle runs when the operating system gets round to it. That is
usually within a millisecond, but now and then it takes 10 to 30 ms, for example when

- another program takes the processor (an engineering tool compiling, a browser, a virus scan),
- the computer saves energy: lower clock rates, slower cores, coarse timers (Windows 11 does so
  with programs that have no window),
- it runs in a virtual machine, whose processors the host computer schedules in turn.

A soft PLC without a real-time extension has the same delays,
and its delays end the connection just as pn-device-sim's would.

## What pn-device-sim does about it on Windows

- It runs at **high priority**: other programs of normal priority wait for it.
- It asks Windows **not to throttle** it (no "efficiency mode", full clock rate) and for **1 ms
  timers**.
- The thread that reads the network interface runs at **time-critical** priority, so that it
  takes a frame as soon as it arrives.

In Task Manager (**Details**), `pn-device-sim.exe` shows the priority **High**.

## What helps

1. **Give the connection room.** In the PLC's configuration of the device, raise the reduction
   ratio (the update time) to 8 or 16 ms and the watchdog factor so that the data hold time is
   some 40 ms or more. A cycle faster than the PLC task that uses the data gains nothing: the task
   reads only every n-th value. Match the cycle to the task.
2. **Give the computer room.** Close what you do not need, use the power plan for high
   performance, and give a virtual machine processors of its own.
3. **Use a real-time PLC runtime** for cycles of a few milliseconds: one with a real-time
   extension or on Linux with a real-time kernel.

## Measure your setup

1. Connect the PLC with a generous timing (cycle 16 ms, data hold 48 ms or more).
2. Let it run for some minutes, and do on the computer what you do in a lesson: compile and
   download in the engineering tool, open a browser.
3. Read the longest gaps on the station's card. The data hold time must be well above the larger
   of the two; some 2 to 3 times the longest gap leaves room.
4. Shorten the cycle step by step, and keep the data hold time above that.
