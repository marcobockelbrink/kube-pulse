import com.android.build.api.artifact.SingleArtifact
import com.google.gms.googleservices.GoogleServicesTask

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.android)
    alias(libs.plugins.kotlin.compose)
    alias(libs.plugins.protobuf)
}

// versionName = Agent-Version aus ../../VERSION (falls vorhanden), sonst 0.1.0

val kpVersionName = providers.fileContents(rootProject.layout.projectDirectory.file("../../VERSION")).asText
    .map { it.trim() }
    .orElse("0.1.0")
val kpVersionCode = providers.gradleProperty("kp.versionCode").map { it.toInt() }.orElse(1)

// google-services.json liegt nie im Repo: Pfad aus KP_GOOGLE_SERVICES_JSON oder
// ~/.config/kube-puls/google-services.json. Ohne Datei (CI) baut die App ohne Push.
val googleServicesJson: File = (
    providers.environmentVariable("KP_GOOGLE_SERVICES_JSON").orNull
        ?: "${System.getProperty("user.home")}/.config/kube-puls/google-services.json"
    ).let(::File)
val kpGoogleServicesEnv = providers.environmentVariable("KP_GOOGLE_SERVICES_JSON").isPresent
// Ist die Variable gesetzt, muss die Datei existieren: sonst würde Push still abgeschaltet.
// Nur der Pfad kommt in die Meldung, nie der Inhalt. Ohne Variable und ohne Datei: PUSH_ENABLED=false (CI).
if (kpGoogleServicesEnv && !googleServicesJson.isFile) {
    throw GradleException(
        "KP_GOOGLE_SERVICES_JSON zeigt auf keine existierende Datei: ${googleServicesJson.path}. " +
            "Pfad korrigieren oder die Variable entfernen (dann wird ohne Push gebaut).",
    )
}
val googleServicesFile: File? = googleServicesJson.takeIf { it.isFile }

// Release-Signierung mit dem Play-Upload-Schlüssel, der nie im Repo liegt:
// Keystore (PKCS12, Alias "upload") aus KP_UPLOAD_KEYSTORE oder ~/.config/kube-puls/upload-keystore.p12,
// Passwort nur aus KP_UPLOAD_KEY_PASSWORD (lokal aus dem macOS-Schlüsselbund, siehe apps/android/README.md).
// Ohne Passwort bleibt bundleRelease unsigniert (CI). Ist das Passwort gesetzt, aber der Keystore fehlt,
// oder zeigt KP_UPLOAD_KEYSTORE ins Leere, bricht der Build ab: sonst entstünde still ein unsigniertes Bundle.
val kpUploadKeystoreEnv = providers.environmentVariable("KP_UPLOAD_KEYSTORE").orNull
val kpUploadKeystore: File = File(
    kpUploadKeystoreEnv ?: "${System.getProperty("user.home")}/.config/kube-puls/upload-keystore.p12",
)
val kpUploadKeyPassword: String? = providers.environmentVariable("KP_UPLOAD_KEY_PASSWORD").orNull
    ?.takeIf { it.isNotEmpty() }
if ((kpUploadKeystoreEnv != null || kpUploadKeyPassword != null) && !kpUploadKeystore.isFile) {
    throw GradleException(
        "Upload-Keystore nicht gefunden: ${kpUploadKeystore.path}. " +
            "KP_UPLOAD_KEYSTORE korrigieren oder KP_UPLOAD_KEYSTORE/KP_UPLOAD_KEY_PASSWORD entfernen (dann unsigniert).",
    )
}
if (kpUploadKeystoreEnv != null && kpUploadKeyPassword == null) {
    throw GradleException("KP_UPLOAD_KEYSTORE ist gesetzt, aber KP_UPLOAD_KEY_PASSWORD fehlt.")
}
val kpReleaseSigning = kpUploadKeyPassword != null

