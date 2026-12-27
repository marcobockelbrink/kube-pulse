#!/usr/bin/env bash
# Deploy the Kube Pulse website to the SHARED production Caddy.
#
#   site/deploy.sh [--dry-run|--check|--apply] [--yes]
#
#   --dry-run  (default) show what --apply would do; changes nothing.
#   --check    report the live state (import line, block file, site files,
#              HTTP status); changes nothing. Exit 0 = all in sync.
#   --apply    deploy. Asks for confirmation unless --yes is given.
#
# Several other live sites run behind the same Caddy. The rules:
#   * The only change to an existing file is appending `import sites/*.caddy`
#     to the end of the Caddyfile, once, and only if the Caddyfile still has
#     the exact sha256 it had when it was backed up.
#   * Everything else we write is ours: sites/kube-puls.caddy, the backups
#     sites/Caddyfile.vor-kube-puls-<stamp> and sites/kube-puls.caddy.vor-<stamp>,
#     and kube-puls/ (rsync --delete scoped to that directory; the destination
#     must end in /kube-puls/).
#   * No container restart, only `caddy validate` + `caddy reload`.
#   * One SSH connection: a ControlMaster at ~/.ssh/cm-kp-%C is opened once at
#     the start (one Touch ID) and closed on exit; all ssh and rsync calls reuse it.
#   * Every remote answer the script relies on is one line `KP: ...`, checked
#     against a strict pattern. Anything else (login banners, noise) is ignored;
#     a missing or malformed answer aborts.
#
# --apply, step by step:
#    1. preflight: local files + check.sh, dest guard, remote tools, current
#       config must already validate, sites/ and kube-puls/ not tracked by git
#    2. host list before: every site address in the Caddyfile, HTTP code each
#       (a warning if some are already 000: the comparison is then weak)
#    3. confirmation
#    4. backup Caddyfile (and an existing sites/kube-puls.caddy), record sha256+size
#    5. rsync site/public/ -> kube-puls/, without deleting: the previous block needs its
#       pages until the reload, and again after a rollback
#    6. write sites/kube-puls.caddy
#    7. re-check sha256, then append the import line if it is missing
#    8. caddy validate          9. caddy reload
#   10. host list after; hosts that differ are probed twice more, 5 s apart;
#       a difference that persists is a failure
#   11. smoke test of the new site (6 pages HTTP 200, bare "/" 302 + exactly the CSP of
#       site/caddy/kube-puls.caddy), retried for KP_SMOKE_WAIT seconds (first
#       request issues the certificate); /?lang=de must answer 301
#   12. rsync --delete: remove pages that only the previous version had (a failure only warns)
#
# Rollback (automatic on any failure in steps 4-10, Ctrl-C included; signals
# are ignored while it runs). It only undoes what THIS run did:
#   * Caddyfile: if an append may have happened, the file is checked: when it
#     is exactly the backed-up bytes plus our import line, it is truncated
#     back to the original size and the sha256 verified. If it is anything
#     else (someone changed it after our append) it is NOT touched: exit 4.
#   * sites/kube-puls.caddy: only if this run wrote it: removed, or the
#     previous version restored.
#   * caddy reload: if a reload was attempted (also an ambiguous failed one).
#   * kube-puls/ keeps the new pages next to all previous ones; the restored block
#     serves the pages it had, with the new content where a page exists in both.
#
# Decision: a failed smoke test of the NEW site does not tear anything down.
# The other sites are checked again; only if they differ from "before" do we
# roll back. Otherwise the config stays, the script reports the failure and
# exits 3, and the operator decides (see site/README.md for manual rollback).
#
# Exit codes: 0 ok; 1 aborted (nothing changed or rolled back);
#             3 new site failed its smoke test, other sites fine, config kept;
#             4 rollback incomplete, manual action needed.
#
# Target: the server details are not in the repo. They come from the local,
# gitignored file site/deploy.env (see site/deploy.env.example), which is only
# read if it exists, is a regular file owned by you and is not group- or
# world-writable:
#   KP_REMOTE     ssh host alias
#   KP_BASE       absolute path of the Caddy config directory on the host
#   KP_CONTAINER  Caddy container name (KP_CADDY = docker exec $KP_CONTAINER caddy)
# Variables already set in the environment win over the file. Without a
# target the script refuses to run.
#
# Test seams (env): KP_ENV_FILE, KP_RUN (command prefix that runs a remote
# shell script; when set, no ssh is used and KP_REMOTE is not needed), KP_SSH,
# KP_RSYNC_DEST, KP_CADDY, KP_CURL, KP_RSYNC, KP_SMOKE_WAIT, KP_REPROBE_DELAY.
# See site/tests/deploy_test.sh.
set -euo pipefail

