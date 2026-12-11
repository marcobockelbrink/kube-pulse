package io.github.marcobockelbrink.kubepulse.core

import org.bouncycastle.asn1.x500.X500Name
import org.bouncycastle.asn1.x509.BasicConstraints
import org.bouncycastle.asn1.x509.Extension
import org.bouncycastle.asn1.x509.GeneralName
import org.bouncycastle.asn1.x509.GeneralNames
import org.bouncycastle.cert.jcajce.JcaX509v3CertificateBuilder
import org.bouncycastle.operator.jcajce.JcaContentSignerBuilder
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.fail
import org.junit.Test
import java.math.BigInteger
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.MessageDigest
import java.util.Date

class ServerCaPickTest {
    private class Ca(name: String) {
        val keys: KeyPair = KeyPairGenerator.getInstance("EC").apply { initialize(256) }.generateKeyPair()
        val subject = X500Name("CN=$name")
        val der: ByteArray = cert(subject, subject, keys, keys, ca = true)

        fun issueServer(dns: String): ByteArray {
            val leaf = KeyPairGenerator.getInstance("EC").apply { initialize(256) }.generateKeyPair()
            return cert(subject, X500Name("CN=agent"), keys, leaf, ca = false, dns = dns)
        }
    }

    private companion object {
        fun cert(issuer: X500Name, subject: X500Name, signer: KeyPair, subjectKeys: KeyPair, ca: Boolean, dns: String? = null): ByteArray {
            val now = System.currentTimeMillis()
            val b = JcaX509v3CertificateBuilder(
                issuer, BigInteger.valueOf(now), Date(now - 3_600_000), Date(now + 86_400_000), subject, subjectKeys.public,
            ).addExtension(Extension.basicConstraints, true, BasicConstraints(ca))
            if (dns != null) b.addExtension(Extension.subjectAlternativeName, false, GeneralNames(GeneralName(GeneralName.dNSName, dns)))
            return b.build(JcaContentSignerBuilder("SHA256withECDSA").build(signer.private)).encoded
        }

        fun sha(d: ByteArray): ByteArray = MessageDigest.getInstance("SHA-256").digest(d)
    }

    private inline fun <reified T : ServerCaFetchException> assertFails(block: () -> Unit) {
        try {
            block()
            fail("expected ${T::class.simpleName}")
        } catch (e: ServerCaFetchException) {
            if (e !is T) fail("expected ${T::class.simpleName}, got $e")
        }
    }

    @Test
    fun pickCAFindsMatchAnywhereInChain() {
        val ca = Ca("server CA")
        val other = Ca("other CA")
        val leaf = ca.issueServer("kp.example.com")
        // Reihenfolge egal: CA vor dem Leaf, dazu eine fremde CA.
        assertArrayEquals(ca.der, ServerCaPick.pick(listOf(other.der, ca.der, leaf), sha(ca.der)))
    }

    @Test
    fun pickReportsNotSentForLeafOnly() {
        val ca = Ca("server CA")
        assertFails<ServerCaFetchException.NotSent> { ServerCaPick.pick(listOf(ca.issueServer("kp.example.com")), sha(ca.der)) }
    }

    @Test
    fun pickReportsMismatchForForeignCA() {
        val ca = Ca("server CA")
        val attacker = Ca("attacker CA")
        val leaf = attacker.issueServer("kp.example.com")
        assertFails<ServerCaFetchException.Mismatch> { ServerCaPick.pick(listOf(leaf, attacker.der), sha(ca.der)) }
    }

    /** Passt der Fingerabdruck auf ein Zertifikat ohne CA-Flag, wird es nicht zum Anker. */
    @Test
    fun pickRejectsMatchingHashOnNonCA() {
        val ca = Ca("server CA")
        val leaf = ca.issueServer("kp.example.com")
        assertFails<ServerCaFetchException> { ServerCaPick.pick(listOf(leaf, ca.der), sha(leaf)) }
    }
}
