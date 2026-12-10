package io.github.marcobockelbrink.kubepulse.core.crypto

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.MessageDigest
import java.util.Base64

class PkceTest {
    @Test
    fun pkceChallengeIsS256() {
        val p = Pkce.new()
        val unreserved = Regex("^[A-Za-z0-9_-]+$")

        assertTrue(p.verifier.length in 43..128)
        assertTrue(unreserved.matches(p.verifier))
        val expected = Base64.getUrlEncoder().withoutPadding().encodeToString(
            MessageDigest.getInstance("SHA-256").digest(p.verifier.toByteArray(Charsets.US_ASCII)),
        )
        assertEquals(expected, p.challenge)
        assertEquals("S256", Pkce.METHOD)
        assertTrue(p.state.length >= 43 && unreserved.matches(p.state))

        val q = Pkce.new()
        assertNotEquals(p.verifier, q.verifier)
        assertNotEquals(p.state, q.state)
        assertNotEquals(p.verifier, p.state)

        // Verifier und state gehören nicht in Protokolle.
        assertFalse(p.toString().contains(p.verifier))
        assertFalse(p.toString().contains(p.state))
    }
}
