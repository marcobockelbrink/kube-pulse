# Google Play: Store-Eintrag und Prüfung

Quelle der Wahrheit für den Play-Store-Eintrag von Kube Pulse (`io.github.marcobockelbrink.kubepulse`).
Hochgeladen wird per Play Developer API, nie automatisch aus CI; Zugänge liegen außerhalb des Repos.

| Pfad | Inhalt | Play Console |
| --- | --- | --- |
| `de-DE/`, `en-US/` | `title.txt` (≤ 30 Zeichen), `short_description.txt` (≤ 80), `full_description.txt` (≤ 4000) | Store-Eintrag |
| `graphics/icon-512.png` | App-Symbol 512 × 512 | Store-Eintrag → Grafiken |
| `graphics/feature-1024x500.png` | Vorstellungsgrafik 1024 × 500 | Store-Eintrag → Grafiken |
| `screenshots/de-DE/`, `screenshots/en-US/` | Telefon-Screenshots 1080 × 1920 je Sprache, Demo-Modus, hell; aufnehmen mit `screenshots/capture.sh` (laufender Emulator, Debug-APK; Start-Extras `kp.demo`/`kp.screen`); `07-widgets.png` baut `apps/ios/AppStore/screenshots/widgets.sh` | Store-Eintrag → Telefon |
| `screenshots/wear/de-DE/`, `screenshots/wear/en-US/` | Bilder der Uhr-App (Wear OS) je Sprache: 454 × 454, quadratisch, ohne Rahmen, ohne Transparenz; siehe [Bilder der Uhr](#bilder-der-uhr-wear-os) | Store-Eintrag → Wear OS |
| `data_safety.md` | Antworten „Datensicherheit“ (passend zur Datenschutzseite), mit Abschnitt zur Uhr-App | Richtlinien → Datensicherheit |
| `review_notes.txt` | Hinweise für Googles Prüfung: Demo-Modus („Demo ansehen“), Uhr-App und Zifferblatt, Berechtigungen | App-Zugriff → Anleitung |

- Datenschutz-URL: `https://kube-pulse.app/datenschutz/` (en: `/en/privacy/`).
- App-Zugriff: „Alle oder einige Funktionen sind eingeschränkt“ – Prüfer haben keinen Cluster;
  die Demo braucht kein Konto, Anleitung siehe `review_notes.txt`.
- Screenshots kommen aus dem Demo-Modus im Emulator (keine echten Clusterdaten).
- Texte hier ändern und dann hochladen, nicht umgekehrt.
- Die Uhr-App (Wear OS) ist im geschlossenen Test, noch nicht öffentlich. Die lange Beschreibung nennt sie trotzdem schon, weil Google einen Wear-Track sonst
  ablehnt; zu sehen ist der Eintrag nur für Tester, solange die App nicht in Produktion ist. Website und Werbetexte nennen Wear OS erst nach
  dem Test an einer echten Uhr.

## Bilder der Uhr (Wear OS)

Drei Bilder je Sprache: `01-cluster.png` (Liste), `02-staging.png` (Seite eines Clusters mit Fehlern), `03-zifferblatt.png` (Zifferblatt mit
unserem Element). Sie zeigen die echte Uhr-App im Emulator mit erfundenen Daten: die Namen der Demo (`core/demo/DemoScenario.kt`:
Produktion rot, Staging gelb, docker-lab grün) und Fehlertexte im Wortlaut der Handy-App, von Hand nachgebildet.

Dem Emulator fehlt ein gekoppeltes Handy, deshalb kommen die Pakete über einen Wegwerf-Empfänger, der nie eingecheckt wird:

1. Emulator starten, ohne etwas zu speichern (AVD mit Wear OS 6, 454 × 454, nicht rund):
   `emulator -avd <AVD> -read-only -no-window -no-snapshot-save -port <freier Port>`
2. Nur im Arbeitsverzeichnis `apps/android/wear/src/debug/` anlegen: ein `AndroidManifest.xml` mit einem `BroadcastReceiver` und die Klasse
   dazu. Der Empfänger liest `files/shot.json` und ruft damit das echte `deliver(listOf(json), app.model, app.face, app.faceLoader::refresh)` aus `PhoneLink.kt` auf,
   genau wie sonst `PhoneListener`. Dann `./gradlew :wear:assembleDebug` und das Debug-APK installieren.
3. Sprache und Zeitformat: `adb shell cmd locale set-app-locales io.github.marcobockelbrink.kubepulse --locales de-DE` (bzw. `en-US`) und
   `adb shell settings put system time_12_24 24` (bzw. `12`). Die Sprache der Uhr selbst lässt sich ohne Handy nicht ändern.
4. Paket bauen (`WatchPayload`, Version 1: `epoch`, `seq`, `demo`, `clusters` mit `id`, `name`, `light`, `at`, `faults`, `moreFaults`,
   `faultsAt`; ohne `relay`), nach `/data/local/tmp` schieben, mit `run-as` nach `files/shot.json` kopieren und den Empfänger per
   `adb shell am broadcast` auslösen.
5. Liste und Cluster-Seite mit `demo: true` aufnehmen (Schild „Demo“): App starten, Paket schicken, `adb exec-out screencap -p`, dann auf
   „Staging“ tippen (`adb shell input tap`).
6. Zifferblatt: Das Zifferblatt zeigt nie Beispiele der Demo. Deshalb dasselbe Paket mit `demo: false` schicken (erfundene Namen, kein
   Relay). Vorher das vorinstallierte Zifferblatt „Utility“ wählen, den mittleren Platz auf „Kube Pulse“ und den Platz für das Datum auf
   „Empty“ stellen (sonst steht dort englischer Text). Das Zifferblatt zeichnet unser Symbol einfarbig in seiner eigenen Farbe.
7. `adb emu kill`, `apps/android/wear/src/debug/` löschen, `git status` prüfen. Die Aufnahmen haben einen Alphakanal: vor dem Einchecken
   nach RGB wandeln (Google nimmt keine Transparenz).

Prüfen und hochladen (Skripte außerhalb des Repos): `play_wear_listing.py <repo> check` vergleicht Bilder und lange Beschreibung mit dem
Eintrag und ändert nichts, `upload` ersetzt nur die Wear-Bilder und die lange Beschreibung. Das Bundle der Uhr lädt
`playup_wear.py <aab> <code> <name> <wear:track>` in genau einen Wear-Track.

## English

Source of truth for the Play Store listing: titles and descriptions per language, icon,
feature graphic, phone screenshots (demo mode, light), watch screenshots (`screenshots/wear/`), the Data safety answers
(`data_safety.md`, must match the privacy page, with a section on the watch app) and the reviewer notes explaining the demo
mode, the watch app and the watch face complication (`review_notes.txt`). Upload via the Play Developer API by hand; credentials stay outside
the repository.

The watch app (Wear OS) is in closed testing, not public yet. The long description already names it because Google rejects a Wear track otherwise; the
listing is visible to testers only while the app is not in production. Website and advertising texts will name Wear OS only after the
test on a real watch.

### Watch pictures (Wear OS)

Three pictures per language: `01-cluster.png` (list), `02-staging.png` (a cluster's page with faults), `03-zifferblatt.png` (watch face
with our complication); 454 × 454, square, no frame, no transparency. They show the real watch app in the emulator with made-up data: the
demo names (`core/demo/DemoScenario.kt`: Produktion red, Staging yellow, docker-lab green) and fault texts in the phone app's wording,
rebuilt by hand.

The emulator has no paired phone, so the packets come through a throwaway receiver that is never committed:

1. Start the emulator without saving anything (AVD with Wear OS 6, 454 × 454, not round):
   `emulator -avd <AVD> -read-only -no-window -no-snapshot-save -port <free port>`
2. In the working tree only, create `apps/android/wear/src/debug/`: an `AndroidManifest.xml` with a `BroadcastReceiver` and its class. The
   receiver reads `files/shot.json` and calls the real `deliver(listOf(json), app.model, app.face, app.faceLoader::refresh)` from `PhoneLink.kt` with it, exactly as
   `PhoneListener` does. Then `./gradlew :wear:assembleDebug` and install the debug APK.
3. Language and time format: `adb shell cmd locale set-app-locales io.github.marcobockelbrink.kubepulse --locales de-DE` (or `en-US`) and
   `adb shell settings put system time_12_24 24` (or `12`). The language of the watch itself cannot be changed without a phone.
4. Build a packet (`WatchPayload`, version 1: `epoch`, `seq`, `demo`, `clusters` with `id`, `name`, `light`, `at`, `faults`, `moreFaults`,
   `faultsAt`; no `relay`), push it to `/data/local/tmp`, copy it to `files/shot.json` with `run-as` and trigger the receiver with
   `adb shell am broadcast`.
5. Capture list and cluster page with `demo: true` (badge "Demo"): start the app, send the packet, `adb exec-out screencap -p`, then tap
   "Staging" (`adb shell input tap`).
6. Watch face: it never shows demo examples. So send the same packet with `demo: false` (made-up names, no relay). Before that, choose the
   preinstalled watch face "Utility", set the middle slot to "Kube Pulse" and the date slot to "Empty" (otherwise it shows English text).
   The watch face draws our symbol in one colour, its own.
7. `adb emu kill`, delete `apps/android/wear/src/debug/`, check `git status`. The captures have an alpha channel: convert them to RGB
   before committing (Google accepts no transparency).

Check and upload (scripts outside the repository): `play_wear_listing.py <repo> check` compares pictures and long description with the
listing and changes nothing, `upload` replaces only the Wear pictures and the long description. The watch bundle is uploaded by
`playup_wear.py <aab> <code> <name> <wear:track>` into exactly one Wear track.