SITE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
SRC="$SITE_DIR/public/"
BLOCK="$SITE_DIR/caddy/kube-puls.caddy"
SITE_HOST="kube-pulse.app"
IMPORT_LINE='import sites/*.caddy'
CADDY_CONFIG="/etc/caddy/Caddyfile" # path inside the Caddy container
START_DE="/de/" # the German start page; bare "/" goes to /en/ without a language (302)
SMOKE_PATHS=("$START_DE" /en/ /datenschutz/ /en/privacy/ /support/ /en/support/)

KP_ENV_FILE="${KP_ENV_FILE:-$SITE_DIR/deploy.env}"
KP_SSH="${KP_SSH:-ssh}"
KP_CURL="${KP_CURL:-curl}"
KP_RSYNC="${KP_RSYNC:-rsync}"
KP_SMOKE_WAIT="${KP_SMOKE_WAIT:-60}"
KP_REPROBE_DELAY="${KP_REPROBE_DELAY:-5}"
CONTROL_PATH="$HOME/.ssh/cm-kp-%C"
# Filled by load_config: KP_REMOTE KP_BASE KP_CONTAINER KP_CADDY KP_RSYNC_DEST
# KP_RUN RUN USE_SSH RSYNC RSYNC_OPTS BASE_Q; by preflight: CSP_EXPECTED.

# State for rollback. Each flag is set BEFORE the action it guards.
STATE=idle # idle -> changing -> finished|kept|rolledback
STAMP=""
SHA_BEFORE=""
SIZE_BEFORE=""
PREV_BLOCK=0
WROTE_BLOCK=0
APPEND_MAYBE=0
RELOAD_ATTEMPTED=0
MASTER_OPENED=0
USE_SSH=0
CSP_EXPECTED=""

say()  { printf '%s\n' "$*"; }
step() { printf '\n==> [%s] %s\n' "$1" "$2"; }
warn() { printf '!!! %s\n' "$*" >&2; }
die()  { warn "ABORT: $*"; exit 1; }

remote()       { "${RUN[@]}" "$1" </dev/null; } # run a shell script on the server
remote_stdin() { "${RUN[@]}" "$1"; }            # same, stdin passed through

# The payload of the single `KP: ` line in $1; fails if there is not exactly one.
kp_answer() {
  local lines
  lines="$(printf '%s\n' "$1" | grep '^KP: ' || true)"
  [ -n "$lines" ] && [ "$(printf '%s\n' "$lines" | wc -l | tr -d ' ')" = 1 ] || return 1
  printf '%s' "${lines#KP: }"
}
is_sha()  { [[ "$1" =~ ^[0-9a-f]{64}$ ]]; }
is_num()  { [[ "$1" =~ ^[0-9]+$ ]]; }

sha_local() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1"; else shasum -a 256 "$1"; fi | cut -d' ' -f1
}

TARGET_VARS="KP_REMOTE KP_BASE KP_CONTAINER KP_CADDY"

# Read site/deploy.env (if present) without letting it override variables that
# are set (non-empty) in the environment. Records each value's source in
# SRC_<name>: env, file or unset.
load_env_file() {
  local f="$KP_ENV_FILE" k saved=() # bash 3.2 (macOS): no associative arrays
  for k in $TARGET_VARS; do
    if [ -n "${!k:-}" ]; then saved+=("$k=${!k}"); printf -v "SRC_$k" env
    else unset "$k"; printf -v "SRC_$k" unset; fi # empty env value = unset
  done
  [ -e "$f" ] || [ -L "$f" ] || return 0
  [ ! -L "$f" ] && [ -f "$f" ] || die "$f must be a regular file (not a symlink)"
  [ -n "$(find "$f" -prune -user "$(id -u)")" ] || die "$f is not owned by you; refusing to read it"
  [ -z "$(find "$f" -prune \( -perm -020 -o -perm -002 \))" ] \
    || die "$f is group- or world-writable; refusing to read it (chmod 600 $f)"
  # A parse error while sourcing does not reliably stop bash 3.2: check first.
  "${BASH:-bash}" -n "$f" 2>/dev/null || die "$f: syntax error (placeholders left in?); fix it, see site/deploy.env.example"
  # shellcheck source=/dev/null
  . "$f" || die "cannot read $f"
  for k in $TARGET_VARS; do
    if [ -n "${!k:-}" ] && [ "$(src_of "$k")" = unset ]; then printf -v "SRC_$k" file; fi
  done
  for k in "${saved[@]+"${saved[@]}"}"; do printf -v "${k%%=*}" '%s' "${k#*=}"; done
}
src_of() { local v="SRC_$1"; printf '%s' "${!v:-unset}"; }

