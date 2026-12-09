# Relay-Server und Feedback (Teil 2) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Ein eigener Go-Dienst `cmd/relay` nimmt Feedback aus der App an (Text, freiwillige E-Mail, bis zu 3 Bilder), speichert es in SQLite und macht es per Befehl lesbar; die App bekommt „Feedback senden“; Datenschutzseite bekommt den Abschnitt Feedback.

**Architecture:** Neue Pakete unter `internal/relay/` (store, imaging, ratelimit, clientip, feedback, server) und ein Binary `cmd/relay` mit Unterbefehlen `serve` und `feedback list|show|delete`. Eigenes Image `ghcr.io/marcobockelbrink/kube-pulse-relay` aus demselben Dockerfile (Stage `relay`). Die App spricht den Relay per `URLSession` an; Multipart-Aufbau und Fehlerabbildung liegen testbar in `KubePulseKit`, Bildverkleinerung und Formular im App-Target.

**Tech Stack:** Go 1.26, `net/http`, `modernc.org/sqlite` v1.63.0 (ohne cgo), `image/jpeg`+`image/png`; SwiftUI, `PhotosPicker`, XCTest; statische HTML-Seite.

**Spec:** `docs/superpowers/specs/2026-12-09-push-feedback-design.md` (Abschnitte „Ohne Internet“, „Teil 2: Server und Feedback“, „Webseite“, „Sicherheit“).

## Global Constraints

- Endpunkt `POST /v1/feedback` (multipart), Felder `text`, `email` (optional), `app_version`, `os_version`, `install_id`, bis zu 3 Dateien `image`; daneben nur `GET /healthz`. Alles andere 404.
- Prüfreihenfolge, Abbruch beim ersten Fehler: Anfrage ≤ 8 MB (vor dem Einlesen) → Text 1–4000 Zeichen (Runen nach Trim), gültiges UTF-8 → E-Mail optional, ≤ 254 Zeichen, einfache Form → Bilder ≤ 3, je ≤ 2 MB, Typ am Inhalt (JPEG, PNG; kein HEIC) → Rate 5 je `install_id` und Tag, 20 je IP und Tag (IP nur im Speicher).
- Fehlerantworten JSON `{"error":"<code>"}`; Codes: `too_large` (413), `invalid_text`, `invalid_email`, `invalid_field`, `too_many_images`, `invalid_image` (400), `rate_limited` (429), `internal` (500, ohne Details). Erfolg 201 `{"ok":true}`.
- Bilder werden dekodiert und neu als JPEG (Qualität 85) gespeichert; Pixelgrenze 4096×4096 vor dem Dekodieren (`DecodeConfig`); zufälliger Dateiname (32 Hex), Datei 0600, Ordner 0700, nicht über HTTP erreichbar.
- Gespeichert: Text, E-Mail, App-/iOS-Version, Zeitpunkt, Bildpfade. Nicht gespeichert: IP, `install_id`.
- Logs ohne Feedback-Text, E-Mail, `install_id`, IP.
- Aufräumen: beim Start und alle 24 h Feedback samt Bildern löschen, das älter als 365 Tage ist.
- Client-IP aus `X-Forwarded-For` nur, wenn die Socket-Adresse in `--trusted-proxies` liegt (rechtester nicht vertrauenswürdiger Eintrag); sonst Socket-Adresse.
- Image: distroless static nonroot (UID 65532), ohne Shell, startet ohne beschreibbares `--data` nicht.
- Relay-Adresse der App: `https://api.kube-puls.bockelbrink.net`.
- Keine Server-Infrastruktur (Host, Pfade, IP, Containername) im Repo; nur Beispiel-Compose mit Platzhaltern.
- Ohne Internet: Feedback zeigt „Ohne Internet nicht möglich – schreib an app@bockelbrink.net“ und behält die Eingaben; sonst keine Verbindung zum Relay aus der App.
- App verkleinert Bilder auf ≤ 2000 px Kantenlänge, JPEG ohne Metadaten; Hinweis beim Anhängen: „Screenshots können Clusternamen oder Adressen zeigen. Bitte nur senden, was du teilen möchtest.“
- Neue App-Texte de + en in `Localizable.xcstrings`.
- Ausrollen (Image, Server, Webseite, TestFlight) nur auf Marcos „roll aus“.

## Review Focus

