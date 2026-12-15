# Schlafzeit, Abmeldung und Stille: „Cluster nicht erreichbar“

Stand: 15.12.2026 · von Marco freigegeben („freigabe“)

## Warum

Marcos Gardener-Test-Cluster schläft nachts und am Wochenende (Gardener-Hibernation). Heute
merkt Kube Puls davon nichts: Der Agent verschwindet, der Relay vergisst den Cluster nach 20
Minuten still (`internal/relay/notify/notify.go`, `refresh`), und die App zeigt einen
Verbindungsfehler. Umgekehrt fällt auch ein Cluster, der wirklich ausfällt oder morgens nicht
aufwacht, niemandem auf, denn Rot, Gelb und Grün kommen nur, solange der Agent meldet.

Gemessen am Test-Shoot (15.12.2026, nur gelesen):

- Der Schlafplan steht nirgends im Cluster. Er liegt nur am Shoot-Objekt im Garden-Projekt,
  und darauf hat Marco keinen Zugriff. Er will auch nichts je Gardener einrichten.
- Beim Einschlafen wurden die Agent-Pods um 20:01 Uhr neu angelegt und warteten bis 07:06 Uhr
  ohne Knoten. Das spricht dafür, dass Gardener die Pods ordentlich beendet (SIGTERM). Beobachtet
  ist das nicht.

## Ziele / Nicht-Ziele / Anti-Ziele

- Ziele:
  1. Ein Cluster, der sich nicht mehr meldet, wird als „nicht erreichbar“ erkannt, angezeigt und
     auf Wunsch per Mitteilung gemeldet.
  2. Der Agent meldet sich beim ordentlichen Beenden ab; die Anzeige stimmt dann sofort.
  3. Eine Schlafzeit je Cluster wird in der App eingetragen, zentral beim Relay gespeichert und
     gilt für alle Geräte am Cluster. In der Schlafzeit gibt es keine Mitteilung „nicht
     erreichbar“; wacht der Cluster nicht auf, gibt es eine.
  4. Gleicher Funktionsumfang auf iOS und Android.
- Nicht-Ziele:
  - Wartungsfenster aus `shoot-info` anzeigen. Das ist unabhängig (Agent-Leserecht, Protokoll
    zur App) und bekommt einen eigenen Entwurf direkt im Anschluss. *(mein Vorschlag, siehe
    „Offene Punkte“)*
  - Schlafzeiten aus Gardener auslesen oder aus Gewohnheit lernen.
  - Rechte je Person. Der Relay kennt keine Personen.
  - Cluster ohne eingerichteten Push. Ohne Relay gibt es diese Funktion nicht.
- Anti-Ziele (wäre ein Fehlschlag, auch wenn es technisch läuft):
  - Die App schreibt etwas in den Cluster oder der Agent bekommt Schreibrechte.
  - Eine Schlafzeit unterdrückt Rot, Gelb oder Grün.
  - Ein Cluster, der gerade neu ausgerollt wird (Pods wechseln), löst „nicht erreichbar“ aus.
  - Ältere App-Versionen bekommen Mitteilungen, die sie nicht darstellen können.
  - Clustername, Schlafzeit im Klartext neben einem Namen, Token oder Schlüssel landen in einem
    Log oder bei Apple/Google.
  - Ein Neustart des Relays löst eine Welle falscher Mitteilungen aus oder verschluckt einen
    laufenden Ausfall.

## Ansätze

1. **Schlafzeit in der App, zentral beim Relay, plus Abmeldung und Stille-Erkennung (gewählt).**
   Der Relay führt je Cluster schon einen Eintrag mit `subscribe_key`
   (`internal/relay/store/store.go:55`); jedes Gerät am Cluster hat diesen Schlüssel. Die
   Schlafzeit kommt an denselben Eintrag. Keine Einrichtung je Cluster, kein Gardener-Zugang.
   Preis: Jeder mit dem Cluster in der App darf die Schlafzeit ändern (von Marco angenommen).
2. **Schlafzeit als Chart-Einstellung des Agenten.** Nur wer installiert, legt sie fest. Verworfen:
   Marco will keine Einrichtung je Cluster, und eine Änderung bräuchte ein Helm-Upgrade.
3. **Schlafzeit je Gerät.** Niemand kann anderen Alarme stumm schalten. Verworfen: Marco will,
   dass alle Geräte Bescheid wissen („gilt für den cluster!“).
