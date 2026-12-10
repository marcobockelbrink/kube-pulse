package io.github.marcobockelbrink.kubepulse.core

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.File
import java.security.MessageDigest
import java.util.UUID

class SetupLinkTest {
    private fun cases(section: String): JsonArray {
        val dir = System.getProperty("kp.testdata") ?: error("system property kp.testdata is not set")
        val root = Json.parseToJsonElement(File(dir, "setuplink/cases.json").readText()).jsonObject
        return root.getValue(section).jsonArray
    }

    private fun JsonObject.str(key: String) = getValue(key).jsonPrimitive.content

    private fun hex(b: ByteArray) = b.joinToString("") { "%02x".format(it) }

    @Test
    fun allValidCasesParse() {
        val valid = cases("valid")
        assertTrue("no valid cases", valid.isNotEmpty())
        for (c in valid.map { it.jsonObject }) {
            val name = c.str("name")
            val expect = c.getValue("expect").jsonObject
            val id = UUID.randomUUID()
            val cfg = try {
                SetupLink.parse(c.str("link"), id)
            } catch (e: SetupLinkException) {
                fail("valid case '$name' rejected: ${e.message}")
                return
            }
            assertEquals("$name: id", id, cfg.id)
            assertEquals("$name: name", expect.str("name"), cfg.name)
            assertEquals("$name: addr", expect.str("addr"), cfg.addr)
            assertEquals("$name: enroll", expect.str("enroll"), cfg.enrollAddr)
            assertEquals("$name: issuer", expect.str("issuer"), cfg.issuer.toString())
            assertEquals("$name: client", expect.str("client"), cfg.clientId)
            assertEquals(
                "$name: caSHA256",
                expect.str("caSHA256"),
                hex(MessageDigest.getInstance("SHA-256").digest(cfg.serverCaDer)),
            )
        }
    }

    @Test
    fun allInvalidCasesFailWithKeyword() {
        val invalid = cases("invalid")
        assertEquals("expected 63 invalid cases", 63, invalid.size)
        for (c in invalid.map { it.jsonObject }) {
            val name = c.str("name")
            try {
                SetupLink.parse(c.str("link"))
                fail("invalid case '$name' was accepted")
            } catch (e: SetupLinkException) {
                assertEquals("$name: keyword (${e.message})", c.str("error"), e.keyword)
            }
        }
    }
}
