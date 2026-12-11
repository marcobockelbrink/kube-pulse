#!/usr/bin/env bash
# Validates site/caddy/kube-puls.caddy with the real Caddy version of the
# server (caddy:2.11.9) via local Docker, imported the same way as on the
# server: a Caddyfile with the snippet, an unrelated site and
# `import sites/*.caddy`.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
block="$here/../caddy/kube-puls.caddy"
image="caddy:2.11.9"

[ -f "$block" ] || { echo "FAIL block missing: $block"; exit 1; }

tmp="$(mktemp -d "${TMPDIR:-/tmp}/kp-caddy-validate.XXXXXX")"
trap 'rm -rf "$tmp"' EXIT
mkdir -p "$tmp/sites" "$tmp/kube-puls"
cp "$block" "$tmp/sites/kube-puls.caddy"
# The snippet as in the repo example (mirrors the server's shared snippet).
snippet="$here/../caddy/sicherheitskopfzeilen.caddy.example"
[ -f "$snippet" ] || { echo "FAIL snippet example missing: $snippet"; exit 1; }
cp "$snippet" "$tmp/Caddyfile"
cat >>"$tmp/Caddyfile" <<'CF'

other.example {
	respond "unrelated site"
}
CF
printf '\nimport sites/*.caddy\n' >>"$tmp/Caddyfile"

out="$(docker run --rm -v "$tmp:/etc/caddy:ro" "$image" \
  caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile 2>&1)" || {
  echo "FAIL caddy validate exited non-zero"; echo "$out"; exit 1; }
if grep -q 'Valid configuration' <<<"$out"; then
  echo "ok   caddy validate ($image): Valid configuration"
else
  echo "FAIL no 'Valid configuration' in output"; echo "$out"; exit 1
fi
