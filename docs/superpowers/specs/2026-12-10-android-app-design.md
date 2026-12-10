# Android-App mit Push – Entwurf

Stand 10.12.2026. Entscheidungen Marco: Android-App jetzt, kleiner Umfang
(Liste unten, „passt so“), **Push von Anfang an** (Weg B), **nativ mit
Kotlin und Jetpack Compose** (Weg A), Push über Firebase Cloud Messaging.

## Warum

Marcos Kollegen nutzen Android. Google lässt eine neue App erst in den
Play Store, wenn ein geschlossener Test mit mindestens 12 Testern 14 Tage
lief. Die Kollegen sind diese Tester; die App muss ihnen vom ersten Tag an
echten Nutzen bringen: eigene Cluster sehen und bei Rot benachrichtigt
werden.

Erfolg: 12+ Kollegen haben die App aus dem geschlossenen Test installiert,
sehen ihre Cluster und bekommen „<Clustername> ist rot“ aufs Telefon; nach
14 Tagen ist der Weg in die Produktion frei.

## Ziele (Umfang v1)

| Drin | Später (Updates im Test) |
|---|---|
| Demo-Modus (drei erfundene Cluster, Band „Demo“) | Verlauf (Ereignis-Log) |
| Einrichtungs-Link, OIDC-Login (PKCE + DPoP), Geräte-Anmeldung mit Hardware-Schlüssel, mTLS mit CA-Pinning | Feedback mit Screenshots |
| Übersicht: Ampel für mehrere Cluster | App-Sperre per Biometrie |
| Cluster-Detail (Nodes, Pods, Status) | Agent-Version auf der Cluster-Seite |
| Push je Cluster: Rot, Gelb, Wieder grün, Details | |
| Einstellungen schmal: Cluster entfernen, Push-Schalter, Datenschutz, Impressum, Version | |
| Deutsch und Englisch | |

## Nicht-Ziele

- Kein Kotlin Multiplatform, kein Umbau der iOS-App.
- Kein Firebase außer Messaging: kein Analytics, kein Crashlytics, keine
  Remote Config. Analytics-Sammlung ist per Manifest abgeschaltet.
- Kein Push ohne Internet (wie iOS).
- Keine Schreibrechte, kein Zugriff aufs Cluster außer über den Agenten
  (rein lesend wie gehabt).

## Anti-Ziele (Fehlschlag, auch wenn es läuft)

- Google oder der Relay sehen Clusternamen, Adressen oder Klartext-Details.
- Der Geräteschlüssel verlässt das Telefon oder liegt exportierbar vor.
- Die Android-App ist beim Sicherheitsmodell weicher als iOS (z. B. kein
  Pinning, Schlüssel in normalen Einstellungen).
- Der Test startet nicht, weil Google die App wegen fehlender Demo,
  Datenschutzangaben oder Abstürze ablehnt.

## Wege (betrachtet)

- **A) Nativ, Kotlin + Jetpack Compose (gewählt).** Gleiches Muster wie
  iOS, gRPC-Code aus denselben `.proto`, kleinste App, FCM direkt.
  Kosten: Logik (Anmeldung, Ampel, Demo) existiert zweimal; gemeinsame
  Testvektoren halten beide Seiten gleich.
- **B) Kotlin Multiplatform.** Gemeinsame Logik, aber Umbau der iOS-App
  mitten in der Beta-Prüfung. Verworfen.
- **C) Flutter/React Native.** Neubeginn ohne Wiederverwendung. Verworfen.

Push: **B – mit Push von Anfang an** (Marco). Damit kommen zwei Teile
zusammen: Relay-Erweiterung um FCM und App.

## Abweichung von der Push-Spec vom 09.12.

Die Push-Spec (`2026-12-09-push-feedback-design.md`) schloss „Firebase-SDK
in der App“ und Android/FCM aus. Für Android gibt es keinen anderen
verlässlichen Push-Kanal; Marco hat FCM gewählt. Es bleibt bei allem
anderen: Google sieht wie Apple nur Cluster-ID, Status und den
verschlüsselten Detail-Blob; den Text baut das Telefon.

## Teil 1: Relay spricht FCM (eigener PR)

- Neues Paket `internal/relay/fcm`: FCM HTTP v1
  (`POST https://fcm.googleapis.com/v1/projects/{project}/messages:send`),
  Zugriffstoken per OAuth2-JWT-Bearer (RS256) mit dem Dienstkonto
  `kube-puls-relay` (nur Rolle „Firebase Cloud Messaging API Admin“),
  Token-Cache bis kurz vor Ablauf. Ohne neue Abhängigkeit, wenn es mit
  der Standardbibliothek sauber geht.
