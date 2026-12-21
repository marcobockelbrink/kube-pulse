#!/usr/bin/env bash
# Deploy the Kube Pulse relay (push, feedback, CVE list) behind the SHARED production Caddy.
#
#   deploy/relay/deploy.sh [--dry-run|--check|--apply|--render] [--yes]
#
#   --dry-run  (default) show what --apply would do; changes nothing.
#   --check    report the live state; changes nothing. Exit 0 = all in order.
#   --apply    deploy. Asks for confirmation unless --yes is given.
#   --render   print the compose file and the Caddy block; no server contact.
#
# Other live sites run behind the same Caddy, and that Caddy belongs to another
# project. The rules (same spirit as site/deploy.sh):
#   * We never edit a file of another project. The Caddyfile already imports
#     sites/*.caddy (site/deploy.sh put that line there); we only write
#     sites/kube-puls-relay.caddy and its backup sites/kube-puls-relay.caddy.vor-<stamp>.
#   * Everything else we write lives in KP_RELAY_DIR: compose.yaml, data/
#     (SQLite, images; owned by UID 65532) and secrets/ (APNs key, FCM key;
#     owned by UID 65532, mode 0400). Secrets travel over ssh stdin and are
#     never printed.
#   * The relay gets its own Docker network (KP_RELAY_NETWORK). Caddy is
#     attached to it at runtime with `docker network connect` - no restart, no
#     change to the other project's compose file. This attachment is lost when
#     the Caddy container is recreated; --check reports it, and --apply puts it
#     back. For a permanent attachment the owner of the Caddy adds the network
#     to its compose file, like for the other sites.
#   * No port is published: the relay is reachable only through Caddy.
#   * No Caddy restart, only `caddy validate` + `caddy reload`.
#   * One SSH connection (ControlMaster at ~/.ssh/cm-kp-%C), reused if open.
#
# --apply, step by step:
#    1. preflight: local files, secrets present, remote tools, sudo, subnet
#       free or ours, current Caddy config validates, Caddyfile imports sites/*.caddy
#    2. host list before (HTTP code of every site in the Caddyfile)
#    3. confirmation
#    4. directories, secrets, compose.yaml
#    5. docker compose pull + up -d (container recreated if a key changed)
#    6. attach Caddy to the relay network (if not attached)
#    7. relay answers /healthz from inside the Caddy container
#    8. write sites/kube-puls-relay.caddy, caddy validate, caddy reload
#    9. host list after; a persisting difference is a failure
#   10. smoke test: https://<host>/healthz = 200, another path = 404,
#       /v1/cve/kubernetes = 200 or the relay's own 503 (reaches the relay),
#       relay log has no "push disabled"
#
# Rollback (automatic on failure in steps 6-9, Ctrl-C included): the block file
# is removed or its previous version restored (only if this run wrote it), Caddy
# reloaded (only if a reload was attempted), and Caddy detached from the network
# if this run attached it. The relay container, data and secrets stay. A failed smoke test (step 10) keeps the
# config and exits 3 if the other sites are unchanged.
#
# Exit codes: 0 ok; 1 aborted; 3 smoke test failed, config kept; 4 rollback incomplete.
#
# Target and secrets are not in the repo. They come from the local, gitignored
# deploy/relay/deploy.env (see deploy.env.example); it is only read if it is a
# regular file owned by you and not group- or world-writable.
#
# Test seams (env): KP_ENV_FILE, KP_RUN (command prefix that runs a remote shell
# script; when set, no ssh is used), KP_SSH, KP_CURL, KP_SMOKE_WAIT.
set -euo pipefail
# A closed stdout (e.g. `| tee` killed by the same Ctrl-C) must not kill the rollback.
trap '' PIPE

HERE="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
BLOCK="$HERE/kube-puls-relay.caddy"
BLOCK_NAME="kube-puls-relay.caddy"
RELAY_HOST="api.kube-puls.bockelbrink.net"
CONTAINER="kube-puls-relay"
# v1.3.0, multi-arch index. Verify before changing: docs/relay.md (cosign verify).
IMAGE="ghcr.io/marcobockelbrink/kube-pulse-relay@sha256:c9c8f66df4048e345e69c34de54ef62033b9819a6221bf476ceca948041c77c7"
APNS_TOPIC="io.github.marcobockelbrink.kubepulse"
IMPORT_LINE='import sites/*.caddy'
CADDY_CONFIG="/etc/caddy/Caddyfile" # path inside the Caddy container

