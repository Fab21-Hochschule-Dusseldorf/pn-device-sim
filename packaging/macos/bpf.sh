#!/bin/sh
# Gives the group access_bpf read and write access to the packet filter devices, so that its
# members can run simulated stations on a real network. The installer runs it, and a launch
# daemon at every start (macOS makes the devices anew).
/usr/bin/chgrp access_bpf /dev/bpf*
/bin/chmod g+rw /dev/bpf*
