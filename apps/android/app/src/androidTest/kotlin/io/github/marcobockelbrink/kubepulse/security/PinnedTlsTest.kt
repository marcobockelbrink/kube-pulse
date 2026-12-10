package io.github.marcobockelbrink.kubepulse.security

import androidx.test.ext.junit.runners.AndroidJUnit4
import okhttp3.tls.HeldCertificate
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test
import org.junit.runner.RunWith
import java.security.KeyStore
import javax.net.ssl.SSLException
import javax.net.ssl.SSLSocket

@RunWith(AndroidJUnit4::class)
class PinnedTlsTest {
    private val alias = "kp.test.pinned"

    @After
    fun tearDown() {
        KeyStore.getInstance("AndroidKeyStore").apply { load(null) }.deleteEntry(alias)
    }

    private fun handshake(factory: javax.net.ssl.SSLSocketFactory, port: Int): String =
        (factory.createSocket("localhost", port) as SSLSocket).use { s ->
            s.soTimeout = 10_000
            s.startHandshake()
            s.outputStream.write(1)
            s.outputStream.flush()
            s.session.protocol
        }

    @Test
    fun pinnedTlsUsesTls13AndPresentsDeviceChain() {
        val pki = TestPki()
        val kp = TestPki.keystoreKey(alias)
        val leaf = pki.deviceLeaf(kp)
        OneShotTlsServer(pki.serverTls(), arrayOf("TLSv1.3"), needClientAuth = true).use { server ->
            val factory = PinnedTls.socketFactory(
                pki.serverCa.certificate.encoded, "localhost",
                listOf(leaf.certificate.encoded, pki.enrollCa.certificate.encoded), kp.private,
            )
            assertEquals("TLSv1.3", handshake(factory, server.port))
            val seen = server.await()
            assertEquals("TLSv1.3", seen.protocol)
            assertEquals(listOf(leaf.certificate, pki.enrollCa.certificate), seen.clientChain)
        }
    }

    @Test
    fun pinnedTlsWithoutIdentityForEnrollment() {
        val pki = TestPki()
        OneShotTlsServer(pki.serverTls(), arrayOf("TLSv1.3"), needClientAuth = false).use { server ->
            val factory = PinnedTls.socketFactory(pki.serverCa.certificate.encoded, "localhost")
            assertEquals("TLSv1.3", handshake(factory, server.port))
            assertEquals(emptyList<Any>(), server.await().clientChain)
        }
    }

    @Test
    fun pinnedTlsRejectsForeignCa() {
        val pki = TestPki()
        val foreignCa = HeldCertificate.Builder().certificateAuthority(0).commonName("foreign").build()
        OneShotTlsServer(pki.serverTls(), arrayOf("TLSv1.3"), needClientAuth = false).use { server ->
            val factory = PinnedTls.socketFactory(foreignCa.certificate.encoded, "localhost")
            assertThrows(SSLException::class.java) { handshake(factory, server.port) }
        }
    }

    @Test
    fun pinnedTlsRejectsWrongHostname() {
        val pki = TestPki(serverNames = listOf("other.example.com"))
        OneShotTlsServer(pki.serverTls(), arrayOf("TLSv1.3"), needClientAuth = false).use { server ->
            val factory = PinnedTls.socketFactory(pki.serverCa.certificate.encoded, "localhost")
            assertThrows(SSLException::class.java) { handshake(factory, server.port) }
        }
    }

    @Test
    fun pinnedTlsRejectsTls12() {
        val pki = TestPki()
        OneShotTlsServer(pki.serverTls(), arrayOf("TLSv1.2"), needClientAuth = false).use { server ->
            val factory = PinnedTls.socketFactory(pki.serverCa.certificate.encoded, "localhost")
            assertThrows(SSLException::class.java) { handshake(factory, server.port) }
        }
    }
}
