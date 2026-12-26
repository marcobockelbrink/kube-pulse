# Kube Pulse für iOS

[English](README.md) · **Deutsch**

Native App für iPhone und iPad (Swift/SwiftUI): Ampel für mehrere Kubernetes-Cluster, rein
lesend. Anleitung, Sicherheitsmodell und Einrichtung: [docs/app-ios.de.md](../../docs/app-ios.de.md).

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
make -C apps/ios ui-test-duo # dasselbe auf dem iPhone Duo, mit Auf- und Zuklappen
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
