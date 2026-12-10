package io.github.marcobockelbrink.kubepulse.core.crypto

import java.security.AlgorithmParameters
import java.security.interfaces.ECPublicKey
import java.security.spec.ECGenParameterSpec
import java.security.spec.ECParameterSpec

/** Fehler beim Umgang mit dem Geräteschlüssel. Enthält nie Schlüssel, Signaturen oder Nachweise. */
class KeyMaterialException(message: String) : Exception(message)

/**
 * Signiert mit dem privaten P-256-Geräteschlüssel: ECDSA mit SHA-256 über [data], Ergebnis als
 * DER (`SEQUENCE { INTEGER r, INTEGER s }`), so wie `SHA256withECDSA` im Android Keystore.
 */
fun interface P256Signer {
    fun signDer(data: ByteArray): ByteArray
}

/**
 * Ein Geräteschlüssel je Anmeldedienst: derselbe Schlüssel dient für `dpop_jkt`/DPoP, die CSR
 * und mTLS. Der private Teil bleibt beim [signer] (Keystore); hier liegt nur der öffentliche.
 *
 * @throws KeyMaterialException wenn [publicKey] kein P-256-Schlüssel ist (der Agent nimmt nur P-256).
 */
class DeviceKeyMaterial(val publicKey: ECPublicKey, val signer: P256Signer) {
    init {
        EcSignature.requireP256(publicKey)
    }

    override fun toString(): String = "DeviceKeyMaterial(jkt=${Jwk.thumbprint(publicKey)})"
}

object EcSignature {
    private const val COORDINATE_SIZE = 32

    private val p256: ECParameterSpec by lazy {
        AlgorithmParameters.getInstance("EC").run {
            init(ECGenParameterSpec("secp256r1"))
            getParameterSpec(ECParameterSpec::class.java)
        }
    }

    /** Prüft, dass [key] auf der Kurve P-256 (secp256r1) liegt. */
    internal fun requireP256(key: ECPublicKey) {
        val p = key.params
        val ok = p.curve == p256.curve && p.generator == p256.generator &&
            p.order == p256.order && p.cofactor == p256.cofactor
        if (!ok) throw KeyMaterialException("key must be EC P-256")
    }

    /**
     * ECDSA-Signatur von DER (`SEQUENCE { INTEGER r, INTEGER s }`) nach JWS ES256: `r || s`,
     * je 32 Byte, vorne mit Nullen aufgefüllt (64 Byte). Wie `DPoP.swift` `rawSignature(fromDER:)`.
     *
     * @throws KeyMaterialException bei jeder Abweichung von dieser Struktur.
     */
    fun derToRaw(der: ByteArray): ByteArray {
        val reader = DerReader(der)
        if (reader.byte() != 0x30) throw invalid()
        val seqLen = reader.length()
        if (reader.pos + seqLen != der.size) throw invalid()
        val r = reader.integer()
        val s = reader.integer()
        if (reader.pos != der.size) throw invalid()
        return r + s
    }

    private fun invalid() = KeyMaterialException("invalid ECDSA signature")

    private class DerReader(private val b: ByteArray) {
        var pos = 0

        fun byte(): Int {
            if (pos >= b.size) throw invalid()
            return b[pos++].toInt() and 0xff
        }

        /** Kurze Form oder `0x81 nn` (nn ≥ 0x80); für P-256-Signaturen genügt das. */
        fun length(): Int {
            val first = byte()
            if (first < 0x80) return first
            if (first != 0x81) throw invalid()
            val n = byte()
            if (n < 0x80) throw invalid()
            return n
        }

        /** INTEGER als 32 Byte, ohne führende Nullen, links aufgefüllt. */
        fun integer(): ByteArray {
            if (byte() != 0x02) throw invalid()
            val n = length()
            if (n <= 0 || pos + n > b.size) throw invalid()
            var start = pos
            val end = pos + n
            pos = end
            while (end - start > 1 && b[start].toInt() == 0) start++
            val len = end - start
            if (len > COORDINATE_SIZE) throw invalid()
            val out = ByteArray(COORDINATE_SIZE)
            System.arraycopy(b, start, out, COORDINATE_SIZE - len, len)
            return out
        }
    }
}
