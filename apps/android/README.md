# Kube Puls für Android

Gradle-Projekt mit zwei Modulen:

- `core` – reines Kotlin/JVM (Paket `io.github.marcobockelbrink.kubepulse.core`), ohne Android.
  Tests laufen mit JUnit gegen die gemeinsamen Vektoren in `testdata/` im Repo-Wurzelverzeichnis
  (Systemeigenschaft `kp.testdata`).
- `app` – Android-Hülle (Jetpack Compose), Paket/`applicationId` `io.github.marcobockelbrink.kubepulse`.
  Die gRPC-Klassen (protobuf-lite, grpc-java, grpc-kotlin) werden beim Bauen aus
  `proto/kubepulse/v1/*.proto` erzeugt (Java-Paket `kubepulse.v1`), nichts davon wird eingecheckt.

## Voraussetzungen

- JDK 17
- Android SDK mit Plattform 36 (`ANDROID_HOME` oder `local.properties` mit `sdk.dir=…`)
- Gradle kommt über den Wrapper (`./gradlew`)

## Befehle

Aus dem Repo-Wurzelverzeichnis:

| Befehl | Was |
| --- | --- |
| `make -C apps/android test` | Unit-Tests (`:core:test`, `:app:testDebugUnitTest`) |
| `make -C apps/android check` | Tests, Lint, Debug-APK, Release-Bundle (wie CI) |
| `make -C apps/android bundle` | Release-Bundle (`app/build/outputs/bundle/release/`) |

## Versionen

- `versionCode` aus der Gradle-Property `kp.versionCode` (Standard 1), z. B. `./gradlew -Pkp.versionCode=7 …`
- `versionName` aus der Datei `VERSION` im Repo-Wurzelverzeichnis, sonst `0.1.0`

## Firebase (Push)

`google-services.json` liegt nie im Repo. Der Build sucht sie unter `$KP_GOOGLE_SERVICES_JSON`,
sonst unter `~/.config/kube-puls/google-services.json`, und liest sie von dort (kein Kopieren nach `app/`).
Ohne Datei (z. B. in CI) baut die App trotzdem, dann mit `BuildConfig.PUSH_ENABLED = false`.
Firebase wird nur für Messaging genutzt; Analytics und Werbe-ID sind im Manifest abgeschaltet.
