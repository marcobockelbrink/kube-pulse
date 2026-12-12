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

### 2. Client-PKI: Root-CA und Zwischen-CA

- **Root-CA** (nur für Geräte, getrennt von der Server-CA): Der Schlüssel bleibt **offline**. Die Root-CA signiert ausschließlich Zwischen-CAs. Im Cluster liegt nur `ca.crt` (→ `--client-ca`).
- **Zwischen-CA („Enrollment-CA“)**: Gilt 90 Tage, hat pathlen 0, ist nur für `clientAuth` gedacht und darf per Name-Constraints nur Identitäten der konfigurierten Issuer ausstellen. Sie liegt als Secret im Cluster (→ `--enroll-ca-cert`/`--enroll-ca-key`).
  ```sh
  hack/issue-enrollment-ca.sh root.crt root.key ./out keycloak zitadel
  ```
  **Erneuern etwa alle 60 Tage.** Geräte-Zertifikate enden spätestens mit ihrer Zwischen-CA.
  Das Skript erlaubt immer auch den Host `invite` (`kubepulse-invite://invite/…`), den Einladungen brauchen; `invite` ist als Issuer-Name gesperrt. Mit `--invites` startet der Agent nur, wenn seine Zwischen-CA `invite` erlaubt: Ältere Zwischen-CAs vorher mit dem Skript neu ausstellen.
- Die Puls-API nimmt nur Ketten **Gerät → Zwischen-CA → Root** an. Zertifikate, die direkt von der Root signiert sind, werden abgelehnt.
- **Upgrade von v0.1.0:** Geräte-Zertifikate aus v0.1.0 (direkt von der Client-CA signiert) werden **sofort** nach dem Upgrade abgelehnt. Die Geräte müssen sich per `kubepulse enroll` bzw. App neu anmelden. Eine Übergangsfrist gibt es bewusst nicht, weil eine Ausnahme für 2er-Ketten die Zwischen-CA-Pflicht aushebeln würde.

### 3. Geräte-Anmeldung (automatisch, `EnrollService` auf `:9443`)

Die App bzw. `kubepulse enroll` erzeugt einen Schlüssel (EC P-256; auf dem Handy im Secure Enclave bzw. Android-Keystore) und schickt eine CSR mit ihrem OIDC-Token an `--enroll-addr` (Standard `:9443`). Dort gilt nur Server-TLS, ein Client-Zertifikat ist nicht nötig. Die Puls-API auf `:9090` bleibt bei hartem mTLS.

Der Agent stellt ein Zertifikat nur aus, wenn alle Bedingungen erfüllt sind:
- **Frischer Login:** `auth_time` liegt höchstens 5 Minuten zurück. Per Refresh erneuerte Tokens reichen nicht. Antwort sonst: `Unauthenticated` „fresh login required“; die App startet dann den Login mit `prompt=login`. Hat das Access-Token kein `auth_time` (Zitadel, RFC 9068), schickt die App das ID-Token ihres frischen Logins im Feld `id_token` mit (höchstens 8 KiB). Der Agent prüft es wie ein Access-Token (Signatur, Issuer, Audience) und nimmt `auth_time` und `acr` nur daraus, wenn Issuer und `sub` mit dem Access-Token übereinstimmen. Gebunden ist es an die Person; trägt es einen `at_hash`, muss er zum Access-Token des Aufrufs passen (Hash nach dem `alg` des ID-Tokens, linke Hälfte), sonst zählt das ID-Token nicht und die Anmeldung gilt als nicht frisch. Ohne `at_hash` im ID-Token bleibt es bei der Bindung an die Person. Ein vorhandener, aber unbrauchbarer `at_hash` (`null`, keine Zeichenkette, leer) gilt nicht als fehlend, sondern als nicht gebunden. Hat das Access-Token selbst `auth_time`, zählt allein dieses.
- **Optional MFA:** Ist `enrollAcr` beim Issuer gesetzt, muss der `acr`-Claim passen. Sonst `PermissionDenied`.
- **RBAC:** `get` auf `kubepulse.io/pulses`, wie bei der Puls-API.
- **Limits:** höchstens 10 Anmeldungen pro Person und Stunde (je Replika) und 30 Aufrufe pro IP und Minute (`--enroll-rate-per-ip`).
- **Inhalt des Zertifikats:** SAN **nur aus dem Token**, 30 Tage gültig, nur `clientAuth`. Was die CSR sonst verlangt, wird ignoriert.

Jede Ausstellung landet im Audit-Log mit Person, Seriennummer, Fingerprint und Laufzeit.

**Restrisiko (ADR-003):** Wer die Zwischen-CA im Cluster erbeutet, kann Zertifikate ausstellen. Jedes davon nützt aber nur zusammen mit einem gültigen Token genau dieser Person.

