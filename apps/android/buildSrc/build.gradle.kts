// Shared build logic for :app and :wear (upload signing, permission check).
// Deliberately without kotlin-dsl: that would pull a second Kotlin version (2.0.21) into the checksum file.
// Kotlin version from the version catalog (gradle/libs.versions.toml), so that there is nothing new to verify.
plugins {
    alias(libs.plugins.kotlin.jvm)
}

repositories {
    google()
    mavenCentral()
}

kotlin {
    jvmToolchain(17)
    compilerOptions {
        // Gradle brings Kotlin 2.0 at runtime: use only its language level and library.
        languageVersion.set(org.jetbrains.kotlin.gradle.dsl.KotlinVersion.KOTLIN_2_0)
        apiVersion.set(org.jetbrains.kotlin.gradle.dsl.KotlinVersion.KOTLIN_2_0)
    }
}

dependencies {
    compileOnly(gradleApi())
}
