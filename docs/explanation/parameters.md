# Parameters and channel meaning

## Parameter records

A module's parameters (diagnostics on or off, an input delay, a channel's measuring range) are
bytes in **parameter records**. The GSDML file describes each record: its index, its length, and
where each parameter sits in it, with its data type, its default and, for a choice, a menu of
values and texts.

The PLC writes the records when it connects. The station keeps them and decodes them with the
file's descriptions: the panel of a module shows each parameter with its name and its value's
text, as the engineering tool shows it. Until a PLC has written a record, the panel shows the
file's defaults.

## From a parameter to a channel's range

The station gives an analog channel a meaning from the parameter that sets its range. It looks
for parameters whose menu texts name ranges, for example `Current 4..20 mA`,
`Voltage +/- 10 V`, a temperature sensor type, or `Deactivated`, and for the channel number in
the parameter's name (`Channel 0 ...`). From the text it takes:

| From | Example | Gives |
|---|---|---|
| a span with a unit | `Current 4..20 mA` | kind current, 4..20 mA |
| a symmetric range | `Voltage +/- 10 V` | kind voltage, -10..10 V, bipolar |
| a temperature sensor | `Thermocouple type K` | kind temperature, tenths of a degree |
| deactivated | `Deactivated` | kind off |

When a module has analog inputs and outputs, parameters that speak of outputs go with the
outputs. A channel whose range cannot be found is `analog`: raw 0..27648 is 0..100 %.

## The scaling convention

Remote I/O modules commonly put a channel's nominal range on raw 0..27648 (-27648..27648 around
zero), with room above and below for overrange and underrange. The station uses that convention.
For a device that scales otherwise, override the channel's scaling in the rig
([how](../how-to/scaling.md)).

## Why it matters

The PLC program scales the raw value with the range it configured. The station scales with the
range the PLC wrote: set 12 mA on a 4..20 mA input, and the PLC reads raw 13824, which its
program turns back into 12 mA. Change the range in the engineering tool, download it, and the
station follows.