- Nachricht **nur Daten** (keine `notification`-Sektion), damit das
  Telefon den Text selbst baut: `data = {cid, st, d?}`,
  `android.priority = HIGH`, `android.collapse_key = cid`, `ttl` 1 h.
- Die Zustellschicht trennt Inhalt und Plattform: `notify` übergibt eine
  neutrale Nachricht (Cluster-ID, Status, Details), APNs und FCM bauen
  daraus ihre Nutzlast; ein Verteiler wählt nach `platform`.
- Anmeldung nimmt `platform: "android"` an; FCM-Token-Prüfung:
  Zeichen `[A-Za-z0-9_:-]`, Länge 100–1024 (echte Tokens ~160–200; hält PUT-Bodies unter 4 KB). iOS-Prüfung bleibt.
- Nur ausdrückliche FCM-Codes löschen die Anmeldung: `UNREGISTERED` (404) und
  `INVALID_ARGUMENT` (400), wie APNs 410/`BadDeviceToken`. 404/400 ohne
  FCM-Code und `SENDER_ID_MISMATCH` (falsches Projekt im Relay) löschen nie.
- Einstellung `RELAY_FCM_CREDENTIALS_FILE` (Projekt-ID steht in der
  Datei). Fehlt sie, nimmt der Relay Android-Anmeldungen mit 503
  `push_unavailable` nicht an; iOS läuft weiter. Ebenso umgekehrt.
- OpenAPI, `docs/relay.md`, Beispiel-Compose ergänzen.

## Teil 2: Android-App (eigener PR)

Ort `apps/android/`, Paket `io.github.marcobockelbrink.kubepulse`
(wie iOS-Bundle-ID), minSdk 29, targetSdk 36, Gradle (Kotlin DSL) mit
Versionskatalog.

- **Kern ohne Oberfläche** (Modul `core`, reine JVM-Tests): Einrichtungs-
  Link, Ampel, Relay-Unterschrift, Detail-Entschlüsselung, Push-Text,
  DPoP, CSR. Gemeinsame Testvektoren aus `testdata/` (eine Quelle für Go,
  Swift und Kotlin).
- **Schlüssel:** P-256 im Android Keystore, nicht exportierbar, StrongBox
  wenn vorhanden, sonst TEE. Derselbe Schlüssel für CSR/mTLS und DPoP wie
  bei iOS (genaue Aufteilung folgt der iOS-Umsetzung).
- **Verbindung:** gRPC (grpc-okhttp, Protobuf lite) aus `proto/`, TLS 1.3,
  Client-Zertifikat aus dem Keystore, Vertrauen nur in die gepinnte
  Cluster-CA.
- **Anmeldung:** OIDC Authorization Code + PKCE über Custom Tabs, DPoP wie
  iOS; Rücksprung über die App-Verknüpfung wie bei iOS.
- **Ablage:** Clusterliste und Push-Schlüssel in einer mit einem
  Keystore-AES-Schlüssel verschlüsselten Datei; nichts davon in Backups
  (`allowBackup=false`).
- **Push:** `firebase-messaging`, nur Datennachrichten; der
  `FirebaseMessagingService` sucht den Clusternamen in der verschlüsselten
  Ablage, entschlüsselt ggf. Details und zeigt die Meldung im Kanal
  „Cluster-Status“. Erlaubnis `POST_NOTIFICATIONS` erst beim ersten
  eingeschalteten Schalter. Gleiche Schalter, Voreinstellung (Rot an) und
  Texte wie iOS.
- **Demo-Modus** wie iOS (gleiche drei Cluster und Abläufe), damit Googles
  Prüfung ohne Cluster durchkommt.
- **Oberfläche:** Material 3, Farben und Ampel wie iOS; Begrüßung →
  Einrichtungs-Link/QR oder Demo → Übersicht → Cluster-Detail →
  Einstellungen.
- **CI:** eigener Workflow `android.yml`: Unit-Tests, Lint,
  `bundleRelease` (unsigniert).

## Veröffentlichung

- Upload-Schlüssel erzeuge ich lokal (nie im Repo), Play App Signing
  verwaltet den App-Schlüssel.
- Hochladen und Testerliste per Play Developer API mit dem vorhandenen
  Dienstkonto, nachdem Marco die App angelegt und freigegeben hat.
- Datenschutz (Webseite, Play „Datensicherheit“): FCM-Token als
  Geräte-Kennung, Zustellung über Google; sonst wie iOS.
- Hochladen in den Test und Ausrollen des Relays nur auf „roll aus“.

## Dem Bauenden überlassen

- Bibliotheksversionen, Modulschnitt im Detail, DI ohne Framework.
- Genaue Gestaltung im Rahmen der iOS-Vorlage.
- Ob OIDC über AppAuth oder eigenen Code (DPoP muss passen).
