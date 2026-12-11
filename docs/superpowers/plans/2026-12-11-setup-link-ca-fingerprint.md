# Setup-Link v2 (CA-Fingerabdruck) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Setup-Link `v=2` trägt den SHA-256 der Server-CA statt der CA; die Apps holen die CA einmal bei der Einrichtung vom Agenten und prüfen sie gegen den Fingerabdruck.

**Architecture:** Gemeinsamer Vertrag in `internal/setuplink` + `testdata/setuplink/cases.json`, gleiche Parser in Swift und Kotlin. Der Agent bleibt unverändert; der Betreiber legt Leaf + CA in `tls.crt`. Die Apps greifen die Kette bei einem reinen TLS-Handshake zur Enroll-Adresse ab, wählen die CA per Hash, prüfen das Leaf gegen genau diese CA und schreiben sie in `ClusterConfig.serverCADER`; danach läuft alles wie bei v1.

**Tech Stack:** Go 1.26, Swift 6 / Network.framework (KubePulseKit), Kotlin / javax.net.ssl (Android), Helm-Doku.

**Spec:** `docs/superpowers/specs/2026-12-11-setup-link-ca-fingerprint-design.md`

## Global Constraints

- v2-Form: `kubepulse://add?v=2&name=…&addr=…&enroll=…&issuer=…&client=…&caf=<base64url(SHA-256(CA-DER)), unpadded>`; Reihenfolge fest, kanonisch wie v1.
- `caf` dekodiert exakt 32 Byte, sonst Fehler-Schlüsselwort `caf`. `ca` in v2 bzw. `caf` in v1 ⇒ Fehler `param` (unknown parameter).
- v1 bleibt überall gültig, unverändert.
- Abgleich über SHA-256 der kompletten CA-DER-Bytes, keine Kürzung.
- CA nur über die Enroll-Adresse holen, TLS 1.3, kein Client-Zertifikat, keine Nutzdaten.
- Gewählte CA: BasicConstraints CA:true; Leaf muss mit genau dieser CA als einzigem Anker inkl. Hostname der Enroll-Adresse gültig sein.
- Fehlerarten: `notSent` (Kette ohne CA-Zertifikat), `mismatch` (CA da, aber Hash passt nicht oder Leaf nicht gültig), `unreachable` (Netz). Nur `unreachable` erlaubt „Erneut versuchen“; `mismatch` verwirft den ausstehenden Cluster.
- Texte DE/EN: notSent „Der Agent schickt seine CA nicht mit. Bitte einen Link mit eingebetteter CA verwenden oder den Agent aktualisieren.“ / „The agent does not send its CA. Use a link with an embedded CA or update the agent.“; mismatch „Die Server-CA passt nicht zum Link.“ / „The server CA does not match the link.“; Fortschritt „Server prüfen“ / „Checking server“.
- Gleiche Funktion auf iOS und Android (Parität).
- Test zuerst, je Verhalten ein Test; rote Tests Marco zeigen und OK abwarten, bevor umgesetzt wird.

## Review Focus

1. Kette in anderer Reihenfolge oder mit Zusatzzertifikaten (z. B. CA vor Leaf, zwei CAs): CA wird per Hash gefunden, Position egal → Tests `pickCAFindsMatchAnywhereInChain` (iOS Task 4, Android Task 6).
2. Passende CA, aber Hostname der Enroll-Adresse nicht im Leaf-SAN: `mismatch`, nichts gespeichert → Tests `fetchRejectsWrongHostname` (Task 5, Task 7).
3. Netzfehler beim Holen, dann „Erneut versuchen“: zweiter Versuch holt erneut und läuft durch → Tests `retryAfterUnreachableFetchesAgain` (Task 5, Task 7).
4. Bestehende v1-Cluster und v1-Links lösen nie einen Abruf aus → Tests `v1LinkNeverFetches` (Task 5, Task 7).
5. `caf` mit Padding, Standard-Base64 (`+`/`/`) oder 31/33 Byte → abgelehnt → ungültige Fälle in `cases.json` (Task 1), laufen in allen drei Parsern.

---

### Task 1: Vertrag v2 in Go (`internal/setuplink`, `cases.json`)

**Files:**
- Modify: `internal/setuplink/setuplink.go`
- Modify: `testdata/setuplink/cases.json`
- Test: `internal/setuplink/setuplink_test.go`

