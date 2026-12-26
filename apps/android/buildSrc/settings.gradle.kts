rootProject.name = "buildSrc"

// Same order as in ../settings.gradle.kts, otherwise the checksums of the plugin markers do not match.
pluginManagement {
    repositories {
        google()
        mavenCentral()
        gradlePluginPortal()
    }
}

// Versions from the same catalog as the rest of the project.
dependencyResolutionManagement {
    versionCatalogs {
        create("libs") {
            from(files("../gradle/libs.versions.toml"))
        }
    }
}
