package io.github.marcobockelbrink.kubepulse.agent

import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.security.DeviceKeys
import io.github.marcobockelbrink.kubepulse.security.TestPki
import io.grpc.BindableService
import io.grpc.MethodDescriptor
import io.grpc.ServerServiceDefinition
import io.grpc.ServerInterceptor
import io.grpc.stub.ServerCalls
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import java.io.ByteArrayInputStream
import java.io.InputStream
import java.security.KeyPair
import java.util.UUID

/**
 * R8-Rauchtest: ein echter gRPC-Aufruf (`WatchPulse` über TLS 1.3 + mTLS) mit den App-Klassen. Läuft im
 * Debug-Lauf mit und gegen den minifizierten Release-Build mit
 * `./gradlew :app:connectedReleaseAndroidTest -Pkp.r8Smoke -Pandroid.testInstrumentationRunnerArguments.class=io.github.marcobockelbrink.kubepulse.agent.R8SmokeTest`.
 * Der Server antwortet mit von Hand kodierten Protobuf-Bytes, damit nur die Nachrichtenklassen der App
 * (protobuf-lite, per Reflection) im Spiel sind und der Test nicht selbst von ihnen abhängt.
 */
@RunWith(AndroidJUnit4::class)
class R8SmokeTest {
    private val issuer = "https://idp-${UUID.randomUUID()}.example"
    private var server: io.grpc.Server? = null

    // Nur App-API, die auch die App selbst nutzt (sonst entfernt oder verschiebt R8 sie im Release).
    private val keys = DeviceKeys(requireSecureHardware = false)

    @After
    fun tearDown() {
        server?.shutdownNow()
        keys.delete(issuer)
    }

    private object Bytes : MethodDescriptor.Marshaller<ByteArray> {
        override fun stream(value: ByteArray): InputStream = ByteArrayInputStream(value)
        override fun parse(stream: InputStream): ByteArray = stream.readBytes()
    }

    /** Pulse{pods_total=7, status=YELLOW, not_ready_nodes=[{name="n1"}], interval=15, agent_version="0.6.0", protocol_level=1, min_app_level=1}. */
    private val pulseBytes = byteArrayOf(
        0x10, 0x07,
        0x50, 0x02,
        0x5a, 0x04, 0x0a, 0x02, 'n'.code.toByte(), '1'.code.toByte(),
        0x70, 0x0f,
        0x7a, 0x05, '0'.code.toByte(), '.'.code.toByte(), '6'.code.toByte(), '.'.code.toByte(), '0'.code.toByte(),
        0x80.toByte(), 0x01, 0x01,
        0x88.toByte(), 0x01, 0x01,
    )

    @Test
    fun releaseBuildMakesRealGrpcCall() = runBlocking {
        val method = MethodDescriptor.newBuilder(Bytes, Bytes)
            .setType(MethodDescriptor.MethodType.SERVER_STREAMING)
            .setFullMethodName("kubepulse.v1.PulseService/WatchPulse")
            .build()
        val service = BindableService {
            ServerServiceDefinition.builder("kubepulse.v1.PulseService")
                .addMethod(method, ServerCalls.asyncServerStreamingCall { _, out -> out.onNext(pulseBytes); out.onCompleted() })
                .build()
        }
        val pass = object : ServerInterceptor {
            override fun <Q, R> interceptCall(call: io.grpc.ServerCall<Q, R>, headers: io.grpc.Metadata, next: io.grpc.ServerCallHandler<Q, R>) =
                next.startCall(call, headers)
        }
        val pki = TestPki()
        val key = keys.forIssuer(issuer)
        val leaf = pki.deviceLeaf(KeyPair(key.publicKey, keys.privateKey(issuer)))
        server = Tls13GrpcServer.start(pki.serverTls(), true, service, pass)
        val identity = ClientIdentity(listOf(leaf.certificate.encoded, pki.enrollCa.certificate.encoded), keys.privateKey(issuer))

        val pulses = GrpcPulseSource(oidcConfig()) { AgentChannel.open("localhost:${server!!.port}", pki.serverCa.certificate.encoded, identity) }
            .open("tok").toList()

        val p = pulses.single()
        assertEquals(PulseStatus.YELLOW, p.status)
        assertEquals(7, p.podsTotal)
        assertEquals("n1", p.notReadyNodes.single().name)
        assertEquals(15, p.intervalSeconds)
        assertEquals("0.6.0", p.agentVersion)
        assertEquals(1, p.protocolLevel)
        assertEquals(1, p.minAppLevel)
    }

    /** OIDC-Cluster: der Puls schickt das Token mit (wie vor #69 ohne Konfiguration). */
    private fun oidcConfig() = io.github.marcobockelbrink.kubepulse.core.ClusterConfig(
        java.util.UUID.randomUUID(), "Test", "localhost:9090", "localhost:9443",
        java.net.URI("https://login.example.org/realms/kube-pulse"), "kube-pulse", byteArrayOf(1),
    )

}
