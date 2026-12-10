#!/usr/bin/env bash
# Tests scripts/proto-compat.sh against throwaway git repos. Needs buf and
# fails (never skips) when it is missing, so CI cannot pass silently.
set -uo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
# The guard must use the pinned buf; tests never fall back to a PATH buf.
export BUF_INSTALL_DIR="${BUF_INSTALL_DIR:-$root/bin/tools}"
unset BUF
REAL_BUF="$("$root/scripts/install-buf.sh")" || { echo "FAIL: pinned buf is not available" >&2; exit 1; }
export BUF="$REAL_BUF"

work="$(mktemp -d)"
trap 'rm -rf "$work"' EXIT
fails=0

mkrepo() { # dir
  mkdir -p "$1/proto/kubepulse/v1" "$1/internal/version" "$1/scripts"
  cp "$root/proto/buf.yaml" "$1/proto/buf.yaml"
  cp "$root/scripts/proto-compat.sh" "$root/scripts/install-buf.sh" "$1/scripts/"
  cat > "$1/proto/kubepulse/v1/pulse.proto" <<'P'
syntax = "proto3";
package kubepulse.v1;
message Pulse {
  string status = 1;
  int32 count = 2;
}
message Req {}
service PulseService {
  rpc GetPulse(Req) returns (Pulse);
  rpc ListThings(Req) returns (Pulse);
}
P
  setlevels "$1" 1 1
  git -C "$1" init -q -b main
  git -C "$1" add -A
  git -C "$1" -c user.name=t -c user.email=t@t commit -q -m base
}
setlevels() { # dir pl min
  printf 'package version\n\nconst ProtocolLevel = %s\n\nconst MinAppLevel = %s\n' "$2" "$3" > "$1/internal/version/version.go"
}
break_proto() { # dir  (removes a field)
  sed -i.bak '/int32 count = 2;/d' "$1/proto/kubepulse/v1/pulse.proto"; rm -f "$1/proto/kubepulse/v1/pulse.proto.bak"
}
commit() { git -C "$1" add -A; git -C "$1" -c user.name=t -c user.email=t@t commit -q -m change; }

check() { # name want dir [ref]  (extra env via CHECK_ENV, e.g. "BUF=/x")
  local out rc
  out="$(cd "$3" && env ${CHECK_ENV:-} scripts/proto-compat.sh "${4:-main}" 2>&1)"; rc=$?
  if [ "$rc" -eq "$2" ]; then echo "ok   $1"; else echo "FAIL $1: want exit $2, got $rc"; echo "$out" | sed 's/^/     /'; fails=$((fails+1)); fi
}

# 1. no break -> 0 (even with arbitrary numbers)
d="$work/nobreak"; mkrepo "$d"; git -C "$d" checkout -q -b feat
echo 'message Extra { string x = 1; }' >> "$d/proto/kubepulse/v1/pulse.proto"; commit "$d"
check "no break -> 0" 0 "$d"

# 2. field removed, no bump -> 1
d="$work/nobump"; mkrepo "$d"; git -C "$d" checkout -q -b feat
break_proto "$d"; commit "$d"
check "break without bump -> 1" 1 "$d"

# 3. field removed, PL=2 MinApp=2 -> 0
d="$work/bump"; mkrepo "$d"; git -C "$d" checkout -q -b feat
break_proto "$d"; setlevels "$d" 2 2; commit "$d"
check "break with PL=2 MinApp=2 -> 0" 0 "$d"

# 4. field removed, PL=2 MinApp=1 -> 1
d="$work/halfbump"; mkrepo "$d"; git -C "$d" checkout -q -b feat
break_proto "$d"; setlevels "$d" 2 1; commit "$d"
check "break with PL=2 MinApp=1 -> 1" 1 "$d"

# 5. same state as reference -> 0
d="$work/same"; mkrepo "$d"
check "same tree as reference -> 0" 0 "$d"

# extra: unknown reference is a tool error, uncommitted break is caught
check "unknown ref -> 2" 2 "$d" nope
d="$work/dirty"; mkrepo "$d"; break_proto "$d"
check "uncommitted break -> 1" 1 "$d"

# one RPC removed, no bump -> 1
d="$work/rpcgone"; mkrepo "$d"; git -C "$d" checkout -q -b feat
sed -i.bak '/rpc ListThings/d' "$d/proto/kubepulse/v1/pulse.proto"; rm -f "$d/proto/kubepulse/v1/pulse.proto.bak"; commit "$d"
check "RPC removed without bump -> 1" 1 "$d"

# service renamed, no bump -> 1
d="$work/svcrename"; mkrepo "$d"; git -C "$d" checkout -q -b feat
sed -i.bak 's/service PulseService/service PulseService2/' "$d/proto/kubepulse/v1/pulse.proto"; rm -f "$d/proto/kubepulse/v1/pulse.proto.bak"; commit "$d"
check "service renamed without bump -> 1" 1 "$d"

# broken head proto must be a tool error, never "break" (even with bumped levels)
d="$work/brokenhead"; mkrepo "$d"; git -C "$d" checkout -q -b feat
echo 'garbage {' >> "$d/proto/kubepulse/v1/pulse.proto"; setlevels "$d" 2 2; commit "$d"
check "broken head proto -> 2" 2 "$d"

# broken reference proto is a tool error as well
d="$work/brokenbase"; mkrepo "$d"
echo 'garbage {' >> "$d/proto/kubepulse/v1/pulse.proto"; commit "$d"; git -C "$d" checkout -q -b feat
sed -i.bak '/garbage/d' "$d/proto/kubepulse/v1/pulse.proto"; rm -f "$d/proto/kubepulse/v1/pulse.proto.bak"; commit "$d"
check "broken reference proto -> 2" 2 "$d"

# a lenient stub buf first on PATH must not change the result
stub="$work/stubbin"; mkdir "$stub"; printf '#!/bin/sh\nexit 0\n' > "$stub/buf"; chmod +x "$stub/buf"
d="$work/pathstub"; mkrepo "$d"; git -C "$d" checkout -q -b feat; break_proto "$d"; commit "$d"
CHECK_ENV="-u BUF PATH=$stub:$PATH" check "PATH stub buf is ignored -> 1" 1 "$d"

# BUF override with the wrong version is refused
printf '#!/bin/sh\necho 0.0.1\nexit 0\n' > "$stub/oldbuf"; chmod +x "$stub/oldbuf"
CHECK_ENV="BUF=$stub/oldbuf" check "BUF with wrong version -> 2" 2 "$d"

if [ "$fails" -ne 0 ]; then echo "$fails test(s) failed"; exit 1; fi
echo "all proto-compat tests passed"
