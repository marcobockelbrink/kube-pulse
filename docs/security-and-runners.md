# Security setup and self-hosted runners (kube-pulse)

**English** · [Deutsch](security-and-runners.de.md)

As of: 2026-12-26 — everything active for `github.com/marcobockelbrink/kube-pulse` (public).

## 1. GitHub security features (repo settings, active immediately)

Enabled through the REST API (`gh api`), no Actions needed:

| Feature | Status | API |
|---|---|---|
| Secret Scanning | enabled | `PATCH /repos/{o}/{r}` → `security_and_analysis.secret_scanning` |
| Secret Scanning Push Protection | enabled | `security_and_analysis.secret_scanning_push_protection` |
| Dependabot Alerts (Vulnerability Alerts) | enabled | `PUT /repos/{o}/{r}/vulnerability-alerts` |
| Dependabot Security Updates (automated security fixes) | enabled | `PUT /repos/{o}/{r}/automated-security-fixes` (visible as `dependabot_security_updates`) |
| Private Vulnerability Reporting | enabled | `PUT /repos/{o}/{r}/private-vulnerability-reporting` |
| CodeQL Code Scanning | through a workflow (see below) | `.github/workflows/codeql.yml` |

For public repos, Secret Scanning, Push Protection and CodeQL are free.

Note: Secret Scanning validity checks stay `disabled` for now (provider-dependent).

### Secret scan in the repo (both apps, agent, relay)

In addition to GitHub's Secret Scanning, the same for all parts of the repo:

- **Commit hook:** `.githooks/pre-commit` blocks commits that contain secrets (gitleaks over the
  staged changes, output redacted). Turn it on once per clone: `make hooks`
  (`git config core.hooksPath .githooks`). The hook uses the pinned version
  (`scripts/install-gitleaks.sh`, downloaded once to `bin/tools`), or, when offline,
  `gitleaks` from the PATH as a fallback. Without gitleaks it blocks.
- **CI:** The job `secret-scan` checks the whole history of the branch on every PR and push
  (all ancestors of `HEAD`; `scripts/secret-scan.sh`, locally `make secret-scan`). A
  repository or tool error counts as an error (exit 2), never as "clean". gitleaks is pinned by version and by the
  SHA-256 of the release archives (`scripts/install-gitleaks.sh`).
- **Known test data** (64-digit hex test vectors in relay tests and `testdata/push`,
  deliberately truncated PEM stubs in the FCM test) is allowed in `.gitleaks.toml` by value and path,
  not by commit or line; this survives squash merges. The same value
  outside these test files is still reported. Add new entries only after checking that it is
  not a real secret. The same rules apply in the hook (staged changes only).
- **`.gitignore`** excludes `.env` files as well as signing and credential files of both apps: `*.p12`, `*.jks`,
  `*.keystore` (Android upload key), `*.p8`, `*.mobileprovision` (Apple),
  `google-services.json`, `GoogleService-Info.plist` (Firebase).
- Tests for this: `scripts/tests/secret_scan_test.sh` (hook blocks and redacts, ignore rules,
  history scan).

## 2. Dependabot

`.github/dependabot.yml`: `gomod` (max. 10 open PRs), `github-actions` and `docker`, each weekly.

## 3. Workflows — own branches on self-hosted runners, forks on GitHub

For pushes and PRs from own branches, CI, CodeQL and iOS run on
`[self-hosted, kube-pulse]`, the job `build-test` and SonarQube on the Linux runners
`[self-hosted, xeon]` (section 4a). **PRs from forks** (anything whose head repo is not this repo, fail-closed) run
on `ubuntu-latest` (free for public repos): the repo is public, and the
local runners are not rebuilt between jobs. Code from other people's PRs must
therefore run neither on the Mac nor on the Linux runners.

- `.github/workflows/ci.yml` — `go vet` / `go build` / `go test -race` / `govulncheck`
  on push to `main` and on PRs, plus the jobs `secret-scan` and `proto-compat`
