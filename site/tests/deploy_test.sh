#!/usr/bin/env bash
# Tests for site/deploy.sh, fully local: a temp dir plays the server's
# caddy-conf checkout, KP_RUN="bash -c" replaces ssh, and stubs replace
# caddy and curl. A fake `ssh` on PATH fails the run if anything tries it.
# shellcheck disable=SC2329 # the cases are called by name from the list at the end
set -uo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
site="$(cd "$here/.." && pwd)"
deploy="$site/deploy.sh"
stubs="$here/stubs"
fail=0
IMPORT='import sites/*.caddy'
# The CSP the site must send; deliberately a literal here, not parsed from the block.
CSP_LITERAL="default-src 'self'; img-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"

ok()  { echo "ok   $1"; }
bad() { echo "FAIL $1: $2"; fail=1; [ -f "${out:-/nonexistent}" ] && sed 's/^/     | /' "$out"; }

# Fake server tree. $1 = "nonl" writes the Caddyfile without a final newline.
setup() {
  tmp="$(mktemp -d "${TMPDIR:-/tmp}/kp-deploy-test.XXXXXX")"
  base="$tmp/base"; out="$tmp/out"
  mkdir -p "$base/other-a" "$base/other-b" "$tmp/stub" "$tmp/bin"
  echo "neighbour" >"$base/other-a/x"
  echo "doc" >"$base/other-b/index.html"
  cat >"$base/Caddyfile" <<'CF'
{
	email admin@example.org
}

(sicherheitskopfzeilen) {
	header -Server
}

a.example {
	import sicherheitskopfzeilen
	root * /etc/caddy/other-a
	file_server
}

www.b.example, b.example {
	respond "b"
}

http://c.example {
	respond "c"
}

*.wild.example {
	respond "w"
}
CF
  if [ "${1:-}" = nonl ]; then
    printf '%s' "$(cat "$base/Caddyfile")" >"$base/Caddyfile.tmp"
    mv "$base/Caddyfile.tmp" "$base/Caddyfile"
  fi
  cp "$base/Caddyfile" "$tmp/Caddyfile.orig"
  printf '#!/bin/sh\necho "ssh called: $*" >>"%s/ssh-called"\nexit 99\n' "$tmp" >"$tmp/bin/ssh"
  chmod +x "$tmp/bin/ssh"
}

teardown() { rm -rf "$tmp"; }

# run_deploy ARGS... -> sets rc, output in $out
# RUN_CMD overrides KP_RUN (default "bash -c"); RUN_CMD=UNSET leaves KP_RUN
# unset so the ssh default path runs, with KP_SSH pointing at a fake ssh.
run_deploy() {
  local -a envs=(
    PATH="$tmp/bin:$PATH"
    KP_ENV_FILE="${ENV_FILE:-$tmp/no-deploy.env}"
    KP_REMOTE=test-host-must-not-be-used
    KP_SSH="${FAKE_SSH:-$tmp/bin/ssh}"
    KP_REPROBE_DELAY=0
    KP_BASE="$base"
    KP_RSYNC_DEST="${RSYNC_DEST:-$base/kube-puls/}"
    KP_CADDY="$stubs/caddy"
    KP_CURL="$stubs/curl"
    KP_SMOKE_WAIT=0
    STUB_DIR="$tmp/stub"
    STUB_CSP="${STUB_CSP-$CSP_LITERAL}"
  )
  if [ "${RUN_CMD:-}" = UNSET ]; then
    env -u KP_RUN "${envs[@]}" bash "$deploy" "$@" </dev/null >"$out" 2>&1
  else
    env KP_RUN="${RUN_CMD:-bash -c}" "${envs[@]}" bash "$deploy" "$@" </dev/null >"$out" 2>&1
  fi
  rc=$?
}

# make_wrap NAME BODY: a KP_RUN replacement; BODY sees the remote script in
# $script and may act on it; afterwards the script runs via bash -c.
make_wrap() {
  # shellcheck disable=SC2016 # literal text for the generated wrapper
  { printf '#!/usr/bin/env bash\nscript="$1"\n'; printf '%s\n' "$2"; printf 'exec bash -c "$script"\n'; } >"$tmp/bin/$1"
  chmod +x "$tmp/bin/$1"
}

reloads() { if [ -f "$tmp/stub/reloaded" ]; then wc -l <"$tmp/stub/reloaded" | tr -d ' '; else echo 0; fi; }
no_ssh()  { [ ! -e "$tmp/ssh-called" ]; }
tree_sum() { (cd "$base" && find . -type f -print0 | sort -z | xargs -0 shasum -a 256); }

