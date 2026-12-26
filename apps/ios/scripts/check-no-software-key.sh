#!/usr/bin/env bash
# Checks that the software key provider never ends up in a device app.
#
# Keys never leave the device: on the iPhone there are only Secure Enclave
# keys. `SimulatorSoftwareKeyProvider` is under
# `#if targetEnvironment(simulator)`; this script proves that on the built,
# linked app in the configuration that is shipped (release; debug
# puts the code into KubePulse.debug.dylib and the binary is only a stub):
#   1. Device build (iphoneos): no Mach-O in KubePulse.app (binary, dylibs,
#      Frameworks/) may contain the name.
#      Control check: SecureEnclaveKeyProvider (same file) MUST be in there,
#      otherwise the wrong thing was searched.
#   2. Control check (iphonesimulator): the same search MUST find
#      SimulatorSoftwareKeyProvider in the simulator app, otherwise the
#      search would be ineffective (e.g. after a rename or different linking).
# The types stay in the binary despite dead stripping, because their conformance to
# DeviceKeyProvider is recorded in __swift5_proto.
#   3. Device build: the demo start (`-KPDemo`, only `#if DEBUG` in Support/Demo.swift, used by the
#      UI tour) must not be included. The search looks for its marker `Demo.startMarker`
#      (`kp.debug.demo-start-marker`), not for `-KPDemo` itself: the optimized build does not store texts of up
#      to 15 bytes as text, so they could never be found. So for all texts searched for: at least 16 bytes
#      (the self-test checks this). Control check: `kp.overview.settings` (accessibility identifier,
#      included in release) MUST be found. This way the same release build is enough.
#      The watch app (KubePulse.app/Watch) including the watch face is searched as well; its preview start has the same marker.
#      With WATCH=NO (as in the Makefile), however, there must be no Watch directory in the app. `KPWatchApp` must match.
# Without signature (CODE_SIGNING_ALLOWED=NO), no secrets needed.
# Usage: apps/ios/scripts/check-no-software-key.sh  (or make -C apps/ios check-no-software-key)
set -euo pipefail

NEEDLE="SimulatorSoftwareKeyProvider"
CONTROL="SecureEnclaveKeyProvider"
DEMO_NEEDLE="${DEMO_NEEDLE:-kp.debug.demo-start-marker}"
DEMO_CONTROL="kp.overview.settings"
WATCH="${WATCH:-YES}"
CONFIG="${KEY_GUARD_CONFIG:-Release}"
IOS_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DERIVED="${IOS_DIR}/build/key-guard"

# Old build leftovers would produce false matches (or a false all-clear).
rm -rf "${DERIVED}"

# Generate the project from project.yml (KubePulse.xcodeproj is git-ignored).
make -C "${IOS_DIR}" project WATCH="${WATCH}" >/dev/null

# Without `-sdk`: it would apply to all targets, including the embedded watch app (watchOS). The destination is enough.
build() { # $1 = sdk (directory name only), $2 = generic destination
  xcodebuild build -quiet \
    -project "${IOS_DIR}/KubePulse.xcodeproj" -scheme KubePulse \
    -configuration "${CONFIG}" -destination "$2" \
    -derivedDataPath "${DERIVED}/$1" \
    -onlyUsePackageVersionsFromResolvedFile \
    CODE_SIGNING_ALLOWED=NO >/dev/null
}

# All Mach-O files of the built app (binary, dylibs, Frameworks/, extensions).
machos() { # $1 = sdk
  local app="${DERIVED}/$1/Build/Products/${CONFIG}-$1/KubePulse.app"
  [ -d "${app}" ] || { echo "ERROR: app is missing: ${app}" >&2; exit 2; }
  local f kind found=0
  while IFS= read -r -d '' f; do
    kind="$(file -b "${f}")"
    if [[ "${kind}" == *Mach-O* ]]; then
      printf '%s\n' "${f}"
      found=1
    fi
  done < <(find "${app}" -type f -print0)
  [ "${found}" = 1 ] || { echo "ERROR: no Mach-O in ${app}" >&2; exit 2; }
}

# Does file $1 contain the text $2 (bytes or symbol table)? `-e`, so that a text with a leading
# hyphen (`-KPDemo`) is not read as a grep option and the search does not silently miss. No `… | grep -q`:
# it exits on the first match, the command before it dies of SIGPIPE, and with pipefail the match would count as none.
contains() { # $1 = file, $2 = text
  grep -q -a -F -e "$2" "$1" && return 0
  local symbols
  symbols="$(nm -a "$1" 2>/dev/null || true)"
  [[ "${symbols}" == *"$2"* ]]
}

