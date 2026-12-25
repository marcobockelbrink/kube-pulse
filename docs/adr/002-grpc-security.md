# ADR-002: gRPC security – mTLS + OIDC + binding + RBAC

**English** · [Deutsch](002-grpc-security.de.md)

Status: accepted · Date: 2026-12-06 · Decided by: Marco

## Context

The gRPC API ran without TLS, without authentication and without limits. The apps are read-only monitoring. The requirement: "security comes first, above everything else". The identity providers in use are Keycloak and Zitadel.

## Decision

- **mTLS** with our own client CA (device certificates, 30 days, the key stays on the device).
- **OIDC tokens** are verified in the agent with go-oidc, not by TokenReview in the API server. Reason: the API server would have to know the issuers, which GKE allows only to a limited extent.
- **Binding** certificate ↔ token through (issuer, `sub`).
- **RBAC** by SubjectAccessReview on the virtual resource `kubepulse.io/pulses` (`get`).
- No plaintext mode, not even for development.

## Rejected

- A static key (no expiry, not tied to a person).
- mTLS only or tokens only (one layer each).
- A ServiceAccount token per device (the device cannot renew it itself; the audit log would show the device instead of the person).

## Consequences

- The agent needs `create` on `subjectaccessreviews`.
- Device certificates must be issued and renewed every 30 days; onboarding in the app is a later milestone.
- Without a complete security configuration the agent does not start.

**Added 2026-12-23:** device enrollment exists since [ADR-003](003-device-enrollment.md). Invited devices call without a token ([ADR-005](005-invitation-enrollment.md)); for them the invitation's entry replaces token and binding.
