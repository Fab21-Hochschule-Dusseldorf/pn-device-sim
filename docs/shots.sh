#!/bin/sh
# Takes the manual's screenshots of the made-up example device on the demo network (needs Go and
# Chrome), into docs/img. Run from the repository's root.
set -eu
chrome=${CHROME:-"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome"}
dir=/tmp/pn-device-sim-example # (shown in the page: a plain name)
rm -rf "$dir" && mkdir -p "$dir"
if curl -s -o /dev/null http://127.0.0.1:8097/; then echo "port 8097 is in use: stop what runs there" >&2; exit 1; fi
PNSIM_EXAMPLE_DIR=$dir go test -count=1 -run TestExampleDevice . >/dev/null
go build -o "$dir/pn-device-sim" .
"$dir/pn-device-sim" -ui 127.0.0.1:8097 "$dir/rig.json" >/dev/null 2>&1 &
pid=$!
trap 'kill $pid; rm -rf "$dir"' EXIT
sleep 4
shot() { "$chrome" --headless=new --disable-gpu --hide-scrollbars --timeout=4000 --window-size="$2" --screenshot="$PWD/docs/img/$1.png" "http://127.0.0.1:8097/$3" 2>/dev/null; }
shot stations 1100,640 ""
shot configure 1100,760 "#configure"
shot parameters 1100,940 "#params=rio-1/3"
