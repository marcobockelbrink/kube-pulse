# Security-Setup & Self-Hosted-Runner (kube-pulse)

[English](security-and-runners.md) · **Deutsch**

Stand: 2026-12-26 — alles aktiv für `github.com/marcobockelbrink/kube-pulse` (public).

## 1. GitHub-Security-Features (Repo-Einstellungen, sofort aktiv)

Aktiviert per REST-API (`gh api`), keine Actions nötig:

| Feature | Status | API |
|---|---|---|
| Secret Scanning | enabled | `PATCH /repos/{o}/{r}` → `security_and_analysis.secret_scanning` |
| Secret Scanning Push Protection | enabled | `security_and_analysis.secret_scanning_push_protection` |
| Dependabot Alerts (Vulnerability Alerts) | enabled | `PUT /repos/{o}/{r}/vulnerability-alerts` |
| Dependabot Security Updates (automated security fixes) | enabled | `PUT /repos/{o}/{r}/automated-security-fixes` (sichtbar als `dependabot_security_updates`) |
| Private Vulnerability Reporting | enabled | `PUT /repos/{o}/{r}/private-vulnerability-reporting` |
| CodeQL Code Scanning | via Workflow (s. u.) | `.github/workflows/codeql.yml` |

Für public repos sind Secret Scanning, Push Protection und CodeQL kostenlos.

Hinweis: Secret-Scanning-Validity-Checks bleiben vorerst `disabled` (providerabhängig).

### Geheimnis-Scan im Repo (beide Apps, Agent, Relay)

Zusätzlich zu GitHubs Secret Scanning, gleich für alle Teile des Repos:

- **Commit-Haken:** `.githooks/pre-commit` blockiert Commits mit Geheimnissen (gitleaks über die
  vorgemerkten Änderungen, Ausgabe geschwärzt). Einmal je Klon einschalten: `make hooks`
  (`git config core.hooksPath .githooks`). Der Haken nutzt die gepinnte Fassung
  (`scripts/install-gitleaks.sh`, einmal nach `bin/tools` geladen), offline ersatzweise
  `gitleaks` aus dem PATH. Ohne gitleaks blockiert er.
- **CI:** Job `secret-scan` prüft bei jedem PR und Push die ganze Historie des Branches
  (alle Vorgänger von `HEAD`; `scripts/secret-scan.sh`, lokal `make secret-scan`). Ein
  Repository- oder Werkzeugfehler zählt als Fehler (Exit 2), nie als „sauber“. gitleaks ist mit Version und SHA-256 der
  Release-Archive gepinnt (`scripts/install-gitleaks.sh`).
- **Bekannte Testdaten** (64-stellige Hex-Testvektoren in Relay-Tests und `testdata/push`,
  absichtlich gekürzte PEM-Stummel im FCM-Test) sind in `.gitleaks.toml` über Wert und Pfad
  freigegeben, nicht über Commit oder Zeile; das übersteht Squash-Merges. Derselbe Wert
  außerhalb dieser Testdateien wird weiter gemeldet. Neue Einträge nur nach Prüfung, dass es
  kein echtes Geheimnis ist. Im Haken (nur vorgemerkte Änderungen) gelten dieselben Regeln.
- **`.gitignore`** schließt `.env`-Dateien sowie Signier- und Zugangsdateien beider Apps aus: `*.p12`, `*.jks`,
  `*.keystore` (Android-Upload-Schlüssel), `*.p8`, `*.mobileprovision` (Apple),
  `google-services.json`, `GoogleService-Info.plist` (Firebase).
- Tests dazu: `scripts/tests/secret_scan_test.sh` (Haken blockiert und schwärzt, Ignore-Regeln,
  Historien-Scan).

## 2. Dependabot

`.github/dependabot.yml`: `gomod` (max. 10 offene PRs), `github-actions` und `docker`, je wöchentlich.

## 3. Workflows — eigene Branches auf Self-Hosted-Runnern, Forks auf GitHub

CI, CodeQL und iOS laufen bei Pushes und PRs aus eigenen Branches auf
`[self-hosted, kube-pulse]`, der Job `build-test` und SonarQube auf den Linux-Runnern
`[self-hosted, xeon]` (Abschnitt 4a). **PRs aus Forks** (alles, dessen Head-Repo nicht dieses Repo ist, fail-closed) laufen
auf `ubuntu-latest` (für public Repos kostenlos): Das Repo ist öffentlich, und die
lokalen Runner werden zwischen Jobs nicht neu aufgesetzt. Fremder PR-Code darf
deshalb weder auf dem Mac noch auf den Linux-Runnern laufen.

- `.github/workflows/ci.yml` — `go vet` / `go build` / `go test -race` / `govulncheck`
  bei push auf `main` und bei PRs, dazu die Jobs `secret-scan` und `proto-compat`
