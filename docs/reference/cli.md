# Command line

```text
pn-device-sim [-ui ADDR] [-gsdml DIR] [RIG.json]
pn-device-sim -version
pn-device-sim daps FILE
pn-device-sim catalog FILE [DAP] [FILTER]
pn-device-sim ifaces
```

## Build

```sh
go build .
```

For another system, set its operating system and architecture, for example Windows on x64 or on
ARM:

```sh
GOOS=windows GOARCH=amd64 go build .
GOOS=windows GOARCH=arm64 go build .
```

The manual is part of the binary; the page links to it under **Manual**.

## Run a rig

| | |
|---|---|
| `RIG.json` | the rig to run (see [Rig file](rig.md)); without it, the tool starts with no station and the page configures one |
| `-ui ADDR` | the address of the page and the API; default `127.0.0.1:8099`. Whoever reaches it controls the stations |
| `-tray` | run with an icon in the menu bar or notification area instead of a terminal; without `RIG.json` the rig is `rig.json` in the user's configuration folder, and the log goes to `pn-device-sim.log` there. The installed app runs this way |
| `-version` | say the version, the license and the components with their versions and licenses, and quit. The page says the same under **About**, top right, and so does the tray's **About pn-device-sim** |
| `-gsdml DIR` | the folder uploaded GSDML files go to; default the `gsdml` folder next to the rig file (it follows the rig when it is saved elsewhere), or one in the user's configuration folder |

## Look into a GSDML file

| | |
|---|---|
| `daps FILE` | the file's head modules: ID, name and slots |
| `catalog FILE [DAP] [FILTER]` | a head module's modules (the first head module without `DAP`): name, the slots each may take, the I/O data; `FILTER` keeps the modules whose name contains it |
| `ifaces` | the network interfaces and the raw Ethernet backend |

## Output

The tool writes a line of JSON to standard output for each event (see [Events](events.md)), and
its log to standard error.
