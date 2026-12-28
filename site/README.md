# Kube Pulse website – deployment

**English** · [Deutsch](README.de.md)

Static site at `https://kube-pulse.app/` (the old address `kube-puls.bockelbrink.net`, `www.kube-pulse.app`, `kubepulse.app` and `www.kubepulse.app` redirect there permanently). Source: `site/public/`,
Caddy block: `site/caddy/kube-puls.caddy`, deployment: `site/deploy.sh`.

The site runs in a **shared** production Caddy (in Docker) next to other live
sites. The first rule: we overwrite nothing that belongs to others, and others
overwrite nothing of ours.

Our blocks need two things from the shared Caddyfile before a rollout: the named route `geosperre` (403 for some
countries and for typical scanner paths; website and relay) and the snippet `sicherheitskopfzeilen` (website only).
If one is missing, `caddy validate` fails and the script restores the previous block; pages already copied stay. Redirects belong in a `handle`: a bare `redir`
answers before `geosperre`.

## Set up the target (once)

Server, path and container name are deliberately not in the repository. The
script reads them from the local file `site/deploy.env` (excluded via `.gitignore`):

```sh
cp site/deploy.env.example site/deploy.env
chmod 600 site/deploy.env          # otherwise the script refuses the file
$EDITOR site/deploy.env            # fill in KP_REMOTE, KP_BASE, KP_CONTAINER
```

- `KP_REMOTE`: SSH host alias (from `~/.ssh/config`)
- `KP_BASE`: absolute path of the Caddy configuration directory on the server
- `KP_CONTAINER`: name of the Caddy container (`KP_CADDY` is derived from it:
  `docker exec $KP_CONTAINER caddy`)

The file is read only if it is a regular file, belongs to you and is not
writable by group or world. Environment variables that are already set take
precedence. If a value is missing, the script stops with a message.

## Deploy

Only after Marco says "roll aus" (deploy).

```sh
site/deploy.sh               # = --dry-run: shows what would happen, changes nothing
site/deploy.sh --apply       # deploys, asks first (answer: yes)
site/deploy.sh --check       # checks the state afterwards, changes nothing (exit 0 = all in sync)
```

What `--apply` does, in order: preliminary checks (including `check.sh` and
`caddy validate` of the *current* configuration) → HTTP code of all sites in the
Caddyfile ("before") → confirmation prompt → backup of the Caddyfile with sha256 →
`rsync` of the files → write `sites/kube-puls.caddy` → check the sha256 again and
only then append the import line → `caddy validate` → `caddy reload` → HTTP codes
"after" (any difference = error) → smoke test of the new site (6 pages HTTP 200, `/`
without a language 302, `/?lang=de` 301 and exactly the CSP from `site/caddy/kube-puls.caddy`, waiting up to 60 s for the first
certificate) → only then remove pages that the new version no longer has.

`--check` also warns if the Caddyfile or a `sites/*.caddy` contains a `log`
directive (file:line), because the privacy page promises no access logs. The
warning does not change the exit code.

Exit codes: `0` ok · `1` aborted (nothing changed, or rolled back) ·
`3` the new site does not answer correctly, other sites unchanged, configuration
stays in place (deliberately no teardown, decide by hand) · `4` rollback
incomplete, manual work needed.

## What the script touches – and what it does not

Base on the server: `KP_BASE` (in the container `/etc/caddy`, mounted
read-only). This is a Git checkout of **another** project.

It touches:
- `Caddyfile`: appends `import sites/*.caddy` once at the end (preceded by a line
  break if the file does not end with one). Only if the line is missing and the
  file still has exactly the backed-up sha256. No existing line changes.
- `sites/kube-puls.caddy` (our block), `sites/Caddyfile.vor-kube-puls-<time>`
  (backup), and if applicable `sites/kube-puls.caddy.vor-<time>` (previous block).
- `kube-puls/` (our files, `rsync --delete` only inside it; the target must end
  in `/kube-puls/`, otherwise the script aborts).
