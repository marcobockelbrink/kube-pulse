plugins {
    alias(libs.plugins.kotlin.jvm)
}

kotlin {
    jvmToolchain(17)
}

dependencies {
    // OIDC: HTTP (ohne Weiterleitungen, Cookies, Cache), JSON ohne Plugin (nur JsonElement),
    // eine Erneuerung je Issuer gleichzeitig (Mutex)
    api(libs.okhttp)
    implementation(libs.kotlinx.serialization.json)
    implementation(libs.kotlinx.coroutines.core)

    testImplementation(libs.junit)
    // nur zum Lesen der Testvektoren unter testdata/ und der DPoP-JSON-Teile (kein Plugin, keine @Serializable-Typen)
    testImplementation(libs.kotlinx.serialization.json)
    // nur Tests: CSR unabhängig von der eigenen DER-Kodierung prüfen (Produktion nutzt nur JDK-Krypto)
    testImplementation(libs.bouncycastle.bcpkix)
    // nur Tests: HTTPS-Anmeldedienst-Attrappe
    testImplementation(libs.okhttp.mockwebserver)
    testImplementation(libs.okhttp.tls)
    // nur Tests: virtuelle Zeit für Watch-Schleife und Demo-Takt
    testImplementation(libs.kotlinx.coroutines.test)
}
