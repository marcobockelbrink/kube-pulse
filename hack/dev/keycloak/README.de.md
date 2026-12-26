# Dev-Keycloak für kube-pulse

[English](README.md) · **Deutsch**

Nur für Entwicklung und Tests. Realm `kube-pulse` mit:

- Public Client `kube-pulse`: PKCE S256 Pflicht, Redirects nur `http://127.0.0.1/*` (CLI nach RFC 8252) und `io.github.marcobockelbrink.kubepulse:/oauth/callback` (iOS- und Android-App), kein Passwort-Grant, `offline_access` als optionaler Scope, „Require DPoP bound tokens“ (`dpop.bound.access.tokens`: Access- und Refresh-Token an den Geräteschlüssel gebunden, `cnf.jkt`; der Agent verlangt das mit `dpop: required`).
- DPoP: Keycloak ≥ 26.4 nötig (dev: 26.8.2). Die CLI legt einen Geräteschlüssel je Speicher an (0600) und sendet DPoP-Nachweise bei Token- und Refresh-Anfragen sowie `dpop_jkt` im Auth-Request; Keycloak bindet das Token dann auch ohne die Client-Einstellung (`cnf.jkt`). Mit der Einstellung lehnt Keycloak zusätzlich Anmeldungen ohne Nachweis ab; Tokens ohne `cnf` lehnt der Agent (`dpop: required`) in jedem Fall ab.
- Erneuerungs-Tokens rotieren (`revokeRefreshToken`, keine Wiederverwendung); Offline-Sitzung 14 Tage ohne Nutzung, höchstens 30 Tage.
- Audience-Mapper (`kube-pulse` im `aud`), Group-Mapper mit vollem Pfad (`/kube-pulse-viewers`), Mapper für `auth_time` im Access-Token (für die Frische-Pflicht beim Geräte-Anmelden)
- Nutzer `alice` (Mitglied von `/kube-pulse-viewers`) und `bob` (kein Mitglied); beide mit der Realm-Rolle `offline_access` (importierte Nutzer bekommen keine Standardrollen, ohne sie lehnt Keycloak die App-Anmeldung mit `offline_access` ab: `not_allowed`)

## Start

```sh
cp .env.example .env                    # Passwörter setzen, .env ist git-ignoriert
../../dev-certs.sh ~/kube-pulse-dev     # einmalig, Zertifikate außerhalb des Repos
mkdir -p certs && cp ~/kube-pulse-dev/tls.crt ~/kube-pulse-dev/tls.key certs/
docker compose up -d
```

Issuer: `https://host.docker.internal:8443/realms/kube-pulse`. Auf dem Mac dafür einmalig
`echo '127.0.0.1 host.docker.internal' | sudo tee -a /etc/hosts`; Pods in docker-lab
erreichen denselben Namen über das Docker-Gateway. Vertraut wird der Issuer über `~/kube-pulse-dev/server-ca.crt` (im Agenten per `--oidc-ca`).

iPhone im Heimnetz: `KC_HOSTNAME=https://<lan-ip>:8443 KC_BIND=<lan-ip> docker compose up -d` (Zertifikate mit `dev-certs.sh <dir> <issuer> IP:<lan-ip>`), Anleitung in `docs/deploy.de.md`, Abschnitt „iPhone im Heimnetz“. Nur Dev. **Achtung:** Mit `KC_BIND=<lan-ip>` läuft Keycloak im Dev-Modus und ist aus dem ganzen WLAN erreichbar: Das Admin-Passwort in `.env` muss stark sein, und Keycloak sollte nur zum Testen im LAN lauschen. Den Setup-Link für die App danach mit `kubepulse setup-link --name dev --addr <lan-ip>:19090 --enroll-addr <lan-ip>:19443 --issuer https://<lan-ip>:8443/realms/kube-pulse --client-id kube-pulse --server-ca ~/kube-pulse-dev/server-ca.crt --qr` erzeugen.

Stoppen: `docker compose down` (Realm wird beim nächsten Start neu importiert).

Agent im Cluster gegen diesen Keycloak: `hack/dev/docker-lab.sh` (siehe `docs/deploy.de.md`).