- `.github/workflows/codeql.yml` — CodeQL (Go) bei push/PR + wöchentlich Mo 03:17 UTC
- `.github/workflows/sonarqube.yml` — nur eigene Branches (Forks haben weder
  Zugriff auf SonarQube noch `SONAR_TOKEN`); ohne Token schlägt der Job fehl, damit der Scan nicht
  still ausfällt. Ausnahme: Dependabot-Läufe bekommen keine Actions-Secrets und
  überspringen den Scan mit Warnung
- `.github/workflows/ios.yml` — Tests der iOS-App, nur auf dem Mac; PRs aus Forks werden übersprungen
- `.github/workflows/android.yml` — `make check` der Android-App, immer auf `ubuntu-latest`
- `.github/workflows/image.yml` — Images von Agent und Relay, immer auf `ubuntu-latest`;
  veröffentlicht und signiert nur bei push
- `.github/workflows/release.yml` — Chart (OCI) und CLI-Archive zum Release, immer auf `ubuntu-latest`

Alle Workflows: `permissions: contents: read` (CodeQL zusätzlich
`security-events: write`; `image.yml` und `release.yml` je Job `packages: write` und `id-token: write` zum
Veröffentlichen und Signieren, `release.yml` auch `contents: write` und `attestations: write`), `persist-credentials: false` beim Checkout, Go-Version
aus `go.mod` (`toolchain`-Zeile, aktuell 1.27.x).

Repo-Einstellung: Fork-PR-Workflows brauchen eine Freigabe für **alle externen
Beitragenden** (`approval_policy: all_external_contributors`), nicht nur für
Erst-Beitragende. Diese Freigabe ist die eigentliche Schranke: Ein Fork-PR bringt
seine eigene Fassung der Workflows mit und könnte `runs-on` auf einen
Self-Hosted-Runner ändern. Vor jeder Freigabe deshalb die Änderungen unter
`.github/workflows` ansehen und bei geändertem `runs-on` nicht freigeben.

## 4. Self-Hosted-Runner auf dem Mac (3 Stück, persistent)

Laufen als User-LaunchAgents (kein sudo nötig), Vorbild: bestehende Runner-Fleet
unter `~/actions-runners/`.

| Runner-Name | Labels | Verzeichnis | LaunchAgent |
|---|---|---|---|
| `mac-kube-pulse` | `self-hosted, macOS, ARM64, kube-pulse` | `~/actions-runners/kube-pulse` | `~/Library/LaunchAgents/actions.runner.marcobockelbrink-mac.mac-kube-pulse.plist` |
| `mac-kube-pulse-2` | dito | `~/actions-runners/kube-pulse-2` | `...mac-kube-pulse-2.plist` |
| `mac-kube-pulse-3` | dito | `~/actions-runners/kube-pulse-3` | `...mac-kube-pulse-3.plist` |

- Runner-Version: actions-runner **v2.338.2** (osx-arm64)
- Registrierung: JIT-Config per `POST /repos/{o}/{r}/actions/runners/generate-jitconfig`
  (der klassische `register-token`-Endpoint antwortet mit 404 für den aktuellen
  fine-grained PAT). Die decodierte JIT-Config liefert `.runner` / `.credentials` /
  `.credentials_rsaparams` direkt ins Runner-Verzeichnis; `Ephemeral` wurde auf
  `False` gesetzt (persistente Runner statt one-shot).
- Logs: `~/Library/Logs/actions.runner.marcobockelbrink-mac.mac-kube-pulse*/` und
  `<runner-dir>/_diag/`
- Status prüfen: `gh api repos/marcobockelbrink/kube-pulse/actions/runners --jq '.runners[] | {name, status}'`
- Neustart einzelner Runner: `launchctl kickstart -k gui/$(id -u)/<label>`
- Runner entfernen: `gh api -X DELETE repos/marcobockelbrink/kube-pulse/actions/runners/<id>`
  + `launchctl bootout gui/$(id -u)/<label>` + Verzeichnis löschen

## 4a. Self-Hosted-Runner auf Linux (3 Stück, persistent)

`server-kube-pulse-1` bis `-3`, Labels `self-hosted, Linux, X64, xeon`. Sie
laufen als Container mit klassischer Registrierung (kein JIT, kein Keeper) und bearbeiten nur die Jobs `build-test` aus `ci.yml` und `sonar` aus `sonarqube.yml`.
`helm` fehlt im Image, die Jobs installieren es selbst (`azure/setup-helm`).

Weil das Repo öffentlich ist, sind die Container gehärtet:

- kein Docker-Socket und keine Docker-Werkzeuge
- kein `sudo`, keine Capabilities, `no-new-privileges`; Jobs laufen als Nutzer
  `runner` und können keine Pakete mit `apt` nachinstallieren
- eigenes Docker-Netz statt Host-Netz

Jobs, die Docker oder `sudo` brauchen, gehören deshalb nicht auf diese Runner.
Angelegt werden sie mit dem Setup-Skript des Servers (nicht in diesem Repo),
Aufruf `setup.sh kube-pulse:3:hardened`. Die Runner werden zwischen Jobs nicht neu
aufgesetzt, die Freigabe von Fork-PRs (Abschnitt 3) bleibt deshalb nötig.