load_config() {
  load_env_file
  local missing=()
  KP_BASE="${KP_BASE:-}"
  KP_REMOTE="${KP_REMOTE:-}"
  KP_CONTAINER="${KP_CONTAINER:-}"
  [ -n "$KP_BASE" ] || missing+=(KP_BASE)
  if [ -z "$KP_REMOTE" ] && { [ -z "${KP_RUN+set}" ] || [ -z "${KP_RSYNC_DEST:-}" ]; }; then missing+=(KP_REMOTE); fi
  if [ -z "${KP_CADDY:-}" ] && [ -z "$KP_CONTAINER" ]; then missing+=(KP_CONTAINER); fi
  if [ "${#missing[@]}" -gt 0 ]; then
    die "no deploy target: ${missing[*]} not set. Copy site/deploy.env.example to $KP_ENV_FILE, fill it in and chmod 600 it."
  fi
  [[ "$KP_BASE" == /* ]] || die "KP_BASE must be an absolute path"
  [ -z "$KP_REMOTE" ] || [[ "$KP_REMOTE" =~ ^[A-Za-z0-9_][A-Za-z0-9_.@-]*$ ]] || die "KP_REMOTE is not a plain ssh host alias"
  [ -z "$KP_CONTAINER" ] || [[ "$KP_CONTAINER" =~ ^[A-Za-z0-9][A-Za-z0-9_.-]*$ ]] || die "KP_CONTAINER is not a plain container name"
  KP_CADDY="${KP_CADDY:-docker exec $KP_CONTAINER caddy}"
  KP_RSYNC_DEST="${KP_RSYNC_DEST:-$KP_REMOTE:$KP_BASE/kube-puls/}"

  # -rlt, not -a: no owner/group/perms from the Mac; new files get the server's umask.
  RSYNC_OPTS=(-rlt --checksum --exclude=.DS_Store --itemize-changes)
  if [ -z "${KP_RUN+set}" ]; then
    USE_SSH=1
    RUN=("$KP_SSH" -o ControlMaster=auto -o "ControlPath=$CONTROL_PATH" -o ControlPersist=120 "$KP_REMOTE")
    RSYNC_OPTS+=(-e "$KP_SSH -o ControlMaster=auto -o ControlPath=$CONTROL_PATH -o ControlPersist=120")
    KP_RUN="${RUN[*]}"
  else
    USE_SSH=0
    read -ra RUN <<<"$KP_RUN"
  fi
  read -ra RSYNC <<<"$KP_RSYNC"
  BASE_Q="$(printf '%q' "$KP_BASE")"
}

# The CSP value of the block file: the single `header Content-Security-Policy "..."` line.
csp_expected() {
  local v
  v="$(sed -n 's/^[[:space:]]*header[[:space:]][[:space:]]*Content-Security-Policy[[:space:]][[:space:]]*"\(.*\)"[[:space:]]*$/\1/p' "$BLOCK")"
  [ -n "$v" ] && [ "$(printf '%s\n' "$v" | wc -l | tr -d ' ')" = 1 ] \
    || die "no single 'header Content-Security-Policy \"...\"' line in $BLOCK"
  printf '%s' "$v"
}

guard_dest() {
  case "$KP_RSYNC_DEST" in
    */kube-puls/) ;;
    *) die "rsync destination must end in /kube-puls/ (got: $KP_RSYNC_DEST)" ;;
  esac
}

open_master() {
  [ "$USE_SSH" = 1 ] || return 0
  if "$KP_SSH" -o "ControlPath=$CONTROL_PATH" -O check "$KP_REMOTE" >/dev/null 2>&1; then
    say "ssh: reusing master connection $CONTROL_PATH"
    return 0
  fi
  "$KP_SSH" -o ControlMaster=yes -o "ControlPath=$CONTROL_PATH" -o ControlPersist=120 -fN "$KP_REMOTE" \
    || die "cannot open the ssh master connection to $KP_REMOTE"
  MASTER_OPENED=1
  say "ssh: master connection open ($CONTROL_PATH)"
}

close_master() {
  [ "$MASTER_OPENED" = 1 ] || return 0
  "$KP_SSH" -o "ControlPath=$CONTROL_PATH" -O exit "$KP_REMOTE" >/dev/null 2>&1 || true
  MASTER_OPENED=0
}

