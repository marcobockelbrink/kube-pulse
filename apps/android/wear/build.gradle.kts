import com.android.build.api.artifact.SingleArtifact
import io.github.marcobockelbrink.kubepulse.gradle.CheckManifestPermissions
import io.github.marcobockelbrink.kubepulse.gradle.uploadSigning

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.android)
    alias(libs.plugins.kotlin.compose)
}

// versionName wie :app. Die Codes der Uhr beginnen bei 1000001: Bei Google Play ist jeder Code in der ganzen App einmalig.
val kpVersionName = providers.fileContents(rootProject.layout.projectDirectory.file("../../VERSION")).asText
    .map { it.trim() }
    .orElse("0.1.0")
val kpWearVersionCode = providers.gradleProperty("kp.wearVersionCode").map { it.toInt() }.orElse(1_000_000)

val kpUploadSigning = uploadSigning()

// Uhr-App (Wear OS): eigenes Bundle, aber dieselbe App-ID und Signatur wie :app, sonst stellt die Data Layer nichts zu.
android {
    namespace = "io.github.marcobockelbrink.kubepulse.wear"
    compileSdk = 36

    defaultConfig {
        applicationId = "io.github.marcobockelbrink.kubepulse"
        minSdk = 30
        targetSdk = 36
        versionCode = kpWearVersionCode.get()
        versionName = kpVersionName.get()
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
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    buildFeatures {
        compose = true
    }

    testOptions {
        unitTests.isIncludeAndroidResources = true
    }
}

kotlin {
    jvmToolchain(17)
}

dependencies {
    implementation(project(":core"))
    implementation(project(":shared"))

    implementation(libs.androidx.core.ktx)
    implementation(libs.androidx.activity.compose)
    implementation(libs.androidx.lifecycle.runtime.compose)
    implementation(libs.wear.compose.material3)
    implementation(libs.wear.compose.foundation)
    // Handy: Data Layer und „Auf dem Handy zeigen“
    implementation(libs.play.services.wearable)
    implementation(libs.wear.remote.interactions)
    // Zifferblatt
    implementation(libs.wear.complications.data.source)
    implementation(libs.kotlinx.coroutines.core)
    // Compose-UI-Tests unter Robolectric brauchen die leere Test-Activity im Debug-Manifest
    debugImplementation(platform(libs.compose.bom))
    debugImplementation(libs.compose.ui.test.manifest)

    testImplementation(libs.junit)
    testImplementation(libs.robolectric)
    testImplementation(libs.androidx.test.core)
    testImplementation(libs.kotlinx.coroutines.test)
    testImplementation(platform(libs.compose.bom))
    testImplementation(libs.compose.ui.test.junit4)
}

// Erlaubte Berechtigungen im zusammengeführten Manifest (Debug und Release), auch aus Bibliotheken.
val kpAllowedPermissions = setOf(
    "android.permission.INTERNET",
    "android.permission.ACCESS_NETWORK_STATE",
    "android.permission.WAKE_LOCK",
    "io.github.marcobockelbrink.kubepulse.DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION",
)

// Was signiert ist, geht zu Google Play: dort gehören die Codes bis 1000000 dem Handy. Unsigniert (CI) bleibt der Standard erlaubt.
if (kpUploadSigning != null) {
    tasks.matching { it.name == "preReleaseBuild" }.configureEach {
        val code = kpWearVersionCode.get()
        doFirst {
            if (code < 1_000_001) {
                throw GradleException("Versionscode der Uhr ist $code. Ein signierter Release-Build braucht mindestens 1000001: -Pkp.wearVersionCode=1000001")
            }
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
