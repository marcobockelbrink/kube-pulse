# Website kube-puls.bockelbrink.net, README und Architektur-Dokument – Design

Stand: 2026-12-08 · Branch `feat/website`

## Absicht und Warum

Kube Puls (iOS-App) geht demnächst in den App Store. Apple verlangt dafür eine
**Datenschutz-URL** und eine **Support-URL**, und Marco möchte eine schicke Seite,
die zwei Gruppen bedient:

1. **App-Store-Besucher** (zuerst): verstehen in Sekunden, was die App zeigt
   (Ampel für Kubernetes-Cluster), und vertrauen ihr (rein lesend, Sicherheit).
2. **Admins** (danach): finden eine kleine Anleitung, wie sie den Agenten in ihrem
   Cluster aufsetzen und den Cluster in die App holen.

Dazu im öffentlichen Repo: eine **erweiterte README** mit allen wichtigen
Informationen und ein **Architektur-Dokument**.

## Ziele

- Statische Seite unter `https://kube-puls.bockelbrink.net`, Deutsch und Englisch.
- Gestaltung **Richtung C „Kubernetes-Blau“** (von Marco gewählt): blauer Kopfbereich
  in `#326ce5` mit Icon, Titel „Der Puls deiner Kubernetes-Cluster“, Knöpfe App Store
  und GitHub, iPhone-Bild ragt in den weißen Bereich, darunter früh „So funktioniert's“
  in drei Schritten und ein Code-Block.
- Unterseiten: Datenschutz (`/datenschutz/`, `/en/privacy/`), Support (Abschnitt bzw.
  Seite mit Kontakt über GitHub-Issues), Anleitung für Admins (kurz, verweist für
  Details auf `docs/deploy.md` im Repo).
- Impressum: Link auf `https://bockelbrink.net/impressum/` (Marcos Entscheidung).
- Echte Screenshots aus der App (Simulator, Demo-Modus `-KPDemo …`), dieselben
  Bilder in passenden Größen auch als **App-Store-Screenshots** im gleichen Stil.
- README erweitert (de + en), neues `docs/architecture.md` (de + en).

## Nicht-Ziele

- Kein CMS, kein Build-Schritt mit Node/Framework, kein JavaScript außer einem
  winzigen Sprachumschalter (falls überhaupt nötig – Links genügen).
- Kein Tracking, keine Cookies, keine externen Schriften/CDNs (passt zum
  Datenschutzversprechen „keine Analyse“).
- Keine Änderungen am fremden Repo, dessen Checkout die Caddy-Konfiguration ist
  (tabu); keine Änderung an anderen Caddy-Blöcken.

## Anti-Ziele (Misserfolg, auch wenn es „läuft“)

- Eine andere Seite auf dem Server ist danach nicht erreichbar oder verhält sich anders.
- Die Seite verspricht Sicherheit, die die App nicht hält (Texte müssen denselben
  geprüften Aussagen folgen wie `apps/ios/AppStore/*`, z. B. DPoP nur „wenn der
  Anmeldedienst es unterstützt“).
- Die Seite lädt Dritt-Ressourcen (Fonts, Analytics) und widerspricht damit dem
  eigenen Datenschutztext.

## Rahmenbedingungen

- Ein gemeinsam genutzter Server; DNS `kube-puls.bockelbrink.net` zeigt bereits
  dorthin (A + AAAA).
- Reverse-Proxy: ein gemeinsamer Caddy in Docker. Sein Konfigurationsordner ist
  der Git-Checkout eines anderen Projekts und read-only nach `/etc/caddy`
  eingehängt. Das Snippet `sicherheitskopfzeilen` existiert dort und wird importiert.
- Zugang per SSH, Schlüssel in der Secure Enclave (Touch ID je Verbindung).
  Host, Pfad und Containername stehen nicht im Repo, sondern lokal in
  `site/deploy.env` (siehe `site/deploy.env.example`).
- Repo `marcobockelbrink/kube-pulse` ist öffentlich und wird verlinkt.
- App ist noch nicht im Store: der App-Store-Knopf zeigt bis zur Freigabe
  „Bald im App Store“ / "Coming soon to the App Store" (ohne Link).

## Ansätze (Auslieferung)

| | Ansatz | Abwägung |
|---|---|---|
| **A (gewählt)** | Statische Dateien per `rsync` nach `caddy-conf/kube-puls/` (bereits im Container sichtbar), ein neuer Caddy-Block, `caddy validate` + `caddy reload` | Wie die anderen Seiten; kein Container-Neustart, keine neue Einbindung. Risiko: Block ist lokale Änderung im fremden Checkout und könnte bei `git pull/checkout` dort verloren gehen. |
| B | Eigener kleiner Webserver-Container, Caddy proxyt dorthin | Sauber getrennt, aber Caddy-Block trotzdem nötig, mehr bewegliche Teile für eine statische Seite. |

