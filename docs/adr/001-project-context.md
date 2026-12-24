# ADR-001: kube-pulse Projektkontext (fixierte Entscheidungen)

Status: accepted
Datum: 2026-12-05

## Architektur

- ~~**Clients:** SwiftUI (iOS), Compose (Android), KMP (Kotlin Multiplatform shared layer)~~
- **Geändert 2026-12-07 (Marco), [ADR-004](004-native-apps.md):** **Clients** nativ: SwiftUI (iOS, `apps/ios/`), später Compose (Android). Die KMP-Schicht entfällt; gemeinsam ist nur die Protobuf-Schnittstelle. *English:* native clients (SwiftUI on iOS, later Compose on Android); the KMP layer is dropped, only the Protobuf contract is shared.
- **Ergänzt 2026-12-23:** Die Android-App gibt es inzwischen (`apps/android/`). *English:* the Android app exists by now.
- **Agent:** Go (läuft im Cluster, sammelt den Cluster-Puls)
- **Öffentlicher API-Kontrakt:** Protobuf (Service-Definition als einzige Quelle der Wahrheit)

## HA-Design

- ~~Leader Election im Agent, nur der Leader sammelt aktiv den Puls~~
- **Geändert 2026-12-06 (Marco):** Die App ist rein lesendes Monitoring. Der Agent
  tut nichts, was nur einmal passieren darf. Deshalb **keine Leader Election**:
  Jede Replika (`replicaCount` > 1) sammelt selbst in ihren eigenen Store und
  bedient gRPC daraus. Vorher antworteten Follower immer `Unavailable`, weil der
  Store prozesslokal ist. Nebeneffekt: Der Agent braucht keine Schreibrechte
  (keine Leases), RBAC nur `get/list/watch`.
- **Ergänzt 2026-12-11 (Marco), [ADR-005](005-invitation-enrollment.md):** Mit eingeschalteten Einladungen (`invite.enabled`) hat der Agent ein einziges, enges Schreibrecht: `update` auf `invitations/status` im eigenen Namespace. „Nichts muss genau einmal geschehen“ gilt dann nicht mehr ausnahmslos (das Einlösen einer Einladung geschieht genau einmal, durchgesetzt über die `resourceVersion`). Ohne Einladungen bleibt der Agent rein lesend.
- Abwägung: Jede Replika listet Pods und Nodes selbst, bei 3 Replikas also 3× die
  Last auf dem API-Server (gemildert durch einen späteren Informer-Cache). Hinter
  einem Service können aufeinanderfolgende Antworten von verschiedenen Replikas
  kommen und sich leicht unterscheiden (Zeitstempel/Zählung); jede Antwort trägt
  ihren eigenen Zeitstempel.

## i18n

- Sprachen: en + de, eine Datei pro Sprache

## CI/Security/Quality

- GitHub Security Setup (Dependabot, Secret Scanning, CodeQL o.ä.)
- Self-Hosted-Runner auf dem Mac des Maintainers
- SonarQube lokal

## Milestones

- **M0/1 — Agent-Skelett:** erledigt (Config, Logging, Graceful Shutdown, Pulse-Loop-Platzhalter)
- M2+: client-go Anbindung, echte Puls-Collection, Protobuf-API (erledigt, siehe [Meilensteine](../milestones.md))

## Offene Entscheidungen

- werden fortlaufend ergänzt
