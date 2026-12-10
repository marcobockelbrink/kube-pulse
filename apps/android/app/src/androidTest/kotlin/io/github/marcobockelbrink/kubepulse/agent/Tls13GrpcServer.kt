package io.github.marcobockelbrink.kubepulse.agent

import io.grpc.BindableService
import io.grpc.Server
import io.grpc.ServerCredentials
import io.grpc.ServerInterceptor
import io.grpc.ServerInterceptors
import io.grpc.okhttp.OkHttpServerBuilder
import io.grpc.okhttp.internal.CipherSuite
import io.grpc.okhttp.internal.ConnectionSpec
import io.grpc.okhttp.internal.TlsVersion
import okhttp3.tls.HandshakeCertificates
import java.net.InetAddress
import java.net.InetSocketAddress
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory

/**
 * grpc-okhttp-Server nur mit TLS 1.3 (wie der Go-Agent). grpc-okhttp bietet von sich aus nur TLS 1.2 an;
 * die öffentliche API nimmt eine eigene ConnectionSpec nur als okhttp-2-Typ, darum hier per Reflection
 * (nur im Test).
 */
object Tls13GrpcServer {
    fun start(tls: HandshakeCertificates, requireClientAuth: Boolean, service: BindableService, interceptor: ServerInterceptor): Server {
        val ctx = SSLContext.getInstance("TLS").apply { init(arrayOf(tls.keyManager), arrayOf(tls.trustManager), null) }
        val factory = ClientAuthFactory(ctx.socketFactory, requireClientAuth)
        val spec = ConnectionSpec.Builder(true)
            .tlsVersions(TlsVersion.TLS_1_3)
            // Die TLS-1.2-Suite wird nie ausgehandelt (nur TLS 1.3 aktiv); Conscrypt leitet aus ihr aber den
            // Schlüsseltyp des Server-Zertifikats ab (sonst NO_CERTIFICATE_SET).
            .cipherSuites(
                CipherSuite.TLS_AES_128_GCM_SHA256, CipherSuite.TLS_AES_256_GCM_SHA384, CipherSuite.TLS_CHACHA20_POLY1305_SHA256,
                CipherSuite.TLS_ECDHE_ECDSA_WITH_AES_128_GCM_SHA256,
            )
            .supportsTlsExtensions(true)
            .build()
        val creds = Class.forName("io.grpc.okhttp.SslSocketFactoryServerCredentials\$ServerCredentials")
            .getDeclaredConstructor(SSLSocketFactory::class.java, ConnectionSpec::class.java)
            .apply { isAccessible = true }
            .newInstance(factory, spec) as ServerCredentials
        return OkHttpServerBuilder.forPort(InetSocketAddress(InetAddress.getByName("localhost"), 0), creds)
            .addService(ServerInterceptors.intercept(service, interceptor))
            .build().start()
    }

    private class ClientAuthFactory(private val d: SSLSocketFactory, private val need: Boolean) : SSLSocketFactory() {
        private fun java.net.Socket.cfg() = also { (it as SSLSocket).needClientAuth = need }
        override fun getDefaultCipherSuites(): Array<String> = d.defaultCipherSuites
        override fun getSupportedCipherSuites(): Array<String> = d.supportedCipherSuites
        override fun createSocket(s: java.net.Socket?, host: String?, port: Int, autoClose: Boolean) =
            d.createSocket(s, host, port, autoClose).cfg()
        override fun createSocket(host: String?, port: Int) = d.createSocket(host, port).cfg()
        override fun createSocket(host: String?, port: Int, lh: InetAddress?, lp: Int) = d.createSocket(host, port, lh, lp).cfg()
        override fun createSocket(host: InetAddress?, port: Int) = d.createSocket(host, port).cfg()
        override fun createSocket(a: InetAddress?, port: Int, la: InetAddress?, lp: Int) = d.createSocket(a, port, la, lp).cfg()
    }
}
