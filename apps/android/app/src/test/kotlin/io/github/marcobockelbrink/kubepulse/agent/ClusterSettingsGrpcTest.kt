package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.Duration
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.ClusterSettings
import io.github.marcobockelbrink.kubepulse.core.NodeGrace
import io.github.marcobockelbrink.kubepulse.core.Protocol
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSourceException
import io.grpc.ManagedChannel
import io.grpc.Metadata
import io.grpc.Server
import io.grpc.ServerCall
import io.grpc.ServerCallHandler
import io.grpc.ServerInterceptor
import io.grpc.ServerInterceptors
import io.grpc.Status
import io.grpc.StatusException
import io.grpc.inprocess.InProcessChannelBuilder
import io.grpc.inprocess.InProcessServerBuilder
import kotlinx.coroutines.runBlocking
import kubepulse.v1.PulseOuterClass
import kubepulse.v1.PulseServiceGrpcKt
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.net.URI
import java.util.Collections
import java.util.UUID

/** `GetClusterSettings` und `SetClusterSettings` gegen einen In-Prozess-Agenten: Werte, Metadaten, Fehlerzuordnung. */
class ClusterSettingsGrpcTest {
    private val name = InProcessServerBuilder.generateName()
    private val seen: MutableList<Metadata> = Collections.synchronizedList(mutableListOf())
    private var server: Server? = null
    private val channels = mutableListOf<ManagedChannel>()

    private val cluster = ClusterConfig(
        id = UUID.fromString("00000000-0000-0000-0000-000000000001"), name = "lab", addr = "agent.example:8443",
        enrollAddr = "agent.example:8444", issuer = URI("https://idp.example"), clientId = "kube-pulse", serverCaDer = ByteArray(0),
    )

    @After
    fun tearDown() {
        channels.forEach { it.shutdownNow() }
        server?.shutdownNow()
    }

    private fun channel(): ManagedChannel = InProcessChannelBuilder.forName(name).directExecutor().build().also { channels += it }

    private val record = object : ServerInterceptor {
        override fun <Q, R> interceptCall(call: ServerCall<Q, R>, headers: Metadata, next: ServerCallHandler<Q, R>): ServerCall.Listener<Q> {
            seen += headers
            return next.startCall(call, headers)
        }
    }

    private fun serve(impl: PulseServiceGrpcKt.PulseServiceCoroutineImplBase) {
        server = InProcessServerBuilder.forName(name).directExecutor().addService(ServerInterceptors.intercept(impl, record)).build().start()
    }

    private fun minutes(m: Long) = Duration.newBuilder().setSeconds(m * 60).build()

    private fun settings(join: Long = 10, maint: Long = 30, version: Long = 3, editable: Boolean = true, persisted: Boolean = true) =
        PulseOuterClass.ClusterSettings.newBuilder().setJoinGrace(minutes(join)).setMaintenanceGrace(minutes(maint))
            .setVersion(version).setEditable(editable).setPersisted(persisted).build()

    private fun agent(get: suspend () -> PulseOuterClass.ClusterSettings = { settings() }, set: suspend (PulseOuterClass.SetClusterSettingsRequest) -> PulseOuterClass.ClusterSettings = { settings() }) =
        object : PulseServiceGrpcKt.PulseServiceCoroutineImplBase() {
            override suspend fun getClusterSettings(request: PulseOuterClass.GetClusterSettingsRequest) = get()
            override suspend fun setClusterSettings(request: PulseOuterClass.SetClusterSettingsRequest) = set(request)
        }

    private fun status(code: Status, description: String? = null) = StatusException(code.withDescription(description))

    private fun header(md: Metadata, key: String) = md.getAll(Metadata.Key.of(key, Metadata.ASCII_STRING_MARSHALLER))?.toList() ?: emptyList()

    private fun fetcher() = ClusterSettingsFetcher(cluster, ::channel)