KP_ENV_FILE="${KP_ENV_FILE:-$HERE/deploy.env}"
KP_SSH="${KP_SSH:-ssh}"
KP_CURL="${KP_CURL:-curl}"
KP_SMOKE_WAIT="${KP_SMOKE_WAIT:-90}"
CONTROL_PATH="$HOME/.ssh/cm-kp-%C"

STATE=idle # idle -> changing -> finished|kept|rolledback
STAMP=""
PREV_BLOCK=0
WROTE_BLOCK=0
RELOAD_ATTEMPTED=0
CONNECTED_BY_US=0
SECRET_CHANGED=0
MASTER_OPENED=0
USE_SSH=0
HOSTS=()

say()  { printf '%s\n' "$*"; }
step() { printf '\n==> [%s] %s\n' "$1" "$2"; }
warn() { printf '!!! %s\n' "$*" >&2; }
die()  { warn "ABORT: $*"; exit 1; }

remote()       { "${RUN[@]}" "$1" </dev/null; }
remote_stdin() { "${RUN[@]}" "$1"; }

# The payload of the single `KP: ` line in $1; fails if there is not exactly one.
kp_answer() {
  local lines
  lines="$(printf '%s\n' "$1" | grep '^KP: ' || true)"
  [ -n "$lines" ] && [ "$(printf '%s\n' "$lines" | wc -l | tr -d ' ')" = 1 ] || return 1
  printf '%s' "${lines#KP: }"
}
is_sha() { [[ "$1" =~ ^[0-9a-f]{64}$ ]]; }
sha_local() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1
}

load_config() {
  local f="$KP_ENV_FILE" k missing=()
  if [ -e "$f" ] || [ -L "$f" ]; then
    [ ! -L "$f" ] && [ -f "$f" ] || die "$f must be a regular file (not a symlink)"
    [ -n "$(find "$f" -prune -user "$(id -u)")" ] || die "$f is not owned by you; refusing to read it"
    [ -z "$(find "$f" -prune \( -perm -020 -o -perm -002 \))" ] \
      || die "$f is group- or world-writable; refusing to read it (chmod 600 $f)"
    "${BASH:-bash}" -n "$f" 2>/dev/null || die "$f: syntax error; see deploy.env.example"
    # shellcheck source=/dev/null
    . "$f" || die "cannot read $f"
  fi
  for k in KP_BASE KP_CONTAINER KP_RELAY_DIR KP_RELAY_NETWORK KP_RELAY_SUBNET \
           KP_APNS_KEY_FILE KP_APNS_KEY_ID KP_APNS_TEAM_ID KP_FCM_FILE; do
    [ -n "${!k:-}" ] || missing+=("$k")
  done
  if [ -z "${KP_REMOTE:-}" ] && [ -z "${KP_RUN+set}" ]; then missing+=(KP_REMOTE); fi
  [ "${#missing[@]}" -eq 0 ] \
    || die "not set: ${missing[*]}. Copy deploy/relay/deploy.env.example to $KP_ENV_FILE, fill it in, chmod 600 it."
  KP_REMOTE="${KP_REMOTE:-}"
  [[ "$KP_BASE" == /* ]] || die "KP_BASE must be an absolute path"
  [[ "$KP_RELAY_DIR" =~ ^/[A-Za-z0-9._/-]+$ ]] && [[ "$KP_RELAY_DIR" != *..* ]] \
    || die "KP_RELAY_DIR must be an absolute path of plain characters"
  [[ "$KP_RELAY_DIR" == */kube-puls-relay ]] || die "KP_RELAY_DIR must end in /kube-puls-relay"
  [ -z "$KP_REMOTE" ] || [[ "$KP_REMOTE" =~ ^[A-Za-z0-9_][A-Za-z0-9_.@-]*$ ]] || die "KP_REMOTE is not a plain ssh host alias"
  [[ "$KP_CONTAINER" =~ ^[A-Za-z0-9][A-Za-z0-9_.-]*$ ]] || die "KP_CONTAINER is not a plain container name"
  [[ "$KP_RELAY_NETWORK" =~ ^[A-Za-z0-9][A-Za-z0-9_.-]*$ ]] || die "KP_RELAY_NETWORK is not a plain network name"
  [[ "$KP_RELAY_SUBNET" =~ ^([0-9]{1,3}\.){3}[0-9]{1,3}/(1[6-9]|2[0-9])$ ]] || die "KP_RELAY_SUBNET must be an IPv4 CIDR (/16 to /29)"
  [[ "$KP_APNS_KEY_ID" =~ ^[A-Z0-9]{10}$ ]] || die "KP_APNS_KEY_ID must be 10 characters A-Z 0-9"
  [[ "$KP_APNS_TEAM_ID" =~ ^[A-Z0-9]{10}$ ]] || die "KP_APNS_TEAM_ID must be 10 characters A-Z 0-9"
  KP_CADDY="docker exec $KP_CONTAINER caddy"
  if [ -z "${KP_RUN+set}" ]; then
    USE_SSH=1
    RUN=("$KP_SSH" -o ControlMaster=auto -o "ControlPath=$CONTROL_PATH" -o ControlPersist=120 "$KP_REMOTE")
  else
    read -ra RUN <<<"$KP_RUN"
  fi
  BASE_Q="$(printf '%q' "$KP_BASE")"
  DIR_Q="$(printf '%q' "$KP_RELAY_DIR")"
}