# (a) first run appends exactly the import line, old bytes unchanged
t_a() {
  local name="a first run appends only the import line"
  setup nonl
  run_deploy --apply --yes
  local n; n=$(wc -c <"$tmp/Caddyfile.orig")
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc"
  elif ! head -c "$n" "$base/Caddyfile" | cmp -s - "$tmp/Caddyfile.orig"; then bad "$name" "old bytes changed"
  elif [ "$(tail -c +"$((n + 1))" "$base/Caddyfile")" != "$(printf '\n%s' "$IMPORT")" ]; then
    bad "$name" "appended part is not newline + import line"
  elif [ "$(tail -c 1 "$base/Caddyfile" | od -An -c | tr -d ' ')" != '\n' ]; then bad "$name" "no final newline"
  elif ! cmp -s "$base/sites/kube-puls.caddy" "$site/caddy/kube-puls.caddy"; then bad "$name" "block file differs"
  elif ! cmp -s "$base/kube-puls/de/index.html" "$site/public/de/index.html"; then bad "$name" "site files missing"
  elif [ "$(reloads)" -ne 1 ]; then bad "$name" "expected 1 reload, got $(reloads)"
  elif ! grep -qx 'https://b.example/' "$tmp/stub/curl.log" || ! grep -qx 'https://www.b.example/' "$tmp/stub/curl.log" \
       || ! grep -qx 'https://c.example/' "$tmp/stub/curl.log" || ! grep -qx 'https://a.example/' "$tmp/stub/curl.log"; then
    bad "$name" "host list incomplete"
  elif grep -q 'wild' "$tmp/stub/curl.log"; then bad "$name" "wildcard host was checked"
  elif [ "$(find "$base/sites" -name 'Caddyfile.vor-kube-puls-*' | wc -l | tr -d ' ')" -ne 1 ]; then bad "$name" "no backup"
  elif ! cmp -s "$(find "$base/sites" -name 'Caddyfile.vor-kube-puls-*')" "$tmp/Caddyfile.orig"; then bad "$name" "backup differs"
  elif [ "$(cat "$base/other-a/x")" != neighbour ]; then bad "$name" "neighbour changed"
  elif ! no_ssh; then bad "$name" "ssh was called"
  else ok "$name"; fi
  teardown
}

# (b) second run appends nothing
t_b() {
  local name="b second run appends nothing"
  setup
  run_deploy --apply --yes
  cp "$base/Caddyfile" "$tmp/after1"
  sleep 1 # distinct backup timestamp
  run_deploy --apply --yes
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc"
  elif ! cmp -s "$base/Caddyfile" "$tmp/after1"; then bad "$name" "Caddyfile changed on second run"
  elif [ "$(grep -cxF "$IMPORT" "$base/Caddyfile")" -ne 1 ]; then bad "$name" "import line count != 1"
  else ok "$name"; fi
  teardown
}

# (c) failing validate: Caddyfile restored byte for byte, block removed, no reload
t_c() {
  local name="c failing validate rolls back without reload"
  setup
  STUB_VALIDATE=fail-after-preflight run_deploy --apply --yes
  local n=0
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif ! cmp -s "$base/Caddyfile" "$tmp/Caddyfile.orig"; then bad "$name" "Caddyfile not restored"
  elif [ -e "$base/sites/kube-puls.caddy" ]; then bad "$name" "block file still present"
  elif [ "$(reloads)" -ne "$n" ]; then bad "$name" "reload happened"
  elif [ "$(cat "$base/other-a/x")" != neighbour ]; then bad "$name" "neighbour changed"
  else ok "$name"; fi
  teardown
}
# (preflight validates the untouched config first, so the stub fails only from
# the second validate on; t_c2 covers a config that is already broken.)

# (c2) a config that already fails validate before we start: abort, nothing changed
t_c2() {
  local name="c2 preflight validate failure changes nothing"
  setup
  local before; before="$(tree_sum)"
  STUB_VALIDATE=fail run_deploy --apply --yes
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif [ "$(tree_sum)" != "$before" ]; then bad "$name" "tree changed"
  elif [ "$(reloads)" -ne 0 ]; then bad "$name" "reload happened"
  else ok "$name"; fi
  teardown
}

# (d) Caddyfile changes between backup and append: abort, their change kept, ours not written
t_d() {
  local name="d concurrent Caddyfile change aborts"
  setup
  cat >"$tmp/bin/rsync-wrap" <<EOF
#!/usr/bin/env bash
echo '# other session' >>"$base/Caddyfile"
exec rsync "\$@"
EOF
  chmod +x "$tmp/bin/rsync-wrap"
  cp "$tmp/Caddyfile.orig" "$tmp/expected"; echo '# other session' >>"$tmp/expected"
  KP_RSYNC="$tmp/bin/rsync-wrap" run_deploy --apply --yes
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif ! cmp -s "$base/Caddyfile" "$tmp/expected"; then bad "$name" "Caddyfile is not exactly theirs"
  elif grep -qxF "$IMPORT" "$base/Caddyfile"; then bad "$name" "import line written"
  elif [ -e "$base/sites/kube-puls.caddy" ]; then bad "$name" "block file left behind"
  elif [ "$(reloads)" -ne 0 ]; then bad "$name" "reload happened"
  elif ! grep -qi 'changed' "$out"; then bad "$name" "no clear message"
  else ok "$name"; fi
  teardown
}

