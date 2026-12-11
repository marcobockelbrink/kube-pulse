package io.github.marcobockelbrink.kubepulse.agent

import io.github.marcobockelbrink.kubepulse.core.ServerCaFetchException
import kotlinx.coroutines.runBlocking
import okhttp3.tls.HeldCertificate
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.fail
import org.junit.Test
import java.net.InetAddress
import java.net.ServerSocket
import java.net.Socket
import java.security.Principal
import java.security.PrivateKey
import java.security.MessageDigest
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLServerSocket
import javax.net.ssl.SSLSocket
import javax.net.ssl.X509ExtendedKeyManager
import kotlin.concurrent.thread

/**
 * Abruf der Server-CA für v2-Einrichtungs-Links: TLS-Handshake zur Enroll-Adresse, CA per
 * Fingerabdruck aus der Kette, Leaf (inkl. Hostname) muss von ihr stammen (wie iOS `ServerCAFetcherTests`).
 */
class TlsServerCaFetcherTest {
    private var server: ServerSocket? = null

    @After
    fun stop() {
        server?.close()
    }

    private fun sha(d: ByteArray) = MessageDigest.getInstance("SHA-256").digest(d)

    private fun newCa(name: String) = HeldCertificate.Builder().certificateAuthority(0).commonName(name).ecdsa256().build()

    /** TLS-1.3-Agent auf 127.0.0.1; [sendCa]: Server-CA ([sent], sonst [ca]) hinter dem Leaf. Liefert den Port. */
    private fun agent(ca: HeldCertificate, sendCa: Boolean, host: String = "127.0.0.1", sent: HeldCertificate = ca): Int {
        val leaf = HeldCertificate.Builder().commonName("agent").addSubjectAlternativeName(host).ecdsa256().signedBy(ca).build()
        // Eigener Key-Manager: sendet die Kette unverändert, auch wenn [sent] das Leaf nicht signiert hat.
        val chain = if (sendCa) arrayOf(leaf.certificate, sent.certificate) else arrayOf(leaf.certificate)
        val km = object : X509ExtendedKeyManager() {
            override fun chooseServerAlias(keyType: String?, issuers: Array<out Principal>?, socket: Socket?) = "agent"
            override fun getCertificateChain(alias: String?) = chain
            override fun getPrivateKey(alias: String?): PrivateKey = leaf.keyPair.private
            override fun getServerAliases(keyType: String?, issuers: Array<out Principal>?) = arrayOf("agent")
            override fun getClientAliases(keyType: String?, issuers: Array<out Principal>?) = emptyArray<String>()
            override fun chooseClientAlias(keyType: Array<out String>?, issuers: Array<out Principal>?, socket: Socket?) = null
        }
        val ctx = SSLContext.getInstance("TLS").apply { init(arrayOf(km), null, null) }
        val ss = ctx.serverSocketFactory.createServerSocket(0, 5, InetAddress.getByName("127.0.0.1")) as SSLServerSocket
        ss.enabledProtocols = arrayOf("TLSv1.3")
        server = ss
        thread(isDaemon = true) {
            while (!ss.isClosed) {
                runCatching { (ss.accept() as SSLSocket).use { it.startHandshake() } }
            }
        }
        return ss.localPort
    }

    private inline fun <reified T : ServerCaFetchException> assertFails(crossinline block: suspend () -> Unit) {
        try {
            runBlocking { block() }
            fail("expected ${T::class.simpleName}")
        } catch (e: ServerCaFetchException) {
            if (e !is T) fail("expected ${T::class.simpleName}, got $e")
        }
    }

    @Test
    fun fetchReturnsCAWhenChainCarriesIt() {
        val ca = newCa("server CA")
        val port = agent(ca, sendCa = true)
        val got = runBlocking { TlsServerCaFetcher().fetch("127.0.0.1:$port", sha(ca.certificate.encoded)) }
        assertArrayEquals(ca.certificate.encoded, got)
    }

    @Test
    fun fetchReportsNotSentForLeafOnly() {
        val ca = newCa("server CA")
        val port = agent(ca, sendCa = false)
        assertFails<ServerCaFetchException.NotSent> { TlsServerCaFetcher().fetch("127.0.0.1:$port", sha(ca.certificate.encoded)) }
    }

    /** Passende CA, aber das Zertifikat des Agenten gilt nicht für die Enroll-Adresse. */
    @Test
    fun fetchRejectsWrongHostname() {
        val ca = newCa("server CA")
        val port = agent(ca, sendCa = true, host = "other.example.org")
        assertFails<ServerCaFetchException.Mismatch> { TlsServerCaFetcher().fetch("127.0.0.1:$port", sha(ca.certificate.encoded)) }
    }

    /** Fremde CA in der Kette (z. B. Angreifer dazwischen): passt nicht zum Link. */
    @Test
    fun fetchRejectsForeignCA() {
        val attacker = newCa("attacker CA")
        val expected = newCa("server CA")
        val port = agent(attacker, sendCa = true)
        assertFails<ServerCaFetchException.Mismatch> { TlsServerCaFetcher().fetch("127.0.0.1:$port", sha(expected.certificate.encoded)) }
    }

    /** Der Agent schickt die erwartete CA mit, sein Zertifikat stammt aber von einer anderen CA. */
    @Test
    fun fetchRejectsMatchingCAThatDidNotSignLeaf() {
        val expected = newCa("server CA")
        val other = newCa("other CA")
        val port = agent(other, sendCa = true, sent = expected)
        assertFails<ServerCaFetchException.Mismatch> { TlsServerCaFetcher().fetch("127.0.0.1:$port", sha(expected.certificate.encoded)) }
    }

    @Test
    fun fetchReportsUnreachable() {
        val port = ServerSocket(0, 1, InetAddress.getByName("127.0.0.1")).use { it.localPort }
        assertFails<ServerCaFetchException.Unreachable> { TlsServerCaFetcher().fetch("127.0.0.1:$port", ByteArray(32)) }
    }
}
