# Relay-Server / Relay server

[Deutsch](#deutsch) · [English](#english)

## Deutsch

Der Relay ist ein kleiner, optionaler Go-Dienst außerhalb der Cluster. Heute nimmt er
**Feedback** aus der App an; mit Teil 3 reicht er auch **Push-Benachrichtigungen** weiter
(Entwurf: [Spec](superpowers/specs/2026-12-09-push-feedback-design.md)).

Für Überwachung, Anmeldung und Verlauf ist er nie nötig. Die App spricht ihn nur an, wenn
jemand Feedback absendet; ohne Internet zeigt sie „Ohne Internet nicht möglich – schreib an
app@bockelbrink.net“ und behält die Eingaben.

### Endpunkte

| Endpunkt | Zweck |
|---|---|
| `POST /v1/feedback` | Feedback (multipart): `text`, `email` (optional), `app_version`, `os_version`, `install_id`, bis zu 3 × `image` |
| `GET /healthz` | Lebenszeichen, liefert `ok` |

Alles andere antwortet `404 {"error":"not_found"}`.

### Prüfungen beim Feedback

In dieser Reihenfolge, Abbruch beim ersten Fehler:

| Was | Grenze | Fehler |
|---|---|---|
| Ganze Anfrage | ≤ 8 MiB, beim Einlesen begrenzt | `413 too_large` |
| Pflichtfelder | `install_id` als UUID, Versionen 1–64 Zeichen, keine unbekannten oder doppelten Felder | `400 invalid_field` |
| Text | 1–4000 Zeichen, gültiges UTF-8 | `400 invalid_text` |
| E-Mail | optional, ≤ 254 Zeichen, einfache Formprüfung | `400 invalid_email` |
| Bilder | ≤ 3 | `400 too_many_images` |
| Bilder | je ≤ 2 MB, JPEG oder PNG (am Inhalt erkannt), ≤ 4096 × 4096 Pixel | `400 invalid_image` |
| Rate | 20 je IP-Adresse (IPv6: je /56) und Tag, dann 5 je Installation und Tag | `429 rate_limited` |

- Bilder werden dekodiert und neu als JPEG gespeichert; Metadaten (Ort, Gerät, Zeit) fallen
  weg. Dateinamen sind zufällig, die Dateien sind nicht über HTTP erreichbar.
- Gespeichert: Text, E-Mail, App- und iOS-Version, Zeitpunkt, Bilder. **Nicht** gespeichert:
  IP-Adresse und Installations-ID (beide nur im Speicher für die Rate-Grenzen).
- Logs enthalten nie Text, E-Mail, Installations-ID oder IP.
- Feedback wird nach 12 Monaten automatisch gelöscht (beim Start und dann täglich).
- Eine Adresse, die ihr Tageskontingent ausgeschöpft hat, wird abgewiesen, bevor der Körper
  gelesen wird; eine ausgeschöpfte Installation verbraucht kein IP-Kontingent.
- Gleichzeitig höchstens 16 Anfragen beim Einlesen (2 je Adresse, Lesefrist 60 s) und 2 beim
  Dekodieren der Bilder; darüber `503 busy`, bei überschrittener Lesefrist `408 timeout`.
- Der tägliche Aufräumlauf leert auch `/data/export/` und entfernt Bilddateien ohne Eintrag,
  die älter als eine Stunde sind. `feedback delete` löscht auch den Export des Eintrags.
- `feedback list` und `show` filtern Steuerzeichen aus eingesandtem Text, damit er das Terminal
  nicht steuern kann.
- `X-Forwarded-For` zählt nur, wenn die Anfrage aus einem Netz in `RELAY_TRUSTED_PROXIES`
  kommt (dem Reverse-Proxy). Sonst gilt die Socket-Adresse.

### Betrieb

Image: `ghcr.io/marcobockelbrink/kube-pulse-relay` (distroless, nicht-root UID 65532, ohne
Shell, mit cosign signiert wie das Agent-Image).

```bash
cosign verify ghcr.io/marcobockelbrink/kube-pulse-relay:<version> \
  --certificate-identity-regexp '^https://github.com/marcobockelbrink/kube-pulse/.github/workflows/image.yml@refs/(heads/main|tags/v[0-9.]+)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

| Einstellung | Umgebung | Standard |
|---|---|---|
| `--listen` | `RELAY_LISTEN` | `:8080` |
| `--data` | `RELAY_DATA` | `/data` (muss existieren und UID 65532 gehören) |
| `--trusted-proxies` | `RELAY_TRUSTED_PROXIES` | leer (kein Proxy vertrauenswürdig) |

Beispiele mit Platzhaltern: [`deploy/relay/compose.example.yaml`](../deploy/relay/compose.example.yaml),
[`deploy/relay/Caddyfile.example`](../deploy/relay/Caddyfile.example). TLS übernimmt der
Reverse-Proxy; der Relay selbst spricht nur HTTP im internen Netz.

Feedback lesen (das Image hat keine Shell, der Befehl läuft direkt):

```bash
docker exec <container> /relay feedback list
docker exec <container> /relay feedback show 12      # Bilder nach /data/export/12/ (täglich geleert)
docker cp <container>:/data/export/12 ./feedback-12
docker exec <container> /relay feedback delete 12
```

Sicherung: `/data/relay.db` (SQLite, WAL) und `/data/images/` verschlüsselt außer Haus
sichern; für eine konsistente Kopie den Container kurz anhalten oder `sqlite3 .backup` auf
dem Host verwenden.

### Selbst betreiben

Wer den Relay selbst betreibt, verwendet dasselbe Image. Was dort gespeichert wird, verantwortet
der jeweilige Betreiber.

## English

The relay is a small, optional Go service outside the clusters. Today it accepts **feedback**
from the app; with part 3 it will also forward **push notifications**
([spec](superpowers/specs/2026-12-09-push-feedback-design.md), German).

It is never needed for monitoring, sign-in or history. The app only talks to it when someone
sends feedback; without internet it shows "Not possible without internet – write to
app@bockelbrink.net" and keeps the input.

### Endpoints

| Endpoint | Purpose |
|---|---|
| `POST /v1/feedback` | Feedback (multipart): `text`, `email` (optional), `app_version`, `os_version`, `install_id`, up to 3 × `image` |
| `GET /healthz` | Liveness, returns `ok` |

Everything else returns `404 {"error":"not_found"}`.

### Feedback checks

In this order, stopping at the first failure:

| What | Limit | Error |
|---|---|---|
| Whole request | ≤ 8 MiB, enforced while reading | `413 too_large` |
| Required fields | `install_id` is a UUID, versions 1–64 characters, no unknown or duplicate fields | `400 invalid_field` |
| Text | 1–4000 characters, valid UTF-8 | `400 invalid_text` |
| Email | optional, ≤ 254 characters, simple shape check | `400 invalid_email` |
| Images | ≤ 3 | `400 too_many_images` |
| Images | each ≤ 2 MB, JPEG or PNG (detected by content), ≤ 4096 × 4096 pixels | `400 invalid_image` |
| Rate | 20 per IP address (IPv6: per /56) per day, then 5 per installation per day | `429 rate_limited` |

- Images are decoded and stored again as JPEG; metadata (location, device, time) is dropped.
  File names are random; the files are not reachable over HTTP.
- Stored: text, email, app and iOS version, time, images. **Not** stored: IP address and
  installation ID (both only in memory for the rate limits).
- Logs never contain the text, email, installation ID or IP.
- Feedback is deleted automatically after 12 months (at start and then daily).
- An address that has used up its daily quota is rejected before the body is read; an
  exhausted installation does not spend IP quota.
- At most 16 requests are read at the same time (2 per address, 60 s read deadline) and 2 are
  decoded; beyond that `503 busy`, on a read timeout `408 timeout`.
- The daily cleanup also empties `/data/export/` and removes image files without an entry that
  are older than one hour. `feedback delete` also removes the entry's export.
- `feedback list` and `show` strip control characters from submitted text so it cannot drive
  the terminal.
- `X-Forwarded-For` only counts when the request comes from a network in
  `RELAY_TRUSTED_PROXIES` (the reverse proxy). Otherwise the socket address applies.

### Operation

Image: `ghcr.io/marcobockelbrink/kube-pulse-relay` (distroless, non-root UID 65532, no shell,
signed with cosign like the agent image).

| Setting | Environment | Default |
|---|---|---|
| `--listen` | `RELAY_LISTEN` | `:8080` |
| `--data` | `RELAY_DATA` | `/data` (must exist and be owned by UID 65532) |
| `--trusted-proxies` | `RELAY_TRUSTED_PROXIES` | empty (no proxy trusted) |

Examples with placeholders: [`deploy/relay/compose.example.yaml`](../deploy/relay/compose.example.yaml),
[`deploy/relay/Caddyfile.example`](../deploy/relay/Caddyfile.example). The reverse proxy
terminates TLS; the relay itself only speaks HTTP on the internal network.

Reading feedback (the image has no shell, the command runs directly):

```bash
docker exec <container> /relay feedback list
docker exec <container> /relay feedback show 12      # images to /data/export/12/ (emptied daily)
docker cp <container>:/data/export/12 ./feedback-12
docker exec <container> /relay feedback delete 12
```

Backup: back up `/data/relay.db` (SQLite, WAL) and `/data/images/` encrypted and off-site;
for a consistent copy stop the container briefly or use `sqlite3 .backup` on the host.

### Self-hosting

Self-hosters use the same image. Whoever runs a relay is responsible for what it stores.
