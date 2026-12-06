# Design: gRPC-Absicherung des kube-pulse-Agenten (mTLS + OIDC + RBAC)

Stand: 2026-12-06 · Status: von Marco zur Umsetzung freigegeben (Merge erst nach
seinem Lesen dieses Dokuments)

## Absicht und Warum

Die mobilen KubeMobAdmin-Apps (iOS/Android/KMP) lesen über die gRPC-API des Agenten
den Zustand des Clusters. Die App ist **rein lesendes Monitoring** (keine Aktionen am
Cluster). Bisher lief die API ohne TLS, ohne Anmeldung und ohne Grenzen auf allen
Interfaces (`grpc.NewServer()`, `:9090`). Wer den Port erreichte, las Größe und
Zustand des Clusters mit.

Marco: „sicher ist oberstes Gebot“. Gewählt ist deshalb die **Kombination aus
unabhängigen Schichten, die zusätzlich aneinander gebunden sind**:

1. **mTLS** – nur Geräte mit einem von uns ausgestellten Client-Zertifikat kommen
   durch den TLS-Handshake. Fremde erreichen keinen gRPC-Code.
2. **OIDC-Token** (Keycloak oder Zitadel) – jeder Aufruf trägt ein Bearer-Token; der
   Agent prüft Signatur, Issuer, Audience und Ablauf selbst.
3. **Bindung** – das Geräte-Zertifikat gehört einer Person (Issuer + `sub`); das Token
   muss von genau dieser Person sein.
4. **RBAC** – per `SubjectAccessReview` fragt der Agent das Cluster-RBAC, ob die
   Person `get` auf `pulses.kubepulse.io` darf.

Ein gestohlenes Token nützt ohne das Gerät dieser Person nichts; ein Gerät nützt ohne
gültiges Token dieser Person nichts; beides nützt nichts ohne RBAC-Freigabe.

## Ziele

- TLS ist Pflicht (TLS 1.3); ohne Server-Zertifikat, Client-CA und OIDC-Konfiguration
  startet der Agent nicht. **Es gibt keinen Klartext-Modus.**
- Client-Zertifikat ist Pflicht, von der Client-CA signiert, mit `clientAuth`.
- Jeder Unary- und Stream-Aufruf braucht ein gültiges OIDC-Token eines konfigurierten
  Issuers, das zur Identität im Zertifikat passt, plus RBAC-Erlaubnis.
- Lange Streams werden regelmäßig nachgeprüft und beendet, wenn Token oder Recht
  wegfallen.
- Grenzen gegen Missbrauch: Nachrichtengröße, parallele Streams, Keepalive-Regeln,
  maximale Verbindungs- und Stream-Dauer, Begrenzung fehlgeschlagener Anmeldungen.
- Audit-Log: wer, wann, welcher Aufruf, Ergebnis. Nie Tokens oder Schlüssel loggen.
- Zertifikate werden zur Laufzeit neu geladen (cert-manager rotiert sie).

## Nicht-Ziele

- OIDC-Login-Flow in der App (AppAuth o. ä.) und Einrichtung der Geräte-Zertifikate
  in der App: späterer Meilenstein. Jetzt ein Skript, das eine CSR signiert.
- Sperrlisten (CRL/OCSP): ersetzt durch kurze Laufzeiten (30 Tage) der
  Client-Zertifikate plus Sperren der Person im Identitätsanbieter/RBAC.
- Schreibende RPCs: gibt es nicht und kommen nicht.
- Erreichbarkeit aus dem Internet (Ingress/Relay): eigenes Thema.

## Anti-Ziele

- Irgendein Weg, ohne Zertifikat, Token oder RBAC-Recht an Daten zu kommen (auch
  Health, Reflection, Debug).
- Ein Klartext- oder „Auth aus“-Modus.
- Tokens, Schlüssel, Claims-Rohdaten oder API-Fehlertexte in Logs oder Antworten.
- Selbstgebaute Kryptografie: JWT-Prüfung nur mit `github.com/coreos/go-oidc/v3`.

## Rahmenbedingungen

- Go 1.26, grpc-go v1.85, client-go v0.37. Neue Abhängigkeit:
  `github.com/coreos/go-oidc/v3` (v3.22.0; Standardbibliothek für OIDC in Go, u. a.
  von Kubernetes-Projekten genutzt) – sie zieht `github.com/go-jose/go-jose/v4`.
