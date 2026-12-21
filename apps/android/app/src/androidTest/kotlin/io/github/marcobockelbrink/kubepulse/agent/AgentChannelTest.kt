package io.github.marcobockelbrink.kubepulse.agent

import androidx.test.ext.junit.runners.AndroidJUnit4
import com.google.protobuf.ByteString
import com.google.protobuf.Timestamp
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.Protocol
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.security.DeviceKeys
import io.github.marcobockelbrink.kubepulse.security.TestPki
import io.grpc.Grpc
import io.grpc.Metadata
import io.grpc.Server
import io.grpc.ServerCall
import io.grpc.ServerCallHandler
import io.grpc.ServerInterceptor
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.flowOf
import kotlinx.coroutines.runBlocking
import kubepulse.v1.Enroll
import kubepulse.v1.EnrollServiceGrpcKt
import kubepulse.v1.PulseOuterClass
import kubepulse.v1.PulseServiceGrpcKt
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import java.net.URI
import java.security.KeyPair
import java.security.KeyStore
import java.security.cert.Certificate
import java.util.UUID
import java.util.concurrent.CopyOnWriteArrayList

/**
 * Ende zu Ende über das echte Netz: grpc-okhttp-Server mit TLS (Client-Zertifikat Pflicht für den
 * Puls-Dienst), Client über [AgentChannel] mit Keystore-Schlüssel und der Kette `[leaf, enrollment CA]`.
 */
@RunWith(AndroidJUnit4::class)
class AgentChannelTest {
    private val issuer = "https://idp-${UUID.randomUUID()}.example"
    private val servers = mutableListOf<Server>()
    private val seen = CopyOnWriteArrayList<Pair<Metadata, List<Certificate>>>()

    @After
    fun tearDown() {
        servers.forEach { it.shutdownNow() }
        KeyStore.getInstance("AndroidKeyStore").apply { load(null) }.deleteEntry(DeviceKeys.alias(issuer))
    }

    private val record = object : ServerInterceptor {
        override fun <Q, R> interceptCall(call: ServerCall<Q, R>, headers: Metadata, next: ServerCallHandler<Q, R>): ServerCall.Listener<Q> {
            val peer = call.attributes.get(Grpc.TRANSPORT_ATTR_SSL_SESSION)
                ?.let { s -> runCatching { s.peerCertificates.toList() }.getOrDefault(emptyList()) } ?: emptyList()
            seen += headers to peer
            return next.startCall(call, headers)
        }
    }

    private fun start(pki: TestPki, requireClientAuth: Boolean, service: io.grpc.BindableService): Int =
        Tls13GrpcServer.start(pki.serverTls(), requireClientAuth, service, record).also { servers += it }.port

    private fun header(md: Metadata, key: String) = md.getAll(Metadata.Key.of(key, Metadata.ASCII_STRING_MARSHALLER))?.toList()

    @Test
    fun watchPulseOverPinnedMutualTls() = runBlocking {
        val pki = TestPki()
        val keys = DeviceKeys(requireSecureHardware = false)
        val key = keys.forIssuer(issuer)
        val leaf = pki.deviceLeaf(KeyPair(key.publicKey, keys.privateKey(issuer)))
        val port = start(pki, true, object : PulseServiceGrpcKt.PulseServiceCoroutineImplBase() {
            override fun watchPulse(request: PulseOuterClass.WatchPulseRequest): Flow<PulseOuterClass.Pulse> = flowOf(
                PulseOuterClass.Pulse.newBuilder().setStatus(PulseOuterClass.Status.STATUS_YELLOW).setIntervalSeconds(15)
                    .setProtocolLevel(1).setMinAppLevel(1).build(),
            )
        })
        val identity = ClientIdentity(listOf(leaf.certificate.encoded, pki.enrollCa.certificate.encoded), keys.privateKey(issuer))
        val source = GrpcPulseSource(oidcConfig()) { AgentChannel.open("localhost:$port", pki.serverCa.certificate.encoded, identity) }
        val pulse = source.open("tok-live").first()
        assertEquals(PulseStatus.YELLOW, pulse.status)
        assertEquals(1, pulse.protocolLevel)

        val (md, peer) = seen.single()
        assertEquals(listOf("Bearer tok-live"), header(md, "authorization"))
        assertEquals(listOf(Protocol.LEVEL.toString()), header(md, "kp-protocol"))
        assertEquals(listOf<Certificate>(leaf.certificate, pki.enrollCa.certificate), peer)
    }

    @Test
    fun enrollOverPinnedTlsWithKeystoreKey() = runBlocking {
        val pki = TestPki()
        val keys = DeviceKeys(requireSecureHardware = false)
        val key = keys.forIssuer(issuer)
        val leaf = pki.deviceLeaf(KeyPair(key.publicKey, keys.privateKey(issuer)))
        val port = start(pki, false, object : EnrollServiceGrpcKt.EnrollServiceCoroutineImplBase() {
            override suspend fun enrollDevice(request: Enroll.EnrollDeviceRequest): Enroll.EnrollDeviceResponse =
                Enroll.EnrollDeviceResponse.newBuilder()
                    .addCertificateChainDer(ByteString.copyFrom(leaf.certificate.encoded))
                    .addCertificateChainDer(ByteString.copyFrom(pki.enrollCa.certificate.encoded))
                    .setNotAfter(Timestamp.newBuilder().setSeconds(leaf.certificate.notAfter.time / 1000))
                    .build()
        })
        val cfg = ClusterConfig(
            id = UUID.randomUUID(), name = "lab", addr = "localhost:1", enrollAddr = "localhost:$port",
            issuer = URI(issuer), clientId = "kube-pulse", serverCaDer = pki.serverCa.certificate.encoded,
        )
        val chain = Enroller().enroll(cfg, "tok-enroll", null, key)
        assertArrayEquals(leaf.certificate.encoded, chain.chainDer[0])
        val (md, _) = seen.single()
        assertEquals(listOf("Bearer tok-enroll"), header(md, "authorization"))
        assertEquals(listOf(Protocol.LEVEL.toString()), header(md, "kp-protocol"))
    }

    /** OIDC-Cluster: der Puls schickt das Token mit (wie vor #69 ohne Konfiguration). */
    private fun oidcConfig() = io.github.marcobockelbrink.kubepulse.core.ClusterConfig(
        java.util.UUID.randomUUID(), "Test", "localhost:9090", "localhost:9443",
        java.net.URI("https://login.example.org/realms/kube-pulse"), "kube-pulse", byteArrayOf(1),
    )

}
