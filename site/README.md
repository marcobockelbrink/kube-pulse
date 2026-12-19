# Website Kube Pulse – Ausrollen

Statische Seite unter `https://kube-pulse.app/` (die alte Adresse `kube-puls.bockelbrink.net`, `www.kube-pulse.app`, `kubepulse.app` und `www.kubepulse.app` leiten dauerhaft dorthin weiter). Quelle: `site/public/`,
Caddy-Block: `site/caddy/kube-puls.caddy`, Ausrollen: `site/deploy.sh`.

Die Seite läuft in einem **gemeinsamen** Produktions-Caddy (in Docker) neben
anderen Live-Seiten. Oberste Regel: Wir überschreiben nichts
von anderen, und andere überschreiben nichts von uns.

## Ziel einrichten (einmalig)

Server, Pfad und Containername stehen bewusst nicht im Repo. Das Skript liest
sie aus der lokalen Datei `site/deploy.env` (per `.gitignore` ausgeschlossen):

```sh
cp site/deploy.env.example site/deploy.env
chmod 600 site/deploy.env          # sonst verweigert das Skript die Datei
$EDITOR site/deploy.env            # KP_REMOTE, KP_BASE, KP_CONTAINER eintragen
```

- `KP_REMOTE`: SSH-Host-Alias (aus `~/.ssh/config`)
- `KP_BASE`: absoluter Pfad des Caddy-Konfigurationsordners auf dem Server
- `KP_CONTAINER`: Name des Caddy-Containers (`KP_CADDY` wird daraus
  `docker exec $KP_CONTAINER caddy`)

Die Datei wird nur gelesen, wenn sie eine normale Datei ist, dir gehört und
nicht für Gruppe oder Welt schreibbar ist. Schon gesetzte Umgebungsvariablen
gehen vor. Fehlt ein Wert, bricht das Skript mit einer Meldung ab.

## Ausrollen

Nur nach Marcos „roll aus“.

```sh
site/deploy.sh               # = --dry-run: zeigt, was passieren würde, ändert nichts
site/deploy.sh --apply       # rollt aus, fragt vorher nach (Antwort: yes)
site/deploy.sh --check       # prüft danach den Stand, ändert nichts (Exit 0 = alles gleich)
```

`--apply` ablaufend: Vorprüfung (inkl. `check.sh` und `caddy validate` der
*aktuellen* Konfiguration) → HTTP-Code aller Seiten im Caddyfile („vorher“) →
Rückfrage → Sicherung des Caddyfiles mit sha256 → `rsync` der Dateien →
`sites/kube-puls.caddy` schreiben → sha256 erneut prüfen und erst dann die
Import-Zeile anhängen → `caddy validate` → `caddy reload` → HTTP-Codes „nachher“
(jede Abweichung = Fehler) → Rauchtest der neuen Seite (6 Seiten HTTP 200 und
genau die CSP aus `site/caddy/kube-puls.caddy`, bis 60 s Wartezeit für das erste
Zertifikat).

`--check` warnt außerdem, wenn das Caddyfile oder eine `sites/*.caddy` eine
`log`-Direktive enthält (Datei:Zeile), denn die Datenschutzseite verspricht
keine Zugriffsprotokolle. Die Warnung ändert den Exit-Code nicht.

Exit-Codes: `0` ok · `1` abgebrochen (nichts geändert oder zurückgerollt) ·
`3` neue Seite antwortet nicht richtig, andere Seiten unverändert, Konfiguration
bleibt stehen (bewusst kein Abriss, Entscheidung von Hand) · `4` Rückrollen
unvollständig, Handarbeit nötig.

## Was das Skript anfasst – und was nicht

Basis auf dem Server: `KP_BASE` (im Container `/etc/caddy`, schreibgeschützt
eingehängt). Das ist ein Git-Checkout eines **anderen** Projekts.

Fasst an:
- `Caddyfile`: hängt einmalig `import sites/*.caddy` ans Ende (davor ein
  Zeilenumbruch, falls die Datei ohne endet). Nur wenn die Zeile fehlt und die
  Datei noch exakt die gesicherte sha256 hat. Keine bestehende Zeile ändert sich.
- `sites/kube-puls.caddy` (unser Block), `sites/Caddyfile.vor-kube-puls-<zeit>`
  (Sicherung), ggf. `sites/kube-puls.caddy.vor-<zeit>` (vorheriger Block).
- `kube-puls/` (unsere Dateien, `rsync --delete` nur innerhalb davon; das Ziel
  muss auf `/kube-puls/` enden, sonst Abbruch).
- `caddy validate` und `caddy reload` im Container. Kein Neustart.
- Eine SSH-Verbindung: Das Skript öffnet zu Beginn eine Master-Verbindung
  (`~/.ssh/cm-kp-%C`, ein Touch ID), alle Aufrufe inkl. `rsync` nutzen sie,
  am Ende wird sie geschlossen.

Fasst nicht an: alle anderen Dateien und Verzeichnisse dort, andere Seitenblöcke, den Container selbst, Git im anderen Repo
(es wird nichts committet). Das Skript bricht ab, falls `sites/` oder
`kube-puls/` dort von Git verfolgt werden.

