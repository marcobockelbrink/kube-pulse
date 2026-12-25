# Kube Pulse für Android

Native Android-App (Kotlin, Jetpack Compose): Ampel für mehrere Kubernetes-Cluster, rein lesend, mit Push.
Anleitung, Sicherheitsmodell und Push: [docs/app-android.md](../../docs/app-android.md).
Store-Eintrag, Datensicherheit und Prüfhinweise: [`play/`](play/).

Gradle-Projekt mit vier Modulen (dazu `buildSrc`):

- `core` – reines Kotlin/JVM (Paket `io.github.marcobockelbrink.kubepulse.core`), ohne Android.
  Tests laufen mit JUnit gegen die gemeinsamen Vektoren in `testdata/` im Repo-Wurzelverzeichnis
  (Systemeigenschaft `kp.testdata`).
- `app` – Android-Hülle (Jetpack Compose), Paket/`applicationId` `io.github.marcobockelbrink.kubepulse`.
  Die gRPC-Klassen (protobuf-lite, grpc-java, grpc-kotlin) werden beim Bauen aus
  `proto/kubepulse/v1/*.proto` erzeugt (Java-Paket `kubepulse.v1`), nichts davon wird eingecheckt.
- `shared` – Android-Bibliothek (minSdk 29) für `app` und `wear`: verschlüsselte Ablage (`SecureFile`), App-Symbol,
  Ampel-Symbole, -Wörter und -Farben des Widgets. Texte und Farben dort werden über die eigene `R`-Klasse
  (`…kubepulse.shared.R`) angesprochen.
- `wear` – Uhr-App (Wear OS, minSdk 30) mit eigenem Bundle, aber derselben `applicationId` und Signatur wie `app`; sonst
  stellt die Data Layer zwischen Handy und Uhr nichts zu. Kein Firebase, keine eigenen Mitteilungen.
- `buildSrc` – gemeinsame Build-Bausteine: Upload-Signierung (`UploadSigning.kt`) und Prüfung der
  Manifest-Berechtigungen (`CheckManifestPermissions.kt`).

## Voraussetzungen

- JDK 17
- Android SDK mit Plattform 36 (`ANDROID_HOME` oder `local.properties` mit `sdk.dir=…`)
- Gradle kommt über den Wrapper (`./gradlew`)

## Befehle

Aus dem Repo-Wurzelverzeichnis:

| Befehl | Was |
| --- | --- |
| `make -C apps/android test` | Unit-Tests (`:core:test`, `:shared:testDebugUnitTest`, `:app:testDebugUnitTest`, `:wear:testDebugUnitTest`) |
| `make -C apps/android check` | Tests, Lint, Debug-APKs, Release-Bundles von Handy und Uhr (wie CI) |
| `make -C apps/android bundle` | Release-Bundle (`app/build/outputs/bundle/release/`) |
| `make -C apps/android bundle-wear` | Release-Bundle der Uhr (`wear/build/outputs/bundle/release/`) |

Mit `KP_WEAR_SHOTS=<Verzeichnis>` legen die Tests von `wear` Bilder ihrer Seiten dort ab.

## Instrumentierte Tests (Emulator)

Nicht in der CI. Ein Emulator (API 29+) oder Gerät muss laufen:

```sh
ANDROID_SERIAL=emulator-5554 ./gradlew :app:connectedDebugAndroidTest
```

Sie prüfen Keystore-Schlüssel (StrongBox/TEE, nicht exportierbar), TLS 1.3 mit Client-Zertifikat,
gRPC und die verschlüsselte Ablage. `PushProbeTest` wird ohne eigene Argumente übersprungen (siehe unten);
`R8SmokeTest` läuft gegen den minifizierten Release-Build (`-Pkp.r8Smoke`, Befehl in `app/build.gradle.kts`).

## Release-Signierung

Play App Signing hält den App-Schlüssel; lokal gibt es nur den Upload-Schlüssel, nie im Repo:

- Keystore `~/.config/kube-puls/upload-keystore.p12` (PKCS12, RSA 4096, Alias `upload`),
  anderer Pfad über `KP_UPLOAD_KEYSTORE`.
- Passwort nur im macOS-Schlüsselbund (Dienst `kube-puls-upload-key`, Konto `upload`), für Store und Schlüssel gleich.

```sh
export KP_UPLOAD_KEY_PASSWORD="$(security find-generic-password -s kube-puls-upload-key -a upload -w)"
make -C apps/android bundle      # signiert: app/build/outputs/bundle/release/app-release.aab
jarsigner -verify apps/android/app/build/outputs/bundle/release/app-release.aab
unset KP_UPLOAD_KEY_PASSWORD
```

Ohne `KP_UPLOAD_KEY_PASSWORD` bleibt `bundleRelease` unsigniert (CI). Ist das Passwort oder
`KP_UPLOAD_KEYSTORE` gesetzt und der Keystore fehlt, bricht der Build ab.

## Versionen

- `versionCode` aus der Gradle-Property `kp.versionCode` (Standard 1), z. B. `./gradlew -Pkp.versionCode=7 …`
- Uhr: eigene Property `kp.wearVersionCode` (Standard 1000000), hochgeladene Codes ab 1000001. Google Play verlangt, dass jeder
  Code in der ganzen App (Handy und Uhr) nur einmal vorkommt. Ein signierter Release-Build der Uhr mit kleinerem Code bricht ab.
- `versionName` aus der Datei `VERSION` im Repo-Wurzelverzeichnis, sonst `0.1.0`

