# Run on a network interface

A station on a real network sends and receives raw Ethernet frames. Give the tool that right,
then choose the interface.

## Give the tool access to raw Ethernet

=== "Linux"

    Grant the binary the capabilities once (again after each build):

    ```sh
    sudo setcap cap_net_raw,cap_net_admin+ep ./pn-device-sim
    ```

    Or run it as root.

=== "macOS"

    The tool reads and writes frames through the Berkeley Packet Filter devices `/dev/bpf*`. Give
    your user read and write access to them, for example through a group that owns them:

    ```sh
    sudo chgrp access_bpf /dev/bpf* && sudo chmod g+rw /dev/bpf*
    ```

    (with your user in the group `access_bpf`; macOS resets the devices at a restart). Or run the
    tool as root.

=== "Windows"

    Install a packet capture driver that provides `wpcap.dll`. It is not part of
    pn-device-sim: observe its license, which may limit the number of computers you install it
    on. Many PLC runtimes for Windows need the same driver.

Check that the tool sees the interfaces and which backend it uses:

```sh
./pn-device-sim ifaces
```

## Choose the interface

- In the page: **Configure**, **Interface**, then **Apply**.
- In the rig file: `"interface": "eth1"` (see [Rig file](../reference/rig.md)).

Give a station an address of its own (`dcp` or an address) when the PLC runs on the same
computer (see below). With a PLC on another computer, a station may also go without one and use
the interface's IP address; give the PLC that address for the device. To give the station an address of its own, or to run several stations,
see [Run several stations on one interface](several-stations.md).

## Next to a soft PLC on the same computer (the intended setup)

A PLC runtime on the same computer reaches a station through the computer's own network stack.
Give the station an address of its own (`dcp` or an address, see
[Run several stations on one interface](several-stations.md)): the computer's own address is the
PLC's. pn-device-sim fills in the checksums that the computer leaves to its network card for
such frames, so no adapter setting needs changing.

!!! note "Windows: a virtual adapter, not the network card"
    On Windows a network card does not hand the stations' answers back to its own computer:
    they leave on the cable, and a switch never sends a frame back out of the port it came in
    on. The PLC finds a station (DCP), but cannot read from it or connect to it (CODESYS shows
    `RPC Aborted` for the station). Use a virtual adapter that hands such frames back to the
    computer, for example VirtualBox's **Host-Only Ethernet Adapter** (it comes with VirtualBox;
    no virtual machine needs to run): put the PLC's PROFINET interface and pn-device-sim on that
    adapter, and the station's address in its subnet (by default `192.168.56.x`). In a virtual
    machine under Parallels, its network card does this already.

If the interface goes away under the stations (an adapter reset, a driver restart, the computer
waking up), the page says so, and the stations start again as soon as the interface is back.

!!! warning "Who can reach the page controls the stations"
    The page and the API listen on `127.0.0.1:8099`. Listen on another address with `-ui` only
    in a network you trust.