# Site addresses from a Caddyfile on stdin: column-0 lines ending in `{` that
# are not snippets `(`, global options `{`, comments or closing braces.
# Split on commas/spaces, strip scheme and port, skip wildcards and non-hosts.
hosts_from_caddyfile() {
  awk '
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
    }'
}

# "host code" per line, curl run ON the server. 000 = not reachable.
# Hosts are validated names (hosts_from_caddyfile or SITE_HOST).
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

# Compare the current host codes with $1 ("before"). Hosts that differ are
# probed twice more, KP_REPROBE_DELAY seconds apart. Fails if any still differ.
hosts_unchanged() {
  local before="$1" now pending=() h b try line
  now="$(host_codes "${HOSTS[@]}")"
  say "$now"
  while IFS= read -r line; do
    grep -qxF "$line" <<<"$now" || pending+=("${line%% *}")
  done <<<"$before"
  for try in 1 2; do
    [ "${#pending[@]}" -gt 0 ] || break
    say "differs: ${pending[*]} - probing again ($try/2) in ${KP_REPROBE_DELAY}s"
    sleep "$KP_REPROBE_DELAY"
    now="$(host_codes "${pending[@]}")"
    say "$now"
    pending=()
    while IFS= read -r line; do
      grep -qxF "$line" <<<"$before" || pending+=("${line%% *}")
    done <<<"$now"
  done
  [ "${#pending[@]}" -eq 0 ] && return 0
  for h in "${pending[@]}"; do
    b="$(grep "^$h " <<<"$before" || true)"
    warn "still different: before '$b', now '$(grep "^$h " <<<"$now" || true)'"
  done
  return 1
}

preflight() {
  local mode="$1" out ans
  step 1 "preflight ($mode)"
  [ -f "$BLOCK" ] || die "missing $BLOCK"
  [ -f "${SRC}de/index.html" ] || die "missing ${SRC}de/index.html"
  CSP_EXPECTED="$(csp_expected)" || exit 1
  if [ "$mode" != check ]; then
    bash "$SITE_DIR/check.sh" "$SITE_DIR/public" || die "site/check.sh found problems"
    say "check.sh: ok"
  fi
  guard_dest
  local k
  for k in KP_REMOTE KP_BASE KP_CONTAINER; do say "$k: ${!k:-(none)} ($(src_of "$k"))"; done
  local csrc; csrc="$(src_of KP_CADDY)"; [ "$csrc" != unset ] || csrc="from KP_CONTAINER"
  say "KP_CADDY: $KP_CADDY ($csrc)"
  say "remote: ${KP_RUN}   base: $KP_BASE"
  say "rsync dest: $KP_RSYNC_DEST"
  open_master
  out="$(remote "set -e
    cd $BASE_Q
    test -f Caddyfile
    command -v sha256sum >/dev/null
    command -v truncate >/dev/null
    command -v $KP_CURL >/dev/null
    command -v rsync >/dev/null
    if command -v git >/dev/null 2>&1 && git rev-parse --is-inside-work-tree >/dev/null 2>&1; then
      if [ -n \"\$(git ls-files -- sites kube-puls)\" ]; then echo 'KP: TRACKED'; exit 0; fi
    fi
    v=\$($KP_CADDY version | head -n 1)
    echo \"KP: OK \$v\"")" || die "remote preflight failed (base dir, Caddyfile, sha256sum, truncate, curl, rsync or caddy missing)"
  ans="$(kp_answer "$out")" || die "remote preflight gave no valid answer"
  case "$ans" in
    TRACKED) die "sites/ or kube-puls/ is tracked by the other repo's git; refusing" ;;
    "OK "*) say "caddy: ${ans#OK }" ;;
    *) die "remote preflight gave an unexpected answer" ;;
  esac
  if [ "$mode" = apply ]; then
    remote "$KP_CADDY validate --config $CADDY_CONFIG --adapter caddyfile" >/dev/null 2>&1 \
      || die "the CURRENT config does not validate; not touching anything"
    say "current config validates: ok"
  fi
}

read_hosts() {
  local cf
  cf="$(remote "echo KP-BEGIN; cat $BASE_Q/Caddyfile; echo; echo KP-END")" || die "cannot read Caddyfile"
  cf="$(printf '%s\n' "$cf" | awk '/^KP-END$/ { on = 0 } on { print } /^KP-BEGIN$/ { on = 1 }')"
  HOSTS=()
  while IFS= read -r h; do HOSTS+=("$h"); done < <(hosts_from_caddyfile <<<"$cf")
  [ "${#HOSTS[@]}" -gt 0 ] || die "no site addresses found in Caddyfile"
}

