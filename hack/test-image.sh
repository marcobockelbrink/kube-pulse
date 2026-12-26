#!/usr/bin/env bash
# Checks a built agent image against the security promises from
# docs/superpowers/specs/2026-12-07-deployment-design.md:
#   - runs as UID/GID 65532 (nonroot)
#   - does not start without configuration (no operation without TLS/OIDC)
#   - contains no shell
#
#   hack/test-image.sh <image-ref> [error-prefix]   (default: kube-pulse:)
set -euo pipefail

img=${1:?image reference missing}
prefix=${2:-kube-pulse:}
fail=0
check() { if "$@"; then echo "ok:   $desc"; else echo "FAIL: $desc" >&2; fail=1; fi; }

desc="runs as 65532:65532"
user=$(docker image inspect --format '{{.Config.User}}' "$img")
check test "$user" = "65532:65532"

desc="does not start without configuration"
set +e
out=$(docker run --rm --network none "$img" 2>&1)
rc=$?
set -e
check test "$rc" -ne 0
desc="own error message when started without configuration ($prefix)"
check grep -q -- "$prefix" <<<"$out"

for sh in /bin/sh /bin/bash /busybox/sh; do
  desc="no shell at $sh"
  check sh -c "! docker run --rm --network none --entrypoint '$sh' '$img' -c true >/dev/null 2>&1"
done

exit "$fail"
