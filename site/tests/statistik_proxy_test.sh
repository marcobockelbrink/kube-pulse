#!/usr/bin/env bash
# Behaviour test for the /statistik/ pass-through in site/caddy/kube-puls.caddy, against the real
# Caddy version of the server (caddy:2.11.9) and a stub upstream that echoes path and headers:
#  - only /script.js and /api/send reach Umami, everything else is a 404 (also with path tricks);
#  - client-supplied IP and location headers never reach Umami, so nobody can override the address
#    Caddy saw with a proxy header; X-Forwarded-For and True-Client-IP carry the address set by Caddy.
#    (Umami also accepts an "ip" field in the JSON body of /api/send; Caddy cannot filter that, so
#    faked counts stay possible that way – accepted, the website id is public anyway.)
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
block="$here/../caddy/kube-puls.caddy"
image="caddy:2.11.9"
id="kp-stat-$$"
port="${KP_STAT_PORT:-18089}"

tmp="$(mktemp -d "${TMPDIR:-/tmp}/kp-statistik.XXXXXX")"
cleanup() {
  docker rm -f "$id-caddy" "$id-up" >/dev/null 2>&1 || true
  docker network rm "$id" >/dev/null 2>&1 || true
  rm -rf "$tmp"
}
trap cleanup EXIT
mkdir -p "$tmp/site"
echo ok >"$tmp/site/index.html"

cat >"$tmp/echo.py" <<'PY'
from http.server import BaseHTTPRequestHandler, HTTPServer
class H(BaseHTTPRequestHandler):
    def _r(self):
        if self.command == "POST":
            self.rfile.read(int(self.headers.get("Content-Length") or 0))
        body = "PATH " + self.path + "\n" + "".join(f"H {k.lower()}: {v}\n" for k, v in self.headers.items())
        self.send_response(200); self.end_headers(); self.wfile.write(body.encode())
    do_GET = do_POST = _r
    def log_message(self, *a): pass
HTTPServer(("0.0.0.0", 3000), H).serve_forever()
PY

# The real block, only made local: plain HTTP on :8080, local root, stub upstream.
{
  printf '{\n\tauto_https off\n}\n(sicherheitskopfzeilen) {\n}\n&(geosperre) {\n}\n'
  sed -e 's#^kube-pulse.app {#:8080 {#' -e 's#/etc/caddy/kube-puls#/srv/site#' \
      -e 's#statistik-umami:3000#up:3000#' "$block" | awk '/^# Old address/{exit} {print}'
} >"$tmp/Caddyfile"

docker network create "$id" >/dev/null
docker run -d --name "$id-up" --network "$id" --network-alias up -v "$tmp/echo.py:/e.py:ro" \
  python:3.13-alpine python /e.py >/dev/null
docker run -d --name "$id-caddy" --network "$id" -p "127.0.0.1:$port:8080" \
  -v "$tmp/Caddyfile:/etc/caddy/Caddyfile:ro" -v "$tmp/site:/srv/site:ro" "$image" >/dev/null

base="http://127.0.0.1:$port"
ready=0
for _ in $(seq 1 100); do
  if curl -fs -o /dev/null "$base/" && curl -s "$base/statistik/script.js" | grep -q '^PATH '; then ready=1; break; fi
  sleep 0.2
done
[ "$ready" -eq 1 ] || { echo "FAIL caddy or stub upstream not ready after 20s"; docker logs "$id-caddy" 2>&1 | tail -5; exit 1; }

fail=0
ok() { echo "ok   $1"; }
bad() { echo "FAIL $1"; fail=1; }

# 1. Allow-list.
for p in /statistik/script.js /statistik/api/send; do
  out="$(curl -s "$base$p")"
  grep -q "^PATH ${p#/statistik}" <<<"$out" && ok "passes $p" || bad "does not pass $p"
done
for p in /statistik/ /statistik/api/auth/login /statistik/script.js/../api/auth/login \
         /statistik/%2e%2e/api/auth/login /statistik/api/send/../../api/websites \
         "/statistik/api/send%2f..%2f..%2fapi%2fauth%2flogin"; do
  out="$(curl -s --path-as-is -w '\n%{http_code}' "$base$p")"
  if ! grep -q '^PATH ' <<<"$out" && [ "$(tail -n1 <<<"$out")" = "404" ]; then ok "404 $p"; else bad "reaches upstream or not 404: $p"; fi
done

# 2. Forged IP/location headers are stripped.
forged=(True-Client-IP CF-Connecting-IP X-Client-IP X-Real-IP X-Cluster-Client-IP DO-Connecting-IP
        Fastly-Client-IP X-Forwarded Forwarded X-Appengine-User-IP CF-IPCountry CF-Region-Code
        CF-IPCity X-Vercel-IP-Country X-Vercel-IP-Country-Region X-Vercel-IP-City
        CloudFront-Viewer-Country CloudFront-Viewer-Country-Region CloudFront-Viewer-City
        X-NF-Client-Connection-IP EO-IPCountry EO-Region-Code EO-IPCity
        X-Umami-Client-IP X-Umami-Client-Country X-Umami-Client-Region X-Umami-Client-City)
args=()
for h in "${forged[@]}"; do
  if [ "$h" = Forwarded ]; then args+=(-H "Forwarded: for=6.6.6.6"); else args+=(-H "$h: 6.6.6.6"); fi
done
args+=(-H "X-Forwarded-For: 6.6.6.6")
out="$(curl -s -X POST -H 'Content-Type: application/json' --data '{}' "${args[@]}" "$base/statistik/api/send")"
grep -q '^PATH /api/send' <<<"$out" || bad "api/send not reached for header test"
for h in "${forged[@]}"; do
  lh="$(tr '[:upper:]' '[:lower:]' <<<"$h")"
  if [ "$h" = True-Client-IP ]; then
    if grep -q "^H $lh: .*6\.6\.6\.6" <<<"$out"; then bad "forged True-Client-IP reaches upstream"
    elif grep -q "^H $lh: " <<<"$out"; then ok "True-Client-IP set by Caddy"
    else bad "True-Client-IP not set by Caddy"; fi
    continue
  fi
  if grep -q "^H $lh:" <<<"$out"; then bad "header reaches upstream: $h"; else ok "stripped $h"; fi
done
if grep -q '^H x-forwarded-for: .*6\.6\.6\.6' <<<"$out"; then bad "forged X-Forwarded-For reaches upstream"
elif grep -q '^H x-forwarded-for: ' <<<"$out"; then ok "X-Forwarded-For set by Caddy only"
else bad "X-Forwarded-For missing"; fi

exit "$fail"
