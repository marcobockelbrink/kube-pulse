#!/usr/bin/env bash
# Telefon-Screenshots für Google Play (1080 × 1920, hell, Demo-Daten, Debug-Build) je Sprache nach
# play/screenshots/{de-DE,en-US}/. Braucht einen laufenden Emulator (adb) und das Debug-APK.
#
# Aufruf aus dem Repo-Wurzelverzeichnis: bash apps/android/play/screenshots/capture.sh
# Umgebung: ADB (Standard: adb aus dem Android-SDK), APK (Standard: Debug-APK des Builds),
#           SKIP_INSTALL=1 (vorhandene App nehmen), WAIT (Sekunden je Szene, Standard 12).
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
ANDROID="$(cd "$HERE/../.." && pwd)"
ADB="${ADB:-$HOME/Library/Android/sdk/platform-tools/adb}"
APK="${APK:-$ANDROID/app/build/outputs/apk/debug/app-debug.apk}"
PKG=io.github.marcobockelbrink.kubepulse
WAIT="${WAIT:-12}"

# Nur gegen einen Emulator: das Skript verstellt Bildschirmgröße, Drehung und Nachtmodus.
[ "$("$ADB" get-state 2>/dev/null)" = device ] || { echo "FEHLER: kein Emulator per adb" >&2; exit 1; }
"$ADB" shell getprop ro.kernel.qemu | grep -q 1 || [ -n "${ANDROID_SERIAL:-}" ] \
  || { echo "FEHLER: kein Emulator (für ein echtes Gerät ANDROID_SERIAL setzen)" >&2; exit 1; }
[ "${SKIP_INSTALL:-0}" = 1 ] || "$ADB" install -r "$APK" >/dev/null

# Willkommen und Hinzufügen laufen ohne Demo: Echte Cluster auf dem Gerät dürfen nie in Store-Bilder.
# Debug-Build, daher per run-as lesbar; gibt es einen Cluster-Speicher, brechen wir ab.
if "$ADB" shell run-as "$PKG" ls no_backup/kube-puls-store.bin >/dev/null 2>&1; then
  echo "FEHLER: Auf dem Gerät sind Cluster eingerichtet (kube-puls-store.bin). Erst App-Daten löschen" >&2
  echo "        (adb shell pm clear $PKG) oder einen frischen Emulator nehmen." >&2
  exit 1
fi

# Feste Bildschirmgröße und Lage, helle Darstellung, ruhige Statusleiste (Demo-Modus von SystemUI).
OLD_ACCEL="$("$ADB" shell settings get system accelerometer_rotation | tr -d '\r')"
OLD_ROT="$("$ADB" shell settings get system user_rotation | tr -d '\r')"
OLD_DEMO="$("$ADB" shell settings get global sysui_demo_allowed | tr -d '\r')"
OLD_NIGHT="$("$ADB" shell cmd uimode night | tr -d '\r' | sed -n 's/^Night mode: //p')"
# Vorherige Überschreibungen (leer, wenn keine gesetzt war) und App-Sprache genau wiederherstellen.
OLD_SIZE="$("$ADB" shell wm size | tr -d '\r' | sed -n 's/^Override size: //p')"
OLD_DENSITY="$("$ADB" shell wm density | tr -d '\r' | sed -n 's/^Override density: //p')"
OLD_LOCALES="$("$ADB" shell cmd locale get-app-locales "$PKG" 2>/dev/null | tr -d '\r' | sed -n 's/.* are \[\(.*\)\]$/\1/p')"
cleanup() {
  "$ADB" shell am broadcast -a com.android.systemui.demo -e command exit >/dev/null || true
  "$ADB" shell cmd locale set-app-locales "$PKG" --locales "${OLD_LOCALES:-}" >/dev/null 2>&1 || true
  if [ -n "$OLD_SIZE" ]; then "$ADB" shell wm size "$OLD_SIZE" >/dev/null || true; else "$ADB" shell wm size reset >/dev/null || true; fi
  if [ -n "$OLD_DENSITY" ]; then "$ADB" shell wm density "$OLD_DENSITY" >/dev/null || true; else "$ADB" shell wm density reset >/dev/null || true; fi
  "$ADB" shell settings put system accelerometer_rotation "${OLD_ACCEL:-1}" >/dev/null || true
  "$ADB" shell settings put system user_rotation "${OLD_ROT:-0}" >/dev/null || true
  [ "$OLD_DEMO" = null ] && "$ADB" shell settings delete global sysui_demo_allowed >/dev/null 2>&1 \
    || "$ADB" shell settings put global sysui_demo_allowed "${OLD_DEMO:-0}" >/dev/null 2>&1 || true
  "$ADB" shell cmd uimode night "${OLD_NIGHT:-auto}" >/dev/null 2>&1 || true
}
trap cleanup EXIT
"$ADB" shell wm size 1080x1920
"$ADB" shell wm density 420
"$ADB" shell settings put system accelerometer_rotation 0
"$ADB" shell settings put system user_rotation 0
"$ADB" shell cmd uimode night no >/dev/null
"$ADB" shell settings put global sysui_demo_allowed 1
demo() { "$ADB" shell am broadcast -a com.android.systemui.demo -e command "$@" >/dev/null; }
demo enter
demo clock -e hhmm 0941
demo battery -e level 100 -e plugged false
demo network -e wifi show -e level 4 -e mobile hide
demo notifications -e visible false

shot() { # <ordner> <datei> <demo:true|false> [kp.screen]
  local dir="$HERE/$1" file="$2" isdemo="$3" screen="${4:-}"
  mkdir -p "$dir"
  "$ADB" shell am force-stop "$PKG"
  local args=(--ez kp.demo "$isdemo")
  [ -n "$screen" ] && args+=(--es kp.screen "$screen")
  # -W wartet auf den Start; „Error“ im Text heißt: Activity fehlt (am endet trotzdem mit 0).
  local out; out="$("$ADB" shell am start -W -n "$PKG/.MainActivity" "${args[@]}")"
  case "$out" in *Error*) echo "FEHLER: Start fehlgeschlagen für $file: $out" >&2; exit 1 ;; esac
  sleep "$WAIT"
  # Erst in eine Zwischendatei, damit ein Fehler die eingecheckte Aufnahme nicht überschreibt.
  "$ADB" exec-out screencap -p > "$dir/.$file.tmp"
  [ -s "$dir/.$file.tmp" ] || { echo "FEHLER: leere Aufnahme $file" >&2; rm -f "$dir/.$file.tmp"; exit 1; }
  mv "$dir/.$file.tmp" "$dir/$file"
  echo "$dir/$file"
}

for loc in de-DE en-US; do
  "$ADB" shell cmd locale set-app-locales "$PKG" --locales "$loc" >/dev/null
  shot "$loc" 01-willkommen.png       false
  shot "$loc" 02-uebersicht.png       true
  shot "$loc" 03-detail-staging.png   true detail:Staging
  # The demo names its first cluster in the app's language.
  production=Production; [ "$loc" = de-DE ] && production=Produktion
  shot "$loc" 04-detail-produktion.png true "detail:$production"
  shot "$loc" 05-einstellungen.png    true settings
  shot "$loc" 06-hinzufuegen.png      false add
done
"$ADB" shell am force-stop "$PKG"
