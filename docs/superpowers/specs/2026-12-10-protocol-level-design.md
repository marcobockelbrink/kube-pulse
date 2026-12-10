# Protokollstufe: App und Agent erkennen, wenn sie nicht zusammenpassen

Stand: 10.12.2026 · Weg A, von Marco freigegeben
Status: umgesetzt (Agent); Apps folgen

## Warum

Admins lassen den Agenten oft per Renovate aus der Registry aktualisieren. Bricht ein neuer
Agent etwas, das alte Apps brauchen, sieht der Nutzer heute nur Grau oder einen Fehler ohne
Grund. Ziel: Die App sagt klar „App-Update nötig“ (mit Store-Knopf) oder „Agent zu alt –
Admin fragen“. Gilt für iOS und Android gleich.

## Ziele / Nicht-Ziele

- Ziel: Unverträglichkeit wird erkannt und je Cluster verständlich angezeigt, nie als Grün.
- Ziel: Ein inkompatibler Protokollbruch kann nicht unbemerkt veröffentlicht werden (CI).
- Nicht-Ziel: Hinweis „neue Version verfügbar“ ohne Bruch (Weg C, später).
- Nicht-Ziel: Apps, die heute schon draußen sind, nachträglich aufklären (die kennen das Feld nicht).
- Anti-Ziel: Eine fehlende Angabe sperrt etwas. Fehlt die Zahl, gilt Stufe 1 = heutiger Stand.

## Ansätze

- **A Protokollstufe (gewählt):** je eine ganze Zahl plus Untergrenze für die Gegenseite;
  plattformneutral, keine Versionsnummern-Pflege.
- B Mindest-App-Version im Agenten: getrennte Zahlen je Plattform, Pflege bei jedem Release.
- C Store-Hinweis „neue Version“: löst den Renovate-Fall nicht allein; später als Ergänzung.

## Entwurf

- **Zahlen:** Heute = Stufe 1. Agent hat `ProtocolLevel` und `MinAppLevel`; App hat
  `protocolLevel` und `minAgentLevel`. Alle vier zunächst 1.
- **App → Agent:** gRPC-Metadatum `kp-protocol: <Zahl>` bei jedem Aufruf (auch Enrollment).
  Fehlt es (heutige Apps), gilt 1.
- **Agent → App:** im `Pulse` neue Felder `protocol_level` und `min_app_level` (fehlen bei alten
  Agenten = 1).
- **Agent lehnt zu alte App ab:** Interceptor vor der Anmeldeprüfung des Rests; Antwort
  `FAILED_PRECONDITION` mit Text `app_too_old` und `min_app_level` als Metadatum. Keine Daten.
- **App-Anzeige je Cluster:** neuer Zustand `UpdateRequired` (App zu alt) bzw. `AgentTooOld`
  (Agent unter `minAgentLevel`); Ampel Grau, Text + Knopf („Zum Store“ bzw. „Admin fragen“).
  Kein Wiederholen in Schleife: bis zum nächsten App-Start oder Vordergrund-Wechsel Ruhe.
- **Übersicht:** Sammelhinweis oben, wenn mindestens ein Cluster ein App-Update verlangt.
- **CI-Sperre:** `buf breaking` gegen `main`; meldet es einen Bruch und `ProtocolLevel` wurde
  nicht erhöht, schlägt der Build fehl. Steigt `ProtocolLevel`, muss die PR-Beschreibung bzw.
  CHANGELOG den Bruch nennen.
- **Demo-Modus:** bleibt unverändert (Stufe passt immer).

## Reihenfolge

1. Agent + Proto + CI-Sperre (eigener PR, Stufe 1 = heute, ändert kein Verhalten).
2. Android: in den laufenden Plan als Teil von Task 7/8/10 (Zustand, Metadatum, Anzeige).
3. iOS: zusammen mit Push-App-Seite und QR-Scanner nach dem Android-Bau.

## Dem Bauenden überlassen

Name/Ort der Konstanten, genaue Texte (de/en, nach iOS-Stil), wie `buf` in CI installiert wird
(Version festhalten).
