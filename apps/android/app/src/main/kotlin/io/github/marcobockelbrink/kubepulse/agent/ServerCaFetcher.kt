package io.github.marcobockelbrink.kubepulse.agent

import io.github.marcobockelbrink.kubepulse.core.ServerCaFetchException
import io.github.marcobockelbrink.kubepulse.core.ServerCaPick
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.IOException
import java.net.InetSocketAddress
import java.net.Socket
import java.security.KeyStore
import java.security.cert.CertificateException
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLEngine
import javax.net.ssl.SSLSocket
import javax.net.ssl.TrustManagerFactory
import javax.net.ssl.X509ExtendedTrustManager

/** Holt die Server-CA eines v2-Einrichtungs-Links vom Agenten (nur bei der Einrichtung). */
fun interface ServerCaFetcher {
    /** @throws ServerCaFetchException */
    suspend fun fetch(enrollAddr: String, expectedSha256: ByteArray): ByteArray
}

/**
 * TLS-1.3-Handshake zur Enroll-Adresse ohne Client-Zertifikat und ohne Nutzdaten (wie iOS
 * `TLSServerCAFetcher`).
 *
 * Sicherheit: Im Handshake liest ein eigener Trust-Manager die gesendete Kette, wählt die CA per
 * Fingerabdruck ([ServerCaPick]) und prüft das Leaf mit genau dieser CA als einzigem Anker, den
 * Hostnamen über die Endpunkt-Prüfung (`HTTPS`) des Sockets. Nur dann gilt der Handshake; danach
 * wird die Verbindung ohne Nutzdaten geschlossen.
 */
class TlsServerCaFetcher(private val timeoutMs: Int = 15_000) : ServerCaFetcher {
    override suspend fun fetch(enrollAddr: String, expectedSha256: ByteArray): ByteArray = withContext(Dispatchers.IO) {
        val (host, port) = hostPort(enrollAddr) ?: throw ServerCaFetchException.Unreachable(null)
        val tm = PinningTrustManager(expectedSha256)
        val ctx = SSLContext.getInstance("TLS").apply { init(null, arrayOf(tm), null) }
        try {
            Socket().use { raw ->
                raw.connect(InetSocketAddress(host, port), timeoutMs)
                raw.soTimeout = timeoutMs
                (ctx.socketFactory.createSocket(raw, host, port, true) as SSLSocket).use { s ->
                    s.enabledProtocols = arrayOf("TLSv1.3")
                    s.sslParameters = s.sslParameters.apply { endpointIdentificationAlgorithm = "HTTPS" }
                    s.startHandshake()
                }
            }
        } catch (e: IOException) {
            // Abgelehnte Prüfung: deren Ergebnis; sonst Netzfehler.
            throw tm.rejected ?: ServerCaFetchException.Unreachable(e)
        }
        tm.accepted ?: throw ServerCaFetchException.Unreachable(null)
    }

    private class PinningTrustManager(private val expectedSha256: ByteArray) : X509ExtendedTrustManager() {
        @Volatile var accepted: ByteArray? = null
        @Volatile var rejected: ServerCaFetchException? = null

        override fun checkServerTrusted(chain: Array<X509Certificate>, authType: String, socket: Socket) {
            val ca = try {
                ServerCaPick.pick(chain.map { it.encoded }, expectedSha256)
            } catch (e: ServerCaFetchException) {
                rejected = e
                throw CertificateException(e.message)
            }
            try {
                anchoredTo(ca).checkServerTrusted(chain, authType, socket)
            } catch (e: CertificateException) {
                rejected = ServerCaFetchException.Mismatch()
                throw e
            }
            accepted = ca
        }

        /** Trust-Manager der Plattform mit [caDer] als einzigem Anker (prüft auch den Hostnamen). */
        private fun anchoredTo(caDer: ByteArray): X509ExtendedTrustManager {
            val ca = CertificateFactory.getInstance("X.509").generateCertificate(caDer.inputStream())
            val ks = KeyStore.getInstance(KeyStore.getDefaultType()).apply {
                load(null)
                setCertificateEntry("server-ca", ca)
            }
            val tmf = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm()).apply { init(ks) }
            return tmf.trustManagers.filterIsInstance<X509ExtendedTrustManager>().first()
        }

        override fun checkServerTrusted(chain: Array<X509Certificate>, authType: String, engine: SSLEngine) =
            throw CertificateException("socket only")

        override fun checkServerTrusted(chain: Array<X509Certificate>, authType: String) =
            throw CertificateException("socket only (hostname check)")

        override fun checkClientTrusted(chain: Array<X509Certificate>, authType: String, socket: Socket) =
            throw CertificateException("client")

        override fun checkClientTrusted(chain: Array<X509Certificate>, authType: String, engine: SSLEngine) =
            throw CertificateException("client")

        override fun checkClientTrusted(chain: Array<X509Certificate>, authType: String) = throw CertificateException("client")

        override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()
    }

    private companion object {
        /** `host:port` bzw. `[v6]:port` (die Einrichtung hat das Format geprüft). */
        fun hostPort(addr: String): Pair<String, Int>? {
            val host: String
            val port: String
            if (addr.startsWith("[")) {
                val close = addr.indexOf(']')
                if (close < 0 || !addr.startsWith("]:", close)) return null
                host = addr.substring(1, close)
                port = addr.substring(close + 2)
            } else {
                val colon = addr.lastIndexOf(':')
                if (colon <= 0) return null
                host = addr.substring(0, colon)
                port = addr.substring(colon + 1)
            }
            return port.toIntOrNull()?.takeIf { it in 1..65535 }?.let { host to it }
        }
    }
}
