package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.ByteString
import com.google.protobuf.Timestamp
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.Protocol
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.crypto.P256Signer
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSourceException
import io.grpc.Context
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
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.runBlocking
import kubepulse.v1.Enroll
import kubepulse.v1.EnrollServiceGrpcKt
import kubepulse.v1.PulseOuterClass
import kubepulse.v1.PulseServiceGrpcKt
import okhttp3.tls.HeldCertificate
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.net.URI
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.Signature
import java.security.interfaces.ECPublicKey
import java.security.spec.ECGenParameterSpec
import java.time.Instant
import java.util.Collections
import java.util.UUID
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import kotlin.time.Duration.Companion.milliseconds

/** gRPC-Client gegen einen In-Prozess-Agenten: Metadaten, Fehlerzuordnung, Enrollment, Push-Konfiguration. */
class AgentGrpcTest {
    private val name = InProcessServerBuilder.generateName()
    private val seenHeaders: MutableList<Metadata> = Collections.synchronizedList(mutableListOf())
    private var server: Server? = null
    private val channels = mutableListOf<ManagedChannel>()

    @After
    fun tearDown() {
        channels.forEach { it.shutdownNow() }
        server?.shutdownNow()
    }

    private fun channel(): ManagedChannel = InProcessChannelBuilder.forName(name).directExecutor().build().also { channels += it }

    private val recordHeaders = object : ServerInterceptor {
        override fun <Q, R> interceptCall(call: ServerCall<Q, R>, headers: Metadata, next: ServerCallHandler<Q, R>): ServerCall.Listener<Q> {
            seenHeaders += headers
            return next.startCall(call, headers)
        }
    }

    private fun serve(pulse: PulseServiceGrpcKt.PulseServiceCoroutineImplBase? = null, enroll: EnrollServiceGrpcKt.EnrollServiceCoroutineImplBase? = null) {
        val b = InProcessServerBuilder.forName(name).directExecutor()
        pulse?.let { b.addService(ServerInterceptors.intercept(it, recordHeaders)) }
        enroll?.let { b.addService(ServerInterceptors.intercept(it, recordHeaders)) }
        server = b.build().start()
    }

    private fun status(code: Status, description: String? = null, trailers: Metadata? = null) =
        StatusException(if (description != null) code.withDescription(description) else code, trailers)

    private fun minAppTrailer(value: String) = Metadata().apply { put(Metadata.Key.of("kp-min-app-level", Metadata.ASCII_STRING_MARSHALLER), value) }

    private val greenPulse = PulseOuterClass.Pulse.newBuilder().setStatus(PulseOuterClass.Status.STATUS_GREEN).setIntervalSeconds(15).build()

    private fun watchServer(body: suspend () -> Flow<PulseOuterClass.Pulse>) = object : PulseServiceGrpcKt.PulseServiceCoroutineImplBase() {
        override fun watchPulse(request: PulseOuterClass.WatchPulseRequest): Flow<PulseOuterClass.Pulse> = flow { body().collect { emit(it) } }
    }

    private fun pushServer(body: suspend () -> PulseOuterClass.PushConfig) = object : PulseServiceGrpcKt.PulseServiceCoroutineImplBase() {
        override suspend fun getPushConfig(request: PulseOuterClass.GetPushConfigRequest): PulseOuterClass.PushConfig = body()
    }

    private fun header(md: Metadata, key: String): List<String> =
        md.getAll(Metadata.Key.of(key, Metadata.ASCII_STRING_MARSHALLER))?.toList() ?: emptyList()

    // ---- WatchPulse ----

    @Test
    fun watchSendsBearerTokenAndProtocolLevel() = runBlocking {
        serve(pulse = watchServer { flow { emit(greenPulse) } })
        val pulses = GrpcPulseSource(cluster, ::channel).open("tok-1").toList()
        assertEquals(listOf(PulseStatus.GREEN), pulses.map { it.status })
        val md = seenHeaders.single()
        assertEquals(listOf("Bearer tok-1"), header(md, "authorization"))
        assertEquals(listOf(Protocol.LEVEL.toString()), header(md, "kp-protocol"))
    }

    @Test
    fun watchMapsAppTooOldWithMinLevelFromTrailer() = runBlocking {
        serve(pulse = watchServer { throw status(Status.FAILED_PRECONDITION, "app_too_old", minAppTrailer("3")) })
        val e = collectError { GrpcPulseSource(cluster, ::channel).open("t").toList() }
        assertTrue("got $e", e is PulseSourceException.AppTooOld)
        assertEquals(3, (e as PulseSourceException.AppTooOld).minAppLevel)
    }

