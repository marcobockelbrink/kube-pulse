# kube-pulse.app an Umami anbinden – Kurzdesign

Stand: 17.12.2026

## Ziel
Marco will sehen, wie viele Leute die Webseite besuchen und wie oft sie auf den
App-Store- bzw. Google-Play-Link klicken. Die Zählung läuft über die vorhandene
Umami-Instanz (statistik.bockelbrink.net, Container `statistik-umami` auf dem
Hetzner-Server, derselbe Caddy wie kube-pulse.app). Die Datenschutzseite sagt
das ehrlich.

## Nicht-Ziele / Anti-Ziele
- Keine Cookies, kein Fingerprinting, keine Dritten, keine Logs im Caddy-Block.
- Kein eigenes oder Inline-JavaScript; CSP so eng wie möglich.
- Das Umami-Dashboard wird nicht über kube-pulse.app erreichbar.

## Ansätze
- **A (gewählt):** Skript und Zählung über die eigene Adresse
  `kube-pulse.app/statistik/*`, wie bei ki-espresso.de. Seite spricht nur mit sich
  selbst; CSP bleibt bei `'self'`.
- B: Skript direkt von statistik.bockelbrink.net – zweite Domain in CSP und
  Datenschutz, öfter von Werbeblockern gesperrt; kaum Vorteil.
- Verworfen: skriptlose Zählung über Umleitungslinks – Umami nimmt keine
  Caddy-Zählungen an, bräuchte Eigenbau.

## Umsetzung
- `site/caddy/kube-puls.caddy`: `handle_path /statistik/*`, nur `/script.js` und
  `/api/send` an `statistik-umami:3000`, sonst 404; `request_body max_size 16KB`;
  Rate-Limit für `POST /statistik/api/send` wie bei ki-espresso.de (falls das
  Modul im Caddy vorhanden ist – Caddy-Validierung entscheidet).
- CSP: `script-src 'self'; connect-src 'self'`, Rest unverändert.
- Jede HTML-Seite (DE/EN): `<script defer src="/statistik/script.js"
  data-website-id="…" data-host-url="/statistik" data-do-not-track="true"></script>`.
  `data-do-not-track` respektiert die Browser-Einstellung „Nicht verfolgen“.
- Store-Links: `data-umami-event="appstore"` bzw. `"google-play"` (Umami zählt die
  Klicks selbst).
- Neue Website „kube-pulse.app“ in Umami anlegen; Kennung in die Seiten.
- Datenschutz DE/EN: „keine Analyse“ ersetzen durch Abschnitt zur Besucherzählung:
  Umami auf eigenem Server bei Hetzner in Deutschland, ohne Cookies, ohne
  gespeicherte IP-Adresse; erfasst Seite, Herkunftsseite, Browser/Betriebssystem/
  Gerätetyp, Land, Store-Klicks; Zweck: Reichweite messen; Rechtsgrundlage
  berechtigtes Interesse (Art. 6 Abs. 1 lit. f DSGVO, § 25 Abs. 2 TDDDG ist nicht
  berührt, da nichts auf dem Gerät gespeichert wird); „Nicht verfolgen“ wird
  beachtet. Meta-Beschreibungen anpassen. „lädt nichts von Dritten“ bleibt.
- Tests: `site/tests` (Caddy-Validierung, check.sh, CSP-Stub) mitziehen; ein Test,
  dass jede Seite das Skript mit Website-ID trägt und die CSP `script-src 'self'`
  hat; Test, dass `/statistik/` andere Pfade nicht durchreicht (soweit die
  Caddy-Tests das abbilden).

## Dem Umsetzer überlassen
Genaue Formulierung der Datenschutztexte (ruhig, wie die übrigen Abschnitte),
Platzierung des Skript-Tags im `<head>`.
