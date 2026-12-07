# Design: Container-Image + Helm-Chart, erster Betrieb auf docker-lab

Stand: 2026-12-07 · Status: Entwurf zur Freigabe durch Marco

## Absicht

Der Agent soll erstmals so laufen, wie er gedacht ist: als Pod im Cluster, mit
allen Sicherheitsschichten aus v0.1.0/M8. Zuerst auf `docker-lab`, erreichbar
per Port-Forward. Das Image wird so gebaut und veröffentlicht, wie es später auch
für echte Cluster gebraucht wird.

## Entscheidungen von Marco (2026-12-07)

- Erster Cluster: **docker-lab**, Zugriff **per Port-Forward**.
- Image über **GHCR**, gebaut und signiert von der CI (Variante A).
- `/etc/hosts`-Eintrag `127.0.0.1 host.docker.internal` auf dem Mac ist ok
  (damit Mac und Pod den Dev-Keycloak unter derselben Issuer-URL erreichen).

## Ziele

1. **Image** `ghcr.io/marcobockelbrink/kube-pulse`: Multi-Stage-Build, Basis
   `gcr.io/distroless/static-debian13:nonroot` (per Digest gepinnt),
   statisch gebaut (`CGO_ENABLED=0`, `-trimpath`), linux/amd64 + linux/arm64,
   läuft als UID 65532.
2. **CI-Workflow `image.yml`**: bei Push auf `main` → Tag `sha-<kurz>` und
   `main`; bei Tag `v*` → Versions-Tag. Signiert per cosign keyless (OIDC der
   Action), SBOM (SPDX) als Attestation. Nicht für Fork-PRs; bei PRs nur bauen,
   nicht pushen. Rechte: `contents: read`, `packages: write`, `id-token: write`.
3. **Helm-Chart** `deploy/helm/kube-pulse`:
   - Deployment (Default 2 Replikas), Ports 9090 (Puls, mTLS) und 9443 (Anmeldung).
   - Pod-Sicherheit: `runAsNonRoot`, `readOnlyRootFilesystem`, alle
     Capabilities entfernt, `allowPrivilegeEscalation: false`, Seccomp
     `RuntimeDefault`, `automountServiceAccountToken` nur für den Agenten.
     Namespace-Label `pod-security.kubernetes.io/enforce: restricted` (Doku).
   - Ressourcen-Requests/Limits, Liveness/Readiness per TCP-Probe auf 9090
     (kein unauthentifizierter Health-Endpunkt).
   - RBAC: ServiceAccount + ClusterRole `get/list/watch` pods/nodes,
     `create subjectaccessreviews` – sonst nichts.
   - Secrets per Name (vom Betreiber angelegt, der Chart erzeugt **keine**
     Schlüssel): Server-TLS, Client-Root-CA, Enrollment-CA (optional),
     OIDC-CA (optional); ConfigMap mit `issuers.yaml` aus Values.
   - Service (ClusterIP), `externalTrafficPolicy` als Value für spätere
     LoadBalancer (Default `Local`, Hinweis zum Limit je IP).
   - NetworkPolicy: eingehend nur 9090/9443, ausgehend nur DNS, Kubernetes-API
     und die konfigurierten IdP-Ziele (Values). Hinweis: Auf docker-lab
     (Flannel) **nicht durchgesetzt**.
   - PodDisruptionBudget (`minAvailable: 1`).
   - Image per Digest oder Tag, `imagePullPolicy: IfNotPresent`.
4. **docker-lab-Setup** `hack/dev/docker-lab.sh`: Namespace mit PSA-Label,
   Secrets aus `dev-certs.sh`-Ausgabe, `helm upgrade --install` mit
   `hack/dev/docker-lab-values.yaml`, Port-Forward 9090/9443. Arbeitet nur mit
   ausdrücklicher kubeconfig/Kontext `admin@docker-lab`, nie mit dem aktiven.
5. **Dev-Keycloak**: Hostname `https://host.docker.internal:8443`,
   Server-Zertifikat aus `dev-certs.sh` mit SAN `host.docker.internal`.

## Nicht-Ziele

- cert-manager, Ingress/LoadBalancer, DNS, echte Cluster (kommt mit dem
  ersten echten Cluster).
- HorizontalPodAutoscaler, Monitoring-Integration (ServiceMonitor).
- Ein eigener Health-Endpunkt.

## Anti-Ziele

- Schlüssel oder Passwörter im Chart, in Values-Dateien im Repo oder im Image.
- Mehr Cluster-Rechte als lesen + SubjectAccessReview.
- Ein Image als root oder mit Shell.
- Ein ungeprüfter Pfad von der CI ins Registry (Fork-PRs pushen nie).

## Tests

- **Chart:** `helm lint`, `helm template` gegen Golden-Checks per Go-Test
  (`deploy/helm/kube-pulse` gerendert): Pod-Sicherheitsfelder gesetzt, RBAC
  genau die erlaubten Verben, keine Secrets mit Daten im Chart, NetworkPolicy
  vorhanden, Enrollment-Port nur bei gesetzter Enrollment-CA.
- **Image:** lokaler Build, `docker run … --help`-artiger Start ohne Konfig
  muss mit Fehler enden (kein Klartextbetrieb), läuft als UID 65532, keine Shell.
- **Ende zu Ende auf docker-lab:** Install mit dem CI-Image, Port-Forward,
  `kubepulse login`/`enroll`/`get` mit `alice` gegen Keycloak über
  `host.docker.internal` → Puls aus dem echten Cluster; `bob` → abgewiesen.
- Workflow: YAML-Prüfung; echter Lauf beim ersten Merge.

## Für den Umsetzenden offen

- Struktur der Templates, Namen der Values.
- Ressourcenwerte (Startwerte konservativ).
