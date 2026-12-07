# Design: iOS-App „kube-pulse“ – Ampel für mehrere Cluster (Version 1)

Stand: 2026-12-07 · Status: freigegeben von Marco (2026-12-07)
Entwürfe der Bildschirme: https://claude.ai/artifact/Rzb6GgbGVFRTjtMBqAFSYZ (privat)

## Absicht

Marco will auf dem iPhone **schnell sehen, ob alles grün ist** – über alle seine
Cluster. Farben stehen im Vordergrund, Details erst auf den zweiten Blick. Die App
ist rein lesend (ADR-001, Memory „rein lesendes Monitoring“): Sie zeigt an und
ändert nie etwas am Cluster.

Zuerst nutzt nur Marco die App. Später sollen andere den Agenten (und den
Push-Dienst) selbst von GitHub holen, betreiben und die App damit verbinden.
Alles Wichtige wird auf GitHub auf **Deutsch und Englisch** veröffentlicht.

## Entscheidungen von Marco (2026-12-07)

- Zweck: Ampel auf einen Blick. **Rot**, wenn mindestens ein Node nicht bereit
  ist; **Gelb**, wenn Pods crashen; sonst **Grün**. Alte beendete/verdrängte Pods
  zählen nicht (docker-lab mit 1017 Failed-Pods bleibt grün).
- **Mehrere Cluster**, jeder mit eigener Ampel.
- **Startbildschirm wie Entwurf „Übersicht – alles grün“** (Bild 2): ein großes
  Gesamtergebnis, darunter die Cluster als kleine Zeilen.
- Detailansichten (Bild 3/4) und „Cluster hinzufügen“ (Bild 5): „Rest passt“.
- Version 1: App öffnen genügt. **Widget** und **Push** kommen danach als eigene
  Schritte (je eigener Entwurf, Plan, PR).
- Nutzer: zuerst nur Marco; Marco hat volle Rechte im Apple-Developer-Portal.
- Bauweise **A: rein Swift/SwiftUI**, gemeinsam ist nur die Protobuf-Schnittstelle.
  **Keine** zusätzliche Connect/HTTP-Schnittstelle im Agenten („klingt unsicher“).
- Doku auf GitHub zweisprachig (de/en).
- **Bis zu 30 Tage ohne neue Anmeldung:** Die App erneuert ihr Token selbst,
  längstens 30 Tage (passend zur Laufzeit des Geräte-Zertifikats).
- **Version 1 läuft auf Marcos echtem iPhone gegen docker-lab** (nicht nur im
  Simulator). Marcos iPhone ist in Xcode angemeldet.

## Ziele

### 1. Agent: Ampel und Gründe im Puls (additiv, abwärtskompatibel)

`Pulse` in `proto/kubepulse/v1/pulse.proto` bekommt neue Felder; bestehende
Felder und Nummern bleiben (CLI und ältere Clients laufen weiter):

```proto
enum Status { STATUS_UNSPECIFIED = 0; STATUS_GREEN = 1; STATUS_YELLOW = 2; STATUS_RED = 3; }

message Pulse {
  … bisherige Felder 1–9 …
  Status status = 10;
  repeated NotReadyNode not_ready_nodes = 11;   // höchstens 20
  repeated CrashingPod crashing_pods = 12;      // höchstens 20, meiste Neustarts zuerst
  int32 pods_crashing = 13;                     // volle Anzahl, auch über 20
  int32 interval_seconds = 14;                  // Sammel-Intervall des Agenten
}
message NotReadyNode { string name = 1; google.protobuf.Timestamp since = 2; string reason = 3; }
message CrashingPod {
  string namespace = 1; string name = 2; int32 restarts = 3;
  google.protobuf.Timestamp since = 4;          // Zeitpunkt des letzten Absturzes (letzte Beendigung), falls bekannt
}
```

- **Die Farbe rechnet der Agent** (eine Regel für iOS, später Android, CLI):
  RED wenn `nodes_ready < nodes_total`, sonst YELLOW wenn `pods_crashing > 0`,
  sonst GREEN. Cluster ohne Nodes: RED.
- **Crashend** = mindestens ein Container (auch Init-Container) im Zustand
  `waiting` mit Grund `CrashLoopBackOff`. Nur Pods in Phase Running/Pending.
- **Nicht bereit** = Node ohne Condition `Ready=True`; `since` aus
  `lastTransitionTime`, `reason` aus der Condition (gekürzt auf 64 Bytes, UTF-8, nie mitten in einem Zeichen).
