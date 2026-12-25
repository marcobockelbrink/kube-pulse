# ADR-004: Native Apps, gemeinsam ist nur die Protobuf-Schnittstelle

[English](004-native-apps.md) · **Deutsch**

Status: accepted · Datum: 2026-12-07 · Entscheider: Marco

## Kontext

ADR-001 sah für die Clients SwiftUI (iOS), Compose (Android) und eine gemeinsame Schicht in Kotlin Multiplatform (KMP) vor. Beim Entwurf der iOS-App (`docs/superpowers/specs/2026-12-07-ios-app-design.md`) zeigte sich:

- Der Geräteschlüssel liegt in der Secure Enclave und muss direkt im TLS-Handshake (mTLS) und für DPoP-Nachweise signieren. Das geht nur über Apple-APIs (Security, Network.framework).
- gRPC unter Kotlin/Native auf iOS ist wenig erprobt; eine gemeinsame Schicht müsste genau diesen Teil trotzdem pro Plattform lösen.
- Was übrig bliebe (Ampel-Regeln, Einrichtungs-Link), ist klein. Die Ampelfarbe rechnet ohnehin der Agent.

## Entscheidung

- **Native Apps:** iOS rein in Swift/SwiftUI (`apps/ios/`), Android später nativ in Kotlin/Compose.
- **Gemeinsam ist nur der Vertrag:** die Protobuf-Schnittstelle in `proto/kubepulse/v1/` (einzige Quelle der Wahrheit). Jede App erzeugt ihren Client-Code daraus; der erzeugte Swift-Code wird committet und in CI auf Abweichung geprüft.
- **Gemeinsame Testdaten statt gemeinsamer Code:** Regeln, die Go und App gleich auslegen müssen, haben geteilte Testfälle (`testdata/setuplink/cases.json`, `testdata/dpop/thumbprint.json`).
- **Die KMP-Schicht entfällt.** Keine zweite Schnittstelle im Agenten (kein Connect/HTTP/REST).

## Verworfen

- **KMP-Schicht:** spart Android-Arbeit, aber TLS mit Secure-Enclave-Schlüssel und DPoP gehen nur über Apple-APIs; gRPC unter Kotlin/Native auf iOS ist kaum erprobt.
- **Connect/HTTP im Agenten für einen einfacheren Client:** zweite Angriffsfläche, „klingt unsicher“ (Marco).

## Folgen

- Android wird eine eigene, native App mit eigenem Code für Verbindung, Anmeldung und Schlüssel (Android Keystore/StrongBox). Die Regeln stehen in der Doku und in den geteilten Testdaten.
- Änderungen an der Schnittstelle bleiben additiv und abwärtskompatibel (Feldnummern nie wiederverwenden), damit ältere Apps und die CLI weiterlaufen.
- ADR-001 ist angepasst (Clients).
- **Ergänzt 2026-12-23:** Die Android-App gibt es inzwischen (`apps/android/`, [app-android.de.md](../app-android.de.md)).
