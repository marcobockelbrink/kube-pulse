# Absicherung der gRPC-API (Betrieb)

Stand: 2026-12-06 · Design: `docs/superpowers/specs/2026-12-06-grpc-security-design.md` · ADR-002

Jeder Aufruf der `PulseService`-API muss vier Prüfungen bestehen, in dieser Reihenfolge:

1. **mTLS:** TLS 1.3. Das Gerät zeigt ein Zertifikat der **Client-CA** vor, ausgestellt für `clientAuth`. Ohne gültiges Zertifikat bricht schon der Handshake ab. Die Gültigkeit wird zusätzlich bei jedem Aufruf geprüft, weil Verbindungen länger leben können als das Zertifikat.
2. **OIDC-Token:** `authorization: Bearer <token>` von einem konfigurierten Issuer (Keycloak oder Zitadel). Geprüft werden Signatur (RS256/ES256), Issuer, Audience, Ablauf und `nbf`. Hat das Token mehrere Audiences, muss `azp` die kube-pulse-Client-ID sein (Tokens anderer Apps werden abgelehnt).
3. **Bindung:** Die Person im Zertifikat (`kubepulse://<issuer>/<sub>`) muss die Person im Token sein.
4. **RBAC:** Per `SubjectAccessReview` braucht die Person `get` auf `pulses.kubepulse.io`.

Klartext oder einen Modus ohne Anmeldung gibt es nicht. Ohne Zertifikat, Client-CA und Issuer-Liste startet der Agent nicht.

## Antworten an die App

| Code | Bedeutung | Was die App tun sollte |
|---|---|---|
| `Unauthenticated` | Token fehlt, ist abgelaufen oder ungültig | Token erneuern (OIDC-Refresh) bzw. neu anmelden |
| `PermissionDenied` | Zertifikat und Token passen nicht zusammen, oder RBAC verweigert | Hinweis anzeigen, **nicht** in Schleife wiederholen |
| `Unavailable` | IdP oder Kubernetes-API nicht erreichbar, oder Stream-Höchstdauer erreicht | später erneut versuchen, Zugangsdaten **behalten** |
| `ResourceExhausted` | mehr als 10 Fehlversuche je Gerät pro Minute | 1 Minute warten |

Laufende Streams werden alle 5 Minuten neu geprüft. Sie enden beim Ablauf des Tokens und spätestens nach 1 Stunde.

## Einrichtung

### 1. Server-Zertifikat

Am besten mit cert-manager als Secret `kube-pulse-tls` (`tls.crt`, `tls.key`), gemountet nach `/etc/kube-pulse/tls/`. Der Agent lädt Änderungen ohne Neustart (Prüfung alle 30 s).

### 2. Client-CA

Eigene CA **nur** für Geräte. Sie ist getrennt von der Server-CA und darf keine Server-Zertifikate ausstellen. Der **private Schlüssel bleibt außerhalb des Clusters** (z. B. offline oder im Passwort-Tresor). Im Cluster liegt nur `ca.crt` (ConfigMap oder Secret → `/etc/kube-pulse/client-ca/ca.crt`).

### 3. Geräte-Zertifikat ausstellen

Das Gerät erzeugt Schlüssel und CSR selbst (EC P-256; iOS: Secure Enclave, Android: Keystore). Dann:

```sh
hack/sign-client-csr.sh device.csr keycloak <sub-der-person> client-ca.crt client-ca.key device.crt
```

- `<sub-der-person>` ist der **`sub`-Claim** im IdP, nicht der Benutzername. Der Benutzername lässt sich ändern und wird nur im Audit-Log genutzt.
- Laufzeit: 30 Tage. Ein verlorenes Gerät ist spätestens nach Ablauf wertlos. Sofort sperren: die Person im IdP deaktivieren oder aus der RBAC-Gruppe nehmen.

### 4. OIDC-Issuer

Beispiel: `deploy/examples/issuers.yaml` → `/etc/kube-pulse/oidc/issuers.yaml`.

- **Keycloak:** Client `kube-pulse` (public, PKCE) anlegen. Einen Audience-Mapper anlegen, damit `kube-pulse` im `aud` steht, und einen Group-Mapper (`groups`) **mit vollem Pfad** („Full group path“ an). Der Agent übernimmt Gruppen unverändert (`/kube-pulse-viewers`). So kann eine gleichnamige Untergruppe (`/team-x/kube-pulse-viewers`) keine Rechte erben.
- **Zitadel:** Im Projekt eine Native App anlegen. „Assert Roles on Authentication“ einschalten. `audience` ist die Projekt- bzw. Client-ID, `groupsClaim` ist `urn:zitadel:iam:org:project:roles`.

### 5. RBAC

Beispiel: `deploy/examples/rbac.yaml`. Der Agent darf nur lesen und `subjectaccessreviews` anlegen. App-Nutzer bekommen `kube-pulse-viewer`, z. B. über die Gruppe `keycloak:/kube-pulse-viewers` (Keycloak, voller Pfad) bzw. `zitadel:kube-pulse-viewers` (Zitadel-Projektrolle). Das gibt **keine** echten Leserechte im Cluster.

## Lokale Entwicklung

```sh
hack/dev-certs.sh ~/kube-pulse-dev keycloak <sub>
kube-pulse-agent --kubeconfig ~/.kube/docker-lab \
  --tls-cert ~/kube-pulse-dev/tls.crt --tls-key ~/kube-pulse-dev/tls.key \
  --client-ca ~/kube-pulse-dev/ca.crt --oidc-config ./issuers.yaml
```

Gegen Test-Cluster immer mit eigener kubeconfig bzw. ausdrücklichem Kontext arbeiten, nie mit dem gerade aktiven.

## Audit-Log

Je Aufruf eine Zeile (`audit=true`, `method`, `peer`, `cert_serial`, `issuer`, `sub`, `username`, `result`, `duration_ms`). Bei Ablehnungen kommen `reason` (nur im Log, nie an den Client) sowie `cert_issuer`/`cert_sub` aus dem Gerätezertifikat dazu. Tokens und Claims werden nie geloggt.

## Grenzen

Nachricht max. 4 KiB, Header max. 16 KiB, max. 1024 gleichzeitige Verbindungen insgesamt und 64 je Quell-IP bzw. IPv6-/64-Netz (`--max-conns-per-ip`; eine einzelne Quelle kann nicht alle Plätze belegen), 16 Streams je Verbindung, Keepalive frühestens alle 30 s, Verbindung max. 1 h (+5 min Übergang), Handshake max. 5 s. **Hinter einem Layer-4-Load-Balancer ohne Client-IP-Erhalt** teilen sich alle Clients eine Quell-IP: dann Client-IP erhalten (z. B. `externalTrafficPolicy: Local`), oder `--max-conns-per-ip` anheben und Verbindungs-Limits je Client am Load Balancer setzen. Rate-Limit: 10 Fehlversuche je Gerätezertifikat (Fingerprint) pro Minute, auch bei parallelen Aufrufen. Discovery eines ausgefallenen Issuers höchstens alle 30 s, JWKS-Neuladen höchstens alle 30 s.