## Rückrollen durch das Skript

Das Skript macht nur rückgängig, was **dieser** Lauf getan hat:
- Caddyfile: nur wenn es exakt „Sicherung + unsere Import-Zeile“ ist, wird es
  per `truncate` auf die alte Länge gekürzt und die sha256 geprüft. Hat jemand
  nach unserem Anhängen etwas geändert, bleibt die Datei unangetastet (Exit 4).
- `sites/kube-puls.caddy`: nur wenn dieser Lauf ihn geschrieben hat (entfernt
  bzw. Vorversion zurück).
- Reload: wenn einer versucht wurde (auch ein fehlgeschlagener).
- Weichen andere Seiten nach dem Reload ab, werden nur diese zweimal im
  Abstand von 5 s nachgeprüft; erst eine bleibende Abweichung löst das
  Rückrollen aus. Antworten Seiten schon vorher mit `000`, warnt das Skript,
  dass der Vergleich für sie schwach ist.

## Alte Sicherungen aufräumen

Jeder `--apply`-Lauf legt `sites/Caddyfile.vor-kube-puls-<zeit>` (und ggf.
`sites/kube-puls.caddy.vor-<zeit>`) an; das Skript löscht sie nie. Von Hand,
z. B. alles älter als 30 Tage:

```sh
cd "<KP_BASE>/sites"
find . -maxdepth 1 \( -name 'Caddyfile.vor-kube-puls-*' -o -name 'kube-puls.caddy.vor-*' \) -mtime +30 -print   # erst ansehen
find . -maxdepth 1 \( -name 'Caddyfile.vor-kube-puls-*' -o -name 'kube-puls.caddy.vor-*' \) -mtime +30 -delete  # dann löschen
```

## Verbleibendes Risiko

Die Import-Zeile steht in einem Checkout eines fremden Repos, aber nicht in
dessen Git. Ein `git checkout -- Caddyfile`, `git stash` oder `git reset --hard`
dort entfernt sie. Folge: Beim nächsten Reload ist **nur unsere** Seite weg,
andere Seiten sind nicht betroffen. `site/deploy.sh --check` zeigt das an
(`import line: MISSING`), ein erneutes `--apply` stellt es wieder her.
Dauerhafte Lösung: die Zeile `import sites/*.caddy` im anderen Projekt
committen. Das entscheidet Marco.

## Von Hand zurückrollen

Auf dem Server (`ssh <KP_REMOTE>`). `<zeit>` ist der Zeitstempel des Laufs, der
zurückgenommen werden soll (aus der Ausgabe oder `ls -t sites/*.vor-*`).
Niemals das Caddyfile neu schreiben oder aus der Sicherung kopieren: andere
könnten es inzwischen geändert haben.

```sh
cd "<KP_BASE>"
ls -l sites/kube-puls.caddy.vor-<zeit> 2>/dev/null
```

**Fall A – es gibt `sites/kube-puls.caddy.vor-<zeit>`** (es gab schon einen
früheren Stand): diesen Block zurückholen. Die Import-Zeile stammt dann aus
einem früheren Lauf und bleibt stehen.

```sh
cp -p sites/kube-puls.caddy.vor-<zeit> sites/.kube-puls.caddy.tmp
mv -f sites/.kube-puls.caddy.tmp sites/kube-puls.caddy
```

**Fall B – keine solche Datei** (erstes Ausrollen): Block entfernen und die
angehängte Import-Zeile per `truncate` abschneiden – nur wenn das Caddyfile
genau „Sicherung + unsere Zeile“ ist.

```sh
rm sites/kube-puls.caddy
b=sites/Caddyfile.vor-kube-puls-<zeit>
n=$(wc -c < "$b" | tr -d ' ')                          # Größe vor dem Anhängen
head -c "$n" Caddyfile | sha256sum; sha256sum < "$b"  # beide gleich?
tail -c +"$((n + 1))" Caddyfile | od -c               # Rest nur: (\n) import sites/*.caddy \n ?
# Nur wenn beides stimmt:
truncate -s "$n" Caddyfile
sha256sum < Caddyfile; sha256sum < "$b"               # jetzt gleich
```

Stimmt eine der beiden Prüfungen nicht, hat jemand nach uns etwas geändert:
das Caddyfile **nicht** anfassen und mit den Verantwortlichen des anderen
Projekts klären.

**Dann (beide Fälle): erst prüfen, nur bei Erfolg neu laden.**

```sh
docker exec "<KP_CONTAINER>" caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile \
  && docker exec "<KP_CONTAINER>" caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile
# Optional, nur Fall B: unsere Dateien löschen (ohne Block nicht ausgeliefert)
rm -r kube-puls
```

## Tests

```sh
bash site/tests/deploy_test.sh    # lokal, Fake-Server im Temp-Verzeichnis, Stubs für caddy/curl, kein SSH
bash site/tests/caddy_validate.sh # echter caddy:2.11.9 per Docker, mit site/caddy/sicherheitskopfzeilen.caddy.example
bash site/tests/check_test.sh     # Seitenprüfer
shellcheck site/*.sh site/tests/*.sh site/tests/stubs/*
```

