package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.Timestamp
import io.github.marcobockelbrink.kubepulse.core.Access
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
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
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.net.URI
import java.time.Instant
import java.util.Collections
import java.util.UUID

/** `ListEvents` gegen einen In-Prozess-Agenten: Anfrage (Knoten-Ereignisse, `since`), Metadaten, Fehler. */
class EventFetcherGrpcTest {
    private val name = InProcessServerBuilder.generateName()
    private val seen: MutableList<Metadata> = Collections.synchronizedList(mutableListOf())
    private val requests: MutableList<PulseOuterClass.ListEventsRequest> = Collections.synchronizedList(mutableListOf())
    private var server: Server? = null
    private val channels = mutableListOf<ManagedChannel>()

    private val cluster = ClusterConfig(
        id = UUID.fromString("00000000-0000-0000-0000-0000000000e1"), name = "lab", addr = "agent.example:8443",
        enrollAddr = "agent.example:8444", issuer = URI("https://idp.example"), clientId = "kube-pulse", serverCaDer = ByteArray(0),
    )
    private val invited = cluster.copy(access = Access.Invite("anna", "0123456789abcdef0123456789abcdef"))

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

    private fun serve(reply: suspend (PulseOuterClass.ListEventsRequest) -> PulseOuterClass.ListEventsResponse = { PulseOuterClass.ListEventsResponse.getDefaultInstance() }) {
        val impl = object : PulseServiceGrpcKt.PulseServiceCoroutineImplBase() {
            override suspend fun listEvents(request: PulseOuterClass.ListEventsRequest): PulseOuterClass.ListEventsResponse {
                requests += request
                return reply(request)
            }
        }
        server = InProcessServerBuilder.forName(name).directExecutor().addService(ServerInterceptors.intercept(impl, record)).build().start()
    }

    private fun header(md: Metadata, key: String) = md.getAll(Metadata.Key.of(key, Metadata.ASCII_STRING_MARSHALLER))?.toList() ?: emptyList()

    private fun fetcher(config: ClusterConfig = cluster) = EventFetcher(config, ::channel)

    @Test
    fun listEventsAlwaysAsksForNodeEvents() = runBlocking {
        serve()
        fetcher().listEvents(null, "tok")
        fetcher().listEvents(Instant.ofEpochSecond(1_800_000_000), "tok")
        assertEquals(2, requests.size)
        assertTrue(requests.all { it.includeNodeEvents })
    }

    @Test
    fun sinceIsOmittedWhenNullAndKeepsFullPrecision() = runBlocking {
        serve()
        fetcher().listEvents(null, "tok")
        fetcher().listEvents(Instant.ofEpochSecond(1_800_000_000, 123_456_789), "tok")
        assertFalse(requests[0].hasSince())
        assertEquals(Timestamp.newBuilder().setSeconds(1_800_000_000).setNanos(123_456_789).build(), requests[1].since)
    }

    @Test
    fun sendsTokenAndProtocolForOidc() = runBlocking {
        serve()
        fetcher().listEvents(null, "tok-1")
        assertEquals(listOf("Bearer tok-1"), header(seen.single(), "authorization"))
        assertEquals(listOf(Protocol.LEVEL.toString()), header(seen.single(), "kp-protocol"))
    }

    @Test
    fun inviteDeviceSendsNoToken() = runBlocking {
        serve()
        fetcher(invited).listEvents(null, "tok-1")
        assertEquals(emptyList<String>(), header(seen.single(), "authorization"))
        assertTrue(requests.single().includeNodeEvents)
    }

    @Test
    fun mapsTheResponse() = runBlocking {
        serve {
            PulseOuterClass.ListEventsResponse.newBuilder()
                .addEvents(
                    PulseOuterClass.PulseEvent.newBuilder().setId("aaaa").setTime(Timestamp.newBuilder().setSeconds(1_800_000_000))
                        .setFrom(PulseOuterClass.Status.STATUS_GREEN).setTo(PulseOuterClass.Status.STATUS_YELLOW),
                )
                .setRecordingSince(Timestamp.newBuilder().setSeconds(1_700_000_000)).build()
        }
        val h = fetcher().listEvents(null, null)
        assertEquals(listOf("aaaa"), h.events.map { it.id })
        assertEquals(Instant.ofEpochSecond(1_700_000_000), h.recordingSince)
    }

    @Test
    fun oldAgentUnimplementedIsAPulseSourceException() = runBlocking {
        serve { throw StatusException(Status.UNIMPLEMENTED) }
        try {
            fetcher().listEvents(null, "t")
            fail("erwartet: Ausnahme")
        } catch (e: PulseSourceException) {
            assertTrue(e is PulseSourceException.Other)
        }
    }

    @Test
    fun errorsAreMapped() = runBlocking {
        serve { throw StatusException(Status.UNAUTHENTICATED) }
        try {
            fetcher().listEvents(null, "t")
            fail("erwartet: Ausnahme")
        } catch (e: PulseSourceException) {
            assertTrue(e is PulseSourceException.Unauthenticated)
        }
    }
}
