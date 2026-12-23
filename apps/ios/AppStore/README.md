# App-Store-Texte / App Store metadata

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

Dazu `privacy.md`: Antworten für „App-Datenschutz“ und Text für die
Datenschutzerklärung (URL nötig vor der Einreichung).

The texts are maintained here so they are reviewed like code. Apple's limits:
name 30, subtitle 30, promotional text 170, description 4000, keywords 100 characters.
