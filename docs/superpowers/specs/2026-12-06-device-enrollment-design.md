# Design: Geräte-Anmeldung (Enrollment) nach OIDC-Login + Dev-Keycloak + CLI

Stand: 2026-12-06 · Status: von Marco freigegeben, umgesetzt (M8)
Baut auf: `2026-12-06-grpc-security-design.md` (v0.1.0, ADR-002)

## Absicht und Warum

Seit v0.1.0 braucht jeder Aufruf der Puls-API ein Geräte-Zertifikat der Client-CA
**und** ein OIDC-Token derselben Person. Zertifikate stellt bisher nur Marco per
Skript mit der Offline-CA aus – für jedes Gerät, alle 30 Tage. Für eine App ist
das im Alltag nicht tragbar und würde zu längeren Laufzeiten verleiten.

Ziel: Die App meldet sich per OIDC an und holt sich ihr Geräte-Zertifikat selbst
beim Agenten – ohne dass die Sicherheit von v0.1.0 sinkt. Vor der ersten App
beweist ein Kommandozeilen-Werkzeug gegen ein lokales Keycloak den ganzen Ablauf.

Entscheidungen Marco (2026-12-06):
- **Variante B** – automatische Anmeldung über eine Zwischen-CA im Cluster; die
  Root-CA bleibt offline.
- **Nur frischer, interaktiver Login** darf ein Gerät anmelden (Schutz gegen
  gestohlene Tokens), **MFA-Pflicht (`acr`) als optionaler Schalter je Issuer**.

## Ziele

1. Neuer gRPC-Dienst `EnrollService.EnrollDevice`: nimmt eine CSR + OIDC-Token,
   liefert ein 30-Tage-Geräte-Zertifikat (mit Kette) für **genau die Person im
   Token**.
2. Root-CA offline; im Cluster nur eine Zwischen-CA (90 Tage) mit technischen
   Grenzen (pathlen 0, nur `clientAuth`, Name-Constraints auf die Issuer).
3. Lokales Keycloak (Docker) mit fertig importiertem Realm für Entwicklung/Tests.
4. CLI `kubepulse` (`login`, `enroll`, `get`, `watch`) als Referenz-Client und
   Ende-zu-Ende-Test gegen `docker-lab`.

## Nicht-Ziele

- Die iOS-/Android-App selbst (nächster Schritt; nutzt denselben Ablauf).
- Widerruf einzelner Geräte-Zertifikate (weiter: kurze Laufzeit + Person im IdP
  bzw. RBAC sperren).
- Liste/Verwaltung der Geräte einer Person.
- Betrieb von Keycloak/Zitadel selbst (nur Dev-Instanz).

## Anti-Ziele

- Ein Weg, ein Zertifikat für eine **andere** Person zu bekommen als die im Token.
- Der Root-CA-Schlüssel im Cluster oder im Repo.
- Ein Anmelde-Endpunkt, der ohne gültiges Token und RBAC-Recht irgendetwas signiert.
- Die Puls-API verliert ihre harte mTLS-Pflicht im Handshake.

## Rahmenbedingungen

- Go 1.26, bestehende Pakete `internal/auth`, `internal/server`; keine neue
  Kryptobibliothek (nur `crypto/x509`).
- Identität = (Issuer-Kurzname, `sub`); SAN `kubepulse://<issuer>/<sub>` (unverändert).
- Tests nie gegen den aktiven kubectl-Kontext; Integration gegen `docker-lab`.

## Ansätze (gewählt: B)

| | Ablauf | Abwägung |
|---|---|---|
| A | App zeigt CSR, Marco signiert offline | maximal sicher, im Alltag untragbar |
| **B** | Agent signiert nach frischem Login mit Zwischen-CA | bequem; Cluster-Kompromittierung erlaubt Zertifikate, die aber nur mit dem Token derselben Person nutzbar sind; ein gestohlenes Token reicht nur innerhalb von 5 min nach einem echten Login (optional zusätzlich MFA) |
| C | App ohne Geräte-Zertifikat | widerspricht „Sicherheit zuerst“, verworfen |

## Design

### PKI

```
Root-CA (offline, z. B. 10 Jahre, nur certSign)
 └─ Enrollment-CA (im Cluster als Secret, 90 Tage)
      pathlen:0, keyUsage certSign, extKeyUsage clientAuth,
      Name-Constraints: permitted URI domains = konfigurierte Issuer-Namen
       └─ Geräte-Zertifikat (30 Tage, EC P-256, clientAuth,
          SAN URI kubepulse://<issuer>/<sub>)
```

