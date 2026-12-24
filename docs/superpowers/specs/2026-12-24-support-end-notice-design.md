# Mitteilung vor dem Support-Ende

Stand: 24.12.2026 · von Marco freigegeben am 24.12.2026 („Ich nehme alle Vorschläge an“)

Stufe C zu „Versionen im Cluster-Detail“ (`2026-12-23-cluster-versions-design.md`, Stufe B).

## Warum

Marco (23.12.2026): „Generell eine wichtige Info wenn man über Updates etc nachdenkt“ und „B, und C danach gern auch“.
Stufe B zeigt das Support-Ende nur dem, der ins Cluster-Detail schaut.

## Ziele / Nicht-Ziele / Anti-Ziele

- Ziel: Man erfährt 60 Tage und 14 Tage vorher und am Ende, dass die Kubernetes-Version eines Clusters keinen Support
  mehr hat, auch bei geschlossener App.
- Nicht-Ziel: Mitteilung über neue Patches (etwa monatlich; wichtige Lücken meldet der CVE-Hinweis).
- Nicht-Ziel: Mitteilung über Kubelets, die hinter dem API-Server zurückliegen, oder über das Ende von Talos & Co.
- Anti-Ziel: Relay, Apple oder Google bekommen Version oder Zeitpunkt genannt (was sich trotzdem schließen lässt: siehe Teile). Anti-Ziel: Die Ampel ändert sich.

## Was man sieht

Titel „Cluster {Name}“ wie bei den anderen Hinweisen.

| Zeitpunkt | mit „Details mitsenden“ |
|---|---|
| 60 Tage vorher | Kubernetes 1.35: Support endet in 60 Tagen (28.02.2027) |
| 14 Tage vorher | Kubernetes 1.35: Support endet in 14 Tagen (28.02.2027) |
| danach | Kubernetes 1.35: Support endete am 28.02.2027 |

Ohne Details steht bei allen drei: „Support-Ende der Kubernetes-Version: Näheres in der App“. Ein Zeitpunkt würde
die Nebenversion verraten.

- Die Tage rechnet die App aus dem Datum im Kurztext (0 = „heute“, 1 = „morgen“, vorbei = „endete am“). Das Datum ist
  ein UTC-Tag wie in Stufe B.
- Schalter „Support-Ende“ je Cluster und in der Voreinstellung für neue Cluster, unter „Verschwundene Nodes“. Nur an
  oder aus, keine Wahl des Zeitpunkts. Der Hinweistext nennt die drei Zeitpunkte und dass Anbieter-Versionen ausgenommen sind.
- Kennt der Relay die Art nicht, merkt die App das bei der ersten Anmeldung damit: Der Schalter springt zurück, ist
  gesperrt und sagt warum. Einmal am Tag fragt sie still neu, wie bei den Nodes.

## Regeln

- **Version:** Es zählt nur die des API-Servers, auf die Nebenversion gekürzt (`1.35`). Hinter „1.35.4 → 1.35.12“
  steht also derselbe Hinweis.
- **Zeitpunkte:** 60 Tage vorher, 14 Tage vorher, nach dem letzten Tag (der zählt noch ganz als unterstützt, wie in
  Stufe B). Jeder ist ein eigener Hinweis mit eigenem Tag; der Agent meldet immer nur den aktuellen.
- **Einmal:** Je Version und Zeitpunkt höchstens eine Mitteilung je Gerät, auch wenn sich das Support-Ende verschiebt,
  zwei Replikas verschieden gehende Uhren haben oder der Relay neu startet. Ausnahme: Sind alle Schalter eines Clusters
  aus, vergisst der Relay das Gerät; nach dem Einschalten kommt der aktuelle Hinweis noch einmal.
- **Uhrzeit:** Der Wechsel zählt erst ab 08:00 UTC (9 oder 10 Uhr in Deutschland), sonst käme die Mitteilung mitten in
  der Nacht. Die Farbe in der App wechselt weiter um 00:00 UTC.
- **Später dazugekommen:** Wer den Schalter erst in den letzten 14 Tagen oder nach dem Ende einschaltet, bekommt einmal
  den aktuellen Hinweis, nicht die früheren.
- **Nach dem Update:** Der Hinweis verschwindet still, keine „behoben“-Mitteilung. Die neue Version ist ein neuer
  Hinweis und meldet erst, wenn ihr eigenes Ende näher rückt. Auch ein Rückschritt auf die alte Version meldet nicht erneut.
- **Anbieter-Versionen** (GKE, EKS, k3s …, `managed` in Stufe B): nie ein Hinweis. Gardener ist am Namen nicht zu
  erkennen und meldet deshalb nach dem Kubernetes-Projekt.
- **Keine Aussage** (Version nicht lesbar, noch keine Liste, Version nicht in der Liste): Die Art fehlt im Bericht, der
  Stand beim Relay bleibt. Schaltet jemand genau dann ein, kommt womöglich erst der nächste Zeitpunkt; das gilt heute für
  alle Hinweisarten und wird hingenommen. Eine alte Liste gilt weiter, das Support-Ende ändert sich kaum.
- **Unterstützt und noch mehr als 60 Tage, oder Anbieter-Version:** leere Liste.

## Wege