- `caddy validate` and `caddy reload` in the container. No restart.
- One SSH connection: at the start the script opens a master connection
  (`~/.ssh/cm-kp-%C`, one Touch ID), all calls including `rsync` use it, and it is
  closed at the end.

It does not touch: any other files and directories there, other site blocks, the container itself, Git in the other repository
(nothing is committed). The script aborts if `sites/` or `kube-puls/` are tracked
by Git there.

## Rollback by the script

The script only undoes what **this** run did:
- Caddyfile: only if it is exactly "backup + our import line" is it cut back to the
  old length with `truncate` and the sha256 checked. If someone changed something
  after we appended, the file stays untouched (exit 4).
- `sites/kube-puls.caddy`: only if this run wrote it (removed, or the previous
  version restored).
- Reload: if one was attempted (even a failed one).
- If other sites differ after the reload, only those are checked again, twice, 5 s
  apart; only a lasting difference triggers the rollback. If sites already answered
  `000` before, the script warns that the comparison is weak for them.

## Clean up old backups

Every `--apply` run creates `sites/Caddyfile.vor-kube-puls-<time>` (and if
applicable `sites/kube-puls.caddy.vor-<time>`); the script never deletes them. By
hand, for example everything older than 30 days:

```sh
cd "<KP_BASE>/sites"
find . -maxdepth 1 \( -name 'Caddyfile.vor-kube-puls-*' -o -name 'kube-puls.caddy.vor-*' \) -mtime +30 -print   # look first
find . -maxdepth 1 \( -name 'Caddyfile.vor-kube-puls-*' -o -name 'kube-puls.caddy.vor-*' \) -mtime +30 -delete  # then delete
```

## Remaining risk

The import line sits in a checkout of someone else's repository, but not in its
Git. A `git checkout -- Caddyfile`, `git stash` or `git reset --hard` there removes
it. Result: on the next reload **only our** site is gone, other sites are not
affected. `site/deploy.sh --check` shows this (`import line: MISSING`), and another
`--apply` restores it. Permanent solution: commit the line `import sites/*.caddy` in
the other project. That is Marco's decision.

## Roll back by hand

On the server (`ssh <KP_REMOTE>`). `<time>` is the timestamp of the run to undo
(from the output or `ls -t sites/*.vor-*`). Never rewrite the Caddyfile or copy it
from the backup: others may have changed it in the meantime.

```sh
cd "<KP_BASE>"
ls -l sites/kube-puls.caddy.vor-<time> 2>/dev/null
```

**Case A – `sites/kube-puls.caddy.vor-<time>` exists** (there was an earlier
version): bring that block back. The import line then comes from an earlier run and
stays.

```sh
cp -p sites/kube-puls.caddy.vor-<time> sites/.kube-puls.caddy.tmp
mv -f sites/.kube-puls.caddy.tmp sites/kube-puls.caddy
```

Going back to the block from before `/de/` existed (it serves the German page from `kube-puls/index.html`): do **not**
deploy the old commit, that would delete `/de/`, and browsers and search engines remember the permanent redirect from
`/?lang=de` to it. Put the German page at the old place as well; its links work in both:

```sh
cp -p kube-puls/de/index.html kube-puls/index.html
```

The next `--apply` of the current version removes the copy again.

**Case B – no such file** (first deployment): remove the block and cut off the
appended import line with `truncate` – only if the Caddyfile is exactly "backup + our
line".

```sh
rm sites/kube-puls.caddy
b=sites/Caddyfile.vor-kube-puls-<time>
n=$(wc -c < "$b" | tr -d ' ')                          # size before appending
head -c "$n" Caddyfile | sha256sum; sha256sum < "$b"  # both equal?
tail -c +"$((n + 1))" Caddyfile | od -c               # rest only: (\n) import sites/*.caddy \n ?
# Only if both are right:
truncate -s "$n" Caddyfile
sha256sum < Caddyfile; sha256sum < "$b"               # equal now
```

If either check fails, someone changed something after us: do **not** touch the
Caddyfile and sort it out with the people responsible for the other project.

**Then (both cases): validate first, reload only if that succeeds.**

