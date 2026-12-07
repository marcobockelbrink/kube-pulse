#!/usr/bin/env bash
# Prüft ein gebautes Agent-Image auf die Sicherheitszusagen aus
# docs/superpowers/specs/2026-12-07-deployment-design.md:
#   - läuft als UID/GID 65532 (nonroot)
#   - startet ohne Konfiguration nicht (kein Betrieb ohne TLS/OIDC)
#   - enthält keine Shell
#
#   hack/test-image.sh <image-ref>
set -euo pipefail

img=${1:?Image-Referenz fehlt}
fail=0
check() { if "$@"; then echo "ok:   $desc"; else echo "FAIL: $desc" >&2; fail=1; fi; }

desc="läuft als 65532:65532"
user=$(docker image inspect --format '{{.Config.User}}' "$img")
check test "$user" = "65532:65532"

desc="startet ohne Konfiguration nicht"
set +e
out=$(docker run --rm --network none "$img" 2>&1)
rc=$?
set -e
check test "$rc" -ne 0
desc="Fehlermeldung des Agenten beim Start ohne Konfiguration"
check grep -q 'kube-pulse:' <<<"$out"

for sh in /bin/sh /bin/bash /busybox/sh; do
  desc="keine Shell unter $sh"
  check sh -c "! docker run --rm --network none --entrypoint '$sh' '$img' -c true >/dev/null 2>&1"
done

exit "$fail"