# (d2) pages that only the previous version has: kept until the new site is proven, so that a
# rollback (or the time before the reload) never leaves the old block without its files
t_d2() {
  local name="d2 rollback keeps the previous pages, success removes them"
  setup
  mkdir -p "$base/kube-puls"; echo old >"$base/kube-puls/index.html"
  STUB_RELOAD=fail run_deploy --apply --yes
  if [ "$rc" -eq 0 ]; then bad "$name" "failed reload: exit 0"
  elif [ ! -f "$base/kube-puls/index.html" ]; then bad "$name" "old page gone after the rollback"
  else
    run_deploy --apply --yes
    if [ "$rc" -ne 0 ]; then bad "$name" "second run: exit $rc"
    elif [ -e "$base/kube-puls/index.html" ]; then bad "$name" "old page not removed after success"
    else ok "$name"; fi
  fi
  teardown
}

# (d3) the site is live before old pages are removed: a failure there only warns
t_d3() {
  local name="d3 failed cleanup warns, no rollback"
  setup
  cat >"$tmp/bin/rsync-wrap" <<EOF
#!/usr/bin/env bash
case " \$* " in *" --delete "*) exit 23 ;; esac
exec rsync "\$@"
EOF
  chmod +x "$tmp/bin/rsync-wrap"
  KP_RSYNC="$tmp/bin/rsync-wrap" run_deploy --apply --yes
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc"
  elif [ ! -e "$base/sites/kube-puls.caddy" ]; then bad "$name" "rolled back"
  elif ! grep -qi 'old pages' "$out"; then bad "$name" "no warning"
  else ok "$name"; fi
  teardown
}

# (h6) the former German address must redirect: 200 there means the old block is still active
t_h6() {
  local name="h6 old block still active is reported"
  setup
  STUB_OLD_BLOCK=1 run_deploy --apply --yes
  if [ "$rc" -ne 3 ]; then bad "$name" "exit $rc, want 3"; else ok "$name"; fi
  teardown
}

# (e) --dry-run and the default mode write nothing
t_e() {
  local name="e dry-run writes nothing"
  setup
  local before; before="$(tree_sum)"
  run_deploy --dry-run
  local rc1=$rc
  run_deploy
  if [ "$rc1" -ne 0 ] || [ "$rc" -ne 0 ]; then bad "$name" "exit $rc1/$rc"
  elif [ "$(tree_sum)" != "$before" ]; then bad "$name" "tree changed"
  elif [ -e "$base/kube-puls" ] || [ -e "$base/sites" ]; then bad "$name" "dirs created"
  elif [ "$(reloads)" -ne 0 ]; then bad "$name" "reload happened"
  elif ! grep -qi 'dry-run' "$out"; then bad "$name" "default mode is not dry-run"
  else ok "$name"; fi
  teardown
}

# (f) rsync --delete only inside kube-puls/
t_f() {
  local name="f rsync --delete stays inside kube-puls/"
  setup
  mkdir -p "$base/kube-puls"; echo stale >"$base/kube-puls/stale.html"
  run_deploy --apply --yes
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc"
  elif [ -e "$base/kube-puls/stale.html" ]; then bad "$name" "stale file not deleted inside kube-puls/"
  elif [ "$(cat "$base/other-a/x" 2>/dev/null)" != neighbour ]; then bad "$name" "other-a/x lost"
  elif [ ! -f "$base/other-b/index.html" ]; then bad "$name" "other-b lost"
  else ok "$name"; fi
  teardown
}

# (f2) destination guard: a dest not ending in /kube-puls/ is refused before any change
t_f2() {
  local name="f2 rsync destination guard"
  setup
  local before; before="$(tree_sum)"
  RSYNC_DEST="$base/" run_deploy --apply --yes
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif [ "$(tree_sum)" != "$before" ]; then bad "$name" "tree changed"
  elif [ ! -f "$base/other-a/x" ]; then bad "$name" "neighbour deleted"
  else ok "$name"; fi
  teardown
}

# (g) another site breaks after reload: full rollback with reload
t_g() {
  local name="g other site breaks after reload -> rollback"
  setup
  STUB_BREAK_AFTER_RELOAD=b.example run_deploy --apply --yes
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif ! cmp -s "$base/Caddyfile" "$tmp/Caddyfile.orig"; then bad "$name" "Caddyfile not restored"
  elif [ -e "$base/sites/kube-puls.caddy" ]; then bad "$name" "block file still present"
  elif [ "$(reloads)" -ne 2 ]; then bad "$name" "expected 2 reloads, got $(reloads)"
  else ok "$name"; fi
  teardown
}

# (h) new site fails smoke test, others fine: report, no teardown
t_h() {
  local name="h new site smoke failure keeps config, exits non-zero"
  setup
  STUB_NEW_SITE_CODE=404 run_deploy --apply --yes
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif ! grep -qxF "$IMPORT" "$base/Caddyfile"; then bad "$name" "import line removed"
  elif [ ! -e "$base/sites/kube-puls.caddy" ]; then bad "$name" "block removed"
  elif [ "$(reloads)" -ne 1 ]; then bad "$name" "expected 1 reload, got $(reloads)"
  elif ! grep -qi 'smoke' "$out"; then bad "$name" "no clear smoke message"
  else ok "$name"; fi
  teardown
}