# Self-test of the search: every text searched for is at least 16 bytes long and is also found in a file that
# contains it.
selftest() {
  local t needle
  t="$(mktemp)"
  for needle in "${NEEDLE}" "${CONTROL}" "${DEMO_NEEDLE}" "${DEMO_CONTROL}"; do
    [ "${#needle}" -ge 16 ] || { rm -f "${t}"; echo "::error::${needle} is shorter than 16 bytes: not stored as text in the optimized build, the search would be ineffective" >&2; exit 2; }
    printf 'x%sx' "${needle}" > "${t}"
    contains "${t}" "${needle}" || { rm -f "${t}"; echo "::error::search does not even find ${needle} in a test file" >&2; exit 2; }
  done
  rm -f "${t}"
}
selftest

# Prints the Mach-O files of the app that contain $2 (bytes or symbol table).
search() { # $1 = sdk, $2 = name
  local f
  machos "$1" | while IFS= read -r f; do
    if contains "${f}" "$2"; then
      printf '%s\n' "${f#"${DERIVED}/"}"
    fi
  done
}

echo "== Device build (iphoneos, ${CONFIG})"
build iphoneos "generic/platform=iOS"
echo "Mach-O files:"; machos iphoneos | sed "s|${DERIVED}/|  |"
found="$(search iphoneos "${NEEDLE}")"
if [ -n "${found}" ]; then
  echo "::error::${NEEDLE} found in the device build:" >&2
  echo "${found}" >&2
  exit 1
fi
if [ -z "$(search iphoneos "${CONTROL}")" ]; then
  echo "::error::${CONTROL} not found in the device app - wrong files searched?" >&2
  exit 1
fi
echo "ok: ${NEEDLE} is missing from the device app, ${CONTROL} is in it"
# The app relies on this at runtime (`WatchLink.hasWatchApp`): YES only if it is built with the watch app.
flag="$(plutil -extract KPWatchApp raw "${DERIVED}/iphoneos/Build/Products/${CONFIG}-iphoneos/KubePulse.app/Info.plist" 2>/dev/null || true)"
if { [ "${WATCH}" = NO ] && [ "${flag}" = YES ]; } || { [ "${WATCH}" != NO ] && [ "${flag}" != YES ]; }; then
  echo "::error::KPWatchApp is '${flag}', does not match WATCH=${WATCH}" >&2
  exit 1
fi
echo "ok: KPWatchApp='${flag}' with WATCH=${WATCH}"
if [ "${WATCH}" = NO ]; then
  if [ -e "${DERIVED}/iphoneos/Build/Products/${CONFIG}-iphoneos/KubePulse.app/Watch" ]; then
    echo "::error::WATCH=NO, but the device app contains a Watch directory" >&2
    exit 1
  fi
  echo "ok: device app without Watch directory (WATCH=NO)"
else
  files="$(machos iphoneos)"
  for part in KubePulseWatch PlugIns/WatchWidgets.appex/WatchWidgets; do
    if [[ $'\n'"${files}"$'\n' != *"/KubePulse.app/Watch/KubePulseWatch.app/${part}"$'\n'* ]]; then
      echo "::error::part of the watch app is missing from the device app (${part}) - it was not searched" >&2
      exit 1
    fi
  done
  echo "ok: watch app and watch face are in the device app"
fi
found="$(search iphoneos "${DEMO_NEEDLE}")"
if [ -n "${found}" ]; then
  echo "::error::${DEMO_NEEDLE} found in the device build:" >&2
  echo "${found}" >&2
  exit 1
fi
if [ -z "$(search iphoneos "${DEMO_CONTROL}")" ]; then
  echo "::error::${DEMO_CONTROL} not found in the device app - text search ineffective?" >&2
  exit 1
fi
echo "ok: ${DEMO_NEEDLE} is missing from the device app, ${DEMO_CONTROL} is in it"

echo "== Control check (iphonesimulator, ${CONFIG})"
build iphonesimulator "generic/platform=iOS Simulator"
found="$(search iphonesimulator "${NEEDLE}")"
if [ -z "${found}" ]; then
  echo "::error::control check failed: ${NEEDLE} not found in the simulator app - search ineffective" >&2
  exit 1
fi
echo "ok: control check finds ${NEEDLE} in the simulator app:"
echo "${found}" | sed 's|^|  |'
