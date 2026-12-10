plugins {
    alias(libs.plugins.kotlin.jvm)
}

kotlin {
    jvmToolchain(17)
}

dependencies {
    testImplementation(libs.junit)
    // nur zum Lesen von testdata/setuplink/cases.json (kein Plugin, keine @Serializable-Typen)
    testImplementation(libs.kotlinx.serialization.json)
}