- Identitätsanbieter: **Keycloak und Zitadel** – beide gleichzeitig konfigurierbar.
- Der Agent läuft im Cluster mit eigenem ServiceAccount. Keine Änderung am
  API-Server nötig (funktioniert auf GKE und Talos).
- Lokale Integrationstests gegen `docker-lab` (Kontext `admin@docker-lab`), nie gegen
  den aktuellen kubectl-Kontext.
- Leader Election wird gestrichen (eigener PR); jede Replika sammelt selbst.

## Ansätze

| Ansatz | Abwägung | Ergebnis |
|---|---|---|
| A: Kubernetes-Token + TokenReview | Ablauf/RBAC fertig; Token wiederverwendbar | Teil der Lösung (als OIDC) |
| B: fester Schlüssel | kein Ablauf, kein Personenbezug | verworfen |
| C: mTLS je Gerät | stärkste Geräteschranke; eigene CA | Teil der Lösung |
| **C + OIDC + Bindung + RBAC** | höchster Schutz, mehr Aufbau | **gewählt** |

Token-Prüfung: **im Agenten** (go-oidc) statt per `TokenReview` im API-Server, weil
der API-Server dafür Keycloak/Zitadel als Issuer mit Audience `kube-pulse` kennen
müsste – auf GKE nur eingeschränkt möglich. Die Rechte bleiben trotzdem im
Cluster-RBAC (`SubjectAccessReview`).

## Entscheidungen von Marco (2026-12-06)

- Kombination aus mTLS und Token; „sicher ist oberstes Gebot“.
- App ist rein lesendes Monitoring.
- Anmeldung per OIDC; Keycloak und Zitadel vorhanden.
- Token-Prüfung im Agenten.
- Leader Election streichen.
- Release-Tag v0.1.0 erst nach dieser Absicherung.

## Festlegungen des Umsetzers (von Marco pauschal freigegeben, korrigierbar)

- Identität = Paar (Issuer, `sub`). `preferred_username` und E-Mail sind änderbar
  und werden nur fürs Audit-Log genutzt, nie zur Bindung oder Berechtigung.
- Kein Klartext-Modus, auch nicht für Entwicklung (Port-Forward erreicht auch
  `127.0.0.1` im Pod). Für Entwicklung erzeugt `hack/dev-certs.sh` Zertifikate.
- Kubernetes-API für SubjectAccessReview nicht erreichbar → `Unavailable`, zählt
  nicht als Fehlversuch. Auch Streams enden dann (mit `Unavailable`).
- Client-Zertifikate 30 Tage gültig.
- Berechtigung über virtuelle Ressource `pulses.kubepulse.io`, Verb `get`, keine CRD.

## Design

### Konfiguration

| Flag | Env | Default | Bedeutung |
|---|---|---|---|
| `--tls-cert` | `KUBE_PULSE_TLS_CERT` | `/etc/kube-pulse/tls/tls.crt` | Server-Zertifikat |
| `--tls-key` | `KUBE_PULSE_TLS_KEY` | `/etc/kube-pulse/tls/tls.key` | Server-Schlüssel |
| `--client-ca` | `KUBE_PULSE_CLIENT_CA` | `/etc/kube-pulse/client-ca/ca.crt` | CA der Geräte-Zertifikate |
| `--oidc-config` | `KUBE_PULSE_OIDC_CONFIG` | `/etc/kube-pulse/oidc/issuers.yaml` | Liste der Issuer |

`issuers.yaml` (eine Datei, mehrere Issuer):

```yaml
issuers:
  - name: keycloak                     # Kurzname, Präfix für RBAC-Namen
    url: https://sso.example.org/realms/ops
    audience: kube-pulse               # Client-ID im IdP, muss in "aud" stehen
    groupsClaim: groups                # optional, Default "groups"
  - name: zitadel
    url: https://zitadel.example.org
    audience: "1234567890@kube-pulse"
    groupsClaim: "urn:zitadel:iam:org:project:roles"   # Map → Schlüssel = Rollen
```

