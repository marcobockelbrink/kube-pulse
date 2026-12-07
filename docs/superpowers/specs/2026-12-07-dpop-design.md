# Design-Ergänzung: DPoP – Login-Token an den Geräteschlüssel binden

Stand: 2026-12-07 · Status: freigegeben von Marco (2026-12-07)
Ergänzt: `docs/superpowers/specs/2026-12-07-ios-app-design.md` (iOS-App v1) und ADR-003.

## Anlass

Der Sicherheits-Review der App fand eine Lücke im Ablauf aus ADR-003: Ein
präparierter Einrichtungs-Link mit Marcos echtem Anmeldedienst, aber einem fremden
„Agenten“, bekommt beim Registrieren ein **frisches** Login-Token. Damit kann der
Angreifer innerhalb von ~5 Minuten bei allen echten Agenten desselben Dienstes ein
eigenes Gerät auf Marcos Namen registrieren (Lesezugriff bis 30 Tage). Ursache:
Das Token ist ein Inhaber-Token, nicht an einen Schlüssel gebunden.

## Entscheidungen von Marco (2026-12-07)

- **DPoP (RFC 9449) noch in Version 1**, vor PR 2.
- **DPoP ist Pflicht** je Anmeldedienst; ein Betreiber kann für einen Dienst ohne
  DPoP-Unterstützung (Zitadel, Stand heute) ausdrücklich `dpop: optional` setzen.
  Dann gilt dort das alte Restrisiko – dokumentiert, im Audit-Log vermerkt, die App
  warnt beim Einrichten.
- **Ein Geräteschlüssel je Anmeldedienst** auf dem iPhone (statt je Cluster): Alle
  Cluster am selben Keycloak nutzen denselben Secure-Enclave-Schlüssel, jeder
  Cluster stellt dafür sein eigenes Zertifikat aus. Ein Login reicht für alle.

## Festlegungen nach der Bauprüfung (meine Entscheidungen)

- **Keine Migration**: Die App war noch nie installiert (Branch unveröffentlicht);
  die Schlüssel je Cluster werden ersetzt, nicht migriert.
- **Harte Umstellung** wie bei ADR-003: Neue Agenten verlangen standardmäßig DPoP;
  alte Token ohne `cnf` werden ab dem Update abgelehnt. Release-Notes und Doku nennen
  die Reihenfolge: App/CLI aktualisieren (senden immer Nachweise; Keycloak ≥ 26.4 bindet dann auch ohne Client-Einstellung) → Keycloak-Client auf „Require DPoP bound tokens“ stellen (früher sperrt es alte App/CLI aus) → Agent. In den ersten beiden Schritten sind Tokens aktualisierter Clients schon gebunden, alte Agenten akzeptieren sie.
- **Keycloak ≥ 26.4** ist Voraussetzung für `required` (Dev: 26.8.2). Ältere
  Installationen oder Zitadel: `dpop: optional`. Der `optional`-Pfad wird per
  Unit-Tests abgedeckt; E2E läuft gegen den Dev-Keycloak mit `required`.
- **Kein „Gerät zurücksetzen“ in v1**: Der Schlüssel je Issuer bleibt bis zum
  Entfernen des letzten Clusters dieses Issuers. Neuer Schlüssel = alle Cluster des
  Issuers entfernen und neu hinzufügen. (Kein `pending`/`promoteKey` mehr im App-Ablauf
  nötig; die Funktionen bleiben im Kit.)
- **CLI**: Schlüssel entsteht vor dem Login und bleibt bei Erneuerungen gleich.
- **Restrisiko, akzeptiert**: Ein fremder Server kann Marcos gebundenes Token samt
  Marcos CSR an echte Agenten weiterreichen. Das ergibt nur ein Zertifikat für Marcos
  eigenen Schlüssel (nutzlos für den Angreifer), verbraucht aber Registrierungs-Limits
  und erzeugt Audit-Einträge, die Marco nicht ausgelöst hat.

## Ziel

Ein Token, das ein fremder Server abgreift, ist ohne den privaten Schlüssel des
iPhones (Secure Enclave, nicht exportierbar) wertlos – für die Registrierung **und**
für die Puls-API.

## Wie es funktioniert

1. **Beim Anmeldedienst** (Keycloak ≥ 26.4, Client `kube-pulse` mit „Require DPoP
   bound tokens“): Die App schickt bei Code-Tausch, Erneuerung und Widerruf einen
   DPoP-Nachweis (signiertes JWT, `typ: dpop+jwt`, ES256, `jwk` = öffentlicher
   Geräteschlüssel, `htm`, `htu`, `iat`, `jti`, ggf. `nonce`). Keycloak bindet
   Access- und Refresh-Token an diesen Schlüssel (`cnf.jkt` = JWK-Fingerabdruck nach
   RFC 7638). Die Autorisierungsanfrage trägt zusätzlich `dpop_jkt` (bindet schon den
   Code an den Schlüssel).
2. **Registrierung beim Agenten** (`EnrollDevice`): Der Agent verlangt für Dienste mit
   `dpop: required` ein Token mit `cnf.jkt` **und** dass dieser Fingerabdruck dem
   öffentlichen Schlüssel der CSR entspricht. Die CSR-Signatur beweist, dass der
   Aufrufer den privaten Schlüssel hat. Ein abgegriffenes Token passt damit nur zu
   Marcos Schlüssel – ein Zertifikat dafür nützt dem Angreifer nichts.
