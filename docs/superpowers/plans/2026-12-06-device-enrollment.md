# Geräte-Anmeldung (Enrollment) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Nach einem frischen OIDC-Login holt sich ein Gerät beim Agenten ein 30-Tage-Zertifikat (über eine Zwischen-CA) und nutzt damit die Puls-API; bewiesen mit Dev-Keycloak und CLI.

**Architecture:** `internal/auth` liefert `auth_time`/`acr`; neues Paket `internal/enroll` (CSR prüfen, signieren, Service mit Limits und Audit); `internal/server` bekommt einen zweiten Listener ohne Client-Zertifikat und verlangt an der Puls-API eine Kette mit Zwischen-CA; Agent verdrahtet; CLI `cmd/kubepulse`; Dev-Keycloak per Docker Compose.

**Tech Stack:** Go 1.26, grpc-go, `crypto/x509`, go-oidc, `golang.org/x/oauth2` (bereits indirekt vorhanden), Keycloak (Docker).

**Spec:** `docs/superpowers/specs/2026-12-06-device-enrollment-design.md`

## Global Constraints

- Frischer Login: `now − auth_time ≤ 5 min` (+30 s Toleranz) nur für Enrollment; Puls-API unverändert.
- Geräte-Zertifikat: EC P-256, 30 Tage (max. bis NotAfter der Zwischen-CA), nur `clientAuth`, `digitalSignature`, CA:false, Serial 128 Bit zufällig, NotBefore −1 min, SAN **nur** `kubepulse://<issuer>/<url.PathEscape(sub)>` aus dem Token.
- CSR: DER ≤ 4 KiB, Signatur gültig, nur EC P-256; Namen/Erweiterungen der CSR werden ignoriert.
- Zwischen-CA: 90 Tage, pathlen 0, keyUsage certSign, extKeyUsage clientAuth, PermittedURIDomains = Issuer-Namen.
- Puls-API: verifizierte Kette muss ≥ 3 Zertifikate haben (Blatt, Zwischen-CA, Root).
- Limits Enrollment: 10 je Person/Stunde (je Replika), 30 Aufrufe je IP/Minute, Verbindungen je IP wie `--max-conns-per-ip`, nur Unary.
- Status: `Unauthenticated` (kein/ungültiges/nicht frisches Token, Meldung „fresh login required“ bei Frische), `PermissionDenied` (RBAC, `acr`), `InvalidArgument` (CSR), `ResourceExhausted`, `Unavailable`.
- Flags: `--enroll-addr` (`:9443`), `--enroll-ca-cert`, `--enroll-ca-key`, `--enroll-rate-per-ip` (30), `--oidc-ca` (leer = System-CAs). Ohne Enrollment-CA-Dateien kein Enrollment-Listener (Log-Hinweis).
- Keine Tokens/Schlüssel in Logs; Tests nie gegen den aktiven kubectl-Kontext.

## Review Focus

- CSR mit fremdem SAN, `IsCA`-Wunsch, zusätzlicher EKU `serverAuth` → Zertifikat trägt nur das Festgelegte (Task 3: `TestSignIgnoresCSRRequests`).
- Token per Refresh (altes `auth_time`) → „fresh login required“ (Task 4: `TestEnrollRejectsStaleLogin`).
- Zwischen-CA abgelaufen/kurz vor Ablauf → NotAfter gekappt, abgelaufen → `Unavailable` (Task 3: `TestSignCapsAtCAExpiry`, `TestSignExpiredCA`).
- Zertifikat für Issuer-Namen außerhalb der Name-Constraints → Puls-API-Handshake scheitert (Task 2: `TestNameConstraintsRejectForeignIssuer`).
- Große/kaputte Anfragen am offenen Port 9443 ohne Client-Zertifikat → Grenzen greifen, Puls-API bleibt hart mTLS (Task 5: `TestEnrollListenerNoClientCertPulseStillMTLS`).

---

### Task 1: `auth_time`/`acr` und `enrollAcr`

**Files:** Modify `internal/auth/oidc.go`, `internal/auth/issuers.go`; Test `internal/auth/oidc_test.go`, `issuers_test.go`.

**Interfaces – Produces:**
- `TokenIdentity` + `AuthTime time.Time`, `ACR string`.
- `IssuerConfig` + `EnrollACR []string` (`json:"enrollAcr"`).
- `func (v *Verifier) Issuer(name string) (IssuerConfig, bool)`.
- `func RequireFreshLogin(id TokenIdentity, now time.Time, maxAge time.Duration) error` → `ErrUnauthenticated` (wrapped „fresh login required“).
- `func RequireACR(id TokenIdentity, allowed []string) error` → nil wenn `allowed` leer oder `id.ACR` enthalten, sonst `ErrPermissionDenied`.

- [ ] Tests: `TestVerifyReadsAuthTimeAndACR`, `TestRequireFreshLogin` (Tabelle: 1 min ok, 5 min 20 s ok, 6 min nein, fehlend nein, Zukunft > 30 s nein), `TestRequireACR`, `TestLoadIssuersEnrollAcr`.
- [ ] rot → umsetzen → grün → Commit `feat(auth): auth_time, acr and per-issuer enrollAcr`.