# (h5) bare "/" must redirect: the old behaviour (200 for clients without a language) is an error
t_h5() {
  local name="h5 start page without redirect is reported"
  setup
  STUB_NEW_SITE_CODE=200 run_deploy --apply --yes
  if [ "$rc" -ne 3 ]; then bad "$name" "apply: exit $rc, want 3"
  elif [ ! -e "$base/sites/kube-puls.caddy" ]; then bad "$name" "block removed"
  elif [ "$(reloads)" -ne 1 ]; then bad "$name" "expected 1 reload, got $(reloads)"
  else
    STUB_NEW_SITE_CODE=200 run_deploy --check
    if [ "$rc" -eq 0 ]; then bad "$name" "check: exit 0"; else ok "$name"; fi
  fi
  teardown
}

# (h2) missing CSP header counts as smoke failure
t_h2() {
  local name="h2 missing CSP header is reported"
  setup
  STUB_NO_CSP=1 run_deploy --apply --yes
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif ! grep -qi 'content-security-policy' "$out"; then bad "$name" "CSP not mentioned"
  else ok "$name"; fi
  teardown
}

# (i) --check changes nothing and reports state
t_i() {
  local name="i --check reports and changes nothing"
  setup
  run_deploy --apply --yes
  local before; before="$(tree_sum)"
  local r0; r0=$(reloads)
  run_deploy --check
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc on synced state"
  elif [ "$(tree_sum)" != "$before" ] || [ "$(reloads)" -ne "$r0" ]; then bad "$name" "check changed something"
  elif ! grep -q 'import line: present' "$out" || ! grep -q 'block file: matches' "$out" \
       || ! grep -q 'site files: in sync' "$out" || ! grep -q 'HTTP 302' "$out"; then bad "$name" "report incomplete"
  else
    echo drift >"$base/kube-puls/extra.html"
    run_deploy --check
    if [ "$rc" -eq 0 ] || ! grep -q 'site files: differ' "$out"; then bad "$name" "drift not reported"
    else ok "$name"; fi
  fi
  teardown
}

# (j) without --yes and without a terminal the prompt aborts before any change
t_j() {
  local name="j no --yes on non-tty aborts before changes"
  setup
  local before; before="$(tree_sum)"
  run_deploy --apply
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif [ "$(tree_sum)" != "$before" ]; then bad "$name" "tree changed"
  else ok "$name"; fi
  teardown
}


# ---------------------------------------------------------------- fix round 1

# (k) finding 1: a failing backup step must not delete the block of an earlier deploy
t_k() {
  local name="k failed backup keeps the earlier block"
  setup
  run_deploy --apply --yes
  cp "$base/Caddyfile" "$tmp/after1"
  # shellcheck disable=SC2016 # expands inside the wrapper
  make_wrap failbackup 'case "$script" in *"cp -p Caddyfile"*) echo "simulated ssh drop" >&2; exit 255 ;; esac'
  RUN_CMD="$tmp/bin/failbackup" run_deploy --apply --yes
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif ! cmp -s "$base/sites/kube-puls.caddy" "$site/caddy/kube-puls.caddy"; then bad "$name" "earlier block deleted or changed"
  elif ! cmp -s "$base/Caddyfile" "$tmp/after1"; then bad "$name" "Caddyfile changed"
  elif [ "$(reloads)" -ne 1 ]; then bad "$name" "unexpected reload"
  else ok "$name"; fi
  teardown
}

# (k2) finding 1: two runs in the same second get distinct backups
t_k2() {
  local name="k2 backup names do not collide within one second"
  setup
  printf '#!/bin/sh\necho 20261208-120000\n' >"$tmp/bin/date"; chmod +x "$tmp/bin/date"
  run_deploy --apply --yes
  local rc1=$rc
  run_deploy --apply --yes
  if [ "$rc1" -ne 0 ] || [ "$rc" -ne 0 ]; then bad "$name" "exit $rc1/$rc"
  elif [ "$(find "$base/sites" -name 'Caddyfile.vor-kube-puls-*' | wc -l | tr -d ' ')" -ne 2 ]; then bad "$name" "expected 2 backups"
  else ok "$name"; fi
  teardown
}

# (l) finding 2: a login banner plus a concurrent edit must not lead to an append
t_l() {
  local name="l banner + concurrent edit: no append, honest message"
  setup
  make_wrap banner 'echo "Welcome to the test host (banner)"'
  printf '#!/usr/bin/env bash\necho "# other session" >>"%s/Caddyfile"\nexec rsync "$@"\n' "$base" >"$tmp/bin/rsync-wrap"
  chmod +x "$tmp/bin/rsync-wrap"
  cp "$tmp/Caddyfile.orig" "$tmp/expected"; echo '# other session' >>"$tmp/expected"
  RUN_CMD="$tmp/bin/banner" KP_RSYNC="$tmp/bin/rsync-wrap" run_deploy --apply --yes
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif ! cmp -s "$base/Caddyfile" "$tmp/expected"; then bad "$name" "Caddyfile is not exactly theirs"
  elif [ "$(reloads)" -ne 0 ]; then bad "$name" "reload happened"
  elif ! grep -q 'Caddyfile changed since the backup' "$out"; then bad "$name" "no honest message"
  else ok "$name"; fi
  teardown
}