Fehlen `--enroll-ca-cert`/`--enroll-ca-key`, startet der Anmelde-Port nicht. Notfall bzw. von Hand:
```sh
hack/sign-client-csr.sh device.csr keycloak <sub> enroll-ca.crt enroll-ca.key device.crt
```
Bei `dpop: required` funktioniert ein von Hand signiertes Geräte-Zertifikat an der Puls-API nur, wenn das Token der Person per DPoP an genau diesen Schlüssel gebunden ist. Die CSR muss also vom selben Schlüssel stammen, an den der Login des Geräts gebunden ist (CLI: `<Speicher>/device.key`). Das `device.crt` aus `hack/dev-certs.sh` (eigener Schlüssel) funktioniert nur mit `dpop: optional`.

*English:* With `dpop: required`, a hand-signed device certificate only works on the pulse API if the user's token is DPoP-bound to exactly that key. The CSR must therefore come from the same key the device's login is bound to (CLI: `<store>/device.key`). The `device.crt` from `hack/dev-certs.sh` (separate key) only works with `dpop: optional`.

Das Skript akzeptiert nur eine Zwischen-CA. `<sub>` ist der **`sub`-Claim** der Person im IdP, nicht der Benutzername. Sofort sperren lässt sich ein Gerät nur über die Person: im IdP deaktivieren oder aus der RBAC-Gruppe nehmen. Eine Sperrliste einzelner Zertifikate gibt es bislang nicht (Seriennummern stehen im Audit-Log).

**Vor dem Rollout prüfen:** Das Limit je IP (`--enroll-rate-per-ip`) ist nur wirksam, wenn der Agent die echte Client-IP sieht. Hinter einem Load Balancer ohne Client-IP-Erhalt (`externalTrafficPolicy: Cluster`) teilen sich alle Geräte ein Budget. Dann kann ein Einzelner die Anmeldung für alle blockieren. In dem Fall die Client-IP erhalten oder am Load Balancer je Client begrenzen.

### 4. OIDC-Issuer

Beispiel: `deploy/examples/issuers.yaml` → `/etc/kube-pulse/oidc/issuers.yaml`. Eigene CA des IdP (nur Dev): `--oidc-ca`.

- **`auth_time` im Access-Token oder im mitgeschickten ID-Token.** Fehlt es in beiden, schlägt jede Geräte-Anmeldung fehl. In Keycloak braucht es für das Access-Token einen Mapper „User Session Note“ `AUTH_TIME` → Claim `auth_time` (long, Access-Token). Vorlage: `hack/dev/keycloak/kube-pulse-realm.json`. Zitadel schreibt es nur ins ID-Token; App und CLI schicken es deshalb bei der Anmeldung mit.
- **Mehrere Audiences:** Dann muss das Token für kube-pulse ausgestellt sein: `azp` gleich `audience`, ohne `azp` zählt `client_id` (RFC 9068, Zitadel).

- **Keycloak:** Client `kube-pulse` (public, PKCE) anlegen. Einen Audience-Mapper anlegen, damit `kube-pulse` im `aud` steht, und einen Group-Mapper (`groups`) **mit vollem Pfad** („Full group path“ an). Der Agent übernimmt Gruppen unverändert (`/kube-pulse-viewers`). So kann eine gleichnamige Untergruppe (`/team-x/kube-pulse-viewers`) keine Rechte erben.
- **Zitadel:** Im Projekt eine Native App anlegen, **Access-Token-Typ JWT** (der Standard „Bearer“ ist undurchsichtig, der Agent lehnt ihn ab). „Assert Roles on Authentication“ einschalten. `audience` ist die Client-ID der App, `groupsClaim` ist `urn:zitadel:iam:org:project:roles`. Ein eigenes Projekt nehmen: Zitadel schreibt die Client-IDs aller Apps eines Projekts ins `aud`.

### 4a. DPoP-Bindung der Tokens

Je Issuer `dpop: required` (Standard) oder `optional` in `issuers.yaml`. Bei `required` muss das Token `cnf.jkt` tragen: bei der Anmeldung gleich dem RFC-7638-Fingerabdruck des CSR-Schlüssels (`PermissionDenied`, „token not bound to device key“), an der Puls-API gleich dem Fingerabdruck des Schlüssels im Client-Zertifikat (`Unauthenticated`, gleiche Meldung). Ein vorhandenes `cnf` muss auch bei `optional` ein gültiges `jkt` haben. Die Prüfung läuft nach Token- und CSR-Prüfung, vor RBAC. Der Agent prüft keine DPoP-Nachweis-JWTs; den Besitz beweisen CSR-Signatur bzw. mTLS. Keycloak ≥ 26.4 nötig; Zitadel kann noch kein DPoP, dort `optional` (Restrisiko: ein abgegriffenes Token kann zum Anmelden eines Geräts wiederverwendet werden). Begründung und Umstellung: [ADR-003](adr/003-device-enrollment.md), [deploy.md](deploy.md).

