# Google Play: Store-Eintrag und Prüfung

Quelle der Wahrheit für den Play-Store-Eintrag von Kube Pulse (`io.github.marcobockelbrink.kubepulse`).
Hochgeladen wird per Play Developer API, nie automatisch aus CI; Zugänge liegen außerhalb des Repos.

| Pfad | Inhalt | Play Console |
| --- | --- | --- |
| `de-DE/`, `en-US/` | `title.txt` (≤ 30 Zeichen), `short_description.txt` (≤ 80), `full_description.txt` (≤ 4000) | Store-Eintrag |
| `graphics/icon-512.png` | App-Symbol 512 × 512 | Store-Eintrag → Grafiken |
| `graphics/feature-1024x500.png` | Vorstellungsgrafik 1024 × 500 | Store-Eintrag → Grafiken |
| `screenshots/de-DE/`, `screenshots/en-US/` | Telefon-Screenshots 1080 × 1920 je Sprache, Demo-Modus, hell; aufnehmen mit `screenshots/capture.sh` (laufender Emulator, Debug-APK; Start-Extras `kp.demo`/`kp.screen`); `07-widgets.png` baut `apps/ios/AppStore/screenshots/widgets.sh` | Store-Eintrag → Telefon |
| `data_safety.md` | Antworten „Datensicherheit“ (passend zur Datenschutzseite) | Richtlinien → Datensicherheit |
| `review_notes.txt` | Hinweise für Googles Prüfung: Demo-Modus („Demo ansehen“), Berechtigungen | App-Zugriff → Anleitung |

- Datenschutz-URL: `https://kube-pulse.app/datenschutz/` (en: `/en/privacy/`).
- App-Zugriff: „Alle oder einige Funktionen sind eingeschränkt“ – Prüfer haben keinen Cluster;
  die Demo braucht kein Konto, Anleitung siehe `review_notes.txt`.
- Screenshots kommen aus dem Demo-Modus im Emulator (keine echten Clusterdaten).
- Texte hier ändern und dann hochladen, nicht umgekehrt.

## English

Source of truth for the Play Store listing: titles and descriptions per language, icon,
feature graphic, phone screenshots (demo mode, light), the Data safety answers
(`data_safety.md`, must match the privacy page) and the reviewer notes explaining the demo
mode (`review_notes.txt`). Upload via the Play Developer API by hand; credentials stay outside
the repository.
