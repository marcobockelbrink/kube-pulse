# Plattform-Update: blaue Anzeige „Update läuft, 3 von 14 Knoten fertig“

Stand: 22.12.2026 · von Marco freigegeben (22.12.2026) · ergänzt `2026-12-19-node-lifecycle-design.md`
und `2026-12-22-node-reboot-gap-design.md` (dort als Weg C angekündigt)

## Warum

Am 22.12.2026 liefen 14 Knoten nacheinander durch ein Talos-Upgrade. Kube Pulse zeigte Rot, obwohl alles
geplant war. Das falsche Rot ist behoben (PR #163). Es fehlt noch, dass die App sagt, was los ist: Der
Betreiber soll auf einen Blick sehen, dass ein Update läuft und wie weit es ist.

## Ziele / Nicht-Ziele / Anti-Ziele

- Ziel: Läuft ein Update, ist der Cluster blau und zeigt Beginn und Fortschritt (iOS, Android, CLI).
- Ziel: Hängende Pods beim Leerräumen lösen während des Updates keine gelbe Mitteilung aus.
- Nicht-Ziel: Updates starten, steuern oder ihre Ziel-Version anzeigen. Der Agent liest nur.
- Nicht-Ziel: Mitteilungen oder Verlaufseinträge „Update begonnen/fertig“. Der Verlauf zeigt weiter
  die Ampel darunter, also auch Gelb während Blau.
- Anti-Ziel: Blau verdeckt einen echten Ausfall.
- Anti-Ziel: Blau bleibt stehen, obwohl nichts mehr passiert.

## Entscheidungen von Marco (22.12.2026)

- Eigene Anzeige „Update der Plattform läuft“, in Blau.
- Blau bleibt auch, wenn währenddessen Pods hängen oder abstürzen.
- Weg 1 (unten), samt vorgeschlagener Auslegung: Rot schlägt Blau, Ende spätestens nach 15 Minuten Ruhe,
  gelbe Mitteilung erst nach dem Update, reiner Autoscaler-Abbau ist kein Update, ersetzte Knoten zählen.

## Wege

- **1 (gewählt): Der Agent erkennt das Update und meldet es zusätzlich zur Ampel.** Kein Flackern zwischen
  zwei Knoten, alte Apps zeigen weiter die normale Ampel, der Relay bleibt unverändert. Braucht neuen
  Agenten und neue Apps.
- 2: Blau als vierte Ampelfarbe. Eigener Zustand auch in Verlauf und Mitteilungen, aber der Relay nimmt nur
  `green`/`yellow`/`red` an (`internal/relay/pushapi/handler.go`), alte Apps würden grau, und die Farbe
  darunter ginge verloren.
- 3: Nur die App rechnet aus „in Wartung“. Wenig Arbeit, aber Blau flackert zwischen zwei Knoten, und es
  gibt keinen verlässlichen Fortschritt.

## Regel im Agenten

„Autoscaler-Knoten“ heißt: `leaveReason` ergibt `autoscaler` (Taint des Cluster-Autoscalers oder von
Karpenter). „Gesperrt“ meint unten immer: gesperrt und kein Autoscaler-Knoten.

**Beginn.** Ein *geplanter Knotenwechsel* ist, bei synchronem Watch:
- ein gesperrter Knoten wird nicht bereit (Neustart, z. B. Talos), oder
- ein gesperrter Knoten verschwindet (Ersatz, z. B. GKE, Gardener).

Ein Wechsel allein ist noch kein Update, sondern nur vorgemerkt: Der Knoten ist „in Wartung“, die Ampel bleibt
wie sie ist (Marco, 22.12.2026: ein einfacher Neustart soll kein Update anzeigen). Ein Update läuft, sobald
eines dazukommt:
- **Neue Version:** Der Knoten kommt mit anderen Versionsangaben zurück als vor dem Neustart, oder es gibt
  einen seit dem Beginn erstellten Knoten mit anderen Angaben als der verschwundene. Verglichen werden
  `osImage`, `kernelVersion`, `kubeletVersion` und `containerRuntimeVersion` aus `status.nodeInfo`.
- **Zweiter Knoten:** Für einen weiteren Knoten beginnt ein geplanter Wechsel, bevor die Vormerkung abläuft.

Die Vormerkung läuft nach denselben Regeln ab wie ein Update (siehe Ende, 15 Minuten Ruhe). Wird sie zum
Update, zählt der erste Knoten mit; sein Beginn bleibt der Beginn. Eine Sperre allein merkt nichts vor.

Je Sperre zählt nur der erste Ausfall eines Knotens, als Wechsel, als Aktivität und als Pause. Ein dauerhaft
gesperrter, defekter Knoten, der immer wieder ausfällt, macht so weder aus einem einzelnen Neustart ein Update,
noch hält er Blau fest. (Nachtrag aus dem Review, 22.12.2026)

Als Beginn gilt beim Neustart der Anfang dieses Ausfalls. Beim Ersatz ist es der Zeitpunkt, zu dem der Agent die
Sperre des verschwundenen Knotens zuerst gesehen hat. GKE und Gardener stellen den neuen Knoten oft schon vor
der Sperre bereit; wurden Knoten höchstens 15 Minuten vor diesem Zeitpunkt erstellt, rückt der Beginn auf die
früheste dieser Erstellungen vor. So zählt auch der erste Ersatzknoten als fertig. War der Knoten beim Verschwinden
länger als die Wartungsfrist gesperrt, zählt nur diese Frist; eine tagealte Sperre verschiebt den Beginn nicht
um Tage. (Nachtrag aus dem Review, 22.12.2026)

**Fertig.** Ein Knoten zählt als fertig, wenn er bereit und nicht gesperrt ist und seit dem Beginn wieder
bereit wurde (`Ready.lastTransitionTime` ≥ Beginn) oder seit dem Beginn neu dazukam
(`creationTimestamp` ≥ Beginn). Gesamt ist die aktuelle Knotenzahl. Beides wird je Messung aus der
Knotenliste gerechnet, nicht mitgezählt; so stimmt es auch nach einem Neustart des Agenten.
Beim Ersetzen kann die Gesamtzahl vorübergehend um die Zusatzknoten steigen.

**Ende.** Das Update endet, sobald eines gilt:
- alle Knoten sind fertig und für jeden entfernten Knoten ist Ersatz da (Nachtrag aus Codacy, 23.12.2026), oder
- 15 Minuten lang gab es keine Aktivität. Aktivität sind: ein gesperrter Knoten wird nicht bereit, ein
  Knoten wird nach geplantem Ausfall wieder bereit, ein gesperrter Knoten verschwindet.

Die 15 Minuten ruhen, solange ein Knoten geplant ausgefallen und noch „in Wartung“ ist, sowie solange ein
seit dem Beginn gesperrter Knoten leergeräumt wird, je Knoten höchstens für die Wartungsfrist (Standard
30 min) ab Sperre. Eine dauerhaft gesetzte Sperre hält Blau damit nicht fest. Die 15 Minuten sind fest,
keine Einstellung. Beleg: Am 22.12.2026 lagen höchstens rund 7,5 Minuten zwischen zwei Knoten.

**Neustart des Agenten.** Beim Leerräumen zieht auch der Agent um; sein Gedächtnis ist dann weg. Das ist
der Normalfall, nicht die Ausnahme. Nach dem ersten synchronen Stand leitet er das Update deshalb ab:

1. Er nimmt alle Zeiten, zu denen ein Knoten zuletzt bereit wurde, und verkettet sie rückwärts ab jetzt,
   solange höchstens 15 Minuten dazwischen liegen (auch zwischen jetzt und der jüngsten).
2. Für die Kette zählen nur Neustarts: Knoten, die mehr als die Anlaufzeit nach ihrer Erstellung bereit
   wurden. Neue Knoten (Autoscaler) beginnen kein Update.
3. Umfasst die Kette mindestens zwei Knoten, läuft ein Update. Beginn ist die früheste Zeit der Kette. Bei
   genau einem Knoten ist er vorgemerkt; der nächste geplante Wechsel macht daraus ein Update.
4. Sind damit schon alle Knoten fertig, ist das Update zu Ende.

Ist in diesem ersten Stand ein Knoten gesperrt, gilt zusätzlich:
- Gesperrt und nicht bereit, noch in der Wartungsfrist: Ein Knoten in der Kette genügt, denn dieser ist der
  zweite. Die Kette wird ab dem Anfang dieses Ausfalls gebildet statt ab jetzt. Ist sie leer, ist der Knoten
  nur vorgemerkt.
- Gesperrt und bereit (wird leergeräumt): Ein Knoten in der Kette genügt, und die Lücke zwischen jetzt und der
  jüngsten Zeit darf bis zur Wartungsfrist reichen. Ist die Kette leer, läuft kein Update.
- Wann eine vorgefundene Sperre gesetzt wurde, ist unbekannt; sie zählt ab dem Start des Agenten.

Beginnt ein Update später regulär und hat dieser Prozess noch kein Ende eines Updates gesehen, wird der
Beginn mit derselben Kette nach hinten verlängert (dann reicht ein Knoten in der Kette). So zeigt der neue Agent wieder „5 von 14“
statt „0 von 14“. Jede Replika rechnet für sich.

**Ampel.** `status` bleibt unverändert Grün/Gelb/Rot. Das Update steht daneben, auch bei Rot.

## Protokoll

Neues Feld in `Pulse`; ungesetzt heißt: kein Update oder älterer Agent.

```proto
// Rolling platform update: nodes are restarted or replaced one after the
// other. Unset while none is running and from agents older than this field.
// Never changes the light.
PlatformUpdate platform_update = 30;

message PlatformUpdate {
  google.protobuf.Timestamp since = 1;
  int32 nodes_done = 2;
  int32 nodes_total = 3;
}
```

Keine neue Protokollstufe, keine neuen Rechte, keine Einstellung, kein Knotenname im neuen Feld.

## Mitteilungen

Der Relay bleibt unverändert. Der Agent entscheidet, welchen Status er ihm meldet:

- Rot wird immer sofort gemeldet.
- Ist die Ampel während eines Updates gelb und war die letzte bestätigte Meldung dieser Replika grün, meldet
  er weiter grün. Das gilt auch, wenn die Replika noch nichts gemeldet hat (sie ist gerade umgezogen).
- War die letzte Meldung gelb oder rot, meldet er Gelb wie heute. So behauptet keine Mitteilung „wieder
  grün“, solange Pods hängen.
- Nach Gelb oder Rot zählt Grün erst wieder als letzte Meldung, wenn der Relay es 6 Minuten durchgehend bestätigt
  hat (so lange kann der Relay mit „wieder grün“ warten: 2 min Grün, 5 min Abstand zur letzten Mitteilung). Eine einzelne grüne Messung zwischen zwei Knoten löst
  so keine falsche Entwarnung aus. Bleibt die Antwort des Relays auf Gelb oder Rot aus, gilt die Meldung als
  möglicherweise zugestellt. (Nachtrag aus dem Review, 22.12.2026)
- Solange der Watch nach dem Start noch nicht synchron ist, weiß der Agent nicht, ob ein Update läuft. Eine gelbe
  erste Meldung hält er so lange zurück, höchstens 2 Minuten. Danach gilt die normale Regel, auch wenn der Watch
  nie synchron wird. Grün und Rot gehen sofort raus.
- Endet das Update und ist es noch gelb, geht Gelb mit der nächsten Messung raus.

## Apps (iOS und Android gleich)

Blau ist ein Anzeigezustand neben der Ampel, wie „schläft“, **kein** neuer Wert in `Light`: Die Werte
stehen im gespeicherten Verlauf. Blau gilt, wenn der Puls frisch ist, `platform_update` gesetzt ist und die
Ampel grün oder gelb ist. Rot bleibt rot, veraltete Daten bleiben grau.

Übersicht, Cluster-Zeile (Punkt blau, Text rechts):

```
🔵 Hetzner Prod          Update läuft · 3 von 14
```

Cluster-Seite, Kopf in Blau mit kreisenden Pfeilen (Symbol steht still, keine Animation):

```
 (↻)  Hetzner Prod
      Plattform-Update läuft · 3 von 14 Knoten fertig
 ┌─────────────────────────────────────────────┐
 │ Plattform-Update                 seit 17:21 │
 │ ███░░░░░░░░░░                3 von 14 fertig │
 └─────────────────────────────────────────────┘
 NODES   worker-2   in Wartung · 2 min
 PODS    … Pods mit Problemen, wie heute
```

- Die Karte „Plattform-Update“ steht direkt unter dem Kopf, auch wenn der Cluster rot ist.
- Pod-, Rollout- und Knotenlisten bleiben unverändert.
- Großes Licht: Reihenfolge grün < blau < grau < gelb < rot. Blau verdeckt also weder einen Cluster ohne
  Verbindung noch Probleme in einem anderen Cluster. Ist Blau das Schlimmste, ist das Licht blau und der Satz lautet
  „Hetzner Prod: Plattform-Update läuft · 3 von 14 Knoten fertig“. Die Clusterliste sortiert gleich.
- „N nicht grün“ in der Unterzeile zählt blaue Cluster nicht mit.
- Farbe: klares Himmelblau, deutlich anders als das Blauviolett von „schläft“ (`0x6366F1`). Startwerte hell/dunkel:
  Kern `0x0EA5E9`, Symbolfarbe `0x082F49`, Punkt `0x0284C7`/`0x38BDF8`, Kopf `0xE0F2FE`/`0x082F49`,
  Zweitschrift `0x0369A1`/`0x7DD3FC`. Beide Apps nutzen dieselben Werte.
- Symbol: kreisende Pfeile, iOS `arrow.triangle.2.circlepath`, Android das passende Material-Symbol.
  Die Farbe ist nie das einzige Zeichen; VoiceOver und TalkBack lesen im Kopf der Cluster-Seite
  „Plattform-Update läuft, 3 von 14 Knoten fertig“, in der Übersicht den sichtbaren, kürzeren Text.
- Werte vom Agenten werden begrenzt: fertig zwischen 0 und gesamt; bei gesamt ≤ 0 nur „Plattform-Update läuft“.
- Texte Deutsch und Englisch („Platform update in progress · 3 of 14 nodes done“).

CLI: eine Zeile `platform update: 3/14 nodes done, since 17:21` in der Puls-Ausgabe.

## Grenzen

- Blau kommt erst, wenn der erste Knoten mit neuer Version zurück ist, ohne Versionswechsel erst beim zweiten
  Knoten. Bis dahin kann auch eine gelbe Mitteilung kommen.
- Startet jemand zwei oder mehr Knoten kurz nacheinander geplant neu, zeigt die App „Plattform-Update“, auch ohne
  neue Version.
- Startet der Agent neu, kurz nachdem zwei oder mehr Knoten ungeplant ausgefallen und zurück sind, hält
  er das für ein Update. Das verdeckt höchstens Gelb für 15 Minuten, nie Rot.
- Startet der Agent neu, bevor zwei Knoten durch sind, oder werden Knoten ersetzt statt neu gestartet,
  kann Blau bis zum nächsten geplanten Knoten fehlen. In dieser Zeit kann auch eine gelbe Mitteilung kommen.
- Nach jedem Start des Agenten kann eine gelbe Mitteilung bis zu 2 Minuten später kommen als heute.
- War der Cluster schon vor dem Update gelb und zieht der Agent um, kann eine Mitteilung „wieder grün“
  kommen, obwohl noch Pods hängen. Nach dem Update folgt dann wieder Gelb.
- Fällt ein gesperrter Knoten vor seinem eigentlichen Neustart schon einmal kurz aus, zählt nur dieser kurze Ausfall.
  Blau kann dann bis zum nächsten Knoten fehlen. Rot ist nicht betroffen.
- Startet der Relay neu, bevor er „wieder grün“ gemeldet hat, kann diese Mitteilung verspätet kommen, wenn während des
  Updates schon wieder Pods hängen.
- Fehlt am Ende noch ein Ersatzknoten oder wurde ein Knoten ersatzlos entfernt, steht dort bis zu 15 Minuten
  „14 von 14 fertig“ in Blau.
- Ein währenddessen vom Autoscaler ergänzter Knoten zählt als Ersatz. Blau kann dann vor dem letzten Ersatz enden.
- Karpenter ersetzt Knoten bei Updates mit demselben Taint wie beim Abbau; das wird nicht blau.
- Wird nur ein Teil der Knoten aktualisiert, erreicht die Anzeige nicht „14 von 14“ und endet nach
  15 Minuten Ruhe.
- Ohne synchronen Watch gibt es kein Update, nur die Ampel.

## Umfang und Reihenfolge

1. Agent: `internal/pulse` (Tracker, Messung), `internal/server` (Feld), `internal/push` (Mitteilung), CLI,
   `proto`, `docs/architecture.md` (DE und EN).
2. iOS und Android samt Demo-Zustand für Screenshots.

Agent und Apps sind unabhängig auslieferbar. Release und Ausrollen nur auf Marcos Zuruf.

## Tests

Agent, mit gestellter Uhr:
1. Ein Knoten gesperrt, neu gestartet, gleiche Version → kein Update, auch nicht danach. Kommt er mit
   neuer Version zurück → Update läuft, 1 von 3. Gleiche Version, aber ein zweiter folgt nach 8 min → Update
   läuft, 1 von 3, Beginn beim ersten. Zweiter erst nach 20 min → kein Update.
2. Zwischen zwei Knoten (8 min Pause) läuft das Update weiter; nach 15 min Ruhe ist es zu Ende.
3. Alle Knoten fertig → sofort zu Ende.
4. Nur gesperrt, ohne Neustart → kein Update. Autoscaler-Taint, Knoten verschwindet → kein Update.
5. Gesperrter Knoten verschwindet, neuer mit anderer Version kommt dazu → Update läuft, neuer Knoten zählt als
   fertig; gleiche Version → kein Update;
   ebenso läuft es, wenn der neue mit anderer Version vor der Sperre des alten da war.
6. Ausfall ohne Sperre während des Updates → Ampel rot, Update weiter gemeldet.
7. Dauerhaft gesperrter Knoten hält das Update nicht über die Wartungsfrist hinaus fest.
8. Neuer Tracker mitten im Update (zwei Knoten durch) → Update läuft mit richtigem Beginn und Stand.
   Neuer Tracker nach Skalierung nach oben → kein Update. Neuer Tracker, während ein Knoten seit 20 min
   leergeräumt wird oder gerade neu startet, mit einem schon fertigen Knoten → Update läuft; ohne
   fertigen Knoten → kein Update.
9. Mitteilung: Gelb im Update nach Grün → nicht gemeldet; Ende und noch gelb → gemeldet; Rot → sofort;
   letzte Meldung gelb → Gelb bleibt; erste Messung gelb ohne synchronen Watch → zurückgehalten, nach
   2 min gemeldet.

Apps, je Plattform: blau bei grün und gelb darunter; rot bleibt rot; veraltet bleibt grau; Reihenfolge und
Sortierung; Begrenzung unsinniger Zahlen; Puls ohne das Feld wie heute; Verlauf von vorher bleibt lesbar.

Nicht automatisch prüfbar: ein echtes Upgrade. Das zeigt sich beim nächsten Talos-Upgrade und auf
GKE-Staging.

## Bleibt dem Bauenden überlassen

Aufteilung des Codes, Namen, genaue Höhe des Balkens, Android-Symbol (das Kern-Paket der Material-Symbole ist
eingebunden; fehlt es dort, ein eigenes Vektorbild).
