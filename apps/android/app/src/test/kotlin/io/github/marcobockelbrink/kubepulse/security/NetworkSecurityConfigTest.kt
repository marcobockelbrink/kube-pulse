package io.github.marcobockelbrink.kubepulse.security

import okhttp3.tls.HandshakeCertificates
import okhttp3.tls.HeldCertificate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.w3c.dom.Element
import java.io.File
import java.net.InetAddress
import javax.net.ssl.SSLHandshakeException
import javax.net.ssl.SSLServerSocket
import javax.net.ssl.SSLSocket
import javax.xml.parsers.DocumentBuilderFactory
import kotlin.concurrent.thread

/**
 * Network Security Config: kein Klartext, nur System-Anker als Grundeinstellung; der eigene Vertrauensweg zur
 * Server-CA aus dem Link ([PinnedTls], eigener TrustManager über einen eigenen KeyStore) bleibt davon unberührt.
 */
class NetworkSecurityConfigTest {
    private val ns = "http://schemas.android.com/apk/res/android"

    private fun parse(f: File) = DocumentBuilderFactory.newInstance().apply { isNamespaceAware = true }.newDocumentBuilder().parse(f)

    private fun Element.children(): List<Element> =
        (0 until childNodes.length).map { childNodes.item(it) }.filterIsInstance<Element>()

    @Test
    fun manifestDeclaresNetworkSecurityConfig() {
        val manifest = parse(File("src/main/AndroidManifest.xml"))
        val application = manifest.getElementsByTagName("application").item(0) as Element
        assertEquals("@xml/network_security_config", application.getAttributeNS(ns, "networkSecurityConfig"))
        assertTrue("kein usesCleartextTraffic", application.getAttributeNS(ns, "usesCleartextTraffic").let { it.isEmpty() || it == "false" })

        val config = parse(File("src/main/res/xml/network_security_config.xml")).documentElement
        assertEquals("network-security-config", config.tagName)
        val children = config.children()
        assertEquals("nur base-config (keine domain-config, keine debug-overrides)", listOf("base-config"), children.map { it.tagName })
        val base = children.single()
        assertEquals("false", base.getAttribute("cleartextTrafficPermitted"))
        val anchors = base.children()
        assertEquals(listOf("trust-anchors"), anchors.map { it.tagName })
        val certs = anchors.single().children()
        assertEquals("nur System-Anker", listOf("certificates" to "system"), certs.map { it.tagName to it.getAttribute("src") })

        // Keine Build-Variante überschreibt das (z. B. ein Debug-Manifest oder eine eigene Debug-Konfiguration).
        for (variant in listOf("debug", "release")) {
            assertTrue("$variant: eigenes Manifest", !File("src/$variant/AndroidManifest.xml").exists())
            assertTrue("$variant: eigene Konfiguration", !File("src/$variant/res/xml/network_security_config.xml").exists())
        }
    }

    /** TLS 1.3 zu einem Server, dessen Zertifikat von der Link-CA stammt: klappt; mit einer anderen CA: abgelehnt. */
    @Test
    fun pinnedServerCaStillTrusted() {
        val linkCa = HeldCertificate.Builder().certificateAuthority(0).commonName("link ca").build()
        val server = HeldCertificate.Builder().commonName("agent").addSubjectAlternativeName("localhost").signedBy(linkCa).build()
        val tls = HandshakeCertificates.Builder().heldCertificate(server, linkCa.certificate).build()
        val listener = tls.sslContext().serverSocketFactory.createServerSocket(0, 4, InetAddress.getLoopbackAddress()) as SSLServerSocket
        listener.enabledProtocols = arrayOf("TLSv1.3")
        val accepter = thread(isDaemon = true) {
            repeat(2) {
                runCatching {
                    (listener.accept() as SSLSocket).use { s ->
                        s.startHandshake()
                        s.outputStream.write(1)
                        s.outputStream.flush()
                        // Erst schließen, wenn der Client fertig ist: ein sofortiges Schließen kann das
                        // Byte auf langsamen Rechnern verwerfen, bevor der Client es gelesen hat.
                        s.soTimeout = 5_000
                        runCatching { s.inputStream.read() }
                    }
                }
            }
        }
        try {
            val ok = PinnedTls.socketFactory(linkCa.certificate.encoded, "localhost").createSocket("localhost", listener.localPort) as SSLSocket
            ok.use {
                it.startHandshake()
                // Der Handshake genügt als Beleg: Der Client prüft darin die Kette gegen die Link-CA.
                // Ein Datenbyte danach zu lesen, hing vom Schließverhalten des Test-Servers ab (in der CI rot).
                assertEquals("TLSv1.3", it.session.protocol)
                assertEquals("agent", (it.session.peerCertificates.first() as java.security.cert.X509Certificate).subjectX500Principal.name.removePrefix("CN="))
            }

            val otherCa = HeldCertificate.Builder().certificateAuthority(0).build()
            val bad = PinnedTls.socketFactory(otherCa.certificate.encoded, "localhost").createSocket("localhost", listener.localPort) as SSLSocket
            val e = runCatching { bad.use { it.startHandshake() } }.exceptionOrNull()
            assertTrue("andere CA abgelehnt: $e", e is SSLHandshakeException)
        } finally {
            listener.close()
            accepter.join(5_000)
        }
    }
}