- `--client-ca` enthält künftig die **Root-CA**. Das Gerät präsentiert Blatt +
  Zwischen-CA; Go prüft die Kette über die mitgesendete Zwischen-CA.
- ~~Bestehende, direkt signierte Zertifikate bleiben im Übergang gültig.~~
  Geändert in der Umsetzung (siehe Nachtrag): Sie werden sofort abgelehnt.
- Skript `hack/issue-enrollment-ca.sh <root.crt> <root.key> <issuer-name>…`
  erzeugt Schlüssel + CSR der Zwischen-CA lokal, signiert sie mit der Root-CA
  (90 Tage, Constraints wie oben) und gibt `enroll-ca.crt/.key` für das Secret aus.
  Erneuerung alle ~60 Tage durch Marco (Erinnerung im Betriebsdoku).

### Dienst und Port

- **Eigener Listener** `--enroll-addr` (Default `:9443`), nur Server-TLS (TLS 1.3,
  gleiches Server-Zertifikat, **kein** Client-Zertifikat verlangt), nur
  `EnrollService` registriert. Die Puls-API auf `:9090` bleibt unverändert hart
  mTLS. Grund: Ein gemeinsamer Port müsste Client-Zertifikate optional machen –
  das schwächt die Puls-API.
- Ohne `--enroll-ca-cert/--enroll-ca-key` startet der Enrollment-Listener nicht
  (Agent läuft dann wie v0.1.0 nur mit manueller Ausstellung) – Log-Hinweis.

### Protobuf

```proto
service EnrollService {
  // EnrollDevice signs a device certificate for the caller identified by the
  // OIDC bearer token. Requires RBAC get on kubepulse.io/pulses.
  rpc EnrollDevice(EnrollDeviceRequest) returns (EnrollDeviceResponse);
}
message EnrollDeviceRequest  { bytes csr_der = 1; }   // PKCS#10, EC P-256
message EnrollDeviceResponse {
  repeated bytes certificate_chain_der = 1;           // [leaf, enrollment CA]
  google.protobuf.Timestamp not_after = 2;
}
```

### Ablauf `EnrollDevice`

1. Rate-Limit je Quell-IP (vor allem anderen).
2. Token aus `authorization: Bearer` → `auth.Verifier.Verify` (wie Puls-API).
3. **Frischer Login:** Das Token braucht `auth_time`, und `jetzt − auth_time ≤ 5 min`
   (Toleranz 30 s Uhrenabweichung). Fehlt `auth_time` oder ist der Login älter →
   `Unauthenticated` mit der festen Meldung „fresh login required“, damit die App
   den Login (mit `prompt=login`/`max_age=0`) neu startet. Per Refresh erneuerte
   Tokens tragen das alte `auth_time` und reichen damit nicht.
   **Optional je Issuer:** `enrollAcr: [<werte>]` in `issuers.yaml`; ist es gesetzt,
   muss der `acr`-Claim einer dieser Werte sein (z. B. Keycloak-Step-up mit MFA),
   sonst `PermissionDenied` „stronger authentication required“.
4. RBAC per SubjectAccessReview `get kubepulse.io/pulses` (wer lesen darf, darf
   ein Gerät anmelden).
5. Rate-Limit je Person (`issuer:sub`): höchstens 10 Anmeldungen pro Stunde.
6. CSR prüfen: DER-Größe ≤ 4 KiB, Signatur gültig, Schlüssel **EC P-256**.
   Alle in der CSR gewünschten Namen/Erweiterungen werden **ignoriert**.
7. Zertifikat bauen: SAN ausschließlich aus dem Token (`kubepulse://<issuer>/<url-escaped sub>`),
   EKU nur `clientAuth`, keyUsage `digitalSignature`, CA:false, Seriennummer
   128 Bit zufällig, NotBefore = jetzt − 1 min, NotAfter = min(jetzt + 30 Tage,
   NotAfter der Zwischen-CA).
8. Audit-Log: Person, Seriennummer, Fingerprint, Laufzeit, Peer-IP.

Fehler (feste Meldungen wie bisher): kein/ungültiges Token → `Unauthenticated`;
RBAC nein → `PermissionDenied`; ungültige CSR → `InvalidArgument`; Rate-Limit →
`ResourceExhausted`; IdP/Kubernetes nicht erreichbar → `Unavailable`.

