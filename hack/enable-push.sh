#!/usr/bin/env bash
# Prepares push notifications for a cluster (docs/deploy.md,
# section "Push notifications"):
#   1. checks that the relay is reachable,
#   2. creates the Secret with the push key (if it is missing; the key
#      is never shown),
#   3. prints the lines for the values file (with the addresses of the relay
#      for the NetworkPolicy).
# The script changes nothing else: you run "helm upgrade" yourself afterwards.
#
#   hack/enable-push.sh --context <context> [--kubeconfig <file>]
#                       [--namespace kube-pulse] [--secret kube-pulse-push]
#                       [--relay-url https://api.kube-puls.bockelbrink.net]
#
# --context is required: the script never silently uses the active context.
set -euo pipefail
umask 077

ctx="" kc="" ns=kube-pulse secret=kube-pulse-push relay=https://api.kube-puls.bockelbrink.net

usage() { sed -n '2,15p' "$0" | sed 's/^# \{0,1\}//' >&2; exit 2; }
die() { echo "Error: $*" >&2; exit 1; }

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
  || die "--relay-url must be https://<host>, without port and path"
[[ $ns =~ ^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$ ]] || die "--namespace invalid"
[[ $secret =~ ^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$ ]] || die "--secret invalid"
host=${relay#https://}

k() { kubectl ${kc:+--kubeconfig "$kc"} --context "$ctx" "$@"; }

for tool in kubectl openssl curl dig; do
  command -v "$tool" >/dev/null || die "$tool is missing"
done

# 1. Relay reachable? Without the relay no notification ever arrives.
#    Checked (and resolved below) from this machine, not from the
#    cluster; with split DNS the addresses there may differ.
if ! curl -fsS -m 10 -o /dev/null "$relay/healthz"; then
  die "The relay $relay does not answer on /healthz. Fix the relay first (docs/relay.md); nothing was changed in the cluster."
fi
echo "Relay reachable: $relay"

# 2. Secret with the push key (64 hex characters). An existing one stays,
#    otherwise all phones would have to register for push again. "create" (not
#    "apply") never replaces an existing Secret; a read error aborts
#    instead of counting as "missing". The key goes through stdin, not through
#    the arguments (there other local users could see it in "ps").
k get namespace "$ns" >/dev/null \
  || die "Namespace $ns in context $ctx not readable (see the message above)"
found=$(k -n "$ns" get secret "$secret" --ignore-not-found -o name)
if [ -n "$found" ]; then
  len=$(k -n "$ns" get secret "$secret" -o go-template='{{len (index .data "push_key")}}' 2>/dev/null || true)
  [ "$len" = 88 ] || die "Secret $ns/$secret exists, but without a valid key push_key (64 hex characters). Nothing changed."
  echo "Secret $ns/$secret already exists – unchanged."
else
  key=$(openssl rand -hex 32)
  [[ $key =~ ^[0-9a-f]{64}$ ]] || die "openssl returned no key"
  printf %s "$key" | k -n "$ns" create secret generic "$secret" --from-file=push_key=/dev/stdin >/dev/null
  unset key
  echo "Secret $ns/$secret created."
fi

# 3. Addresses of the relay for the NetworkPolicy.
cidrs=""
while read -r ip; do
  [[ $ip =~ ^[0-9]{1,3}(\.[0-9]{1,3}){3}$ ]] || continue
  cidrs+="${cidrs:+, }\"$ip/32\""
done < <(dig +short A "$host")
while read -r ip; do
  [[ $ip =~ ^[0-9A-Fa-f:]+$ && $ip == *:* ]] || continue
  cidrs+="${cidrs:+, }\"$ip/128\""
done < <(dig +short AAAA "$host")
[ -n "$cidrs" ] || die "$host does not resolve to any address"

cat <<OUT

Add this to your values file:

push:
  enabled: true
  secretName: $secret
  relayURL: $relay
networkPolicy:
  relayCIDRs: [$cidrs]   # dig +short $host

Then: helm upgrade <release> deploy/helm/kube-pulse -n $ns -f <your-values.yaml>
Check: kubectl -n $ns logs -l app.kubernetes.io/name=kube-pulse --tail=-1 | grep -i "push relay"
        A line "push relay not reachable" without a later "reachable again" = problem.
        No line proves nothing yet; only a look into the app is conclusive (docs/deploy.md).
OUT
