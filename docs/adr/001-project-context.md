# ADR-001: kube-pulse Projektkontext (fixierte Entscheidungen)

Status: accepted
Datum: 2026-12-05

## Architektur

- **Clients:** SwiftUI (iOS), Compose (Android), KMP (Kotlin Multiplatform shared layer)
- **Agent:** Go (läuft im Cluster, sammelt den Cluster-Puls)
- **Öffentlicher API-Kontrakt:** Protobuf (Service-Definition als einzige Quelle der Wahrheit)

## HA-Design

- Leader Election im Agent, `replicaCount` > 1; nur der Leader sammelt aktiv den Puls

## i18n

- Sprachen: en + de, eine Datei pro Sprache

## CI/Security/Quality

- GitHub Security Setup (Dependabot, Secret Scanning, CodeQL o.ä.)
- Self-Hosted-Runner auf dem Mac des Maintainers
- SonarQube lokal

## Milestones

- **M0/1 — Agent-Skelett:** erledigt (Config, Logging, Graceful Shutdown, Pulse-Loop-Platzhalter)
- M2+: client-go Anbindung, echte Puls-Collection, Protobuf-API

## Offene Entscheidungen

- werden fortlaufend ergänzt
