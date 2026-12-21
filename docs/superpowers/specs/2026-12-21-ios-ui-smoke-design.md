# iOS: UI-Rundgang (Rauchprobe) – Entwurf

Stand 21.12.2026, Merkposten 1 für 1.3.

## Warum

iOS hat bisher nur Unit-Tests (`KubePulseTests`). Bedienwege wie der Stift beim Cluster-Namen (1.2.1) sind darum nur von Hand geprüft. Marco: „vielleicht einmal einstellungen etc um zu sehen das es alles klappt“. Gewünscht ist also ein Rundgang, der die wichtigsten Bildschirme von selbst öffnet und zeigt, dass alles aufgeht und bedienbar ist.

## Ziele

- Ein UI-Test-Ziel `KubePulseUITests` (XCUITest) in `apps/ios/project.yml`.
- Ein Rundgang mit diesen Stationen:
  1. Übersicht
  2. Cluster-Detail
  3. Verlauf
  4. App-Einstellungen
  5. Cluster-Einstellungen (Benachrichtigungen, Schlafzeit, Nodes)
- An jeder Station prüft der Test, dass die erwarteten Elemente da sind.
- Umbenennen über den Stift: Der neue Name erscheint, und „Originalnamen wiederherstellen“ bringt den alten zurück.
- Der Rundgang läuft lokal (`make -C apps/ios ui-test`) und in der CI als eigener Schritt in `ios.yml`, getrennt von den schnellen Unit-Tests.

## Nicht-Ziele

- Kein Test gegen einen echten Agenten oder Cluster (das wäre Weg B).
- Keine Tests für Einladen, Anmelden (OIDC) oder Push.
- Keine pixelgenauen Bildvergleiche.

## Anti-Ziele

- Code nur für Tests im Store-Build.
- Ein Rundgang, der wegen Zeitabhängigkeit mal grün, mal rot ist.

## Wege

- **A) Rundgang nur im Demo-Modus.** Einfach, aber dort ist der Stift aus.
- **B) Gegen einen echten Test-Agenten.** Deckt alles ab, ist aber schwer und langsam, und in der CI kaum zu betreiben.
- **C) Wie A, plus ein Schalter nur für Tests, der den Stift freigibt.** Marco hat C gewählt („wie empfohlen“).
  - Beim Nachlesen zeigte sich: Der Startparameter `-KPDemo` (nur in Debug-Builds, `Support/Demo.swift`) startet die App mit Demo-Daten in einer Ablage nur im Arbeitsspeicher (`DemoStore`). Er startet aber **nicht** im Demo-Modus der Oberfläche (`isDemo` bleibt `false`, `DemoBanner.swift`).
  - Der Stift ist dort also schon sichtbar, und Umbenennen speichert. Ein eigener Schalter entfällt. Das ist C ohne neuen App-Code.

## Wie (meine Wahl, korrigierbar)

- **Start:** Der Test startet die App mit `-KPDemo mixed`. Das ist Debug-only, ohne Netz und ohne Keychain.
- **Elemente finden:** Wo Elemente nur schwer zu finden sind, kommen `accessibilityIdentifier` an die Bedienelemente. Das ist der einzige Eingriff in den App-Code, und er ändert kein Verhalten.
- **Simulator und Signatur:** Derselbe Simulator und dieselbe ad-hoc-Signatur wie bei `test-app`, also ohne Team und ohne Profil.
- **Gegenprobe:** Ein Check, dass der Release-Build `KPDemo` nicht enthält, nach dem Muster von `check-no-software-key`. Falls es diesen Check schon gibt, wird er nur mitgenutzt.
- **Sprache:** Die Sprache ist fest auf Deutsch gestellt (`-AppleLanguages (de)`). So prüft der Test stabile Texte, wo ein Identifier fehlt.

## Dem Bauenden überlassen

- Genaue Aufteilung in eine oder mehrere Testmethoden.
- Welche Identifier nötig sind.
- Warten auf Elemente (`waitForExistence`) statt fester Pausen.