- Multipart mit Bildteil vor dem Textteil und mit doppelten Feldern (`text` zweimal): 400 `invalid_field`, kein Absturz.
- „Dekompressionsbombe“: PNG 1×1 MB Datei mit 30000×30000 Pixeln → `invalid_image`, kein Speicherausreißer.
- Verbindungsabbruch mitten im Upload: keine halb geschriebenen Bilder oder Datenbankzeilen (erst alles prüfen und kodieren, dann in einer Transaktion schreiben, Dateien bei Fehler entfernen).
- Gefälschtes `X-Forwarded-For` von einer nicht vertrauenswürdigen Adresse: Limit greift auf die Socket-IP.
- App: Absenden ohne Netz behält Text, E-Mail und Bilder; doppeltes Tippen auf „Senden“ schickt nur einmal.

---

### Task 1: SQLite-Speicher

**Files:**
- Create: `internal/relay/store/store.go`, `internal/relay/store/store_test.go`
- Modify: `go.mod`, `go.sum` (`modernc.org/sqlite v1.63.0`)

**Interfaces:**
- Produces:
  - `type Feedback struct { ID int64; CreatedAt time.Time; Text, Email, AppVersion, OSVersion string; Images []string }` (Images = Dateinamen relativ zum Bildordner)
  - `func Open(path string) (*Store, error)` (legt Schema an, `PRAGMA journal_mode=WAL`, `foreign_keys=ON`, Datei 0600)
  - `func (s *Store) InsertFeedback(ctx, f Feedback) (int64, error)` (eine Transaktion)
  - `func (s *Store) ListFeedback(ctx) ([]Feedback, error)` (neueste zuerst, ohne Text-Kürzung)
  - `func (s *Store) GetFeedback(ctx, id int64) (Feedback, error)` (`ErrNotFound`)
  - `func (s *Store) DeleteFeedback(ctx, id int64) ([]string, error)` (liefert Bildnamen zum Löschen; `ErrNotFound`)
  - `func (s *Store) DeleteOlderThan(ctx, cutoff time.Time) ([]string, error)`
  - `func (s *Store) Close() error`

- [ ] **Step 1: Failing tests** `TestInsertAndGetFeedback` (Rundreise aller Felder inkl. 2 Bildern), `TestListNewestFirst`, `TestDeleteReturnsImages` (danach `GetFeedback` → `ErrNotFound`), `TestDeleteOlderThan` (zwei Einträge, Zeitpunkte 400 und 10 Tage alt → nur der alte weg, seine Bildnamen zurück), `TestOpenCreatesFile0600`, `TestQueriesAreParameterized` (Text `'); DROP TABLE feedback;--` rund).
- [ ] **Step 2:** `go test ./internal/relay/store/` → FAIL (Paket fehlt).
- [ ] **Step 3:** Umsetzen. Schema: `feedback(id INTEGER PRIMARY KEY, created_at INTEGER NOT NULL, text TEXT NOT NULL, email TEXT NOT NULL DEFAULT '', app_version TEXT NOT NULL, os_version TEXT NOT NULL)`, `feedback_image(feedback_id INTEGER NOT NULL REFERENCES feedback(id) ON DELETE CASCADE, name TEXT NOT NULL)`, `PRAGMA user_version = 1`. Nur `?`-Parameter.
- [ ] **Step 4:** `go test -race ./internal/relay/store/` → PASS.
- [ ] **Step 5:** Commit `feat(relay): sqlite store for feedback`.

### Task 2: Bilder prüfen und neu kodieren

**Files:**
- Create: `internal/relay/imaging/imaging.go`, `imaging_test.go`

**Interfaces:**
- Produces: `func Reencode(data []byte) ([]byte, error)`; `var ErrInvalid = errors.New("invalid image")`. Konstanten `MaxBytes = 2 << 20`, `MaxSide = 4096`.

- [ ] **Step 1: Failing tests** `TestReencodePNGToJPEG` (Ergebnis beginnt mit `FF D8`), `TestReencodeStripsEXIF` (JPEG mit APP1-„Exif“-Segment → Ergebnis enthält kein `Exif`), `TestRejectsNonImage` (Text, PDF-Kopf, GIF → `ErrInvalid`), `TestRejectsTooManyPixels` (PNG-Kopf 30000×30000 → `ErrInvalid` ohne Dekodieren), `TestRejectsTooLarge` (> 2 MB → `ErrInvalid`), `TestRejectsTruncated`.
- [ ] **Step 2:** FAIL.
- [ ] **Step 3:** Typ per `http.DetectContentType` (nur `image/jpeg`, `image/png`), dann `image.DecodeConfig`, Grenze, `Decode`, `jpeg.Encode` Qualität 85.
- [ ] **Step 4:** PASS.
- [ ] **Step 5:** Commit `feat(relay): validate and re-encode feedback images`.

