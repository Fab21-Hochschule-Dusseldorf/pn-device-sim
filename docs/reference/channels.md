# Channels and values

## Channel ID

`slot.subslot.dir.n`, for example `3.1.in.0`:

| | |
|---|---|
| `slot`, `subslot` | where the submodule is plugged |
| `dir` | `in`: the PLC reads it, the simulation sets it; `out`: the PLC writes it |
| `n` | the channel's number among the submodule's channels of that direction: a bit each for digital data, a value each for analog data |

## Fields

| Field | |
|---|---|
| `id`, `slot`, `subslot`, `dir`, `n` | as above |
| `name` | the data item's text in the file |
| `type`, `offset`, `size`, `bit` | the data item: its type, byte offset and size in the submodule's data, a digital channel's bit (0: the least significant) |
| `kind` | `digital`; for analog channels `current`, `voltage`, `temperature`, `resistance`, `analog` (range unknown), `off` (deactivated) or `raw` |
| `unit`, `lo`, `hi` | the nominal range in the unit |
| `rawLo`, `rawHi` | the raw values at `lo` and `hi` |
| `range` | the parameter text the range comes from, for example `Current 4..20 mA` |
| `on` | a digital channel's value |
| `raw`, `normalized`, `physical` | an analog channel's value |
| `hex` | the value of a data item of no number type |
| `good` | an output the PLC marks valid; inputs always |

## Values

For an analog channel with the range `lo..hi` at raw `rawLo..rawHi`:

- `physical = lo + (raw - rawLo) / (rawHi - rawLo) × (hi - lo)`
- `normalized` is `0..1` over the nominal range, or `-1..1` when `lo` is below zero.

Ranges follow the common convention for 16-bit values unless overridden: raw `0..27648` is the
nominal range (`-27648..27648` around zero); a temperature is in tenths of a degree. Values
outside the nominal range (overrange, underrange) are valid; the raw value is limited to its
data type.