3. **Puls-API** (`GetPulse`/`WatchPulse`, mTLS): Für `dpop: required` muss `cnf.jkt`
   dem Schlüssel des Client-Zertifikats entsprechen (die mTLS-Verbindung beweist den
   Besitz). Ein Token ohne `cnf` wird abgelehnt.
4. **`dpop: optional`**: Agent akzeptiert Token ohne `cnf` wie bisher; hat ein Token
   `cnf`, wird es trotzdem geprüft. Audit-Log vermerkt `dpop=unbound` (gebunden: `dpop=bound`; `dpop=unchecked`, wenn die Prüfung nicht erreicht wurde).

Der Agent prüft **keine** DPoP-Nachweis-JWTs selbst: Den Schlüsselbesitz beweisen
die CSR-Signatur (Registrierung) bzw. das mTLS-Zertifikat (Puls). Das hält den Agent
klein und vermeidet einen Replay-Cache.

## Änderungen

### Agent (Go)
- `issuers.yaml`: neues Feld `dpop: required|optional` (Default `required`);
  Helm-Values und Doku entsprechend.
- `auth.Verifier`: liest `cnf.jkt`; `TokenIdentity` bekommt `JKT string`.
- `EnrollDevice`: bei `required` → `cnf.jkt` Pflicht und == RFC-7638-Fingerabdruck
  des CSR-Schlüssels (EC P-256), sonst `PermissionDenied` „token not bound to device
  key“. Audit-Feld `dpop`.
- Puls-Interceptor: bei `required` → `cnf.jkt` == Fingerabdruck des Client-Zertifikats.
- Neues Image, Tests (Tabellen + E2E).

### CLI (Go, Referenz und E2E)
- DPoP-Nachweise beim Code-Tausch/Refresh (eigener Schlüssel in der Datei wie heute,
  derselbe Schlüssel für CSR und DPoP); `dpop_jkt` in der Autorisierungsanfrage;
  Umgang mit `DPoP-Nonce` (Retry einmal mit Nonce).

### App (Swift)
- **Schlüssel je Issuer**: Tag `key.<issuer-id>` (stabile Kurzform aus der Issuer-URL),
  Kette weiter je Cluster `chain.<clusterID>`. Entfernen des letzten Clusters eines
  Issuers löscht Schlüssel und Tokens. Erneuerung nutzt den vorhandenen Schlüssel
  (kein Schlüsselwechsel).
- `OIDCClient`: DPoP-Nachweise (ES256 mit SE-Schlüssel) für Token-, Refresh- und
  Widerruf-Anfragen; `dpop_jkt` in der Autorisierungs-URL; `DPoP-Nonce` einmal
  wiederholen; `token_type` muss `DPoP` sein (bei `required`-Issuern; die App weiß das
  aus dem Einrichtungs-Link nicht → sie verlangt `DPoP`, außer der Agent-Link sagt
  ausdrücklich optional, s. u.).
- Einrichtungs-Link v1 bekommt **kein** neues Feld; stattdessen: die App verwendet
  immer DPoP. Liefert der Anmeldedienst kein DPoP-Token (Zitadel), zeigt die App eine
  deutliche Warnung („Dieser Anmeldedienst bindet Tokens nicht an dein Gerät“) und
  fragt einmal je Issuer nach Bestätigung.
- Behebt nebenbei den offenen Minor aus Task 12 (Stop/Start-Race der Watcher).

### Doku
- ADR-003 ergänzen (DPoP, Restrisiko `optional`), Keycloak-Einstellungen (Client:
  „Require DPoP bound tokens“, Realm: Refresh-Rotation wie gehabt), Zitadel-Hinweis,
  de + en.

## Nicht-Ziele
- DPoP-Nachweise am Agenten prüfen (unnötig, s. o.).
- Mutual-TLS-gebundene Tokens beim Anmeldedienst (RFC 8705).
- Signierte Einrichtungs-Links.

## Anti-Ziele
- Ein „weicher“ Fallback ohne Warnung, wenn der Anmeldedienst kein DPoP liefert.
- Private Schlüssel außerhalb der Secure Enclave (App) bzw. der 0600-Datei (CLI, Dev).

## Tests
- Agent: Registrierung mit gebundenem Token + passender CSR → OK; Token ohne `cnf`
  bei `required` → abgelehnt; `cnf.jkt` ≠ CSR-Schlüssel → abgelehnt; `optional` ohne
  `cnf` → OK mit Audit `dpop=unbound`; Puls mit fremdem `cnf.jkt` → abgelehnt.
- **E2E (Kern des Anlasses):** gebundenes Token von alice + CSR eines **anderen**
  Schlüssels an `EnrollDevice` → `PermissionDenied`. Normaler Ablauf alice → grün;
  bob → abgewiesen.
- App: DPoP-Nachweis korrekt aufgebaut und mit SE-Schlüssel signiert (gegen die
  Spezifikation geprüft: Header, Claims, `ath` nicht nötig für Token-Endpunkt),
  Nonce-Retry, `token_type`-Prüfung, Warnung bei Nicht-DPoP; Schlüssel je Issuer
  (zwei Cluster teilen den Schlüssel, Entfernen des letzten löscht ihn).

## Für den Umsetzenden offen
- Kurzform der Issuer-ID für den Schlüssel-Tag (z. B. SHA-256 der URL, gekürzt).
- Struktur der Go-Pakete für DPoP im CLI.
