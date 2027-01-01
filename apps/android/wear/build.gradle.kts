import com.android.build.api.artifact.SingleArtifact
import io.github.marcobockelbrink.kubepulse.gradle.CheckManifestPermissions
import io.github.marcobockelbrink.kubepulse.gradle.uploadSigning

plugins {
    alias(libs.plugins.android.application)
    alias(libs.plugins.kotlin.android)
    alias(libs.plugins.kotlin.compose)
}

// versionName as in :app. The watch's codes start at 1000001: on Google Play every code is unique across the whole app.
val kpVersionName = providers.fileContents(rootProject.layout.projectDirectory.file("../../VERSION")).asText
    .map { it.trim() }
    .orElse("0.1.0")
val kpWearVersionCode = providers.gradleProperty("kp.wearVersionCode").map { it.toInt() }.orElse(1_000_000)

val kpUploadSigning = uploadSigning()

// Watch app (Wear OS): its own bundle, but the same app ID and signature as :app, otherwise the Data Layer delivers nothing.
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
    // Phone: Data Layer and "Show on phone"
    implementation(libs.play.services.wearable)
    implementation(libs.wear.remote.interactions)
    // Watch face
    implementation(libs.wear.complications.data.source)
    implementation(libs.kotlinx.coroutines.core)
    constraints {
        implementation(libs.androidx.fragment) {
            because("the complications and Play services libraries pull in 1.1.0, which Google Play reports as outdated")
        }
    }
    // Compose UI tests under Robolectric need the empty test activity in the debug manifest
    debugImplementation(platform(libs.compose.bom))
    debugImplementation(libs.compose.ui.test.manifest)

    testImplementation(libs.junit)
    testImplementation(libs.robolectric)
    testImplementation(libs.androidx.test.core)
    testImplementation(libs.kotlinx.coroutines.test)
    testImplementation(platform(libs.compose.bom))
    testImplementation(libs.compose.ui.test.junit4)
}

// Allowed permissions in the merged manifest (debug and release), including from libraries.
val kpAllowedPermissions = setOf(
    "android.permission.INTERNET",
    "android.permission.ACCESS_NETWORK_STATE",
    "android.permission.WAKE_LOCK",
    "io.github.marcobockelbrink.kubepulse.DYNAMIC_RECEIVER_NOT_EXPORTED_PERMISSION",
)

// Anything signed goes to Google Play, where codes up to 1000000 belong to the phone. Unsigned (CI) the default stays allowed.
if (kpUploadSigning != null) {
    tasks.matching { it.name == "preReleaseBuild" }.configureEach {
        val code = kpWearVersionCode.get()
        doFirst {
            if (code < 1_000_001) {
                throw GradleException("The watch's version code is $code. A signed release build needs at least 1000001: -Pkp.wearVersionCode=1000001")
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
