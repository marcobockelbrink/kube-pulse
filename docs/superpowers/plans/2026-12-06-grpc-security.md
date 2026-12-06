# gRPC-Absicherung (mTLS + OIDC + RBAC) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Die PulseService-API nimmt nur noch Aufrufe an, die mTLS mit Geräte-Zertifikat, ein gültiges OIDC-Token derselben Person und eine RBAC-Freigabe mitbringen.

**Architecture:** Neues Paket `internal/auth` (Issuer-Konfiguration, OIDC-Prüfung je Issuer mit go-oidc, Zertifikats-Identität, SubjectAccessReview, Cache und Rate-Limit hinter einem `Authenticator`). `internal/server` bekommt TLS-Reloader, Interceptors, Audit und Server-Grenzen. `internal/config`/`internal/agent` verdrahten alles; ohne vollständige Sicherheitskonfiguration startet der Agent nicht.

**Tech Stack:** Go 1.26, grpc-go v1.85, client-go v0.37, `github.com/coreos/go-oidc/v3` v3.22.0, `crypto/tls`, `crypto/x509`.

**Spec:** `docs/superpowers/specs/2026-12-06-grpc-security-design.md`

## Global Constraints

- TLS 1.3 minimum; `tls.RequireAndVerifyClientCert`; kein Klartext-Modus, kein Auth-aus-Schalter.
- Identität = `(issuer-name, sub)`; URI-SAN-Format `kubepulse://<issuer-name>/<url.PathEscape(sub)>`, genau eine solche SAN.
- RBAC: `SubjectAccessReview` user `<issuer-name>:<sub>`, groups `<issuer-name>:<gruppe>`, `group=kubepulse.io resource=pulses verb=get`, clusterweit.
- Status-Codes: kein/ungültiges Token → `Unauthenticated`; Bindung falsch, SAN fehlt, RBAC nein → `PermissionDenied`; IdP-Discovery/SAR nicht erreichbar → `Unavailable` (zählt nicht als Fehlversuch); Rate-Limit → `ResourceExhausted`. Feste Meldungstexte, keine Details.
- Cache positiv max. 60 s und nie über Token-`exp`, Schlüssel SHA-256(Token)+Zertifikats-Serial; keine negativen Einträge; Token nie gespeichert oder geloggt.
- Streams: Nachprüfung alle 5 min ohne Cache, Ende bei `exp`, max. 1 h.
- Rate-Limit: 10 Fehlversuche je Zertifikats-Serial pro Minute.
- Server-Grenzen: MaxRecvMsgSize 4096, MaxConcurrentStreams 16, Keepalive MinTime 30 s / PermitWithoutStream false, MaxConnectionIdle 5 min, MaxConnectionAge 1 h + Grace 5 min, ConnectionTimeout 10 s.
- Erlaubte JWT-Algorithmen: RS256, ES256.
- Reloader: Dateien alle 30 s per mtime prüfen; ungültige neue Dateien verwerfen.
- Tests nie gegen den aktuellen kubectl-Kontext; Integration nur mit `--context admin@docker-lab` (Build-Tag `integration`).

## Review Focus

- Token mit `alg: none` oder HS256 (mit öffentlichem Schlüssel als HMAC-Secret) → muss `Unauthenticated` sein (Task 1: `TestVerifyRejectsWrongAlgorithms`).
- `sub` mit Sonderzeichen (`/`, `#`, Leerzeichen) in der SAN → Bindung funktioniert und ist nicht verwechselbar (Task 2: `TestIdentityFromCertEscapedSub`).
- Zertifikat mit zwei `kubepulse://`-SANs (Versuch, mehrere Personen zu vertreten) → `PermissionDenied` (Task 2: `TestIdentityFromCertRejectsMultipleSANs`).
- Token läuft während eines offenen Streams ab, vor der 5-min-Nachprüfung → Stream endet bei `exp` (Task 5: `TestStreamEndsAtTokenExpiry`).
- Ein Issuer ist beim Start nicht erreichbar → Agent startet trotzdem, Tokens dieses Issuers → `Unavailable`, andere Issuer funktionieren (Task 1: `TestVerifyIssuerDiscoveryUnavailable`).

---

### Task 1: Issuer-Konfiguration und OIDC-Prüfung

**Files:**
- Create: `internal/auth/issuers.go`, `internal/auth/oidc.go`, `internal/auth/errors.go`
- Create: `internal/auth/authtest/provider.go` (Test-OIDC-Anbieter, auch von Task 5 genutzt)
- Test: `internal/auth/issuers_test.go`, `internal/auth/oidc_test.go`
- Modify: `go.mod`/`go.sum` (`github.com/coreos/go-oidc/v3@v3.22.0`)

