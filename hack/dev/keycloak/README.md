# Dev Keycloak for kube-pulse

**English** · [Deutsch](README.de.md)

For development and tests only. Realm `kube-pulse` with:

- Public client `kube-pulse`: PKCE S256 mandatory, redirects only `http://127.0.0.1/*` (CLI per RFC 8252) and `io.github.marcobockelbrink.kubepulse:/oauth/callback` (iOS and Android app), no password grant, `offline_access` as an optional scope, "Require DPoP bound tokens" (`dpop.bound.access.tokens`: access and refresh token bound to the device key, `cnf.jkt`; the agent requires this with `dpop: required`).
- DPoP: Keycloak ≥ 26.4 is required (dev: 26.8.2). The CLI creates one device key per store (0600) and sends DPoP proofs with token and refresh requests as well as `dpop_jkt` in the auth request; Keycloak then binds the token (`cnf.jkt`) even without the client setting. The setting additionally makes Keycloak refuse logins without a proof; the agent (`dpop: required`) rejects tokens without `cnf` in any case.
- Refresh tokens rotate (`revokeRefreshToken`, no reuse); offline session 14 days without use, 30 days at most.
- Audience mapper (`kube-pulse` in `aud`), group mapper with the full path (`/kube-pulse-viewers`), mapper for `auth_time` in the access token (for the fresh login requirement at device enrollment)
- Users `alice` (member of `/kube-pulse-viewers`) and `bob` (not a member); both with the realm role `offline_access` (imported users get no default roles; without it Keycloak rejects the app login with `offline_access`: `not_allowed`)

## Start

```sh
cp .env.example .env                    # set passwords, .env is git-ignored
../../dev-certs.sh ~/kube-pulse-dev     # once, certificates outside the repo
mkdir -p certs && cp ~/kube-pulse-dev/tls.crt ~/kube-pulse-dev/tls.key certs/
docker compose up -d
```

Issuer: `https://host.docker.internal:8443/realms/kube-pulse`. On the Mac, run this once for it:
`echo '127.0.0.1 host.docker.internal' | sudo tee -a /etc/hosts`; pods in docker-lab
reach the same name through the Docker gateway. The issuer is trusted through `~/kube-pulse-dev/server-ca.crt` (in the agent with `--oidc-ca`).

iPhone on the home network: `KC_HOSTNAME=https://<lan-ip>:8443 KC_BIND=<lan-ip> docker compose up -d` (certificates with `dev-certs.sh <dir> <issuer> IP:<lan-ip>`), instructions in `docs/deploy.md`, section "iPhone on the home network". Dev only. **Warning:** With `KC_BIND=<lan-ip>` Keycloak runs in dev mode and is reachable from the whole Wi-Fi network: the admin password in `.env` must be strong, and Keycloak should only listen on the LAN for testing. Then create the setup link for the app with `kubepulse setup-link --name dev --addr <lan-ip>:19090 --enroll-addr <lan-ip>:19443 --issuer https://<lan-ip>:8443/realms/kube-pulse --client-id kube-pulse --server-ca ~/kube-pulse-dev/server-ca.crt --qr`.

Stop: `docker compose down` (the realm is imported again on the next start).

Agent in the cluster against this Keycloak: `hack/dev/docker-lab.sh` (see `docs/deploy.md`).
