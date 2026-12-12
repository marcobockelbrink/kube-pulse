package io.github.marcobockelbrink.kubepulse.core

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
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
            val parsed = try {
                SetupLink.parse(c.str("link"), id)
            } catch (e: SetupLinkException) {
                fail("valid case '$name' rejected: ${e.message}")
                return
            }
            assertEquals("$name: name", expect.str("name"), parsed.name)
            assertEquals("$name: addr", expect.str("addr"), parsed.addr)
            assertEquals("$name: enroll", expect.str("enroll"), parsed.enrollAddr)
            val version = expect.str("version").toInt()
            if (version == 3) {
                val inv = parsed.invite
                assertNotNull("$name: invite", inv)
                assertEquals("$name: person", expect.str("person"), inv!!.person)
                assertEquals("$name: invite id", expect.str("inviteId"), inv.id)
                assertEquals("$name: invite code", expect.str("inviteCode"), hex(inv.code))
                // Kein Aussteller, kein Client, auch kein Platzhalter: nie über OIDC.
                assertNull("$name: no OIDC config", parsed.config)
            } else {
                assertNull("$name: no invite", parsed.invite)
                val cfg = parsed.config
                assertNotNull("$name: config", cfg)
                assertEquals("$name: id", id, cfg!!.id)
                assertEquals("$name: config name", expect.str("name"), cfg.name)
                assertEquals("$name: config addr", expect.str("addr"), cfg.addr)
                assertEquals("$name: config enroll", expect.str("enroll"), cfg.enrollAddr)
                assertEquals("$name: issuer", expect.str("issuer"), cfg.oidc!!.issuer.toString())
                assertEquals("$name: client", expect.str("client"), cfg.oidc!!.clientId)
                // v1 bringt die CA mit, v2 nur ihren Fingerabdruck (CA wird erst beim Einrichten geholt).
                assertEquals("$name: CA embedded", version == 1, cfg.serverCaDer.isNotEmpty())
                if (version == 1) {
                    assertEquals("$name: v1 fingerprint", hex(MessageDigest.getInstance("SHA-256").digest(cfg.serverCaDer)), hex(parsed.caSha256))
                }
            }
            assertEquals(
                "$name: caSHA256",
                expect.str("caSHA256"),
                hex(parsed.caSha256),
            )
        }
    }

    /** v3 trägt keinen Aussteller (auch keinen Platzhalter) und keine Client-ID; die Beschreibung nennt den Code nicht. */
    @Test
    fun v3LinkHasNoOidcConfig() {
        val c = cases("valid").map { it.jsonObject }.single { it.str("name") == "v3 basic" }
        val parsed = SetupLink.parse(c.str("link"))
        assertNull("keine Konfiguration", parsed.config)
        assertNotNull(parsed.invite)
        val text = parsed.toString()
        assertTrue(text, !text.contains("invitation.invalid"))
        assertTrue(text, !text.contains(hex(parsed.invite!!.code)))
        assertTrue(text, !text.contains(java.util.Base64.getUrlEncoder().withoutPadding().encodeToString(parsed.invite!!.code)))
    }

    /** Ein eingeladener Cluster hat weder Aussteller noch Client-ID: der Zugriff darauf scheitert laut. */
    @Test
    fun inviteConfigHasNoIssuer() {
        val cfg = ClusterConfig(UUID.randomUUID(), "n", "a.example:1", "a.example:2", Access.Invite("anna", "0123456789abcdef0123456789abcdef"), ByteArray(0))
        assertNull(cfg.oidc)
        assertTrue(cfg.isInvite)
        assertTrue(runCatching { cfg.issuer }.exceptionOrNull() is IllegalStateException)
        assertTrue(runCatching { cfg.clientId }.exceptionOrNull() is IllegalStateException)
        assertTrue("Geräte-Kennung nicht im Text", !cfg.toString().contains("0123456789abcdef"))
    }

    /** Der Einladungs-Code darf in keiner Zeichenkettenform auftauchen (Logs, Debug-Ausgaben). */
    @Test
    fun inviteToStringDoesNotContainTheCode() {
        val c = cases("valid").map { it.jsonObject }.single { it.str("name") == "v3 basic" }
        val inv = SetupLink.parse(c.str("link")).invite!!
        assertEquals(32, inv.code.size)
        val s = inv.toString()
        assertTrue(s, !s.contains(hex(inv.code)))
        assertTrue(s, !s.contains(java.util.Base64.getUrlEncoder().withoutPadding().encodeToString(inv.code)))
        assertTrue(s, !s.contains(java.util.Base64.getEncoder().encodeToString(inv.code)))
        assertTrue(s, s.contains(inv.id))
    }

    @Test
    fun allInvalidCasesFailWithKeyword() {
        val invalid = cases("invalid")
        assertEquals("expected 96 invalid cases", 96, invalid.size)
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

    @Test
    fun malformedCaNeverEscapesAsOtherException() {
        val link = cases("valid")[0].jsonObject.str("link")
        val marker = "&ca="
        val head = link.substring(0, link.indexOf(marker) + marker.length)
        val der = java.util.Base64.getUrlDecoder().decode(link.substring(head.length))
        val enc = java.util.Base64.getUrlEncoder().withoutPadding()

        val mutations = ArrayList<ByteArray>()
        for (n in 0 until der.size) mutations.add(der.copyOf(n))
        for (pos in der.indices) {
            for (v in intArrayOf(0x00, 0xFF, 0x80, 0x01)) {
                mutations.add(der.copyOf().also { it[pos] = (it[pos].toInt() xor v).toByte() })
            }
        }
        val rnd = java.util.Random(42)
        repeat(500) {
            val m = der.copyOf()
            repeat(1 + rnd.nextInt(4)) { m[rnd.nextInt(m.size)] = rnd.nextInt(256).toByte() }
            mutations.add(m)
        }

        for ((i, m) in mutations.withIndex()) {
            if (m.isEmpty()) continue
            try {
                SetupLink.parse(head + enc.encodeToString(m))
            } catch (e: SetupLinkException) {
                // erlaubt
            } catch (e: Exception) {
                fail("mutation #$i escaped as ${e::class.java.name}: ${e.message}")
            }
        }
    }
}
