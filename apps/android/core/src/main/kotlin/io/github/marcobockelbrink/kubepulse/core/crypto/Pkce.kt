package io.github.marcobockelbrink.kubepulse.core.crypto

import java.security.MessageDigest
import java.security.SecureRandom

/**
 * PKCE (RFC 7636, nur `S256`) und `state` für eine Anmeldung. [verifier] und [state] sind je
 * 32 Zufallsbytes base64url (43 Zeichen); [challenge] = base64url(SHA-256(verifier)). Wie
 * `OIDC.swift` `authorizationRequest`. Verifier und state nie protokollieren.
 */
class Pkce private constructor(val verifier: String, val challenge: String, val state: String) {
    override fun toString(): String = "Pkce(challenge=$challenge)"

    companion object {
        const val METHOD = "S256"
        private val random = SecureRandom()

        fun new(): Pkce {
            val verifier = randomToken()
            val challenge = Jwk.b64u(
                MessageDigest.getInstance("SHA-256").digest(verifier.toByteArray(Charsets.US_ASCII)),
            )
            return Pkce(verifier, challenge, randomToken())
        }

        private fun randomToken(): String = Jwk.b64u(ByteArray(32).also(random::nextBytes))
    }
}
