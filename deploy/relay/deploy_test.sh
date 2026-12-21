#!/usr/bin/env bash
# Tests for deploy/relay/deploy.sh that need no server: configuration checks
# and what --render produces. Run: bash deploy/relay/deploy_test.sh
# shellcheck disable=SC2015  # 'cond && ok || bad': ok/bad never fail
set -euo pipefail
here="$(cd "$(dirname "$0")" && pwd)"
tmp="$(mktemp -d)"; trap 'rm -rf "$tmp"' EXIT
fails=0
ok()  { printf 'ok   %s\n' "$1"; }
bad() { printf 'FAIL %s\n' "$1"; fails=1; }

printf 'k' >"$tmp/key.p8"; printf '{}' >"$tmp/fcm.json"; chmod 600 "$tmp/key.p8" "$tmp/fcm.json"
write_env() { # $1 = extra line that overrides a value
  cat >"$tmp/deploy.env" <<ENV
KP_REMOTE="testhost"
KP_BASE="/srv/caddy"
KP_CONTAINER="caddy-1"
KP_RELAY_DIR="/srv/kube-puls-relay"
KP_RELAY_NETWORK="proxy_kube-puls"
KP_RELAY_SUBNET="10.99.0.0/24"
KP_APNS_KEY_FILE="$tmp/key.p8"
KP_APNS_KEY_ID="ABCDE12345"
KP_APNS_TEAM_ID="TEAM123456"
KP_FCM_FILE="$tmp/fcm.json"
${1:-}
ENV
  chmod 600 "$tmp/deploy.env"
}
run() { KP_ENV_FILE="$tmp/deploy.env" bash "$here/deploy.sh" "$@" 2>&1; }

# Behaviour: --render needs no server and prints a compose file that pins the
# image by digest, publishes no port, drops privileges and mounts both keys.
write_env
out="$(run --render)" || { bad "--render exits 0"; out=""; }
grep -q 'image: ghcr.io/marcobockelbrink/kube-pulse-relay@sha256:[0-9a-f]\{64\}$' <<<"$out" && ok "image pinned by digest" || bad "image pinned by digest"
if grep -qE '^[[:space:]]*ports:' <<<"$out"; then bad "no published port"; else ok "no published port"; fi
grep -q 'read_only: true' <<<"$out" && grep -q 'cap_drop: \[ALL\]' <<<"$out" && grep -q 'no-new-privileges:true' <<<"$out" && ok "hardening options" || bad "hardening options"
grep -q 'RELAY_TRUSTED_PROXIES: "10.99.0.0/24"' <<<"$out" && grep -q 'subnet: 10.99.0.0/24' <<<"$out" && ok "trusted proxies = relay subnet" || bad "trusted proxies = relay subnet"
grep -q 'RELAY_APNS_KEY_ID: "ABCDE12345"' <<<"$out" && grep -q 'RELAY_FCM_CREDENTIALS_FILE: /run/secrets/fcm_key' <<<"$out" && ok "APNs and FCM configured" || bad "APNs and FCM configured"
grep -q 'RELAY_PUBLIC_URL: "https://[a-z0-9.-]*"$' <<<"$out" && ok "self-check points at the public address" || bad "self-check points at the public address"
# Behaviour: the keys are mounted as files; their content never appears in the compose file.
if grep -q "$tmp" <<<"$out"; then bad "no local path in output"; else ok "no local path in output"; fi
grep -q 'reverse_proxy kube-puls-relay:8080' <<<"$out" && ok "block proxies to the relay container" || bad "block proxies to the relay container"
if grep -qE '^[[:space:]]*log([[:space:]{]|$)' "$here/kube-puls-relay.caddy"; then bad "block has no log directive"; else ok "block has no log directive"; fi
# Behaviour: the agents fetch the CVE list from the relay; Caddy must pass
# GET /v1/cve/kubernetes on instead of answering its catch-all 404.
for f in kube-puls-relay.caddy Caddyfile.example; do
  m="$(sed -nE 's/^[[:space:]]*@([a-z]+) path .*\/v1\/cve\/kubernetes( .*)?$/\1/p' "$here/$f")"
  [ -n "$m" ] && grep -qE 'reverse_proxy (kube-puls-relay|<container>):8080' <<<"$(sed -n "/handle @$m {/,/^	}/p" "$here/$f")" \
    && ok "$f passes the CVE list on" || bad "$f passes the CVE list on"
done