# (l2) finding 2: a banner alone does not disturb a normal deploy
t_l2() {
  local name="l2 banner alone: deploy works"
  setup
  make_wrap banner 'echo "Welcome to the test host (banner)"'
  RUN_CMD="$tmp/bin/banner" run_deploy --apply --yes
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc"
  elif [ "$(grep -cxF "$IMPORT" "$base/Caddyfile")" -ne 1 ]; then bad "$name" "import line count != 1"
  else ok "$name"; fi
  teardown
}

# (m) finding 3: default KP_RUN uses one ControlMaster connection, opened once, closed at the end
t_m() {
  local name="m default path uses one ssh master connection"
  setup
  cat >"$tmp/bin/fakessh" <<FAKE
#!/usr/bin/env bash
printf '%s\\n' "\$*" | tr '\\n' ' ' >>"$tmp/fakessh.log"; echo >>"$tmp/fakessh.log"
ctl=""; master=0
while [ \$# -gt 0 ]; do
  case "\$1" in
    -o) shift 2 ;;
    -O) ctl="\$2"; shift 2 ;;
    -N|-fN|-f) master=1; shift ;;
    -*) shift ;;
    *) shift; break ;;
  esac
done
case "\$ctl" in check) exit 1 ;; exit) exit 0 ;; esac
[ "\$master" = 1 ] && exit 0
exec bash -c "\$*"
FAKE
  chmod +x "$tmp/bin/fakessh"
  RUN_CMD=UNSET FAKE_SSH="$tmp/bin/fakessh" run_deploy --dry-run
  local log="$tmp/fakessh.log"
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc"
  elif [ ! -f "$log" ]; then bad "$name" "fake ssh never used"
  elif [ -n "$(grep -v -- '-O ' "$log" | grep -v 'ControlPath=' || true)" ]; then bad "$name" "an ssh call without ControlPath"
  elif [ "$(grep -c -- ' -fN ' "$log")" -ne 1 ]; then bad "$name" "master not opened exactly once"
  elif [ "$(grep -c -- '-O exit' "$log")" -ne 1 ]; then bad "$name" "master not closed exactly once"
  elif ! no_ssh; then bad "$name" "real ssh name was called"
  else ok "$name"; fi
  teardown
}

# (n) finding 4: a neighbour that flaps once (502, then 200) does not cause a rollback
t_n() {
  local name="n flapping neighbour: re-probe, no rollback"
  setup
  STUB_FLAP_HOST=b.example run_deploy --apply --yes
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc"
  elif [ "$(reloads)" -ne 1 ]; then bad "$name" "expected 1 reload, got $(reloads)"
  elif ! grep -qxF "$IMPORT" "$base/Caddyfile"; then bad "$name" "rolled back"
  else ok "$name"; fi
  teardown
}

# (n2) finding 4: 000 in "before" gives a warning that the comparison is weak
t_n2() {
  local name="n2 000 before: weak comparison warning"
  setup
  STUB_DOWN_HOST=c.example run_deploy --apply --yes
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc"
  elif ! grep -qi 'weak' "$out"; then bad "$name" "no warning"
  else ok "$name"; fi
  teardown
}

# (o) finding 5: a failing reload is ambiguous: rollback restores and reloads again
t_o() {
  local name="o failing reload: rollback restores and reloads, exit 4"
  setup
  STUB_RELOAD=fail run_deploy --apply --yes
  local attempts; attempts=$(grep -c '^reload' "$tmp/stub/caddy.log")
  if [ "$rc" -ne 4 ]; then bad "$name" "exit $rc, expected 4 (rollback reload also fails)"
  elif ! cmp -s "$base/Caddyfile" "$tmp/Caddyfile.orig"; then bad "$name" "Caddyfile not restored"
  elif [ -e "$base/sites/kube-puls.caddy" ]; then bad "$name" "block still present"
  elif [ "$attempts" -ne 2 ]; then bad "$name" "expected 2 reload attempts, got $attempts"
  else ok "$name"; fi
  teardown
}

# counter of validate calls seen by a KP_RUN wrapper (1 = preflight)
# shellcheck disable=SC2016 # expands inside the wrapper
VCOUNT='case "$script" in *validate*) n=$(cat "$VC" 2>/dev/null || echo 0); n=$((n+1)); echo "$n" >"$VC" ;; esac; n=$(cat "$VC" 2>/dev/null || echo 0)'

# (p) finding 6: undoing the append must not depend on rewriting from the backup
t_p() {
  local name="p rollback truncates our append, never rewrites"
  setup
  make_wrap rmbackup "VC=$tmp/vcount; $VCOUNT
case \"\$script\" in *validate*) [ \"\$n\" -ge 2 ] && rm -f \"$base\"/sites/Caddyfile.vor-kube-puls-* ;; esac"
  STUB_VALIDATE=fail-after-preflight RUN_CMD="$tmp/bin/rmbackup" run_deploy --apply --yes
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif ! cmp -s "$base/Caddyfile" "$tmp/Caddyfile.orig"; then bad "$name" "Caddyfile not restored to original bytes"
  else ok "$name"; fi
  teardown
}

