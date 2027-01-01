import com.android.build.api.artifact.SingleArtifact
import com.google.gms.googleservices.GoogleServicesTask
import io.github.marcobockelbrink.kubepulse.gradle.CheckManifestPermissions
import io.github.marcobockelbrink.kubepulse.gradle.uploadSigning

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.android)
    alias(libs.plugins.kotlin.compose)
    alias(libs.plugins.protobuf)
}

// versionName = agent version from ../../VERSION (if present), otherwise 0.1.0

val kpVersionName = providers.fileContents(rootProject.layout.projectDirectory.file("../../VERSION")).asText
    .map { it.trim() }
    .orElse("0.1.0")
val kpVersionCode = providers.gradleProperty("kp.versionCode").map { it.toInt() }.orElse(1)

// google-services.json is never in the repo: path from KP_GOOGLE_SERVICES_JSON or
// ~/.config/kube-puls/google-services.json. Without the file (CI) the app builds without push.
val googleServicesJson: File = (
    providers.environmentVariable("KP_GOOGLE_SERVICES_JSON").orNull
        ?: "${System.getProperty("user.home")}/.config/kube-puls/google-services.json"
    ).let(::File)
val kpGoogleServicesEnv = providers.environmentVariable("KP_GOOGLE_SERVICES_JSON").isPresent
// If the variable is set, the file must exist: otherwise push would be switched off silently.
// Only the path goes into the message, never the content. Without variable and file: PUSH_ENABLED=false (CI).
if (kpGoogleServicesEnv && !googleServicesJson.isFile) {
    throw GradleException(
        "KP_GOOGLE_SERVICES_JSON does not point to an existing file: ${googleServicesJson.path}. " +
            "Fix the path or remove the variable (the build then runs without push).",
    )
}
val googleServicesFile: File? = googleServicesJson.takeIf { it.isFile }

// Release signing with the Play upload key (details and aborts in buildSrc/UploadSigning.kt).
// Without a password bundleRelease stays unsigned (CI).
val kpUploadSigning = uploadSigning()

// R8 smoke test: with -Pkp.r8Smoke the instrumented tests run against the minified release build
// (debug signature, additional rules r8-smoke-rules.pro). Without the property nothing changes.
//   ./gradlew :app:connectedReleaseAndroidTest -Pkp.r8Smoke \
//     -Pandroid.testInstrumentationRunnerArguments.class=io.github.marcobockelbrink.kubepulse.agent.R8SmokeTest
val kpR8Smoke = providers.gradleProperty("kp.r8Smoke").isPresent

if (googleServicesFile != null) {
    apply(plugin = libs.plugins.google.services.get().pluginId)
    // The plugin only searches in app/ and app/src/<variant>/ and sets the list when it creates
    // its tasks (variant callback in afterEvaluate). Redirect to the external file after that.
    // This relies on internals of com.google.gms.google-services 4.4.4 (pinned in the version
    // catalog). Every version bump must be checked again with `make -C apps/android check` and a real
    // google-services.json (processDebugGoogleServices must run).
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
        kpUploadSigning?.let { upload ->
            create("upload") {
                storeFile = upload.keystore
                storeType = "PKCS12"
                storePassword = upload.password
                keyAlias = "upload"
                keyPassword = upload.password
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            if (kpUploadSigning != null) signingConfig = signingConfigs.getByName("upload")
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
            // Shared contract from proto/ in the repo root, only kubepulse/v1
            (this as ExtensionAware).extensions.getByName<SourceDirectorySet>("proto").apply {
                srcDir(rootDir.resolve("../../proto"))
                include("kubepulse/v1/*.proto")
            }
        }
    }

    testOptions {
        unitTests.isIncludeAndroidResources = true
        // UI flows (make ui-test): Gradle downloads, starts and stops this emulator itself.
        managedDevices.localDevices.create("uiPhone") {
            device = "Pixel 7"
            apiLevel = 36
            systemImageSource = "aosp-atd" // small image for automated tests
        }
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
    implementation(project(":shared"))

    implementation(libs.androidx.core.ktx)
    implementation(libs.androidx.activity.compose)
    implementation(libs.androidx.lifecycle.viewmodel.ktx)
    implementation(libs.androidx.lifecycle.process)
    implementation(libs.androidx.lifecycle.runtime.compose)
    // Sign-in in the browser (Custom Tabs), app lock, QR via Google Code Scanner (no camera permission)
    implementation(libs.androidx.browser)
    implementation(libs.androidx.biometric)
    implementation(libs.play.services.code.scanner)
    // Watch (Wear OS): Data Layer; without Play services it stays silent
    implementation(libs.play.services.wearable)
    implementation(libs.kotlinx.coroutines.core)
    implementation(libs.kotlinx.serialization.json)
    implementation(platform(libs.compose.bom))
    implementation(libs.compose.ui)
    implementation(libs.compose.material3)
    implementation(libs.compose.tooling.preview)
    implementation(libs.compose.material.icons.core)
    debugImplementation(libs.compose.tooling)
    // Compose UI tests under Robolectric need the empty test activity in the debug manifest
    debugImplementation(libs.compose.ui.test.manifest)

    implementation(libs.protobuf.kotlin.lite)
    implementation(libs.grpc.okhttp)
    implementation(libs.grpc.protobuf.lite)
    implementation(libs.grpc.stub)
    implementation(libs.grpc.kotlin.stub)

    implementation(platform(libs.firebase.bom))
    implementation(libs.firebase.messaging)

    testImplementation(libs.junit)
    // tests only: in-process agent (gRPC without network) and test PKI
    testImplementation(libs.grpc.inprocess)
    testImplementation(libs.okhttp.tls)
    // Storage and app model: Robolectric (files, Context), virtual time
    testImplementation(libs.robolectric)
    testImplementation(libs.androidx.test.core)
    testImplementation(libs.kotlinx.coroutines.test)
    testImplementation(platform(libs.compose.bom))
    testImplementation(libs.compose.ui.test.junit4)

    // Instrumented tests (emulator): Keystore, TLS 1.3 with client certificate, gRPC
    androidTestImplementation(libs.junit)
    androidTestImplementation(libs.androidx.test.runner)
    androidTestImplementation(libs.androidx.test.ext.junit)
    androidTestImplementation(libs.okhttp.mockwebserver)
    androidTestImplementation(libs.okhttp.tls)
    androidTestImplementation(libs.kotlinx.coroutines.test)
    // UI flows with the real app (DemoFlowTest)
    androidTestImplementation(libs.androidx.test.core)
    androidTestImplementation(platform(libs.compose.bom))
    androidTestImplementation(libs.compose.ui.test.junit4)
}

// Allowed permissions in the merged manifest (debug and release). Anything else,
// including from libraries, makes the check fail.
val kpAllowedPermissions = setOf(
    "android.permission.INTERNET",
    "android.permission.POST_NOTIFICATIONS",
    // App lock (BiometricPrompt with the screen lock as fallback); normal permission, no prompt
    "android.permission.USE_BIOMETRIC",
    "android.permission.ACCESS_NETWORK_STATE",
    "android.permission.WAKE_LOCK",
    "com.google.android.c2dm.permission.RECEIVE",
    "io.github.marcobockelbrink.kubepulse.DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION",
)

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