Erneuerung: Die App ruft `EnrollDevice` vor Ablauf (z. B. ab Tag 20) erneut auf,
mit neuem Schlüssel oder demselben. Wegen der Frische-Pflicht heißt das: einmal
im Monat neu anmelden (bei Keycloak mit aktiver SSO-Sitzung ggf. nur ein Tippen).
Für die Puls-API selbst reicht weiter ein per Refresh erneuertes Token.

### Grenzen des Enrollment-Listeners

Wie Puls-API (Header 16 KiB, Nachricht 4 KiB, Verbindungen je IP,
Handshake 5 s), zusätzlich nur Unary, kein Streaming.

### Dev-Keycloak (`hack/dev/keycloak/`)

- `docker compose` mit Keycloak (feste Version), Realm-Import
  `kube-pulse-realm.json`: Public Client `kube-pulse` (PKCE S256 Pflicht,
  Redirect `http://127.0.0.1/*` für die CLI nach RFC 8252), Audience-Mapper,
  Group-Mapper (voller Pfad), Gruppe `/kube-pulse-viewers`, Testnutzer
  `alice` (Mitglied) und `bob` (kein Mitglied). Passwörter nur für Dev, aus `.env`
  (nicht im Repo; `.env.example` im Repo).
- HTTPS für den Issuer: lokales Zertifikat aus `hack/dev-certs.sh` erweitert um
  `localhost`-Server für Keycloak; Agent bekommt die Dev-CA per
  `--oidc-ca` (neues optionales Flag, Default leer = System-CAs).

### CLI `cmd/kubepulse`

- `login --issuer <url> --client-id kube-pulse [--fresh]`: Authorization Code + PKCE über
  System-Browser und Loopback-Redirect auf `127.0.0.1:<zufälliger Port>`
  (RFC 8252); `--fresh` erzwingt eine neue Anmeldung (`prompt=login`, `max_age=0`)
  und wird von `enroll` automatisch genutzt; speichert Access/Refresh-Token in `~/.config/kubepulse/` (0600).
- `enroll --addr host:9443`: erzeugt EC-P-256-Schlüssel (Datei 0600 – nur Dev;
  auf Handys Secure Enclave/Keystore), sendet CSR, speichert Kette.
- `get` / `watch --addr host:9090`: mTLS mit Gerät + Bearer-Token, erneuert das
  Token per Refresh automatisch.
- Dient als Referenz für die App-Teams und als Ende-zu-Ende-Test.

### Ende-zu-Ende-Test (Build-Tag `e2e`)

Startet Dev-Keycloak, Agent lokal gegen `docker-lab` (eigene kubeconfig), wendet
`deploy/examples/rbac.yaml`-Variante an, loggt `alice` per Resource-Owner-Password
(nur im Test-Realm aktiviert) ein, `enroll` → `get` liefert Puls; `bob` →
`PermissionDenied` beim Enroll; Zertifikat von `alice` + Token von `bob` →
`PermissionDenied` an der Puls-API.

### Code-Änderungen (Überblick)

- `proto/kubepulse/v1/enroll.proto`, `gen/…`.
- `internal/enroll/` (CSR-Prüfung, Signieren, Rate-Limit je Person, Service).
- `internal/server`: zweiter Listener mit Server-TLS ohne Client-Zertifikat.
- `internal/auth`: `TokenIdentity` um `AuthTime`, `ACR` erweitern; `IssuerConfig` um `EnrollACR`.
- `internal/config` + `internal/agent`: Flags `--enroll-addr`, `--enroll-ca-cert`,
  `--enroll-ca-key`, `--oidc-ca`.
- `hack/issue-enrollment-ca.sh`, `hack/dev/keycloak/…`, `cmd/kubepulse/`.
- Doku: `docs/security-grpc.md` (Enrollment, Zwischen-CA-Erneuerung),
  ADR-003 „Automatische Geräte-Anmeldung über Zwischen-CA“.

### Tests (je Verhalten einer, erst rot, dann grün)

1. Gültiges Token + RBAC + CSR → Zertifikat mit SAN aus dem Token, 30 Tage,
   nur clientAuth, Kette verifizierbar gegen Root.
