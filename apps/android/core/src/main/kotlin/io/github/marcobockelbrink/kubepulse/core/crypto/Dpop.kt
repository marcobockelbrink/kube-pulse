package io.github.marcobockelbrink.kubepulse.core.crypto

import java.net.URI
import java.security.SecureRandom
import java.time.Instant

/**
 * DPoP-Nachweise (RFC 9449) mit dem Geräteschlüssel, nur für POSTs an den Token-Endpunkt
 * (Code-Tausch, Refresh, Widerruf). JWS `typ: dpop+jwt`, ES256, `jwk` = öffentlicher Schlüssel,
 * Claims `htm`, `htu` (ohne Query und Fragment), `iat` (abgerundete Sekunden), `jti`, optional
 * `nonce`. Wie `DPoP.swift` und `internal/cli/dpop.go`. Nachweise nie protokollieren.
 */
object Dpop {
    private val random = SecureRandom()

    /**
     * @param jti nur für Tests vorgeben; sonst 16 Zufallsbytes base64url.
     * @param nonce nur beim einen Wiederholungsversuch nach `use_dpop_nonce`.
     * @throws KeyMaterialException bei einem Ziel ohne Schema/Host oder unlesbarer Signatur.
     */
    fun proof(
        key: DeviceKeyMaterial,
        htm: String,
        htu: URI,
        nonce: String?,
        now: Instant,
        jti: String? = null,
    ): String {
        val header = mapOf(
            "alg" to "ES256",
            "jwk" to Jwk.members(key.publicKey),
            "typ" to "dpop+jwt",
        )
        val claims = buildMap<String, Any> {
            put("htm", htm)
            put("htu", targetUri(htu))
            put("iat", now.epochSecond)
            put("jti", jti ?: Jwk.b64u(ByteArray(16).also(random::nextBytes)))
            if (nonce != null) put("nonce", nonce)
        }
        val signingInput = encode(header) + "." + encode(claims)
        val der = key.signer.signDer(signingInput.toByteArray(Charsets.US_ASCII))
        return signingInput + "." + Jwk.b64u(EcSignature.derToRaw(der))
    }

    private fun encode(m: Map<String, Any>): String = Jwk.b64u(JsonWriter.write(m).toByteArray(Charsets.UTF_8))

    /** `htu`: absolutes Ziel ohne Query und Fragment (RFC 9449 §4.2). */
    private fun targetUri(u: URI): String {
        if (!u.isAbsolute || u.isOpaque || u.host.isNullOrEmpty()) throw KeyMaterialException("htu must be an absolute URL")
        val s = u.toString()
        val cut = s.indexOfFirst { it == '?' || it == '#' }
        return if (cut < 0) s else s.substring(0, cut)
    }
}