    @Test
    fun appTooOldWithoutUsableTrailerAsksForNextLevel() = runBlocking {
        for (trailer in listOf(null, minAppTrailer("x"), minAppTrailer("-2"), minAppTrailer("0"), minAppTrailer("99999999999"))) {
            server?.shutdownNow()
            serve(pulse = watchServer { throw status(Status.FAILED_PRECONDITION, "app_too_old", trailer) })
            val e = collectError { GrpcPulseSource(cluster, ::channel).open("t").toList() }
            assertEquals("trailer $trailer", Protocol.LEVEL + 1, (e as PulseSourceException.AppTooOld).minAppLevel)
        }
    }

    @Test
    fun watchMapsStatusCodes() = runBlocking {
        val cases = listOf(
            status(Status.UNAUTHENTICATED) to PulseSourceException.Unauthenticated::class,
            status(Status.PERMISSION_DENIED) to PulseSourceException.PermissionDenied::class,
            // Anderer FAILED_PRECONDITION-Text ist kein app_too_old.
            status(Status.FAILED_PRECONDITION, "something_else") to PulseSourceException.Other::class,
            status(Status.UNAVAILABLE) to PulseSourceException.Other::class,
            status(Status.RESOURCE_EXHAUSTED) to PulseSourceException.Other::class,
            status(Status.INTERNAL) to PulseSourceException.Other::class,
        )
        for ((err, expected) in cases) {
            server?.shutdownNow()
            serve(pulse = watchServer { throw err })
            val e = collectError { GrpcPulseSource(cluster, ::channel).open("t").toList() }
            assertEquals("${err.status.code}", expected, e::class)
        }
    }

    @Test
    fun watchClosesItsChannelWhenTheStreamEnds() = runBlocking {
        serve(pulse = watchServer { flow { emit(greenPulse) } })
        GrpcPulseSource(cluster, ::channel).open("t").toList()
        assertTrue(channels.single().isShutdown)
    }

    // ---- GetPushConfig ----

    @Test
    fun pushConfigMapsGrpcCodes() = runBlocking {
        val cfg = PulseOuterClass.PushConfig.newBuilder()
            .setRelayUrl("https://relay.example")
            .setClusterId("0123456789abcdef0123456789abcdef")
            .setSubscribeKey(ByteString.copyFrom(ByteArray(32) { 1 }))
            .setDetailKey(ByteString.copyFrom(ByteArray(32) { 2 }))
            .build()
        serve(pulse = pushServer { cfg })
        val ok = PushConfigFetcher(cluster, ::channel).fetch("tok-p")
        assertEquals(
            PushAvailability.Available(PushClusterConfig("https://relay.example", "0123456789abcdef0123456789abcdef", ByteArray(32) { 1 }, ByteArray(32) { 2 })),
            ok,
        )
        assertEquals(listOf("Bearer tok-p"), header(seenHeaders.last(), "authorization"))
        assertEquals(listOf(Protocol.LEVEL.toString()), header(seenHeaders.last(), "kp-protocol"))

        server?.shutdownNow()
        serve(pulse = pushServer { throw status(Status.FAILED_PRECONDITION, "push disabled") })
        assertEquals(PushAvailability.Disabled, PushConfigFetcher(cluster, ::channel).fetch("t"))

        server?.shutdownNow()
        serve(pulse = pushServer { throw status(Status.UNIMPLEMENTED) })
        assertEquals(PushAvailability.AgentTooOld, PushConfigFetcher(cluster, ::channel).fetch("t"))

        server?.shutdownNow()
        serve(pulse = pushServer { throw status(Status.FAILED_PRECONDITION, "app_too_old", minAppTrailer("2")) })
        val tooOld = collectError { PushConfigFetcher(cluster, ::channel).fetch("t") }
        assertEquals(2, (tooOld as PulseSourceException.AppTooOld).minAppLevel)

        server?.shutdownNow()
        serve(pulse = pushServer { throw status(Status.PERMISSION_DENIED) })
        assertTrue(collectError { PushConfigFetcher(cluster, ::channel).fetch("t") } is PulseSourceException.PermissionDenied)
    }

    // ---- EnrollDevice ----

    private val cluster = ClusterConfig(
        id = UUID.fromString("00000000-0000-0000-0000-000000000001"),
        name = "lab",
        addr = "agent.example:8443",
        enrollAddr = "agent.example:8444",
        issuer = URI("https://idp.example"),
        clientId = "kube-pulse",
        serverCaDer = ByteArray(0),
    )