// R8-Rauchtest: mit -Pkp.r8Smoke laufen die instrumentierten Tests gegen den minifizierten Release-Build
// (Debug-Signatur, zusätzliche Regeln r8-smoke-rules.pro). Ohne die Eigenschaft ändert sich nichts.
//   ./gradlew :app:connectedReleaseAndroidTest -Pkp.r8Smoke \
//     -Pandroid.testInstrumentationRunnerArguments.class=io.github.marcobockelbrink.kubepulse.agent.R8SmokeTest
val kpR8Smoke = providers.gradleProperty("kp.r8Smoke").isPresent

if (googleServicesFile != null) {
    apply(plugin = libs.plugins.google.services.get().pluginId)
    // Das Plugin sucht nur in app/ und app/src/<variant>/ und setzt die Liste beim Anlegen
    // seiner Tasks (Varianten-Callback in afterEvaluate). Danach auf die externe Datei umlenken.
    // Das stützt sich auf Interna von com.google.gms.google-services 4.4.4 (gepinnt im Version
    // Catalog). Jede Anhebung der Version muss mit `make -C apps/android check` und echter
    // google-services.json erneut geprüft werden (processDebugGoogleServices muss laufen).
    afterEvaluate {
        tasks.withType<GoogleServicesTask>().configureEach {
            googleServicesJsonFiles.set(listOf(googleServicesFile))
        }
    }
}

android {
    namespace = "io.github.marcobockelbrink.kubepulse"
    compileSdk = 36

    defaultConfig {
        applicationId = "io.github.marcobockelbrink.kubepulse"
        minSdk = 29
        targetSdk = 36
        versionCode = kpVersionCode.get()
        versionName = kpVersionName.get()
        buildConfigField("boolean", "PUSH_ENABLED", (googleServicesFile != null).toString())
        testInstrumentationRunner = "androidx.test.runner.AndroidJUnitRunner"
    }

    signingConfigs {
        if (kpReleaseSigning) {
            create("upload") {
                storeFile = kpUploadKeystore
                storeType = "PKCS12"
                storePassword = kpUploadKeyPassword
                keyAlias = "upload"
                keyPassword = kpUploadKeyPassword
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            if (kpReleaseSigning) signingConfig = signingConfigs.getByName("upload")
            if (kpR8Smoke) {
                proguardFile("r8-smoke-rules.pro")
                signingConfig = signingConfigs.getByName("debug")
            }
        }
    }
    if (kpR8Smoke) testBuildType = "release"

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }

    sourceSets {
        getByName("main") {
            // Gemeinsamer Kontrakt aus proto/ im Repo-Wurzelverzeichnis, nur kubepulse/v1
            (this as ExtensionAware).extensions.getByName<SourceDirectorySet>("proto").apply {
                srcDir(rootDir.resolve("../../proto"))
                include("kubepulse/v1/*.proto")
            }
        }
    }

    testOptions {
        unitTests.isIncludeAndroidResources = true
    }

    lint {
        warningsAsErrors = false
        abortOnError = true
    }
}

kotlin {
    jvmToolchain(17)
}

protobuf {
    protoc { artifact = libs.protobuf.protoc.get().toString() }
    plugins {
        create("grpc") { artifact = libs.grpc.protoc.gen.java.get().toString() }
        create("grpckt") { artifact = libs.grpc.protoc.gen.kotlin.get().toString() + ":jdk8@jar" }
    }
    generateProtoTasks {
        all().configureEach {
            builtins {
                create("java") { option("lite") }
                create("kotlin") { option("lite") }
            }
            plugins {
                create("grpc") { option("lite") }
                create("grpckt") { option("lite") }
            }
        }
    }
}