# Behaviour: bad configuration is refused before anything is contacted.
expect_refusal() { # $1 name, $2 env override, $3 expected text
  write_env "$2"
  if out="$(run --render)"; then bad "$1 (was accepted)"
  elif grep -q "$3" <<<"$out"; then ok "$1"
  else bad "$1 (wrong message: $out)"; fi
}
expect_refusal "refuses a relay dir not ending in /kube-puls-relay" 'KP_RELAY_DIR="/srv/other"' "must end in /kube-puls-relay"
expect_refusal "refuses a relay dir with .." 'KP_RELAY_DIR="/srv/../kube-puls-relay"' "plain characters"
expect_refusal "refuses a bad subnet" 'KP_RELAY_SUBNET="10.0.0.0/8; rm"' "IPv4 CIDR"
expect_refusal "refuses a bad container name" 'KP_CONTAINER="a b"' "plain container name"
expect_refusal "refuses a bad key id" 'KP_APNS_KEY_ID="abc"' "KP_APNS_KEY_ID"
expect_refusal "refuses an empty value" 'KP_FCM_FILE=""' "not set: KP_FCM_FILE"
write_env; chmod 644 "$tmp/deploy.env"; chmod g+w "$tmp/deploy.env"
if out="$(run --render)"; then bad "refuses a group-writable env file"; else grep -q "group- or world-writable" <<<"$out" && ok "refuses a group-writable env file" || bad "refuses a group-writable env file"; fi

# Behaviour: a dry run against a stub server changes nothing (no write command is sent).
write_env
cat >"$tmp/run" <<'STUB'
#!/usr/bin/env bash
printf '%s\n---\n' "$1" >>"$KP_STUB_LOG"
case "$1" in
  *"docker compose version"*) echo "KP: OK v2.0.0" ;;
  *"KP-BEGIN"*) printf 'KP-BEGIN\nexample.org {\n}\nKP-END\n' ;;
  *"http_code"*) echo "KP: example.org 200" ;;
  *"State.Running"*) echo "KP: NONE false no NONE NONE" ;;
esac
STUB
chmod +x "$tmp/run"
out="$(KP_STUB_LOG="$tmp/log" KP_RUN="$tmp/run" run --dry-run)" && ok "dry run exits 0" || bad "dry run exits 0: $out"
if grep -qE 'compose (up|pull|down)|network (connect|disconnect)|install |cat >|mv -f|cp -p|mkdir|chmod|reload|rm -f|truncate' "$tmp/log"; then bad "dry run sends no changing command"; else ok "dry run sends no changing command"; fi
grep -q "relay container: would be created" <<<"$out" && grep -q "would be attached" <<<"$out" && ok "dry run names the plan" || bad "dry run names the plan"

# ---- --apply and --check against a stub server ------------------------------
# The stub answers each remote script by its content and logs it (never stdin).
# KP_STUB_MODE: ok | validate-fail | host-change | smoke-fail | cve-blocked |
#               cve-loading | cve-proxy-503 | exec-relay-503 | exec-caddy-503 |
#               live | live-cve-blocked
printf 'KEYMARKER-do-not-leak' >"$tmp/key.p8"
cat >"$tmp/srv" <<'STUB'
#!/usr/bin/env bash
printf '%s\n---\n' "$1" >>"$KP_STUB_LOG"
n() { local f="$KP_STUB_DIR/$1" c=0; [ -f "$f" ] && c=$(cat "$f"); c=$((c + 1)); echo "$c" >"$f"; echo "$c"; }
case "$1" in
  *"docker compose version"*) echo "KP: OK v2.0.0" ;;
  *"KP-BEGIN"*) printf 'KP-BEGIN\nexample.org {\n}\nKP-END\n' ;;
  *"/healthz"*"kp-not-a-path"*"/v1/cve/kubernetes"*)
    case "$KP_STUB_MODE" in
      exec-*) sh -c "$1" ;; # run the real probe script against the fake curl
      smoke-fail) echo "KP: 000 000 000" ;;
      cve-blocked|live-cve-blocked) echo "KP: 200 404 404" ;;
      cve-loading) echo "KP: 200 404 503-relay" ;;
      cve-proxy-503) echo "KP: 200 404 503" ;;
      *) echo "KP: 200 404 200" ;;
    esac ;;
  *"wget"*) echo ok ;;
  *"http_code"*)
    c=$(n hostcodes)
    if [ "$KP_STUB_MODE" = host-change ] && [ "$c" -gt 1 ]; then echo "KP: example.org 502"; else echo "KP: example.org 200"; fi ;;
  *"State.Running"*)
    if [ "${KP_STUB_MODE#live}" != "$KP_STUB_MODE" ]; then echo "KP: $KP_STUB_IMAGE true yes OURS $KP_STUB_BLOCKSHA"; else echo "KP: NONE false no NONE NONE"; fi ;;
  *"sha256sum .apns_key.p8.tmp"*|*"sha256sum .fcm_key.json.tmp"*) cat >/dev/null; echo "KP: CHANGED" ;;
  *".compose.yaml.tmp"*) cat >"$KP_STUB_DIR/compose.yaml" ;;
  *" validate "*) c=$(n validate); if [ "$KP_STUB_MODE" = validate-fail ] && [ "$c" -gt 1 ]; then exit 1; fi ;;
  *"prev=0"*"vor-"*) echo "KP: 0" ;;
  *"sites/.kube-puls-relay.caddy.tmp && mv"*) cat >/dev/null ;;
  *"docker logs"*) echo "KP: PUSH-ON" ;;