check_secret_files() {
  local f
  for f in "$KP_APNS_KEY_FILE" "$KP_FCM_FILE"; do
    [ -f "$f" ] && [ -r "$f" ] && [ -s "$f" ] || die "secret file missing or empty: $f"
    [ -z "$(find "$f" -prune \( -perm -040 -o -perm -004 \))" ] \
      || die "$f is readable by group or others (chmod 600 it)"
  done
}

render_compose() {
  cat <<EOF
# Written by deploy/relay/deploy.sh of the kube-pulse repo; edit there, never here.
name: kube-puls-relay
services:
  relay:
    container_name: $CONTAINER
    image: $IMAGE
    restart: unless-stopped
    read_only: true
    cap_drop: [ALL]
    security_opt: ["no-new-privileges:true"]
    environment:
      # Only the proxy network may set X-Forwarded-For (Caddy and the relay are alone on it).
      RELAY_TRUSTED_PROXIES: "$KP_RELAY_SUBNET"
      RELAY_APNS_KEY_FILE: /run/secrets/apns_key
      RELAY_APNS_KEY_ID: "$KP_APNS_KEY_ID"
      RELAY_APNS_TEAM_ID: "$KP_APNS_TEAM_ID"
      RELAY_APNS_TOPIC: $APNS_TOPIC
      RELAY_FCM_CREDENTIALS_FILE: /run/secrets/fcm_key
      # Self-check: while the relay cannot reach its own public address it holds "unreachable" notices.
      RELAY_PUBLIC_URL: "https://$RELAY_HOST"
    secrets: [apns_key, fcm_key]
    volumes:
      - ./data:/data
    networks: [proxy]
    # No ports: reachable only through the reverse proxy.

secrets:
  apns_key:
    file: ./secrets/apns_key.p8
  fcm_key:
    file: ./secrets/fcm_key.json

networks:
  proxy:
    name: $KP_RELAY_NETWORK
    ipam:
      config:
        - subnet: $KP_RELAY_SUBNET
EOF
}

open_master() {
  [ "$USE_SSH" = 1 ] || return 0
  if "$KP_SSH" -o "ControlPath=$CONTROL_PATH" -O check "$KP_REMOTE" >/dev/null 2>&1; then
    say "ssh: reusing master connection"; return 0
  fi
  "$KP_SSH" -o ControlMaster=yes -o "ControlPath=$CONTROL_PATH" -o ControlPersist=120 -fN "$KP_REMOTE" \
    || die "cannot open the ssh master connection"
  MASTER_OPENED=1
  say "ssh: master connection open"
}
close_master() {
  [ "$MASTER_OPENED" = 1 ] || return 0
  "$KP_SSH" -o "ControlPath=$CONTROL_PATH" -O exit "$KP_REMOTE" >/dev/null 2>&1 || true
  MASTER_OPENED=0
}