## Abhängigkeiten prüfen

`gradle/verification-metadata.xml` hält die SHA-256 jeder Bibliothek und jedes Plugins fest; weicht eine
heruntergeladene Datei ab, bricht der Build ab („Dependency verification failed“). Nach einem Versions-Bump
die Datei in zwei Läufen neu schreiben und den Diff ansehen, bevor er committet wird. Gradle trägt nur die Builds des eigenen Systems ein; für `aapt2`,
`protoc` und `protoc-gen-grpc-java` die Linux- (CI) und Intel-Mac-Varianten von Maven Central bzw. Google Maven
laden, gegen die veröffentlichte `.sha1` prüfen und die SHA-256 von Hand ergänzen (oder die Läufe zusätzlich unter Linux ausführen). Beide Läufe mit leerem Cache
(`GRADLE_USER_HOME=$(mktemp -d)`), sonst fehlen Einträge, die lokal schon geprüft im Cache liegen:

```sh
./gradlew --no-configuration-cache --write-verification-metadata sha256 :core:test :shared:testDebugUnitTest \
  :app:testDebugUnitTest :wear:testDebugUnitTest :shared:lintDebug :app:lintDebug :wear:lintDebug :app:checkDebugManifestPermissions \
  :app:checkReleaseManifestPermissions :app:assembleDebug :wear:assembleDebug :app:bundleRelease :wear:bundleRelease :app:assembleAndroidTest
./gradlew --no-configuration-cache --write-verification-metadata sha256 -Pkp.r8Smoke \
  :app:assembleAndroidTest :app:assembleRelease
```

## Firebase (Push)

`google-services.json` liegt nie im Repo. Der Build sucht sie unter `$KP_GOOGLE_SERVICES_JSON`,
sonst unter `~/.config/kube-puls/google-services.json`, und liest sie von dort (kein Kopieren nach `app/`).
Ohne Datei (z. B. in CI) baut die App trotzdem, dann mit `BuildConfig.PUSH_ENABLED = false`.
Firebase wird nur für Messaging genutzt; Analytics und Werbe-ID sind im Manifest abgeschaltet.
Das FCM-Token entsteht erst, nachdem der Nutzer Push bestätigt hat: Schalter „Benachrichtigen, wenn der Cluster
rot wird“ beim Hinzufügen plus „Weiter zur Anmeldung“, oder ein Schalter auf der Cluster-Seite
(`firebase_messaging_auto_init_enabled=false` im Manifest); vorher spricht die App nicht mit Google Firebase.

### Push-Probe (nur Emulator, von Hand)

`PushProbeTest` prüft den ganzen Weg: Relay → FCM → `KpMessagingService` → Benachrichtigung. Er läuft nur mit
den Argumenten `kp.relay` und `kp.relayCa`, sonst wird er übersprungen. Ablauf:

1. Relay mit FCM lokal starten (`RELAY_LISTEN=127.0.0.1:8080`, `RELAY_FCM_CREDENTIALS_FILE=…`), davor einen
   TLS-Vorschalter auf `127.0.0.1:8443` mit Zertifikat für `10.0.2.2` (der Emulator erreicht so den Mac).
2. `ANDROID_SERIAL=emulator-5554 ./gradlew :app:connectedDebugAndroidTest
   -Pandroid.testInstrumentationRunnerArguments.class=io.github.marcobockelbrink.kubepulse.push.PushProbeTest
   -Pandroid.testInstrumentationRunnerArguments.kp.relay=https://10.0.2.2:8443
   -Pandroid.testInstrumentationRunnerArguments.kp.relayCa=<Base64 der CA-PEM>`

Die Schlüssel des Probe-Clusters entstehen im Test und werden nicht ausgegeben; nie gegen den echten Relay laufen lassen.

## English

Native Android app (Kotlin, Jetpack Compose), read-only, with push. Guide and security model:
[docs/app-android.md](../../docs/app-android.md#english); Play listing, Data safety and reviewer notes: [`play/`](play/).

- Build/test: `make -C apps/android test` (unit tests), `make -C apps/android check` (everything CI runs),
  `make -C apps/android bundle` (release bundle), `make -C apps/android bundle-wear` (Wear OS app, module `wear`: same application ID and
  signature, own version codes from 1000001 via `kp.wearVersionCode`). Instrumented tests:
  `ANDROID_SERIAL=emulator-5554 ./gradlew :app:connectedDebugAndroidTest`.
- `google-services.json` lives outside the repository (`$KP_GOOGLE_SERVICES_JSON` or
  `~/.config/kube-puls/google-services.json`); without it the app builds without push (CI).
- Dependency verification: `gradle/verification-metadata.xml` pins SHA-256 for every artifact; after a version
  bump regenerate it with the two `--write-verification-metadata sha256` runs shown above and review the diff; Gradle only records the
  host's builds of `aapt2`, `protoc` and `protoc-gen-grpc-java`, so add the Linux (CI) and Intel-Mac hashes as well. Run both with an empty
  `GRADLE_USER_HOME`, otherwise artifacts already in the local cache are missed.
- Release signing: upload key at `~/.config/kube-puls/upload-keystore.p12` (or `KP_UPLOAD_KEYSTORE`),
  password from the macOS keychain via
  `export KP_UPLOAD_KEY_PASSWORD=$(security find-generic-password -s kube-puls-upload-key -a upload -w)`.
  Without it the bundle stays unsigned.
