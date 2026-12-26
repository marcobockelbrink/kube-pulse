plugins {
    alias(libs.plugins.android.application) apply false
    alias(libs.plugins.android.library) apply false
    alias(libs.plugins.kotlin.android) apply false
    alias(libs.plugins.kotlin.jvm) apply false
    alias(libs.plugins.kotlin.compose) apply false
    alias(libs.plugins.protobuf) apply false
    alias(libs.plugins.google.services) apply false
}

// Shared test vectors (testdata/ in the repo root) for all JVM tests
val testdataDir = rootDir.resolve("../../testdata").canonicalFile

subprojects {
    tasks.withType<Test>().configureEach {
        systemProperty("kp.testdata", testdataDir.absolutePath)
        inputs.dir(testdataDir).withPropertyName("kpTestdata").withPathSensitivity(PathSensitivity.RELATIVE)
    }
}