import_state() { # prints PRESENT or MISSING
  local ans
  ans="$(kp_answer "$(remote "if grep -qxF '$IMPORT_LINE' $BASE_Q/Caddyfile; then echo 'KP: PRESENT'; else echo 'KP: MISSING'; fi")")" \
    || die "no valid answer for the import line check"
  case "$ans" in PRESENT|MISSING) printf '%s' "$ans" ;; *) die "unexpected answer for the import line check" ;; esac
}

remote_block_sha() { # prints the sha256 of sites/kube-puls.caddy or NONE
  local ans
  ans="$(kp_answer "$(remote "f=$BASE_Q/sites/kube-puls.caddy; if [ -f \"\$f\" ]; then echo \"KP: \$(sha256sum \"\$f\" | cut -d' ' -f1)\"; else echo 'KP: NONE'; fi")")" \
    || die "no valid answer for the block file check"
  is_sha "$ans" || [ "$ans" = NONE ] || die "unexpected answer for the block file check"
  printf '%s' "$ans"
}

# ---------------------------------------------------------------- rollback
rollback() {
  trap '' INT TERM HUP
  set +e
  STATE=rolledback
  local bad=0 out ans
  step R "ROLLBACK"
  if [ "$APPEND_MAYBE" = 1 ]; then
    # Undo only our append: the file must be exactly the backed-up bytes
    # followed by our line (with or without the leading newline we add).
    out="$(remote "cd $BASE_Q || exit 1
      cur=\$(sha256sum Caddyfile | cut -d' ' -f1)
      if [ \"\$cur\" = '$SHA_BEFORE' ]; then echo 'KP: UNCHANGED'; exit 0; fi
      pre=\$(head -c '$SIZE_BEFORE' Caddyfile | sha256sum | cut -d' ' -f1)
      suf=\$(tail -c '+$((SIZE_BEFORE + 1))' Caddyfile | sha256sum | cut -d' ' -f1)
      a=\$(printf '%s\n' '$IMPORT_LINE' | sha256sum | cut -d' ' -f1)
      b=\$(printf '\n%s\n' '$IMPORT_LINE' | sha256sum | cut -d' ' -f1)
      if [ \"\$pre\" = '$SHA_BEFORE' ] && { [ \"\$suf\" = \"\$a\" ] || [ \"\$suf\" = \"\$b\" ]; }; then
        truncate -s '$SIZE_BEFORE' Caddyfile || exit 1
        echo \"KP: TRUNCATED \$(sha256sum Caddyfile | cut -d' ' -f1)\"
      else
        echo 'KP: FOREIGN'
      fi")"
    ans="$(kp_answer "$out")"
    case "$ans" in
      UNCHANGED) say "Caddyfile: unchanged (no append happened), left as it is" ;;
      "TRUNCATED $SHA_BEFORE") say "Caddyfile: our append removed, sha256 matches the backup again" ;;
      FOREIGN)
        warn "Caddyfile was changed by someone else after our append. NOT touching it."
        warn "Remove the line '$IMPORT_LINE' by hand if needed (see site/README.md)."
        bad=1 ;;
      *)
        warn "undoing the append FAILED or gave no valid answer. Check the Caddyfile by hand;"
        warn "backup: sites/Caddyfile.vor-kube-puls-$STAMP (sha256 $SHA_BEFORE)"
        bad=1 ;;
    esac
  else
    say "Caddyfile: not changed by this run, left as it is"
  fi
  if [ "$WROTE_BLOCK" = 1 ]; then
    if [ "$PREV_BLOCK" = 1 ]; then
      if remote "cd $BASE_Q/sites && cp -p kube-puls.caddy.vor-$STAMP .kube-puls.caddy.tmp && mv -f .kube-puls.caddy.tmp kube-puls.caddy"; then
        say "sites/kube-puls.caddy: previous version restored"
      else
        warn "restoring previous sites/kube-puls.caddy FAILED"; bad=1
      fi
    else
      if remote "rm -f $BASE_Q/sites/kube-puls.caddy $BASE_Q/sites/.kube-puls.caddy.tmp"; then
        say "sites/kube-puls.caddy: removed"
      else
        warn "removing sites/kube-puls.caddy FAILED"; bad=1
      fi
    fi
  else
    say "sites/kube-puls.caddy: not written by this run, left as it is"
  fi
  if [ "$RELOAD_ATTEMPTED" = 1 ]; then
    if remote "$KP_CADDY reload --config $CADDY_CONFIG --adapter caddyfile"; then
      say "caddy reloaded with the restored config"
    else
      warn "caddy reload after rollback FAILED"; bad=1
    fi
  else
    say "no reload was attempted; Caddy still runs the old config"
  fi
  say "kube-puls/ files left in place (new pages next to all previous ones)"
  return "$bad"
}

