rootProject.name = "buildSrc"

// Dieselbe Reihenfolge wie in ../settings.gradle.kts, sonst stimmen die Prüfsummen der Plugin-Marker nicht.
pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}

// Versionen aus demselben Katalog wie das übrige Projekt.
dependencyResolutionManagement {
    versionCatalogs {
        create("libs") {
            from(files("../gradle/libs.versions.toml"))
        }
    }
}
