# Hinweise: gemeinsamer Weg für CVEs, Zertifikate (und Späteres)

Stand: 18.12.2026 · von Marco freigegeben (19.12.2026)

## Warum

CVEs (`2026-12-18-kubernetes-cve-design.md`) und ablaufende Zertifikate
(`2026-12-18-certificates-design.md`) folgen demselben Muster: Ein **Fund** soll in der App stehen,
ab einer einstellbaren Schwelle einmal gemeldet werden und später als erledigt gelten, ohne dass
der Relay erfährt, worum es geht. Marco hat zugestimmt, diesen Weg einmal allgemein zu bauen
(18.12.2026, „passt so“). Dieser Entwurf ersetzt die CVE-spezifischen Namen im Abschnitt
„Agent → Relay“ und „Relay → Geräte“ des CVE-Entwurfs; das Verhalten dort bleibt gleich.

Hängende Rollouts nutzen diesen Weg **nicht**: Sie färben die Ampel gelb und laufen über die
bestehende Gelb-Mitteilung (`2026-12-18-rollouts-design.md`).

## Begriffe

- **Art** (`kind`): `cve` oder `cert`. Weitere Arten kommen nur mit eigenem Entwurf dazu.
- **Stufe** (`level`) je Art, aufsteigend geordnet:
  - `cve`: `low` < `medium` < `high` < `critical`
  - `cert`: `d30` (≤ 30 Tage) < `d7` (≤ 7 Tage) < `d1` (≤ 1 Tag) < `expired`
- **Tag**: HMAC-SHA-256(`detail_key`, `kind + ":" + Schlüssel`), erste 16 Byte als 32 Hex.
  Schlüssel: bei `cve` die CVE-Nummer, bei `cert` der SHA-256-Fingerabdruck des Zertifikats.
- **Kurztext** (`d`): AES-GCM mit `detail_key`, Zusatzdaten `clusterID + "/" + kind`,
  höchstens 256 Zeichen Base64. Inhalt je Art in deren Entwurf.

## Draht-Format

Statusbericht des Agenten:

```json
"notices": {
  "cve":  [ { "tag": "…32 hex…", "level": "high", "d": "…", "withdrawn": false } ],
  "cert": [ ]
}
```

- Fehlt `notices` oder fehlt eine Art darin: **keine Aussage** zu dieser Art; der Relay lässt
  den gespeicherten Stand unverändert.
- Leere Liste: zu dieser Art ist nichts offen.
- Höchstens 64 Einträge je Art. `cert` meldet nur Zertifikate ab Stufe `d30`.

Anmeldung eines Geräts: `"notice_min": {"cve": "high", "cert": "d30"}`. Fehlende Art oder
fehlendes Feld = keine Mitteilungen dieser Art. Voreinstellung der Apps für neue Cluster:
`cve: high`, `cert: d30`.

Mitteilung: `st` = `notice_new` oder `notice_resolved`, `k` = Art, `n` = Anzahl, `lvl` =
höchste Stufe, `d` = Kurztext (nur bei genau einem Fund). Collapse-ID / FCM-Tag:
`<cluster_id>-<kind>`.

## Verhalten im Relay

Wie im CVE-Entwurf beschrieben, nur je Art getrennt ausgewertet:

- Offene Menge je Art = Vereinigung der Funde aller Replikas, die diese Art in den letzten
  20 Minuten gemeldet haben (je Tag höchste Stufe). In den ersten 20 Minuten nach einem
  Relay-Start werden Tags nur ergänzt, nicht entfernt.
- Neu oder Stufe gestiegen über die Schwelle eines Geräts → `notice_new` an dieses Gerät. Bei
  `cert` ist der Aufstieg `d30 → d7 → d1 → expired` genau die gewünschte Stufen-Mitteilung.
- Tag verschwindet → `notice_resolved` an die Geräte, die ihn gemeldet bekamen („behoben“ bzw.
  „erneuert“). `withdrawn` → still entfernen.
- Eine eigene Sperrzeit von 5 Minuten je Gerät für alle Hinweise zusammen, getrennt von
  Rot/Gelb/Grün. Erster Bericht eines Clusters oder mehr als 3 neue auf einmal → eine
  Sammelmitteilung je Art.
- Speicher: `notice(cluster_id, kind, tag, level, blob)`,
  `notice_notified(cluster_id, device_id, kind, tag, level, blob)`,
  `subscription.notice_min` (JSON), `subscription.last_notice_push_at`.

## Was der Relay erfährt

Je Cluster-Kürzel: Anzahl und Stufen offener Hinweise je Art. Nicht: CVE-Nummern, Versionen,
Zertifikatsnamen, Node-Namen, Ablaufdaten (nur die grobe Stufe).
