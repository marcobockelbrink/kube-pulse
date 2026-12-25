# kube-pulse iOS

Native App für iPhone und iPad (Swift/SwiftUI): Ampel für mehrere Kubernetes-Cluster, rein
lesend. Anleitung, Sicherheitsmodell und Einrichtung: [docs/app-ios.md](../../docs/app-ios.md).

- `KubePulseKit/` – Swift-Package ohne Oberfläche: gRPC-Verbindung (mTLS, TLS 1.3,
  CA-Pinning), OIDC mit PKCE und DPoP, Secure-Enclave-Schlüssel, Ampel.
- `KubePulse/` – die App (SwiftUI, de/en), `KubePulseTests/` – App-Tests, `KubePulseUITests/` – UI-Rundgang.
- `Widgets/` – Widgets für Home- und Sperrbildschirm; `NotificationService/` – setzt Name und Details in Mitteilungen ein.
- `Watch/` – App für die Apple Watch (nur `KubePulseCore`, eingebettet in die iPhone-App), `WatchWidgets/` – ihr Zifferblatt, `WatchTests/` – Tests für beide.
- `project.yml` – XcodeGen-Spezifikation; das Xcode-Projekt wird erzeugt, nicht committet.

```sh
make -C apps/ios project   # Xcode-Projekt erzeugen
make -C apps/ios test      # Kit + App-Tests im Simulator
make -C apps/ios test-watch  # Tests der Uhr-App im Uhren-Simulator
make -C apps/ios ui-test   # UI-Rundgang mit Demo-Daten
make -C apps/ios check     # test, test-watch, ui-test und Prüfungen des Geräte-Builds
make -C apps/ios proto     # Swift-Code aus proto/ neu erzeugen (protoc 36.2)
make -C apps/ios e2e       # Ende zu Ende gegen docker-lab (opt-in, siehe Doku)
```

### Demo-Modus

Ohne eigenen Cluster: auf dem Begrüßungsbildschirm „Demo ansehen“. Drei
erfundene Cluster, deren Zustand sich etwa alle 75 s ändert (`DemoDriver`),
mit Verlauf; oben steht immer ein Band „Demo · erfundene Daten“ mit „Beenden“.
Die Demo hat ein eigenes `AppModel` mit Attrappen (`DemoScenario`): keine
Verbindung zu Clustern, keine Keychain, eigene Einstellungs-Ablage `KPDemo`
(beim Beenden geleert); ein Einrichtungs-Link beendet sie.
Für Apples Prüfer, siehe `AppStore/review_notes.txt`. Debug-Builds haben
weiterhin die Vorschau per `-KPDemo green|mixed|updating|grey|empty|add|locked`.

## English

Native app for iPhone and iPad (Swift/SwiftUI): a traffic light for several Kubernetes
clusters, read-only. Guide, security model and setup: [docs/app-ios.md](../../docs/app-ios.md#english).

- `KubePulseKit/` – Swift package without UI: gRPC connection (mTLS, TLS 1.3, CA
  pinning), OIDC with PKCE and DPoP, Secure Enclave keys, traffic light.
- `KubePulse/` – the app (SwiftUI, de/en), `KubePulseTests/` – app tests, `KubePulseUITests/` – UI tour.
- `Widgets/` – home and lock screen widgets; `NotificationService/` – fills name and details into notifications.
- `Watch/` – Apple Watch app (`KubePulseCore` only, embedded in the iPhone app), `WatchWidgets/` – its watch face complication, `WatchTests/` – tests for both.
- `project.yml` – XcodeGen spec; the Xcode project is generated, not committed.

The `make` targets above: generate the project, run kit and app tests on the
simulator, run the UI tour, run the full check, regenerate Swift code from `proto/`, and the
opt-in end-to-end test against docker-lab.

Demo mode: without a cluster, tap "Try the demo" on the welcome screen. Three
sample clusters change state about every 75 s and fill the history; a banner
"Demo · sample data" with "Exit" stays on top. The demo runs on its own
`AppModel` with in-memory stand-ins (`DemoScenario`): no cluster connections,
no keychain, its own defaults suite `KPDemo` (cleared on exit); a setup link ends it. Reviewer notes: `AppStore/review_notes.txt`.
