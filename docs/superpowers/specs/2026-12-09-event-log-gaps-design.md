# Ereignis-Log: ehrliche Lücken – Entwurf

Stand 09.12.2026, Entscheidung Marco: Weg A.

## Warum

Der Verlauf in der App soll stimmen. Die Zeile „Lücke im Agent-Verlauf“ soll
nur erscheinen, wenn dem Verlauf für einen Zeitraum wirklich nicht zu trauen
ist – und dann verständlich erklärt sein (ⓘ-Knopf mit Hilfe). Am besten
entsteht sie gar nicht erst.

Heute gibt es zwei Fehler (Rest aus PR #23):

1. **Fehlalarm:** Bei mehreren Replikas (Standard: 2) meldet jede ihren
   eigenen Startzeitpunkt (`recording_since`). Startet eine neu und die App
   fragt genau diese, zeigt die App „Agent neu gestartet“, obwohl die andere
   Replika lückenlos aufgezeichnet hat. Auch das Kürzen auf 200 Einträge /
   7 Tage wird als „neu gestartet“ beschriftet.
2. **Fehlende Werte:** Die App holt nur Einträge ab dem neuesten bekannten
   Zeitpunkt. Ein kurzes Rot, das nur eine hinterherhinkende Replika sah,
   kann dauerhaft fehlen.

## Ziele

- Lücken-Zeile nur, wenn keine Replika durchgehend aufgezeichnet hat.
- Gekürzter Verlauf (Grenze 200 / 7 Tage) bekommt einen eigenen, ehrlichen
  Text statt „neu gestartet“.
- Jede Lücken-Zeile hat einen ⓘ-Knopf mit kurzer Erklärung.
- Beim Öffnen der App (je Vordergrund-Sitzung) einmal den ganzen Verlauf
  holen, danach wie bisher nur Neues.

## Nicht-Ziele / Grenzen

- Kein Abgleich der Replikas untereinander (Weg C verworfen: neuer interner
  Kanal, mehr Angriffsfläche).
- Agent bleibt rein lesend: nur `get/list/watch` auf Pods, keine neuen Rechte.
- Ältere Agents ohne das neue Feld funktionieren weiter (App fällt auf das
  heutige Verhalten zurück).

## Weg A (gewählt)

Der Agent kennt seine Geschwister. Er liest Pods ohnehin clusterweit.

**Agent**
- Neues Feld in `ListEventsResponse`: `covered_since` – seit wann mindestens
  eine laufende, bereite Agent-Replika durchgehend aufzeichnet. Berechnet aus
  den Pods mit denselben Selector-Labels im eigenen Namespace: frühester
  `status.containerStatuses[].state.running.startedAt` unter den Ready-Pods.
  Namespace und Labels kommen per Downward API / Umgebungsvariablen ins Pod.
- Neues Feld `truncated_before`: gesetzt, wenn diese Replika ältere Einträge
  wegen der Grenze verworfen hat (Zeit des ältesten noch vorhandenen
  Eintrags). Bestehendes `recording_since` bleibt unverändert (Abwärts-
  kompatibilität).
- Ist die Pod-Abfrage nicht möglich (Fehler, kein Treffer), meldet
  `covered_since` den eigenen Start dieser Replika (ehrlich: mindestens sie
  hat seitdem aufgezeichnet). Nur alte Agents ohne das Feld → App wie heute.
  (Entscheidung beim Planen: so bleibt die Kürzung auch dann richtig
  beschriftet, wenn die Pod-Liste fehlt.)

**App**
- Lücke nur, wenn `covered_since` (sonst `recording_since`) später liegt als
  der letzte bekannte Eintrag + 120 s.
- Gekürzter Verlauf: eigener Eintrag „Ältere Einträge nicht mehr verfügbar“
  statt „neu gestartet“ – nur wenn dadurch wirklich etwas fehlt, das die App
  noch nicht hat.
- Erster Abruf je Vordergrund-Sitzung: vollständig (`since` leer).
- ⓘ-Knopf an Lücken-Zeilen öffnet eine kurze Erklärung (de/en), z. B.:
  „Zwischen X und Y lief kein Agent im Cluster. Farbwechsel in dieser Zeit
  sind nicht erfasst – der Verlauf kann hier unvollständig sein.“

## Restrisiko (bewusst)

Startet eine Replika neu und die App erreicht über längere Zeit nur diese,
fehlen deren fehlende Einträge in der App, ohne Lücken-Zeile – bis die App
die andere Replika erreicht (neue Verbindung je Vordergrund-Sitzung, der
Load Balancer verteilt neu). Kein Wert ist falsch, nur später da.

## Dem Umsetzer überlassen

Name der Umgebungsvariablen, genaue Hilfe-Texte (Marco liest gegen),
Darstellung des ⓘ (Sheet oder Popover).

## Tests (zuerst, mit Marco besprochen)

- Agent: zwei Ready-Pods, einer neu → `covered_since` = Start des älteren.
- Agent: Pod-Liste nicht lesbar → `covered_since` = eigener Start.
- Agent: Kürzung → `truncated_before` gesetzt.
- App: Neustart einer Replika bei abgedecktem Zeitraum → keine Lücken-Zeile.
- App: alle Replikas neu → Lücken-Zeile mit ⓘ.
- App: Kürzung → Text „Ältere Einträge …“, nicht „neu gestartet“.
- App: erster Abruf nach Vordergrund ist vollständig, danach inkrementell.
