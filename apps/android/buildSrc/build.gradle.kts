// Gemeinsame Build-Bausteine für :app und später :wear (Upload-Signierung, Berechtigungsprüfung).
// Bewusst ohne kotlin-dsl: Das zöge eine zweite Kotlin-Version (2.0.21) in die Prüfsummen-Datei.
// Kotlin-Version wie im Version Catalog (gradle/libs.versions.toml), damit nichts Neues zu verifizieren ist.
plugins {
    id("org.jetbrains.kotlin.jvm") version "2.2.21"
}

repositories {
    google()
    mavenCentral()
}

kotlin {
    jvmToolchain(17)
    compilerOptions {
        // Gradle bringt zur Laufzeit Kotlin 2.0 mit: nur dessen Sprachumfang und Bibliothek nutzen.
        languageVersion.set(org.jetbrains.kotlin.gradle.dsl.KotlinVersion.KOTLIN_2_0)
        apiVersion.set(org.jetbrains.kotlin.gradle.dsl.KotlinVersion.KOTLIN_2_0)
    }
}

dependencies {
    compileOnly(gradleApi())
}
