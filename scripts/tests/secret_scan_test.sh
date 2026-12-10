#!/usr/bin/env bash
# Tests für den Geheimnis-Schutz: Commit-Haken (.githooks/pre-commit),
# .gitignore für Schlüsseldateien und den Historien-Scan (scripts/secret-scan.sh).
# Läuft in Wegwerf-Repos unter mktemp; das echte Repo wird nicht verändert.
set -uo pipefail

root="$(cd "$(dirname "$0")/../.." && pwd)"
fails=0
pass() { echo "ok   - $1"; }
fail() { echo "FAIL - $1"; fails=$((fails + 1)); }

# Ein erfundener, aber nach Gitleaks-Regeln echt aussehender Schlüssel.
# Zur Laufzeit zusammengesetzt, damit diese Datei selbst nicht anschlägt.
fake_secret() { printf 'aws_secret_access_key = "%s%s"\n' "wJalrXUtnFEMI/K7MDENG/bPxRfiCY" "EXAMPLEKEY7Qz3"; }
fake_aws_id() { printf 'aws_access_key_id = "%s%s"\n' "AKIA" "Z7Q3XK4LMN2PQRST"; }

new_repo() {
  local d
  d="$(mktemp -d)"
  git -C "$d" init -q
  git -C "$d" config user.email test@example.invalid
  git -C "$d" config user.name test
  git -C "$d" config commit.gpgsign false
  mkdir -p "$d/.githooks"
  cp "$root/.githooks/pre-commit" "$d/.githooks/pre-commit" 2>/dev/null || true
  cp "$root/.gitignore" "$d/.gitignore" 2>/dev/null || true
  git -C "$d" config core.hooksPath .githooks
  echo "$d"
}

# 1. Der Haken blockiert einen Commit mit einem Schlüssel.
d="$(new_repo)"
{ fake_aws_id; fake_secret; } > "$d/config.txt"
git -C "$d" add config.txt
if git -C "$d" commit -q -m "add config" >/dev/null 2>&1; then
  fail "pre-commit blocks a staged secret"
else
  pass "pre-commit blocks a staged secret"
fi
rm -rf "$d"

# 2. Der Haken lässt harmlose Commits durch.
d="$(new_repo)"
echo "hello" > "$d/readme.txt"
git -C "$d" add readme.txt .githooks .gitignore
if git -C "$d" commit -q -m "harmless" >/dev/null 2>&1; then
  pass "pre-commit allows a clean commit"
else
  fail "pre-commit allows a clean commit"
fi
rm -rf "$d"

# 3. Der Haken gibt den Schlüssel nicht im Klartext aus.
d="$(new_repo)"
{ fake_aws_id; fake_secret; } > "$d/config.txt"
git -C "$d" add config.txt
out="$(git -C "$d" commit -q -m "add config" 2>&1 || true)"
if grep -q "EXAMPLEKEY7Qz3\|Z7Q3XK4LMN2PQRST" <<<"$out"; then
  fail "pre-commit output is redacted"
else
  pass "pre-commit output is redacted"
fi
rm -rf "$d"

# 4. Schlüsseldateien beider Apps sind von Git ausgeschlossen.
d="$(new_repo)"
for f in upload.p12 release.jks debug.keystore AuthKey_ABC.p8 dist.mobileprovision \
         google-services.json GoogleService-Info.plist apps/ios/x/GoogleService-Info.plist; do
  mkdir -p "$d/$(dirname "$f")"
  : > "$d/$f"
  if git -C "$d" check-ignore -q "$f"; then
    pass "ignored: $f"
  else
    fail "ignored: $f"
  fi
done
rm -rf "$d"

# 5. Der Historien-Scan schlägt bei einem Schlüssel an und ist sonst still.
if [ -x "$root/scripts/secret-scan.sh" ]; then
  d="$(new_repo)"
  git -C "$d" config core.hooksPath /dev/null
  echo "hello" > "$d/a.txt"; git -C "$d" add a.txt; git -C "$d" commit -q -m clean
  if (cd "$d" && "$root/scripts/secret-scan.sh" >/dev/null 2>&1); then
    pass "history scan passes a clean repo"
  else
    fail "history scan passes a clean repo"
  fi
  { fake_aws_id; fake_secret; } > "$d/b.txt"; git -C "$d" add b.txt; git -C "$d" commit -q -m leak
  if (cd "$d" && "$root/scripts/secret-scan.sh" >/dev/null 2>&1); then
    fail "history scan fails on a committed secret"
  else
    pass "history scan fails on a committed secret"
  fi
  rm -rf "$d"
else
  fail "scripts/secret-scan.sh exists and is executable"
fi

echo
if [ "$fails" -eq 0 ]; then echo "all secret-scan tests passed"; else echo "$fails test(s) failed"; fi
[ "$fails" -eq 0 ]
