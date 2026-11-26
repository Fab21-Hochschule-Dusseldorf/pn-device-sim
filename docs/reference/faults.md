# Faults

A channel's fault is reported to the PLC as a channel diagnosis with its channel error type:

| Fault | Error type |
|---|---|
| `short circuit` | 0x0001 |
| `undervoltage` | 0x0002 |
| `overvoltage` | 0x0003 |
| `overload` | 0x0004 |
| `overtemperature` | 0x0005 |
| `wire break` | 0x0006 |
| `upper limit exceeded` | 0x0007 |
| `lower limit exceeded` | 0x0008 |
| `error` | 0x0009 |

The station raises a fault regardless of whether the module's parameters enable that diagnosis.
See [Raise a channel fault](../how-to/faults.md).
