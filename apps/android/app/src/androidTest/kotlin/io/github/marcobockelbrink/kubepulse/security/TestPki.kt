package io.github.marcobockelbrink.kubepulse.security

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import okhttp3.tls.HandshakeCertificates
import okhttp3.tls.HeldCertificate
import java.net.InetAddress
import java.net.ServerSocket
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.cert.Certificate
import java.security.spec.ECGenParameterSpec
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import javax.net.ssl.SSLServerSocket
import javax.net.ssl.SSLSocket

/** Test-PKI: Setup-Link-CA mit Server-Zertifikat, Enrollment-CA, Geräte-Leaf für einen Keystore-Schlüssel. */
class TestPki(serverNames: List<String> = listOf("localhost")) {
    val serverCa: HeldCertificate = HeldCertificate.Builder().certificateAuthority(0).commonName("test setup ca").build()
    val server: HeldCertificate = HeldCertificate.Builder().signedBy(serverCa)
        .apply { serverNames.forEach { addSubjectAlternativeName(it) } }
        .build()
    val enrollCa: HeldCertificate = HeldCertificate.Builder().certificateAuthority(0).commonName("test enrollment ca").build()

    /** Geräte-Leaf über einen öffentlichen Schlüssel (der private bleibt im Keystore). */
    fun deviceLeaf(keyPair: KeyPair): HeldCertificate =
        HeldCertificate.Builder().keyPair(keyPair).signedBy(enrollCa).commonName("kube-pulse device").build()

    /** Server-TLS: eigenes Zertifikat, vertraut Geräte-Leafs der Enrollment-CA. */
    fun serverTls(): HandshakeCertificates = HandshakeCertificates.Builder()
        .heldCertificate(server)
        .addTrustedCertificate(enrollCa.certificate)
        .build()

    companion object {
        /** Keystore-Schlüssel wie in Produktion (ohne Hardware-Pflicht, für den Emulator). */
        fun keystoreKey(alias: String): KeyPair =
            KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, "AndroidKeyStore").run {
                initialize(
                    KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN)
                        .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
                        .setDigests(KeyProperties.DIGEST_SHA256, KeyProperties.DIGEST_NONE)
                        .build(),
                )
                generateKeyPair()
            }
    }
}

/** Ein TLS-Handshake auf einem lokalen Port; liefert Protokoll und Client-Kette (oder den Fehler). */
class OneShotTlsServer(tls: HandshakeCertificates, protocols: Array<String>, needClientAuth: Boolean) : AutoCloseable {
    data class Seen(val protocol: String, val clientChain: List<Certificate>)

    private val socket = (tls.sslContext().serverSocketFactory.createServerSocket(0, 1, InetAddress.getByName("localhost")) as SSLServerSocket).apply {
        enabledProtocols = protocols
        this.needClientAuth = needClientAuth
    }
    val port: Int get() = socket.localPort
    val seen = CompletableFuture<Seen>()

    init {
        Thread {
            try {
                (socket.accept() as SSLSocket).use { s ->
                    s.soTimeout = 10_000
                    s.startHandshake()
                    val peer = runCatching { s.session.peerCertificates.toList() }.getOrDefault(emptyList())
                    seen.complete(Seen(s.session.protocol, peer))
                    // Ein Byte lesen, damit TLS 1.3 die Client-Authentisierung sicher abschließt.
                    runCatching { s.inputStream.read() }
                }
            } catch (e: Exception) {
                seen.completeExceptionally(e)
            }
        }.apply { isDaemon = true }.start()
    }

    fun await(): Seen = seen.get(10, TimeUnit.SECONDS)

    override fun close() = (socket as ServerSocket).close()
}