on_exit() {
  local rc=$?
  trap '' INT TERM HUP
  if [ "$rc" -ne 0 ] && [ "$STATE" = changing ]; then
    if rollback; then
      warn "rolled back. Exit $rc."
    else
      warn "ROLLBACK INCOMPLETE - manual action needed (site/README.md)."
      rc=4
    fi
  fi
  close_master
  exit "$rc"
}
trap on_exit EXIT
trap 'warn "interrupted"; exit 130' INT TERM HUP

# ---------------------------------------------------------------- modes
do_dry_run() {
  say "DRY-RUN: nothing will be changed. Use --apply to deploy."
  preflight dry-run
  step 2 "host list (read-only)"
  read_hosts
  host_codes "${HOSTS[@]}"
  step 3 "Caddyfile"
  if [ "$(import_state)" = PRESENT ]; then
    say "import line already present: nothing to append"
  else
    say "would append: $IMPORT_LINE"
  fi
  step 4 "block file"
  local rsha
  rsha="$(remote_block_sha)"
  if [ "$rsha" = NONE ]; then say "would create sites/kube-puls.caddy"
  elif [ "$rsha" = "$(sha_local "$BLOCK")" ]; then say "sites/kube-puls.caddy unchanged"
  else say "would update sites/kube-puls.caddy"; fi
  step 5 "site files (rsync --dry-run)"
  guard_dest
  "${RSYNC[@]}" --dry-run --delete "${RSYNC_OPTS[@]}" "$SRC" "$KP_RSYNC_DEST"
  say ""
  say "DRY-RUN done: nothing changed."
}

do_check() {
  local okay=0 rsha items code
  preflight check
  step 2 "live state"
  if [ "$(import_state)" = PRESENT ]; then say "import line: present"
  else say "import line: MISSING"; okay=1; fi
  rsha="$(remote_block_sha)"
  if [ "$rsha" = NONE ]; then say "block file: MISSING"; okay=1
  elif [ "$rsha" = "$(sha_local "$BLOCK")" ]; then say "block file: matches repo"
  else say "block file: DIFFERS from repo"; okay=1; fi
  guard_dest
  if ! items="$("${RSYNC[@]}" --dry-run --delete "${RSYNC_OPTS[@]}" "$SRC" "$KP_RSYNC_DEST" 2>&1)"; then
    say "site files: UNKNOWN (rsync --dry-run failed)"; printf '%s\n' "$items" | sed 's/^/    /'; okay=1
  elif items="$(grep -v '^\.d' <<<"$items" || true)"; [ -z "$items" ]; then say "site files: in sync"
  else say "site files: differ"; printf '%s\n' "$items" | sed 's/^/    /'; okay=1; fi
  code="$(host_codes "$SITE_HOST" | awk '{print $2}')"
  say "https://$SITE_HOST/: HTTP $code (302 expected: no language goes to /en/)"
  [ "$code" = 302 ] || okay=1
  log_watch
  return "$okay"
}

