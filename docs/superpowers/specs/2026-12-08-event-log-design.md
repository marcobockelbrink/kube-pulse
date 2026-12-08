# Design: Ereignis-Log (Verlauf) für kube-pulse

Stand: 2026-12-08 · Status: freigegeben von Marco („klingt gut.. leg los“, 2026-12-08)

## Absicht
Marco will in der App sehen, **was passiert ist**: wann welcher Cluster rot/gelb/grün
wurde und warum, plus Ereignisse der App selbst (Anmeldung, Gerät, Verbindung). Auch
Wechsel, die passierten, während die App zu war.

## Entscheidungen von Marco (2026-12-08)
- Umfang: Farbwechsel **und** Anmeldungen/Geräte/Verbindung.
- Quelle: **beides** – Farbwechsel vom Agenten, App-Ereignisse lokal, in einer Liste.

## Ziele
### Agent
- Je Replika ein Ringpuffer im Speicher mit den letzten Ampelwechseln: höchstens
  200 Einträge und höchstens 7 Tage alt. Eintrag: Zeit, alte Farbe, neue Farbe,
  Gründe (wie im Puls: nicht bereite Nodes, crashende Pods – gleiche Kappung 20 /
  253 / 64 Bytes, Steuerzeichen entfernt), Replika-unabhängige ID
  (Hash aus Zeit + Farben + Gründen) für das Zusammenführen.
- Erster Puls nach dem Start erzeugt einen Eintrag „Start: <Farbe>“ (Beginn des
  Gedächtnisses); die Antwort nennt `since` (Start der Aufzeichnung).
- Neue Lese-RPC `ListEvents(ListEventsRequest{ since })` im `PulseService`
  (additiv, proto-kompatibel), Antwort höchstens 200 Einträge, neueste zuerst.
  Gleiche Absicherung wie `GetPulse`: mTLS, DPoP-Bindung, RBAC `get pulses`,
  Audit-Zeile. Keine neuen Rechte, nichts im Cluster gespeichert.
- CLI: `kubepulse events` zeigt den Verlauf (gleiche Bereinigung wie `get`).

### App
- Lokales Ereignis-Log (Datei in Application Support, Dateischutz wie die
  Cluster-Liste, nicht im Backup), je Cluster höchstens 200 Agent-Wechsel + 100 App-Ereignisse, 7 Tage (geändert nach Sicherheits-Review: ein Agent darf andere Cluster nicht verdrängen). Replikas werden inhaltlich zusammengeführt (gleicher Cluster, gleiche Farben und Gründe, höchstens 120 s Abstand).
- App-Ereignisse: Cluster hinzugefügt/entfernt, Gerät registriert/erneuert,
  Anmeldung nötig, keine Berechtigung, Verbindung verloren/wiederhergestellt
  (Wechsel des Zustands, nicht jeder Wiederholungsversuch).
- Agent-Farbwechsel: beim Verbinden und danach in Abständen (nicht öfter als
  1×/min im Vordergrund) per `ListEvents` holen, mit gespeicherten zusammenführen
  (Duplikate über die ID), damit der Wechsel zwischen Replikas und Neustarts keine
  Lücken reißt, soweit eine Replika sie kennt. Hinweis „Agent-Verlauf seit …“.
- Anzeige: im Detail eines Clusters die letzten Einträge + „Alle anzeigen“; in der
  Übersicht ein Knopf „Verlauf“ für alle Cluster, neueste oben. Farbwechsel mit
  farbigem Punkt (Symbol + Helligkeit wie die Ampel), App-Ereignisse grau. de + en.
- Entfernen eines Clusters löscht dessen Einträge; die Neuinstallations-Löschung
  gilt auch für das Log.

## Nicht-Ziele
- Speichern im Cluster (ConfigMap/CRD) – Agent bleibt ohne Schreibrechte.
- Push/Benachrichtigungen (eigener Schritt; nutzt später dieselbe Wechsel-Erkennung).
- Export des Logs, Suche/Filter.

## Anti-Ziele
- Tokens, Zertifikate oder Gerätedaten im Log.
- Mehr Daten als der Puls heute schon liefert.

## Ansätze
| | Weg | Abwägung |
|---|---|---|
| A | nur App-lokal | einfach, aber Lücken, wenn die App zu ist |
| B | nur Agent | vollständig für Farbwechsel, App-Ereignisse fehlen |
| **C (gewählt)** | beides, zusammengeführt | vollständig; Agent-Gedächtnis je Replika und flüchtig |

## Tests
- Agent: Ringpuffer (Kappung 200, Alter 7 Tage), Eintrag nur bei Farbwechsel,
  Start-Eintrag, Bereinigung der Gründe, `ListEvents` mit/ohne `since`, Absicherung
  (unbound Token, fremdes Gerät, RBAC nein → abgelehnt), Proto-Kompatibilität.
- E2E (docker-lab): crashender Pod → Eintrag grün→gelb, Löschen → gelb→grün.
- App: Zusammenführen ohne Duplikate über zwei Replikas, Kappung, Löschen beim
  Entfernen, App-Ereignisse nur bei Zustandswechsel, Anzeige-Texte de/en.

## Für den Umsetzenden offen
- Feldnamen im Proto, Abfrage-Intervall im Rahmen oben, Layout-Details im Stil der
  bestehenden Bildschirme.
