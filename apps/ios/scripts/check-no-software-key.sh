#!/usr/bin/env bash
# Prüft, dass der Software-Schlüssel-Anbieter nie in eine Geräte-App gelangt.
#
# Schlüssel verlassen das Gerät nie: auf dem iPhone gibt es nur Secure-Enclave-
# Schlüssel. `SimulatorSoftwareKeyProvider` steht unter
# `#if targetEnvironment(simulator)`; dieses Skript belegt das an der gebauten,
# gelinkten App in der Konfiguration, die ausgeliefert wird (Release; Debug
# legt den Code in KubePulse.debug.dylib und das Binary ist nur ein Stub):
#   1. Geräte-Build (iphoneos): kein Mach-O in KubePulse.app (Binary, dylibs,
#      Frameworks/) darf den Namen enthalten.
#      Gegenprobe: SecureEnclaveKeyProvider (gleiche Datei) MUSS darin stehen,
#      sonst wurde das Falsche durchsucht.
#   2. Gegenprobe (iphonesimulator): dieselbe Suche MUSS
#      SimulatorSoftwareKeyProvider in der Simulator-App finden, sonst wäre die
#      Suche wirkungslos (z. B. nach Umbenennung oder anderem Linken).
# Die Typen bleiben trotz Dead-Stripping im Binary, weil ihre Konformität zu
# DeviceKeyProvider in __swift5_proto steht.
#   3. Geräte-Build: Der Demo-Start (`-KPDemo`, nur `#if DEBUG` in Support/Demo.swift, genutzt vom
#      UI-Rundgang) darf nicht enthalten sein. Gesucht wird seine Markierung `Demo.startMarker`
#      (`kp.debug.demo-start-marker`), nicht `-KPDemo` selbst: Der optimierte Build legt Texte bis 15 Byte
#      nicht als Text ab, sie wären nie zu finden. Darum gilt für alle gesuchten Texte: mindestens 16 Byte
#      (der Selbsttest prüft das). Gegenprobe: `kp.overview.settings` (Kennung für die Bedienungshilfen,
#      im Release enthalten) MUSS sich finden. So reicht derselbe Release-Build.
#      Die Uhr-App (KubePulse.app/Watch) samt Zifferblatt wird mit durchsucht; ihr Vorschau-Start trägt dieselbe Markierung.
#      Mit WATCH=NO (wie im Makefile) darf dagegen kein Watch-Ordner in der App liegen. `KPWatchApp` muss dazu passen.
# Ohne Signatur (CODE_SIGNING_ALLOWED=NO), keine Geheimnisse nötig.
# Aufruf: apps/ios/scripts/check-no-software-key.sh  (oder make -C apps/ios check-no-software-key)
set -euo pipefail

NEEDLE="SimulatorSoftwareKeyProvider"
CONTROL="SecureEnclaveKeyProvider"
DEMO_NEEDLE="${DEMO_NEEDLE:-kp.debug.demo-start-marker}"
DEMO_CONTROL="kp.overview.settings"
WATCH="${WATCH:-YES}"
CONFIG="${KEY_GUARD_CONFIG:-Release}"
IOS_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
DERIVED="${IOS_DIR}/build/key-guard"

# Alte Build-Reste würden falsche Treffer (oder falsche Entwarnung) liefern.
rm -rf "${DERIVED}"

# Projekt aus project.yml erzeugen (KubePulse.xcodeproj ist git-ignoriert).
make -C "${IOS_DIR}" project WATCH="${WATCH}" >/dev/null

# Ohne `-sdk`: Das gälte für alle Ziele, auch für die eingebettete Uhr-App (watchOS). Die Destination reicht.
build() { # $1 = sdk (nur Ordnername), $2 = generische Destination
  xcodebuild build -quiet \
    -project "${IOS_DIR}/KubePulse.xcodeproj" -scheme KubePulse \
    -configuration "${CONFIG}" -destination "$2" \
    -derivedDataPath "${DERIVED}/$1" \
    -onlyUsePackageVersionsFromResolvedFile \
    CODE_SIGNING_ALLOWED=NO >/dev/null
}

# Alle Mach-O-Dateien der gebauten App (Binary, dylibs, Frameworks/, Erweiterungen).
machos() { # $1 = sdk
  local app="${DERIVED}/$1/Build/Products/${CONFIG}-$1/KubePulse.app"
  [ -d "${app}" ] || { echo "FEHLER: App fehlt: ${app}" >&2; exit 2; }
  local f kind found=0
  while IFS= read -r -d '' f; do
    kind="$(file -b "${f}")"
    if [[ "${kind}" == *Mach-O* ]]; then
      printf '%s\n' "${f}"
      found=1
    fi
  done < <(find "${app}" -type f -print0)
  [ "${found}" = 1 ] || { echo "FEHLER: kein Mach-O in ${app}" >&2; exit 2; }
}

# Enthält Datei $1 den Text $2 (Bytes oder Symboltabelle)? `-e`, damit ein Text mit führendem
# Bindestrich (`-KPDemo`) nicht als grep-Option gelesen wird und die Suche still ins Leere läuft. Kein `… | grep -q`:
# Es beendet sich beim Treffer, der Befehl davor stirbt an SIGPIPE, und mit pipefail gälte der Treffer als keiner.
contains() { # $1 = Datei, $2 = Text
  grep -q -a -F -e "$2" "$1" && return 0
  local symbols
  symbols="$(nm -a "$1" 2>/dev/null || true)"
  [[ "${symbols}" == *"$2"* ]]
}

