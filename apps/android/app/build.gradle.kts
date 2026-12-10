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
val googleServicesJson: File? = (
    providers.environmentVariable("KP_GOOGLE_SERVICES_JSON").orNull
        ?: "${System.getProperty("user.home")}/.config/kube-puls/google-services.json"
    ).let(::File).takeIf { it.isFile }

if (googleServicesJson != null) {
    apply(plugin = libs.plugins.google.services.get().pluginId)
    // Das Plugin sucht nur in app/ und app/src/<variant>/ und setzt die Liste beim Anlegen
    // seiner Tasks (Varianten-Callback in afterEvaluate). Danach auf die externe Datei umlenken.
    afterEvaluate {
        tasks.withType<GoogleServicesTask>().configureEach {
            googleServicesJsonFiles.set(listOf(googleServicesJson))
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
        buildConfigField("boolean", "PUSH_ENABLED", (googleServicesJson != null).toString())
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
        }
    }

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
    implementation(platform(libs.compose.bom))
    implementation(libs.compose.ui)
    implementation(libs.compose.material3)
    implementation(libs.compose.tooling.preview)
    debugImplementation(libs.compose.tooling)

    implementation(libs.protobuf.kotlin.lite)
    implementation(libs.grpc.okhttp)
    implementation(libs.grpc.protobuf.lite)
    implementation(libs.grpc.stub)
    implementation(libs.grpc.kotlin.stub)

    implementation(platform(libs.firebase.bom))
    implementation(libs.firebase.messaging)

    testImplementation(libs.junit)
}
