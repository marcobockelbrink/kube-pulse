package io.github.marcobockelbrink.kubepulse.security

import android.annotation.SuppressLint
import java.io.ByteArrayInputStream
import java.net.InetAddress
import java.net.Socket
import java.security.KeyStore
import java.security.Principal
import java.security.PrivateKey
import java.security.cert.CertificateException
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.util.Locale
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLEngine
import javax.net.ssl.SSLSession
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory
import javax.net.ssl.TrustManagerFactory
import javax.net.ssl.X509ExtendedKeyManager
import javax.net.ssl.X509ExtendedTrustManager
import javax.net.ssl.X509TrustManager

/**
 * TLS zum Agenten (Protokoll-Notizen §3/§4): nur TLS 1.3; Vertrauen ausschließlich in die CA aus dem
 * Einrichtungs-Link (keine System-CAs); volle Kettenprüfung plus Hostname-Prüfung gegen den festen
 * [host] aus `addr`/`enroll` (SAN DNS oder IP, nie CN, nie die aufgelöste Adresse). Mit [clientChain]
 * und [key] schickt der Client die Kette `[leaf, enrollment CA]` mit dem Keystore-Schlüssel.
 */
object PinnedTls {
    private const val TLS13 = "TLSv1.3"

    fun socketFactory(
        caDer: ByteArray,
        host: String,
        clientChain: List<ByteArray>? = null,
        key: PrivateKey? = null,
    ): SSLSocketFactory {
        require((clientChain == null) == (key == null)) { "client chain and key go together" }
        val ca = parse(caDer)
        val trust = PinnedTrustManager(platformTrust(ca), host)
        val keyManagers = if (clientChain != null && key != null) {
            require(clientChain.size == 2) { "client chain must be [leaf, enrollment CA]" }
            arrayOf(FixedKeyManager(clientChain.map(::parse).toTypedArray(), key))
        } else {
            null
        }
        val ctx = SSLContext.getInstance("TLS")
        ctx.init(keyManagers, arrayOf(trust), null)
        return Tls13OnlyFactory(ctx.socketFactory)
    }

    private fun parse(der: ByteArray): X509Certificate =
        CertificateFactory.getInstance("X.509").generateCertificate(ByteArrayInputStream(der)) as X509Certificate

    /** Kettenprüfung der Plattform (PKIX) mit genau einem Vertrauensanker. */
    private fun platformTrust(ca: X509Certificate): X509TrustManager {
        val store = KeyStore.getInstance(KeyStore.getDefaultType()).apply {
            load(null)
            setCertificateEntry("setup-link-ca", ca)
        }
        val tmf = TrustManagerFactory.getInstance(TrustManagerFactory.getDefaultAlgorithm()).apply { init(store) }
        return tmf.trustManagers.filterIsInstance<X509TrustManager>().single()
    }

    /**
     * Prüft Kette (Plattform, nur unser Anker), Hostname gegen den festen Host und, wo die Sitzung schon
     * sichtbar ist, dass wirklich TLS 1.3 ausgehandelt wurde. Nimmt nie Client-Zertifikate an.
     */
    // Kein Eigenbau der Prüfung: die Kette prüft die Plattform ([delegate]); hier kommen nur strengere
    // Bedingungen dazu (fester Hostname, TLS 1.3, keine Client-Zertifikate).
    @SuppressLint("CustomX509TrustManager")
    private class PinnedTrustManager(private val delegate: X509TrustManager, private val host: String) : X509ExtendedTrustManager() {
        override fun checkServerTrusted(chain: Array<out X509Certificate>?, authType: String?) {
            if (chain.isNullOrEmpty()) throw CertificateException("empty server chain")
            delegate.checkServerTrusted(chain, authType)
            if (!HostnameMatch.matches(host, chain[0])) throw CertificateException("server certificate does not match the agent host")
        }

        override fun checkServerTrusted(chain: Array<out X509Certificate>?, authType: String?, socket: Socket?) {
            requireTls13((socket as? SSLSocket)?.handshakeSession)
            checkServerTrusted(chain, authType)
        }

        override fun checkServerTrusted(chain: Array<out X509Certificate>?, authType: String?, engine: SSLEngine?) {
            requireTls13(engine?.handshakeSession)
            checkServerTrusted(chain, authType)
        }

        private fun requireTls13(session: SSLSession?) {
            val protocol = session?.protocol ?: return
            if (protocol != TLS13) throw CertificateException("TLS 1.3 required")
        }

        override fun checkClientTrusted(chain: Array<out X509Certificate>?, authType: String?) =
            throw CertificateException("client certificates are not accepted")

        override fun checkClientTrusted(chain: Array<out X509Certificate>?, authType: String?, socket: Socket?) =
            throw CertificateException("client certificates are not accepted")

        override fun checkClientTrusted(chain: Array<out X509Certificate>?, authType: String?, engine: SSLEngine?) =
            throw CertificateException("client certificates are not accepted")

        override fun getAcceptedIssuers(): Array<X509Certificate> = delegate.acceptedIssuers
    }

