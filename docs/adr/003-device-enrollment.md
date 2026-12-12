# ADR-003: Automatische Geräte-Anmeldung über eine Zwischen-CA

Status: accepted · Datum: 2026-12-06 · Entscheider: Marco

## Kontext

Seit ADR-002 braucht jeder Aufruf ein Geräte-Zertifikat und ein OIDC-Token derselben Person. Bisher stellte Marco jedes Zertifikat per Skript mit der Offline-CA aus, alle 30 Tage. Für Apps ist das im Alltag untragbar.

## Entscheidung

- **Variante B:** Der Agent stellt nach dem Login Geräte-Zertifikate selbst aus (`EnrollService`, eigener Port `:9443` mit Server-TLS). Er nutzt dafür eine **Zwischen-CA** (90 Tage, pathlen 0, nur `clientAuth`, Name-Constraints auf die Issuer). Die **Root-CA bleibt offline** und signiert nur Zwischen-CAs.
- Ein Gerät darf nur mit einem **frischen interaktiven Login** angemeldet werden (`auth_time` ≤ 5 min). Eine **MFA-Pflicht** (`acr`) lässt sich je Issuer zuschalten.
- Die Identität im Zertifikat stammt nur aus dem Token. Die Puls-API verlangt eine Kette über die Zwischen-CA.
- Das Limit von 10 Anmeldungen pro Person und Stunde gilt je Replika. Für einen clusterweiten Zähler bräuchte der Agent Schreibrechte, und er soll nur lesen.

## Verworfen

- A: Marco signiert jede Anmeldung von Hand. Am sichersten, im Alltag aber nicht tragbar.
- C: App ohne Geräte-Zertifikat. Widerspricht „Sicherheit zuerst“.
- Root-CA im Cluster. Ein Einbruch dort wäre nicht begrenzt (keine Laufzeit- und Namensgrenzen).

## Folgen

- Wer den Cluster kompromittiert, kann Zertifikate ausstellen. Diese nützen aber nur zusammen mit einem gültigen Token genau dieser Person.
- Ein gestohlenes Token nützt für eine Geräte-Anmeldung nur innerhalb von 5 Minuten nach einem echten Login, mit `enrollAcr` zusätzlich nur mit MFA.
- Nutzer melden sich etwa einmal im Monat neu an, um ihr Zertifikat zu verlängern.
- Die Zwischen-CA muss etwa alle 60 Tage erneuert werden (`hack/issue-enrollment-ca.sh`).
- Geräte-Zertifikate aus v0.1.0 werden mit dem Upgrade sofort ungültig, die Geräte melden sich neu an.
- Fällt der Anmelde-Port aus, stoppt der ganze Agent mit Fehler, wie bei der Puls-API.
- Später möglich: eine Sperrliste einzelner Geräte-Seriennummern. Bis dahin sperrt man über die Person (IdP bzw. RBAC). *Ergänzt:* seit v0.5.0 gibt es `kubepulse device revoke <seriennummer>` ([ADR-005](005-invitation-enrollment.md)); es sperrt ein Zertifikat, nicht die Person.

## Ergänzung 2026-12-07: DPoP

### Angriff

Ein Token allein band die Anmeldung nicht an ein Gerät. Wer innerhalb der 5 Minuten nach einem echten Login ein Token abgriff (Log, Proxy, bösartiger Server, dem die App das Token schickt), konnte damit eine eigene CSR einreichen und sich ein gültiges Geräte-Zertifikat für die Identität der Person ausstellen lassen.

### Entscheidung