- `.github/workflows/codeql.yml` — CodeQL (Go) on push/PR + weekly Mon 03:17 UTC
- `.github/workflows/sonarqube.yml` — own branches only (forks have neither
  access to SonarQube nor `SONAR_TOKEN`); without the token the job fails, so that the scan does not
  silently drop out. Exception: Dependabot runs get no Actions secrets and
  skip the scan with a warning
- `.github/workflows/ios.yml` — tests of the iOS app, only on the Mac; PRs from forks are skipped
- `.github/workflows/android.yml` — `make check` of the Android app, always on `ubuntu-latest`
- `.github/workflows/image.yml` — images of the agent and relay, always on `ubuntu-latest`;
  published and signed only on push
- `.github/workflows/release.yml` — chart (OCI) and CLI archives for the release, always on `ubuntu-latest`

All workflows: `permissions: contents: read` (CodeQL additionally
`security-events: write`; `image.yml` and `release.yml` per job `packages: write` and `id-token: write` for
publishing and signing, `release.yml` also `contents: write` and `attestations: write`), `persist-credentials: false` at checkout, Go version
from `go.mod` (`toolchain` line, currently 1.27.x).

Repo setting: fork PR workflows need approval for **all external
contributors** (`approval_policy: all_external_contributors`), not only for
first-time contributors. This approval is the actual barrier: a fork PR brings
its own version of the workflows and could change `runs-on` to a
self-hosted runner. Before every approval, therefore look at the changes under
`.github/workflows` and do not approve if `runs-on` has been changed.

## 4. Self-hosted runners on the Mac (3, persistent)

They run as user LaunchAgents (no sudo needed), modelled on the existing runner fleet
under `~/actions-runners/`.

| Runner name | Labels | Directory | LaunchAgent |
|---|---|---|---|
| `mac-kube-pulse` | `self-hosted, macOS, ARM64, kube-pulse` | `~/actions-runners/kube-pulse` | `~/Library/LaunchAgents/actions.runner.marcobockelbrink-mac.mac-kube-pulse.plist` |
| `mac-kube-pulse-2` | same | `~/actions-runners/kube-pulse-2` | `...mac-kube-pulse-2.plist` |
| `mac-kube-pulse-3` | same | `~/actions-runners/kube-pulse-3` | `...mac-kube-pulse-3.plist` |

- Runner version: actions-runner **v2.338.2** (osx-arm64)
- Registration: JIT config through `POST /repos/{o}/{r}/actions/runners/generate-jitconfig`
  (the classic `register-token` endpoint answers with 404 for the current
  fine-grained PAT). The decoded JIT config supplies `.runner` / `.credentials` /
  `.credentials_rsaparams` directly to the runner directory; `Ephemeral` was set to
  `False` (persistent runners instead of one-shot).
- Logs: `~/Library/Logs/actions.runner.marcobockelbrink-mac.mac-kube-pulse*/` and
  `<runner-dir>/_diag/`
- Check the status: `gh api repos/marcobockelbrink/kube-pulse/actions/runners --jq '.runners[] | {name, status}'`
- Restart a single runner: `launchctl kickstart -k gui/$(id -u)/<label>`
- Remove a runner: `gh api -X DELETE repos/marcobockelbrink/kube-pulse/actions/runners/<id>`
  + `launchctl bootout gui/$(id -u)/<label>` + delete the directory

## 4a. Self-hosted runners on Linux (3, persistent)

`server-kube-pulse-1` to `-3`, labels `self-hosted, Linux, X64, xeon`. They
run as containers with classic registration (no JIT, no keeper) and only process the jobs `build-test` from `ci.yml` and `sonar` from `sonarqube.yml`.
`helm` is missing from the image, the jobs install it themselves (`azure/setup-helm`).

Because the repo is public, the containers are hardened:

- no Docker socket and no Docker tools
- no `sudo`, no capabilities, `no-new-privileges`; jobs run as the user
  `runner` and cannot install additional packages with `apt`
- a separate Docker network instead of the host network