# Site addresses of the Caddyfile and of every sites/*.caddy (column-0 lines ending in `{`).
read_hosts() {
  local cf
  cf="$(remote "echo KP-BEGIN; cd $BASE_Q && cat Caddyfile sites/*.caddy 2>/dev/null; echo; echo KP-END")" || die "cannot read the Caddy config"
  cf="$(printf '%s\n' "$cf" | awk '/^KP-END$/ { on = 0 } on { print } /^KP-BEGIN$/ { on = 1 }')"
  HOSTS=()
  while IFS= read -r h; do [ "$h" = "$RELAY_HOST" ] || HOSTS+=("$h"); done < <(awk '
    /^[^ \t#({}]/ {
      line = $0; sub(/[ \t]+$/, "", line)
      if (line !~ /\{$/) next
      sub(/\{$/, "", line)
      n = split(line, parts, /[ ,\t]+/)
      for (i = 1; i <= n; i++) {
        h = parts[i]; sub(/^https?:\/\//, "", h); sub(/\/.*$/, "", h); sub(/:[0-9]+$/, "", h)
        if (h == "" || h ~ /\*/ || h !~ /\./ || h !~ /^[A-Za-z0-9.-]+$/) continue
        if (!(h in seen)) { seen[h] = 1; print h }
      }
    }' <<<"$cf")
  [ "${#HOSTS[@]}" -gt 0 ] || die "no site addresses found in the Caddy config"
}

# "host code" per line, curl run ON the server. 000 = not reachable.
host_codes() {
  local script="" h out code
  for h in "$@"; do
    script+="c=\$($KP_CURL -sS -o /dev/null -w '%{http_code}' --max-time 10 https://$h/ 2>/dev/null) || true; "
    script+="printf 'KP: %s %s\\n' '$h' \"\${c:-000}\"; "
  done
  out="$(remote "$script" || true)"
  for h in "$@"; do
    code="$(printf '%s\n' "$out" | awk -v h="$h" '$1 == "KP:" && $2 == h && $3 ~ /^[0-9][0-9][0-9]$/ { print $3; exit }')"
    printf '%s %s\n' "$h" "${code:-000}"
  done
}

hosts_unchanged() {
  local before="$1" now try
  for try in 1 2 3; do
    now="$(host_codes "${HOSTS[@]}")"
    [ "$now" = "$before" ] && { say "$now"; return 0; }
    [ "$try" = 3 ] || { say "differs, probing again ($try/2) in 5s"; sleep 5; }
  done
  warn "before:"; printf '%s\n' "$before" >&2
  warn "now:";    printf '%s\n' "$now" >&2
  return 1
}

# One line of facts about the live state: container image and state, whether
# Caddy is on the relay network, who uses the subnet, sha256 of the block file.
live_state() {
  local out
  out="$(remote "
    img=\$(docker inspect $CONTAINER --format '{{.Config.Image}}' 2>/dev/null | tr -d '[:space:]') || true
    run=\$(docker inspect $CONTAINER --format '{{.State.Running}}' 2>/dev/null | tr -d '[:space:]') || true
    [ -n \"\$img\" ] || img=NONE
    [ \"\$run\" = true ] || run=false
    att=no; docker network inspect $KP_RELAY_NETWORK --format '{{range .Containers}}{{.Name}} {{end}}' 2>/dev/null | tr ' ' '\n' | grep -qx '$KP_CONTAINER' && att=yes
    net=NONE; docker network inspect $KP_RELAY_NETWORK >/dev/null 2>&1 && net=OURS
    if [ \$net = NONE ]; then
      for n in \$(docker network ls -q); do
        docker network inspect \$n --format '{{range .IPAM.Config}}{{.Subnet}} {{end}}' | tr ' ' '\n' | grep -qx '$KP_RELAY_SUBNET' && net=TAKEN
      done
    fi
    f=$BASE_Q/sites/$BLOCK_NAME; blk=NONE; [ -f \"\$f\" ] && blk=\$(sha256sum \"\$f\" | cut -d' ' -f1)
    echo \"KP: \$img \$run \$att \$net \$blk\"")" || die "cannot read the live state"
  kp_answer "$out" || die "live state gave no valid answer"
}

preflight() {
  local mode="$1" out ans
  step 1 "preflight ($mode)"
  [ -f "$BLOCK" ] || die "missing $BLOCK"
  grep -q "^$RELAY_HOST {" "$BLOCK" || die "$BLOCK does not start a site for $RELAY_HOST"
  grep -q "reverse_proxy $CONTAINER:8080" "$BLOCK" || die "$BLOCK does not proxy to $CONTAINER:8080"
  if grep -qE '^[[:space:]]*log([[:space:]{]|$)' "$BLOCK"; then die "$BLOCK has a log directive (the privacy page promises no access logs)"; fi
  check_secret_files
  say "target and secrets: read from $(basename "$KP_ENV_FILE") (values not shown)"
  open_master
  out="$(remote "set -e
    cd $BASE_Q
    test -f Caddyfile
    grep -qxF '$IMPORT_LINE' Caddyfile || { echo 'KP: NOIMPORT'; exit 0; }
    command -v sha256sum >/dev/null; command -v $KP_CURL >/dev/null
    docker compose version >/dev/null
    sudo -n true
    docker inspect $KP_CONTAINER >/dev/null
    echo \"KP: OK \$($KP_CADDY version | head -n 1)\"")" \
    || die "remote preflight failed (base dir, Caddyfile, sha256sum, curl, docker compose, sudo without password or the Caddy container missing)"
  ans="$(kp_answer "$out")" || die "remote preflight gave no valid answer"
  case "$ans" in
    NOIMPORT) die "the Caddyfile does not import sites/*.caddy; run site/deploy.sh first" ;;
    "OK "*) say "caddy: ${ans#OK }" ;;
    *) die "remote preflight gave an unexpected answer" ;;
  esac
  if [ "$mode" = apply ]; then
    remote "$KP_CADDY validate --config $CADDY_CONFIG --adapter caddyfile" >/dev/null 2>&1 \
      || die "the CURRENT Caddy config does not validate; not touching anything"
    say "current Caddy config validates: ok"
  fi
}