Marco hat **A** gewählt.

## Gestaltung (entschieden)

Richtung C aus dem Entwurf: Kubernetes-Blau `#326ce5`, weiße Flächen, dunkler
Code-Block `#0f172a`, Ampelfarben aus der App (`#30d158`, `#ffd60a`, `#ff453a`,
grau `#8e8e93`), Systemschrift (`-apple-system, system-ui`). Hell; Dark Mode per
`prefers-color-scheme` als Builder-Entscheidung.

Aufbau Startseite:
1. Kopf (blau): Icon + „Kube Puls“, Überschrift, ein Satz, Knöpfe App Store (bis zur
   Freigabe „Bald“) und GitHub.
2. iPhone-Screenshots (Übersicht + Detail/Verlauf) überlappen den Kopf.
3. Drei Ampel-Erklärungen (Grün/Gelb/Rot, plus Grau = keine frischen Daten).
4. Sicherheit: rein lesend, Secure Enclave, mTLS + Pinning, DPoP (mit Einschränkung),
   Face ID, kein Tracking.
5. Für Admins: „So funktioniert's“ in 3 Schritten (Helm installieren → Anmeldedienst
   eintragen → `kubepulse setup-link` + QR scannen), Code-Block, Link auf
   `docs/deploy.md`.
6. Fuß: Datenschutz, Support, Impressum (extern), GitHub, Sprache.

## Inhalte und Quellen

- Texte: aus `apps/ios/AppStore/{de-DE,en-US}/description.txt` und `privacy.md`
  (bereits geprüft) – nicht neu erfinden, höchstens kürzen.
- Anleitung: aus `docs/deploy.md` und `docs/app-ios.md`, Befehle exakt so, wie sie
  dort stehen.
- Screenshots: Simulator iPhone 17 Pro Max (6,9″) im Demo-Modus, Szenarien
  `green`, `mixed`, Detail via `-KPDemoOpen`, Verlauf; hell. Für die Seite verkleinert
  (WebP/PNG), für den App Store in 1320×2868 mit kurzer Überschrift im Stil C.

## Repo-Struktur

- `site/` – Quelle der Seite: `index.html`, `en/index.html`, `datenschutz/index.html`,
  `en/privacy/index.html`, `support`-Abschnitt, `assets/` (CSS, Bilder, Icon, Favicon).
- `site/Caddyfile.snippet` – der Block für den Server, im Repo prüfbar.
- `site/deploy.sh` – `rsync` + Anzeige des Ablaufs; schreibt nichts ohne Bestätigung.
- `apps/ios/AppStore/screenshots/` – App-Store-Bilder.
- `README.md` erweitert, `docs/architecture.md` neu.

## Caddy-Block (Vorschlag)

```
kube-puls.bockelbrink.net {
	import sicherheitskopfzeilen
	root * /etc/caddy/kube-puls
	encode zstd gzip
	file_server
}
```

Ob `sicherheitskopfzeilen` eine CSP setzt, die zur Seite passt, prüft der Builder;
sonst eine eigene strikte CSP (`default-src 'self'`) nur in diesem Block.

## Ausrollen – Schutz der anderen Seiten (Pflicht)

Erst nach Marcos „roll aus“:
1. Liste aller Hostnamen aus dem Caddyfile, je `curl -sS -o /dev/null -w '%{http_code}'`
   → Vorher-Liste.
2. Sicherung: `Caddyfile` → `Caddyfile.vor-kube-puls-<datum>` (gleicher Ordner).
3. Dateien per `rsync` nach `caddy-conf/kube-puls/`.
4. Block **anhängen** (keine bestehende Zeile ändern), `docker exec <container>
   caddy validate --config /etc/caddy/Caddyfile`.
5. Nur bei Erfolg `caddy reload` (kein Neustart).
6. Nachher-Liste wie in 1; jede Abweichung → Sicherung zurück + reload.
7. Neue Seite prüfen: HTTPS-Zertifikat, Kopfzeilen, beide Sprachen, Datenschutz.

## Architektur-Dokument (`docs/architecture.md`)

