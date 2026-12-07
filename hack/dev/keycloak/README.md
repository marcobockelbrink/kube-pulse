# Dev-Keycloak für kube-pulse

Nur für Entwicklung und Tests. Realm `kube-pulse` mit:

- Public Client `kube-pulse`: PKCE S256 Pflicht, Redirect nur `http://127.0.0.1/*` (CLI nach RFC 8252), kein Passwort-Grant.
- Audience-Mapper (`kube-pulse` im `aud`), Group-Mapper mit vollem Pfad (`/kube-pulse-viewers`), Mapper für `auth_time` im Access-Token (für die Frische-Pflicht beim Geräte-Anmelden)
- Nutzer `alice` (Mitglied von `/kube-pulse-viewers`) und `bob` (kein Mitglied)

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

Stoppen: `docker compose down` (Realm wird beim nächsten Start neu importiert).

Agent im Cluster gegen diesen Keycloak: `hack/dev/docker-lab.sh` (siehe `docs/deploy.md`).