**Interfaces:**
- Produces: `Link.CASHA256 [32]byte` (bei v1 aus `ServerCA.Raw` berechnet, bei v2 aus `caf`); `Link.ServerCA` ist bei v2 nil. `Build(l)` baut v2, wenn `ServerCA == nil` (dann muss `CASHA256` ≠ Nullwert sein), sonst v1. Fehler-Schlüsselwort neu: `caf`.
- Produces für Apps: `cases.json` bekommt in `valid` v2-Fälle mit `expect.caSHA256` (hex, wie bei v1) und `expect.version` (`1` oder `2`, in allen Fällen ergänzen); in `invalid` v2-Fälle mit `keyword`.

- [ ] **Step 1: Failing tests** — in `cases.json`: gültig `v2 basic` (gleiche Felder wie `basic`, `caf=oCgK9FLAL8Ic5OSFoEClVEUfHWnW2AhQ2Rc3sgNAR7U`, caSHA256 `a0280af4…47b5`); ungültig: `v2 caf with padding` (`…7U=` → `param`), `v2 caf standard base64` (`+`/`/` → `param` bzw. `caf`), `v2 caf 31 bytes` → `caf`, `v2 caf 33 bytes` → `caf`, `v2 with ca` → `param`, `v1 with caf` → `param`, `v2 missing caf` → `caf`, `v3` → `v`. Go-Tests: `TestBuildV2RoundTrip` (Build mit ServerCA=nil, CASHA256 gesetzt → Parse gibt gleichen Link, ServerCA nil), `TestV1SetsCASHA256`.
- [ ] **Step 2:** `go test ./internal/setuplink/...` → FAIL (unknown parameter caf / version).
- [ ] **Step 3:** Umsetzen; `paramOrder` je Version; Paketdoku um Format v2 ergänzen.
- [ ] **Step 4:** `go test ./internal/setuplink/...` → PASS.
- [ ] **Step 5:** Commit `feat(setuplink): v2 link with server CA fingerprint`.

### Task 2: CLI `setup-link` erzeugt v2

**Files:**
- Modify: `cmd/kubepulse/setuplink.go`, `cmd/kubepulse/main.go` (Usage-Zeile)
- Test: `cmd/kubepulse/setuplink_test.go`
- Modify: `README.md` (Beispiele, Abschnitt Einrichtung)

**Interfaces:**
- Consumes: `setuplink.Build`, `Link.CASHA256`.
- Produces: Flag `--embed-ca` (bool, Standard false). Ohne: v2 mit `CASHA256 = sha256(ca.Raw)`. Mit: v1 wie bisher. Ausgabe nennt weiter den Fingerabdruck.

- [ ] **Step 1: Failing tests** `TestSetupLinkDefaultsToV2` (Ausgabe beginnt mit `kubepulse://add?v=2&`, enthält `caf=`, kein `ca=`), `TestSetupLinkEmbedCAGivesV1`.
- [ ] **Step 2:** `go test ./cmd/kubepulse/...` → FAIL.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** `go test ./... && make lint` (oder `golangci-lint run`) → PASS.
- [ ] **Step 5:** Commit `feat(cli): setup-link emits v2 by default, --embed-ca for v1`.

### Task 3: Betrieb: `tls.crt` = Leaf + Server-CA

**Files:**
- Modify: `docs/deploy.md` (DE ~Z. 45/225, EN ~Z. 276), `hack/dev/docker-lab.sh:70`, `deploy/helm/kube-pulse/values.yaml` (Kommentar bei `tls`), `deploy/helm/kube-pulse/README.md`

- [ ] **Step 1:** docker-lab: `cat tls.crt server-ca.crt > tls-chain.crt` und `--cert="$certs/tls-chain.crt"`; Doku: Hinweis „für v2-Links Leaf + Server-CA in `tls.crt`“, Befehl entsprechend.
- [ ] **Step 2:** Prüfen: `hack/dev/docker-lab.sh` (bzw. dessen Secret-Schritt) gegen docker-lab (`--context admin@docker-lab`), dann `openssl s_client -showcerts` gegen den Enroll-Port → 2 Zertifikate.
- [ ] **Step 3:** Commit `docs: serve the server CA in the TLS chain for v2 links`.

### Task 4: iOS-Parser v2 und CA-Auswahl (KubePulseKit)

**Files:**
- Modify: `apps/ios/KubePulseKit/Sources/KubePulseKit/SetupLink.swift`
- Create: `apps/ios/KubePulseKit/Sources/KubePulseKit/ServerCAPick.swift`
- Test: `apps/ios/KubePulseKit/Tests/KubePulseKitTests/SetupLinkTests.swift`, `…/ServerCAPickTests.swift`

