# Kube Pulse auf der Uhr (Apple Watch und Wear OS)

Stand: 24.12.2026 · von Marco freigegeben am 24.12.2026 („Entwurf passt, schreib den Bauplan“)

## Warum

Marco (24.12.2026): „Fehler auf der Watch ist doch super. Soll man sich selber einstellen können was auf die Uhr kommt.
Da geht es eher um Fehler rot oder grün. Weniger um Zertifikate oder Versionen.“ und „Nur sehen was kaputt ist, Rest am
Handy“. Wer die Uhr trägt, soll ohne Griff zum Handy wissen, ob etwas kaputt ist und was.

## Ziele / Nicht-Ziele / Anti-Ziele

- Ziel: Auf dem Zifferblatt sehen, ob etwas kaputt ist (Rot oder Gelb, Marco 24.12.2026: „Rot und Gelb“), auch wenn die App auf dem Handy schläft.
- Ziel: In der Uhr-App je Cluster sehen, was kaputt ist, und von dort die Seite am Handy aufrufen.
- Ziel: Am Handy wählen, welche Cluster auf die Uhr kommen und, soweit das System es zulässt, welche Mitteilungen.
- Ziel: Gleicher Umfang auf beiden Plattformen, die Apple Watch zuerst; Unterschiede stehen unten.
- Nicht-Ziel: Verlauf, Logs, Zertifikate, Versionen, Support-Ende und CVEs in der Uhr-App.
- Nicht-Ziel: Betrieb ohne eingerichtetes Handy. Eingerichtet wird immer dort.
- Anti-Ziel: Die Uhr bekommt einen Zugang zum Cluster oder kann etwas ändern.
- Anti-Ziel: Ein altes Grün sieht aktuell aus.

## Was man sieht

    Zifferblatt      Uhr-App            Cluster
      ● 2            ● prod-1     3     prod-1            ● gelb
                     ● staging    1     3 Fehler · Stand 22:41
                     ● test      ok     api: startet ständig neu
                     Stand 22:41        db: hängt
                                        [ Auf dem Handy zeigen ]

- **Zifferblatt:** schlimmste Farbe der gewählten Cluster, bei Rot oder Gelb mit der Zahl aller Cluster mit Problem (rote und gelbe). Keine Namen, wie beim
  Widget auf dem Sperrbildschirm. Nicht nur Farbe: Rot, Gelb, Blau, Grün und Grau haben eigene Symbole (einfarbige Zifferblätter,
  Farbsehschwäche). Antippen öffnet die Uhr-App.
- **Uhr-App:** gewählte Cluster, der schlimmste zuerst, mit „Stand“.
- **Cluster:** Farbe, Zahl der Fehler und höchstens fünf Fehler in Kurzform, danach „+N weitere“.
- **Keine Einzelheiten bekannt:** „Rot. Details am Handy“ bzw. „Gelb. …“.
- **Blau** (Marco 24.12.2026: „Blau auch“): Plattform-Update läuft und der Cluster ist nicht rot. In der Uhr-App „Update läuft“, mit
  „3 von 14 Nodes“, wenn das Handy es kürzlich gesehen hat. Blau zählt nicht als Problem. Rot geht vor. Gelb während
  eines Updates erscheint als Blau, genau wie am Handy: Beim Leerräumen der Nodes hängen Pods, ohne dass etwas kaputt ist.
- **Grau:** kein Stand, der jünger als eine Stunde ist. Schlafzeit wie in den Widgets.

## Regeln

1. **Kaputt heißt Rot oder Gelb**, mit derselben Bedeutung wie am Handy: Rot = Node ausgefallen oder keine Nodes, Gelb = Pods
   stürzen ab oder hängen, Rollout kommt nicht voran. Die Uhr hat keine eigene Bewertung.
2. **Farbe:** aus Relay und letzter Ablesung des Handys, die jüngere gilt. Regeln und Zeiten wie in
   `2026-12-23-status-widgets-design.md`, auch die Rechenlogik wird von dort übernommen.
3. **Fehler gehören zu einem Stand:** Der Text wird nur gezeigt, wenn er zu Rot oder Gelb gehört und höchstens eine Stunde
   alt ist. Meldet der Relay inzwischen Grün, verschwindet er.
4. **Cluster ohne Push** kennt der Relay nicht. Für sie zählt nur die Ablesung des Handys; die Einstellungsseite sagt das.
5. **Zifferblatt ist nicht sofort aktuell:** Die Systeme begrenzen das Neuladen. Der schnelle Weg ist die Mitteilung.
   Das sagen wir in Hilfe und Store-Text.
6. **Mitteilungen:** Die Uhr zeigt die des Handys, sie bekommt keine eigene Push-Anmeldung, sonst kämen sie doppelt.
7. **Auf dem Handy zeigen** öffnet nur die Cluster-Seite. Die App-Sperre bleibt davor.