4. **Gardener auslesen** (Dienstkonto im Garden-Projekt). Verworfen: kein Zugriff, Einrichtung je
   Gardener.
5. **Gewohnheit lernen.** Verworfen für jetzt: erst nach mehreren Nächten brauchbar, die
   eingetragene Schlafzeit ist sofort genau.

## Verhalten

Schwelle überall: **20 Minuten** (wie das Replika-Fenster des Relays; der Agent meldet
spätestens alle 15 Minuten).

| Was passiert | Anzeige in der App | Mitteilung |
|---|---|---|
| Abmeldung, in der Schlafzeit | „schläft bis Mo 07:00“ | keine |
| Stille ohne Abmeldung, in der Schlafzeit | „schläft bis Mo 07:00“ | keine |
| Abmeldung, außerhalb der Schlafzeit | „abgemeldet seit 14:32“ | „nicht erreichbar“, 20 min nach der Abmeldung |
| Stille ohne Abmeldung, außerhalb | „nicht erreichbar seit 14:32“ | „nicht erreichbar“, 20 min nach der letzten Meldung |
| Schlafzeit vorbei, keine Meldung | „sollte seit 07:00 wach sein“ | „nicht aufgewacht“, 20 min nach der Weckzeit |
| Erste Meldung nach einer dieser Mitteilungen, Status grün | normale Ampel | „wieder erreichbar“ |
| Erste Meldung danach, Status rot/gelb | normale Ampel | nur die übliche Rot/Gelb-Mitteilung |

Einzelheiten:

- **Beginnt die Schlafzeit, während der Cluster schon als nicht erreichbar gemeldet ist**, bleibt
  es bei der einen Mitteilung; nach der Weckzeit kommt „nicht aufgewacht“ nicht zusätzlich.
- **Beginnt eine Stille kurz vor der Schlafzeit** und die 20 Minuten enden in der Schlafzeit,
  gibt es keine Mitteilung. *(meine Festlegung: die Schlafzeit gewinnt)*
- **Mehrere Replikas:** Abgemeldet ist der Cluster erst, wenn sich die letzte dem Relay bekannte
  Replika abgemeldet hat. Jede Statusmeldung hebt die Abmeldung auf. So bleibt ein Rollout
  (neue Pods melden, alte melden sich ab) unauffällig.
- **Sperrzeit:** Die vorhandene Sperre (höchstens eine Mitteilung je Gerät in 5 Minuten) gilt auch
  für die neuen Mitteilungen.
- **Neuer Schalter „Nicht erreichbar“** je Gerät, neben Rot, Gelb, Grün und Details. Er gilt für
  „nicht erreichbar“, „nicht aufgewacht“ und „wieder erreichbar“. In der App voreingestellt
  **an** *(meine Festlegung: sonst bemerkt niemand den Ausfall)*; im Protokoll ist das Feld
  optional und fehlt es, gilt aus. Dadurch bekommt eine ältere App nie eine der neuen
  Mitteilungen.

## Schlafzeit

- **Eingabe in der App**, je Cluster, auf der Cluster-Seite bei den Mitteilungen: Vorlagen wie bei
  Gardener („Abends und am Wochenende“: Mo–Do 20:00–07:00 und Fr 20:00 bis Mo 07:00; „Nur
  Wochenende“: Fr 20:00 bis Mo 07:00; „Nie“) und „Eigene Zeiten“ mit Einschlaf- und Weckzeit
  sowie dem Schalter „Am Wochenende durchgehend“. *(Umfang der eigenen Zeiten: meine Festlegung)*
- **Zeitzone:** die des Telefons beim Speichern, als IANA-Name (z. B. `Europe/Berlin`), in der App
  sichtbar. Der Relay rechnet damit, Sommerzeit eingeschlossen.
- **Format beim Relay:** Zeitzone plus Liste von Wochenfenstern, jedes mit Beginn und Ende als
  Wochentag und Uhrzeit auf die Minute. Höchstens 14 Fenster; Fenster dürfen über Mitternacht und
  über das Wochenende laufen. Vorlagen sind nur App-Sache und werden als Fenster gespeichert.
  Die genaue JSON-Form legt der Bauende fest; sie kommt in `internal/pushproto` und in die
  gemeinsamen Testvektoren (`testdata/push/vectors.json`), damit beide Apps gleich rechnen.
- **Geteilt:** Jedes Gerät liest die Schlafzeit vom Relay, wenn es die Cluster-Liste lädt, und
  hält die letzte bekannte Fassung vor. Eine Änderung wirkt beim Relay sofort.
