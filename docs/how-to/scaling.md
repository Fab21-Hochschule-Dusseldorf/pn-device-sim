# Change an analog channel's scaling

The tool scales an analog channel by its parameters (for example "Current 4..20 mA") on the
common convention for 16-bit values: raw 0..27648 is the nominal range, -27648..27648 around zero.

## A module with another full scale

Some modules put the end of the nominal range at another raw value, for example 30000, often
selectable with a "data format" parameter. Look it up in the module's manual, then give the
module that **full scale**: on the Configure page in the slot's **Full scale** column, or in the
rig file:

```json
"fullScale": { "3": 30000 }
```

Its analog channels keep the range from their parameters and scale on the new value: 4..20 mA is
raw 0..30000, -10..10 V is -30000..30000.

## One channel

When a device scales otherwise, or its parameters do not say the range, override the channel's
scaling in the rig file:

```json
{
  "name": "rio-1",
  "gsdml": "GSDML-example.xml",
  "slots": { "3": "AI 4" },
  "channels": {
    "3.1.in.0": { "kind": "voltage", "unit": "V", "lo": 0, "hi": 10, "rawLo": 0, "rawHi": 32000 }
  }
}
```

`lo` and `hi` are the range in the unit, `rawLo` and `rawHi` the raw values at its ends. With
`lo` below zero the channel is bipolar: normalized values run -1..1. The fields are listed under
[Rig file](../reference/rig.md#channels).

An override applies to analog channels only, and wins over the range the PLC's parameters set.