    /** Liefert immer die Gerätekette `[leaf, enrollment CA]` mit dem Keystore-Schlüssel (nur EC). */
    private class FixedKeyManager(private val chain: Array<X509Certificate>, private val key: PrivateKey) : X509ExtendedKeyManager() {
        private fun pick(keyTypes: Array<out String>?): String? =
            if (keyTypes == null || keyTypes.any { it.startsWith("EC") }) ALIAS else null

        override fun chooseClientAlias(keyType: Array<out String>?, issuers: Array<out Principal>?, socket: Socket?) = pick(keyType)
        override fun chooseEngineClientAlias(keyType: Array<out String>?, issuers: Array<out Principal>?, engine: SSLEngine?) = pick(keyType)
        override fun getClientAliases(keyType: String?, issuers: Array<out Principal>?) = arrayOf(ALIAS)
        override fun getCertificateChain(alias: String?) = if (alias == ALIAS) chain.clone() else null
        override fun getPrivateKey(alias: String?) = if (alias == ALIAS) key else null
        override fun getServerAliases(keyType: String?, issuers: Array<out Principal>?): Array<String>? = null
        override fun chooseServerAlias(keyType: String?, issuers: Array<out Principal>?, socket: Socket?): String? = null

        companion object {
            const val ALIAS = "device"
        }
    }

    /** Jeder Socket nur mit TLS 1.3 (grpc-okhttp schränkt die Protokolle danach höchstens weiter ein). */
    private class Tls13OnlyFactory(private val d: SSLSocketFactory) : SSLSocketFactory() {
        private fun Socket.only13(): Socket = also { (it as SSLSocket).enabledProtocols = arrayOf(TLS13) }
        override fun getDefaultCipherSuites(): Array<String> = d.defaultCipherSuites
        override fun getSupportedCipherSuites(): Array<String> = d.supportedCipherSuites
        override fun createSocket(s: Socket?, host: String?, port: Int, autoClose: Boolean): Socket =
            d.createSocket(s, host, port, autoClose).only13()
        override fun createSocket(host: String?, port: Int): Socket = d.createSocket(host, port).only13()
        override fun createSocket(host: String?, port: Int, localHost: InetAddress?, localPort: Int): Socket =
            d.createSocket(host, port, localHost, localPort).only13()
        override fun createSocket(host: InetAddress?, port: Int): Socket = d.createSocket(host, port).only13()
        override fun createSocket(address: InetAddress?, port: Int, localAddress: InetAddress?, localPort: Int): Socket =
            d.createSocket(address, port, localAddress, localPort).only13()
    }
}

/**
 * Hostname-Prüfung (RFC 6125, wie Go `VerifyHostname`): IP-Literale nur gegen IP-SANs (Bytevergleich),
 * Namen nur gegen DNS-SANs, ohne Groß-/Kleinschreibung, ein Punkt am Ende zählt nicht. Ein Platzhalter
 * nur als ganzes linkes Label (`*.a.b`), deckt genau ein Label ab. Der CN zählt nie.
 */
internal object HostnameMatch {
    private const val SAN_DNS = 2
    private const val SAN_IP = 7

    fun matches(host: String, cert: X509Certificate): Boolean {
        val h = host.trimEnd('.').lowercase(Locale.ROOT)
        if (h.isEmpty()) return false
        val sans = try {
            cert.subjectAlternativeNames ?: return false
        } catch (_: Exception) {
            return false
        }
        val ip = ipLiteral(h)
        return sans.any { san ->
            val type = san.getOrNull(0) as? Int
            val value = san.getOrNull(1) as? String ?: return@any false
            when {
                ip != null -> type == SAN_IP && ipLiteral(value.lowercase(Locale.ROOT))?.contentEquals(ip) == true
                type == SAN_DNS -> dnsMatches(h, value.trimEnd('.').lowercase(Locale.ROOT))
                else -> false
            }
        }
    }

    private fun dnsMatches(host: String, pattern: String): Boolean {
        if (pattern.isEmpty()) return false
        if (!pattern.startsWith("*.")) return host == pattern
        val suffix = pattern.substring(1) // ".a.b"
        // Platzhalter nur mit mindestens zwei Labels dahinter und ohne weiteren Stern.
        if (suffix.count { it == '.' } < 2 || suffix.contains('*')) return false
        if (!host.endsWith(suffix)) return false
        val label = host.substring(0, host.length - suffix.length)
        return label.isNotEmpty() && !label.contains('.')
    }

    /** Bytes eines IPv4-/IPv6-Literals, sonst `null` (ohne Namensauflösung). */
    private fun ipLiteral(s: String): ByteArray? {
        val v4 = s.split('.')
        val isV4 = v4.size == 4 && v4.all { p -> p.isNotEmpty() && p.length <= 3 && p.all { it in '0'..'9' } && p.toInt() <= 255 }
        val isV6 = s.contains(':') && s.all { it in '0'..'9' || it in 'a'..'f' || it == ':' || it == '.' }
        if (!isV4 && !isV6) return null
        return try {
            InetAddress.getByName(s).address
        } catch (_: Exception) {
            null
        }
    }
}