### Task 3: Rate-Grenze und Client-IP

**Files:**
- Create: `internal/relay/ratelimit/ratelimit.go`, `ratelimit_test.go`, `internal/relay/clientip/clientip.go`, `clientip_test.go`

**Interfaces:**
- Produces:
  - `func NewDaily(limit int, maxKeys int, now func() time.Time) *Daily`; `func (d *Daily) Allow(key string) bool` (Zähler je UTC-Tag; bei Tageswechsel alles zurück; sind `maxKeys` erreicht, ist ein neuer Schlüssel abgelehnt – fail closed).
  - `func Parse(cidrs string) ([]netip.Prefix, error)` (kommagetrennt, leer = keine)
  - `func From(r *http.Request, trusted []netip.Prefix) netip.Addr`

- [ ] **Step 1: Failing tests** `TestDailyAllowsUpToLimit` (5× true, 6. false), `TestDailyResetsNextDay`, `TestDailyFailsClosedWhenFull`, `TestDailyConcurrent` (race); `TestFromIgnoresXFFFromUntrusted`, `TestFromUsesXFFFromTrustedProxy` (`X-Forwarded-For: 1.2.3.4, 10.0.0.5` mit trusted `10.0.0.0/8` und Socket `10.0.0.2` → `1.2.3.4`), `TestFromMalformedXFF` (→ Socket-IP).
- [ ] **Step 2:** FAIL. **Step 3:** umsetzen (Mutex, Map). **Step 4:** PASS.
- [ ] **Step 5:** Commit `feat(relay): daily rate limit and trusted client ip`.

### Task 4: Feedback-Endpunkt

**Files:**
- Create: `internal/relay/feedback/handler.go`, `handler_test.go`

**Interfaces:**
- Consumes: Task 1–3.
- Produces: `type Handler struct { Store *store.Store; ImageDir string; PerInstall, PerIP *ratelimit.Daily; Trusted []netip.Prefix; Now func() time.Time; Log *slog.Logger }`; `func (h *Handler) ServeHTTP(w, r)`.

- [ ] **Step 1: Failing tests** (httptest, echte Store-Datei in `t.TempDir()`), je ein Test pro Zeile:
  - `TestFeedbackAcceptsTextOnly` → 201, Eintrag in Store, kein Bild.
  - `TestFeedbackStoresImagesAsJPEG` → 2 PNGs → 2 Dateien `*.jpg`, 0600, Namen 32 Hex.
  - `TestFeedbackTooLarge` → 9 MB → 413 `too_large`.
  - `TestFeedbackInvalidText` → leer, nur Leerzeichen, 4001 Runen, ungültiges UTF-8 → 400 `invalid_text`; genau 4000 Runen (Umlaute) → 201.
  - `TestFeedbackInvalidEmail` → `a b@c`, `@x`, 255 Zeichen → 400 `invalid_email`.
  - `TestFeedbackInvalidField` → unbekanntes Feld, doppeltes `text`, `install_id` kein UUID, `app_version` > 64 Zeichen → 400 `invalid_field`.
  - `TestFeedbackTooManyImages` → 4 Bilder → 400 `too_many_images`.
  - `TestFeedbackInvalidImage` → Textdatei als `image` → 400 `invalid_image`, kein Eintrag, keine Datei.
  - `TestFeedbackRateLimitPerInstall` → 6. Anfrage derselben `install_id` → 429.
  - `TestFeedbackRateLimitPerIP` → 21. Anfrage mit wechselnden `install_id` → 429.
  - `TestFeedbackOrderTextBeforeImage` → leerer Text und kaputtes Bild → `invalid_text`.
  - `TestFeedbackWrongMethod` → GET → 405.
  - `TestFeedbackStoreFailureIsGeneric` → Store geschlossen → 500 `{"error":"internal"}`, Antwort enthält keine Fehlermeldung, Bilddateien entfernt.
  - `TestFeedbackLogsNoContent` → Log-Puffer enthält weder Text noch E-Mail noch `install_id`.
- [ ] **Step 2:** FAIL.
- [ ] **Step 3:** `http.MaxBytesReader(8<<20)`, `r.MultipartReader()`, Teile einzeln mit Größengrenzen (Felder 16 KiB, Bilder `imaging.MaxBytes+1`) in Speicher lesen, danach in Spec-Reihenfolge prüfen, Bilder kodieren, Dateien schreiben, `InsertFeedback`; bei Fehler geschriebene Dateien löschen. Nebenläufigkeit: Semaphore mit 2 Plätzen, voll → 429 `rate_limited`.
- [ ] **Step 4:** `go test -race ./internal/relay/...` → PASS.
- [ ] **Step 5:** Commit `feat(relay): feedback endpoint`.

