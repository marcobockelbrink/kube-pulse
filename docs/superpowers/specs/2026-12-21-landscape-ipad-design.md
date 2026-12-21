# Demo mit drei Clustern, Querformat und iPad

Stand: 21.12.2026 · Anlass: zwei Hinweise aus dem PlayTesterHub-Test (Kampagne 66, Tipps 138 und 139)

## Warum

Die Tester von PlayTesterHub haben zwei Dinge gemeldet:

1. Die Demo zeigt vier Cluster, die Prüfhinweise für Apple und Google, die Store-Texte und die
   Website sprechen von drei. Prüfer, die der Beschreibung folgen, stolpern darüber.
2. Im Querformat füllt die große Ampel der Übersicht fast den ganzen Bildschirm; die Clusterliste
   ist erst nach dem Scrollen zu sehen.

Marco will beide beheben und dabei die iOS-App auch für das iPad freigeben (App Store mit
iPad-Screenshots) und auf dem iPhone Duo (faltbar) prüfen. Ziel: Bei der nächsten Prüfung durch
Apple, Google und PlayTesterHub gibt es zu Demo und Querformat nichts mehr anzumerken.

## Ziele

- Die Demo zeigt in beiden Apps genau drei Cluster: Produktion, Staging, docker-lab.
- Im Querformat auf dem Telefon ist die Clusterliste ohne Scrollen sichtbar.
- Die iOS-App läuft auf iPhone und iPad (alle aktuellen Größen, beide Ausrichtungen) und auf dem
  iPhone Duo zu- und aufgeklappt, ohne abgeschnittene oder überdehnte Inhalte.
- Im App Store gibt es iPad-Screenshots 13" für Deutsch und Englisch.
- Android zieht später nach (Marco, 21.12.: „Android kann später passieren“): Demo mit drei
  Clustern, kleine Ampel quer, mittige Spalte auf dem Tablet. Bis dahin offene Lücke zu iOS.

## Nicht-Ziele

- Android in diesem Schritt (siehe Ziele, folgt als eigener PR).

- Kein eigenes Zwei-Spalten- oder Split-View-Layout für das iPad (bewusst verworfen, siehe Wege).
- Keine Play-Store-Tablet-Screenshots in diesem Schritt (Telefon-Screenshots reichen dort; kann
  später nachgezogen werden).
- Kein Release, kein Upload: Build 21 (iOS) und Versionscode 13 (Android) entstehen erst auf
  Marcos Zuruf, danach das Update bei PlayTesterHub (`request_update`).
- Keine mehreren Fenster auf dem iPad (`UIApplicationSupportsMultipleScenes` bleibt `false`).

## Anti-Ziele

- Die schlafende Funktion selbst darf nicht leiden: Schlafzeiten bleiben in der App, nur die
  Demo zeigt sie nicht mehr.
- Hochformat auf dem iPhone sieht danach genauso aus wie heute.

## Rahmen

- iOS 26.0 als Mindestversion, SwiftUI, Projekt per XcodeGen (`apps/ios/project.yml`).
- Android: Jetpack Compose, Übersicht in `ui/OverviewScreen.kt`, Ampel `BigLight` in
  `ui/Components.kt` (feste 184 dp).
- iOS: Übersicht in `Views/OverviewView.swift`, `BigLight` dort (feste 184 pt).
- Demo-Daten: Android `core/demo/DemoScenario.kt`, iOS `Support/DemoScenario.swift`.
- Test zuerst: je Verhalten ein fehlschlagender Test, mit Marco besprochen, dann umsetzen.
- Simulatoren: iPad Pro 13" (M5), iPad mini (A17 Pro) auf iOS 26.5; iPhone Duo auf iOS 27.2
  (`5F3E5081-2686-438E-9EBA-703B4E800D3C`). Andere Simulatoren können laufen: immer per UDID.

## Wege

**Demo:** Den vierten Cluster aus der Demo nehmen (gewählt, Marco: „es reichen auch 3“) statt
alle Texte auf „vier“ umzustellen. Grund: Die Texte stimmen schon, und drei Cluster erklären die
App ausreichend.

**Querformat Telefon:**
- A, gewählt: Bei geringer Höhe schrumpft die Ampel auf etwa ein Drittel und steht links neben
  der Überschrift. Kleinster Eingriff, gleich auf beiden Plattformen.
- B, verworfen: Zwei Spalten (Ampel links, Liste rechts). Zweites Layout je App, mehr Tests.
- C, verworfen: Nur Hochformat. Android 16 ignoriert die Sperre auf großen Bildschirmen, das
  Problem bliebe auf dem Tablet.

**Große Bildschirme (iPad, Tablet, Duo aufgeklappt):**
- 1, gewählt: Inhalt als mittige Spalte mit fester Höchstbreite, große Ampel bleibt (genug Höhe).
- 2, verworfen: Ampel links, Liste rechts. Entspricht B, gegen das sich Marco bei A entschieden hat.

## Entwurf

### 1. Demo mit drei Clustern

- Android und iOS: „Testumgebung“ (`SLEEPING`) aus dem Demo-Drehbuch entfernen, samt Schlafzeit
  und zugehörigen Kommentaren.
- Tests: Wo heute vier Cluster erwartet werden, gelten drei (`DemoTest`, `AppModelTest`,
  `AppModelSleepTest` auf Android; `DemoTests`, `SleepCoordinatorTests` auf iOS). Tests, die nur
  das Verhalten der schlafenden Demo prüfen, entfallen oder prüfen Schlafzeiten ohne Demo, falls
  sie sonst nirgends abgedeckt sind (prüfen, nicht still löschen).