**Interfaces:**
- Produces: `public struct ParsedSetupLink: Sendable, Equatable { public let config: ClusterConfig; public let caSHA256: Data }`; `SetupLink.parse(_:) throws -> ParsedSetupLink` (statt `ClusterConfig`; v2 ⇒ `config.serverCADER` leer). Alle Aufrufer anpassen.
- Produces: `public enum ServerCAFetchError: Error, Equatable { case notSent, mismatch, unreachable }`; `public enum ServerCAPick { public static func pick(chainDER: [Data], expectedSHA256: Data) throws(ServerCAFetchError) -> Data }` — liefert das Zertifikat mit passendem Hash, das CA:true hat; keins mit CA:true in der Kette ⇒ `.notSent`; CA(s) da, keine passt ⇒ `.mismatch`.

- [ ] **Step 1: Failing tests** — `cases.json` läuft mit v2 (bestehender Vertragstest, prüft jetzt `caSHA256` aus `ParsedSetupLink.caSHA256` und `version`); `pickCAFindsMatchAnywhereInChain`, `pickReportsNotSentForLeafOnly`, `pickReportsMismatchForForeignCA`, `pickRejectsMatchingHashOnNonCA`.
- [ ] **Step 2:** `cd apps/ios && make test-kit` (bzw. `swift test` in KubePulseKit) → FAIL.
- [ ] **Step 3:** Umsetzen (X.509-Parser aus `Package.swift`, schon vorhanden).
- [ ] **Step 4:** Kit-Tests → PASS.
- [ ] **Step 5:** Commit `feat(ios): parse v2 setup links and pick the server CA by fingerprint`.

### Task 5: iOS CA-Abruf und Einrichtungsablauf

**Files:**
- Modify: `apps/ios/KubePulseKit/Sources/KubePulseKit/AgentConnection.swift` (neuer Abrufer neben `enroll`)
- Modify: `apps/ios/KubePulse/AppModel.swift` (`add(link:)`, `PendingCluster`, `confirmAdd`, `retryAdd`, `AddProgress`)
- Modify: `apps/ios/KubePulse/Support/Production.swift`, Test-Fakes, `Localizable.xcstrings`, `Views/AddClusterView.swift` (Fortschrittsschritt)
- Test: `apps/ios/KubePulseKit/Tests/KubePulseKitTests/AgentConnectionTests.swift`, `apps/ios/KubePulseTests/AppModelTests.swift`

**Interfaces:**
- Consumes: `ParsedSetupLink`, `ServerCAPick.pick`, `ServerCAFetchError`.
- Produces: `public protocol ServerCAFetcher: Sendable { func fetchCA(enrollAddr: String, expectedSHA256: Data) async throws(ServerCAFetchError) -> Data }`; `public struct TLSServerCAFetcher: ServerCAFetcher` (Network.framework, TLS 1.3, `sec_protocol_options_set_verify_block`: Kette lesen → `pick` → `SecTrust` mit der CA als einzigem Anker + `SecPolicyCreateSSL(true, host)` → nur dann `complete(true)`; Ergebnis über den Block nach außen geben, Verbindung danach schließen). `PendingCluster.caSHA256: Data`, Fingerabdruck-Anzeige daraus. `AddProgress.checkingServer` vor `.signingIn`.
- AppModel: In `confirmAdd`, wenn `config.serverCADER` leer: `.checkingServer` → `fetchCA` → CA in die Konfiguration, dann weiter wie heute. `.mismatch`/`.notSent` ⇒ `pendingAdd = nil`, Fehlermeldung; `.unreachable` ⇒ `.failed`, `retryAdd` möglich.

- [ ] **Step 1: Failing tests** — Kit (gegen `TestAgent` mit Kette Leaf+CA bzw. nur Leaf): `fetchReturnsCAWhenChainCarriesIt`, `fetchReportsNotSentForLeafOnly`, `fetchRejectsWrongHostname` (Enroll-Adresse mit Host außerhalb des SAN ⇒ `.mismatch`), `fetchReportsUnreachable`. AppModel (Fake-Fetcher): `v2LinkFetchesCABeforeLogin` (Reihenfolge: fetch vor Login, gespeicherte CA = geholte), `mismatchDiscardsPendingWithoutSaving`, `retryAfterUnreachableFetchesAgain`, `v1LinkNeverFetches`.
- [ ] **Step 2:** Tests laufen lassen → FAIL; Marco zeigen, OK abwarten.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** `cd apps/ios && make test` + Check-Skripte → PASS.
- [ ] **Step 5:** Commit `feat(ios): fetch and verify the server CA for v2 setup links`.

### Task 6: Android-Parser v2 und CA-Auswahl (core)