### Task 5: Server und Befehle (`cmd/relay`)

**Files:**
- Create: `internal/relay/server/server.go`, `server_test.go`, `internal/relay/cli/cli.go`, `cli_test.go`, `cmd/relay/main.go`

**Interfaces:**
- Produces: `func server.New(cfg server.Config) (*http.Server, func(), error)` mit `Config{Listen, DataDir string; TrustedProxies []netip.Prefix; Log *slog.Logger}`; Routen `POST /v1/feedback`, `GET /healthz`; Timeouts ReadHeader 10 s, Read 60 s, Write 30 s, Idle 60 s; Aufräumlauf (Start + 24 h, Cutoff 365 Tage). `func cli.Run(args []string, stdout, stderr io.Writer) int`.
- Befehle: `relay serve [--listen :8080] [--data /data] [--trusted-proxies CIDRs]` (Umgebung `RELAY_LISTEN`, `RELAY_DATA`, `RELAY_TRUSTED_PROXIES`); `relay feedback list`; `relay feedback show <nr> [--out DIR]` (Text + Metadaten auf stdout, Bilder nach `DIR/<nr>/`, Standard `<data>/export`); `relay feedback delete <nr>`. Fehlermeldungen beginnen mit `kube-pulse-relay:`.

- [ ] **Step 1: Failing tests** `TestHealthz`, `TestUnknownRouteIs404JSON`, `TestCleanupRemovesOldFeedbackAndFiles`, `TestServeFailsWithoutWritableData`, `TestCLIListShowDelete` (Eintrag anlegen, `list` zeigt Nr. und erste 60 Zeichen, `show` schreibt Bilder, `delete` entfernt Zeile und Dateien), `TestCLIUnknownCommand` (Rückgabe 2).
- [ ] **Step 2:** FAIL. **Step 3:** umsetzen; `main.go` nur `os.Exit(cli.Run(...))`, SIGTERM → `Shutdown` mit 10 s. **Step 4:** `go test -race ./...` und `go vet ./...` → PASS.
- [ ] **Step 5:** Commit `feat(relay): relay server and feedback commands`.

### Task 6: Image, CI und Betriebsdoku

**Files:**
- Modify: `Dockerfile` (Stage `relay-build` + Stage `relay`, Agent bleibt letzte Stage/Standard), `.github/workflows/image.yml` (Matrix `agent`/`relay`, Image `ghcr.io/marcobockelbrink/kube-pulse-relay`, gleiche Signatur/SBOM), `hack/test-image.sh` (zweites Argument: erwartetes Fehlerpräfix, Standard `kube-pulse:`)
- Create: `deploy/relay/compose.example.yaml` (Platzhalter `<data-volume>`, `<proxy-network>`), `deploy/relay/Caddyfile.example`, `docs/relay.md` (Zweck, Endpunkte, Grenzen, Befehle per `docker exec <container> /relay feedback list`, Sicherung, Selbstbetrieb)
- Modify: `docs/architecture.md` (Relay als optionaler Baustein), `README.md` (ein Satz + Link)

- [ ] **Step 1:** `docker build --target relay -t kube-pulse-relay:test .` und `hack/test-image.sh kube-pulse-relay:test kube-pulse-relay:` → erst FAIL (Stage fehlt), dann PASS (nonroot, keine Shell, startet ohne `/data` nicht).
- [ ] **Step 2:** `hack/test-image.sh kube-pulse:test` für den Agenten weiterhin PASS.
- [ ] **Step 3:** `actionlint` (falls vorhanden) bzw. YAML prüfen; Commit `build(relay): container image and docs`.

### Task 7: Feedback-Client in KubePulseKit

**Files:**
- Create: `apps/ios/KubePulseKit/Sources/KubePulseKit/Feedback.swift`, `apps/ios/KubePulseKit/Tests/KubePulseKitTests/FeedbackTests.swift`

**Interfaces:**
- Produces:
  - `public struct FeedbackSubmission: Sendable { text: String; email: String?; appVersion: String; osVersion: String; installID: UUID; images: [Data] }`
  - `public enum FeedbackError: Error, Equatable { case offline, tooLarge, invalidText, invalidEmail, invalidImage, rateLimited, server }`
  - `public struct FeedbackClient: Sendable { init(base: URL, session: URLSession = .shared); func send(_ s: FeedbackSubmission) async throws(FeedbackError) }`
  - `static func multipartBody(_ s: FeedbackSubmission, boundary: String) -> Data` (intern/testbar)