# ---------------------------------------------------------------- rollback
rollback() {
  trap '' INT TERM HUP
  set +e
  STATE=rolledback
  local bad=0
  exec 1>&2 # stdout may be gone; everything from here goes to stderr
  step R "ROLLBACK"
  if [ "$WROTE_BLOCK" = 1 ]; then
    if [ "$PREV_BLOCK" = 1 ]; then
      if remote "cd $BASE_Q/sites && cp -p $BLOCK_NAME.vor-$STAMP .$BLOCK_NAME.tmp && mv -f .$BLOCK_NAME.tmp $BLOCK_NAME"; then
        say "sites/$BLOCK_NAME: previous version restored"
      else warn "restoring sites/$BLOCK_NAME FAILED"; bad=1; fi
    else
      if remote "rm -f $BASE_Q/sites/$BLOCK_NAME $BASE_Q/sites/.$BLOCK_NAME.tmp"; then
        say "sites/$BLOCK_NAME: removed"
      else warn "removing sites/$BLOCK_NAME FAILED"; bad=1; fi
    fi
  fi
  if [ "$RELOAD_ATTEMPTED" = 1 ]; then
    if remote "$KP_CADDY reload --config $CADDY_CONFIG --adapter caddyfile"; then
      say "caddy reloaded with the restored config"
    else warn "caddy reload after rollback FAILED"; bad=1; fi
  fi
  if [ "$CONNECTED_BY_US" = 1 ]; then
    if remote "docker network disconnect $KP_RELAY_NETWORK $KP_CONTAINER 2>/dev/null
        docker network inspect $KP_RELAY_NETWORK --format '{{range .Containers}}{{.Name}} {{end}}' | tr ' ' '\n' | grep -qx '$KP_CONTAINER' && exit 1; exit 0"; then
      say "Caddy is not attached to $KP_RELAY_NETWORK (as before this run)"
    else warn "detaching Caddy from the relay network FAILED"; bad=1; fi
  fi
  if [ "$PREV_BLOCK" = 1 ] || [ "$WROTE_BLOCK" = 0 ]; then
    warn "relay container, compose.yaml, data and secrets left as this run made them. If a block for"
    warn "$RELAY_HOST was live before, check it: deploy/relay/deploy.sh --check"
  else
    say "relay container, data and secrets left in place (not reachable from outside without the block)"
  fi
  return "$bad"
}

on_exit() {
  local rc=$?
  trap '' INT TERM HUP
  if [ "$rc" -ne 0 ] && [ "$STATE" = changing ]; then
    if rollback; then warn "rolled back. Exit $rc."
    else warn "ROLLBACK INCOMPLETE - manual action needed (docs/relay.md, section on rolling out)."; rc=4; fi
  fi
  close_master
  exit "$rc"
}
trap on_exit EXIT
trap 'warn "interrupted"; exit 130' INT TERM HUP