    private fun softwareKey(): Pair<KeyPair, DeviceKeyMaterial> {
        val kp = KeyPairGenerator.getInstance("EC").apply { initialize(ECGenParameterSpec("secp256r1")) }.generateKeyPair()
        val signer = P256Signer { data -> Signature.getInstance("SHA256withECDSA").run { initSign(kp.private); update(data); sign() } }
        return kp to DeviceKeyMaterial(kp.public as ECPublicKey, signer)
    }

    private val enrollCa = HeldCertificate.Builder().certificateAuthority(0).commonName("enrollment ca").build()
    private val notAfter = Instant.parse("2027-01-09T00:00:00Z")

    private fun enrollServer(body: suspend (Enroll.EnrollDeviceRequest) -> Enroll.EnrollDeviceResponse) =
        object : EnrollServiceGrpcKt.EnrollServiceCoroutineImplBase() {
            override suspend fun enrollDevice(request: Enroll.EnrollDeviceRequest) = body(request)
        }

    private fun response(vararg certs: ByteArray, notAfter: Instant? = this.notAfter) = Enroll.EnrollDeviceResponse.newBuilder()
        .addAllCertificateChainDer(certs.map { ByteString.copyFrom(it) })
        .apply { if (notAfter != null) setNotAfter(Timestamp.newBuilder().setSeconds(notAfter.epochSecond)) }
        .build()

    private fun leafFor(kp: KeyPair) =
        HeldCertificate.Builder().keyPair(kp).signedBy(enrollCa).commonName("kube-pulse device").build()

    @Test
    fun enrollReturnsChainForOwnKey() = runBlocking {
        val (kp, key) = softwareKey()
        val leaf = leafFor(kp)
        var csr = ByteArray(0)
        serve(enroll = enrollServer { csr = it.csrDer.toByteArray(); response(leaf.certificate.encoded, enrollCa.certificate.encoded) })
        val chain = Enroller(channels = { channel() }).enroll(cluster, "tok-e", null, key)
        assertEquals(2, chain.chainDer.size)
        assertArrayEquals(leaf.certificate.encoded, chain.chainDer[0])
        assertArrayEquals(enrollCa.certificate.encoded, chain.chainDer[1])
        assertTrue(!chain.notAfter.isAfter(notAfter))
        assertTrue("CSR sent", csr.isNotEmpty())
        assertEquals(listOf("Bearer tok-e"), header(seenHeaders.single(), "authorization"))
        assertEquals(listOf(Protocol.LEVEL.toString()), header(seenHeaders.single(), "kp-protocol"))
    }

    /** Zitadel-Access-Tokens (RFC 9068) tragen kein `auth_time`; das ID-Token derselben Anmeldung belegt die Frische. */
    @Test
    fun enrollSendsIdTokenOfTheLogin() = runBlocking {
        val (kp, key) = softwareKey()
        val leaf = leafFor(kp)
        var sent = ""
        serve(enroll = enrollServer { sent = it.idToken; response(leaf.certificate.encoded, enrollCa.certificate.encoded) })
        Enroller(channels = { channel() }).enroll(cluster, "tok-e", "id-of-login-1", key)
        assertEquals("id-of-login-1", sent)
    }

    @Test
    fun enrollRejectsLeafWithOtherKey() = runBlocking {
        val (_, key) = softwareKey()
        val (otherKp, _) = softwareKey()
        serve(enroll = enrollServer { response(leafFor(otherKp).certificate.encoded, enrollCa.certificate.encoded) })
        val e = collectError { Enroller(channels = { channel() }).enroll(cluster, "t", null, key) }
        assertEquals(EnrollException.InvalidChain::class, e::class)
    }

    @Test
    fun enrollRejectsIncompleteResponses() = runBlocking {
        val (kp, key) = softwareKey()
        val leaf = leafFor(kp).certificate.encoded
        val otherCa = HeldCertificate.Builder().certificateAuthority(0).build().certificate.encoded
        val bad = listOf(
            response(leaf), // ohne Enrollment-CA
            response(leaf, enrollCa.certificate.encoded, notAfter = null), // ohne not_after
            response(leaf, otherCa), // Leaf nicht von der mitgeschickten CA signiert
            response(byteArrayOf(1, 2, 3), enrollCa.certificate.encoded), // kein Zertifikat
            response(leaf, enrollCa.certificate.encoded, enrollCa.certificate.encoded), // zu lang
        )
        for ((i, r) in bad.withIndex()) {
            server?.shutdownNow()
            serve(enroll = enrollServer { r })
            val e = collectError { Enroller(channels = { channel() }).enroll(cluster, "t", null, key) }
            assertEquals("case $i", EnrollException.InvalidChain::class, e::class)
        }
    }

