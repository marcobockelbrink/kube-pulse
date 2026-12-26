# App Store metadata

**English** · [Deutsch](README.de.md)

Texts for App Store Connect and TestFlight, one folder per language (`de-DE`, `en-US`),
one file per field. Apple's limits: name 30, subtitle 30, promotional text 170,
description 4000, keywords 100 characters.

| File | Field in App Store Connect |
|---|---|
| `name.txt` | Name |
| `subtitle.txt` | Subtitle |
| `promotional_text.txt` | Promotional Text |
| `description.txt` | Description |
| `keywords.txt` | Keywords |
| `release_notes.txt` | What's New in This Version |
| `testflight_what_to_test.txt` | TestFlight: What to Test |

Also `review_notes.txt` (English only, one file for both languages):
notes for Apple's reviewers ("Beta App Review" information, or "Notes" for
the review). They lead to the demo mode, because reviewers have no cluster of their own.

Screenshots in `screenshots/`: iPhone framed and light (`capture.sh`, then `render.sh`,
1320 × 2868), iPad 13" without a frame and dark under `screenshots/ipad/{de-DE,en-US}/`
(2064 × 2752, straight from the simulator; the command is at the top of `capture.sh`). The widget pictures (`05-widgets`, `06-lockscreen`,
also `07-widgets` for Google Play) are built by `screenshots/widgets.sh` from the real widget views.

Also `privacy.md`: answers for "App Privacy". The privacy policy itself is only on the website
(<https://kube-pulse.app/en/privacy/>).

The texts are maintained here so they are reviewed like code.