# Selbsttest der Suche: Jeder gesuchte Text ist mindestens 16 Byte lang und wird in einer Datei, die ihn
# enthält, auch gefunden.
selftest() {
  local t needle
  t="$(mktemp)"
  for needle in "${NEEDLE}" "${CONTROL}" "${DEMO_NEEDLE}" "${DEMO_CONTROL}"; do
    [ "${#needle}" -ge 16 ] || { rm -f "${t}"; echo "::error::${needle} ist kürzer als 16 Byte: steht im optimierten Build nicht als Text, die Suche wäre wirkungslos" >&2; exit 2; }
    printf 'x%sx' "${needle}" > "${t}"
    contains "${t}" "${needle}" || { rm -f "${t}"; echo "::error::Suche findet ${needle} nicht einmal in einer Testdatei" >&2; exit 2; }
  done
  rm -f "${t}"
}
selftest

# Gibt die Mach-O-Dateien der App aus, die $2 enthalten (Bytes oder Symboltabelle).
search() { # $1 = sdk, $2 = Name
  local f
  machos "$1" | while IFS= read -r f; do
    if contains "${f}" "$2"; then
      printf '%s\n' "${f#"${DERIVED}/"}"
    fi
  done
}

echo "== Geräte-Build (iphoneos, ${CONFIG})"
build iphoneos "generic/platform=iOS"
echo "Mach-O-Dateien:"; machos iphoneos | sed "s|${DERIVED}/|  |"
found="$(search iphoneos "${NEEDLE}")"
if [ -n "${found}" ]; then
  echo "::error::${NEEDLE} im Geräte-Build gefunden:" >&2
  echo "${found}" >&2
  exit 1
fi
if [ -z "$(search iphoneos "${CONTROL}")" ]; then
  echo "::error::${CONTROL} nicht in der Geräte-App gefunden - falsche Dateien durchsucht?" >&2
  exit 1
fi
echo "ok: ${NEEDLE} fehlt in der Geräte-App, ${CONTROL} ist darin"
# Danach richtet sich die App zur Laufzeit (`WatchLink.hasWatchApp`): YES nur, wenn sie mit Uhr-App gebaut ist.
flag="$(plutil -extract KPWatchApp raw "${DERIVED}/iphoneos/Build/Products/${CONFIG}-iphoneos/KubePulse.app/Info.plist" 2>/dev/null || true)"
if { [ "${WATCH}" = NO ] && [ "${flag}" = YES ]; } || { [ "${WATCH}" != NO ] && [ "${flag}" != YES ]; }; then
  echo "::error::KPWatchApp ist '${flag}', passt nicht zu WATCH=${WATCH}" >&2
  exit 1
fi
echo "ok: KPWatchApp='${flag}' bei WATCH=${WATCH}"
if [ "${WATCH}" = NO ]; then
  if [ -e "${DERIVED}/iphoneos/Build/Products/${CONFIG}-iphoneos/KubePulse.app/Watch" ]; then
    echo "::error::WATCH=NO, aber die Geräte-App enthält einen Watch-Ordner" >&2
    exit 1
  fi
  echo "ok: Geräte-App ohne Watch-Ordner (WATCH=NO)"
else
  files="$(machos iphoneos)"
  for part in KubePulseWatch PlugIns/WatchWidgets.appex/WatchWidgets; do
    if [[ $'\n'"${files}"$'\n' != *"/KubePulse.app/Watch/KubePulseWatch.app/${part}"$'\n'* ]]; then
      echo "::error::Teil der Uhr-App fehlt in der Geräte-App (${part}) - er wurde nicht mit durchsucht" >&2
      exit 1
    fi
  done
  echo "ok: Uhr-App und Zifferblatt liegen in der Geräte-App"
fi
found="$(search iphoneos "${DEMO_NEEDLE}")"
if [ -n "${found}" ]; then
  echo "::error::${DEMO_NEEDLE} im Geräte-Build gefunden:" >&2
  echo "${found}" >&2
  exit 1
fi
if [ -z "$(search iphoneos "${DEMO_CONTROL}")" ]; then
  echo "::error::${DEMO_CONTROL} nicht in der Geräte-App gefunden - Textsuche wirkungslos?" >&2
  exit 1
fi
echo "ok: ${DEMO_NEEDLE} fehlt in der Geräte-App, ${DEMO_CONTROL} ist darin"

echo "== Gegenprobe (iphonesimulator, ${CONFIG})"
build iphonesimulator "generic/platform=iOS Simulator"
found="$(search iphonesimulator "${NEEDLE}")"
if [ -z "${found}" ]; then
  echo "::error::Gegenprobe gescheitert: ${NEEDLE} nicht in der Simulator-App gefunden - Suche wirkungslos" >&2
  exit 1
fi
echo "ok: Gegenprobe findet ${NEEDLE} in der Simulator-App:"
echo "${found}" | sed 's|^|  |'
