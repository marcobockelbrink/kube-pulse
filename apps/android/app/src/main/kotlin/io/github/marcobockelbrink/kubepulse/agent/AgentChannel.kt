package io.github.marcobockelbrink.kubepulse.agent

import io.github.marcobockelbrink.kubepulse.security.PinnedTls
import io.grpc.ManagedChannel
import io.grpc.okhttp.OkHttpChannelBuilder
import java.security.PrivateKey

/** Geräteidentität für mTLS: Kette `[leaf, enrollment CA]` (DER) und der Keystore-Schlüssel dazu. */
class ClientIdentity(chainDer: List<ByteArray>, val privateKey: PrivateKey) {
    val chainDer: List<ByteArray> = chainDer.map { it.copyOf() }

    override fun toString(): String = "ClientIdentity(<redacted>)"
}

/** `host:port` aus dem Einrichtungs-Link; IPv6 in eckigen Klammern, [host] dann ohne Klammern. */
data class AgentAddress(val host: String, val port: Int) {
    companion object {
        fun parse(addr: String): AgentAddress {
            val colon = addr.lastIndexOf(':')
            require(colon > 0) { "agent address needs host:port" }
            var host = addr.substring(0, colon)
            val portText = addr.substring(colon + 1)
            if (host.startsWith("[")) {
                require(host.endsWith("]") && host.length > 2) { "bad IPv6 address" }
                host = host.substring(1, host.length - 1)
            } else {
                require(!host.contains(':') && !host.contains(']')) { "IPv6 address must be bracketed" }
            }
            require(host.isNotEmpty()) { "empty host" }
            require(portText.isNotEmpty() && portText.length <= 5 && portText.all { it in '0'..'9' }) { "bad port" }
            val port = portText.toInt()
            require(port in 1..65535) { "port out of range" }
            return AgentAddress(host, port)
        }
    }
}

/**
 * gRPC-Kanal zum Agenten (grpc-okhttp) über [PinnedTls]: TLS 1.3, nur die Setup-Link-CA, Hostname =
 * Host aus [addr] (auch Authority/SNI). Mit [identity] mTLS für den Puls-Dienst, ohne für Enrollment.
 * Keepalive bleibt aus (der Agent verlangt sonst ≥ 30 s). Der Aufrufer schließt den Kanal.
 */
object AgentChannel {
    private val TLS13_CIPHER_SUITES = arrayOf("TLS_AES_128_GCM_SHA256", "TLS_AES_256_GCM_SHA384", "TLS_CHACHA20_POLY1305_SHA256")

    fun open(addr: String, caDer: ByteArray, identity: ClientIdentity?): ManagedChannel {
        val a = AgentAddress.parse(addr)
        val tls = PinnedTls.socketFactory(caDer, a.host, identity?.chainDer, identity?.privateKey)
        return OkHttpChannelBuilder.forAddress(a.host, a.port)
            .sslSocketFactory(tls)
            // grpc-okhttp nimmt sonst nur TLS 1.2 (INTERNAL_DEFAULT_CONNECTION_SPEC) und schneidet das mit
            // den TLS-1.3-Sockets von PinnedTls zu „No protocols enabled“.
            .tlsConnectionSpec(arrayOf("TLSv1.3"), TLS13_CIPHER_SUITES)
            .keepAliveWithoutCalls(false)
            .build()
    }
}
