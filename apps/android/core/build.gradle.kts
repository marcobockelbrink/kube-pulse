plugins {
    alias(libs.plugins.kotlin.jvm)
}

kotlin {
    jvmToolchain(17)
}

dependencies {
    testImplementation(libs.junit)
    // nur zum Lesen der Testvektoren unter testdata/ und der DPoP-JSON-Teile (kein Plugin, keine @Serializable-Typen)
    testImplementation(libs.kotlinx.serialization.json)
    // nur Tests: CSR unabhängig von der eigenen DER-Kodierung prüfen (Produktion nutzt nur JDK-Krypto)
    testImplementation(libs.bouncycastle.bcpkix)
}