**Interfaces:**
- Produces:
  - `type IssuerConfig struct { Name, URL, Audience, GroupsClaim string }` (yaml-Tags `name,url,audience,groupsClaim`; Default GroupsClaim `"groups"`)
  - `func LoadIssuers(path string) ([]IssuerConfig, error)` – Fehler bei leerer Liste, doppelten Namen, URL ohne `https://`, leerem Name/Audience.
  - `type TokenIdentity struct { Issuer, Subject, Username string; Groups []string; Expiry time.Time }` (Issuer = Kurzname; Username aus `preferred_username`, nur Audit)
  - `type Verifier struct{…}`; `func NewVerifier(ctx context.Context, issuers []IssuerConfig, httpClient *http.Client) *Verifier` (Discovery lazy mit Wiederholung, nie fatal)
  - `func (v *Verifier) Verify(ctx context.Context, rawToken string) (TokenIdentity, error)`
  - `errors.go`: `var ErrUnauthenticated, ErrPermissionDenied, ErrUnavailable, ErrRateLimited = errors.New(…)`
  - `authtest.NewProvider(t *testing.T) *Provider` mit `URL() string`, `Client() *http.Client`, `Token(t, claims map[string]any) string` (ES256), `Stop()` (simuliert Ausfall).
- Groups: Claim kann `[]string` oder Map (Zitadel-Rollen, Schlüssel = Gruppen) sein.

- [ ] **Step 1: Failing tests**
  - `TestLoadIssuersValid` (zwei Issuer, Default groupsClaim), `TestLoadIssuersRejects` (Tabelle: leer, doppelt, `http://`, ohne audience).
  - `TestVerifyValidToken` → Identity{Issuer:"kc", Subject:"u-1", Groups:["kube-pulse-viewers"]}.
  - `TestVerifyRejects` (Tabelle → `errors.Is(err, ErrUnauthenticated)`): falsche Audience, unbekannter `iss`, abgelaufen, `nbf` in Zukunft, mit fremdem Schlüssel signiert, kein JWT.
  - `TestVerifyRejectsWrongAlgorithms`: `alg:none`, HS256 → `ErrUnauthenticated`.
  - `TestVerifyZitadelRoleMap`: groupsClaim als Map → Gruppen = Schlüssel.
  - `TestVerifyIssuerDiscoveryUnavailable`: Provider gestoppt → `ErrUnavailable`; zweiter Issuer verifiziert weiter.
- [ ] **Step 2:** `go test ./internal/auth/ -run 'Issuers|Verify'` → FAIL (undefined).
- [ ] **Step 3:** Implementieren. `iss` nur zur Auswahl unverifiziert lesen (Base64 des Payload-Teils); dann `oidc.NewVerifier(…, &oidc.Config{ClientID: audience, SupportedSigningAlgs: []string{"RS256","ES256"}})`. Discovery-/JWKS-Netzfehler → `ErrUnavailable`.
- [ ] **Step 4:** Tests grün, `go vet`.
- [ ] **Step 5:** Commit `feat(auth): OIDC verification for multiple issuers`.

### Task 2: Identität aus dem Geräte-Zertifikat und Bindung

**Files:** Create `internal/auth/cert.go`; Test `internal/auth/cert_test.go`; Create `internal/auth/authtest/certs.go` (Test-CAs/-Zertifikate in Go).

**Interfaces:**
- Produces:
  - `type CertIdentity struct { Issuer, Subject, Serial string }`
  - `func IdentityFromCert(cert *x509.Certificate) (CertIdentity, error)` – genau eine URI-SAN `kubepulse://<issuer>/<escaped-sub>`, sonst `ErrPermissionDenied`.
  - `func Bind(c CertIdentity, t TokenIdentity) error` – Gleichheit von Issuer und Subject, sonst `ErrPermissionDenied`.
  - `authtest.NewPKI(t) *PKI` mit `ServerTLS() (certPEM, keyPEM []byte)`, `ClientCA() []byte`, `ClientCert(t, issuer, sub string) tls.Certificate`, `ForeignClientCert(t, issuer, sub string) tls.Certificate`, `ServerCAPool() *x509.CertPool`, `WriteFiles(t, dir string)`.

