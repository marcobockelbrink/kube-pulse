package io.github.marcobockelbrink.kubepulse.core.crypto

import org.bouncycastle.asn1.ASN1ObjectIdentifier
import org.bouncycastle.asn1.sec.SECObjectIdentifiers
import org.bouncycastle.asn1.x9.X9ObjectIdentifiers
import org.bouncycastle.operator.jcajce.JcaContentVerifierProviderBuilder
import org.bouncycastle.pkcs.PKCS10CertificationRequest
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.interfaces.ECPublicKey

class CsrTest {
    @Test
    fun csrParsesAndVerifies() {
        val pair = TestKeys.ecKeyPair()
        val der = Csr.build(TestKeys.material(pair))

        // Wie internal/enroll/signer.go: Größe ≤ 4 KiB, parsebar, Selbstsignatur gültig, P-256.
        assertTrue(der.size in 1..4096)
        val csr = PKCS10CertificationRequest(der)
        assertArrayEquals("not canonical DER", der, csr.encoded)
        assertTrue("self-signature invalid", csr.isSignatureValid(JcaContentVerifierProviderBuilder().build(pair.public)))
        assertEquals(X9ObjectIdentifiers.ecdsa_with_SHA256, csr.signatureAlgorithm.algorithm)
        assertNull(csr.signatureAlgorithm.parameters)
        assertEquals(0, csr.toASN1Structure().certificationRequestInfo.version.intValueExact())
        assertEquals(0, csr.subject.rdNs.size)
        assertEquals(0, csr.attributes.size)
        val spki = csr.subjectPublicKeyInfo
        assertEquals(X9ObjectIdentifiers.id_ecPublicKey, spki.algorithm.algorithm)
        assertEquals(SECObjectIdentifiers.secp256r1, spki.algorithm.parameters as ASN1ObjectIdentifier)
        assertArrayEquals(pair.public.encoded, spki.encoded)

        // Nur P-256 und nur ein Signierer, der zum öffentlichen Schlüssel passt.
        assertThrows(KeyMaterialException::class.java) {
            TestKeys.material(TestKeys.ecKeyPair("secp384r1"))
        }
        val other = TestKeys.ecKeyPair()
        val mismatched = DeviceKeyMaterial(pair.public as ECPublicKey, TestKeys.material(other).signer)
        assertThrows(KeyMaterialException::class.java) { Csr.build(mismatched) }
    }
}