Startprüfung: fehlende/ungültige Dateien, leere Issuer-Liste, doppelte Namen oder
URLs, Namen außerhalb `^[a-z0-9]([a-z0-9._-]{0,61}[a-z0-9])?$` oder Issuer ohne
`https://` → Agent startet nicht. Die Discovery eines Issuers läuft beim ersten
Token dieses Issuers (danach gecacht); schlägt sie fehl, höchstens ein neuer Versuch
je 30 s. Solange ein Issuer nicht erreichbar ist, werden seine Tokens mit
`Unavailable` abgelehnt (andere Issuer funktionieren).

## Nachträge aus Code- und Security-Review (2026-12-06)

- Cache- und Rate-Limit-Schlüssel ist der SHA-256-Fingerprint des Zertifikats
  (Seriennummern sind nur je CA eindeutig).
- Rate-Limit reserviert Versuche atomar (hält auch bei parallelen Aufrufen).
- Zertifikat muss EKU `clientAuth` tragen; Gültigkeit wird bei jedem Aufruf
  geprüft (Verbindungen können das Zertifikat überleben).
- Mehrere Audiences → `azp` muss die konfigurierte Audience sein.
- Keycloak-Gruppen behalten den vollen Pfad (`/team/x`).
- JWKS: eigener KeySet (go-jose prüft), Neuladen höchstens alle 30 s, außerhalb
  der Sperre, unabhängig vom Anfrage-Kontext; unbekannte `kid` bei gescheitertem
  Neuladen → `Unavailable`.
- Server: Header max. 16 KiB, max. 1024 Verbindungen gesamt und 64 je Quell-IP,
  Handshake-Timeout 5 s, `Bearer`
  case-insensitiv, Audit-Log mit Ablehnungsgrund.

### Schicht 1: TLS / mTLS

- `tls.Config{MinVersion: TLS 1.3, ClientAuth: RequireAndVerifyClientCert}`,
  Client-CA-Pool aus `--client-ca`.
- Reloader prüft Zertifikat, Schlüssel und CA alle 30 s (mtime) und lädt sie neu;
  ungültige neue Dateien werden verworfen (altes bleibt aktiv, Fehler im Log).
- Geräte-Zertifikat muss `ExtKeyUsageClientAuth` tragen und genau eine URI-SAN der
  Form `kubepulse://<issuer-name>/<sub>` (sub URL-escaped) enthalten. Ohne diese
  SAN → `PermissionDenied`.
- Server- und Client-CA sind getrennt.

### Schicht 2: OIDC-Token

- Interceptor (Unary + Stream) liest `authorization: Bearer <token>`. Fehlt es →
  `Unauthenticated`.
- Issuer wird aus dem unverifizierten `iss`-Claim nur zur **Auswahl** des Verifiers
  gelesen; unbekannter Issuer → `Unauthenticated`. Danach volle Prüfung mit go-oidc
  (Signatur via JWKS, `iss`, `aud` enthält die konfigurierte Audience, `exp`, `nbf`,
  erlaubte Algorithmen RS256/ES256).
- Fehlerhafte/abgelaufene Tokens → `Unauthenticated` mit fester Meldung.

### Schicht 3: Bindung Zertifikat ↔ Token

- `(issuer-name, sub)` aus dem Token muss gleich der URI-SAN des Zertifikats sein,
  sonst `PermissionDenied`. Eine Person kann mehrere Geräte haben (je eigenes
  Zertifikat, gleiche SAN).

### Schicht 4: RBAC

- `SubjectAccessReview` mit `user = "<issuer-name>:<sub>"`,
  `groups = ["<issuer-name>:<gruppe>", …]` und
  `resourceAttributes{group: kubepulse.io, resource: pulses, verb: get}`.
  Nicht erlaubt → `PermissionDenied`.
- Freigabe im Cluster z. B. per ClusterRole `kube-pulse-viewer` + Binding auf
  Gruppe `keycloak:kube-pulse-viewers`.

### Cache, Streams, Begrenzung

- Positive Gesamtprüfung (Schichten 2–4) wird je SHA-256(Token)+Zertifikats-Serial
  höchstens 60 s gecacht, aber nie über `exp` des Tokens hinaus. Negative Ergebnisse
  werden nicht gecacht. Der Token selbst wird nie gespeichert.
- Streams: Prüfung beim Öffnen, Nachprüfung alle 5 Minuten (ohne Cache für die
  RBAC-Prüfung), Ende spätestens bei Token-`exp` und nach höchstens 1 Stunde.