Jobs that need Docker or `sudo` therefore do not belong on these runners.
They are created with the server's setup script (not in this repo),
called as `setup.sh kube-pulse:3:hardened`. The runners are not rebuilt
between jobs, so the approval of fork PRs (section 3) remains necessary.

**Back to the Mac**, for example when the server is off, without a commit:

```sh
gh variable set BUILD_TEST_RUNNER --repo marcobockelbrink/kube-pulse --body '["self-hosted","kube-pulse"]'
# back to Linux:
gh variable delete BUILD_TEST_RUNNER --repo marcobockelbrink/kube-pulse
```

The variable only moves `build-test`, not the SonarQube scan (section 5). It affects new runs. Cancel a waiting run and start it
again. The variable changes nothing for PRs from forks, they run on `ubuntu-latest`.

## 5. SonarQube (own server)

- Workflow `.github/workflows/sonarqube.yml`, fixed to `[self-hosted, xeon]`: the server runs on the same
  machine and is only reachable from there under this address
- `sonar-project.properties` in the repo root; coverage through `go test -coverprofile`
- Host: `http://172.19.0.1:9000` in the workflow (the server as seen from the runner network). The runner
  firewall opens only this port. Back to the Mac: `[self-hosted, kube-pulse]` with `http://localhost:9000`
  (needs the SSH tunnel to the server)
- Token: the repo secret `SONAR_TOKEN` must be set once:
  `gh secret set SONAR_TOKEN --repo marcobockelbrink/kube-pulse` (token from this SonarQube: My Account -> Security)

## 6. Runner keeper (JIT ephemeral workaround)

Runners registered through JIT are removed on the server side after jobs (ephemeral). The
keeper `~/actions-runners/kube-pulse-keeper.sh` (LaunchAgent
`com.kubemobadmin.kube-pulse.keeper`) re-registers missing runners every 30s with a
JIT config and starts the listener process. Token for the LaunchAgent context:
`~/actions-runners/.gh-token` (chmod 600).

### PATH and environment of the runners (`.path`, `.env`)

The runner passes jobs only the PATH from the file `.path` in the runner
directory, plus the variables from `.env`. If the files are missing, the jobs only get
`/usr/bin:/bin:/usr/sbin:/sbin`. Then all tools from Homebrew are missing,
such as `helm` and `xcodegen`. Typical errors are
`helm: command not found` and `xcodegen fehlt auf dem Runner` ("xcodegen is missing on the runner").

When re-registering, the keeper rebuilds every runner directory from the template
`~/actions-runners/_runner-base-kube-pulse`. The two files must
therefore be **in the template**, otherwise they are gone again after the next
re-registration. Since 2026-12-17 they have been there and in the three
runner directories (chmod 600):

- `.path`: one line, e.g.
  `/Users/marco/.local/bin:/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin:/Users/marco/Library/Android/sdk/platform-tools`
- `.env`: `LANG`, `JAVA_HOME`, `ANDROID_HOME` and `AGENT_TOOLSDIRECTORY`,
  the same values as for the other runners on the Mac. With
  `AGENT_TOOLSDIRECTORY` the runners share a cache for the
  tools that `actions/setup-go` downloads.

A running listener reads the files only at startup. After a change,
therefore stop the listener (`kill -TERM $(cat <runner-dir>/listener.pid)`).
The keeper then re-registers the runner within about 30 s and starts
it again. Afterwards, restart jobs that had already been assigned
(`gh run rerun <id> --failed`).

To check whether a job gets the right PATH: the step "Werkzeuge prüfen" (check tools)
in the iOS job prints the PATH if a tool is missing.

If the Go check ever fails with `go: no such tool "asm"`,
two runners have probably unpacked the same Go version into the
shared cache at the same time. Simply start the job again.

### SonarQube containers

The job `sonar` needs the containers `sonarqube-db` and `sonarqube` on the server.
On `Connection refused` at `172.19.0.1:9000`, start both on the server
(`docker start sonarqube-db sonarqube`) and wait until
`curl -s localhost:9000/api/system/status` reports the status `UP`.
