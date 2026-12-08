# kube-pulse iOS

Native iPhone-App (Swift/SwiftUI): Ampel für mehrere Kubernetes-Cluster, rein
lesend. Anleitung, Sicherheitsmodell und Einrichtung: [docs/app-ios.md](../../docs/app-ios.md).

- `KubePulseKit/` – Swift-Package ohne Oberfläche: gRPC-Verbindung (mTLS, TLS 1.3,
  CA-Pinning), OIDC mit PKCE und DPoP, Secure-Enclave-Schlüssel, Ampel.
- `KubePulse/` – die App (SwiftUI, de/en), `KubePulseTests/` – App-Tests.
- `project.yml` – XcodeGen-Spezifikation; das Xcode-Projekt wird erzeugt, nicht committet.

```sh
make -C apps/ios project   # Xcode-Projekt erzeugen
make -C apps/ios test      # Kit + App-Tests im Simulator
make -C apps/ios check     # alles, was die CI prüft
make -C apps/ios proto     # Swift-Code aus proto/ neu erzeugen (protoc 36.2)
make -C apps/ios e2e       # Ende zu Ende gegen docker-lab (opt-in, siehe Doku)
```

## English

Native iPhone app (Swift/SwiftUI): a traffic light for several Kubernetes
clusters, read-only. Guide, security model and setup: [docs/app-ios.md](../../docs/app-ios.md#english).

- `KubePulseKit/` – Swift package without UI: gRPC connection (mTLS, TLS 1.3, CA
  pinning), OIDC with PKCE and DPoP, Secure Enclave keys, traffic light.
- `KubePulse/` – the app (SwiftUI, de/en), `KubePulseTests/` – app tests.
- `project.yml` – XcodeGen spec; the Xcode project is generated, not committed.

The `make` targets above: generate the project, run kit and app tests on the
simulator, run everything CI checks, regenerate Swift code from `proto/`, and the
opt-in end-to-end test against docker-lab.