---

## English summary

Static site for `kube-pulse.app` (the old `kube-puls.bockelbrink.net`, `www.kube-pulse.app`, `kubepulse.app` and `www.kubepulse.app` redirect there permanently), served by a **shared** production
Caddy (in Docker) next to other live sites. The target (ssh alias, config dir,
container name) is not in the repo: copy `site/deploy.env.example` to the
gitignored `site/deploy.env`, fill it in and `chmod 600` it; the script refuses
a group- or world-writable file and refuses to run without a target. Deploy with `site/deploy.sh` (default dry-run),
then `--apply`, then `--check`. The script only appends `import sites/*.caddy`
to the shared Caddyfile (once, guarded by a sha256 check), and otherwise writes
only `sites/kube-puls.caddy`, its backups under `sites/`, and `kube-puls/`
(`rsync --delete` scoped there). It validates, reloads (no restart), compares
the HTTP codes of all other sites before/after and rolls back on any
difference. A failing smoke test of the new site alone does not tear anything
down (exit 3; operator decides). The smoke test requires exactly the CSP from
`site/caddy/kube-puls.caddy`; `--check` also warns about any `log` directive
(the privacy page promises no access logs). Remaining risk: the import line lives
uncommitted in another repo's checkout, so a `git checkout -- Caddyfile` there
drops our site (only ours) on the next reload; the fix is to commit the line
in that repo, which is Marco's call. Manual rollback: if `sites/kube-puls.caddy.vor-<time>`
exists, copy it back (the import line stays); otherwise remove
`sites/kube-puls.caddy` and `truncate` the Caddyfile back to the backup's size,
only after checking that it is exactly backup + our line (never rewrite the
file). Then `caddy validate`, and reload only if that succeeds. The script's own rollback
only undoes what that run did (truncate our append if the file is exactly
backup + our line; block only if written by that run; reload if one was
attempted). Backups accumulate under `sites/`; clean up old ones by hand
(`find … -mtime +30 -delete`, see above). One SSH master connection
(`~/.ssh/cm-kp-%C`) is opened per run and closed at the end.

## QR-Codes

`public/assets/qr/*.svg` zeigen die Links zum App Store, zu TestFlight und zum Android-Test. Ändert sich ein Link, neu erzeugen
(Stil als Attribut, damit die CSP `style-src 'self'` nicht stört):

```sh
qrencode -t svg --svg-path -m 4 -l M -o public/assets/qr/appstore.svg "https://apps.apple.com/app/kube-puls/id6844105474"
qrencode -t svg --svg-path -m 4 -l M -o public/assets/qr/testflight.svg "https://testflight.apple.com/join/3pMTPp48"
qrencode -t svg --svg-path -m 4 -l M -o public/assets/qr/android-test.svg "https://play.google.com/apps/testing/io.github.marcobockelbrink.kubepulse"
sed -i '' 's/style="stroke:#000000"/stroke="#000000"/' public/assets/qr/*.svg
```

## Besucherzählung (Umami)

Jede Seite lädt im `<head>` genau dieses Tag (Website „kube-pulse.app“ in der Umami-Instanz
statistik.bockelbrink.net):

```html
<script defer src="/statistik/script.js" data-website-id="c8191499-b332-4e68-b94e-b1ba174f9ab8" data-host-url="/statistik" data-do-not-track="true"></script>
```

Caddy reicht unter `/statistik/` nur `script.js` und `api/send` an `statistik-umami:3000` durch, alles
andere ist 404; die CSP bleibt bei `'self'`. Links zum App Store und zu Google Play tragen
`data-umami-event="appstore"` bzw. `"google-play"` (Teilnahme am Test) und `"google-play-install"` (Store-Eintrag). `check.sh` meldet Seiten ohne das Tag, jedes andere
Skript und Store-Links ohne Ereignis. Neue Seiten brauchen das Tag; der Abschnitt „Besucherzählung“
in der Datenschutzerklärung (DE/EN) beschreibt, was gezählt wird.

Kopfzeilen, mit denen ein Besucher eine andere IP-Adresse oder ein anderes Land vortäuschen könnte
(`X-Real-IP`, `Forwarded`, `CF-*`, `X-Vercel-*`, `CloudFront-*`, `EO-*` u. a.), entfernt Caddy vor
dem Weiterreichen. `True-Client-IP` (liest Umami als Erstes) und `X-Forwarded-For` setzt Caddy
selbst auf die Adresse, die es gesehen hat. Nicht abgedeckt: Umami nimmt auch ein Feld `ip` im
JSON von `api/send` an; damit lassen sich Zählungen weiter verfälschen (hingenommen, die
Website-ID ist ohnehin öffentlich). Wie sich der Block wirklich
verhält (Erlaubnisliste, Pfad-Tricks, Kopfzeilen), prüft `tests/statistik_proxy_test.sh` mit dem
Caddy-Image des Servers und einem Echo-Dienst statt Umami (braucht Docker).