- Namen werden auf 253 Bytes (UTF-8, nie mitten in einem Zeichen) begrenzt; Listen auf 20 Einträge (Nachricht bleibt
  klein, `pods_crashing` nennt die volle Zahl).
- Keine neuen RBAC-Rechte: Pods und Nodes werden schon gelesen.
- CLI `kubepulse get/watch` zeigt die Farbe und die Gründe mit an.

### 2. iOS-App `apps/ios/` (SwiftUI)

**Bildschirme** (wie Entwürfe, in hell und dunkel nach Systemeinstellung):
- **Übersicht:** großer Kreis mit dem schlimmsten Zustand über alle Cluster
  (Grün ✓ / Gelb △ / Rot ✕ – Symbol und Helligkeit unterscheiden, nicht nur der
  Farbton) und ein Satz dazu („Alles grün“ bzw. „Produktion: 1 Node nicht
  bereit“). Darunter je Cluster eine Zeile mit Farbpunkt, Kurztext und Alter des
  letzten Pulses, schlimmste zuerst. Tipp → Detail.
- **Detail:** Farbe, Zahlen (Nodes bereit, Pods laufen, crashen), Liste nicht
  bereiter Nodes bzw. crashender Pods, letzter Puls, angemeldet als, Gerät gültig
  bis.
- **Cluster hinzufügen:** über einen **Einrichtungs-Link/QR-Code** (s. u.) oder
  manuell; dann Anmeldung im Browser, dann automatische Geräte-Registrierung.
- **Zustände ohne Daten:** „keine Verbindung“, „Anmeldung nötig“,
  „Gerät läuft ab – neu anmelden“ werden grau/neutral gezeigt, **nie grün**.
  Ein Puls gilt als veraltet, wenn er älter ist als 2 × `interval_seconds` + 10 s
  (fehlt das Feld: 70 s), und wird so markiert. *(Meine Entscheidung: der Agent
  nennt sein Intervall, damit ein langes `--pulse-interval` nicht dauerhaft
  „veraltet“ erzeugt.)*

**Verbindung** (Baustein `KubePulseKit`, Swift-Package im App-Projekt, später
vom Widget mitgenutzt):
- gRPC mit **grpc-swift 2** über den **Network.framework-Transport**, damit die
  TLS-Client-Identität aus einem Secure-Enclave-Schlüssel kommen kann.
  TLS 1.3, Server wird **nur** gegen die hinterlegte Server-CA des Clusters
  geprüft (keine System-CAs), Hostname-Prüfung an.
- `WatchPulse`, solange die App im Vordergrund ist; bei Fehler Neuaufbau mit
  Backoff; im Hintergrund nichts.
- Je Cluster: Agent-Adresse (Puls) und Enroll-Adresse, Server-CA, Issuer,
  Client-ID.

**Anmeldung und Gerät** (Ablauf wie CLI, ADR-003):
- OIDC Authorization Code + PKCE über `ASWebAuthenticationSession`, Rückkehr per
  eigenem URL-Schema der App. Die Rückkehr landet nur in dieser Sitzung, andere
  Apps können sie nicht abfangen; PKCE schützt zusätzlich. *(Meine Entscheidung:
  kein HTTPS-Rückweg, der eine eigene Domain bräuchte.)* Der bestehende Public Client `kube-pulse` bekommt
  diese Redirect-URI zusätzlich (Dev-Realm und Doku); Audience bleibt `kube-pulse`.
- Registrierung: frischer Login (`prompt=login`, `max_age=0`), dann **je Cluster
  ein eigener EC-P-256-Schlüssel in der Secure Enclave** (nicht exportierbar,
  nur auf diesem Gerät, nutzbar ab dem ersten Entsperren nach dem Start),
  CSR, `EnrollDevice`, Kette speichern. *(Meine Entscheidung: „ab erstem
  Entsperren“ statt „nur entsperrt“, weil sich die Einstellung nach dem Anlegen
  nicht ändern lässt und das spätere Widget sonst alle Geräte neu registrieren
  müsste. Der Schlüssel verlässt das Gerät trotzdem nie.)*
- Tokens (Access/Refresh) und Zertifikate im **Schlüsselbund** (nur dieses Gerät,
  nach erstem Entsperren). Zugriffsgruppe so, dass ein späteres Widget mitlesen kann.