**Zurück auf den Mac**, etwa wenn der Server aus ist, ohne Commit:

```sh
gh variable set BUILD_TEST_RUNNER --repo marcobockelbrink/kube-pulse --body '["self-hosted","kube-pulse"]'
# wieder auf Linux:
gh variable delete BUILD_TEST_RUNNER --repo marcobockelbrink/kube-pulse
```

Die Variable verlegt nur `build-test`, nicht den SonarQube-Scan (Abschnitt 5). Sie wirkt auf neue Läufe. Einen wartenden Lauf abbrechen und neu
starten. Die Variable ändert nichts an PRs aus Forks, sie laufen auf `ubuntu-latest`.

## 5. SonarQube (eigener Server)

- Workflow `.github/workflows/sonarqube.yml`, fest auf `[self-hosted, xeon]`: Der Server läuft auf derselben
  Maschine und ist nur von dort unter dieser Adresse erreichbar
- `sonar-project.properties` im Repo-Root; Coverage via `go test -coverprofile`
- Host: `http://172.19.0.1:9000` im Workflow (der Server aus Sicht des Runner-Netzes). Die Runner-Firewall
  gibt nur diesen Port frei. Zurück auf den Mac: `[self-hosted, kube-pulse]` mit `http://localhost:9000`
  (braucht den SSH-Tunnel zum Server)
- Token: Repo-Secret `SONAR_TOKEN` muss einmalig gesetzt werden:
  `gh secret set SONAR_TOKEN --repo marcobockelbrink/kube-pulse` (Token aus diesem SonarQube: My Account -> Security)

## 6. Runner-Keeper (JIT-Ephemeral-Workaround)

JIT-registrierte Runner werden serverseitig nach Jobs entfernt (ephemeral). Der
Keeper `~/actions-runners/kube-pulse-keeper.sh` (LaunchAgent
`com.kubemobadmin.kube-pulse.keeper`) registriert fehlende Runner alle 30s per
JIT-Config neu und startet den Listener-Prozess. Token fuer den LaunchAgent-Kontext:
`~/actions-runners/.gh-token` (chmod 600).

### PATH und Umgebung der Runner (`.path`, `.env`)

Der Runner gibt Jobs nur den PATH aus der Datei `.path` im Runner-Verzeichnis
mit, dazu die Variablen aus `.env`. Fehlen die Dateien, bekommen die Jobs nur
`/usr/bin:/bin:/usr/sbin:/sbin`. Dann fehlen alle Werkzeuge aus Homebrew,
etwa `helm` und `xcodegen`. Typische Fehler sind
`helm: command not found` und `xcodegen fehlt auf dem Runner`.

Der Keeper baut jedes Runner-Verzeichnis beim Neuregistrieren aus der Vorlage
`~/actions-runners/_runner-base-kube-pulse` neu auf. Die beiden Dateien müssen
deshalb **in der Vorlage** liegen, sonst sind sie nach der nächsten
Neuregistrierung wieder weg. Seit 17.12.2026 liegen sie dort und in den drei
Runner-Verzeichnissen (chmod 600):

- `.path`: eine Zeile, z. B.
  `/Users/marco/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin:/Users/marco/Library/Android/sdk/platform-tools`
- `.env`: `LANG`, `JAVA_HOME`, `ANDROID_HOME` und `AGENT_TOOLSDIRECTORY`,
  dieselben Werte wie bei den übrigen Runnern auf dem Mac. Mit
  `AGENT_TOOLSDIRECTORY` teilen sich die Runner einen Zwischenspeicher für die
  Werkzeuge, die `actions/setup-go` herunterlädt.

Ein laufender Listener liest die Dateien nur beim Start. Nach einer Änderung
den Listener deshalb beenden (`kill -TERM $(cat <runner-dir>/listener.pid)`).
Der Keeper registriert den Runner dann innerhalb von etwa 30 s neu und startet
ihn wieder. Jobs, die schon zugeteilt waren, danach noch einmal starten
(`gh run rerun <id> --failed`).

Prüfen, ob ein Job den richtigen PATH bekommt: Der Schritt „Werkzeuge prüfen“
im iOS-Job gibt den PATH aus, wenn ein Werkzeug fehlt.

Läuft die Go-Prüfung einmal mit `go: no such tool "asm"` in einen Fehler,
haben vermutlich zwei Runner gleichzeitig dieselbe Go-Version in den
gemeinsamen Zwischenspeicher entpackt. Den Job einfach noch einmal starten.

### SonarQube-Container

Der Job `sonar` braucht die Container `sonarqube-db` und `sonarqube` auf dem Server.
Bei `Connection refused` auf `172.19.0.1:9000` beide auf dem Server starten
(`docker start sonarqube-db sonarqube`) und warten, bis
`curl -s localhost:9000/api/system/status` den Status `UP` meldet.