# ---------------------------------------------------------------- modes
describe_plan() { # $1 = live state line
  local img run att net blk
  read -r img run att net blk <<<"$1"
  case "$net" in
    TAKEN) die "the subnet KP_RELAY_SUBNET is used by another Docker network; choose a free one" ;;
    NONE) say "network: would be created" ;;
    OURS) say "network: exists" ;;
    *) die "unexpected live state: $(printf '%s' "$1" | tr -cd '[:alnum:] @:./_-' | cut -c1-200)" ;;
  esac
  if [ "$img" = NONE ]; then say "relay container: would be created ($IMAGE)"
  elif [ "$img" = "$IMAGE" ] && [ "$run" = true ]; then say "relay container: running with the wanted image"
  else say "relay container: would be updated or started (now: running=$run)"; fi
  if [ "$att" = yes ]; then say "Caddy: already attached to the relay network"
  else say "Caddy: would be attached to the relay network (docker network connect, no restart)"; fi
  if [ "$blk" = NONE ]; then say "sites/$BLOCK_NAME: would be created"
  elif [ "$blk" = "$(sha_local "$BLOCK")" ]; then say "sites/$BLOCK_NAME: unchanged"
  else is_sha "$blk" || die "unexpected block state"; say "sites/$BLOCK_NAME: would be updated"; fi
}

do_dry_run() {
  say "DRY-RUN: nothing will be changed. Use --apply to deploy."
  preflight dry-run
  step 2 "host list (read-only)"
  read_hosts
  host_codes "${HOSTS[@]}"
  step 3 "plan"
  local st
  st="$(live_state)" || exit 1
  describe_plan "$st"
  say "secrets: APNs key and FCM key would be copied to the relay directory (owner 65532, mode 0400)"
  say ""
  say "DRY-RUN done: nothing changed."
}

relay_health() { # prints the HTTP code of /healthz, of an unknown path and of the CVE list (503-relay = the relay's own 503), from the server
  kp_answer "$(remote "a=\$($KP_CURL -sS -o /dev/null -w '%{http_code}' --max-time 10 https://$RELAY_HOST/healthz 2>/dev/null) || true
    b=\$($KP_CURL -sS -o /dev/null -w '%{http_code}' --max-time 10 https://$RELAY_HOST/kp-not-a-path 2>/dev/null) || true
    c=\$($KP_CURL -sS -o /dev/null -w '%{http_code}' --max-time 10 https://$RELAY_HOST/v1/cve/kubernetes 2>/dev/null) || true
    if [ \"\$c\" = 503 ] && $KP_CURL -sS --max-time 10 https://$RELAY_HOST/v1/cve/kubernetes 2>/dev/null | grep -q cve_list_unavailable; then c=503-relay; fi
    echo \"KP: \${a:-000} \${b:-000} \${c:-000}\"" || true)" || printf '000 000 000'
}

# cve_reached: $1 = HTTP code of the CVE list. 200 = list, 503-relay = the
# relay's own 503 (cve_list_unavailable: no list yet); both prove the request
# reached the relay. Anything else fails: Caddy's catch-all 404 (route not
# passed on), a bare 503 or 502 from Caddy (relay not reachable), 429 (rate
# limit). The relay itself answers 404 only with RELAY_CVE_EVERY=0, which
# render_compose never sets.
cve_reached() {
  [ "$1" = 200 ] || [ "$1" = 503-relay ]
}

push_log_state() { # PUSH-ON, PUSH-OFF or UNKNOWN from the relay's log
  kp_answer "$(remote "l=\$(docker logs $CONTAINER 2>&1) || { echo 'KP: UNKNOWN'; exit 0; }
    if [ -z \"\$l\" ]; then echo 'KP: UNKNOWN'
    elif printf '%s' \"\$l\" | grep -q 'push disabled'; then echo 'KP: PUSH-OFF'; else echo 'KP: PUSH-ON'; fi" || true)" || printf UNKNOWN
}

do_check() {
  local okay=0 img run att net blk a b c
  preflight check
  step 2 "live state"
  local st
  st="$(live_state)" || exit 1
  read -r img run att net blk <<<"$st"
  if [ "$img" = "$IMAGE" ] && [ "$run" = true ]; then say "relay container: running, wanted image"
  else say "relay container: NOT in order (running=$run, wanted image=$([ "$img" = "$IMAGE" ] && echo yes || echo no))"; okay=1; fi
  if [ "$att" = yes ]; then say "Caddy on the relay network: yes"
  else say "Caddy on the relay network: NO (Caddy recreated? run --apply)"; okay=1; fi
  if [ "$blk" = "$(sha_local "$BLOCK")" ]; then say "block file: matches repo"
  else say "block file: MISSING or DIFFERS from repo"; okay=1; fi
  read -r a b c <<<"$(relay_health)"
  say "https://$RELAY_HOST/healthz: HTTP $a; unknown path: HTTP $b; CVE list: HTTP $c"
  [ "$a" = 200 ] && [ "$b" = 404 ] && cve_reached "$c" || okay=1
  case "$(push_log_state)" in
    PUSH-ON) say "push: configured" ;;
    PUSH-OFF) say "push: DISABLED (relay log says so)"; okay=1 ;;
    *) say "push: UNKNOWN"; okay=1 ;;
  esac
  return "$okay"
}