- **Sitzungsdauer:** Die App fordert `offline_access` an. Der Anmeldedienst
  stellt ein Erneuerungs-Token aus, das **bei jeder Nutzung ausgetauscht** wird
  (Rotation, altes wird ungültig) und nach **höchstens 30 Tagen** endet, auch bei
  Nutzung; ohne Nutzung früher (Vorschlag 14 Tage). Dev-Realm und Doku (Keycloak,
  Zitadel) setzen das so. Abmelden in der App widerruft das Token beim
  Anmeldedienst.
- **Face ID** (bzw. Gerätecode) sperrt die Anzeige beim Öffnen der App; in den
  Einstellungen abschaltbar, **standardmäßig an**. *(Meine Entscheidung –
  „Sicherheit zuerst“.)*
- **Tokens je Anmeldedienst (Issuer), Schlüssel und Zertifikat je Cluster.**
  Mehrere Cluster am selben Keycloak brauchen einen Login; ein frischer Login
  reicht, um mehrere Cluster nacheinander zu registrieren. Tokens eines Issuers
  werden gelöscht, wenn der letzte Cluster dieses Issuers entfernt wird.
  *(Meine Entscheidung.)*
- Erneuerung des Geräts: ab Tag 20 bittet die App um eine **vollständige neue
  Anmeldung** (Passwort, ggf. MFA – die Frische-Pflicht aus ADR-003 erzwingt
  `prompt=login`, ein stilles SSO-Tippen reicht nicht); abgelaufen → Zustand
  „Anmeldung nötig“.
- Entfernen eines Clusters löscht Schlüssel, Kette und Tokens dieses Clusters.

**Einrichtungs-Link:** `kubepulse://add?…` bzw. derselbe Inhalt als QR-Code mit
Name, Puls-Adresse, Enroll-Adresse, Issuer, Client-ID und **Server-CA**
(Base64-DER). Erzeugt vom CLI: `kubepulse setup-link --name … --addr …
--enroll-addr … --issuer … --client-id … --server-ca <datei>` (Text + QR im
Terminal). Die App zeigt vor dem Übernehmen alle Werte und den Fingerprint der
Server-CA an und übernimmt erst nach Bestätigung. Der Link enthält **keine
Geheimnisse**.

**Sprachen:** de und en (String Catalog), Systemsprache.

### 3. Doku und Entscheidungen

- **ADR-004** „Native Apps, gemeinsame Protobuf-Schnittstelle“; ADR-001 wird
  angepasst (KMP-Schicht entfällt; Android später nativ).
- `apps/ios/README.md` und `docs/app-ios.md` (Bauen, Einrichten, Sicherheit)
  jeweils **de und en**. Neue Doku-Abschnitte dieses Projekts zweisprachig.

## Nicht-Ziele (Version 1)

- Widget, Push, Hintergrund-Aktualisierung (eigene Schritte danach).
- Android-App, iPad-/Mac-Layout.
- App Store; verteilt wird per Xcode/TestFlight an Marco.
- Übersetzung der **bestehenden** Doku ins Englische (eigener Folge-PR).
- Weitere Puls-Inhalte (Deployments, Events, Logs).

## Anti-Ziele

- Irgendeine schreibende Aktion am Cluster aus der App oder neue Schreibrechte
  des Agenten.
- Eine zweite Schnittstelle im Agenten (Connect/HTTP/REST).
- Schlüssel, die das Gerät verlassen, oder Software-Schlüssel auf echten Geräten.
- Vertrauen in System-CAs für den Agenten oder abgeschaltete Zertifikatsprüfung.
- Tokens, Zertifikate oder Pod-Namen in Logs, Analytics oder Absturzberichten.
  Keine Tracking- oder Analytics-SDKs.
- „Grün“ anzeigen, obwohl keine frischen Daten da sind.

## Ansätze (in der Unterhaltung abgewogen)

| | Weg | Abwägung |
|---|---|---|
| **A (gewählt)** | Rein Swift/SwiftUI, gRPC über Network.framework | Secure-Enclave-Schlüssel direkt im TLS nutzbar; Android später separat |
| B | Gemeinsame Kotlin-Schicht (KMP) | spart Android-Arbeit, aber TLS mit Enclave-Schlüssel geht nur über Apple-APIs; gRPC unter Kotlin/iOS wenig erprobt |
| C | Zusätzlich Connect/HTTP im Agenten | einfacher Client, aber zweite Angriffsfläche – verworfen |

## CI und Verteilung