**Files:**
- Modify: `apps/android/core/src/main/kotlin/io/github/marcobockelbrink/kubepulse/core/SetupLink.kt`
- Create: `apps/android/core/src/main/kotlin/io/github/marcobockelbrink/kubepulse/core/ServerCaPick.kt`
- Test: `apps/android/core/src/test/kotlin/io/github/marcobockelbrink/kubepulse/core/SetupLinkTest.kt`, `…/ServerCaPickTest.kt`

**Interfaces (Parität zu Task 4):**
- `data class ParsedSetupLink(val config: ClusterConfig, val caSha256: ByteArray)` (equals/hashCode über Inhalt); `SetupLink.parse(link, id): ParsedSetupLink`.
- `sealed class ServerCaFetchException : Exception { object NotSent; object Mismatch; class Unreachable(cause) }`; `object ServerCaPick { fun pick(chainDer: List<ByteArray>, expectedSha256: ByteArray): ByteArray }`.

- [ ] **Step 1: Failing tests** — `cases.json`-Vertragstest mit v2, `pickCAFindsMatchAnywhereInChain`, `pickReportsNotSentForLeafOnly`, `pickReportsMismatchForForeignCA`, `pickRejectsMatchingHashOnNonCA`.
- [ ] **Step 2:** `cd apps/android && ./gradlew :core:test` → FAIL.
- [ ] **Step 3:** Umsetzen; Aufrufer von `parse` anpassen.
- [ ] **Step 4:** `./gradlew :core:test` → PASS.
- [ ] **Step 5:** Commit `feat(android): parse v2 setup links and pick the server CA by fingerprint`.

### Task 7: Android CA-Abruf und Einrichtungsablauf

**Files:**
- Create: `apps/android/app/src/main/kotlin/io/github/marcobockelbrink/kubepulse/agent/ServerCaFetcher.kt`
- Modify: `model/AppModel.kt` (`add`, `confirmAdd`, Retry), `model/AppTypes.kt` (`PendingCluster.caSha256`, Fingerabdruck daraus; `BusyStep.CHECKING_SERVER`), `model/Production.kt`, `TestEnv.kt`, `UiEnv.kt`, `ui/AddClusterScreen.kt`, `res/values{,-de}/strings.xml`
- Test: `apps/android/app/src/test/kotlin/…/agent/AgentGrpcTest.kt` (oder neue `ServerCaFetcherTest.kt`), `…/model/AppModelFlowTest.kt`

**Interfaces (Parität zu Task 5):**
- `fun interface ServerCaFetcher { suspend fun fetch(enrollAddr: String, expectedSha256: ByteArray): ByteArray }`; `class TlsServerCaFetcher : ServerCaFetcher` — `SSLContext("TLSv1.3")` mit einem eigenen `X509TrustManager`, der die Kette nur aufzeichnet; nach dem Handshake: `ServerCaPick.pick`, dann `TrustManagerFactory` mit KeyStore nur aus dieser CA → `checkServerTrusted`, Hostname mit `HostnameVerifier` gegen den Enroll-Host; Socket schließen; IO-Fehler ⇒ `Unreachable`.

- [ ] **Step 1: Failing tests** — `fetchReturnsCAWhenChainCarriesIt`, `fetchReportsNotSentForLeafOnly`, `fetchRejectsWrongHostname`, `fetchReportsUnreachable`; AppModel: `v2LinkFetchesCABeforeLogin`, `mismatchDiscardsPendingWithoutSaving`, `retryAfterUnreachableFetchesAgain`, `v1LinkNeverFetches`.
- [ ] **Step 2:** `./gradlew test` → FAIL; Marco zeigen, OK abwarten.
- [ ] **Step 3:** Umsetzen.
- [ ] **Step 4:** `./gradlew test lint` → PASS.
- [ ] **Step 5:** Commit `feat(android): fetch and verify the server CA for v2 setup links`.

### Task 8: Abschluss

- [ ] **Step 1:** Ganze Suiten: `go test ./...`, iOS Kit + App + Check-Skripte, Android `test lint`; govulncheck.
- [ ] **Step 2:** `code-reviewer`, dann `sicherheits-review` (TLS/Anmeldung); Befunde einarbeiten.
- [ ] **Step 3:** PR `feat: setup link v2 with server CA fingerprint` mit Tests und Review-Ergebnis; nach grüner CI squash-mergen.
- [ ] **Step 4:** Live-Check: GKE-Staging liefert 2 Zertifikate (`openssl s_client -showcerts`); neuen v2-Setup-QR für GKE-Staging erzeugen (Länge und QR-Version nennen).
- [ ] **Step 5:** Neue App-Builds (TestFlight-Build ≥ 9, Android versionCode ≥ 3) erst auf Marcos Zuruf.