2. CSR mit fremdem SAN / zusätzlichen Erweiterungen → werden ignoriert.
3. RSA-Schlüssel, P-384, kaputte Signatur, > 4 KiB → `InvalidArgument`.
4. Kein/ungültiges Token → `Unauthenticated`; ohne RBAC → `PermissionDenied`.
5. 11. Anmeldung derselben Person in einer Stunde → `ResourceExhausted`.
6. NotAfter nie über die Zwischen-CA hinaus.
7. Puls-API akzeptiert ein so ausgestelltes Zertifikat (Kette Root → Zwischen-CA).
8. Zwischen-CA mit Name-Constraints: Zertifikat für fremden Issuer-Namen wird
   bei der Kettenprüfung abgelehnt.
9. Enrollment-Listener verlangt kein Client-Zertifikat, Puls-Listener weiter schon.
10. Ohne Enrollment-CA-Dateien startet der Agent, der Enrollment-Listener nicht.
11. Audit-Log enthält Person und Seriennummer, nie Token oder Schlüssel.
12. CLI: PKCE-Login gegen Test-IdP, Token-Refresh vor Ablauf.
13. Token mit `auth_time` älter als 5 min, ohne `auth_time` oder aus Refresh →
    `Unauthenticated` „fresh login required“; frischer Login → Zertifikat.
14. `enrollAcr` gesetzt: falscher/fehlender `acr` → `PermissionDenied`, passender → ok.
15. Puls-API akzeptiert weiter Tokens mit altem `auth_time` (Frische nur fürs Enrollment).

## Festlegungen des Umsetzers (aus dem Builder-Check, korrigierbar)

- **Root-CA:** Die bisherige Client-CA wird zur Root-CA. Sie signiert ab jetzt
  **nur noch Zwischen-CAs** (`hack/issue-enrollment-ca.sh`). `sign-client-csr.sh`
  signiert Geräte nur noch mit einer Zwischen-CA (für Notfälle/Dev).
  `dev-certs.sh` erzeugt Root + Zwischen-CA. Der Agent lehnt Ketten ohne
  Zwischen-CA ab (Kettenlänge ≥ 3, Test) – **ab dem Upgrade sofort**; Geräte aus
  v0.1.0 müssen sich neu anmelden (es gibt noch keine produktiven Geräte).
- **Rate-Limit je Person gilt je Replika** (bei N Replikas also bis N×10 pro
  Stunde). Ein clusterweiter Zähler bräuchte Schreibrechte und gemeinsamen
  Zustand – das widerspricht „Agent nur lesend“. Ausgleich: Audit-Log je
  Ausstellung; dokumentiert in ADR-003.
- **Limit je Quell-IP am Enrollment-Port:** wie Puls-API Verbindungen je IP
  (`--max-conns-per-ip`) plus höchstens 30 Anmelde-Aufrufe je IP und Minute
  (`--enroll-rate-per-ip`). Hinter einem Load Balancer ohne Client-IP-Erhalt gilt
  der Hinweis aus `docs/security-grpc.md`. Port 9443 hängt am selben Service wie
  9090.

## Nachtrag aus der Umsetzung

- v0.1.0-Zertifikate werden sofort abgelehnt (keine Übergangsfrist): Eine
  Ausnahme für 2er-Ketten würde die Zwischen-CA-Pflicht aushebeln; produktive
  Geräte gibt es noch nicht.
- Reviews: Limiter-Tabellen räumen Platz statt neue Clients abzulehnen
  (IPv6 je /48 beim Anmelde-Limit); CLI ignoriert gefälschte Rückrufe, verlangt
  https-Issuer; `watch` erneuert Token und verbindet neu; `enroll` startet den
  frischen Login auch ohne Sitzung. Offen für später: Sperrliste einzelner
  Geräte-Seriennummern.

- Keycloak setzt `auth_time` im Access-Token nicht von selbst. Der Dev-Realm hat
  deshalb einen eigenen Mapper (User-Session-Note `AUTH_TIME`), und die
  Betriebsdoku verlangt ihn auch für produktive Realms.
- Mit dem Passwort-Grant gibt es kein `auth_time`. Der Dev-Realm erlaubt ihn
  deshalb nicht; der e2e-Test füllt das echte Login-Formular aus (wie ein
  Mensch im Browser).

## Für den Umsetzenden offen

- Paketaufteilung, Namen, Struktur der CLI.
- Keycloak-Version (aktuelle stabile, fest gepinnt).
- Format der gespeicherten CLI-Dateien.
