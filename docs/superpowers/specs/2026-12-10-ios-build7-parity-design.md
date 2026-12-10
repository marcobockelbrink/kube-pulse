# iOS Build 7: Protokollstufe und kleine Angleichungen an Android

Stand: 10.12.2026 · von Marco freigegeben („ja, passt so“)

## Warum

Die iOS-App soll alles können, was die Android-App kann (Marco: gleicher Funktionsumfang).
Reihenfolge laut Marco: zuerst die kleinen Punkte samt Protokollstufe (dieser Build), dann
Push (eigener Plan), zuletzt der QR-Scanner in der App.

## Ziele / Nicht-Ziele

- Ziel: Unverträglichkeit zwischen App und Agent wird je Cluster verständlich angezeigt, nie
  als Grün (Spezifikation `2026-12-10-protocol-level-design.md`, iOS-Teil).
- Ziel: „gerade eben“ und Sperr-Text wie bei Android.
- Nicht-Ziel: Push, QR-Scanner, Hinweis bei blockierten Mitteilungen (gehört zu Push).
- Anti-Ziel: Eine fehlende Angabe sperrt etwas (fehlt die Zahl, gilt Stufe 1). Der Demo-Modus
  ändert sich nicht.

## Ansätze

Nur ein sinnvoller Weg: Android-Verhalten übernehmen, in iOS-Stil. Andere Wege (eigene
Zustände oder Texte für iOS) würden die gewollte Gleichheit brechen.

## Entwurf

1. **Protokollstufe**
   - App-Konstanten `protocolLevel = 1`, `minAgentLevel = 1`.
   - gRPC-Metadatum `kp-protocol: 1` bei jedem Aufruf, auch beim Enrollment.
   - Aus dem `Pulse` werden `protocol_level` und `min_app_level` gelesen (0/fehlend = 1).
   - Neue Zustände je Cluster, Ampel Grau:
     - **App-Update nötig** (`min_app_level` > App-Stufe, oder `FAILED_PRECONDITION` mit
       `app_too_old`; Trailer `kp-min-app-level`)
     - **Agent zu alt** (`protocol_level` < `minAgentLevel`)
   - In diesen Zuständen kein Wiederholen in Schleife; erst beim nächsten App-Start bzw.
     Vordergrund-Wechsel neu versuchen.
   - Übersicht: Sammelhinweis oben, sobald mindestens ein Cluster ein App-Update verlangt.
   - `app_too_old` schon bei der Anmeldung (Enrollment) ergibt dieselbe Meldung.
   - Texte wie Android (de/en), angepasst an iOS („App Store“ statt „Play Store“).
2. **Store-Knopf:** öffnet die App im App Store; läuft die App aus TestFlight (Beleg
   `sandboxReceipt`), stattdessen die TestFlight-App.
3. **„gerade eben“:** Alter unter 5 Sekunden zeigt „gerade eben“ / „just now“ statt „vor 0 s“.
4. **Sperr-Text:** „nach 5 Minuten oder länger im Hintergrund“ (Verhalten ist schon `>=`), in
   App, `docs/app-ios.md` und TestFlight-Hinweisen (de/en).

## Dem Bauenden überlassen

Ort und Namen der Konstanten und Zustände, die genaue Erkennung von TestFlight, wie der
Sammelhinweis in die Übersicht passt. Test zuerst je Verhalten, rot zeigen, dann umsetzen.
