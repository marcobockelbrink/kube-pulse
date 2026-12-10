package io.github.marcobockelbrink.kubepulse.core.crypto

import java.io.ByteArrayOutputStream
import java.security.GeneralSecurityException
import java.security.Signature

/**
 * Certificate Signing Request (PKCS#10, RFC 2986) für die Geräteanmeldung: EC P-256,
 * `ecdsa-with-SHA256`, vom Geräteschlüssel selbst signiert, leeres Subject, keine Attribute
 * (der Agent setzt die Identität aus dem Token). Wie `CSR.swift`; geprüft von
 * `internal/enroll/signer.go` `CSRPublicKey`.
 */
object Csr {
    // 1.2.840.10045.2.1 id-ecPublicKey, 1.2.840.10045.3.1.7 prime256v1, 1.2.840.10045.4.3.2 ecdsa-with-SHA256
    private val OID_EC_PUBLIC_KEY = bytes(0x06, 0x07, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x02, 0x01)
    private val OID_P256 = bytes(0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x03, 0x01, 0x07)
    private val OID_ECDSA_SHA256 = bytes(0x06, 0x08, 0x2a, 0x86, 0x48, 0xce, 0x3d, 0x04, 0x03, 0x02)

    /**
     * CSR als DER.
     *
     * @throws KeyMaterialException wenn die Signatur des Signierers nicht zum öffentlichen Schlüssel passt.
     */
    fun build(key: DeviceKeyMaterial): ByteArray {
        val pub = key.publicKey
        val point = byteArrayOf(0x04) + Jwk.fixed32(pub.w.affineX) + Jwk.fixed32(pub.w.affineY)
        val spki = seq(seq(OID_EC_PUBLIC_KEY + OID_P256) + bitString(point))
        val info = seq(
            tlv(0x02, bytes(0x00)) + // version v1(0)
                seq(ByteArray(0)) + // subject: leerer Name
                spki +
                tlv(0xa0, ByteArray(0)), // attributes [0]: leer
        )
        val sig = key.signer.signDer(info)
        if (!verifies(key, info, sig)) throw KeyMaterialException("CSR signature does not match the device key")
        return seq(info + seq(OID_ECDSA_SHA256) + bitString(sig))
    }

    /** Fängt einen falschen Keystore-Alias oder eine kaputte Signatur ab, bevor der Agent es tut. */
    private fun verifies(key: DeviceKeyMaterial, data: ByteArray, der: ByteArray): Boolean =
        try {
            Signature.getInstance("SHA256withECDSA").run {
                initVerify(key.publicKey)
                update(data)
                verify(der)
            }
        } catch (_: GeneralSecurityException) {
            false
        }

    private fun seq(content: ByteArray) = tlv(0x30, content)

    private fun bitString(content: ByteArray) = tlv(0x03, byteArrayOf(0x00) + content)

    private fun tlv(tag: Int, content: ByteArray): ByteArray {
        val out = ByteArrayOutputStream()
        out.write(tag)
        val n = content.size
        when {
            n < 0x80 -> out.write(n)
            n <= 0xff -> { out.write(0x81); out.write(n) }
            else -> { out.write(0x82); out.write(n shr 8); out.write(n and 0xff) }
        }
        out.write(content)
        return out.toByteArray()
    }

    private fun bytes(vararg b: Int) = ByteArray(b.size) { b[it].toByte() }
}
