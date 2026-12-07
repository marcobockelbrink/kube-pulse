# Helm-Chart kube-pulse

Installiert den kube-pulse-Agenten: rein lesender Puls des Clusters über gRPC
mit mTLS, OIDC und Kubernetes-RBAC.

Der Chart legt **keine Schlüssel** an. Vorher anlegen (Namen frei wählbar):

| Value | Secret | Pflicht |
|---|---|---|
| `tls.secretName` | Typ `kubernetes.io/tls`, Server-Zertifikat | ja |
| `clientCA.secretName` | Key `ca.crt`, Root-CA der Geräte | ja |
| `enrollCA.secretName` | Typ `kubernetes.io/tls`, Zwischen-CA für die Geräte-Anmeldung | nein (sonst kein Port 9443) |
| `oidcCA.secretName` | Key `ca.crt`, private CA der OIDC-Issuer | nein |

Außerdem Pflicht: `issuers` (wie `deploy/examples/issuers.yaml`) und, solange
`networkPolicy.enabled`, `networkPolicy.apiServerCIDRs`.

Ablauf, Signaturprüfung und alle Werte: [docs/deploy.md](../../../docs/deploy.md).