dependencies {
    implementation(project(":core"))

    implementation(libs.androidx.core.ktx)
    implementation(libs.androidx.activity.compose)
    implementation(libs.androidx.lifecycle.viewmodel.ktx)
    implementation(libs.androidx.lifecycle.process)
    implementation(libs.androidx.lifecycle.runtime.compose)
    // Anmeldung im Browser (Custom Tabs), App-Sperre, QR über Google Code Scanner (ohne Kamera-Berechtigung)
    implementation(libs.androidx.browser)
    implementation(libs.androidx.biometric)
    implementation(libs.play.services.code.scanner)
    implementation(libs.kotlinx.coroutines.core)
    implementation(libs.kotlinx.serialization.json)
    implementation(platform(libs.compose.bom))
    implementation(libs.compose.ui)
    implementation(libs.compose.material3)
    implementation(libs.compose.tooling.preview)
    implementation(libs.compose.material.icons.core)
    debugImplementation(libs.compose.tooling)
    // Compose-UI-Tests unter Robolectric brauchen die leere Test-Activity im Debug-Manifest
    debugImplementation(libs.compose.ui.test.manifest)

    implementation(libs.protobuf.kotlin.lite)
    implementation(libs.grpc.okhttp)
    implementation(libs.grpc.protobuf.lite)
    implementation(libs.grpc.stub)
    implementation(libs.grpc.kotlin.stub)

    implementation(platform(libs.firebase.bom))
    implementation(libs.firebase.messaging)

    testImplementation(libs.junit)
    // nur Tests: In-Prozess-Agent (gRPC ohne Netz) und Test-PKI
    testImplementation(libs.grpc.inprocess)
    testImplementation(libs.okhttp.tls)
    // Ablage und App-Modell: Robolectric (Dateien, Context), virtuelle Zeit
    testImplementation(libs.robolectric)
    testImplementation(libs.androidx.test.core)
    testImplementation(libs.kotlinx.coroutines.test)
    testImplementation(platform(libs.compose.bom))
    testImplementation(libs.compose.ui.test.junit4)

    // Instrumentierte Tests (Emulator): Keystore, TLS 1.3 mit Client-Zertifikat, gRPC
    androidTestImplementation(libs.junit)
    androidTestImplementation(libs.androidx.test.runner)
    androidTestImplementation(libs.androidx.test.ext.junit)
    androidTestImplementation(libs.okhttp.mockwebserver)
    androidTestImplementation(libs.okhttp.tls)
    androidTestImplementation(libs.kotlinx.coroutines.test)
}

// Erlaubte Berechtigungen im zusammengeführten Manifest (Debug und Release). Alles andere,
// auch aus Bibliotheken, lässt die Prüfung fehlschlagen.
val kpAllowedPermissions = setOf(
    "android.permission.INTERNET",
    "android.permission.POST_NOTIFICATIONS",
    // App-Sperre (BiometricPrompt mit Displaysperre als Ausweich); normale Berechtigung, ohne Rückfrage
    "android.permission.USE_BIOMETRIC",
    "android.permission.ACCESS_NETWORK_STATE",
    "android.permission.WAKE_LOCK",
    "com.google.android.c2dm.permission.RECEIVE",
    "io.github.marcobockelbrink.kubepulse.DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION",
)

abstract class CheckManifestPermissions : DefaultTask() {
    @get:InputFile
    @get:PathSensitive(PathSensitivity.NONE)
    abstract val manifest: RegularFileProperty

    @get:Input
    abstract val allowed: SetProperty<String>

    @TaskAction
    fun check() {
        val text = manifest.get().asFile.readText()
        val used = Regex("""<uses-permission(?:-sdk-\d+)?\s[^>]*?android:name="([^"]+)"""")
            .findAll(text).map { it.groupValues[1] }.toSet()
        val extra = used - allowed.get()
        if (extra.isNotEmpty()) {
            throw GradleException("Nicht erlaubte Berechtigungen im zusammengeführten Manifest: ${extra.sorted()}")
        }
    }
}

androidComponents {
    onVariants { variant ->
        val cap = variant.name.replaceFirstChar { it.uppercase() }
        val task = tasks.register<CheckManifestPermissions>("check${cap}ManifestPermissions") {
            manifest.set(variant.artifacts.get(SingleArtifact.MERGED_MANIFEST))
            allowed.set(kpAllowedPermissions)
        }
        tasks.matching { it.name == "check" }.configureEach { dependsOn(task) }
    }
}