- [ ] **Step 1: Failing tests** (mit `HTTPStub`): `testSendPostsMultipartToFeedbackPath` (Methode POST, Pfad `/v1/feedback`, Felder vorhanden, Bilder als `image` mit `image/jpeg`), `testEmptyEmailIsOmitted`, `testMapsErrorCodes` (je Code → Fall; 413 → `.tooLarge`; 429 → `.rateLimited`; 500 → `.server`), `testOfflineMapsToOffline` (`URLError.notConnectedToInternet`, `.cannotFindHost`, `.timedOut` → `.offline`).
- [ ] **Step 2:** `make -C apps/ios test-kit` → FAIL. **Step 3:** umsetzen. **Step 4:** PASS.
- [ ] **Step 5:** Commit `feat(ios): feedback client`.

### Task 8: Feedback-Formular in der App

**Files:**
- Create: `apps/ios/KubePulse/Views/FeedbackView.swift`, `apps/ios/KubePulse/Support/FeedbackImages.swift`, `apps/ios/KubePulse/Support/InstallID.swift`, `apps/ios/KubePulseTests/FeedbackImagesTests.swift`, `apps/ios/KubePulseTests/InstallIDTests.swift`
- Modify: `apps/ios/KubePulse/Support/AppInfo.swift` (`RelayLinks.base = https://api.kube-puls.bockelbrink.net`), `apps/ios/KubePulse/Views/SettingsView.swift` (Abschnitt „Hilfe“ mit „Feedback senden“ vor „Über“), `apps/ios/KubePulse/Localizable.xcstrings`, `apps/ios/KubePulse/Support/Demo.swift` (DEBUG `-KPDemoFeedback`)

**Interfaces:**
- Consumes: Task 7.
- Produces: `enum FeedbackImages { static func prepare(_ data: Data, maxSide: CGFloat = 2000) -> Data? }` (JPEG 0.85, ohne Metadaten); `enum InstallID { static func current(defaults: UserDefaults = .standard) -> UUID }` (einmal erzeugt, dann gleich).

- [ ] **Step 1: Failing tests** `testPrepareDownscalesTo2000` (4000×3000 → längste Kante 2000), `testPrepareKeepsSmallImage` (800×600 bleibt), `testPrepareStripsMetadata` (kein `{GPS}`/`{Exif}`-Wörterbuch in `CGImageSourceCopyPropertiesAtIndex`), `testPrepareRejectsGarbage` (→ nil), `testInstallIDIsStable`.
- [ ] **Step 2:** `make -C apps/ios test-app` → FAIL. **Step 3:** umsetzen:
  - Formular: Textfeld (Pflicht, Zähler bis 4000), „E-Mail für Rückfragen (freiwillig)“, `PhotosPicker` (max. 3, Vorschau mit Entfernen), Hinweistext zu Screenshots, „Senden“ (während des Sendens deaktiviert).
  - Erfolg: „Danke“-Hinweis, Formular schließt. Fehler: verständliche Meldung je `FeedbackError`; `.offline` → „Ohne Internet nicht möglich – schreib an app@bockelbrink.net“; Eingaben bleiben.
- [ ] **Step 4:** PASS; Simulator-Screenshot mit `-KPDemoFeedback` ansehen.
- [ ] **Step 5:** Commit `feat(ios): send feedback from settings`.

### Task 9: Webseite und Doku

**Files:**
- Modify: `site/public/datenschutz/index.html`, `site/public/en/privacy/index.html`, `docs/app-ios.md`

- [ ] **Step 1:** Abschnitt „Feedback“ / „Feedback“: was gespeichert wird (Text, freiwillige E-Mail, Bilder, App-/iOS-Version, Zeitpunkt), wozu (Antworten, Verbesserung), Speicherort Server in Deutschland (Hetzner), Löschung nach 12 Monaten oder auf Anfrage an app@bockelbrink.net, keine Speicherung der IP-Adresse, Rechtsgrundlage Einwilligung durch Absenden. Satz „erhebt keine personenbezogenen Daten für den Entwickler“ ersetzen durch „… außer dem, was du selbst als Feedback schickst“.
- [ ] **Step 2:** `bash site/check.sh` → PASS.
- [ ] **Step 3:** `docs/app-ios.md`: Abschnitt Feedback (Relay-Adresse, Offline-Verhalten, Hinweis App-Store-Datenschutzangaben „Kontaktinformationen – optional“, „Nutzerinhalte – Feedback, Fotos“).
- [ ] **Step 4:** Commit `docs: feedback in privacy policy and app docs`.