- Tokens sind per DPoP (RFC 9449) an einen **Geräteschlüssel** gebunden (`cnf.jkt`). Der Agent verlangt das je Issuer mit `dpop: required` (Standard).
- **Anmeldung:** `cnf.jkt` muss dem RFC-7638-Fingerabdruck des CSR-Schlüssels entsprechen. Die CSR-Signatur beweist den Besitz. Sonst `PermissionDenied` („token not bound to device key“).
- **Puls-API:** `cnf.jkt` muss dem Fingerabdruck des Schlüssels im mTLS-Client-Zertifikat entsprechen. Sonst `Unauthenticated` („token not bound to device key“).
- Ein vorhandenes `cnf` muss immer ein gültiges `jkt` tragen, auch bei `optional`. Die Prüfung läuft nach der Token- und CSR-Prüfung und vor RBAC. Das Audit-Log führt `dpop=bound|unbound|unchecked`.
- Der Agent prüft keine DPoP-Nachweis-JWTs. Der Besitz folgt aus CSR-Signatur bzw. mTLS.
- App: ein Secure-Enclave-Schlüssel je Issuer, geteilt von dessen Clustern. CLI: ein Geräteschlüssel je Speicher (0600), vor dem Login angelegt und wiederverwendet. Die CLI schickt nie ein gespeichertes Token an einen anderen Issuer.

### Restrisiko

- **`dpop: optional`** (Keycloak < 26.4, Zitadel ohne DPoP, siehe [zitadel/zitadel#5402](https://github.com/zitadel/zitadel/issues/5402)): Ein abgegriffenes Token lässt sich zum Anmelden eines fremden Geräts wiederverwenden. Die App warnt, die CLI verlangt `--allow-unbound-token` und warnt bei jeder Nutzung.
- Ein bösartiger Server kann ein gebundenes Token samt CSR des Nutzers an echte Agenten weiterreichen. Das ergibt nur ein Zertifikat für den Schlüssel des Nutzers (für den Angreifer wertlos), verbraucht aber Anmelde-Limits und erzeugt Audit-Einträge.
- **Bruch:** Tokens ohne `cnf` werden nach dem Upgrade abgelehnt. Reihenfolge: (1) App/CLI aktualisieren (sie senden immer DPoP-Nachweise, Keycloak ≥ 26.4 bindet dann auch ohne Client-Einstellung), (2) Keycloak-Client auf „Require DPoP bound tokens“ stellen (früher sperrt es alte App/CLI aus), (3) Agent aktualisieren. In Schritt 1–2 sind Tokens aktualisierter Clients schon gebunden und alte Agenten akzeptieren sie (siehe `docs/deploy.md`).

### English

Previously a token was not bound to a device: anyone who captured a token within the 5 minutes after a real login could submit their own CSR and obtain a device certificate for that person. Tokens are now DPoP-bound (RFC 9449, `cnf.jkt`) to a device key. With `dpop: required` (default per issuer) enrollment needs `cnf.jkt` equal to the RFC 7638 thumbprint of the CSR key (`PermissionDenied`), and the pulse API needs it equal to the thumbprint of the mTLS client certificate key (`Unauthenticated`). Any `cnf` present must carry a valid `jkt`, also with `optional`. The check runs after token and CSR validation and before RBAC; audit logs `dpop=bound|unbound|unchecked` (`bound`: token bound to the key; `unbound`: no valid binding, allowed with `optional` and no `cnf`, otherwise logged together with the denial; `unchecked`: check not reached, on the pulse API also when RBAC denies after a passed check). The agent does not verify DPoP proof JWTs: possession is proven by the CSR signature or mTLS.

Residual risk: with `dpop: optional` (Keycloak < 26.4, Zitadel) a leaked token can still be replayed to enroll a device (app warns; CLI needs `--allow-unbound-token` and warns on every use). A malicious server can forward a user's bound token and CSR to real agents; this only yields a certificate for the user's own key, but consumes enrollment limits and creates audit entries. Breaking change: tokens without `cnf` are rejected after the upgrade. Rollout order: (1) update app/CLI (they always send DPoP proofs; Keycloak >= 26.4 then binds tokens even without the client setting), (2) switch the Keycloak client to "Require DPoP bound tokens" (earlier locks out old app/CLI versions), (3) update the agent. During steps 1-2 tokens of updated clients are already bound and old agents still accept them.
