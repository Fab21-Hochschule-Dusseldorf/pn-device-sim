# Stop connection losses

When the PLC's connection ends abnormally, the head module card shows **connection lost** with
the time, how often it happened, the reason and a recommended measure.

## "consumer data hold timer expired"

The station stopped the connection because the PLC's output data stayed away for longer than
the **data hold time**. The PLC sets that time in the connection: its send cycle (send clock ×
reduction ratio) times the data hold factor. The head module card shows both, for example
`cycle 4 ms (1 ms × 4), data hold 12 ms (× 3)`.

A PLC on a busy PC or in a virtual machine does not always send in time: a cycle of a few
milliseconds with a factor of 3 leaves too little room. In the PLC's configuration of this
device, raise

- the **reduction ratio** (or the update time) so that the cycle matches the PLC task that uses
  the data, for example 16 ms, or
- the **watchdog factor** (data hold factor), so that the data hold time is some 40 ms or more.

Download the change. The card shows the new timing at the next connection.

On a real interface the card also shows the **longest gaps** between the cyclic frames, both ways,
and keeps them when a connection is lost: they tell whether the PLC or the station was late (see
[Timing and the data hold time](../explanation/timing.md#who-is-late-the-longest-gaps)).

On Windows, pn-device-sim runs at high priority and asks Windows not to throttle it (Windows 11
slows down programs without a window). A soft PLC without a real-time extension on the same
computer still depends on Windows' scheduling: give it the timing above.

## Other reasons

| Reason | What helps |
|---|---|
| CMI timeout | The PLC did not finish the connection in time: check that its application runs, and the network |
| alarm errors | The alarm exchange failed: check the network for lost frames |

The PLC's own aborts (it stops, a download, a new connection) are normal and not shown as a loss.
