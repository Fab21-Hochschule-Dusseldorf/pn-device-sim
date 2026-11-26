# Install the app

The installers put pn-device-sim on a computer as an app: it runs in the background with an icon
in the menu bar (macOS) or the notification area (Windows), opens its page in the browser when it
starts, and keeps its rig in the user's configuration folder: every rig you apply is saved
there, so the app starts with it again.

## Windows

Run `pn-device-sim-VERSION-windows-x64-setup.exe` (or `-arm64-` on Windows on ARM). It installs
into `C:\Program Files\pn-device-sim`, adds a Start menu entry, optionally starts the app with
Windows, and allows the app through the firewall (so that a PLC reaches a station on the
computer's own address). Uninstall it in the system settings like any other app.

For a real network, Windows needs a packet capture driver that provides `wpcap.dll`. It is not
part of pn-device-sim: install it separately and observe its license. The demo network works
without it.

## macOS

Open `pn-device-sim-VERSION-macos.pkg`. It installs the app into the Applications folder and
gives the members of the group `access_bpf` access to the packet filter devices (it adds the
user who installs to the group, and restores the access after every start). Log out and in once
for the group to take effect.

To uninstall, run `sudo "/Library/Application Support/pn-device-sim/uninstall.sh"`.

!!! note "Not signed by a known developer"
    The installers are not signed with a developer certificate. Windows shows a SmartScreen
    warning (More info, Run anyway); macOS asks you to allow the installer in System Settings,
    Privacy & Security.

## The tray icon

| Menu entry | |
|---|---|
| Open pn-device-sim | shows the page in the browser |
| Manual | opens this manual |
| About pn-device-sim | its version, its license and the components' with theirs |
| Quit | stops the stations and quits |

The app's files are in the user's configuration folder, `pn-device-sim` (on Windows
`%APPDATA%\pn-device-sim`, on macOS `~/Library/Application Support/pn-device-sim`): the rig
(`rig.json`), uploaded GSDML files (`gsdml`) and the log (`pn-device-sim.log`). Started a second
time, the app shows the running one.

From a terminal, `pn-device-sim -tray` runs any build the same way.