esac
exit 0
STUB
chmod +x "$tmp/srv"
apply() { # $1 mode; sets out, rc, log
  rm -rf "$tmp/st"; mkdir "$tmp/st"; log="$tmp/st/log"
  rc=0
  out="$(KP_STUB_LOG="$log" KP_STUB_DIR="$tmp/st" KP_STUB_MODE="$1" KP_RUN="$tmp/srv" KP_SMOKE_WAIT=0 run --apply --yes)" || rc=$?
}
has()  { grep -qF -- "$1" "$log"; }
count() { grep -cF -- "$1" "$log" || true; }

# Behaviour: a clean first deploy starts the container, attaches Caddy without
# making the relay network its default gateway, reloads once and exits 0.
write_env; apply ok
[ "$rc" = 0 ] && ok "apply: clean run exits 0" || bad "apply: clean run exits 0 (rc=$rc): $out"
has "docker compose up -d --remove-orphans --force-recreate" && ok "apply: new keys recreate the container" || bad "apply: new keys recreate the container"
has "docker network connect --gw-priority -1 proxy_kube-puls caddy-1" && ok "apply: Caddy attached with lowest gateway priority" || bad "apply: Caddy attached with lowest gateway priority"
[ "$(count ' reload ')" = 1 ] && ok "apply: exactly one reload" || bad "apply: exactly one reload"
if has "rm -f /srv/caddy/sites/kube-puls-relay.caddy"; then bad "apply: clean run removes nothing"; else ok "apply: clean run removes nothing"; fi
# Behaviour: key content never reaches the output, the remote scripts or the compose file.
if grep -q KEYMARKER <<<"$out" || grep -q KEYMARKER "$log" || grep -q KEYMARKER "$tmp/st/compose.yaml"; then bad "apply: key content stays out of output, commands and compose file"; else ok "apply: key content stays out of output, commands and compose file"; fi

# Behaviour: if the new config does not validate, the block is removed again,
# Caddy is never reloaded and is detached from the relay network; exit 1.
apply validate-fail
[ "$rc" = 1 ] && ok "validate fails: exit 1" || bad "validate fails: exit 1 (rc=$rc)"
has "rm -f /srv/caddy/sites/kube-puls-relay.caddy" && ok "validate fails: block removed" || bad "validate fails: block removed"
[ "$(count ' reload ')" = 0 ] && ok "validate fails: no reload" || bad "validate fails: no reload"
has "docker network disconnect proxy_kube-puls caddy-1" && ok "validate fails: Caddy detached again" || bad "validate fails: Caddy detached again"

# Behaviour: if another site answers differently after the reload, the block is
# removed and Caddy reloaded a second time; exit 1.
apply host-change
[ "$rc" = 1 ] && ok "other site changes: exit 1" || bad "other site changes: exit 1 (rc=$rc)"
has "rm -f /srv/caddy/sites/kube-puls-relay.caddy" && [ "$(count ' reload ')" = 2 ] && ok "other site changes: block removed, reloaded again" || bad "other site changes: block removed, reloaded again"

# Behaviour: if only the new host fails its smoke test, nothing is torn down; exit 3.
apply smoke-fail
[ "$rc" = 3 ] && ok "smoke test fails: exit 3" || bad "smoke test fails: exit 3 (rc=$rc)"
if has "rm -f /srv/caddy/sites/kube-puls-relay.caddy" || has "network disconnect"; then bad "smoke test fails: config kept"; else ok "smoke test fails: config kept"; fi