## Einstellungen: Seite „Uhr“ in der Handy-App

- Nur sichtbar, wenn eine Uhr gekoppelt ist.
- **Cluster:** voreingestellt alle, auch später hinzugefügte; einzeln abwählbar.
- **Mitteilungen auf der Uhr:** voreingestellt nur Status, also Rot, Gelb, „behoben“ und „nicht erreichbar“. Einzeln
  zuschaltbar: Sicherheitslücken, Zertifikate, Nodes, Support-Ende. Die Seite „Uhr“ kann nur weglassen: Auf die Uhr kommt
  nie etwas, das am Handy aus ist (dort sind Gelb und „behoben“ für neue Cluster aus). Die Seite sagt das und verweist auf
  die Schalter des Clusters, sie ändert sie nicht.
  - **Android:** je Art umsetzbar. Abgewählte Arten bleiben auf dem Handy.
  - **Apple Watch:** Gefunden wurde nur der Schalter des Systems für die ganze App. Ein Versuch an einer echten Uhr (siehe
    Reihenfolge) klärt, ob es feiner geht. Wenn nicht, entfällt der Abschnitt auf dem iPhone und ein Satz verweist auf die
    Watch-App von Apple. Wir versprechen vorher nichts.

## Wege

- **A: Nur Mitteilungen des Handys, keine Uhr-App.** Kaum Aufwand, aber kein Zifferblatt und kein „Auf dem Handy zeigen“.
- **B: Uhr-App, die alles vom Handy bekommt.** Keine Schlüssel auf der Uhr, aber das Zifferblatt veraltet, wenn die App auf
  dem Handy schläft.
- **C: Farbe vom Relay, Fehlertexte vom Handy (gewählt, Marco 24.12.2026: „Ja, C passt“).** Farbe auch ohne Handy, dafür
  braucht die Uhr einen Lesezugang zum Relay.

## Teile

- **Lesezugang zum Relay:** Heute liest ein Gerät den Stand (`GET /v1/clusters/{c}/state/{d}`) mit dem `subscribe_key`. Der
  gilt für den ganzen Cluster und darf auch Geräte an- und abmelden und die Schlafzeit ändern. Er kommt **nicht** auf die Uhr.
  Stattdessen leitet das Handy einen Leseschlüssel ab: `HMAC-SHA256(subscribe_key, "kube-pulse/state-read/v1|" + device_id)`.
  Der Relay rechnet ihn nach und nimmt ihn nur für diese eine Route und dieses Gerät an. Dafür speichert er nichts Neues. Beispiele für alle drei Sprachen kommen in `testdata/push/vectors.json`.
- **Was der Leseschlüssel verrät:** Farbe, letzte Meldung, Abmeldung und Schlafzeit des Clusters. Er lässt sich nicht einzeln
  sperren, sondern gilt, bis der Agent neue Push-Schlüssel bekommt. Das steht so in der Doku.
- **Blau über den Relay:** Heute meldet der Agent während eines Updates Grün, der Relay kennt Blau nicht. Ohne Änderung wäre
  die Uhr bei schlafender Handy-App also grün. Deshalb bekommen Statusmeldung und Stand ein zusätzliches Feld
  `updating` (wahr oder fehlt), die Farbe `status` bleibt unverändert. Mitteilungen löst es nicht aus. Lehnt ein
  älterer Relay das Feld ab, meldet der Agent ohne es weiter. Ältere Agenten senden es nicht, dann ist Blau nur über das
  Handy zu sehen. Die Widgets zeigen Blau damit ebenfalls zuverlässig. Der Relay erfährt dadurch, dass ein Update läuft,
  nicht welches; die Datenschutzseite nennt das.
- **Vom Handy zur Uhr:** Name, Relay-Adresse, Cluster-ID, Geräte-ID, Leseschlüssel, letzte Farbe mit Zeit und die
  Kurzfehler. Übertragen wird bei jeder Änderung, solange die Handy-App läuft.
  Schläft sie, kommt der Grund mit der Mitteilung, wenn „Details mitsenden“ an ist: Android gibt den entschlüsselten Text
  zusätzlich an die Uhr-App weiter, auf der Apple Watch steht er nur in der Mitteilung. Sonst: „Details am Handy“. Wird ein Cluster entfernt oder abgewählt,
  löscht die Uhr alles zu ihm, sobald sie das Handy wieder sieht. `subscribe_key`, `detail_key`, Zertifikate und
  Anmelde-Tokens werden nie übertragen.
- **Auf der Uhr:** Leseschlüssel und Texte liegen im geschützten Speicher des Systems (Keychain bzw. Keystore), nicht im Backup.
  Die Übertragungswege der Systeme halten eigene Kopien. Deshalb löscht die App das Übertragene dort, sobald die Uhr es
  bestätigt hat, soweit das System es zulässt; die Datenschutzseite nennt den Rest.
