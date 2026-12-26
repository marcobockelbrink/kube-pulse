# Google Play: Store-Eintrag und Prüfung

[English](README.md) · **Deutsch**

Quelle der Wahrheit für den Play-Store-Eintrag von Kube Pulse (`io.github.marcobockelbrink.kubepulse`).
Hochgeladen wird per Play Developer API, nie automatisch aus CI; Zugänge liegen außerhalb des Repos.

| Pfad | Inhalt | Play Console |
| --- | --- | --- |
| `de-DE/`, `en-US/` | `title.txt` (≤ 30 Zeichen), `short_description.txt` (≤ 80), `full_description.txt` (≤ 4000) | Store-Eintrag |
| `graphics/icon-512.png` | App-Symbol 512 × 512 | Store-Eintrag → Grafiken |
| `graphics/feature-1024x500.png` | Vorstellungsgrafik 1024 × 500 | Store-Eintrag → Grafiken |
| `screenshots/de-DE/`, `screenshots/en-US/` | Telefon-Screenshots 1080 × 1920 je Sprache, Demo-Modus, hell; aufnehmen mit `screenshots/capture.sh` (laufender Emulator, Debug-APK; Start-Extras `kp.demo`/`kp.screen`); `07-widgets.png` baut `apps/ios/AppStore/screenshots/widgets.sh` | Store-Eintrag → Telefon |
| `screenshots/wear/de-DE/`, `screenshots/wear/en-US/` | Bilder der Uhr-App (Wear OS) je Sprache: 454 × 454, quadratisch, ohne Rahmen, ohne Transparenz; siehe [Bilder der Uhr](#bilder-der-uhr-wear-os) | Store-Eintrag → Wear OS |
| `data_safety.de.md` | Antworten „Datensicherheit“ (passend zur Datenschutzseite), mit Abschnitt zur Uhr-App | Richtlinien → Datensicherheit |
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
Produktion (englisch „Production“) rot, Staging gelb, docker-lab grün) und Fehlertexte im Wortlaut der Handy-App, von Hand nachgebildet.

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