### Task 2: Root/Zwischen-CA-Kette und Puls-API-Pflicht

**Files:** Modify `internal/auth/authtest/certs.go`, `internal/server/tls.go`; Test `internal/server/secure_test.go`, `internal/auth/cert_test.go`.

**Interfaces – Produces:**
- `authtest.PKI`: Root + `Intermediate` (pathlen 0, clientAuth, PermittedURIDomains je Konstruktor-Parameter); `ClientCert` stellt ab jetzt über die Zwischen-CA aus und liefert `tls.Certificate` mit Kette; `ClientCertFromRoot(t, issuer, sub)` (direkt von Root, für Ablehnungstest); `IntermediateCA() (cert *x509.Certificate, key crypto.Signer)`; `ClientCA()` = Root-PEM.
- `tls.go`: `VerifyConnection` lehnt verifizierte Ketten mit < 3 Zertifikaten ab.

- [ ] Tests: `TestDirectRootSignedDeviceCertRejected`, `TestNameConstraintsRejectForeignIssuer` (Zertifikat für `evil` von Zwischen-CA mit Constraints `kc`), bestehende Tests grün mit Kette.
- [ ] rot → umsetzen → grün → Commit `feat(server): require device certs issued by an intermediate CA`.

### Task 3: CSR prüfen und signieren

**Files:** Create `internal/enroll/signer.go`; Test `internal/enroll/signer_test.go`.

**Interfaces – Produces:**
- `type Signer struct{…}`; `func NewSigner(caCert *x509.Certificate, caKey crypto.Signer, now func() time.Time) *Signer`; `func LoadSigner(certFile, keyFile string) (*Signer, error)`.
- `func (s *Signer) Sign(csrDER []byte, issuer, subject string) (chain [][]byte, notAfter time.Time, err error)`; Fehler `ErrInvalidCSR` (→ InvalidArgument), `ErrCAExpired` (→ Unavailable).

- [ ] Tests: `TestSignValid` (SAN, EKU, KeyUsage, Laufzeit 30 d, Serial ≥ 120 Bit, Kette verifiziert gegen Root mit `ExtKeyUsageClientAuth`), `TestSignIgnoresCSRRequests`, `TestSignRejectsBadCSR` (RSA, P-384, kaputte Signatur, > 4 KiB, Müll), `TestSignCapsAtCAExpiry`, `TestSignExpiredCA`, `TestSignedCertWorksWithIdentityFromCert` (Round-trip mit `auth.IdentityFromCert`, sub mit Sonderzeichen).
- [ ] rot → umsetzen → grün → Commit `feat(enroll): CSR validation and device certificate signing`.

### Task 4: `EnrollService`

**Files:** Create `proto/kubepulse/v1/enroll.proto`, `gen/kubepulse/v1/enroll*.pb.go` (`make proto`), `internal/enroll/service.go`; Test `internal/enroll/service_test.go`.

**Interfaces:**
- Consumes: `auth.TokenVerifier` (+ `Issuer(name)`), `auth.Authorizer`, `*Signer`.
- Produces: `func NewService(v Verifier, a auth.Authorizer, s *Signer, logger *slog.Logger, now func() time.Time, ratePerIP int) *Service` (implementiert `EnrollServiceServer`), wobei `type Verifier interface { auth.TokenVerifier; Issuer(string) (auth.IssuerConfig, bool) }`.

- [ ] Tests (fake Verifier/Authorizer, peer-Kontext für IP): `TestEnrollIssuesCertificate`, `TestEnrollRejectsStaleLogin`, `TestEnrollACR`, `TestEnrollNoTokenOrBadToken`, `TestEnrollRBACDenied`, `TestEnrollPerPersonLimit` (11. → ResourceExhausted, nach 1 h ok), `TestEnrollPerIPLimit`, `TestEnrollInvalidCSR`, `TestEnrollUnavailable` (SAR/IdP), `TestEnrollAuditNoSecrets`.
- [ ] rot → umsetzen → grün → Commit `feat(enroll): EnrollService with fresh-login, RBAC, limits and audit`.

### Task 5: Enrollment-Listener, Flags, Agent

**Files:** Modify `internal/server/server.go` (+ `ServeEnroll`), `internal/config/config.go`, `internal/agent/agent.go`, `internal/auth/oidc.go` (`--oidc-ca` via `*http.Client`); Tests `internal/server/enroll_listener_test.go`, `internal/config/config_test.go`, `internal/agent/agent_test.go`.

**Interfaces – Produces:** `func ServeEnroll(ctx context.Context, lis net.Listener, svc kubepulsev1.EnrollServiceServer, tlsCfg *tls.Config, maxConnsPerIP int) error` (Server-TLS ohne Client-Zertifikat, gleiche Grenzen, nur Unary); `CertReloader.ServerOnlyTLSConfig() *tls.Config`.