- **Apple Watch:** Uhr-App mit WidgetKit-Complication als Teil der iOS-App, Übertragung per WatchConnectivity.
  `KubePulseKit` ist heute ein einziges Ziel mit gRPC und X509, auch `Light` hängt am erzeugten Code. Vorher wird deshalb ein
  kleiner Kern ohne diese Abhängigkeiten abgetrennt (eigener PR, reines Refactoring); nur ihn nutzt die Uhr.
- **Demo-Modus:** Ist am Handy die Demo an, zeigt die Uhr-App dieselben Beispiele, deutlich als „Demo“ gekennzeichnet, damit
  Apple sie ohne Cluster prüfen kann. Das Zifferblatt zeigt nie Beispiele. Mit dem Ende der Demo sind sie weg.
- **Wear OS:** eigenes Modul in `apps/android` mit gleicher App-ID und Signatur, Complication, Übertragung per Data Layer.
  Eine Tile gehört nicht zum ersten Schritt. Der Code aus `core/widget` wird mitgenutzt.
- **Auf dem Handy zeigen:** Android öffnet die Cluster-Seite direkt über einen Link. Der Link darf nur öffnen und nimmt nur
  bekannte Cluster an. Beim iPhone schickt die Uhr eine Nachricht, das iPhone zeigt eine Mitteilung „prod-1 ansehen“, ein
  Tipp öffnet die Seite. Zusätzlich Handoff. Ist das Handy nicht erreichbar, sagt der Knopf das.
- **Datenschutzseite, Store-Angaben, Hilfe:** Uhr ergänzen (was dort liegt, was der Relay sieht: dieselbe Abfrage wie beim Widget).

## Unterschiede und offene Punkte, die nur ein echtes Gerät klärt

1. Apple Watch: Lassen sich Mitteilungen je Art zurückhalten?
2. iPhone: Erscheint „prod-1 ansehen“ auf dem iPhone statt wieder auf der Uhr? Wenn nicht, bleibt nur Handoff.
3. Wie oft lädt das Zifferblatt auf beiden Systemen wirklich neu?
4. Kommt der entschlüsselte Text der Mitteilung auf der Apple Watch an oder nur der allgemeine des Relays?

## Reihenfolge

1. Versuch mit Wegwerf-Code an Marcos Apple Watch zu den vier Punkten. Das Ergebnis wird hier eingetragen; ändert es, was man
   sieht, entscheidet Marco.
2. Relay: Leseschlüssel und Feld `updating`, danach der Agent. Beides muss vor den Apps laufen; ein älterer Relay antwortet `401`, dann zählt nur der Stand vom Handy.
3. iOS: Kern von `KubePulseKit` abtrennen.
4. Uhr-App für die Apple Watch, eigener PR, zuerst veröffentlicht.
5. Uhr-App für Wear OS, eigener PR. Marco hat nur eine Apple Watch (24.12.2026). Entwickelt wird deshalb am Emulator,
   veröffentlicht erst, wenn jemand sie an einer echten Uhr geprüft hat. Ausgenommen ist der geschlossene Test
   bei Google, denn dort finden wir jemanden mit so einer Uhr (Marco, 25.12.2026: „Ja, passt beides“). Bis dahin nennen Website und Store-Texte die
   Uhr nur für das iPhone.

## Tests

- Relay und Agent: `updating` kommt im Stand an, löst keine Mitteilung aus und verschwindet mit dem Ende des Updates; mit
  einem älteren Relay kommen die Statusmeldungen weiter an.
- Relay: Der Leseschlüssel liest den Stand; An- und Abmelden, Schlafzeit, ein anderes Gerät und ein anderer Cluster antworten `401`.
- Go, Swift und Kotlin leiten aus denselben Beispielen denselben Schlüssel ab.
- Beide Uhren: alter Stand wird grau; Grün vom Relay blendet alte Fehlertexte aus; abgewählte Cluster sind weg.
- Beide Handys: Das Paket für die Uhr enthält keinen der verbotenen Schlüssel.
- Von Hand an einer echten Uhr je Plattform: Zifferblatt, Mitteilung, „Auf dem Handy zeigen“ mit gesperrtem Handy und mit App-Sperre.

## Eigene Festlegungen (bitte beim Lesen prüfen)

Keine Namen auf dem Zifferblatt; höchstens fünf Fehler je Cluster; Fehlertexte höchstens eine Stunde alt; keine
eigene Sperre in der Uhr-App (es gilt der Code der Uhr); keine Tile im ersten Schritt;
die Seite „Uhr“ ändert keine Schalter des Handys; Demo nur in der Uhr-App, nie auf dem Zifferblatt.
