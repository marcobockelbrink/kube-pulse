# App-Store-Texte

[English](README.md) · **Deutsch**

Texte für App Store Connect und TestFlight, je Sprache ein Ordner (`de-DE`, `en-US`),
eine Datei je Feld. Grenzen von Apple: Name 30, Untertitel 30, Werbetext 170,
Beschreibung 4000, Schlüsselwörter 100 Zeichen.

| Datei | Feld in App Store Connect |
|---|---|
| `name.txt` | Name |
| `subtitle.txt` | Untertitel |
| `promotional_text.txt` | Werbetext |
| `description.txt` | Beschreibung |
| `keywords.txt` | Schlüsselwörter |
| `release_notes.txt` | Neuerungen in dieser Version |
| `testflight_what_to_test.txt` | TestFlight: Was soll getestet werden? |

Dazu `review_notes.txt` (nur Englisch, eine Datei für beide Sprachen):
Hinweise für Apples Prüfer („Beta App Review“-Informationen bzw. „Notizen“ bei
der Prüfung). Sie führen zum Demo-Modus, weil Prüfer keinen eigenen Cluster haben.

Bildschirmfotos in `screenshots/`: iPhone gerahmt und hell (`capture.sh`, dann `render.sh`,
1320 × 2868), iPad 13" ohne Rahmen und dunkel unter `screenshots/ipad/{de-DE,en-US}/`
(2064 × 2752, direkt aus dem Simulator; Aufruf steht oben in `capture.sh`). Die Widget-Bilder (`05-widgets`, `06-lockscreen`,
auch `07-widgets` für Google Play) baut `screenshots/widgets.sh` aus den echten Widget-Ansichten.
iPhone Duo, aufgeklappt, ohne Rahmen und dunkel: `screenshots/iphone-duo/{de-DE,en-US}/` (2007 × 2853, auch `capture.sh`).

App-Vorschau (Video für die Produktseite, 886 × 1920, 29 s, ohne Ton): `preview/record.sh` (mit `SIM_UDID`) nimmt die Demo auf, während der
UI-Test `StoreCapture` sie bedient, `preview/render.py` schneidet sie und setzt die Texte aus `preview/captions.json`
ein. Die Videos selbst liegen nicht im Repo, sondern unter `~/Documents/kube-pulse/app-preview/`. Apple erlaubt nur
Aufnahmen der App selbst, höchstens 30 s und drei Videos je Sprache. Aufnehmen, wenn der Mac sonst nichts tut:
Unter Last lässt der Simulator Bilder aus (`render.py` bricht ab, wenn die Ampel nicht grün wird).

Dazu `privacy.de.md`: Antworten für „App-Datenschutz“. Die Datenschutzerklärung selbst steht nur auf der Website
(<https://kube-pulse.app/datenschutz/>).

Die Texte liegen hier, damit sie wie Code geprüft werden.