- [ ] **Step 1: Failing tests:** `TestIdentityFromCertValid`, `TestIdentityFromCertEscapedSub` (sub `"a/b #c"` round-trip), `TestIdentityFromCertRejectsMissingSAN`, `TestIdentityFromCertRejectsMultipleSANs`, `TestBindMismatch` (anderer sub; anderer issuer → `ErrPermissionDenied`).
- [ ] **Step 2:** FAIL. **Step 3:** implementieren (`url.Parse`, Scheme `kubepulse`, Host = Issuer, Pfad = `url.PathUnescape`). **Step 4:** grün. **Step 5:** Commit `feat(auth): device certificate identity and binding`.

### Task 3: RBAC per SubjectAccessReview

**Files:** Create `internal/auth/rbac.go`; Test `internal/auth/rbac_test.go`.

**Interfaces:**
- Produces: `type Authorizer interface { Allowed(ctx context.Context, id TokenIdentity) error }`; `func NewSARAuthorizer(cs kubernetes.Interface) Authorizer` – nil bei erlaubt, `ErrPermissionDenied` bei nein, `ErrUnavailable` bei API-Fehler.

- [ ] **Step 1: Failing tests** (fake-Clientset, `PrependReactor("create","subjectaccessreviews",…)`): `TestSARAllowed` (prüft gesendete Attribute: user `kc:u-1`, groups `["kc:kube-pulse-viewers"]`, group/resource/verb), `TestSARDenied`, `TestSARAPIErrorIsUnavailable`.
- [ ] **Step 2–4:** rot → implementieren → grün. **Step 5:** Commit `feat(auth): RBAC check via SubjectAccessReview`.

### Task 4: Authenticator (Rate-Limit, Cache, Reihenfolge)

**Files:** Create `internal/auth/authenticator.go`; Test `internal/auth/authenticator_test.go`.

**Interfaces:**
- Consumes: `Verifier.Verify`, `IdentityFromCert`, `Bind`, `Authorizer`.
- Produces:
  - `type Identity struct { Cert CertIdentity; Token TokenIdentity }`
  - `type Authenticator struct{…}`; `func NewAuthenticator(v TokenVerifier, a Authorizer, now func() time.Time) *Authenticator` mit `type TokenVerifier interface { Verify(ctx, string) (TokenIdentity, error) }`
  - `func (a *Authenticator) Authenticate(ctx context.Context, rawToken string, cert *x509.Certificate, useCache bool) (Identity, error)` – Reihenfolge Rate-Limit → Cert-Identität → Token → Bind → RBAC.

- [ ] **Step 1: Failing tests** (Fakes für Verifier/Authorizer, steuerbare Uhr):
  - `TestAuthenticateOrderAndSuccess`
  - `TestAuthenticateRateLimit`: 10 Fehlversuche → 11. Aufruf `ErrRateLimited` auch mit gutem Token; nach 61 s wieder erlaubt.
  - `TestAuthenticateUnavailableNotCounted`: 20× `ErrUnavailable` → danach gültiger Aufruf ok.
  - `TestAuthenticateCache`: zweiter Aufruf innerhalb 60 s ruft Authorizer nicht erneut; nach 61 s schon; `useCache=false` immer; Eintrag nie über `Expiry` hinaus; abgelehnter Aufruf wird nicht gecacht.
- [ ] **Step 2–4:** rot → implementieren (Map mit Mutex, Fenster je Serial; Cache-Schlüssel `sha256(token)|serial`) → grün. **Step 5:** Commit `feat(auth): authenticator with cache and rate limit`.

### Task 5: Server: TLS-Reloader, Interceptors, Audit, Grenzen

**Files:**
- Create: `internal/server/tls.go`, `internal/server/interceptors.go`, `internal/server/audit.go`
- Modify: `internal/server/server.go` (`Serve`-Signatur), bestehende Tests anpassen
- Test: `internal/server/secure_test.go`

**Interfaces:**
- Consumes: `auth.Authenticator`, `authtest.NewPKI`, `authtest.NewProvider`.
- Produces:
  - `type CertReloader struct{…}`; `func NewCertReloader(certFile, keyFile, caFile string, logger *slog.Logger) (*CertReloader, error)`; `func (r *CertReloader) Run(ctx context.Context, every time.Duration)`; `func (r *CertReloader) TLSConfig() *tls.Config`.
  - `type Security struct { TLS *tls.Config; Auth *auth.Authenticator; Logger *slog.Logger; RecheckEvery, MaxStream time.Duration }` (Defaults 5 min / 1 h, in Tests kürzer)
  - `func Serve(ctx context.Context, lis net.Listener, srv *Server, sec Security) error` – baut `grpc.NewServer` mit `grpc.Creds`, Interceptors und allen Grenzen aus den Global Constraints.

