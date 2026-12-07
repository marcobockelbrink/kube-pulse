# Container-Image + Helm-Chart (docker-lab) Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Der Agent läuft als gehärteter Pod auf docker-lab (Image aus GHCR, signiert, Helm-Chart) und ist per Port-Forward mit `kubepulse login/enroll/get` nutzbar.

**Architecture:** Statisches Go-Binary in distroless (nonroot). Ein Helm-Chart rendert Deployment, RBAC, ConfigMap, Service, NetworkPolicy und PDB; Schlüssel kommen nur als vom Betreiber angelegte Secrets herein. Go-Tests rendern das Chart mit `helm template` und prüfen die Sicherheitsfelder typisiert. Ein Skript richtet docker-lab ein, ein zweiter e2e-Test fährt den Anmeldeablauf gegen den Pod.

**Tech Stack:** Go 1.26, Docker buildx, Helm v4 (Chart apiVersion v2), GitHub Actions (docker/*, sigstore/cosign-installer, anchore/sbom-action), Talos docker-lab.

**Spec:** `docs/superpowers/specs/2026-12-07-deployment-design.md`

## Global Constraints

- Image: `ghcr.io/marcobockelbrink/kube-pulse`, Basis `gcr.io/distroless/static-debian13:nonroot` per Digest, `CGO_ENABLED=0`, `-trimpath`, `linux/amd64` + `linux/arm64`, UID/GID 65532, kein Shell.
- Builder-Image ebenfalls per Digest gepinnt (`golang:1.26.11-bookworm@sha256:…`, Digest per `docker buildx imagetools inspect` ermitteln).
- Fremde Actions per Commit-SHA gepinnt (Tag als Kommentar dahinter); `persist-credentials: false`; Workflow-Default `permissions: contents: read`, Schreibrechte nur im Push-Job.
- Chart erzeugt **keine** Secrets mit Daten; keine Schlüssel/Passwörter im Repo oder Image.
- ClusterRole exakt: `""`/`pods,nodes` → `get,list,watch`; `authorization.k8s.io`/`subjectaccessreviews` → `create`. Sonst nichts.
- Ports: 9090 `pulse` (mTLS), 9443 `enroll` (nur bei gesetzter Enrollment-CA).
- Alles gegen docker-lab nur mit expliziter kubeconfig **und** `--context admin@docker-lab`; nie der aktive Kontext (Staging).
- Dev-Keycloak-Issuer: `https://host.docker.internal:8443/realms/kube-pulse` (Mac: `/etc/hosts` → 127.0.0.1; Pods: Docker-Gateway 192.168.65.254, geprüft: Container erreichen Host-Dienste auf 127.0.0.1).

## Abweichung vom Spec, zur Bestätigung durch Marco

- **`image.yml` läuft auf `ubuntu-latest`, nicht auf den Mac-Runnern.** Grund: Registry-Login (`packages: write`) und die OIDC-Signatur-Identität sollen nicht auf dem gemeinsam genutzten Mac landen (Docker-Credential-Store, Keychain); für public Repos kostet das keine Minuten. `ci.yml` bleibt auf den Mac-Runnern.
- **e2e gegen den Pod erst nach dem Merge** (Task 7): Das Image entsteht erst beim Push auf `main`; docker-lab kann kein lokal gebautes Image laden. Fehler daraus → eigener Fix-PR.
- **GHCR-Sichtbarkeit:** Ein neues Paket ist evtl. privat. Dann muss Marco es einmal auf „public“ stellen (Außenwirkung → seine Entscheidung); sonst bräuchte docker-lab ein Pull-Secret mit PAT.

## Review Focus

1. **Enrollment-CA fehlt** → kein Port 9443 im Container, Service und NetworkPolicy, kein Mount; Agent startet trotzdem (Test in Task 3).
2. **`networkPolicy.enabled` ohne API-Server-CIDRs** → `helm template` bricht mit klarer Meldung ab statt eine Policy zu rendern, die den Agenten vom API-Server abschneidet (Test in Task 4).
3. **Image-Digest gesetzt** → Image-Referenz `repo@sha256:…`, Tag wird ignoriert (Test in Task 3).
4. **Skript gegen falschen Cluster** → `docker-lab.sh` bricht ab, wenn die kubeconfig keinen Kontext `admin@docker-lab` hat; jeder kubectl/helm-Aufruf trägt `--context` (Test in Task 6: Lauf mit Fremd-kubeconfig endet mit Exit ≠ 0 ohne API-Aufruf).
5. **Probes gegen mTLS-Port** → TCP-Probe darf weder das Per-IP-Limit (64) erschöpfen noch Audit-Log fluten; Probe-Periode 10 s, einzelne Verbindung (manuell in Task 7 prüfen: Pod-Logs nach 2 min ohne Audit-Spam).

---

### Task 1: Dev-Keycloak und Dev-Zertifikate auf `host.docker.internal`

**Files:**
- Modify: `hack/dev-certs.sh:29` (SAN), `hack/dev/keycloak/compose.yaml:12`, `hack/dev/keycloak/README.md:18`, `docs/security-grpc.md:87`
- Modify: `test/e2e/enroll_test.go:42` (Issuer aus Env)

**Interfaces:**
- Produces: `tls.crt` mit SAN `DNS:localhost,DNS:host.docker.internal,DNS:kube-pulse.kube-pulse.svc,IP:127.0.0.1`; e2e-Helfer `issuerURL(t) string` = `KUBE_PULSE_E2E_ISSUER` oder Default `https://host.docker.internal:8443/realms/kube-pulse`.

Konfiguration/Doku, kein neuer Test (CLAUDE.md-Ausnahme); bestehende Suite ist die Prüfung.

- [ ] **Step 1:** SAN in `dev-certs.sh` erweitern (siehe Interfaces), `KC_HOSTNAME: https://host.docker.internal:8443`, README/Doku-URLs ersetzen, `const issuerURL` → Funktion `issuerURL(t)`.
- [ ] **Step 2:** `bash hack/dev-certs.sh <scratchpad>/kp-dev2 && openssl x509 -in <scratchpad>/kp-dev2/tls.crt -noout -ext subjectAltName` → zeigt alle vier Namen. `go test ./... && go vet -tags e2e ./test/e2e/` grün.
- [ ] **Step 3:** Keycloak mit neuem Zertifikat neu starten, `curl --cacert …/server-ca.crt https://host.docker.internal:8443/realms/kube-pulse/.well-known/openid-configuration` → `issuer` = neue URL. Bestehenden e2e (`TestEnrollmentEndToEnd`) gegen docker-lab laufen lassen → PASS.
- [ ] **Step 4:** Commit `chore(dev): serve dev Keycloak as host.docker.internal for in-cluster use`.

### Task 2: Container-Image

**Files:**
- Create: `Dockerfile`, `.dockerignore`, `hack/test-image.sh`
- Modify: `Makefile` (Targets `image`, `image-test`)

**Interfaces:**
- Produces: `docker build` mit Build-Arg-freiem Multi-Stage; Entrypoint `/kube-pulse-agent`; `hack/test-image.sh <image-ref>` (Exit 0 = alle Prüfungen ok).

- [ ] **Step 1: Failing test** `hack/test-image.sh <ref>` prüft: (a) `docker image inspect` → `Config.User` = `65532:65532`; (b) `docker run --rm <ref>` ohne Konfig endet mit Exit ≠ 0 und stderr enthält `kube-pulse:`; (c) `docker run --rm --entrypoint /bin/sh <ref> -c true` schlägt fehl (keine Shell); (d) `docker run --rm --entrypoint /busybox/sh` schlägt fehl. `set -euo pipefail`, jede Prüfung mit eigener Meldung.
- [ ] **Step 2:** `make image-test` (baut `kube-pulse:dev`, ruft Skript) → FAIL (kein Dockerfile).
- [ ] **Step 3: Dockerfile.** Builder `FROM --platform=$BUILDPLATFORM golang:1.26.11-bookworm@sha256:<digest>`, Module zuerst kopieren (`go mod download`), dann `GOOS=$TARGETOS GOARCH=$TARGETARCH CGO_ENABLED=0 go build -trimpath -ldflags='-s -w' -o /out/kube-pulse-agent ./cmd/agent`. Final `FROM gcr.io/distroless/static-debian13:nonroot@sha256:<digest>`, `COPY --chown=65532:65532`, `USER 65532:65532`, `EXPOSE 9090 9443`, OCI-Labels `org.opencontainers.image.source=https://github.com/marcobockelbrink/kube-pulse`, `licenses` aus `LICENSE`. `.dockerignore`: alles außer `go.mod go.sum cmd internal gen`.
- [ ] **Step 4:** `make image-test` → PASS; zusätzlich `docker buildx build --platform linux/amd64,linux/arm64 .` ohne Fehler.
- [ ] **Step 5:** Commit `feat: distroless container image for the agent`.

### Task 3: Helm-Chart (Kern) mit Go-Golden-Tests

**Files:**
- Create: `deploy/helm/kube-pulse/{Chart.yaml,values.yaml,README.md}`, `templates/{_helpers.tpl,deployment.yaml,serviceaccount.yaml,clusterrole.yaml,clusterrolebinding.yaml,configmap.yaml,service.yaml,pdb.yaml,NOTES.txt}`
- Test: `deploy/helm/chart_test.go` (Package `helm_test`)

**Interfaces:**
- Produces (Values, von Task 4/6 genutzt): `replicaCount` (2), `image.{repository,tag,digest,pullPolicy}` (Tag-Default `.Chart.AppVersion`), `tls.secretName` (Pflicht, Typ `kubernetes.io/tls`), `clientCA.secretName` (Pflicht, Key `ca.crt`), `enrollCA.secretName` (optional, Typ tls), `oidcCA.secretName` (optional, Key `ca.crt`), `issuers` (Liste wie `deploy/examples/issuers.yaml`, Pflicht ≥ 1), `service.{type,externalTrafficPolicy}` (ClusterIP / Local), `resources`, `logLevel`, `pulseInterval`, `maxConnsPerIP`, `enrollRatePerIP`, `podDisruptionBudget.minAvailable` (1).
- Produces (Test-Helfer, von Task 4 genutzt): `render(t, values map[string]any) []runtime.Object` — ruft `helm template t deploy/helm/kube-pulse --namespace kube-pulse -f <tmp>`, dekodiert per `scheme.Codecs.UniversalDeserializer()`; ohne `helm` im PATH `t.Skip`, außer `KUBE_PULSE_REQUIRE_HELM=1` → `t.Fatal`.
- Mount-Pfade = Agent-Defaults: `/etc/kube-pulse/tls/`, `/etc/kube-pulse/client-ca/ca.crt`, `/etc/kube-pulse/oidc/issuers.yaml`; Enrollment `/etc/kube-pulse/enroll-ca/tls.{crt,key}` → `--enroll-ca-cert/--enroll-ca-key`; OIDC-CA `/etc/kube-pulse/oidc-ca/ca.crt` → `--oidc-ca`.

- [ ] **Step 1: Failing tests** (`minimalValues` = tls/clientCA-Secretnamen + ein Issuer):
  - `TestPodSecurityHardened`: Pod `runAsNonRoot=true`, `runAsUser=65532`, `seccompProfile=RuntimeDefault`, `automountServiceAccountToken=true` nur am Pod des Agenten; Container `readOnlyRootFilesystem=true`, `allowPrivilegeEscalation=false`, `capabilities.drop=[ALL]`, keine `add`; Liveness+Readiness `tcpSocket.port=pulse`; Requests und Limits gesetzt.
  - `TestRBACExactlyReadAndSAR`: genau die zwei Regeln aus den Global Constraints, kein `*`, Binding auf den ServiceAccount des Charts.
  - `TestNoSecretsRendered`: kein Objekt vom Kind `Secret`.
  - `TestEnrollPortOnlyWithEnrollCA`: ohne `enrollCA.secretName` kein Port `enroll` in Container/Service, kein `--enroll-ca-*`-Arg, kein Volume; mit gesetztem Wert alle vier vorhanden.
  - `TestImageDigestWins`: `image.digest=sha256:aa…` (64 hex) → `repo@sha256:aa…`; ohne Digest `repo:<tag>`.
  - `TestIssuersConfigMap`: ConfigMap-Key `issuers.yaml` parst zu den Issuern aus den Values; ohne Issuer bricht `helm template` ab.
  - `TestPDBAndReplicas`: Deployment 2 Replikas, PDB `minAvailable=1`, selbe Selektoren.
- [ ] **Step 2:** `KUBE_PULSE_REQUIRE_HELM=1 go test ./deploy/helm/...` → FAIL (Chart fehlt).
- [ ] **Step 3:** Chart umsetzen (`apiVersion: v2`, `version: 0.2.0`, `appVersion: "0.2.0"`). Pflichtwerte per `required`. Pod-Annotation mit Checksumme der ConfigMap. `imagePullPolicy` Default `IfNotPresent`. `externalTrafficPolicy` nur bei `LoadBalancer`/`NodePort`.
- [ ] **Step 4:** Tests → PASS; `helm lint deploy/helm/kube-pulse --set …minimal` → 0 Fehler.
- [ ] **Step 5:** Commit `feat(helm): chart with hardened pod, minimal RBAC and golden tests`.

### Task 4: NetworkPolicy

**Files:**
- Create: `deploy/helm/kube-pulse/templates/networkpolicy.yaml`
- Modify: `values.yaml`, `deploy/helm/chart_test.go`

**Interfaces:**
- Consumes: `render`, `minimalValues` aus Task 3.
- Produces: Values `networkPolicy.{enabled (true), apiServerCIDRs ([]), apiServerPort (6443), idpCIDRs ([]), idpPorts ([443]), ingressFrom ([] = von überall)}`.

- [ ] **Step 1: Failing tests:** `TestNetworkPolicyRestrictsTraffic` — Typen Ingress+Egress; Ingress nur Ports 9090 (+9443 nur mit Enrollment-CA); Egress genau: DNS UDP+TCP 53 zu `kube-system`/`k8s-app: kube-dns`, API-CIDRs:apiServerPort, IdP-CIDRs:idpPorts. `TestNetworkPolicyRequiresAPIServer` — enabled ohne `apiServerCIDRs` → `helm template` Fehler mit Text `networkPolicy.apiServerCIDRs`. `TestNetworkPolicyDisabled` — kein Objekt.
- [ ] **Step 2:** → FAIL. **Step 3:** umsetzen (`fail` im Template). **Step 4:** → PASS, `helm lint` ok.
- [ ] **Step 5:** Commit `feat(helm): default-deny network policy with explicit egress`.

### Task 5: CI — Chart-Prüfung und Image-Workflow

**Files:**
- Modify: `.github/workflows/ci.yml` (Steps `helm lint`, Env `KUBE_PULSE_REQUIRE_HELM: "1"` am Test-Step)
- Create: `.github/workflows/image.yml`
- Modify: `.github/dependabot.yml` (Ecosystem `docker` für `/`)

**Interfaces:**
- Consumes: `Dockerfile`, `hack/test-image.sh`.
- Produces: Tags `ghcr.io/marcobockelbrink/kube-pulse:sha-<7>` und `:main` (Push auf main), `:<version ohne v>` (Tag `v*`); cosign-Signatur keyless; SPDX-Attestation.

- [ ] **Step 1:** `ci.yml`: vor dem Test `helm lint deploy/helm/kube-pulse -f deploy/helm/kube-pulse/ci-values.yaml` (Datei mit Minimalwerten, keine Schlüssel); Test-Step mit `KUBE_PULSE_REQUIRE_HELM: "1"`. Prüfen, dass `helm` im PATH des Mac-Runners liegt (`/opt/homebrew/bin`); sonst Pfad im Step ergänzen.
- [ ] **Step 2:** `image.yml`: Trigger `push: branches [main], tags ['v*']`, `pull_request`. Job `build` (alle Events, `ubuntu-latest`, `contents: read`): checkout, qemu, buildx, amd64-Build `load: true` → `hack/test-image.sh`, danach Multi-Arch-Build ohne Push. Job `publish` (`needs: build`, `if: github.event_name == 'push'`, `permissions: contents: read, packages: write, id-token: write`): login ghcr (`GITHUB_TOKEN`), `docker/metadata-action` (Tags oben), `docker/build-push-action` Multi-Arch `push: true`, `provenance: mode=max`, `cosign sign --yes <repo>@<digest>`, `anchore/sbom-action` SPDX-JSON → `cosign attest --yes --type spdxjson`. Alle Actions SHA-gepinnt.
- [ ] **Step 3:** Prüfen: `go run github.com/rhysd/actionlint/cmd/actionlint@v1.7.7` → 0 Befunde; `go test ./...` grün.
- [ ] **Step 4:** Commit `ci: build, sign and publish the agent image; lint the chart`.

### Task 6: docker-lab-Setup und Doku

**Files:**
- Create: `hack/dev/docker-lab.sh`, `hack/dev/docker-lab-values.yaml`, `docs/deploy.md`
- Modify: `README.md` (Abschnitt Betrieb → Link), `hack/dev/keycloak/README.md` (Verweis)

**Interfaces:**
- Produces: `hack/dev/docker-lab.sh install <kubeconfig> <certs-dir> <image-ref>`, `… forward <kubeconfig>` (Port-Forward `127.0.0.1:19090→9090`, `127.0.0.1:19443→9443`), `… uninstall <kubeconfig>`.

- [ ] **Step 1: Failing check:** `hack/dev/docker-lab.sh install <kubeconfig-ohne-docker-lab> /x img` muss mit Exit ≠ 0 und Meldung `Kontext admin@docker-lab fehlt` enden (Fremd-kubeconfig im Scratchpad mit Dummy-Kontext). Vorher: Skript fehlt → FAIL.
- [ ] **Step 2: Skript:** `set -euo pipefail`; Guard `kubectl --kubeconfig "$kc" config get-contexts -o name | grep -qx admin@docker-lab`; Wrapper `k() { kubectl --kubeconfig "$kc" --context admin@docker-lab "$@"; }` und `h()` analog für helm (`--kube-context`). Namespace `kube-pulse` mit `pod-security.kubernetes.io/enforce=restricted`. Secrets per `create --dry-run=client -o yaml | apply`: `kube-pulse-tls` (tls.crt/key), `kube-pulse-client-ca` (ca.crt), `kube-pulse-enroll-ca` (tls aus enroll-ca.crt/.key), `kube-pulse-oidc-ca` (server-ca.crt). `helm upgrade --install --wait` mit Values-Datei und `--set image.repository/tag` aus `<image-ref>`. Keine Schlüssel auf stdout.
- [ ] **Step 3: Values:** Issuer `keycloak` → `https://host.docker.internal:8443/realms/kube-pulse`, Audience `kube-pulse`; `networkPolicy.apiServerCIDRs` = Endpoint-IP aus `kubectl get endpoints kubernetes` (/32), `idpCIDRs: [192.168.65.254/32]`, `idpPorts: [8443]`; Kommentar: Flannel setzt NetworkPolicy nicht durch.
- [ ] **Step 4:** Check aus Step 1 → PASS; `shellcheck hack/dev/docker-lab.sh` (falls installiert) ohne Befund; `helm template … -f hack/dev/docker-lab-values.yaml` rendert.
- [ ] **Step 5: Doku** `docs/deploy.md`: Secrets anlegen (Namen/Keys), PSA-Label, Values-Tabelle, Signatur prüfen (`cosign verify … --certificate-identity-regexp '^https://github.com/marcobockelbrink/kube-pulse/.github/workflows/image.yml@' --certificate-oidc-issuer https://token.actions.githubusercontent.com`), docker-lab-Ablauf, Hinweis Enrollment-Limit je Replika und Per-IP-Limit hinter LoadBalancer.
- [ ] **Step 6:** Commit `feat(dev): docker-lab install script and deployment docs`.

### Task 7: e2e gegen den Pod, Reviews, PR, Abnahme

**Files:**
- Modify: `test/e2e/enroll_test.go` (Ablauf in Helfer `enrollFlow(t, ctx, pulseAddr, enrollAddr string)` und RBAC in `grantViewers(t, ctx, cs)` auslagern)
- Create: `test/e2e/deployed_test.go`

**Interfaces:**
- Consumes: `issuerURL(t)` (Task 1), `docker-lab.sh forward` (Task 6).
- Produces: `TestDeployedAgent` — Env `KUBE_PULSE_E2E_PULSE_ADDR` (z. B. `127.0.0.1:19090`), `KUBE_PULSE_E2E_ENROLL_ADDR`, plus die bestehenden Env-Variablen; alice: login → enroll → get liefert Puls mit Nodes > 0; bob: enroll → `PermissionDenied` bzw. get → `PermissionDenied`.

- [ ] **Step 1:** Refactor + `TestDeployedAgent` schreiben; ohne Env → Skip; `go vet -tags e2e ./test/e2e/` grün; `TestEnrollmentEndToEnd` weiter PASS.
- [ ] **Step 2:** Volle Suite (`set -o pipefail; go test -race ./... && KUBE_PULSE_REQUIRE_HELM=1 go test ./deploy/helm/...`), `go vet`, `helm lint` grün → `code-reviewer` → `sicherheits-review` (Schwerpunkt: Workflow-Rechte, Chart-Härtung, NetworkPolicy, Skript-Kontext) → Befunde fixen.
- [ ] **Step 3:** Push, `gh pr create` (Beschreibung, Tests, Reviews, Abweichungen oben), CI grün → `gh pr merge <n> --squash --delete-branch`.
- [ ] **Step 4 (nach Merge):** `image.yml`-Lauf grün; `cosign verify` ok; GHCR-Sichtbarkeit prüfen (privat → Marco fragen). `docker-lab.sh install … ghcr.io/marcobockelbrink/kube-pulse:sha-<7>`, `forward`, `TestDeployedAgent` → PASS; Pod-Logs 2 min ohne Probe-Spam (Review Focus 5). Fehler → `fix/…`-PR.
- [ ] **Step 5:** Ergebnis an Marco; Release v0.2.0 erst auf seinen Zuruf.
