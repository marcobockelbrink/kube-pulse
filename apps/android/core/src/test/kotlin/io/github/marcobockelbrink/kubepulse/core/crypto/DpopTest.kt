package io.github.marcobockelbrink.kubepulse.core.crypto

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.net.URI
import java.security.Signature
import java.time.Instant
import java.util.Base64

class DpopTest {
    private val tokenUrl = URI("https://idp.example.org/realms/kube-pulse/protocol/openid-connect/token?x=1#frag")
    private val now = Instant.ofEpochMilli(1_700_000_000_999)

    private fun part(jws: String, i: Int): String = String(TestKeys.b64u(jws.split('.')[i]), Charsets.UTF_8)

    private fun json(s: String): JsonObject = Json.parseToJsonElement(s).jsonObject

    @Test
    fun proofHeaderAndClaims() {
        val key = TestKeys.material()
        val jws = Dpop.proof(key, "POST", tokenUrl, nonce = null, now = now, jti = "jti-1")

        assertEquals(3, jws.split('.').size)
        val x = Base64.getUrlEncoder().withoutPadding().encodeToString(
            Jwk.fixed32(key.publicKey.w.affineX),
        )
        val y = Base64.getUrlEncoder().withoutPadding().encodeToString(
            Jwk.fixed32(key.publicKey.w.affineY),
        )
        assertEquals(
            """{"alg":"ES256","jwk":{"crv":"P-256","kty":"EC","x":"$x","y":"$y"},"typ":"dpop+jwt"}""",
            part(jws, 0),
        )
        // Sortierte Schlüssel, `/` nicht escaped, htu ohne Query und Fragment, iat abgerundet.
        assertEquals(
            """{"htm":"POST","htu":"https://idp.example.org/realms/kube-pulse/protocol/openid-connect/token",""" +
                """"iat":1700000000,"jti":"jti-1"}""",
            part(jws, 1),
        )
    }

    @Test
    fun proofVerifiesWithPublicKey() {
        val key = TestKeys.material()
        val jws = Dpop.proof(key, "POST", tokenUrl, nonce = null, now = now)
        val (h, c, sig) = jws.split('.')
        val raw = TestKeys.b64u(sig)
        assertEquals(64, raw.size)

        // Prüfen mit dem Schlüssel aus dem Header (wie ein Anmeldedienst es tut), ES256 = r||s.
        val jwk = json(part(jws, 0)).getValue("jwk").jsonObject
        val pub = TestKeys.publicKey(
            TestKeys.b64u(jwk.getValue("x").jsonPrimitive.content),
            TestKeys.b64u(jwk.getValue("y").jsonPrimitive.content),
        )
        assertEquals(key.publicKey.w, pub.w)
        val ok = Signature.getInstance("SHA256withECDSAinP1363Format").run {
            initVerify(pub)
            update("$h.$c".toByteArray(Charsets.US_ASCII))
            verify(raw)
        }
        assertTrue("signature does not verify", ok)
    }

    @Test
    fun proofCarriesNonceOnlyWhenGiven() {
        val key = TestKeys.material()
        val first = json(part(Dpop.proof(key, "POST", tokenUrl, nonce = null, now = now), 1))
        assertFalse(first.containsKey("nonce"))

        val retry = json(part(Dpop.proof(key, "POST", tokenUrl, nonce = "n-1/\"x", now = now), 1))
        assertEquals("n-1/\"x", retry.getValue("nonce").jsonPrimitive.content)

        // Ohne vorgegebenes jti: 16 Zufallsbytes, je Nachweis neu.
        val jti1 = first.getValue("jti").jsonPrimitive.content
        val jti2 = retry.getValue("jti").jsonPrimitive.content
        assertEquals(16, TestKeys.b64u(jti1).size)
        assertNotEquals(jti1, jti2)
    }
}
