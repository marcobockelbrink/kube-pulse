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
- Später möglich: eine Sperrliste einzelner Geräte-Seriennummern. Bis dahin sperrt man über die Person (IdP bzw. RBAC).
