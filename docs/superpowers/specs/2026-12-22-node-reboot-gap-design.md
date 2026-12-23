# Knoten-Neustart: Sperre merken, bis der Knoten wieder bereit ist

Stand: 22.12.2026 · von Marco freigegeben (22.12.2026) · ergänzt `2026-12-19-node-lifecycle-design.md`

## Warum

Bei einem Talos-Upgrade (22.12.2026, 14 Knoten nacheinander) wurde die Ampel rot, obwohl alles
geplant war. Talos sperrt den Knoten, räumt ihn leer und startet ihn neu. Danach hebt es die Sperre
auf, sobald der Kubelet wieder läuft, der Knoten wird aber erst rund 8 Sekunden später bereit.
In dieser Lücke ist er „nicht bereit und nicht gesperrt“, also für `nodeState`
(`internal/pulse/nodes.go`) ein Ausfall. Eine Messung (alle 30 s) in der Lücke genügt für Rot.

Beleg: Knoten-Ereignisse (`NodeSchedulable` 16:42:36Z, `NodeReady` 16:42:45Z) und
Agent-Messungen in oder am Rand einer Lücke (16:55:23Z, 16:55:27Z, 17:05:23Z). Die Farbe steht nicht im Log;
der Zusammenhang mit dem gemeldeten Rot ist sehr wahrscheinlich, nicht bewiesen.

## Ziele / Nicht-Ziele / Anti-Ziele

- Ziel: Ein geplanter Neustart färbt nicht rot, auch wenn die Sperre vor „bereit“ wegfällt.
- Nicht-Ziel: „Upgrade läuft, 3 von 14 fertig“ anzeigen (eigener Entwurf danach).
- Anti-Ziel: Ein Ausfall ohne vorherige Sperre wird später oder gar nicht rot.

## Wege

- **A (gewählt, Marco 22.12.2026): Sperre merken.** Trifft genau den Fall, echte Ausfälle bleiben
  sofort rot. Braucht Gedächtnis im Agenten.
- B: Rot erst nach zwei Messungen. Einfach, verzögert aber jeden echten Alarm um 30 s.
- C: A plus Upgrade-Anzeige. Agent, iOS und Android; folgt danach.

## Regel

- Der `NodeTracker` (beobachtet die Knoten schon per Watch) merkt sich je Knoten „geplant“, wenn
  er während des Nicht-bereit-Seins oder direkt davor gesperrt war oder einen Autoscaler-Taint hatte.
- Das Merkmal bleibt, bis der Knoten wieder bereit ist, und wird dann gelöscht.
- `nodeState` wertet „geplant“ wie eine bestehende Sperre: „in Wartung“ innerhalb der
  eingestellten Wartungsfrist (Standard 30 min), danach rot. Die Frist zählt ab Beginn des
  Ausfalls, auch solange der Knoten gesperrt ist; ein Wechsel zwischen `False` und
  `Unknown` startet sie nicht neu (Befunde aus Review und Codacy).
- Der nächste Ausfall ohne Sperre ist wieder sofort rot.

## Grenzen

- Das Gedächtnis liegt im Prozess. Startet der Agent genau in der Lücke, kann er rot melden.
  Jede Replika merkt es sich selbst.
- Fällt ein Knoten nach einem geplanten Neustart wirklich aus, bevor er bereit war, wird das erst
  nach der Wartungsfrist rot. Das gilt heute schon, solange er gesperrt bleibt.
- Ohne synchronen Watch gilt die heutige Regel.
- Wird der Knoten in den Millisekunden zwischen Abruf und Auswertung der Liste bereit, kann eine
  Runde noch rot werden. Bewusst in Kauf genommen.
- Verpasst der Watch durch eine Unterbrechung das „bereit“ zwischen zwei Ausfällen, gelten Sperre
  und Beginn des alten Ausfalls weiter, höchstens bis zum Ende der alten Frist. Ein
  zweiter geplanter Neustart kann dann zu früh rot werden.
- Verschwundene Knoten werden unverändert eingeordnet.
- Nachtrag 23.12.2026: Die angezeigte Dauer „nicht bereit seit“ zählt ebenfalls ab Beginn des
  Ausfalls (`outageStart`), nur für die Anzeige, nicht für die Farbe. Verpasst der Watch das
  „bereit“ zwischen zwei Ausfällen, steht dort der ältere Beginn, bis der Knoten wieder bereit ist.

## Umfang

Nur der Agent (`internal/pulse/nodes.go`, `pulse.go`). Keine neuen Rechte, kein neues
Protokollfeld, keine App-Änderung: die Apps kennen „in Wartung“ schon.

## Tests

1. Gesperrt → nicht bereit → Sperre weg, noch nicht bereit → grün, „in Wartung“.
2. Danach bereit, später nicht bereit ohne Sperre → sofort rot.
3. Sperre weg, aber über die Wartungsfrist hinaus nicht bereit → rot.
4. Nie gesperrt, nicht bereit → sofort rot (besteht: `TestPlainNotReadyRed`).