# The privacy page promises no access logs. Warn (does not change the exit
# code) about any `log` directive in the Caddyfile or sites/*.caddy.
log_watch() {
  local out hits line
  out="$(remote "cd $BASE_Q || exit 1
    grep -nE '^[[:space:]]*log([[:space:]{]|\$)' Caddyfile sites/*.caddy /dev/null 2>/dev/null | sed 's/^/KP: LOG /'
    echo 'KP: LOGSCAN DONE'" || true)"
  if ! grep -qx 'KP: LOGSCAN DONE' <<<"$out"; then
    warn "WARN log directives: UNKNOWN (scan gave no valid answer)"; return 0
  fi
  hits="$(grep '^KP: LOG ' <<<"$out" | sed 's/^KP: LOG //' | tr -cd '[:print:]\t\n' || true)"
  if [ -z "$hits" ]; then say "log directives: none (privacy page promise holds)"; return 0; fi
  warn "WARN log directives found; the privacy page promises no access logs:"
  while IFS= read -r line; do warn "WARN   $line"; done <<<"$hits"
}

smoke_once() {
  local p code hdr csp n fails=0
  for p in "${SMOKE_PATHS[@]}"; do
    code="$(kp_answer "$(remote "c=\$($KP_CURL -sS -o /dev/null -w '%{http_code}' --max-time 10 'https://$SITE_HOST$p' 2>/dev/null) || true; echo \"KP: \${c:-000}\"" || true)" || true)"
    [[ "$code" =~ ^[0-9]{3}$ ]] || code=000
    say "    $p -> $code"
    [ "$code" = 200 ] || fails=1
  done
  code="$(host_codes "$SITE_HOST" | awk '{print $2}')"
  say "    / -> $code (302 expected: no language goes to /en/)"
  [ "$code" = 302 ] || fails=1
  # Also tells the new block from the previous one, which answered 200 here.
  code="$(kp_answer "$(remote "c=\$($KP_CURL -sS -o /dev/null -w '%{http_code}' --max-time 10 'https://$SITE_HOST/?lang=de' 2>/dev/null) || true; echo \"KP: \${c:-000}\"" || true)" || true)"
  say "    /?lang=de -> ${code:-000} (301 expected: moved to /de/)"
  [ "$code" = 301 ] || fails=1
  hdr="$(remote "$KP_CURL -sS -o /dev/null -D - --max-time 10 'https://$SITE_HOST$START_DE' 2>/dev/null" || true)"
  csp="$(printf '%s\n' "$hdr" | tr -d '\r' | grep -i '^content-security-policy:' || true)"
  n="$(if [ -n "$csp" ]; then printf '%s\n' "$csp" | wc -l | tr -d ' '; else echo 0; fi)"
  csp="${csp#*:}"; csp="${csp#"${csp%%[![:space:]]*}"}"; csp="${csp%"${csp##*[![:space:]]}"}"
  if [ "$n" = 0 ]; then say "    Content-Security-Policy header: MISSING"; fails=1
  elif [ "$n" != 1 ]; then say "    Content-Security-Policy header: DIFFERS (sent $n times)"; fails=1
  elif [ "$csp" != "$CSP_EXPECTED" ]; then
    say "    Content-Security-Policy header: DIFFERS from site/caddy/kube-puls.caddy"
    say "      got:      $(printf '%s' "$csp" | tr -cd '[:print:]')"
    say "      expected: $CSP_EXPECTED"
    fails=1
  else say "    Content-Security-Policy header: matches site/caddy/kube-puls.caddy"; fi
  return "$fails"
}

do_apply() {
  local yes="$1" out ans before delay=2 waited=0 sha_new prev
  preflight apply

  step 2 "host list before"
  read_hosts
  before="$(host_codes "${HOSTS[@]}")"
  say "$before"
  if grep -q ' 000$' <<<"$before"; then
    warn "some hosts are already unreachable (000) from the server; the before/after"
    warn "comparison is weak for them (e.g. the server cannot reach its own public names)."
  fi

  step 3 "confirmation"
  if [ "$yes" != 1 ]; then
    read -r -p "Deploy to $KP_RUN:$KP_BASE now? Type 'yes': " ans || die "no answer (use --yes for non-interactive runs)"
    [ "$ans" = yes ] || die "not confirmed"
  else
    say "--yes given"
  fi

  STAMP="$(date +%Y%m%d-%H%M%S)-$$-$RANDOM"
  STATE=changing
  step 4 "backup Caddyfile -> sites/Caddyfile.vor-kube-puls-$STAMP"
  out="$(remote "set -e
    cd $BASE_Q
    mkdir -p sites
    b=sites/Caddyfile.vor-kube-puls-$STAMP
    if [ -e \"\$b\" ]; then echo 'backup exists' >&2; exit 1; fi
    cp -p Caddyfile \"\$b\"
    s1=\$(sha256sum Caddyfile | cut -d' ' -f1)
    s2=\$(sha256sum \"\$b\" | cut -d' ' -f1)
    if [ \"\$s1\" != \"\$s2\" ]; then echo 'backup differs' >&2; exit 1; fi
    n=\$(wc -c < \"\$b\" | tr -d ' ')
    prev=0
    if [ -f sites/kube-puls.caddy ]; then cp -p sites/kube-puls.caddy sites/kube-puls.caddy.vor-$STAMP; prev=1; fi
    echo \"KP: \$s1 \$n \$prev\"")" || die "backup failed"
  ans="$(kp_answer "$out")" || die "backup step gave no valid answer"
  read -r SHA_BEFORE SIZE_BEFORE prev <<<"$ans"
  is_sha "$SHA_BEFORE" && is_num "$SIZE_BEFORE" && [[ "$prev" =~ ^[01]$ ]] \
    || die "backup step gave a malformed answer"
  PREV_BLOCK="$prev"
  say "sha256 $SHA_BEFORE, $SIZE_BEFORE bytes"
  if [ "$PREV_BLOCK" = 1 ]; then say "previous block saved as sites/kube-puls.caddy.vor-$STAMP"; fi

  step 5 "rsync site/public/ -> $KP_RSYNC_DEST"
  guard_dest
  "${RSYNC[@]}" "${RSYNC_OPTS[@]}" "$SRC" "$KP_RSYNC_DEST" || die "rsync failed"

  step 6 "write sites/kube-puls.caddy"
  WROTE_BLOCK=1
  remote_stdin "cat > $BASE_Q/sites/.kube-puls.caddy.tmp && mv -f $BASE_Q/sites/.kube-puls.caddy.tmp $BASE_Q/sites/kube-puls.caddy" <"$BLOCK" \
    || die "writing the block file failed"

  step 7 "re-check sha256, append import line if missing"
  APPEND_MAYBE=1 # from here the rollback checks the real file, whatever the answer says
  out="$(remote "set -e
    cd $BASE_Q
    cur=\$(sha256sum Caddyfile | cut -d' ' -f1)
    if [ \"\$cur\" != '$SHA_BEFORE' ]; then echo 'KP: CHANGED'; exit 0; fi
    if grep -qxF '$IMPORT_LINE' Caddyfile; then echo 'KP: PRESENT'; exit 0; fi
    {
      if [ -s Caddyfile ] && [ -n \"\$(tail -c 1 Caddyfile)\" ]; then printf '\n'; fi
      printf '%s\n' '$IMPORT_LINE'
    } >> Caddyfile
    echo \"KP: APPENDED \$(sha256sum Caddyfile | cut -d' ' -f1)\"")" || die "append step failed"
  ans="$(kp_answer "$out")" || die "append step gave no valid answer"
  case "$ans" in
    CHANGED) APPEND_MAYBE=0; die "Caddyfile changed since the backup (another session?). Nothing appended." ;;
    PRESENT) APPEND_MAYBE=0; say "import line already present: nothing appended" ;;
    "APPENDED "*)
      sha_new="${ans#APPENDED }"
      is_sha "$sha_new" || die "append step gave a malformed answer"
      say "appended: $IMPORT_LINE" ;;
    *) die "unexpected answer from append step" ;;
  esac

  step 8 "caddy validate"
  remote "$KP_CADDY validate --config $CADDY_CONFIG --adapter caddyfile" || die "caddy validate failed"

  step 9 "caddy reload"
  RELOAD_ATTEMPTED=1 # a failed or timed-out reload is ambiguous: rollback reloads too
  remote "$KP_CADDY reload --config $CADDY_CONFIG --adapter caddyfile" || die "caddy reload failed"

  step 10 "host list after"
  hosts_unchanged "$before" || die "other sites answer differently after the reload"
  say "other sites unchanged: ok"

  step 11 "smoke test https://$SITE_HOST (up to ${KP_SMOKE_WAIT}s)"
  until smoke_once; do
    if [ "$waited" -ge "$KP_SMOKE_WAIT" ]; then
      warn "SMOKE TEST FAILED for https://$SITE_HOST after ${waited}s."
      say "re-checking the other sites ..."
      hosts_unchanged "$before" || die "other sites answer differently"
      STATE=kept
      warn "Other sites are fine. Config KEPT (no rollback). Decide by hand: site/README.md."
      exit 3
    fi
    say "  retry in ${delay}s"
    sleep "$delay"
    waited=$((waited + delay))
    delay=$((delay * 2 > 15 ? 15 : delay * 2))
  done
  STATE=finished

  step 12 "remove old pages from kube-puls/"
  guard_dest
  "${RSYNC[@]}" --delete "${RSYNC_OPTS[@]}" "$SRC" "$KP_RSYNC_DEST" \
    || warn "removing old pages FAILED; the new site is live. Run --apply again to clean up."
  say ""
  say "DONE: https://$SITE_HOST/ is live. Backup: $KP_BASE/sites/Caddyfile.vor-kube-puls-$STAMP"
}

main() {
  local mode=dry-run yes=0 a
  for a in "$@"; do
    case "$a" in
      --dry-run) mode=dry-run ;;
      --check) mode=check ;;
      --apply) mode=apply ;;
      --yes) yes=1 ;;
      -h|--help) sed -n '2,10p' "${BASH_SOURCE[0]}" | sed 's/^# \{0,1\}//'; echo "Target: site/deploy.env (see site/deploy.env.example)."; exit 0 ;;
      *) die "unknown argument: $a" ;;
    esac
  done
  load_config
  case "$mode" in
    dry-run) do_dry_run ;;
    check) do_check ;;
    apply) do_apply "$yes" ;;
  esac
}

main "$@"
