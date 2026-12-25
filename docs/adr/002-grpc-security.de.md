# ADR-002: gRPC-Absicherung – mTLS + OIDC + Bindung + RBAC

[English](002-grpc-security.md) · **Deutsch**

Status: accepted · Datum: 2026-12-06 · Entscheider: Marco

## Kontext

Die gRPC-API lief ohne TLS, ohne Anmeldung und ohne Grenzen. Die Apps sind rein lesendes Monitoring. Vorgabe: „sicher ist oberstes Gebot“. Als Identitätsanbieter gibt es Keycloak und Zitadel.

## Entscheidung

- **mTLS** mit eigener Client-CA (Geräte-Zertifikate, 30 Tage, Schlüssel bleibt im Gerät).
- **OIDC-Token** wird im Agenten mit go-oidc geprüft, nicht per TokenReview im API-Server. Grund: Der API-Server müsste die Issuer kennen, was auf GKE nur eingeschränkt geht.
- **Bindung** Zertifikat ↔ Token über (Issuer, `sub`).
- **RBAC** per SubjectAccessReview auf die virtuelle Ressource `kubepulse.io/pulses` (`get`).
- Kein Klartext-Modus, auch nicht für Entwicklung.

## Verworfen

- Fester Schlüssel (kein Ablauf, kein Personenbezug).
- Nur mTLS oder nur Token (je eine Schicht).
- ServiceAccount-Token je Gerät (das Gerät kann es nicht selbst erneuern; im Audit stünde das Gerät statt der Person).

## Folgen

- Der Agent braucht `create` auf `subjectaccessreviews`.
- Geräte-Zertifikate müssen ausgestellt und alle 30 Tage erneuert werden; das Onboarding in der App ist ein späterer Meilenstein.
- Ohne vollständige Sicherheitskonfiguration startet der Agent nicht.

**Ergänzt 2026-12-23:** Die Geräte-Anmeldung gibt es seit [ADR-003](003-device-enrollment.de.md). Eingeladene Geräte rufen ohne Token auf ([ADR-005](005-invitation-enrollment.de.md)); für sie ersetzt der Eintrag der Einladung Token und Bindung.