- **Anzeige „schläft bis …“** rechnet die App aus Schlafzeit und Relay-Stand. Ohne Verbindung zum
  Relay nimmt sie die vorgehaltene Schlafzeit; kennt sie keine, zeigt sie wie heute den
  Verbindungsfehler.

## Was sich je Baustein ändert

**Agent (`internal/push/reporter.go`, `internal/agent/agent.go`)**

- Beim Beenden (SIGTERM, `ctx` endet) schickt der Reporter einmal eine Abmeldung an den Relay:
  dieselbe Route wie die Statusmeldung, mit `report_key` unterschrieben, Status „abgemeldet“.
  Ein Versuch, höchstens 5 Sekunden, kein Wiederholen; ein Fehler wird nicht geloggt. Die
  Beendigungsfrist des Pods (30 s) reicht dafür. Der Agent wartet beim Beenden auf diesen
  Versuch; heute läuft der Reporter nebenher und wird nicht abgewartet
  (`internal/agent/agent.go:268`).
- Keine Abmeldung, wenn der Agent nie eine Meldung losgeworden ist.
- Antwortet ein älterer Relay mit „ungültig“, ist das egal.
- Keine neuen Rechte, keine Chart-Änderung außer der Version.

**Relay**

- `pushproto`: Abmeldung als weiterer Statuswert der Meldung; Schlafzeit-Form; Feld
  `unreachable` an der Anmeldung (optional, Vorgabe aus).
- `store`: am Cluster die Schlafzeit und der Zeitpunkt der Abmeldung; an der Anmeldung der
  Schalter. Schema-Erweiterung ohne Datenverlust für bestehende Einträge.
- `pushapi`, zwei neue Routen, beide mit `subscribe_key` unterschrieben, mit Wiederholungsschutz
  und der vorhandenen Ratenbegrenzung für Anmeldungen:
  - Schlafzeit setzen oder löschen.
  - Stand lesen: Schlafzeit, Zeitpunkt der letzten Meldung, Zeitpunkt der Abmeldung. Sonst nichts.
  Beide in die OpenAPI-Beschreibung und in `Routes`.
- `notify`: Die Stille-Erkennung arbeitet aus dem Store (`last_report_at`, Abmeldung), nicht aus
  dem Speicher, damit sie einen Neustart übersteht. „Nicht erreichbar“, „nicht aufgewacht“ und
  „wieder erreichbar“ werden je Gerät wie die bisherigen Stände vermerkt (`last_notified`,
  `last_pushed`), damit nichts doppelt kommt.
- **Nach einem Neustart des Relays** gilt eine Schonfrist von 20 Minuten, in der keine der neuen
  Mitteilungen ausgelöst wird: Die Agenten melden in dieser Zeit ihren Stand neu. War der Relay
  selbst länger weg, zählt die Stille erst ab seinem Start.
- **Relay von außen nicht erreichbar** (Proxy davor, DNS, Netz), während er weiterläuft: Dann
  verstummen alle Cluster zugleich. Verstummt innerhalb eines 20-Minuten-Fensters mehr als die
  Hälfte der zuvor meldenden Cluster, und waren das mindestens drei, hält der Relay die neuen
  Mitteilungen zurück und schreibt eine Error-Zeile (höchstens eine je Minute). Sobald wieder
  Meldungen eintreffen, gilt dieselbe Schonfrist wie nach einem Neustart. *(meine Festlegung)*
- Die Lese-Route bekommt ein eigenes Kontingent je Cluster, getrennt von dem für Anmeldungen,
  und trägt die Gerätekennung im Pfad, damit zwei Geräte in derselben Sekunde nicht als
  Wiederholung gelten. *(meine Festlegung)*
- `deliver`/`apns`/`fcm`: drei neue Mitteilungsarten. Kein Detail-Blob.
- Zeitzonen-Daten müssen im Relay-Abbild vorhanden sein (eingebettet).
- Aufbewahrung: Ein Cluster wird heute nach 90 Tagen ohne Meldung gelöscht
  (`internal/relay/server/server.go:32`). Das bleibt; es reicht für jede Schlafzeit.

**Apps (iOS und Android, gleich)**

- Schalter „Nicht erreichbar“ bei den Mitteilungen; wird mit der Anmeldung zum Relay geschickt.
  Bestehende Anmeldungen übernehmen ihn beim nächsten Start der neuen App-Version (an).