- App-Jobs auf den vorhandenen Self-Hosted-Runnern `[self-hosted, kube-pulse]`
  (macOS ARM64 auf Marcos Mac, Xcode 27.2). Nur für **eigene** PRs (wie heute:
  Fork-PRs laufen nie auf Self-Hosted).
- CI baut und testet nur für den **Simulator, ohne Signatur**; keine
  Signier-Schlüssel oder Profile in der CI. Signieren und Installieren auf dem
  iPhone macht Marco lokal per Xcode (später TestFlight).

## Tests

- **Agent:** Tabellentests für Farbe und Listen (Node nicht bereit, Crash in
  Init-Container, Failed/Succeeded-Pods ignoriert, Kürzung auf 20, keine Nodes →
  RED); Server liefert die neuen Felder; Proto-Kompatibilität (alte Felder
  unverändert).
- **App (XCTest, CI auf dem Mac-Runner, Simulator):** Ampel-Gesamtergebnis
  (schlimmster gewinnt, veraltet/kein Kontakt nie grün), Parser des
  Einrichtungs-Links (falsche/fehlende Felder, keine Server-CA → abgelehnt),
  Server-Prüfung (fremde CA → Verbindung scheitert), Schlüsselbund-Speicherung,
  Token-Erneuerung.
- **Ende zu Ende:** App im Simulator gegen docker-lab + Dev-Keycloak (alice sieht
  Ampel, bob wird abgewiesen). Der Simulator hat keine Secure Enclave: dort – und
  **nur** dort, per Compile-Bedingung für den Simulator – ein Software-Schlüssel;
  ein Test stellt sicher, dass Geräte-Builds diesen Pfad nicht enthalten.
- **Auf Marcos iPhone gegen docker-lab:** App per Xcode installieren, Cluster
  per Einrichtungs-Link hinzufügen, alice registriert das iPhone (Secure Enclave)
  und sieht die Ampel; ein in docker-lab absichtlich crashender Test-Pod färbt
  die Ampel gelb und verschwindet danach wieder.

## Dev-Umgebung fürs iPhone

Das iPhone erreicht den Mac nur über das Heimnetz. Deshalb:
- **Ein Name für den Anmeldedienst, den Mac, Pods und iPhone gleich erreichen**
  – Vorschlag: die LAN-IP des Macs als IP-SAN im Dev-Zertifikat und als
  Issuer-URL (`https://<LAN-IP>:8443/realms/kube-pulse`). Die Pods erreichen die
  LAN-IP des Macs über Docker Desktop, `idpCIDRs` der NetworkPolicy wird
  entsprechend gesetzt. Ändert sich die IP, werden Zertifikat und Werte neu
  erzeugt (Skript-Parameter).
- `docker-lab.sh forward` bekommt eine Option, auf der LAN-IP statt nur auf
  `127.0.0.1` zu lauschen; Standard bleibt `127.0.0.1`. Offen nur, solange
  getestet wird; geschützt weiter durch mTLS und Anmeldung.
- Die Dev-Server-CA kommt über den Einrichtungs-Link aufs iPhone (nicht als
  Systemprofil installiert); die App vertraut ihr nur für diesen Cluster.
- Für die Anmeldeseite im Browser braucht das iPhone der Dev-CA aber ebenfalls
  zu vertrauen, weil `ASWebAuthenticationSession` die Systemprüfung nutzt:
  Dafür wird die Dev-CA einmalig als Profil auf dem iPhone installiert und
  aktiviert – **nur für Dev**, mit Hinweis in der Doku, sie danach wieder zu
  entfernen. Echte Cluster nutzen einen Anmeldedienst mit öffentlichem
  Zertifikat.

## Für den Umsetzenden offen

- Struktur der Swift-Module, Namen, Ordner unter `apps/ios/`.
- OIDC per eigener kleiner Implementierung oder bewährter Bibliothek (AppAuth) –
  wenige, gepflegte Abhängigkeiten; jede neue Abhängigkeit vorher prüfen.
- Minimale iOS-Version: aktuelle Hauptversion minus eins (Vorschlag).
- Bundle-ID-Vorschlag `io.github.marcobockelbrink.kubepulse` (ohne private
  Domain im öffentlichen Repo); Team-ID liefert Marco zur Umsetzung.
- Backoff-Werte, Animationen, genaue Texte im Rahmen der Entwürfe.
- Zuerst ein kurzer Spike: Secure-Enclave-Identität mit grpc-swift-Transport über
  Network.framework – bestätigt die Machbarkeit, bevor der Rest gebaut wird.
