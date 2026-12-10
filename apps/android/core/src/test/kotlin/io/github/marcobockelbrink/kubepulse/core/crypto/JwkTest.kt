package io.github.marcobockelbrink.kubepulse.core.crypto

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test
import java.io.File
import java.security.interfaces.ECPublicKey

class JwkTest {
    @Test
    fun thumbprintMatchesVector() {
        val dir = System.getProperty("kp.testdata") ?: error("system property kp.testdata is not set")
        val v = Json.parseToJsonElement(File(dir, "dpop/thumbprint.json").readText()).jsonObject
        val jwk = v.getValue("jwk").jsonObject
        val x = TestKeys.b64u(jwk.getValue("x").jsonPrimitive.content)
        val y = TestKeys.b64u(jwk.getValue("y").jsonPrimitive.content)
        // Der Vektor prüft die feste Breite: x beginnt mit 0x00 (BigInteger verliert es).
        assertEquals(0, x[0].toInt())

        val pub = TestKeys.publicKey(x, y)
        assertEquals(v.getValue("canonicalJSON").jsonPrimitive.content, Jwk.canonical(pub))
        assertEquals(v.getValue("thumbprint").jsonPrimitive.content, Jwk.thumbprint(pub))

        // Nur P-256: der Agent akzeptiert keinen anderen Schlüssel als cnf.jkt.
        val p384 = TestKeys.ecKeyPair("secp384r1").public as ECPublicKey
        assertThrows(KeyMaterialException::class.java) { Jwk.thumbprint(p384) }
    }
}
