# Kube Pulse for Android

**English** · [Deutsch](README.de.md)

Native Android app (Kotlin, Jetpack Compose): a traffic light for several Kubernetes clusters, read-only, with push.
Guide, security model and push: [docs/app-android.md](../../docs/app-android.md).
Play listing, Data safety and reviewer notes: [`play/`](play/).

Gradle project with four modules (plus `buildSrc`):

- `core` – plain Kotlin/JVM (package `io.github.marcobockelbrink.kubepulse.core`), without Android.
  Tests run with JUnit against the shared vectors in `testdata/` in the repository root
  (system property `kp.testdata`).
- `app` – Android shell (Jetpack Compose), package/`applicationId` `io.github.marcobockelbrink.kubepulse`.
  The gRPC classes (protobuf-lite, grpc-java, grpc-kotlin) are generated from
  `proto/kubepulse/v1/*.proto` at build time (Java package `kubepulse.v1`); none of it is checked in.
- `shared` – Android library (minSdk 29) for `app` and `wear`: encrypted storage (`SecureFile`), app icon,
  traffic-light symbols, words and colours of the widget. Its texts and colours are accessed through its own `R` class
  (`…kubepulse.shared.R`).
- `wear` – watch app (Wear OS, minSdk 30) with its own bundle but the same `applicationId` and signature as `app`; otherwise
  the Data Layer delivers nothing between phone and watch. No Firebase, no notifications of its own.
- `buildSrc` – shared build logic: upload signing (`UploadSigning.kt`) and the manifest permission check
  (`CheckManifestPermissions.kt`).

## Prerequisites

- JDK 17
- Android SDK with platform 36 (`ANDROID_HOME` or `local.properties` with `sdk.dir=…`)
- Gradle comes with the wrapper (`./gradlew`)

## Commands

From the repository root:

| Command | What |
| --- | --- |
| `make -C apps/android test` | Unit tests (`:core:test`, `:shared:testDebugUnitTest`, `:app:testDebugUnitTest`, `:wear:testDebugUnitTest`) |
| `make -C apps/android check` | Tests, lint, debug APKs, release bundles of phone and watch (like CI) |
| `make -C apps/android ui-test` | UI flows with the real app on an emulator that Gradle downloads (about 700 MB, once), starts and stops (see below) |
| `make -C apps/android bundle` | Release bundle (`app/build/outputs/bundle/release/`) |
| `make -C apps/android bundle-wear` | Release bundle of the watch app (`wear/build/outputs/bundle/release/`) |

With `KP_WEAR_SHOTS=<directory>` the `wear` tests save pictures of their screens there.

## UI flows (emulator)

`DemoFlowTest` operates the real app with invented data: overview, tour, renaming, rotation, ending the demo, long
history titles, language. The iPhone app has the same flows (`SmokeTests`, `make -C apps/ios ui-test`). The list is
`testdata/uiflows/flows.txt`; `scripts/check-ui-flows.sh` fails when one app lacks a flow. CI runs them as the job
`ui-flows`. They need hardware virtualization, no running emulator and no account.

## Instrumented tests (emulator)

Not in CI. An emulator (API 29+) or a device must be running:

```sh
ANDROID_SERIAL=emulator-5554 ./gradlew :app:connectedDebugAndroidTest \
  -Pandroid.testInstrumentationRunnerArguments.notPackage=io.github.marcobockelbrink.kubepulse.ui
```

They check Keystore keys (StrongBox/TEE, not exportable), TLS 1.3 with a client certificate,
gRPC and the encrypted storage. The argument leaves out the UI flows: they change font size, rotation and app
language and expect an app without clusters. `PushProbeTest` is skipped without its own arguments (see below);
`R8SmokeTest` runs against the minified release build (`-Pkp.r8Smoke`, command in `app/build.gradle.kts`).

## Release signing

Play App Signing holds the app key; locally there is only the upload key, never in the repository:

- Keystore `~/.config/kube-puls/upload-keystore.p12` (PKCS12, RSA 4096, alias `upload`),
  another path via `KP_UPLOAD_KEYSTORE`.
- Password only in the macOS keychain (service `kube-puls-upload-key`, account `upload`), the same for store and key.

