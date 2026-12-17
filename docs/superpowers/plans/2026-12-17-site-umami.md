# kube-pulse.app an Umami – Umsetzungsplan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Besuche und Store-Klicks auf kube-pulse.app mit der vorhandenen Umami-Instanz zählen, Datenschutz ehrlich ergänzen.

**Architecture:** Caddy reicht `/statistik/script.js` und `/statistik/api/send` an `statistik-umami:3000` durch (wie ki-espresso.de). Jede Seite lädt das Skript von der eigenen Adresse; Store-Links tragen `data-umami-event`.

**Tech Stack:** statisches HTML, Caddy 2.11.9, Bash-Tests (`site/tests`).

**Spec:** `docs/superpowers/specs/2026-12-17-site-umami-design.md`

## Global Constraints
- Website-ID: `c8191499-b332-4e68-b94e-b1ba174f9ab8`
- Skript-Tag exakt: `<script defer src="/statistik/script.js" data-website-id="c8191499-b332-4e68-b94e-b1ba174f9ab8" data-host-url="/statistik" data-do-not-track="true"></script>`
- CSP exakt: `default-src 'self'; img-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'`
- Ereignisnamen: `appstore`, `google-play`
- Kein `log` im Caddy-Block, kein Inline-Skript, keine externe Quelle.

## Review Focus
- Weiteres `<script>` (inline oder anderer Pfad) rutscht durch → check.sh muss es weiter melden.
- `/statistik/` liefert das Dashboard oder `/api/auth/login` aus → Block muss alles außer den zwei Pfaden mit 404 beantworten.
- Neue Seite ohne Skript-Tag → check.sh meldet „missing statistics script“.
- Store-Link ohne Ereignis → check.sh meldet Store-Links ohne `data-umami-event`.
- Rate-Limit: das Caddy-Image der lokalen Validierung (caddy:2.11.9 ohne Module) kennt `rate_limit` nicht; daher im kube-pulse-Block kein Rate-Limit, nur `max_size 16KB` (bewusste Abweichung von ki-espresso, im Block kommentiert).

---

### Task 1: check.sh kennt das Statistik-Skript

**Files:** Modify `site/check.sh`; Test `site/tests/check_test.sh`, neue Fixtures `site/tests/fixtures/{other-script,no-stats,store-no-event}`; `ok`-Fixture bekommt Skript-Tag.

- [ ] Step 1: Tests in `check_test.sh`: `run ok 0 ""` (Fixture mit exaktem Tag), `run other-script 1 "script element"` (zusätzlich `<script>alert(1)</script>`), `run no-stats 1 "missing statistics script"`, `run store-no-event 1 "store link without data-umami-event"`.
- [ ] Step 2: `bash site/tests/check_test.sh` → FAIL bei ok/no-stats/store-no-event.
- [ ] Step 3: check.sh: das exakte Skript-Tag (Global Constraints) vor der `<script`-Prüfung aus `content` entfernen; fehlt es, „missing statistics script“ melden; jedes `<a … href="https://apps.apple.com/…|https://play.google.com/…">` ohne `data-umami-event=` melden.
- [ ] Step 4: Test grün.

### Task 2: Seiten, CSP, Caddy

**Files:** alle 8 `site/public/**/index.html`, `site/caddy/kube-puls.caddy`, `site/tests/deploy_test.sh:13` (CSP_LITERAL).

- [ ] Step 1: `CSP_LITERAL` in deploy_test.sh auf neue CSP; neuer Test `t_stats` prüft im Block: `handle_path /statistik/*`, `not path /script.js /api/send`, `respond @fremd 404`, `max_size 16KB`, `reverse_proxy statistik-umami:3000`, kein `log`.
- [ ] Step 2: `bash site/tests/deploy_test.sh` und `bash site/check.sh` → FAIL (CSP, t_stats, fehlende Skripte, Store-Links).
- [ ] Step 3: Block und CSP anpassen; Skript-Tag in jeden `<head>`; `data-umami-event` an die 4 Store-Links.
- [ ] Step 4: `check_test.sh`, `deploy_test.sh`, `check.sh`, `caddy_validate.sh` grün.

### Task 3: Datenschutz DE/EN

**Files:** `site/public/datenschutz/index.html`, `site/public/en/privacy/index.html`.

- [ ] „keine Analyse und kein Tracking“ und Meta-Beschreibung ersetzen; Abschnitt „Besucherzählung“ / „Visitor statistics“ nach Spec (Umami, eigener Server Hetzner DE, keine Cookies, keine gespeicherte IP, was erfasst wird, Zweck, Art. 6 Abs. 1 lit. f DSGVO, Nicht-verfolgen). App-Abschnitt „keine Analyse“ bleibt (gilt für die App).
- [ ] `check.sh` grün; Commit `feat(site): Besucherzählung mit Umami`.