# (q) finding 7: someone edits after our append, then a failure: file untouched, exit 4
t_q() {
  local name="q foreign edit after append: untouched, exit 4"
  setup
  make_wrap foreign "VC=$tmp/vcount; $VCOUNT
case \"\$script\" in *validate*) [ \"\$n\" -eq 2 ] && echo '# foreign' >>\"$base/Caddyfile\" ;; esac"
  { cat "$tmp/Caddyfile.orig"; printf '%s\n# foreign\n' "$IMPORT"; } >"$tmp/expected"
  STUB_VALIDATE=fail-after-preflight RUN_CMD="$tmp/bin/foreign" run_deploy --apply --yes
  if [ "$rc" -ne 4 ]; then bad "$name" "exit $rc"
  elif ! cmp -s "$base/Caddyfile" "$tmp/expected"; then bad "$name" "Caddyfile touched"
  elif [ -e "$base/sites/kube-puls.caddy" ]; then bad "$name" "block still present"
  else ok "$name"; fi
  teardown
}

# (r) finding 7: Ctrl-C during the rollback does not stop it halfway.
# The wrapper sends SIGINT to the top deploy.sh process on the first remote
# call after the failing validate, i.e. inside the rollback.
t_r() {
  local name="r SIGINT during rollback is ignored"
  setup
  make_wrap sigint "VC=$tmp/vcount; $VCOUNT
if [ -e \"$tmp/vdone\" ] && [ ! -e \"$tmp/signalled\" ]; then
  touch \"$tmp/signalled\"
  p=\$PPID; top=''
  while [ \"\$p\" -gt 1 ]; do
    case \"\$(ps -o command= -p \"\$p\")\" in \"bash $deploy \"*) top=\$p ;; esac
    p=\$(ps -o ppid= -p \"\$p\" | tr -d ' ')
  done
  [ -n \"\$top\" ] && kill -INT \"\$top\" && touch \"$tmp/killed\"
fi
[ \"\$n\" -ge 2 ] && touch \"$tmp/vdone\""
  STUB_VALIDATE=fail-after-preflight RUN_CMD="$tmp/bin/sigint" run_deploy --apply --yes
  if [ ! -e "$tmp/killed" ]; then bad "$name" "SIGINT was not delivered to deploy.sh"
  elif [ -e "$base/sites/kube-puls.caddy" ]; then bad "$name" "rollback stopped: block still present"
  elif ! cmp -s "$base/Caddyfile" "$tmp/Caddyfile.orig"; then bad "$name" "Caddyfile not restored"
  else ok "$name"; fi
  teardown
}

# ---------------------------------------------------------------- final fix wave

# Env for a run WITHOUT the usual test overrides of the target: only the
# fake ssh, the fake env file path and the stubs that never reach a server.
bare_env() {
  bare=(env -u KP_RUN -u KP_REMOTE -u KP_BASE -u KP_CONTAINER -u KP_CADDY -u KP_RSYNC_DEST
    PATH="$tmp/bin:$PATH" KP_SSH="$tmp/bin/ssh" KP_ENV_FILE="${ENV_FILE:-$tmp/no-deploy.env}"
    KP_CURL="$stubs/curl" KP_SMOKE_WAIT=0 KP_REPROBE_DELAY=0 STUB_DIR="$tmp/stub" STUB_CSP="$CSP_LITERAL")
}

# (s) no target configured (no env file, no overrides): clear refusal, no ssh
t_s() {
  local name="s no target configured: refuses, no ssh"
  setup
  bare_env
  "${bare[@]}" bash "$deploy" --dry-run </dev/null >"$out" 2>&1; rc=$?
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif ! no_ssh; then bad "$name" "ssh was called"
  elif ! grep -q 'deploy.env' "$out" || ! grep -q 'KP_REMOTE' "$out"; then bad "$name" "no clear message"
  else ok "$name"; fi
  teardown
}

# (t) target read from the env file: KP_BASE, KP_REMOTE and KP_CONTAINER (-> KP_CADDY)
t_t() {
  local name="t target read from the env file"
  setup
  # shellcheck disable=SC2016 # expands inside the fake docker
  printf '#!/bin/sh\necho "$*" >>"%s/docker.log"\n[ "$1" = exec ] || exit 2\nshift 2\nexec "%s/caddy" "$@"\n' "$tmp" "$stubs" >"$tmp/bin/docker"
  chmod +x "$tmp/bin/docker"
  printf 'KP_REMOTE=kp-from-file\nKP_BASE=%s\nKP_CONTAINER=kp-container-from-file\n' "$base" >"$tmp/deploy.env"
  chmod 600 "$tmp/deploy.env"
  bare_env
  "${bare[@]}" KP_ENV_FILE="$tmp/deploy.env" KP_RUN="bash -c" KP_RSYNC_DEST="$base/kube-puls/" \
    bash "$deploy" --dry-run </dev/null >"$out" 2>&1; rc=$?
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc"
  elif ! grep -qF "base: $base" "$out"; then bad "$name" "KP_BASE not taken from the file"
  elif ! grep -q '^exec kp-container-from-file caddy version' "$tmp/docker.log" 2>/dev/null; then bad "$name" "KP_CONTAINER not used for KP_CADDY"
  elif ! no_ssh; then bad "$name" "ssh was called"
  else
    # KP_REMOTE from the file drives the ssh path (fake ssh logs the host)
    "${bare[@]}" KP_ENV_FILE="$tmp/deploy.env" KP_CADDY="$stubs/caddy" KP_RSYNC_DEST="$base/kube-puls/" \
      bash "$deploy" --dry-run </dev/null >"$out" 2>&1; rc=$?
    if ! grep -q 'kp-from-file' "$tmp/ssh-called" 2>/dev/null; then bad "$name" "KP_REMOTE not taken from the file"
    else ok "$name"; fi
  fi
  teardown
}

# (u) a group- or world-writable env file is refused and never sourced
t_u() {
  local name="u writable env file is refused, not sourced"
  setup
  local mode res=""
  for mode in 666 620; do
    printf 'touch "%s/sourced"\nKP_BASE=%s\n' "$tmp" "$base" >"$tmp/deploy.env"
    chmod "$mode" "$tmp/deploy.env"
    ENV_FILE="$tmp/deploy.env" run_deploy --dry-run
    if [ "$rc" -eq 0 ]; then res="mode $mode: exit 0"; break
    elif [ -e "$tmp/sourced" ]; then res="mode $mode: file was sourced"; break
    elif ! grep -qi 'writable' "$out"; then res="mode $mode: no clear message"; break; fi
  done
  if [ -n "$res" ]; then bad "$name" "$res"; else ok "$name"; fi
  teardown
}

# (h3) a CSP with a different value is a smoke failure (exit 3, config kept)
t_h3() {
  local name="h3 different CSP value is a smoke failure"
  setup
  STUB_CSP="default-src 'self'" run_deploy --apply --yes
  if [ "$rc" -ne 3 ]; then bad "$name" "exit $rc, expected 3"
  elif ! grep -qxF "$IMPORT" "$base/Caddyfile"; then bad "$name" "import line removed"
  elif ! grep -q 'Content-Security-Policy.*DIFFERS' "$out"; then bad "$name" "no clear CSP message"
  else ok "$name"; fi
  teardown
}

# (h4) the header name is matched case-insensitively; the exact value passes
t_h4() {
  local name="h4 CSP header name case-insensitive, exact value ok"
  setup
  STUB_CSP_NAME=Content-Security-Policy run_deploy --apply --yes
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc"
  elif ! grep -q 'Content-Security-Policy.*matches' "$out"; then bad "$name" "no match message"
  else ok "$name"; fi
  teardown
}

# (i2) --check warns about `log` directives (the privacy page promises no access logs)
t_i2() {
  local name="i2 --check warns about log directives"
  setup
  run_deploy --apply --yes
  # a.example gets a log directive (line 10), a second file has one with a block
  awk 'NR == 10 { print "\tlog" } { print }' "$tmp/Caddyfile.orig" >"$tmp/cf"
  { cat "$tmp/cf"; printf '\n%s\n' "$IMPORT"; } >"$base/Caddyfile"
  printf 'x.example {\n  # log is off here\n  logging_is_not_a_directive\n  log {\n    output discard\n  }\n}\n' >"$base/sites/x.caddy"
  local before; before="$(tree_sum)"
  run_deploy --check
  if [ "$(tree_sum)" != "$before" ]; then bad "$name" "check changed something"
  elif ! grep -q 'WARN.*Caddyfile:10' "$out"; then bad "$name" "Caddyfile log not reported"
  elif ! grep -q 'WARN.*sites/x.caddy:4' "$out"; then bad "$name" "sites/x.caddy log not reported"
  elif grep -q 'WARN.*sites/x.caddy:[23]' "$out"; then bad "$name" "comment or other word flagged"
  else
    printf 'x.example {\n  respond "x"\n}\n' >"$base/sites/x.caddy"; cp "$tmp/Caddyfile.orig" "$base/Caddyfile"
    printf '\n%s\n' "$IMPORT" >>"$base/Caddyfile"
    run_deploy --check
    if grep -q 'WARN' "$out" || ! grep -q 'log directives: none' "$out"; then bad "$name" "false warning or no all-clear"
    else ok "$name"; fi
  fi
  teardown
}

# ---------------------------------------------------------------- re-review follow-ups

# (csp) the block sends exactly the CSP literal above
t_csp() {
  local name="csp block file carries the expected CSP literal"
  if grep -qF "header Content-Security-Policy \"$CSP_LITERAL\"" "$site/caddy/kube-puls.caddy"; then ok "$name"
  else echo "FAIL $name: block CSP differs from the literal in deploy_test.sh"; fail=1; fi
}

# (ref) the block sends no referrer to linked sites
t_referrer() {
  local name="referrer block file sends Referrer-Policy no-referrer"
  if grep -qF 'header Referrer-Policy "no-referrer"' "$site/caddy/kube-puls.caddy"; then ok "$name"
  else echo "FAIL $name"; fail=1; fi
}

# (stats) /statistik/ forwards only the Umami script and the counting call, nothing else, no log
t_stats() {
  local name="stats block forwards only script.js and api/send to Umami" b="$site/caddy/kube-puls.caddy" want miss=""
  for want in "handle_path /statistik/*" "@fremd not path /script.js /api/send" "respond @fremd 404" \
    "max_size 16KB" "reverse_proxy statistik-umami:3000"; do
    grep -qF "$want" "$b" || miss="$miss [$want]"
  done
  if [ -n "$miss" ]; then echo "FAIL $name: missing$miss"; fail=1
  elif grep -qE "^[[:space:]]*log([[:space:]]|\$)" "$b"; then echo "FAIL $name: log directive"; fail=1
  else ok "$name"; fi
}

# (v) an env file with a syntax error fails closed
t_v() {
  local name="v env file with a syntax error is refused"
  setup
  printf 'if then\n' >"$tmp/deploy.env"; chmod 600 "$tmp/deploy.env"
  ENV_FILE="$tmp/deploy.env" run_deploy --dry-run
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif ! grep -q 'deploy.env.*syntax' "$out"; then bad "$name" "no clear message"
  else ok "$name"; fi
  teardown
}

# (v2) the shipped example, copied unchanged, is refused (no target in it)
t_v2() {
  local name="v2 unedited deploy.env.example is refused"
  setup
  cp "$site/deploy.env.example" "$tmp/deploy.env"; chmod 600 "$tmp/deploy.env"
  bare_env
  "${bare[@]}" KP_ENV_FILE="$tmp/deploy.env" KP_RUN="bash -c" KP_CADDY="$stubs/caddy" KP_RSYNC_DEST="$base/kube-puls/" \
    bash "$deploy" --dry-run </dev/null >"$out" 2>&1; rc=$?
  if [ "$rc" -eq 0 ]; then bad "$name" "exit 0"
  elif ! grep -q 'deploy.env' "$out"; then bad "$name" "no clear message"
  elif ! no_ssh; then bad "$name" "ssh was called"
  else ok "$name"; fi
  teardown
}

# (w) env beats file and the source is shown; an empty env value counts as unset
t_w() {
  local name="w target sources shown, env wins, empty env ignored"
  setup
  printf 'KP_BASE=/nonexistent\n' >"$tmp/deploy.env"; chmod 600 "$tmp/deploy.env"
  ENV_FILE="$tmp/deploy.env" run_deploy --dry-run
  if [ "$rc" -ne 0 ]; then bad "$name" "exit $rc"
  elif ! grep -qF "KP_BASE: $base (env)" "$out"; then bad "$name" "env value/source not shown"
  else
    printf 'KP_BASE=%s\n' "$base" >"$tmp/deploy.env"
    bare_env
    "${bare[@]}" KP_ENV_FILE="$tmp/deploy.env" KP_BASE= KP_RUN="bash -c" KP_CADDY="$stubs/caddy" KP_RSYNC_DEST="$base/kube-puls/" \
      bash "$deploy" --dry-run </dev/null >"$out" 2>&1; rc=$?
    if [ "$rc" -ne 0 ]; then bad "$name" "empty env KP_BASE blanked the file value (exit $rc)"
    elif ! grep -qF "KP_BASE: $base (file)" "$out"; then bad "$name" "file source not shown"
    else ok "$name"; fi
  fi
  teardown
}

[ -f "$deploy" ] || { echo "FAIL deploy.sh missing: $deploy"; exit 1; }
# Every case has its own temp directory, so they run side by side, KP_TEST_JOBS (6) at a time.
cases=(
  t_a t_b t_c t_c2 t_d t_d2 t_d3 t_h6 t_e t_f t_f2 t_g t_h t_h2 t_i t_j t_k t_k2 t_l t_l2 t_m t_n t_n2
  t_o t_p t_q t_r t_s t_t t_u t_h3 t_h4 t_h5 t_i2 t_csp t_referrer t_stats t_v t_v2 t_w
)
logs="$(mktemp -d "${TMPDIR:-/tmp}/kp-deploy-logs.XXXXXX")"
trap 'rm -rf "$logs"' EXIT
jobs="${KP_TEST_JOBS:-6}"
for ((i = 0; i < ${#cases[@]}; i += jobs)); do
  for c in "${cases[@]:i:jobs}"; do
    ( fail=0; "$c"; echo "$fail" >"$logs/$c.rc" ) >"$logs/$c.log" 2>&1 &
  done
  wait
done
for c in "${cases[@]}"; do
  cat "$logs/$c.log"
  # A case that died before reporting counts as failed.
  if [ "$(cat "$logs/$c.rc" 2>/dev/null)" != 0 ]; then echo "FAIL $c"; fail=1; fi
done
exit "$fail"