```sh
docker exec "<KP_CONTAINER>" caddy validate --config /etc/caddy/Caddyfile --adapter caddyfile \
  && docker exec "<KP_CONTAINER>" caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile
# Optional, case B only: delete our files (not served without the block)
rm -r kube-puls
```

## Addresses and language

`/` has no page of its own: Caddy sends a browser whose first language is German to `/de/`, everyone else to `/en/` (302,
`Accept-Language`, no cookie), also clients that send no language (search engines, link previews). The former German
address `/?lang=de` moves to `/de/` permanently (301), other parameters such as `utm_source` are kept.
`…/index.html` moves to its directory. In German posts, link to `/de/`.

## Search engines and link previews

Every page carries `canonical`, `hreflang`, Open Graph tags and a preview image (1200×630); the start pages also
describe the app as structured data (JSON-LD, the only inline `<script>` that `check.sh` allows). `tests/seo_test.sh`
checks that pages and `sitemap.xml` agree. When the content of a page changes, update its `<lastmod>` in
`sitemap.xml`. The start pages also carry `apple-itunes-app`, so Safari on iPhone and iPad offers the app.
Preview images: edit `og/card.html`, then run `bash site/og/render.sh` (needs Google Chrome).

## Tests

```sh
bash site/tests/deploy_test.sh    # local, fake server in a temp directory, stubs for caddy/curl, no SSH
bash site/tests/caddy_validate.sh # real caddy:2.11.9 via Docker, with site/caddy/sicherheitskopfzeilen.caddy.example
bash site/tests/check_test.sh     # page checker
bash site/tests/seo_test.sh       # canonical, hreflang, sitemap, link previews, structured data (python3)
bash site/tests/sprache_test.sh   # language choice and redirects, real caddy:2.11.9 via Docker
bash site/tests/geosperre_test.sh # country and scanner block on every address (site and relay), real caddy:2.11.9 via Docker
shellcheck site/*.sh site/og/*.sh site/tests/*.sh site/tests/stubs/*
```

## QR codes

`public/assets/qr/*.svg` show the links to the App Store and the Android test. If a link changes, regenerate them
(style as an attribute, so that the CSP `style-src 'self'` does not interfere):

```sh
qrencode -t svg --svg-path -m 4 -l M -o public/assets/qr/appstore.svg "https://apps.apple.com/app/kube-puls/id6844105474"
qrencode -t svg --svg-path -m 4 -l M -o public/assets/qr/android-test.svg "https://play.google.com/apps/testing/io.github.marcobockelbrink.kubepulse"
sed -i '' 's/style="stroke:#000000"/stroke="#000000"/' public/assets/qr/*.svg
```

## Visitor statistics (Umami)

Every page loads exactly this tag in its `<head>` (website "kube-pulse.app" in the Umami instance
statistik.bockelbrink.net):

```html
<script defer src="/statistik/script.js" data-website-id="c8191499-b332-4e68-b94e-b1ba174f9ab8" data-host-url="/statistik" data-do-not-track="true"></script>
```

Under `/statistik/` Caddy passes only `script.js` and `api/send` on to `statistik-umami:3000`, everything
else is 404; the CSP stays at `'self'`. Links to the App Store and Google Play carry
`data-umami-event="appstore"`, `"google-play"` (joining the test) and `"google-play-install"` (store listing). `check.sh` reports pages without the tag, any other
script, and store links without an event. New pages need the tag; the visitor statistics section
in the privacy policy (DE/EN) describes what is counted.

Caddy removes headers with which a visitor could fake another IP address or country
(`X-Real-IP`, `Forwarded`, `CF-*`, `X-Vercel-*`, `CloudFront-*`, `EO-*` and others) before
passing requests on. Caddy itself sets `True-Client-IP` (which Umami reads first) and `X-Forwarded-For`
to the address it saw. Not covered: Umami also accepts an `ip` field in the JSON of
`api/send`, so counts can still be falsified (accepted; the website ID is public
anyway). How the block really behaves (allow-list, path tricks, headers) is checked by
`tests/statistik_proxy_test.sh` with the server's Caddy image and an echo service instead of Umami
(needs Docker).
