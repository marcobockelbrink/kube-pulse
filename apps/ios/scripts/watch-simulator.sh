#!/usr/bin/env bash
# Gibt die Kennung des Uhren-Simulators mit diesem Namen aus und legt ihn an, falls es ihn noch nicht gibt
# (in der neuesten installierten watchOS-Laufzeit). Vorhandene Simulatoren bleiben unberührt.
# Aufruf: apps/ios/scripts/watch-simulator.sh <Name> <Gerätetyp>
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
    sys.exit("FEHLER: keine watchOS-Laufzeit installiert (xcodebuild -downloadPlatform watchOS)")
print("runtime", max(rt, key=lambda r: [int(n) for n in r["version"].split(".")])["identifier"])
' "${name}")"
case "${found}" in
  "id "*) echo "${found#id }" ;;
  *) xcrun simctl create "${name}" "${type}" "${found#runtime }" ;;
esac
