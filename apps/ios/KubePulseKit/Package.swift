// swift-tools-version:6.2
import PackageDescription

// KubePulseKit: Logik der kube-pulse-App ohne UI (Modelle, gRPC-Client, Ablage).
// Abhängigkeiten exakt gepinnt; jede neue Abhängigkeit vor dem Einbau prüfen
// (Herkunft, Pflege, Lizenz) und im PR nennen.
let package = Package(
  name: "KubePulseKit",
  platforms: [.iOS(.v26), .macOS(.v26)],
  products: [
    .library(name: "KubePulseKit", targets: ["KubePulseKit"]),
  ],
  dependencies: [
    .package(url: "https://github.com/grpc/grpc-swift-2.git", exact: "2.4.4"),
    .package(url: "https://github.com/grpc/grpc-swift-nio-transport.git", exact: "2.13.3"),
    .package(url: "https://github.com/grpc/grpc-swift-protobuf.git", exact: "2.5.0"),
    .package(url: "https://github.com/apple/swift-protobuf.git", exact: "1.42.1"),
    // X.509-Parser für die Server-CA im Einrichtungs-Link (Apple, Apache-2.0, schon transitiv im Baum).
    .package(url: "https://github.com/apple/swift-certificates.git", exact: "1.21.2"),
    // DER-Kodierung der CSR (Apple, Apache-2.0, schon transitiv über swift-certificates im Baum).
    .package(url: "https://github.com/apple/swift-asn1.git", exact: "1.7.6"),
  ],
  targets: [
    .target(
      name: "KubePulseKit",
      dependencies: [
        .product(name: "GRPCCore", package: "grpc-swift-2"),
        .product(name: "GRPCNIOTransportHTTP2", package: "grpc-swift-nio-transport"),
        .product(name: "GRPCProtobuf", package: "grpc-swift-protobuf"),
        .product(name: "SwiftProtobuf", package: "swift-protobuf"),
        .product(name: "X509", package: "swift-certificates"),
        .product(name: "SwiftASN1", package: "swift-asn1"),
      ]
    ),
    .testTarget(
      name: "KubePulseKitTests",
      dependencies: [
        "KubePulseKit",
        .product(name: "X509", package: "swift-certificates"),
        .product(name: "SwiftASN1", package: "swift-asn1"),
      ]
    ),
  ],
  swiftLanguageModes: [.v6]
)