- Doku: `docs/app-ios.md`, `docs/app-android.md` auf Erwähnungen der schlafenden Demo prüfen.
  Texte, die schon „drei“ sagen, bleiben.

### 2. Kompakte Höhe: kleine Ampel neben der Überschrift

- Regel: Ist die verfügbare Höhe gering (iOS `verticalSizeClass == .compact`, Android Fensterhöhe
  unter 480 dp), zeigt die Übersicht die Ampel klein (etwa 64 pt/dp Außenkreis) in einer Zeile mit
  der Überschrift. Sonst wie heute.
- Kopfzeile, Hinweis-Banner, Liste und Verlauf-Knopf bleiben unverändert.
- Das gilt für iPhone und Android-Telefon im Querformat, auch für das iPhone Duo zugeklappt quer.

```
Querformat Telefon
┌──────────────────────────────────────────────┐
│ Kube Pulse                          ⚙  +     │
│ (●) Alles in Ordnung · 3 Cluster              │
│ Produktion                               ●    │
│ Staging                                  ●    │
└──────────────────────────────────────────────┘
```

### 3. Große Bildschirme: mittige Spalte

- Der Inhalt der Übersicht (und der übrigen Bildschirme: Detail, Verlauf, Einstellungen,
  Hinzufügen) wird auf eine Höchstbreite von etwa 600 pt/dp begrenzt und mittig gesetzt; der
  Hintergrund füllt den Rest.
- Auf iPad und Tablet bleibt die große Ampel, auch im Querformat, weil die Höhe reicht (Regel aus 2).

```
iPad
┌──────────────────────────────────────────┐
│              ◎ (●) ◎                     │
│           Alles in Ordnung               │
│        ┌──────────────────┐              │
│        │ Produktion     ● │              │
│        │ Staging        ● │              │
│        └──────────────────┘              │
└──────────────────────────────────────────┘
```

### 4. iPad-Freigabe (nur iOS)

Nicht umkehrbar: Ist eine Version mit iPad im App Store, nimmt Apple kein Update mehr an, das das
iPad wieder entfernt. Deshalb ist die iPad-Prüfung (Sheets, QR-Scan, OIDC, Push) Bedingung vor
dem Merge, nicht erst vor Build 21.

- `TARGETED_DEVICE_FAMILY: "1,2"` für App und Notification-Service-Erweiterung.
- iPad unterstützt alle vier Ausrichtungen (Pflicht für Multitasking ohne
  `UIRequiresFullScreen`); iPhone bleibt bei Hochformat plus Querformat links/rechts.
- Sheets, Kamera-Scan (QR) und Anmeldung per OIDC auf dem iPad prüfen.
- Release-Check (`scripts/check-no-software-key.sh` u. a.) und CI laufen weiter.

### 5. Screenshots

- iPad (Marco: „so original wie möglich im dunklen Modus“): reine Bildschirmfotos ohne Rahmen
  und ohne Überschrift, Dunkelmodus, Hochformat, Simulator „iPad Pro 13-inch (M5)“ (nativ
  2064 × 2752, passt direkt für App Store Connect). `capture.sh` bekommt dafür Gerät und
  Erscheinungsbild als Einstellung (z. B. `DEVICE`, `APPEARANCE=dark`); `render.sh` wird für das
  iPad nicht gebraucht. Dieselben Szenen in `de-DE` und `en-US`, abgelegt unter
  `screenshots/ipad/{de-DE,en-US}/`. Statusleiste wie beim iPhone überschrieben (9:41, voller Akku).
- iPhone-Bilder bleiben gerahmt und hell wie bisher.
- iPhone: Die vorhandenen Screenshots zeigen die alte Demo mit vier Clustern und werden neu
  aufgenommen (iOS und Android), damit sie zur Demo passen.
- Hochladen in App Store Connect und Play Console erst mit dem nächsten Release, nach Marcos OK.
- Website-Bilder bleiben in diesem Schritt unangetastet: `render.sh` läuft mit `SITE=0` (eigene
  Änderung und eigener Rollout, wenn Marco es will). *Meine Entscheidung.*

### 6. Prüfen

- Unit-Tests je Verhalten (Demo-Anzahl, Regel kompakte Höhe → kleine Ampel, Höchstbreite).
- UI-Rundgang (`SmokeTests`) zusätzlich auf iPad Pro 13" und iPhone Duo, je Hoch- und Querformat.
  Der Rundgang kommt mit PR #147 (`test/ios-ui-smoke`, noch offen). Dieser Branch baut auf `main`
  auf; ist #147 gemergt, wird neu aufgesetzt und der Rundgang erweitert. Bis dahin Prüfung per
  Bildschirmfoto im Simulator. Konflikt in `apps/ios/project.yml` beim Neuaufsetzen erwartet.
  *Meine Entscheidung.*
- Android-Emulator Telefon quer und Tablet.
- Ergebnis mit Bildschirmfotos an Marco.

## Offen für den Bauenden

- Genaue Größe der kleinen Ampel und der Höchstbreite (Vorschlag oben, nach Augenmaß anpassen).
- Ob die Höchstbreite zentral (einmal in der Wurzelansicht) oder je Bildschirm gesetzt wird.
- Wie sich das iPhone Duo aufgeklappt meldet (Größenklasse); die Regel richtet sich nach der
  tatsächlichen Breite und Höhe, nicht nach dem Gerätenamen.