Bestandteile (Agent, CLI `kubepulse`, iOS-App, Anmeldedienst), Datenflüsse
(Pulse, Watch, Events, Enrollment), Vertrauensgrenzen und Schlüssel
(Server-CA, Enrollment-CA, Geräteschlüssel in Secure Enclave, DPoP), RBAC des Agenten
(Pods/Nodes nur get/list/watch, dazu create auf subjectaccessreviews für die RBAC-Prüfung der Aufrufer), HA ohne Leader, Grenzen/Limits; ein Diagramm (Mermaid);
Verweise auf ADR-001…004 und `docs/security-grpc.md`. Deutsch und Englisch.

## README

Neu gegliedert: Was ist kube-pulse/Kube Puls (Screenshot), Bestandteile, Schnellstart
(Helm), App, Sicherheit in Kürze, Dokumentation (Links), Entwicklung (Build & run,
Konfiguration wie bisher), Status/Meilensteine (gekürzt), Lizenz. Deutsch und Englisch.

## Klärungen nach Builder-Check (Entscheidungen von Claude, von Marco prüfbar)

1. **Datenschutz der Webseite:** Die Seite `/datenschutz/` hat zwei Teile: (a) die
   Webseite selbst, (b) die App (Text aus `privacy.md`). Belegter Stand zur Webseite:
   Das Caddyfile hat keine `log`-Direktive, Caddy schreibt also keine Zugriffsprotokolle.
   Die IP-Adresse wird nur zur Auslieferung verarbeitet, es gibt keine Cookies,
   keine Dritt-Ressourcen und keine Analyse. Hosting: Hetzner, Deutschland.
   Verantwortlicher: Verweis auf das Impressum `bockelbrink.net/impressum/`. Keine
   Aussage zu Verträgen mit Hetzner, solange sie nicht belegt ist.
2. **CSP:** Das Snippet `sicherheitskopfzeilen` setzt HSTS, nosniff, X-Frame-Options
   DENY und Permissions-Policy, aber **keine CSP**. Der neue Block setzt zusätzlich
   `Content-Security-Policy "default-src 'self'; img-src 'self'; style-src 'self';
   script-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'"`.
   Die Seite kommt deshalb ohne Inline-CSS, Inline-Skript und `data:`-URIs aus.
3. **App-Store-Screenshots:** 4 Bilder je Sprache, also 8 insgesamt: Übersicht
   gemischt, Detail mit gelbem Cluster, Verlauf, Sicherheit/Anmeldung oder Übersicht
   grün. Format 1320×2868. Der Rahmen mit Überschrift ist eine HTML-Vorlage in
   `apps/ios/AppStore/screenshots/frame/`, die per Headless-Chrome
   (`--screenshot`) gerendert wird. Ein Skript `render.sh` macht das
   reproduzierbar. Die Rohbilder kommen per `xcrun simctl io booted screenshot` aus
   dem Demo-Modus. Für den Verlauf bekommt `Demo.swift` bei Bedarf eine kleine,
   nur in DEBUG enthaltene Startoption `-KPDemoLog` (Release unverändert).
4. **Helm-Anleitung:** genau wie in `docs/deploy.md`: Chart aus dem Repo-Checkout
   (`deploy/helm/kube-pulse`), Image von GHCR. Setup-Link-Beispiel aus
   `docs/app-ios.md` (Produktivvariante, nicht das Dev-LAN-Beispiel). Ein OCI-Chart
   ist nicht Teil dieser Arbeit.
5. **Support:** eigene Seiten `/support/` und `/en/support/`. Fehler und Fragen gehen
   über GitHub-Issues, Sicherheitslücken über GitHub „Report a vulnerability“
   (private vulnerability reporting, falls im Repo aktiv, sonst Hinweis auf
   `SECURITY.md`). Die Support-URL für Apple ist `https://kube-puls.bockelbrink.net/support/`.
6. **Sprachen/URLs:** Deutsch unter `/`, Englisch unter `/en/`, keine automatische
   Umleitung. `hreflang`-Links, `robots.txt` (alles erlaubt) und eine einfache
   `sitemap.xml`.
7. **`site/deploy.sh`:** setzt das ganze Schutzverfahren (Schritte 1–7) mit
   Rückfragen um und nutzt eine SSH-Verbindung (ControlMaster, also eine Touch ID).
   `--dry-run` zeigt alles, ohne zu schreiben. Das Risiko „fremder Checkout“ bleibt:
   Es steht im Skript und in `docs/` und wird Marco gemeldet. Den Block im
   anderen Projekt zu übernehmen ist Marcos Sache.

## Dem Builder überlassen

- Genaue CSS-Umsetzung, Dark Mode, Bildformate und -größen.
- Ob der Sprachumschalter Link-basiert ist (bevorzugt, ohne JS).
- Formulierung der Überschriften auf den App-Store-Screenshots (kurz, de + en).