- „Schlafzeiten“ auf der Cluster-Seite; nur sichtbar, wenn Push für den Cluster eingerichtet und
  bestätigt ist (sonst spricht die App nicht mit dem Relay, wie bisher).
- Die App hält Relay-Adresse und Schlüssel heute nur, solange auf dem Gerät mindestens ein
  Mitteilungs-Schalter an ist (`apps/ios/KubePulse/PushCoordinator.swift`, `applyPushOnce`).
  Das bleibt so: Ein Gerät mit allen Schaltern aus zeigt weder Schlafzeit noch „schläft bis …“,
  sondern wie heute den Verbindungsfehler. *(meine Festlegung: keine längere Schlüsselhaltung)*
- Ältere, selbst betriebene Relays lehnen das neue Feld der Anmeldung ab. Die App meldet sich
  dann einmal ohne das Feld an und blendet Schalter und Schlafzeiten für diesen Cluster aus.
  *(meine Festlegung)*
- Cluster-Liste und Cluster-Seite zeigen „schläft bis …“, „abgemeldet seit …“, „nicht erreichbar
  seit …“ und „sollte seit … wach sein“ statt des bloßen Verbindungsfehlers, in einer ruhigen
  Farbe für „schläft“ (kein Rot).
- Texte der drei Mitteilungen auf Deutsch und Englisch, wie bisher mit dem lokalen Clusternamen
  ergänzt; ist der Cluster in der App nicht mehr vorhanden, der allgemeine Text.
- Demo-Modus: ein schlafender Beispiel-Cluster, damit die Anzeige prüfbar ist.

**Doku und Rechtliches**

- `docs/` zu Push und Relay, README, Datenschutzhinweis der Website: Der Relay speichert
  zusätzlich Schlafzeit und Abmeldezeit je Cluster-Kennung, weiterhin ohne Namen.
- Reihenfolge beim Ausrollen: erst Relay, dann Agent (neue Version), dann die Apps.

## Dem Bauenden überlassen

- JSON-Formen, Spaltennamen, Routenpfade, Namen der Statuswerte und `loc-key`s.
- Wie die Stille-Prüfung im Notifier getaktet ist (vorhandener 15-Sekunden-Takt genügt).
- Aufteilung der Oberfläche im Einzelnen, solange sie zu den vorhandenen Mitteilungs-Schaltern
  passt.

## Offene Punkte für Marco

1. Wartungsfenster als eigener Entwurf danach, nicht in diesem Paket: einverstanden?
2. Ob Gardener den Agenten beim Einschlafen wirklich ordentlich beendet, zeigt erst der Test.
   Wenn nicht, bleibt die Anzeige bis zu 20 Minuten bei „Verbindungsfehler“; die Schlafzeit
   verhindert die Mitteilung trotzdem.

## Nachtrag (15.12.2026): Selbstprüfung des Relays

Beim Bau zeigte sich: Der Massenschutz greift erst, wenn genug Cluster zugleich fällig sind.
Weil die Agenten versetzt melden, bekommt bei einem Ausfall auf der Seite des Relays etwa die
Hälfte der Cluster vorher eine falsche Mitteilung. Marco hat entschieden, dass der Relay
zusätzlich seine eigene öffentliche Adresse prüft.

- **Einstellung:** `RELAY_PUBLIC_URL` (oder `--public-url`), die öffentliche Adresse ohne Pfad.
  Leer heißt: keine Selbstprüfung, alles wie bisher.
- **Prüfung:** alle 30 Sekunden `GET /healthz` über diese Adresse, ohne Weiterleitungen. Die
  Antwort muss von diesem Prozess stammen (Zufallswert hin, HMAC zurück), sonst zählt sie als
  Fehlschlag. So verschickt nach einem Umzug der alte Relay keine falschen Mitteilungen.
- **Wirkung:** Nach zwei Fehlschlägen in Folge bleiben Mitteilungen über stille Cluster liegen,
  ohne Haltegrenze, bis die Adresse wieder antwortet und 10 Minuten vergangen sind (zweimal die
  längste Pause eines Agenten zwischen zwei Versuchen). Rot, Gelb und Grün sind nicht betroffen.
- **Lieber eine Mitteilung zu viel:** Eine Prüfung, die seit dem Start nie gelang, hält nichts
  zurück und steht als Error im Log.
- **Grenze:** Die Prüfung läuft vom Relay aus. Erreicht er seine Adresse intern noch, die
  Agenten aber nicht, bleibt nur der Massenschutz.