- Rate-Limit: höchstens 10 fehlgeschlagene Anmeldungen (`Unauthenticated`/
  `PermissionDenied`) je Zertifikats-Serial pro Minute, danach `ResourceExhausted`
  bis zum Ende des Fensters. `Unavailable` zählt nicht.

Reihenfolge je Aufruf: mTLS (Handshake) → Rate-Limit → Token → Bindung → RBAC → Handler.

### Grenzen des gRPC-Servers

- `MaxRecvMsgSize` 4 KiB, `MaxConcurrentStreams` 16 je Verbindung.
- Keepalive-Enforcement `MinTime` 30 s, `PermitWithoutStream` false;
  `MaxConnectionIdle` 5 min, `MaxConnectionAge` 1 h + 5 min Grace.
- Handshake-Timeout 10 s. Keine Reflection, kein Channelz.

### Audit-Log

Je Aufruf eine Zeile (slog; Erfolg info, Ablehnung warn):
`audit=true method peer cert_serial issuer sub username result duration_ms`.
Kein Token, keine Rohclaims.

### RBAC des Agenten

- `get/list/watch` auf `pods`, `nodes`.
- `create` auf `subjectaccessreviews.authorization.k8s.io`.
- Keine Lease-Rechte (Leader Election entfällt).

### Zertifikate ausstellen

- Server-Zertifikat im Cluster durch cert-manager (Doku-Beispiel).
- Client-CA-Schlüssel außerhalb des Clusters; im Cluster nur `ca.crt`.
- `hack/sign-client-csr.sh <csr> <issuer-name> <sub>`: signiert eine CSR des Geräts
  (EC P-256) mit der Client-CA, 30 Tage, nur `clientAuth`, setzt die URI-SAN.
- `hack/dev-certs.sh <dir>`: erzeugt für lokale Tests Server-CA/-Zertifikat,
  Client-CA und ein Test-Gerätezertifikat außerhalb des Repos.

### Code-Änderungen

- `internal/config`: neue Flags, Validierung.
- `internal/server`: `Serve` mit Optionen (TLS, Interceptors, Grenzen);
  neue Dateien für TLS-Reloader, Authentifizierung, Audit.
- neues Paket `internal/auth` (OIDC-Verifier je Issuer, Bindung, SAR, Cache,
  Rate-Limit) mit schmalen Interfaces, damit Tests ohne echten IdP auskommen.
- `internal/agent`: verdrahtet alles mit dem vorhandenen Clientset.
- Doku: README, `docs/security-grpc.md` (Betrieb: IdP-Client anlegen, RBAC-Beispiel,
  Zertifikate), ADR-002.

### Tests (je Verhalten einer, erst rot, dann grün)

Mit echtem TLS über Loopback, Test-Zertifikaten aus Go-Code, einem In-Process-OIDC-
Testanbieter (`httptest`, eigener Schlüssel, Discovery + JWKS) und fake-Clientset
mit Reactor für SubjectAccessReview:

1. Ohne Client-Zertifikat schlägt der Handshake fehl.
2. Client-Zertifikat einer fremden CA wird abgelehnt.
3. Gültiges Zertifikat, kein Token → `Unauthenticated`.
4. Token mit falscher Audience, falschem Issuer, abgelaufen oder falsch signiert →
   `Unauthenticated`.
5. Token einer anderen Person als im Zertifikat → `PermissionDenied`.
6. Gültiges Token ohne RBAC-Recht → `PermissionDenied`.
7. Zertifikat + passendes Token + Recht → Puls (Unary und Stream).
8. Stream endet, wenn bei der Nachprüfung das Recht entzogen wurde.
9. SubjectAccessReview nicht erreichbar → `Unavailable`, kein Fehlversuch.
10. Nach 10 Fehlversuchen → `ResourceExhausted`.
11. Agent startet nicht ohne TLS-/CA-/OIDC-Konfiguration.
12. Zertifikatswechsel zur Laufzeit wird übernommen.
13. Audit-Log enthält Identität und Ergebnis, aber nie den Token.

## Für den Umsetzenden offen

- Paket-/Dateiaufteilung, Namen.
- Umsetzung des Rate-Limits und der Stream-Nachprüfung.
- Format der Testhilfen.
