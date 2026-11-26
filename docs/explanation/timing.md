# Timing and the data hold time

## The cycle

In a PROFINET connection, the station and the PLC send their cyclic data at a fixed rate. The
PLC chooses it in the Connect:

- the **send clock**, a multiple of 31.25 µs (often 1 ms),
- the **reduction ratio**: data go out every n-th send clock.

Send clock × reduction ratio is the **cycle** (the update time), for example 1 ms × 4 = 4 ms.

## The data hold time

Each side watches the other: when no valid data come for **data hold factor** cycles, it ends the
connection ("consumer data hold timer expired"). With a cycle of 4 ms and a factor of 3, a gap of
12 ms is enough.

A PLC in a virtual machine, or on a PC with other work, does not always send to the
millisecond: a send skipped now and then is normal there, and two in a row end a tight
connection. The station then reports the loss with a measure: raise the reduction ratio or the
data hold factor ([how](../how-to/connection-losses.md)).

A cycle faster than the PLC task that uses the data gains nothing: the task reads only every
n-th value. Match the cycle to the task.