- [ ] **Step 1: Failing tests** (echter Loopback-Listener, Client mit `credentials.NewTLS`, `oauth`-freie Metadaten `authorization: Bearer …`):
  - `TestHandshakeFailsWithoutClientCert`, `TestHandshakeFailsWithForeignCA`
  - `TestNoTokenUnauthenticated`, `TestTokenOtherPersonPermissionDenied`, `TestNoRBACPermissionDenied`
  - `TestAuthorizedUnaryAndStream`
  - `TestStreamEndsWhenPermissionRevoked` (RecheckEvery 100 ms; Reactor schaltet auf denied → Recv liefert `PermissionDenied`)
  - `TestStreamEndsAtTokenExpiry` (Token-exp in 1 s, RecheckEvery 1 min → Stream endet ≤ 2 s mit `Unauthenticated`)
  - `TestSARUnavailable` → `Unavailable`
  - `TestCertReloadPicksUpNewServerCert` (Datei austauschen, Reload-Intervall 50 ms, neuer Handshake sieht neue Serial)
  - `TestAuditLogHasIdentityButNoToken` (slog in Buffer; enthält `sub`, `result`; enthält Token-String nicht)
- [ ] **Step 2:** FAIL. **Step 3:** implementieren; Status-Mapping aus `auth`-Fehlern mit festen Texten; Stream-Wrapper prüft per Timer `min(RecheckEvery, exp)` und beendet via Context-Cancel mit Status. **Step 4:** `go test -race ./internal/...` grün. **Step 5:** Commit `feat(server): mTLS, OIDC/RBAC interceptors, audit log and limits`.

### Task 6: Konfiguration, Agent-Verdrahtung, Skripte, Doku

**Files:**
- Modify: `internal/config/config.go`, `internal/agent/agent.go`, `README.md`
- Create: `internal/config/config_test.go`, `hack/dev-certs.sh`, `hack/sign-client-csr.sh`, `docs/security-grpc.md`, `docs/adr/002-grpc-security.md`, `deploy/examples/issuers.yaml`, `deploy/examples/rbac-viewer.yaml`
- Test: `internal/agent/agent_test.go` (anpassen)

**Interfaces:**
- Consumes: alles aus Task 1–5.
- Produces: `Config` Felder `TLSCert, TLSKey, ClientCA, OIDCConfig string`; Flags/Env laut Spec.

- [ ] **Step 1: Failing tests:** `TestAgentRefusesToStartWithoutSecurityConfig` (Tabelle: fehlendes Zertifikat, fehlende CA, fehlende/leere OIDC-Datei → `Run` liefert Fehler, Port wird nicht geöffnet); bestehende Agent-Tests nutzen `authtest.NewPKI(...).WriteFiles` + Provider.
- [ ] **Step 2–4:** rot → verdrahten (Reloader starten, Verifier, SAR-Authorizer mit vorhandenem Clientset) → grün.
- [ ] **Step 5:** Skripte mit `openssl` (EC P-256, 30 Tage, `extendedKeyUsage=clientAuth`, `subjectAltName=URI:kubepulse://…`); `shellcheck` sauber; einmal lokal ausführen und mit `openssl x509 -text` prüfen.
- [ ] **Step 6:** Doku: Betrieb (IdP-Client je Keycloak/Zitadel inkl. Gruppen-Mapper, RBAC-Beispiel, cert-manager-Beispiel, Geräte-Zertifikat ausstellen), ADR-002, README-Flags; ADR-001 Verweis.
- [ ] **Step 7:** Volle Suite `set -o pipefail; go vet ./... && go test -race ./...`, `govulncheck`. Commit `feat(agent): require mTLS + OIDC + RBAC for the gRPC API`.

### Task 7 (optional): Integration gegen docker-lab

**Files:** Create `internal/auth/integration_test.go` (`//go:build integration`).
- [ ] Cluster starten (`docker start docker-lab-…`), `KUBECONFIG` auf eigene Datei mit Kontext `admin@docker-lab`; echte SAR mit ClusterRole `kube-pulse-viewer` + Binding auf Gruppe `kc:kube-pulse-viewers` → erlaubt; ohne Binding → denied. Aufräumen. Commit `test(auth): SubjectAccessReview integration against docker-lab`.
