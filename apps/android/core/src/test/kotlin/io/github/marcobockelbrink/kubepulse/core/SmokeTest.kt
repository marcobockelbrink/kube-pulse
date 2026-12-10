package io.github.marcobockelbrink.kubepulse.core

import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File

class SmokeTest {
    @Test
    fun testdataDirIsReachable() {
        val dir = System.getProperty("kp.testdata")
            ?: error("system property kp.testdata is not set")
        val cases = File(dir, "setuplink/cases.json")
        assertTrue("missing ${cases.path}", cases.isFile)
        assertTrue("cases.json has no valid cases", cases.readText().contains("\"valid\""))
    }
}