put_secret() { # $1 local file, $2 remote name; content goes over stdin, never in arguments
  local out ans
  out="$(remote_stdin "set -e; umask 077; cd $DIR_Q/secrets
    trap 'rm -f .$2.tmp' EXIT
    old=NONE; [ -e $2 ] && old=\$(sudo -n sha256sum $2 | cut -d' ' -f1)
    cat > .$2.tmp
    new=\$(sha256sum .$2.tmp | cut -d' ' -f1)
    if [ \"\$old\" = \"\$new\" ]; then echo 'KP: SAME'; exit 0; fi
    sudo -n install -o 65532 -g 65532 -m 0400 .$2.tmp $2
    echo 'KP: CHANGED'" <"$1")" || die "copying $2 failed"
  ans="$(kp_answer "$out")" || die "copying $2 gave no valid answer"
  case "$ans" in
    SAME) say "$2: unchanged" ;;
    CHANGED) SECRET_CHANGED=1; say "$2: written" ;;
    *) die "copying $2 gave an unexpected answer" ;;
  esac
}

do_apply() {
  local yes="$1" before ans att out a b c waited=0 delay=3
  preflight apply
  step 2 "host list before"
  read_hosts
  before="$(host_codes "${HOSTS[@]}")"
  say "$before"
  if ! grep -qv ' 000$' <<<"$before"; then
    die "no site answers from the server (all 000): the before/after comparison would prove nothing"
  fi
  if grep -q ' 000$' <<<"$before"; then
    warn "some hosts are already unreachable (000) from the server; the before/after comparison is weak for them."
  fi
  local st0
  st0="$(live_state)" || exit 1
  describe_plan "$st0"

  step 3 "confirmation"
  if [ "$yes" != 1 ]; then
    read -r -p "Deploy the relay now? Type 'yes': " ans || die "no answer (use --yes for non-interactive runs)"
    [ "$ans" = yes ] || die "not confirmed"
  else
    say "--yes given"
  fi
  STAMP="$(date +%Y%m%d-%H%M%S)-$$-$RANDOM"

  step 4 "directories, secrets, compose.yaml"
  remote "set -e; umask 077
    mkdir -p $DIR_Q/secrets
    chmod 700 $DIR_Q $DIR_Q/secrets
    sudo -n install -d -o 65532 -g 65532 -m 0700 $DIR_Q/data" || die "creating the directories failed"
  put_secret "$KP_APNS_KEY_FILE" apns_key.p8
  put_secret "$KP_FCM_FILE" fcm_key.json
  render_compose | remote_stdin "set -e; umask 077; cat > $DIR_Q/.compose.yaml.tmp && mv -f $DIR_Q/.compose.yaml.tmp $DIR_Q/compose.yaml" \
    || die "writing compose.yaml failed"
  say "written (secrets not shown)"

  step 5 "docker compose pull + up"
  local recreate=""
  # A running container keeps the old key file and the key in memory: recreate it.
  if [ "$SECRET_CHANGED" = 1 ]; then recreate=" --force-recreate"; say "a key changed: the container is recreated"; fi
  remote "set -e; cd $DIR_Q; docker compose pull -q; docker compose up -d --remove-orphans$recreate" || die "docker compose failed"

  step 6 "attach Caddy to the relay network"
  local st
  st="$(live_state)" || exit 1
  read -r _ _ att _ _ <<<"$st"
  STATE=changing
  if [ "$att" = yes ]; then say "already attached"
  else
    CONNECTED_BY_US=1 # set before the action: an interrupted connect is undone too
    # --gw-priority -1: this network must never become Caddy's default gateway
    # (that would move the default route of the shared proxy).
    remote "docker network connect --gw-priority -1 $KP_RELAY_NETWORK $KP_CONTAINER" || die "docker network connect failed"
    say "attached (no restart)"
  fi

  step 7 "relay answers from inside the Caddy container"
  out=""
  for _ in 1 2 3 4 5 6 7 8 9 10; do
    out="$(remote "docker exec $KP_CONTAINER wget -q -T 5 -O - http://$CONTAINER:8080/healthz 2>/dev/null | head -c 16 | tr -cd 'a-z'; echo" || true)"
    [ "$out" = ok ] && break
    sleep 3
  done
  [ "$out" = ok ] || die "the relay does not answer /healthz from the Caddy container (docker logs $CONTAINER)"
  say "ok"

  step 8 "write sites/$BLOCK_NAME, caddy validate, caddy reload"
  out="$(remote "set -e; cd $BASE_Q/sites
    prev=0; if [ -f $BLOCK_NAME ]; then cp -p $BLOCK_NAME $BLOCK_NAME.vor-$STAMP; prev=1; fi
    echo \"KP: \$prev\"")" || die "backup of the block failed"
  ans="$(kp_answer "$out")" && [[ "$ans" =~ ^[01]$ ]] || die "backup step gave no valid answer"
  PREV_BLOCK="$ans"
  WROTE_BLOCK=1
  remote_stdin "cat > $BASE_Q/sites/.$BLOCK_NAME.tmp && mv -f $BASE_Q/sites/.$BLOCK_NAME.tmp $BASE_Q/sites/$BLOCK_NAME" <"$BLOCK" \
    || die "writing the block file failed"
  remote "$KP_CADDY validate --config $CADDY_CONFIG --adapter caddyfile" || die "caddy validate failed"
  RELOAD_ATTEMPTED=1
  remote "$KP_CADDY reload --config $CADDY_CONFIG --adapter caddyfile" || die "caddy reload failed"

  step 9 "host list after"
  hosts_unchanged "$before" || die "other sites answer differently after the reload"
  say "other sites unchanged: ok"

  step 10 "smoke test https://$RELAY_HOST (up to ${KP_SMOKE_WAIT}s; the first request issues the certificate)"
  while :; do
    read -r a b c <<<"$(relay_health)"
    say "    /healthz -> $a, unknown path -> $b, /v1/cve/kubernetes -> $c"
    [ "$a" = 200 ] && [ "$b" = 404 ] && cve_reached "$c" && break
    if [ "$waited" -ge "$KP_SMOKE_WAIT" ]; then
      warn "SMOKE TEST FAILED after ${waited}s."
      hosts_unchanged "$before" || die "other sites answer differently"
      STATE=kept
      warn "Other sites are fine. Config KEPT (no rollback). Decide by hand: docs/relay.md, section on rolling out."
      exit 3
    fi
    sleep "$delay"; waited=$((waited + delay)); delay=$((delay * 2 > 15 ? 15 : delay * 2))
  done
  case "$(push_log_state)" in
    PUSH-ON) say "    push: configured (APNs and FCM keys loaded)" ;;
    *) STATE=kept; warn "The relay runs, but its log says push is disabled or unreadable. Config kept."; exit 3 ;;
  esac
  STATE=finished
  say ""
  say "DONE: https://$RELAY_HOST is live."
}

main() {
  local mode=dry-run yes=0 a
  for a in "$@"; do
    case "$a" in
      --dry-run) mode=dry-run ;;
      --check) mode=check ;;
      --apply) mode=apply ;;
      --render) mode=render ;;
      --yes) yes=1 ;;
      -h|--help) sed -n '2,9p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; exit 0 ;;
      *) die "unknown argument: $a" ;;
    esac
  done
  load_config
  case "$mode" in
    render) render_compose; printf '\n# ---- sites/%s ----\n' "$BLOCK_NAME"; cat "$BLOCK" ;;
    dry-run) do_dry_run ;;
    check) do_check ;;
    apply) do_apply "$yes" ;;
  esac
}

main "$@"
