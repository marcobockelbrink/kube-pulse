#!/usr/bin/env bash
# Behaviour test: the shared country and scanner block (named route `geosperre`, lives in the
# server's Caddyfile) comes first on every address of the website and the relay. The real block
# files run unchanged in the server's Caddy version (caddy:2.11.9) with a stand-in route that
# rejects every request carrying "X-Test-Block":
#  - such a request gets 403 everywhere, also where a redirect would answer otherwise;
#  - any other request gets the same answer as without the block.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
site_block="$here/../caddy/kube-puls.caddy"
relay_block="$here/../../deploy/relay/kube-puls-relay.caddy"
image="caddy:2.11.9"
id="kp-geo-$$"
port="${KP_GEO_PORT:-18092}"

tmp="$(mktemp -d "${TMPDIR:-/tmp}/kp-geo.XXXXXX")"
trap 'docker rm -f "$id" >/dev/null 2>&1 || true; rm -rf "$tmp"' EXIT
mkdir "$tmp/sites" "$tmp/kube-puls" # the second is the mount point for the pages
cp "$site_block" "$relay_block" "$tmp/sites/"
cat >"$tmp/Caddyfile" <<'CF'
{
	local_certs
	skip_install_trust
}
(sicherheitskopfzeilen) {
}
&(geosperre) {
	@blocked header X-Test-Block *
	respond @blocked 403
}
import sites/*.caddy
CF
docker run -d --name "$id" -p "127.0.0.1:$port:443" -v "$tmp:/etc/caddy:ro" \
  -v "$here/../public:/etc/caddy/kube-puls:ro" "$image" >/dev/null

# code host path [curl args]: HTTP status and redirect target
code() {
  local host="$1" path="$2"; shift 2
  curl -ks -o /dev/null -w '%{http_code} %{redirect_url}' --max-time 10 \
    --connect-to "::127.0.0.1:$port" "$@" "https://$host$path" || true
}
ready=0
for _ in $(seq 1 100); do [ "$(code kube-pulse.app /en/)" = "200 " ] && { ready=1; break; }; sleep 0.2; done
[ "$ready" -eq 1 ] || { echo "FAIL caddy not ready after 20s"; docker logs "$id" 2>&1 | tail -5; exit 1; }

fail=0
# expect host path wanted-without-block
expect() {
  local got
  got="$(code "$1" "$2" -H 'X-Test-Block: 1')"
  if [ "$got" = "403 " ]; then echo "ok   $1$2 blocked"; else echo "FAIL $1$2 blocked: got '$got', want 403"; fail=1; fi
  got="$(code "$1" "$2")"
  if [ "$got" = "$3" ]; then echo "ok   $1$2 open"; else echo "FAIL $1$2 open: got '$got', want '$3'"; fail=1; fi
}
expect kube-pulse.app / "302 https://kube-pulse.app/en/"
expect kube-pulse.app "/?lang=de" "301 https://kube-pulse.app/de/"
expect kube-pulse.app /de/index.html "301 https://kube-pulse.app/de/"
expect kube-pulse.app /en/ "200 "
expect kube-pulse.app /statistik/other "404 "
expect kube-pulse.app /statistik/script.js "502 " # no Umami container here
for old in kube-puls.bockelbrink.net www.kube-pulse.app kubepulse.app www.kubepulse.app; do
  expect "$old" "/support/?a=b" "301 https://kube-pulse.app/support/?a=b"
done
# No relay container here: 502 shows that Caddy passed the request on.
for path in /healthz /v1/feedback /v1/clusters/x/status /v1/cve/kubernetes; do
  expect api.kube-puls.bockelbrink.net "$path" "502 "
done
expect api.kube-puls.bockelbrink.net /other "404 "

# A block added later must not be forgotten: every site block invokes the route.
open_blocks="$(awk '/^[^ \t#}(&].*\{$/ {b=$0; i=0} /^\t+invoke geosperre$/ {i=1} /^}/ {if (b && !i) print FILENAME ": " b; b=""}' "$tmp"/sites/*.caddy)"
if [ -z "$open_blocks" ]; then echo "ok   every site block invokes geosperre"
else echo "FAIL site blocks without geosperre:"; echo "$open_blocks"; fail=1; fi
exit "$fail"