    @Test
    fun enrollMapsGrpcCodes() = runBlocking {
        val (_, key) = softwareKey()
        val cases = listOf(
            status(Status.RESOURCE_EXHAUSTED) to EnrollException.RateLimited::class,
            status(Status.UNAUTHENTICATED) to EnrollException.LoginRequired::class,
            status(Status.PERMISSION_DENIED) to EnrollException.NotAuthorized::class,
            status(Status.INVALID_ARGUMENT) to EnrollException.Rejected::class,
            status(Status.UNAVAILABLE) to EnrollException.Unavailable::class,
            status(Status.INTERNAL) to EnrollException.Unavailable::class,
            status(Status.FAILED_PRECONDITION, "app_too_old", minAppTrailer("4")) to EnrollException.AppTooOld::class,
        )
        for ((err, expected) in cases) {
            server?.shutdownNow()
            serve(enroll = enrollServer { throw err })
            val e = collectError { Enroller(channels = { channel() }).enroll(cluster, "t", null, key) }
            assertEquals("${err.status.code}", expected, e::class)
            if (e is EnrollException.AppTooOld) assertEquals(4, e.minAppLevel)
        }
    }

    @Test
    fun enrollGivesUpAfterTimeout() = runBlocking {
        val (_, key) = softwareKey()
        serve(enroll = enrollServer { awaitCancellation() })
        val started = System.nanoTime()
        val e = collectError { Enroller(channels = { channel() }, timeout = 300.milliseconds).enroll(cluster, "t", null, key) }
        val tookMs = (System.nanoTime() - started) / 1_000_000
        assertEquals(EnrollException.Unavailable::class, e::class)
        assertEquals(Status.Code.DEADLINE_EXCEEDED, Status.fromThrowable(e.cause).code)
        assertTrue("took $tookMs ms", tookMs in 250..5_000)
    }

    // ---- Frist aus einem io.grpc.Context (Review Task 8, Important #1) ----

    private fun <T> withContextDeadline(block: suspend () -> T): T {
        val timer = Executors.newSingleThreadScheduledExecutor()
        val ctx = Context.current().withDeadlineAfter(60, TimeUnit.SECONDS, timer)
        try {
            return ctx.call { runBlocking { block() } }
        } finally {
            ctx.cancel(null)
            timer.shutdownNow()
        }
    }

    @Test
    fun enrollInsideContextWithDeadlineMapsErrors() {
        val (_, key) = softwareKey()
        serve(enroll = enrollServer { throw status(Status.UNAVAILABLE) })
        val e = withContextDeadline { collectError { Enroller(channels = { channel() }).enroll(cluster, "t", null, key) } }
        assertEquals(EnrollException.Unavailable::class, e::class)
    }

    @Test
    fun pushConfigInsideContextWithDeadlineMapsErrors() {
        serve(pulse = pushServer { throw status(Status.FAILED_PRECONDITION, "push disabled") })
        val r = withContextDeadline { PushConfigFetcher(cluster, ::channel).fetch("t") }
        assertEquals(PushAvailability.Disabled, r)
    }

    // ---- Fehler beim Öffnen des Kanals (Review Task 8, Minor #1) ----

    @Test
    fun enrollWrapsChannelOpenErrors() = runBlocking {
        val (_, key) = softwareKey()
        for (err in listOf(IllegalArgumentException("bad address"), java.security.cert.CertificateException("bad ca"))) {
            val e = collectError { Enroller(channels = { throw err }).enroll(cluster, "t", null, key) }
            assertEquals("$err", EnrollException.Unavailable::class, e::class)
            assertEquals(err, e.cause)
        }
    }

    @Test
    fun pushConfigWrapsChannelOpenErrors() = runBlocking {
        val err = IllegalArgumentException("bad address")
        val e = collectError { PushConfigFetcher(cluster, { throw err }).fetch("t") }
        assertEquals(PulseSourceException.Other::class, e::class)
        assertEquals(err, e.cause)
    }

    private suspend fun collectError(block: suspend () -> Unit): Throwable {
        try {
            block()
        } catch (e: Exception) {
            return e
        }
        fail("expected an error")
        throw AssertionError()
    }
}
