#!/usr/bin/env bash
# Prüft, dass der Software-Schlüssel-Anbieter nie in einen Geräte-Build gelangt.
#
# Schlüssel verlassen das Gerät nie: auf dem iPhone gibt es nur Secure-Enclave-
# Schlüssel. `SimulatorSoftwareKeyProvider` steht unter
# `#if targetEnvironment(simulator)`; dieses Skript belegt das am gebauten Code:
#   1. Geräte-Build (iphoneos): App-Binary und KubePulseKit-Objekte dürfen das
#      Symbol/den Namen NICHT enthalten.
#   2. Gegenprobe (iphonesimulator): dieselbe Suche MUSS ihn finden, sonst
#      könnte die Suche gar nichts erkennen (z. B. nach einer Umbenennung).
# Ohne Signatur (CODE_SIGNING_ALLOWED=NO), keine Geheimnisse nötig.
# Aufruf: apps/ios/scripts/check-no-software-key.sh  (oder make -C apps/ios check-no-software-key)
set -euo pipefail

NEEDLE="SimulatorSoftwareKeyProvider"
IOS_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DERIVED="${IOS_DIR}/build/key-guard"

# Projekt aus project.yml erzeugen (KubePulse.xcodeproj ist git-ignoriert).
make -C "${IOS_DIR}" project >/dev/null

build() { # $1 = sdk, $2 = generische Destination
  xcodebuild build -quiet \
    -project "${IOS_DIR}/KubePulse.xcodeproj" -scheme KubePulse \
    -configuration Debug -sdk "$1" -destination "$2" \
    -derivedDataPath "${DERIVED}/$1" \
    -onlyUsePackageVersionsFromResolvedFile \
    CODE_SIGNING_ALLOWED=NO >/dev/null
}

# Gibt die Dateien aus, die den Namen enthalten (App-Binary + alle Objekte).
search() { # $1 = sdk
  local platform products inter app
  platform="Debug-$1"
  products="${DERIVED}/$1/Build/Products/${platform}"
  inter="${DERIVED}/$1/Build/Intermediates.noindex"
  app="${products}/KubePulse.app/KubePulse"
  [ -f "${app}" ] || { echo "FEHLER: App-Binary fehlt: ${app}" >&2; exit 2; }
  local objs
  objs="$(find "${inter}" -path '*KubePulseKit*' -name '*.o' | wc -l | tr -d ' ')"
  [ "${objs}" -gt 0 ] || { echo "FEHLER: keine KubePulseKit-Objekte unter ${inter}" >&2; exit 2; }
  {
    grep -l -a -F "${NEEDLE}" "${app}" || true
    find "${inter}" -path '*KubePulseKit*' -name '*.o' -exec grep -l -a -F "${NEEDLE}" {} + || true
    nm -a "${app}" 2>/dev/null | grep -F "${NEEDLE}" >/dev/null && echo "${app} (nm)" || true
  } | sort -u
}

echo "== Geräte-Build (iphoneos)"
build iphoneos "generic/platform=iOS"
found="$(search iphoneos)"
if [ -n "${found}" ]; then
  echo "::error::${NEEDLE} im Geräte-Build gefunden:" >&2
  echo "${found}" >&2
  exit 1
fi
# Gegenprobe im Geräte-Build: die Nachbar-Struktur aus derselben Datei ist da,
# also wurden die richtigen Objekte durchsucht.
if ! NEEDLE="SecureEnclaveKeyProvider" search iphoneos | grep -q .; then
  echo "::error::SecureEnclaveKeyProvider im Geräte-Build nicht gefunden - falsche Objekte durchsucht?" >&2
  exit 1
fi
echo "ok: ${NEEDLE} fehlt im Geräte-Build (SecureEnclaveKeyProvider vorhanden)"

echo "== Gegenprobe (iphonesimulator)"
build iphonesimulator "generic/platform=iOS Simulator"
found="$(search iphonesimulator)"
if [ -z "${found}" ]; then
  echo "::error::Gegenprobe gescheitert: ${NEEDLE} im Simulator-Build nicht gefunden - Suche wirkungslos" >&2
  exit 1
fi
echo "ok: Gegenprobe findet ${NEEDLE} im Simulator-Build:"
echo "${found}" | sed "s|${DERIVED}/||"
