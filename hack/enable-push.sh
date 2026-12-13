#!/usr/bin/env bash
# Bereitet Push-Benachrichtigungen für einen Cluster vor (docs/deploy.md,
# Abschnitt "Push-Benachrichtigungen"):
#   1. prüft, ob das Relay erreichbar ist,
#   2. legt das Secret mit dem Push-Schlüssel an (falls es fehlt; der Schlüssel
#      wird nie angezeigt),
#   3. gibt die Zeilen für die Values-Datei aus (mit den Adressen des Relays
#      für die NetworkPolicy).
# Das Skript ändert sonst nichts: "helm upgrade" führst du danach selbst aus.
#
#   hack/enable-push.sh --context <kontext> [--kubeconfig <datei>]
#                       [--namespace kube-pulse] [--secret kube-pulse-push]
#                       [--relay-url https://api.kube-puls.bockelbrink.net]
#
# --context ist Pflicht: das Skript nimmt nie stillschweigend den aktiven Kontext.
set -euo pipefail
umask 077

ctx="" kc="" ns=kube-pulse secret=kube-pulse-push relay=https://api.kube-puls.bockelbrink.net

usage() { sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2; }
die() { echo "Fehler: $*" >&2; exit 1; }

while [ $# -gt 0 ]; do
  case "$1" in
    --context)    ctx=${2:-}; shift 2 || usage ;;
    --kubeconfig) kc=${2:-}; shift 2 || usage ;;
    --namespace)  ns=${2:-}; shift 2 || usage ;;
    --secret)     secret=${2:-}; shift 2 || usage ;;
    --relay-url)  relay=${2:-}; shift 2 || usage ;;
    *) usage ;;
  esac
done
[ -n "$ctx" ] || usage
[[ $relay =~ ^https://([A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?\.)+[A-Za-z]{2,}$ ]] \
  || die "--relay-url muss https://<host> sein, ohne Port und Pfad"
[[ $ns =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]] || die "--namespace ungültig"
[[ $secret =~ ^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$ ]] || die "--secret ungültig"
host=${relay#https://}

k() { kubectl ${kc:+--kubeconfig "$kc"} --context "$ctx" "$@"; }

for tool in kubectl openssl curl dig; do
  command -v "$tool" >/dev/null || die "$tool fehlt"
done

# 1. Relay erreichbar? Ohne Relay kommt nie eine Benachrichtigung an.
#    Geprüft (und unten aufgelöst) wird von diesem Rechner aus, nicht aus dem
#    Cluster; mit getrenntem DNS können die Adressen dort andere sein.
if ! curl -fsS -m 10 -o /dev/null "$relay/healthz"; then
  die "Das Relay $relay antwortet nicht auf /healthz. Erst das Relay in Ordnung bringen (docs/relay.md); am Cluster wurde nichts geändert."
fi
echo "Relay erreichbar: $relay"

# 2. Secret mit dem Push-Schlüssel (64 Hex-Zeichen). Ein vorhandenes bleibt,
#    sonst müssten sich alle Telefone neu für Push anmelden. "create" (nicht
#    "apply") ersetzt nie ein vorhandenes Secret; ein Lesefehler bricht ab,
#    statt als "fehlt" zu gelten. Der Schlüssel geht über stdin, nicht über
#    die Argumente (dort wäre er für andere lokale Nutzer in "ps" sichtbar).
k get namespace "$ns" >/dev/null \
  || die "Namespace $ns im Kontext $ctx nicht lesbar (siehe Meldung oben)"
found=$(k -n "$ns" get secret "$secret" --ignore-not-found -o name)
if [ -n "$found" ]; then
  len=$(k -n "$ns" get secret "$secret" -o go-template='{{len (index .data "push_key")}}' 2>/dev/null || true)
  [ "$len" = 88 ] || die "Secret $ns/$secret gibt es, aber ohne gültigen Key push_key (64 Hex-Zeichen). Nichts geändert."
  echo "Secret $ns/$secret gibt es schon – unverändert."
else
  key=$(openssl rand -hex 32)
  [[ $key =~ ^[0-9a-f]{64}$ ]] || die "openssl hat keinen Schlüssel geliefert"
  printf %s "$key" | k -n "$ns" create secret generic "$secret" --from-file=push_key=/dev/stdin >/dev/null
  unset key
  echo "Secret $ns/$secret angelegt."
fi

# 3. Adressen des Relays für die NetworkPolicy.
cidrs=""
while read -r ip; do
  [[ $ip =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || continue
  cidrs+="${cidrs:+, }\"$ip/32\""
done < <(dig +short A "$host")
while read -r ip; do
  [[ $ip =~ ^[0-9A-Fa-f:]+$ && $ip == *:* ]] || continue
  cidrs+="${cidrs:+, }\"$ip/128\""
done < <(dig +short AAAA "$host")
[ -n "$cidrs" ] || die "$host löst zu keiner Adresse auf"

cat <<OUT

In deine Values-Datei übernehmen:

push:
  enabled: true
  secretName: $secret
  relayURL: $relay
networkPolicy:
  relayCIDRs: [$cidrs]   # dig +short $host

Dann: helm upgrade <release> deploy/helm/kube-pulse -n $ns -f <deine-values.yaml>
Prüfen: kubectl -n $ns logs -l app.kubernetes.io/name=kube-pulse --tail=-1 | grep -i "push relay"
        Eine Zeile "push relay not reachable" ohne spätere "reachable again" = Störung.
        Keine Zeile beweist noch nichts; sicher ist erst der Blick in die App (docs/deploy.md).
OUT