1. **Neue Hinweisart über Agent und Relay (gewählt, Marco 24.12.2026: „Weg 1“):** Kommt bei geschlossener App an und
   nutzt die vorhandene Technik (`cve`, `cert`, `node`). Braucht Änderungen an Relay, Agent und beiden Apps.
2. Die App plant die Erinnerung selbst: weniger Arbeit, stimmt aber nur, wenn man die App ab und zu öffnet, und könnte
   nach einem Update falsch erinnern.
3. Der Relay entscheidet selbst: Er müsste die Versionen kennen (Anti-Ziel).

## Teile

- **Vertrag (`internal/pushproto`):** Art `support` mit einer Stufe `due`; `ExplicitResolveKinds["support"]`. Tag =
  `NoticeTag(detail_key, "support", "1.35/60")` (ebenso `/14`, `/end`), für den Relay nicht rückrechenbar. Kurztext
  `{"v":"1.35","e":"2027-02-28"}`, verschlüsselt wie die anderen. Neue Beispiele in `testdata/push/vectors.json`.
- **Warum nicht Stufen wie bei `cert`:** Die Stufe geht im Klartext an Relay, Apple und Google. Weil Support-Enden etwa
  vier Monate auseinanderliegen, verriete „noch 60 Tage“ die Version. Außerdem senkt der Relay den Vermerk, wenn die
  Stufe sinkt, und meldete dann doppelt.
- **Was sich noch schließen lässt:** Der Relay sieht, wann ein Hinweis zum ersten Mal kommt, Apple und Google sehen Art und
  Zeitpunkt des Pushs. Fällt das genau auf 60 Tage vor einem Support-Ende, lässt sich die Nebenversion vermuten. Ganz
  vermeiden ließe sich das nur ohne Mitteilung. Die Datenschutzseite sagt es ehrlich.
- **Bekannte Grenze:** Meldet sich ein Gerät genau dann neu an, wenn zwei Replikas am Wechsel verschiedene Zeitpunkte
  melden, bekommt es beide Hinweise. Das Fenster dauert höchstens 20 Minuten.
- **Relay (`internal/relay/notify`):** Regel wie `node` (`explicitResolve`, kein Aufstieg), nie `renewed` vom Agenten.
  Keine neue Tabelle, keine neue Adresse. OpenAPI und `relay.md` ergänzen.
- **Caddy:** Eine Art mehr hebt die größte Statusmeldung von 100 auf 124 KiB. `max_size` für `@push` steigt in beiden
  Dateien auf 128 KiB, sonst schlägt `TestCaddyfilesAllowLargestStatusReport` fehl.
- **Agent (`internal/push`):** neue Quelle aus `ClusterInfo` (Stufe B), Uhr des Agenten. Ein älterer Relay lässt
  unbekannte Arten fallen; lehnt er den Bericht ab, wird `support` als Erstes weggelassen (`dropOrder`). Keine neuen
  Rechte im Cluster.
- **Apps:** Schalter, Anmeldung mit `notice_min` `{"support":"due"}`, Rückfall ohne `support` bei älterem Relay, Text der
  Mitteilung (iOS in der Notification-Extension), Deutsch und Englisch, VoiceOver/TalkBack. Ein Tipp öffnet den Cluster.
- **Texte:** Der Hinweis `add.push.defaultsNote` und die Datenschutzseite nennen die ab Werk eingeschalteten
  Mitteilungen und bekommen „Support-Ende“ dazu.

## Bestehende Cluster

- Neue Cluster: an. Voreinstellung für neue Cluster: an, wenn dort überhaupt etwas an ist.
- Bestehende Cluster: Das Update der App schaltet still mit ein, wie bei Zertifikaten und Nodes, wenn für den Cluster
  schon Mitteilungen an sind. Wer alles aus hat, bekommt nichts dazu.

## Tests (Verhalten)

1. Noch 61 Tage → nichts; 60 → erster Hinweis, aber erst ab 08:00 UTC; 14 → zweiter; letzter Tag → nichts Neues; Tag
   danach → dritter.
2. Jeder kommt einmal: zwei Replikas mit verschiedenen Uhren, Neustart von Agent und Relay, Support-Ende verschiebt sich
   vor und zurück.
3. Einschalten bei 10 Tagen Rest → eine Mitteilung, nicht zwei.
4. Update auf 1.36 → still. Patch-Update innerhalb 1.35 → keine zweite Mitteilung.
5. GKE-Version → nie; keine Liste → Stand bleibt.
6. Bericht und Push enthalten weder Version noch Zeitpunkt im Klartext.
7. Älterer Relay → Anmeldung klappt ohne `support`, die übrigen Schalter gelten, der neue ist gesperrt.
8. Update der App → Cluster mit Mitteilungen bekommen `support` einmal still dazu, ihre übrigen Schalter bleiben; Cluster
   ganz ohne Mitteilungen bleiben aus; wer danach ausschaltet, bleibt aus.
9. Texte aller Zeitpunkte, mit und ohne Details, Deutsch und Englisch; Zeitzone westlich von UTC zeigt denselben Tag.
10. Ampelfarbe unverändert.

## Reihenfolge

Relay (mit Caddy) → Agent → iOS → Android, je ein PR, nach Stufe B. Beide Stufen im selben Release möglich; der Relay
wird zuerst ausgerollt.
