# Versionen im Cluster-Detail

Stand: 23.12.2026 · von Marco freigegeben (23.12.2026)

## Warum

Marco (23.12.2026): „Generell eine wichtige Info wenn man über Updates etc nachdenkt“. Die App nennt die
Kubernetes-Version heute nur, wenn eine Sicherheitslücke gefunden wurde.

## Ziele / Nicht-Ziele / Anti-Ziele

- Ziel: Im Detail eines Clusters steht, was läuft, ob es einen neueren Patch gibt und bis wann die Version
  unterstützt wird.
- Nicht-Ziel: Updates auslösen, Talos-Versionen bewerten, Alter oder Anbieter des Clusters, Kernel und Container-Runtime.
- Nicht-Ziel hier: Mitteilung vor dem Ende des Supports (Stufe C). Marco will sie danach, eigener Entwurf.
- Anti-Ziel: Eine alte Version färbt die Ampel. Anti-Ziel: Der Relay erfährt, welche Version ein Cluster hat.

## Anzeige

Abschnitt „Cluster“ im Detail, direkt vor „Sicherheitslücken“ (iOS und Android gleich):

    Cluster
    Kubernetes    v1.35.6
                  Neuer Patch: v1.35.12
                  Support bis 28.02.2027
    Nodes         12 × v1.35.6 · 3 × v1.35.4
    System        Talos (v1.13.1)

- Neueste Patch-Version schon installiert: „Aktueller Patch“, aber nur, solange die Liste höchstens 14 Tage alt ist.
- Support: ab 60 Tagen vor dem Ende gelb, danach rot „Support endete am …“, wie bei den Zertifikaten mit Symbol
  und Text, nie nur Farbe.
- Nodes und System: gruppiert, häufigste zuerst, höchstens 5 Zeilen, dann „+N weitere“.
- Verwaltete Versionen mit Anhang (`-gke.…`): „Neuer Patch“ entfällt, der Support heißt „Support des
  Kubernetes-Projekts bis …“, weil der Anbieter eigene Fristen hat. Gardener ist am Namen nicht zu erkennen.
- Ohne Relay, vor dem ersten Abruf oder bei unbekannter Version fehlen nur Patch und Support.
- Ältere Agenten: Der Abschnitt fehlt. CLI `get` zeigt dieselben Angaben. Demo mit Beispieldaten.

## Wege

1. **Eigene Liste beim Relay (gewählt, Vorschlag):** `GET /v1/kubernetes/releases`, gebaut wie die CVE-Liste. Fällt eine
   der beiden Quellen aus, bleibt die andere Liste unberührt. Braucht eine Zeile in Caddy.
2. In die CVE-Liste packen: keine neue Adresse, vermischt aber zwei Dinge mit verschiedenen Quellen.
3. Tabelle fest im Agenten: ohne Internet nutzbar, veraltet aber mit jedem Kubernetes-Release.

## Teile

- **Quelle:** die offiziellen Dateien des Kubernetes-Projekts, `schedule.yaml` (unterstützte Versionen, Patches,
  Ende) und `eol.yaml` (beendete Versionen) aus `kubernetes/website`, `data/releases/`. Als neuester Patch zählt nur
  einer, dessen Datum erreicht ist (`previousPatches`, sonst `X.Y.0`); `next` ist nur geplant.
- **Relay:** holt sie alle 6 Stunden, prüft sie, behält bei Fehlern die letzte gute Liste (auch über Neustarts) und
  liefert JSON mit `ETag`: je Version `release`, `latest`, `eol`. Größe und Anzahl begrenzt, nur `https`.
- **Agent:** holt die Liste wie die CVE-Liste und vergleicht selbst. Neues, optionales Feld `Pulse.cluster_info` (31):
  Version des API-Servers, Versionen und Systeme der Nodes mit Anzahl, neuester Patch, Ende des Supports, Zeit der Liste.
  Keine neuen Rechte im Cluster, keine neue Netzwerkfreigabe, keine höhere Protokollstufe. Texte gesäubert und gekürzt.
- **Apps:** neuer Abschnitt, Deutsch und Englisch, VoiceOver/TalkBack, Demo.
- **Datenschutz:** Die Versionen gehen vom Agenten nur an die eigenen Geräte. Der Relay sieht nur, dass jemand die
  öffentliche Liste abruft.

## Tests (Verhalten)

1. Version mit neuerem Patch → „Neuer Patch“ und Support-Ende.
2. Neuester Patch installiert → „Aktueller Patch“; ein nur geplanter Patch zählt nicht.
3. Support in 60 Tagen → gelb; vorbei → rot; Ampelfarbe des Clusters unverändert.
4. Nodes auf zwei Versionen → beide mit Anzahl.
5. GKE-Version → kein Patch-Hinweis, Support als Angabe des Projekts.
6. Ohne Liste → nur die eigenen Versionen. Quelle kaputt oder leer → letzte gute Liste bleibt.
7. Älterer Agent → kein Abschnitt.
8. Caddy reicht die neue Adresse durch.

## Reihenfolge

Relay → Agent und CLI → iOS → Android, je ein PR. Wirksam mit dem nächsten Release (Relay zuerst ausrollen).
