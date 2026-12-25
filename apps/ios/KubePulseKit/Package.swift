// swift-tools-version:6.2
import PackageDescription

// KubePulseKit: Logik der kube-pulse-App ohne UI (Modelle, gRPC-Client, Ablage).
// KubePulseCore: der Teil davon ohne gRPC, NIO und X.509 (Widget-Farben, Stand beim Relay, Keychain), auch für
// watchOS. Das Ziel bleibt ohne Abhängigkeiten.
// Abhängigkeiten exakt gepinnt; jede neue Abhängigkeit vor dem Einbau prüfen
// (Herkunft, Pflege, Lizenz) und im PR nennen.
let package = Package(
  name: "KubePulseKit",
  platforms: [.iOS(.v26), .macOS(.v26), .watchOS(.v26)],
  products: [
    .library(name: "KubePulseKit", targets: ["KubePulseKit"]),
    .library(name: "KubePulseCore", targets: ["KubePulseCore"]),
  ],
  dependencies: [
    .package(url: "https://github.com/grpc/grpc-swift-2.git", exact: "2.4.4"),
    // Beim Anheben: AgentConnection prüft TLS 1.3 über onCreateTCPConnection, das im
    // Channel-Initializer laufen muss; `swift test --filter tls12OnlyServerIsRejected` erneut ausführen.
    .package(url: "https://github.com/grpc/grpc-swift-nio-transport.git", exact: "2.13.3"),
    .package(url: "https://github.com/grpc/grpc-swift-protobuf.git", exact: "2.5.0"),
    .package(url: "https://github.com/apple/swift-protobuf.git", exact: "1.42.1"),
    // X.509-Parser für die Server-CA im Einrichtungs-Link (Apple, Apache-2.0, schon transitiv im Baum).
    .package(url: "https://github.com/apple/swift-certificates.git", exact: "1.21.2"),
    // DER-Kodierung der CSR (Apple, Apache-2.0, schon transitiv über swift-certificates im Baum).
    .package(url: "https://github.com/apple/swift-asn1.git", exact: "1.7.6"),
    // Schon transitiv über grpc-swift-nio-transport im Baum (Apple, Apache-2.0), hier
    // nur ausdrücklich genannt: NIOCore/NIOTransportServices für die TLS-1.3-Prüfung
    // im Kit, NIOSSL/NIOPosix für den TLS-1.2-Gegentest in den Tests.
    .package(url: "https://github.com/apple/swift-nio.git", exact: "2.105.3"),
    .package(url: "https://github.com/apple/swift-nio-transport-services.git", exact: "1.28.0"),
    .package(url: "https://github.com/apple/swift-nio-ssl.git", exact: "2.37.8"),
  ],
  targets: [
    .target(name: "KubePulseCore"),
    .target(
      name: "KubePulseKit",
      dependencies: [
        "KubePulseCore",
        .product(name: "GRPCCore", package: "grpc-swift-2"),
        .product(name: "GRPCNIOTransportHTTP2", package: "grpc-swift-nio-transport"),
        .product(name: "GRPCProtobuf", package: "grpc-swift-protobuf"),
        .product(name: "SwiftProtobuf", package: "swift-protobuf"),
        .product(name: "X509", package: "swift-certificates"),
        .product(name: "SwiftASN1", package: "swift-asn1"),
        .product(name: "NIOCore", package: "swift-nio"),
        .product(name: "NIOTransportServices", package: "swift-nio-transport-services"),
      ]
    ),
    .testTarget(
      name: "KubePulseKitTests",
      dependencies: [
        "KubePulseKit",
        .product(name: "X509", package: "swift-certificates"),
        .product(name: "SwiftASN1", package: "swift-asn1"),
        .product(name: "GRPCCore", package: "grpc-swift-2"),
        .product(name: "GRPCNIOTransportHTTP2", package: "grpc-swift-nio-transport"),
        .product(name: "GRPCProtobuf", package: "grpc-swift-protobuf"),
        .product(name: "SwiftProtobuf", package: "swift-protobuf"),
        .product(name: "NIOCore", package: "swift-nio"),
        .product(name: "NIOPosix", package: "swift-nio"),
        .product(name: "NIOSSL", package: "swift-nio-ssl"),
        .product(name: "NIOTLS", package: "swift-nio"),
      ]
    ),
    // Ende zu Ende gegen docker-lab + Dev-Keycloak; nur `make -C apps/ios e2e`
    // mit KUBE_PULSE_E2E_*, sonst übersprungen. Nie in der CI.
    .testTarget(
      name: "KubePulseKitE2ETests",
      dependencies: [
        "KubePulseKit",
        .product(name: "GRPCCore", package: "grpc-swift-2"),
      ]
    ),
  ],
  swiftLanguageModes: [.v6]
)
