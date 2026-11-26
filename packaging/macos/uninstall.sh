#!/bin/sh
# Removes pn-device-sim: the app and its launch daemon. The group access_bpf and its members stay
# (other programs may use them); the rig and log in ~/Library/Application Support/pn-device-sim
# stay too. Run with sudo.
launchctl bootout system/io.github.fab21-hochschule-dusseldorf.pn-device-sim.bpf 2>/dev/null
rm -f "/Library/LaunchDaemons/io.github.fab21-hochschule-dusseldorf.pn-device-sim.bpf.plist"
rm -rf "/Applications/pn-device-sim.app" "/Library/Application Support/pn-device-sim"
pkgutil --forget io.github.fab21-hochschule-dusseldorf.pn-device-sim >/dev/null 2>&1
echo "pn-device-sim removed"