# Behaviour: if Caddy answers 404 for the CVE list (the relay never sees the
# request), the smoke test fails and the config is kept; exit 3.
apply cve-blocked
[ "$rc" = 3 ] && ok "smoke test: CVE list blocked -> exit 3" || bad "smoke test: CVE list blocked -> exit 3 (rc=$rc)"
grep -q "/v1/cve/kubernetes -> 404" <<<"$out" && ok "smoke test names the CVE list answer" || bad "smoke test names the CVE list answer"
if has "rm -f /srv/caddy/sites/kube-puls-relay.caddy" || has "network disconnect"; then bad "CVE list blocked: config kept"; else ok "CVE list blocked: config kept"; fi
# Behaviour: the relay's own 503 (cve_list_unavailable: no list yet) passes.
apply cve-loading
[ "$rc" = 0 ] && ok "smoke test: CVE list still loading (503) passes" || bad "smoke test: CVE list still loading (503) passes (rc=$rc): $out"

# Behaviour: a 503 without the relay's answer comes from Caddy (relay not
# reachable); the smoke test fails and the config is kept; exit 3.
apply cve-proxy-503
[ "$rc" = 3 ] && ok "smoke test: Caddy's 503 for the CVE list -> exit 3" || bad "smoke test: Caddy's 503 for the CVE list -> exit 3 (rc=$rc)"

# Behaviour: the probe script itself tells the relay's 503 from Caddy's. It
# runs for real here, against a fake curl that answers like the server would.
cat >"$tmp/curl" <<'FAKE'
#!/usr/bin/env sh
for u; do :; done
case "$u" in
  */healthz) printf 200 ;;
  */kp-not-a-path) printf 404 ;;
  */v1/cve/kubernetes)
    if [ "$KP_FAKE_CVE" = relay ]; then printf '{"status":503,"error":"cve_list_unavailable"}\n 503'; else printf ' 503'; fi ;;
esac
FAKE
chmod +x "$tmp/curl"
apply_exec() { # $1 = relay | caddy
  rm -rf "$tmp/st"; mkdir "$tmp/st"; log="$tmp/st/log"; rc=0
  out="$(KP_FAKE_CVE="$1" KP_CURL="$tmp/curl" KP_STUB_LOG="$log" KP_STUB_DIR="$tmp/st" KP_STUB_MODE="exec-$1-503" KP_RUN="$tmp/srv" KP_SMOKE_WAIT=0 run --apply --yes)" || rc=$?
}
apply_exec relay
[ "$rc" = 0 ] && grep -q "/v1/cve/kubernetes -> 503-relay" <<<"$out" && ok "probe script: relay's 503 is recognised" || bad "probe script: relay's 503 is recognised (rc=$rc): $out"
apply_exec caddy
[ "$rc" = 3 ] && grep -q "/v1/cve/kubernetes -> 503$" <<<"$out" && ok "probe script: Caddy's bare 503 fails" || bad "probe script: Caddy's bare 503 fails (rc=$rc): $out"

# Behaviour: --check reports a healthy deployment with exit 0 and sends only reading commands.
rm -rf "$tmp/st"; mkdir "$tmp/st"; log="$tmp/st/log"
img="$(sed -n 's/^IMAGE="\(.*\)"$/\1/p' "$here/deploy.sh")"
bsha="$( (sha256sum "$here/kube-puls-relay.caddy" 2>/dev/null || shasum -a 256 "$here/kube-puls-relay.caddy") | cut -d' ' -f1)"
rc=0; out="$(KP_STUB_LOG="$log" KP_STUB_DIR="$tmp/st" KP_STUB_MODE=live KP_STUB_IMAGE="$img" KP_STUB_BLOCKSHA="$bsha" KP_RUN="$tmp/srv" run --check)" || rc=$?
[ "$rc" = 0 ] && ok "check: healthy deployment exits 0" || bad "check: healthy deployment exits 0 (rc=$rc): $out"
changing='compose (up|pull|down)|network (connect|disconnect)|install |cat >|mv -f|cp -p|mkdir|chmod|reload|rm -f|truncate'
if grep -qE "$changing" "$log"; then bad "check: sends no changing command"; else ok "check: sends no changing command"; fi


# Behaviour: --check flags a CVE list that Caddy blocks (exit 1).
rm -rf "$tmp/st"; mkdir "$tmp/st"; log="$tmp/st/log"
rc=0; out="$(KP_STUB_LOG="$log" KP_STUB_DIR="$tmp/st" KP_STUB_MODE=live-cve-blocked KP_STUB_IMAGE="$img" KP_STUB_BLOCKSHA="$bsha" KP_RUN="$tmp/srv" run --check)" || rc=$?
[ "$rc" = 1 ] && grep -q "CVE list: HTTP 404" <<<"$out" && ok "check: blocked CVE list exits 1" || bad "check: blocked CVE list exits 1 (rc=$rc): $out"

[ "$fails" = 0 ] && echo "all relay deploy tests passed" || { echo "relay deploy tests FAILED"; exit 1; }
