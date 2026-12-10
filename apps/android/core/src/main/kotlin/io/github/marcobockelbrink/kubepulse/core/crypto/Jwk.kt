package io.github.marcobockelbrink.kubepulse.core.crypto

import java.math.BigInteger
import java.security.MessageDigest
import java.security.interfaces.ECPublicKey
import java.util.Base64

/** Öffentlicher EC-P-256-Schlüssel als JWK und sein Fingerabdruck nach RFC 7638. */
object Jwk {
    /**
     * Kanonisches JWK nach RFC 7638: nur `crv`, `kty`, `x`, `y`, sortiert, ohne Leerzeichen;
     * x und y je 32 Byte, vorne mit Nullen aufgefüllt. Vektor: `testdata/dpop/thumbprint.json`.
     */
    fun canonical(pub: ECPublicKey): String =
        JsonWriter.write(members(pub))

    /** RFC-7638-Fingerabdruck, base64url: `dpop_jkt` bei der Anmeldung, `cnf.jkt` im Token. */
    fun thumbprint(pub: ECPublicKey): String =
        b64u(MessageDigest.getInstance("SHA-256").digest(canonical(pub).toByteArray(Charsets.UTF_8)))

    /** JWK-Mitglieder des Schlüssels (für den DPoP-Header). */
    internal fun members(pub: ECPublicKey): Map<String, Any> {
        EcSignature.requireP256(pub)
        return mapOf(
            "crv" to "P-256",
            "kty" to "EC",
            "x" to b64u(fixed32(pub.w.affineX)),
            "y" to b64u(fixed32(pub.w.affineY)),
        )
    }

    /** Nicht-negative Zahl < 2^256 als genau 32 Byte (Big Endian, links aufgefüllt). */
    internal fun fixed32(v: BigInteger): ByteArray {
        if (v.signum() < 0 || v.bitLength() > 256) throw KeyMaterialException("coordinate out of range")
        val b = v.toByteArray()
        val out = ByteArray(32)
        val len = minOf(b.size, 32)
        System.arraycopy(b, b.size - len, out, 32 - len, len)
        return out
    }

    internal fun b64u(b: ByteArray): String = Base64.getUrlEncoder().withoutPadding().encodeToString(b)
}

/**
 * Kleiner, deterministischer JSON-Schreiber für JWS-Header und -Claims: Objekte mit sortierten
 * Schlüsseln, keine Leerzeichen, `/` wird nicht escaped (wie `JSONEncoder` mit `.sortedKeys`,
 * `.withoutEscapingSlashes` auf iOS). Werte: [String], [Long]/[Int], [Map] mit String-Schlüsseln.
 */
internal object JsonWriter {
    fun write(value: Map<String, Any>): String = StringBuilder().also { obj(it, value) }.toString()

    private fun obj(sb: StringBuilder, m: Map<String, Any>) {
        sb.append('{')
        m.toSortedMap().entries.forEachIndexed { i, (k, v) ->
            if (i > 0) sb.append(',')
            str(sb, k)
            sb.append(':')
            value(sb, v)
        }
        sb.append('}')
    }

    private fun value(sb: StringBuilder, v: Any) {
        when (v) {
            is String -> str(sb, v)
            is Long, is Int -> sb.append(v.toString())
            is Map<*, *> -> {
                @Suppress("UNCHECKED_CAST")
                obj(sb, v as Map<String, Any>)
            }
            else -> throw IllegalArgumentException("unsupported JSON value type ${v::class.simpleName}")
        }
    }

    private fun str(sb: StringBuilder, s: String) {
        sb.append('"')
        for (c in s) {
            when {
                c == '"' -> sb.append("\\\"")
                c == '\\' -> sb.append("\\\\")
                c == '\n' -> sb.append("\\n")
                c == '\r' -> sb.append("\\r")
                c == '\t' -> sb.append("\\t")
                c < ' ' -> sb.append("\\u%04x".format(c.code))
                else -> sb.append(c)
            }
        }
        sb.append('"')
    }
}
