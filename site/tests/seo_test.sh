#!/usr/bin/env bash
# What the pages tell search engines and link previews (needs python3, no Docker, no network):
# every page names itself as canonical, language pairs point at each other, x-default is "/" for the
# start pages and the English page elsewhere, the sitemap says the same, link previews have an image
# of the promised size, and the start pages describe the app as structured data.
set -euo pipefail
here="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
python3 -I - "${1:-$here/../public}" <<'PY'
import datetime, json, pathlib, re, struct, sys
import xml.etree.ElementTree as ET
from html.parser import HTMLParser

root = pathlib.Path(sys.argv[1]).resolve()
BASE = "https://kube-pulse.app"
PAIRS = [("/de/", "/en/"), ("/datenschutz/", "/en/privacy/"), ("/support/", "/en/support/"), ("/impressum/", "/en/imprint/")]
fail = 0

def check(name, got, want):
    global fail
    if got == want:
        print("ok  ", name)
    else:
        fail = 1
        print(f"FAIL {name}: got {got!r}, want {want!r}")

class Head(HTMLParser):
    def __init__(self):
        super().__init__()
        self.title, self.meta, self.links, self.ld, self.hrefs, self._in = "", {}, [], [], [], None
    def handle_starttag(self, tag, attrs):
        a = dict(attrs)
        if tag == "meta": self.meta[a.get("property") or a.get("name")] = a.get("content")
        if tag == "link": self.links.append(a)
        if tag == "a": self.hrefs.append(a.get("href", ""))
        if tag == "title": self._in = "title"
        if tag == "script" and a.get("type") == "application/ld+json": self._in = "ld"; self.ld.append("")
    def handle_endtag(self, tag):
        if tag in ("title", "script"): self._in = None
    def handle_data(self, data):
        if self._in == "title": self.title += data
        if self._in == "ld": self.ld[-1] += data

def alternates(de, en):
    return {"de": BASE + de, "en": BASE + en, "x-default": BASE + ("/" if de == "/de/" else en)}

pages = {}
for de, en in PAIRS:
    for lang, path in (("de", de), ("en", en)):
        f = root / path.strip("/") / "index.html"
        if not f.is_file():
            check(f"{path} exists", False, True); continue
        h = Head(); h.feed(f.read_text(encoding="utf-8")); pages[path] = h
        canonical = [l["href"] for l in h.links if l.get("rel") == "canonical"]
        check(f"{path} canonical is itself", canonical, [BASE + path])
        check(f"{path} hreflang", {l["hreflang"]: l["href"] for l in h.links if l.get("rel") == "alternate"}, alternates(de, en))
        check(f"{path} og:url", h.meta.get("og:url"), BASE + path)
        check(f"{path} og:title is the title", h.meta.get("og:title"), h.title)
        check(f"{path} og:description is the description", h.meta.get("og:description"), h.meta.get("description"))
        check(f"{path} og:locale", h.meta.get("og:locale"), {"de": "de_DE", "en": "en_US"}[lang])
        check(f"{path} twitter:card", h.meta.get("twitter:card"), "summary_large_image")
        check(f"{path} og:image", h.meta.get("og:image"), f"{BASE}/assets/og/kube-pulse-{lang}.png")
        check(f"{path} og:image:alt is set", bool(h.meta.get("og:image:alt")), True)
        check(f"{path} no link to the bare / or to index.html",
              [x for x in h.hrefs if re.match(r"/(?:$|[?#])", x) or "index.html" in x], [])
        size = (h.meta.get("og:image:width"), h.meta.get("og:image:height"))
        img = root / f"assets/og/kube-pulse-{lang}.png"
        real = tuple(map(str, struct.unpack(">II", img.read_bytes()[16:24]))) if img.is_file() else None
        check(f"{path} image size as promised", (size, real), (("1200", "630"), ("1200", "630")))

check("no page at the site root (/ always redirects)", (root / "index.html").exists(), False)
check("titles are unique", len({h.title for h in pages.values() if h.title != "Support – Kube Pulse"}) >= len(pages) - 2, True)
for path in ("/de/", "/en/"):
    h = pages.get(path)
    if not h: continue
    check(f"{path} title names Kubernetes, monitoring and app", all(w in h.title.lower() for w in ("kubernetes", "monitoring", "app")), True)
    check(f"{path} title fits a result line (<= 65)", len(h.title) <= 65, True)
    check(f"{path} description fits (<= 165)", len(h.meta["description"]) <= 165, True)
    check(f"{path} author", h.meta.get("author"), "Marco Bockelbrink")
    # Safari on iPhone and iPad offers the app; banner and App Store links must use the id of Kube Pulse.
    store = {m for x in h.hrefs for m in re.findall(r"apps\.apple\.com/.*?/id(\d+)", x)}
    check(f"{path} Safari app banner matches the App Store link", (h.meta.get("apple-itunes-app"), store), ("app-id=6844105474", {"6844105474"}))
    check(f"{path} one block of structured data", len(h.ld), 1)
    if h.ld:
        d = json.loads(h.ld[0])
        check(f"{path} structured data", (d.get("@type"), d.get("name"), d.get("url"), d.get("inLanguage"), d.get("offers", {}).get("price")),
              ("SoftwareApplication", "Kube Pulse", BASE + path, path.strip("/"), "0"))

ns = {"s": "http://www.sitemaps.org/schemas/sitemap/0.9", "x": "http://www.w3.org/1999/xhtml"}
found = {}
for u in ET.parse(root / "sitemap.xml").getroot().findall("s:url", ns):
    loc = u.findtext("s:loc", namespaces=ns)
    found[loc] = {l.get("hreflang"): l.get("href") for l in u.findall("x:link", ns)}
    try: ok = datetime.date.fromisoformat(u.findtext("s:lastmod", "", ns)) <= datetime.date.today()
    except ValueError: ok = False
    check(f"sitemap {loc} has a change date, not in the future", ok, True)
check("sitemap lists exactly the pages with their languages", found, {BASE + p: alternates(*pair) for pair in PAIRS for p in pair})
sys.exit(fail)
PY
