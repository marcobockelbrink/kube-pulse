# ADR-004: Native apps, only the Protobuf contract is shared

**English** · [Deutsch](004-native-apps.de.md)

Status: accepted · Date: 2026-12-07 · Decided by: Marco

## Context

For the clients, ADR-001 planned SwiftUI (iOS), Compose (Android) and a shared layer in Kotlin Multiplatform (KMP). Designing the iOS app (`docs/superpowers/specs/2026-12-07-ios-app-design.md`) showed:

- The device key lives in the Secure Enclave and must sign directly inside the TLS handshake (mTLS) and for DPoP proofs. That only works through Apple APIs (Security, Network.framework).
- gRPC with Kotlin/Native on iOS is barely proven; a shared layer would still have to solve exactly this part per platform.
- What would be left (traffic light rules, setup link) is small. The agent computes the traffic light colour anyway.

## Decision

- **Native apps:** iOS purely in Swift/SwiftUI (`apps/ios/`), Android later, native in Kotlin/Compose.
- **Only the contract is shared:** the Protobuf interface in `proto/kubepulse/v1/` (single source of truth). Each app generates its client code from it; the generated Swift code is committed and checked for drift in CI.
- **Shared test data instead of shared code:** rules that Go and the app must interpret identically have shared test cases (`testdata/setuplink/cases.json`, `testdata/dpop/thumbprint.json`).
- **The KMP layer is dropped.** No second API in the agent (no Connect/HTTP/REST).

## Rejected

- **KMP layer:** saves work on Android, but TLS with a Secure Enclave key and DPoP only work through Apple APIs; gRPC with Kotlin/Native on iOS is barely proven.
- **Connect/HTTP in the agent for a simpler client:** a second attack surface, "sounds insecure" (Marco).

## Consequences

- Android becomes a separate, native app with its own code for connection, login and keys (Android Keystore/StrongBox). The rules are in the docs and in the shared test data.
- Changes to the interface stay additive and backward compatible (never reuse field numbers), so that older apps and the CLI keep working.
- ADR-001 is updated (clients).
- **Added 2026-12-23:** the Android app exists by now (`apps/android/`, [app-android.md](../app-android.md)).
