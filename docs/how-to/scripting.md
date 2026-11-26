# Drive a station from a script

Everything the page does goes through the [REST API](../reference/api.md): a process simulation,
a test script or another tool sets a station's inputs and reads its outputs. The examples use a
station `rio-1` with the example device's modules.

## Set inputs

Set channels by their ID (`slot.subslot.dir.n`, see [Channels and values](../reference/channels.md)),
in physical units, normalized, raw, or on/off:

```sh
curl -X POST http://127.0.0.1:8099/api/stations/rio-1/channels \
  -d '{"3.1.in.0": {"physical": 12}, "3.1.in.1": {"normalized": 0.5}, "1.1.in.2": {"on": true}}'
```

A request either sets every channel it names or none (400 with the reason).

## Read outputs

```sh
curl http://127.0.0.1:8099/api/stations/rio-1/channels
```

Each output channel has its value (`on` for a digital one; `raw`, `normalized`, `physical` for an
analog one) and `good`: whether the PLC marks its data valid.

## Follow every change

The event stream sends a station's whole state on every change, at most every 50 ms:

```sh
curl -N http://127.0.0.1:8099/api/events
```

## A small loop in Python

```python
import json, time, urllib.request

BASE = "http://127.0.0.1:8099/api/stations/rio-1"

def post(path, body):
    req = urllib.request.Request(BASE + path, json.dumps(body).encode(), method="POST")
    urllib.request.urlopen(req).close()

level = 4.0
while True:
    chans = {c["id"]: c for c in json.load(urllib.request.urlopen(BASE + "/channels"))}
    valve = chans["4.1.out.0"].get("normalized") or 0.0  # the PLC's output, 0..1
    level = min(20.0, max(4.0, level + (valve - 0.5)))     # a tank that fills and drains
    post("/channels", {"3.1.in.0": {"physical": level}})   # the level transmitter, in mA
    time.sleep(0.1)