- [ ] Tests: `TestEnrollListenerNoClientCertPulseStillMTLS`, `TestAgentWithoutEnrollCAHasNoEnrollListener`, `TestAgentEnrollEndToEnd` (fake IdP aus authtest mit `auth_time`: enroll → GetPulse mit neuer Kette ok), Config-Tests für neue Flags/Env.
- [ ] rot → umsetzen → grün → Commit `feat(agent): enrollment listener on :9443`.

### Task 6: Skripte

**Files:** Create `hack/issue-enrollment-ca.sh`; Modify `hack/dev-certs.sh`, `hack/sign-client-csr.sh`.

- [ ] `issue-enrollment-ca.sh <root.crt> <root.key> <out-dir> <issuer>…` (Name-Constraints `permitted;URI:<issuer>` je Issuer, 90 d, pathlen 0, EKU clientAuth); `dev-certs.sh` erzeugt Root + Zwischen-CA (`dev`, `keycloak`) + Gerät über Zwischen-CA; `sign-client-csr.sh` akzeptiert nur noch eine Zwischen-CA (prüft `pathlen`/`CA:TRUE` + Aussteller ≠ selbst) und hängt die Kette an.
- [ ] Prüfen: `shellcheck`; erzeugte Kette mit `openssl verify -CAfile root -untrusted intermediate device`; ein Agent-Test lädt die Skript-Ausgabe (`TestDevCertsScriptOutputAccepted`, übersprungen ohne `openssl`).
- [ ] Commit `feat(hack): intermediate enrollment CA scripts`.

### Task 7: Dev-Keycloak

**Files:** Create `hack/dev/keycloak/compose.yaml`, `kube-pulse-realm.json`, `.env.example`, `README.md`; Modify `.gitignore` (`hack/dev/keycloak/.env`, `hack/dev/keycloak/certs/`).

- [ ] Keycloak fest gepinnt (aktuelle stabile Version, Digest), HTTPS auf `127.0.0.1:8443` mit Zertifikat aus `dev-certs.sh`; Realm `kube-pulse`: Client `kube-pulse` (public, PKCE S256, Redirect `http://127.0.0.1/*`, Direct-Access-Grants **nur** für e2e an), Audience-Mapper, Group-Mapper voller Pfad, Gruppe `/kube-pulse-viewers`, Nutzer `alice` (Mitglied), `bob`.
- [ ] Prüfen: `docker compose up -d`, Discovery erreichbar, Token für `alice` enthält `aud`, `groups=["/kube-pulse-viewers"]`, `auth_time`. Commit `chore(dev): local Keycloak with kube-pulse realm`.

### Task 8: CLI `kubepulse`

**Files:** Create `cmd/kubepulse/main.go`, `internal/cli/{login,store,enroll,pulse}.go`; Tests `internal/cli/*_test.go`.

**Interfaces – Produces:** Befehle `login [--fresh] --issuer --client-id`, `enroll --addr`, `get --addr`, `watch --addr`; Ablage `~/.config/kubepulse/` (0700/0600): `token.json`, `device.key`, `device-chain.pem`, `ca.pem` (Server-CA, per `--server-ca`).

- [ ] Tests: `TestLoginPKCELoopback` (authtest-Provider mit Authorize/Token-Endpunkt: PKCE S256, `state` geprüft, Redirect nur 127.0.0.1), `TestTokenRefreshBeforeExpiry`, `TestStoreFilePermissions`, `TestEnrollUsesFreshLogin` (ohne frisches Token → Login mit `prompt=login&max_age=0`).
- [ ] rot → umsetzen → grün → Commit `feat(cli): kubepulse login, enroll, get, watch`.

### Task 9: Ende-zu-Ende + Doku

**Files:** Create `test/e2e/enroll_test.go` (`//go:build e2e`), `docs/adr/003-device-enrollment.md`; Modify `docs/security-grpc.md`, `README.md`, `deploy/examples/rbac.yaml` (Port-Hinweis).

- [ ] e2e (`KUBE_PULSE_E2E_KUBECONFIG`, Dev-Keycloak läuft): Agent lokal starten, `alice` per Password-Grant (frisch) → enroll → GetPulse ok; `bob` → PermissionDenied beim Enroll; alice-Zertifikat + bob-Token → PermissionDenied. Die Frische-Regel (altes `auth_time`, Refresh) ist mit echtem Keycloak nur mit Wartezeit prüfbar und deshalb über Unit-Tests (Task 1, 4) abgedeckt – im e2e bewusst nicht.
- [ ] Lauf gegen `docker-lab`, danach Cluster und Keycloak stoppen.
- [ ] Doku: Enrollment-Ablauf, Zwischen-CA ausstellen/erneuern (alle ~60 d), Frische-Pflicht und `enrollAcr`, Port 9443, Übergang von v0.1.0-Zertifikaten; ADR-003.
- [ ] Volle Suite, `govulncheck`, `gitleaks`, Commit `docs: device enrollment operations and ADR-003`.
