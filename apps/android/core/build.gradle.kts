plugins {
    alias(libs.plugins.kotlin.jvm)
}

kotlin {
    jvmToolchain(17)
}

dependencies {
    // OIDC: HTTP (no redirects, cookies, cache), JSON without plugin (JsonElement only),
    // one refresh per issuer at a time (Mutex)
    api(libs.okhttp)
    implementation(libs.kotlinx.serialization.json)
    implementation(libs.kotlinx.coroutines.core)

    testImplementation(libs.junit)
    // only for reading the test vectors in testdata/ and the DPoP JSON parts (no plugin, no @Serializable types)
    testImplementation(libs.kotlinx.serialization.json)
    // tests only: check the CSR independently of our own DER encoding (production uses JDK crypto only)
    testImplementation(libs.bouncycastle.bcpkix)
    // tests only: fake HTTPS sign-in service
    testImplementation(libs.okhttp.mockwebserver)
    testImplementation(libs.okhttp.tls)
    // tests only: virtual time for the watch loop and the demo tick
    testImplementation(libs.kotlinx.coroutines.test)
}