```sh
export KP_UPLOAD_KEY_PASSWORD="$(security find-generic-password -s kube-puls-upload-key -a upload -w)"
make -C apps/android bundle      # signed: app/build/outputs/bundle/release/app-release.aab
jarsigner -verify apps/android/app/build/outputs/bundle/release/app-release.aab
unset KP_UPLOAD_KEY_PASSWORD
```

Without `KP_UPLOAD_KEY_PASSWORD`, `bundleRelease` stays unsigned (CI). If the password or
`KP_UPLOAD_KEYSTORE` is set and the keystore is missing, the build fails.

## Versions

- `versionCode` from the Gradle property `kp.versionCode` (default 1), e.g. `./gradlew -Pkp.versionCode=7 …`
- Watch: its own property `kp.wearVersionCode` (default 1000000), uploaded codes from 1000001. Google Play requires each
  code to be unique across the whole app (phone and watch). A signed release build of the watch app with a lower code fails.
- `versionName` from the file `VERSION` in the repository root, otherwise `0.1.0`

## Dependency verification

`gradle/verification-metadata.xml` pins the SHA-256 of every library and plugin; if a downloaded file differs, the
build fails ("Dependency verification failed"). After a version bump, rewrite the file in two runs and review the diff
before committing it. Gradle only records the builds of the host system; for `aapt2`, `protoc` and
`protoc-gen-grpc-java`, download the Linux (CI) and Intel Mac variants from Maven Central or Google Maven, check them
against the published `.sha1` and add the SHA-256 by hand (or also do the runs on Linux). Do both runs with an empty cache
(`GRADLE_USER_HOME=$(mktemp -d)`), otherwise entries that are already verified in the local cache are missing:

```sh
./gradlew --no-configuration-cache --write-verification-metadata sha256 :core:test :shared:testDebugUnitTest \
  :app:testDebugUnitTest :wear:testDebugUnitTest :shared:lintDebug :app:lintDebug :wear:lintDebug :app:checkDebugManifestPermissions \
  :app:checkReleaseManifestPermissions :app:assembleDebug :wear:assembleDebug :app:bundleRelease :wear:bundleRelease :app:assembleAndroidTest
./gradlew --no-configuration-cache --write-verification-metadata sha256 -Pkp.r8Smoke \
  :app:assembleAndroidTest :app:assembleRelease
```

## Firebase (push)

`google-services.json` is never in the repository. The build looks for it at `$KP_GOOGLE_SERVICES_JSON`,
otherwise at `~/.config/kube-puls/google-services.json`, and reads it from there (no copying into `app/`).
Without the file (e.g. in CI) the app still builds, then with `BuildConfig.PUSH_ENABLED = false`.
Firebase is used for messaging only; analytics and the advertising ID are switched off in the manifest.
The FCM token is created only after the user has confirmed push: the switch "Notify me when the cluster turns red"
while adding a cluster plus "Continue to sign-in", or a switch on the cluster page
(`firebase_messaging_auto_init_enabled=false` in the manifest); before that the app does not talk to Google Firebase.

### Push probe (emulator only, by hand)

`PushProbeTest` checks the whole path: relay → FCM → `KpMessagingService` → notification. It runs only with
the arguments `kp.relay` and `kp.relayCa`, otherwise it is skipped. Steps:

1. Start a relay with FCM locally (`RELAY_LISTEN=127.0.0.1:8080`, `RELAY_FCM_CREDENTIALS_FILE=…`), with a TLS
   proxy in front of it on `127.0.0.1:8443` that has a certificate for `10.0.2.2` (this is how the emulator reaches the Mac).
2. `ANDROID_SERIAL=emulator-5554 ./gradlew :app:connectedDebugAndroidTest
   -Pandroid.testInstrumentationRunnerArguments.class=io.github.marcobockelbrink.kubepulse.push.PushProbeTest
   -Pandroid.testInstrumentationRunnerArguments.kp.relay=https://10.0.2.2:8443
   -Pandroid.testInstrumentationRunnerArguments.kp.relayCa=<Base64 of the CA PEM>`

The probe cluster's keys are created in the test and are not printed; never run it against the real relay.