    @Test
    fun getMapsValuesAndSendsTokenAndProtocol() = runBlocking {
        serve(agent(get = { settings(join = 12, maint = 45, version = 7, editable = false, persisted = false) }))
        val s = fetcher().get("tok-1")
        assertEquals(ClusterSettings(NodeGrace(12, 45), version = 7, editable = false, persisted = false), s)
        assertEquals(listOf("Bearer tok-1"), header(seen.single(), "authorization"))
        assertEquals(listOf(Protocol.LEVEL.toString()), header(seen.single(), "kp-protocol"))
    }

    /** Eingeladenes Gerät: kein Token, `authorization` fehlt ganz. */
    @Test
    fun invitedDeviceSendsNoToken() = runBlocking {
        serve(agent())
        ClusterSettingsFetcher(cluster.copy(access = io.github.marcobockelbrink.kubepulse.core.Access.Invite("anna", "0123456789abcdef0123456789abcdef")), ::channel).get("tok-1")
        assertEquals(emptyList<String>(), header(seen.single(), "authorization"))
    }

    @Test
    fun valuesOutsideTheRangeAreClampedForDisplay() = runBlocking {
        serve(agent(get = { settings(join = 0, maint = 100_000) }))
        val s = fetcher().get("t")
        assertTrue("nie ein Wert, den die App nicht speichern könnte", s.grace.isValid)
        assertEquals(NodeGrace(NodeGrace.JOIN_RANGE.first, NodeGrace.MAINTENANCE_RANGE.last), s.grace)
    }

    @Test
    fun setSendsGraceAndBaseVersion() = runBlocking {
        var got: PulseOuterClass.SetClusterSettingsRequest? = null
        serve(agent(set = { got = it; settings(join = 15, maint = 60, version = 8) }))
        val s = fetcher().set("tok-2", NodeGrace(15, 60), baseVersion = 7)
        assertEquals(8L, s.version)
        assertEquals(15L * 60, got!!.joinGrace.seconds)
        assertEquals(60L * 60, got!!.maintenanceGrace.seconds)
        assertEquals(7L, got!!.baseVersion)
        assertEquals(listOf("Bearer tok-2"), header(seen.single(), "authorization"))
    }

    @Test
    fun setRefusesInvalidValuesWithoutACall() = runBlocking {
        serve(agent())
        try {
            fetcher().set("t", NodeGrace(1, 30), 0)
            fail("erwartet: Ausnahme")
        } catch (_: IllegalArgumentException) {
        }
        assertEquals(0, seen.size)
    }

    @Test
    fun errorsAreMapped() = runBlocking {
        suspend fun get(code: StatusException): Throwable {
            server?.shutdownNow()
            serve(agent(get = { throw code }))
            return try {
                fetcher().get("t"); fail("erwartet: Ausnahme"); error("unreachable")
            } catch (e: Exception) {
                e
            }
        }
        assertTrue(get(status(Status.UNIMPLEMENTED)) is SettingsException.Unsupported)
        assertTrue(get(status(Status.ABORTED)) is SettingsException.Aborted)
        assertTrue(get(status(Status.PERMISSION_DENIED)) is SettingsException.Denied)
        assertTrue(get(status(Status.INVALID_ARGUMENT)) is SettingsException.Invalid)
        assertTrue(get(status(Status.RESOURCE_EXHAUSTED)) is SettingsException.Exhausted)
        assertTrue(get(status(Status.UNAUTHENTICATED)) is PulseSourceException.Unauthenticated)
        assertTrue(get(status(Status.UNAVAILABLE)) is PulseSourceException.Other)
        val tooOld = get(status(Status.FAILED_PRECONDITION, "app_too_old"))
        assertTrue(tooOld is PulseSourceException.AppTooOld)
    }

    @Test
    fun setMapsAbortedAndDenied() = runBlocking {
        serve(agent(set = { throw status(Status.ABORTED) }))
        try {
            fetcher().set("t", NodeGrace(10, 30), 1); fail("erwartet: Ausnahme")
        } catch (e: Exception) {
            assertTrue(e is SettingsException.Aborted)
        }
        server?.shutdownNow()
        serve(agent(set = { throw status(Status.PERMISSION_DENIED) }))
        try {
            fetcher().set("t", NodeGrace(10, 30), 1); fail("erwartet: Ausnahme")
        } catch (e: Exception) {
            assertTrue(e is SettingsException.Denied)
        }
    }
}
