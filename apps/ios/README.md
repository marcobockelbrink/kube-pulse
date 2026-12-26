# Kube Pulse for iOS

**English** · [Deutsch](README.de.md)

Native app for iPhone and iPad (Swift/SwiftUI): a traffic light for several Kubernetes
clusters, read-only. Guide, security model and setup: [docs/app-ios.md](../../docs/app-ios.md).

- `KubePulseKit/` – Swift package without UI: gRPC connection (mTLS, TLS 1.3, CA
  pinning), OIDC with PKCE and DPoP, Secure Enclave keys, traffic light.
- `KubePulse/` – the app (SwiftUI, de/en), `KubePulseTests/` – app tests, `KubePulseUITests/` – UI tour.
- `Widgets/` – home and lock screen widgets; `NotificationService/` – fills name and details into notifications.
- `Watch/` – Apple Watch app (`KubePulseCore` only, embedded in the iPhone app), `WatchWidgets/` – its watch face complication, `WatchTests/` – tests for both.
- `project.yml` – XcodeGen spec; the Xcode project is generated, not committed.

```sh
make -C apps/ios project   # generate the Xcode project
make -C apps/ios test      # kit and app tests on the simulator
make -C apps/ios test-watch  # watch app tests on the watch simulator
make -C apps/ios ui-test   # UI tour with demo data
make -C apps/ios ui-test-duo # the same on the iPhone Duo, with folding
make -C apps/ios check     # test, test-watch, ui-test and checks of the device build
make -C apps/ios proto     # regenerate Swift code from proto/ (protoc 36.2)
make -C apps/ios e2e       # end to end against docker-lab (opt-in, see the docs)
```

### Demo mode

Without a cluster of your own: tap "Try the demo" on the welcome screen. Three sample
clusters change state about every 75 s (`DemoDriver`) and fill the history; a banner
"Demo · sample data" with "Exit" always stays on top. The demo runs on its own `AppModel`
with in-memory stand-ins (`DemoScenario`): no cluster connections, no keychain, its own
defaults suite `KPDemo` (cleared on exit); a setup link ends it. It is meant for Apple's
reviewers, see `AppStore/review_notes.txt`. Debug builds still have the preview via
`-KPDemo green|mixed|updating|grey|empty|add|locked`.