*English:* With `dpop: required` (default) tokens must carry `cnf.jkt`: equal to the RFC 7638 thumbprint of the CSR key at enrollment, and of the client-certificate key on the pulse API. Any `cnf` present must be valid, also with `optional`. The agent does not verify DPoP proof JWTs. Use `optional` only for IdPs without DPoP (Zitadel); see ADR-003 for the residual risk.

#### Reihenfolge beim Umstellen auf DPoP / DPoP rollout order

Beim Umstieg auf `dpop: required` zählt die Reihenfolge, sonst sperrt man Geräte aus. Ablauf und Begründung: [deploy.md, „DPoP-gebundene Tokens (Umstellung)“](deploy.md#dpop-gebundene-tokens-umstellung).

1. App und CLI aktualisieren (senden DPoP-Nachweise).
2. Keycloak: im Client `kube-pulse` „Require DPoP bound tokens“ einschalten.
3. Agent aktualisieren (`dpop: required`).

*English:* Switching to `dpop: required` must follow this order or devices get locked out; details in [deploy.md](deploy.md#dpop-gebundene-tokens-umstellung): (1) update app and CLI (they send DPoP proofs), (2) enable "Require DPoP bound tokens" on the Keycloak client `kube-pulse`, (3) update the agent (`dpop: required`).

### 5. RBAC

Beispiel: `deploy/examples/rbac.yaml`. Der Agent darf nur lesen und `subjectaccessreviews` anlegen. App-Nutzer bekommen `kube-pulse-viewer`, z. B. über die Gruppe `keycloak:/kube-pulse-viewers` (Keycloak, voller Pfad) bzw. `zitadel:kube-pulse-viewers` (Zitadel-Projektrolle). Das gibt **keine** echten Leserechte im Cluster.

## Lokale Entwicklung

Dev-Keycloak mit Test-Realm: `hack/dev/keycloak/README.md`. Ende-zu-Ende-Test gegen Keycloak und einen Wegwerf-Cluster:
```sh
KUBE_PULSE_E2E_KUBECONFIG=… KUBE_PULSE_E2E_CERTS=~/kube-pulse-dev \
KUBE_PULSE_E2E_ALICE_PASSWORD=… KUBE_PULSE_E2E_BOB_PASSWORD=… go test -tags e2e ./test/e2e/
```
Einladungen (Anmeldung ohne OIDC) gegen den auf docker-lab ausgerollten Agenten, ohne Passwörter (`test/e2e/invite_test.go`):
```sh
hack/dev-certs.sh <certs-dir>    # Zertifikate aus der Zeit vor v0.5.0 neu erzeugen: die Zwischen-CA muss "invite" erlauben
KP_INVITES=1 hack/dev/docker-lab.sh install <kubeconfig> <certs-dir> <image-ref>   # CRDs + invite.enabled=true
hack/dev/docker-lab.sh forward <kubeconfig>                                        # eigenes Terminal, läuft weiter
KUBE_PULSE_E2E_KUBECONFIG=<kubeconfig> KUBE_PULSE_E2E_CERTS=<certs-dir> \
KUBE_PULSE_E2E_PULSE_ADDR=127.0.0.1:19090 KUBE_PULSE_E2E_ENROLL_ADDR=127.0.0.1:19443 \
go test -tags e2e -run 'TestInvitationEndToEnd|TestSerialRevocationEndToEnd' -v ./test/e2e/
```
Die Tests schreiben nur in den Kontext `admin@docker-lab`, nutzen je Lauf eine neue Person `e2e-<zufall>` und räumen Einladungen, Bindung und Sperren selbst auf. Der Port-Forward erreicht nur eine der Agent-Replikas.

CLI:
```sh
kubepulse login  --issuer https://host.docker.internal:8443/realms/kube-pulse --oidc-ca ~/kube-pulse-dev/server-ca.crt
kubepulse enroll --addr localhost:9443 --server-ca ~/kube-pulse-dev/server-ca.crt --oidc-ca ~/kube-pulse-dev/server-ca.crt
# (enroll startet den frischen Login selbst; ohne vorherigen Login zusätzlich --issuer angeben)
kubepulse watch  --addr localhost:9090 --server-ca ~/kube-pulse-dev/server-ca.crt --oidc-ca ~/kube-pulse-dev/server-ca.crt
```


```sh
hack/dev-certs.sh ~/kube-pulse-dev keycloak <sub>
kube-pulse-agent --kubeconfig ~/.kube/docker-lab \
  --tls-cert ~/kube-pulse-dev/tls.crt --tls-key ~/kube-pulse-dev/tls.key \
  --client-ca ~/kube-pulse-dev/ca.crt --oidc-config ./issuers.yaml \
  --enroll-ca-cert ~/kube-pulse-dev/enroll-ca.crt --enroll-ca-key ~/kube-pulse-dev/enroll-ca.key \
  --oidc-ca ~/kube-pulse-dev/server-ca.crt
```

Hinweis: Das `device.crt` aus `hack/dev-certs.sh` hat einen eigenen Schlüssel und funktioniert nur mit `dpop: optional`; bei `required` muss die CSR vom Schlüssel des Login-Tokens stammen (CLI: `<Speicher>/device.key`). *English:* the `device.crt` from `hack/dev-certs.sh` uses a separate key and only works with `dpop: optional`.

Gegen Test-Cluster immer mit eigener kubeconfig bzw. ausdrücklichem Kontext arbeiten, nie mit dem gerade aktiven.

## Verlauf (`ListEvents`)

`ListEvents` auf dem Puls-Port liefert den Verlauf der Farbwechsel dieser Replika (neueste zuerst, höchstens 200 Einträge, optional ab `since`). Absicherung wie `GetPulse`: mTLS, DPoP-Bindung, RBAC `get pulses` und eine Audit-Zeile je Aufruf. Rein lesend, keine neuen Rechte. Die Daten entsprechen den Gründen im Puls (nicht bereite Nodes, crashende Pods). Ohne ersten Puls antwortet der Agent mit `Unavailable`. *English:* `ListEvents` on the pulse port returns this replica's colour-change history (newest first, at most 200 entries) with the same protection as `GetPulse` (mTLS, DPoP binding, RBAC `get pulses`, audit line); read-only, no new permissions, same data as the pulse reasons.

## Push-Einstellungen (`GetPushConfig`)

`GetPushConfig` auf dem Puls-Port liefert, was die App für die Push-Anmeldung beim Relay braucht: `relay_url`, `cluster_id`, `subscribe_key` (unterschreibt An- und Abmeldungen) und `detail_key` (entschlüsselt die Details im Push). **Nie** `push_key` oder `report_key` – mit diesen ließe sich ein Status fälschen; sie verlassen den Agenten nicht. Absicherung wie `GetPulse`: mTLS, DPoP-Bindung, RBAC `get pulses` und eine Audit-Zeile je Aufruf; keine neuen Rechte. Push aus → `FailedPrecondition`; Agenten vor 0.5 → `Unimplemented`. Ablauf: [architecture.md → Push](architecture.md#push). *English:* `GetPushConfig` on the pulse port returns what the app needs to subscribe at the relay: `relay_url`, `cluster_id`, `subscribe_key` (signs subscribe/unsubscribe) and `detail_key` (decrypts push details) – never `push_key` or `report_key`, which never leave the agent. Same protection as `GetPulse` (mTLS, DPoP binding, RBAC `get pulses`, audit line), no new permissions. Push off → `FailedPrecondition`; agents older than 0.5 → `Unimplemented`.

## Audit-Log

Je Aufruf eine Zeile (`audit=true`, `method`, `peer`, `cert_serial`, `issuer`, `sub`, `username`, `result`, `duration_ms`, `dpop`). `dpop=bound|unbound|unchecked`: `bound`: Token an den Schlüssel gebunden; `unbound`: Token ohne gültige Bindung (bei `optional` ohne `cnf` zugelassen, sonst zusammen mit der Ablehnung); `unchecked`, wenn die Prüfung nicht erreicht wurde (an der Puls-API auch, wenn RBAC nach bestandener Prüfung ablehnt). Bei Ablehnungen kommen `reason` (nur im Log, nie an den Client) sowie `cert_issuer`/`cert_sub` aus dem Gerätezertifikat dazu. Tokens und Claims werden nie geloggt.

## Grenzen

Nachricht max. 4 KiB, Header max. 16 KiB, max. 1024 gleichzeitige Verbindungen insgesamt und 64 je Quell-IP bzw. IPv6-/64-Netz (`--max-conns-per-ip`; eine einzelne Quelle kann nicht alle Plätze belegen), 16 Streams je Verbindung, Keepalive frühestens alle 30 s, Verbindung max. 1 h (+5 min Übergang), Handshake max. 5 s. **Hinter einem Layer-4-Load-Balancer ohne Client-IP-Erhalt** teilen sich alle Clients eine Quell-IP: dann Client-IP erhalten (z. B. `externalTrafficPolicy: Local`), oder `--max-conns-per-ip` anheben und Verbindungs-Limits je Client am Load Balancer setzen. Rate-Limit: 10 Fehlversuche je Gerätezertifikat (Fingerprint) pro Minute, auch bei parallelen Aufrufen. Discovery eines ausgefallenen Issuers höchstens alle 30 s, JWKS-Neuladen höchstens alle 30 s.
