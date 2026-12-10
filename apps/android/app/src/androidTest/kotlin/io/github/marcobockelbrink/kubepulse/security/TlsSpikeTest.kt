package io.github.marcobockelbrink.kubepulse.security

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import androidx.test.ext.junit.runners.AndroidJUnit4
import okhttp3.ConnectionSpec
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.TlsVersion
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.tls.HandshakeCertificates
import okhttp3.tls.HeldCertificate
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import java.net.InetAddress
import java.net.Socket
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.Principal
import java.security.PrivateKey
import java.security.cert.X509Certificate
import java.security.spec.ECGenParameterSpec
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLEngine
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory
import javax.net.ssl.X509ExtendedKeyManager

/**
 * Spike (Plan Task 8, Schritt 1): Conscrypt führt TLS 1.3 mit Client-Zertifikat durch, dessen
 * privater Schlüssel im Android Keystore liegt, und schickt die Kette `[leaf, CA]` mit.
 */
@RunWith(AndroidJUnit4::class)
class TlsSpikeTest {
    private val alias = "kp.test.spike"
    private val server = MockWebServer()

    @After
    fun tearDown() {
        server.shutdown()
        KeyStore.getInstance("AndroidKeyStore").apply { load(null) }.deleteEntry(alias)
    }

    @Test
    fun tls13ClientAuthWithKeystoreKey() {
        val keyPair = keystoreKey()
        val ca = HeldCertificate.Builder().certificateAuthority(0).commonName("test enrollment ca").build()
        val leaf = HeldCertificate.Builder().keyPair(keyPair).signedBy(ca).commonName("kube-pulse device").build()
        val serverCert = HeldCertificate.Builder().signedBy(ca).addSubjectAlternativeName("localhost").build()

        val serverTls = HandshakeCertificates.Builder()
            .heldCertificate(serverCert)
            .addTrustedCertificate(ca.certificate)
            .build()
        server.useHttps(Tls13Only(serverTls.sslSocketFactory()), false)
        server.requireClientAuth()
        server.enqueue(MockResponse().setBody("ok"))
        server.start(InetAddress.getByName("localhost"), 0)

        val clientTrust = HandshakeCertificates.Builder().addTrustedCertificate(ca.certificate).build()
        val ctx = SSLContext.getInstance("TLS")
        ctx.init(arrayOf(FixedKeyManager(arrayOf(leaf.certificate, ca.certificate), keyPair.private)), arrayOf(clientTrust.trustManager), null)
        val client = OkHttpClient.Builder()
            .sslSocketFactory(ctx.socketFactory, clientTrust.trustManager)
            .connectionSpecs(listOf(ConnectionSpec.Builder(ConnectionSpec.RESTRICTED_TLS).tlsVersions(TlsVersion.TLS_1_3).build()))
            .build()

        client.newCall(Request.Builder().url(server.url("/")).build()).execute().use { response ->
            assertEquals("ok", response.body!!.string())
            assertEquals(TlsVersion.TLS_1_3, response.handshake!!.tlsVersion)
        }
        val recorded = server.takeRequest()
        val presented = recorded.handshake!!.peerCertificates
        assertEquals("client chain [leaf, CA]", 2, presented.size)
        assertEquals(leaf.certificate, presented[0])
        assertEquals(ca.certificate, presented[1])
        assertEquals(TlsVersion.TLS_1_3, recorded.handshake!!.tlsVersion)
    }

    private fun keystoreKey(): KeyPair {
        val gen = KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, "AndroidKeyStore")
        gen.initialize(
            KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN)
                .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
                // Conscrypt signiert den TLS-1.3-Handshake über `NONEwithECDSA` auf dem fertigen
                // SHA-256-Hash (CryptoUpcalls); nur mit SHA-256 meldet Keystore INCOMPATIBLE_DIGEST.
                .setDigests(KeyProperties.DIGEST_SHA256, KeyProperties.DIGEST_NONE)
                .build(),
        )
        return gen.generateKeyPair()
    }

    private class FixedKeyManager(private val chain: Array<X509Certificate>, private val key: PrivateKey) : X509ExtendedKeyManager() {
        override fun chooseClientAlias(keyType: Array<out String>?, issuers: Array<out Principal>?, socket: Socket?) = "device"
        override fun chooseEngineClientAlias(keyType: Array<out String>?, issuers: Array<out Principal>?, engine: SSLEngine?) = "device"
        override fun getClientAliases(keyType: String?, issuers: Array<out Principal>?) = arrayOf("device")
        override fun getCertificateChain(alias: String?) = chain
        override fun getPrivateKey(alias: String?) = key
        override fun getServerAliases(keyType: String?, issuers: Array<out Principal>?) = null
        override fun chooseServerAlias(keyType: String?, issuers: Array<out Principal>?, socket: Socket?) = null
    }

    private class Tls13Only(private val d: SSLSocketFactory) : SSLSocketFactory() {
        private fun Socket.only13() = also { (it as SSLSocket).enabledProtocols = arrayOf("TLSv1.3") }
        override fun getDefaultCipherSuites(): Array<String> = d.defaultCipherSuites
        override fun getSupportedCipherSuites(): Array<String> = d.supportedCipherSuites
        override fun createSocket(s: Socket?, host: String?, port: Int, autoClose: Boolean) = d.createSocket(s, host, port, autoClose).only13()
        override fun createSocket(host: String?, port: Int) = d.createSocket(host, port).only13()
        override fun createSocket(host: String?, port: Int, localHost: InetAddress?, localPort: Int) =
            d.createSocket(host, port, localHost, localPort).only13()
        override fun createSocket(host: InetAddress?, port: Int) = d.createSocket(host, port).only13()
        override fun createSocket(address: InetAddress?, port: Int, localAddress: InetAddress?, localPort: Int) =
            d.createSocket(address, port, localAddress, localPort).only13()
    }
}
