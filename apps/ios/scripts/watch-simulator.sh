#!/usr/bin/env bash
# Prints the ID of the watch simulator with this name and creates it if it does not exist yet
# (in the latest installed watchOS runtime). Existing simulators are left alone.
# Usage: apps/ios/scripts/watch-simulator.sh <name> <device type>
set -euo pipefail

name="$1"
type="$2"
found="$(xcrun simctl list -j | python3 -I -c '
import json, sys
d = json.load(sys.stdin)
old = [x["udid"] for r, l in d["devices"].items() if ".watchOS-" in r for x in l if x["name"] == sys.argv[1] and x.get("isAvailable")]
if old:
    print("id", old[0]); sys.exit()
rt = [r for r in d["runtimes"] if r["identifier"].split(".")[-1].startswith("watchOS-") and r.get("isAvailable")]
if not rt:
    sys.exit("ERROR: no watchOS runtime installed (xcodebuild -downloadPlatform watchOS)")
print("runtime", max(rt, key=lambda r: [int(n) for n in r["version"].split(".")])["identifier"])
' "${name}")"
case "${found}" in
  "id "*) echo "${found#id }" ;;
  *) xcrun simctl create "${name}" "${type}" "${found#runtime }" ;;
esac
