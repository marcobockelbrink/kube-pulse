package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.ByteString
import com.google.protobuf.Timestamp
import io.github.marcobockelbrink.kubepulse.core.Access
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.Protocol
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.crypto.P256Signer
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
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.Signature
import java.security.interfaces.ECPublicKey
import java.security.spec.ECGenParameterSpec
import java.time.Instant
import java.util.Collections
import java.util.UUID

/** Einladung über gRPC gegen einen In-Prozess-Agenten: nie `authorization`, Fehlerzuordnung, Antwortprüfung. */
class InviteGrpcTest {
    private val name = InProcessServerBuilder.generateName()
    private val seenHeaders: MutableList<Metadata> = Collections.synchronizedList(mutableListOf())
    private var server: Server? = null
    private val channels = mutableListOf<ManagedChannel>()

    /** Identitäten, mit denen ein Puls-Kanal geöffnet wurde (mTLS-Client-Zertifikat). */
    private val deviceIdentities = mutableListOf<ClientIdentity>()

    @After
    fun tearDown() {
        channels.forEach { it.shutdownNow() }
        server?.shutdownNow()
    }

    private fun channel(): ManagedChannel = InProcessChannelBuilder.forName(name).directExecutor().build().also { channels += it }

    private fun enroller(timeoutMs: Long = 5_000) = Enroller(
        channels = { channel() },
        deviceChannels = { _, id -> deviceIdentities += id; channel() },
        timeout = kotlin.time.Duration.parse("${timeoutMs}ms"),
    )

    private val recordHeaders = object : ServerInterceptor {
        override fun <Q, R> interceptCall(call: ServerCall<Q, R>, headers: Metadata, next: ServerCallHandler<Q, R>): ServerCall.Listener<Q> {
            seenHeaders += headers
            return next.startCall(call, headers)
        }
    }

    private fun serve(pulse: PulseServiceGrpcKt.PulseServiceCoroutineImplBase? = null, enroll: EnrollServiceGrpcKt.EnrollServiceCoroutineImplBase? = null) {
        server?.shutdownNow()
        val b = InProcessServerBuilder.forName(name).directExecutor()
        pulse?.let { b.addService(ServerInterceptors.intercept(it, recordHeaders)) }
        enroll?.let { b.addService(ServerInterceptors.intercept(it, recordHeaders)) }
        server = b.build().start()
    }

    private val authKey = Metadata.Key.of("authorization", Metadata.ASCII_STRING_MARSHALLER)
    private val protocolKey = Metadata.Key.of("kp-protocol", Metadata.ASCII_STRING_MARSHALLER)

    /** Kein Schlüssel `authorization` (auch kein leerer), aber `kp-protocol`. */
    private fun assertNoAuthorization(md: Metadata, what: String) {
        assertFalse("$what: authorization gesendet", md.containsKey(authKey))
        assertEquals(what, listOf(Protocol.LEVEL.toString()), md.getAll(protocolKey)?.toList())
    }

    private fun status(code: Status, description: String? = null) =
        StatusException(if (description != null) code.withDescription(description) else code)

    private val config = ClusterConfig(
        UUID.fromString("00000000-0000-0000-0000-0000000000aa"), "Prod", "kp.example.com:9090", "kp.example.com:9443",
        Access.Invite("anna", ""), ByteArray(0),
    )

    private fun softwareKey(): Pair<KeyPair, DeviceKeyMaterial> {
        val kp = KeyPairGenerator.getInstance("EC").apply { initialize(ECGenParameterSpec("secp256r1")) }.generateKeyPair()
        val signer = P256Signer { data -> Signature.getInstance("SHA256withECDSA").run { initSign(kp.private); update(data); sign() } }
        return kp to DeviceKeyMaterial(kp.public as ECPublicKey, signer)
    }

    private val enrollCa = HeldCertificate.Builder().certificateAuthority(0).commonName("enrollment ca").build()
    private val notAfter = Instant.parse("2027-01-09T00:00:00Z")
    private fun leafFor(kp: KeyPair) = HeldCertificate.Builder().keyPair(kp).signedBy(enrollCa).build().certificate.encoded
    private val deviceId = "0123456789abcdef0123456789abcdef"

    private fun redeemResponse(leaf: ByteArray, person: String = "anna", device: String = deviceId) =
        Enroll.RedeemInvitationResponse.newBuilder()
            .addCertificateChainDer(ByteString.copyFrom(leaf))
            .addCertificateChainDer(ByteString.copyFrom(enrollCa.certificate.encoded))
            .setNotAfter(Timestamp.newBuilder().setSeconds(notAfter.epochSecond))
            .setPerson(person)
            .setDeviceId(device)
            .build()

    private fun redeemServer(body: suspend (Enroll.RedeemInvitationRequest) -> Enroll.RedeemInvitationResponse) =
        object : EnrollServiceGrpcKt.EnrollServiceCoroutineImplBase() {
            override suspend fun redeemInvitation(request: Enroll.RedeemInvitationRequest) = body(request)
        }

    private fun identity(): ClientIdentity {
        val (kp, _) = softwareKey()
        return ClientIdentity(listOf(leafFor(kp), enrollCa.certificate.encoded), kp.private)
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

    // ---- RedeemInvitation ----

    @Test
    fun redeemSendsNoToken() = runBlocking {
        val (kp, key) = softwareKey()
        var request: Enroll.RedeemInvitationRequest? = null
        serve(enroll = redeemServer { request = it; redeemResponse(leafFor(kp), person = "anna-k") })
        var sent = 0
        val r = enroller().redeem(config, "inv-7k2m9x", ByteArray(32) { 0x11 }, key) { sent++ }

        assertNoAuthorization(seenHeaders.single(), "RedeemInvitation")
        assertEquals(1, sent)
        assertEquals("inv-7k2m9x", request!!.invitationId)
        assertArrayEquals(ByteArray(32) { 0x11 }, request!!.code.toByteArray())
        assertTrue("CSR gesendet", request!!.csrDer.size() > 0)
        assertEquals("Person aus der Antwort", "anna-k", r.person)
        assertEquals(deviceId, r.deviceId)
        assertArrayEquals(enrollCa.certificate.encoded, r.chain.chainDer[1])
        assertTrue("kein Client-Zertifikat am Anmelde-Port", deviceIdentities.isEmpty())
    }

    @Test
    fun redeemMapsErrors() = runBlocking {
        val (_, key) = softwareKey()
        val cases = listOf(
            status(Status.PERMISSION_DENIED, "invite_invalid") to InviteException.Invalid::class,
            status(Status.PERMISSION_DENIED, "access_denied") to InviteException.AccessDenied::class,
            status(Status.PERMISSION_DENIED, "Invite_Invalid") to InviteException.Rejected::class,
            status(Status.PERMISSION_DENIED) to InviteException.Rejected::class,
            status(Status.UNAVAILABLE) to InviteException.Unavailable::class,
            status(Status.ABORTED) to InviteException.Unavailable::class,
            status(Status.DEADLINE_EXCEEDED) to InviteException.Unavailable::class,
            status(Status.RESOURCE_EXHAUSTED) to InviteException.RateLimited::class,
            status(Status.UNIMPLEMENTED) to InviteException.NotSupported::class,
            status(Status.INTERNAL, "boom") to InviteException.Other::class,
            status(Status.FAILED_PRECONDITION, "app_too_old") to InviteException.AppTooOld::class,
        )
        for ((err, expected) in cases) {
            serve(enroll = redeemServer { throw err })
            val e = collectError { enroller().redeem(config, "inv-1", ByteArray(32), key) {} }
            assertEquals("${err.status}", expected, e::class)
        }
    }

    @Test
    fun redeemRejectsInvalidResponses() = runBlocking {
        val (kp, key) = softwareKey()
        val (other, _) = softwareKey()
        val bad = listOf(
            redeemResponse(leafFor(other)), // anderer Schlüssel
            redeemResponse(leafFor(kp), person = ""),
            redeemResponse(leafFor(kp), person = "Anna"),
            redeemResponse(leafFor(kp), device = "0123"),
            redeemResponse(leafFor(kp), device = deviceId.uppercase()),
            redeemResponse(leafFor(kp)).toBuilder().clearNotAfter().build(),
            redeemResponse(leafFor(kp)).toBuilder().clearCertificateChainDer().addCertificateChainDer(ByteString.copyFrom(leafFor(kp))).build(),
        )
        for ((i, r) in bad.withIndex()) {
            serve(enroll = redeemServer { r })
            val e = collectError { enroller().redeem(config, "inv-1", ByteArray(32), key) {} }
            assertEquals("case $i", InviteException.InvalidResponse::class, e::class)
        }
    }

    /** Kanal lässt sich nicht öffnen (Adresse, CA): nichts gesendet. */
    @Test
    fun redeemChannelErrorIsNotSent() = runBlocking {
        val (_, key) = softwareKey()
        var sent = false
        val e = collectError { Enroller(channels = { throw IllegalArgumentException("bad address") }).redeem(config, "inv-1", ByteArray(32), key) { sent = true } }
        assertEquals(InviteException.NotSent::class, e::class)
        assertFalse(sent)
    }

    // ---- Aufrufe eines eingeladenen Geräts ----

    private val greenPulse = PulseOuterClass.Pulse.newBuilder().setStatus(PulseOuterClass.Status.STATUS_GREEN).setIntervalSeconds(15).build()

    private inner class DeviceAgent(val renew: suspend (PulseOuterClass.RenewDeviceRequest) -> PulseOuterClass.RenewDeviceResponse = { throw status(Status.UNAVAILABLE) }) :
        PulseServiceGrpcKt.PulseServiceCoroutineImplBase() {
        override fun watchPulse(request: PulseOuterClass.WatchPulseRequest): Flow<PulseOuterClass.Pulse> = flow { emit(greenPulse) }
        override suspend fun getPushConfig(request: PulseOuterClass.GetPushConfigRequest): PulseOuterClass.PushConfig =
            PulseOuterClass.PushConfig.newBuilder().setRelayUrl("https://relay.example").setClusterId("0123456789abcdef0123456789abcdef")
                .setSubscribeKey(ByteString.copyFrom(ByteArray(32))).setDetailKey(ByteString.copyFrom(ByteArray(32))).build()
        override suspend fun renewDevice(request: PulseOuterClass.RenewDeviceRequest) = renew(request)
        override suspend fun listEvents(request: PulseOuterClass.ListEventsRequest): PulseOuterClass.ListEventsResponse =
            PulseOuterClass.ListEventsResponse.getDefaultInstance()
    }

    /** Jede Puls-Methode eines eingeladenen Geräts: der Schlüssel `authorization` fehlt ganz, auch wenn ein Token übergeben wird. */
    @Test
    fun inviteCallsCarryNoAuthorization() = runBlocking {
        val (newKp, newKey) = softwareKey()
        serve(pulse = DeviceAgent(renew = {
            PulseOuterClass.RenewDeviceResponse.newBuilder()
                .addCertificateChainDer(ByteString.copyFrom(leafFor(newKp)))
                .addCertificateChainDer(ByteString.copyFrom(enrollCa.certificate.encoded))
                .setNotAfter(Timestamp.newBuilder().setSeconds(notAfter.epochSecond)).build()
        }))
        val current = identity()

        GrpcPulseSource(config, ::channel).open("must-not-be-sent").toList()
        assertNoAuthorization(seenHeaders.last(), "WatchPulse")
        PushConfigFetcher(config, ::channel).fetch("must-not-be-sent")
        assertNoAuthorization(seenHeaders.last(), "GetPushConfig")
        enroller().renew(config, current, newKey)
        assertNoAuthorization(seenHeaders.last(), "RenewDevice")
        enroller().probe(config, current)
        assertNoAuthorization(seenHeaders.last(), "ListEvents (Probe)")
        assertEquals(4, seenHeaders.size)

        // OIDC bleibt unverändert: genau ein Bearer-Token.
        GrpcPulseSource(config.copy(access = Access.Oidc(java.net.URI("https://idp.example"), "kube-pulse")), ::channel).open("tok-1").toList()
        assertEquals(listOf("Bearer tok-1"), seenHeaders.last().getAll(authKey)?.toList())
    }

    /** `RenewDevice` geht über den Puls-Port mit dem **aktuellen** Gerätezertifikat (mTLS), ohne Token; die neue Kette trägt den neuen Schlüssel. */
    @Test
    fun renewUsesCurrentCertificate() = runBlocking {
        val (newKp, newKey) = softwareKey()
        var csr = ByteArray(0)
        serve(pulse = DeviceAgent(renew = {
            csr = it.csrDer.toByteArray()
            PulseOuterClass.RenewDeviceResponse.newBuilder()
                .addCertificateChainDer(ByteString.copyFrom(leafFor(newKp)))
                .addCertificateChainDer(ByteString.copyFrom(enrollCa.certificate.encoded))
                .setNotAfter(Timestamp.newBuilder().setSeconds(notAfter.epochSecond)).build()
        }))
        val current = identity()
        val chain = enroller().renew(config, current, newKey)

        assertEquals("ein Kanal mit dem aktuellen Zertifikat", 1, deviceIdentities.size)
        assertArrayEquals(current.chainDer[0], deviceIdentities.single().chainDer[0])
        assertTrue(current.privateKey === deviceIdentities.single().privateKey)
        assertNoAuthorization(seenHeaders.single(), "RenewDevice")
        assertTrue("CSR gesendet", csr.isNotEmpty())
        assertArrayEquals("neue Kette: Enrollment-CA", enrollCa.certificate.encoded, chain.chainDer[1])
        assertTrue(io.github.marcobockelbrink.kubepulse.security.leafMatchesKey(chain.chainDer[0], newKey.publicKey))

        // Eine Kette für einen anderen Schlüssel wird abgelehnt.
        val (other, _) = softwareKey()
        serve(pulse = DeviceAgent(renew = {
            PulseOuterClass.RenewDeviceResponse.newBuilder()
                .addCertificateChainDer(ByteString.copyFrom(leafFor(other)))
                .addCertificateChainDer(ByteString.copyFrom(enrollCa.certificate.encoded))
                .setNotAfter(Timestamp.newBuilder().setSeconds(notAfter.epochSecond)).build()
        }))
        assertEquals(InviteException.InvalidResponse::class, collectError { enroller().renew(config, current, newKey) }::class)
    }

    @Test
    fun renewMapsErrors() = runBlocking {
        val (_, newKey) = softwareKey()
        val cases = listOf(
            status(Status.PERMISSION_DENIED, "revoked") to InviteException.Revoked::class,
            status(Status.PERMISSION_DENIED, "access_denied") to InviteException.AccessDenied::class,
            status(Status.PERMISSION_DENIED, "something") to InviteException.Rejected::class,
            status(Status.FAILED_PRECONDITION, "too early") to InviteException.TooEarly::class,
            status(Status.FAILED_PRECONDITION, "app_too_old") to InviteException.AppTooOld::class,
            status(Status.RESOURCE_EXHAUSTED) to InviteException.RateLimited::class,
            status(Status.ABORTED) to InviteException.Unavailable::class,
            status(Status.UNAVAILABLE) to InviteException.Unavailable::class,
            status(Status.UNIMPLEMENTED) to InviteException.NotSupported::class,
            status(Status.UNAUTHENTICATED) to InviteException.Rejected::class,
            status(Status.INVALID_ARGUMENT) to InviteException.Rejected::class,
        )
        for ((err, expected) in cases) {
            serve(pulse = DeviceAgent(renew = { throw err }))
            val e = collectError { enroller().renew(config, identity(), newKey) }
            assertEquals("${err.status}", expected, e::class)
        }
    }

    /** Der Puls meldet die Ablehnung mit der Meldung des Agenten (für `revoked` gegenüber `access_denied`). */
    @Test
    fun watchPermissionDeniedCarriesReason() = runBlocking {
        for (reason in listOf("revoked", "access_denied")) {
            serve(pulse = object : PulseServiceGrpcKt.PulseServiceCoroutineImplBase() {
                override fun watchPulse(request: PulseOuterClass.WatchPulseRequest): Flow<PulseOuterClass.Pulse> =
                    flow { throw status(Status.PERMISSION_DENIED, reason) }
            })
            val e = collectError { GrpcPulseSource(config, ::channel).open("").toList() }
            assertEquals(reason, (e as PulseSourceException.PermissionDenied).reason)
        }
    }

    // ---- Verdrahtung wie in der App (Fix-Runde 1) ----

    private val openInProcess = { _: String, _: ByteArray, _: ClientIdentity? -> channel() }

    private fun okRenew(kp: KeyPair) = DeviceAgent(renew = {
        PulseOuterClass.RenewDeviceResponse.newBuilder()
            .addCertificateChainDer(ByteString.copyFrom(leafFor(kp)))
            .addCertificateChainDer(ByteString.copyFrom(enrollCa.certificate.encoded))
            .setNotAfter(Timestamp.newBuilder().setSeconds(notAfter.epochSecond)).build()
    })

    /** Die Verdrahtung der App entscheidet nach der Konfiguration: eingeladen nie `authorization`, OIDC unverändert. */
    @Test
    fun productionWiringSendsNoAuthorizationForInvites() = runBlocking {
        val (newKp, newKey) = softwareKey()
        serve(pulse = okRenew(newKp))
        val id = identity()

        AgentWiring.pulseSource(config, id, openInProcess).open("tok-must-not-be-sent").toList()
        assertNoAuthorization(seenHeaders.last(), "WatchPulse")
        AgentWiring.pushConfigs(openInProcess).fetch(config, id, "tok-must-not-be-sent")
        assertNoAuthorization(seenHeaders.last(), "GetPushConfig")
        Enroller(deviceChannels = { _, _ -> channel() }).probe(config, id)
        assertNoAuthorization(seenHeaders.last(), "ListEvents")
        Enroller(deviceChannels = { _, _ -> channel() }).renew(config, id, newKey)
        assertNoAuthorization(seenHeaders.last(), "RenewDevice")

        val oidc = config.copy(access = Access.Oidc(java.net.URI("https://idp.example"), "kube-pulse"))
        AgentWiring.pulseSource(oidc, id, openInProcess).open("tok-1").toList()
        assertEquals(listOf("Bearer tok-1"), seenHeaders.last().getAll(authKey)?.toList())
        AgentWiring.pushConfigs(openInProcess).fetch(oidc, id, "tok-2")
        assertEquals(listOf("Bearer tok-2"), seenHeaders.last().getAll(authKey)?.toList())
    }

    /** Ein leeres oder nur aus Leerzeichen bestehendes Token ergibt nie einen `authorization`-Schlüssel. */
    @Test
    fun blankTokenSendsNoAuthorization() = runBlocking {
        serve(pulse = DeviceAgent())
        val oidc = config.copy(access = Access.Oidc(java.net.URI("https://idp.example"), "kube-pulse"))
        for (t in listOf("", "  ")) {
            AgentWiring.pulseSource(oidc, identity(), openInProcess).open(t).toList()
            assertNoAuthorization(seenHeaders.last(), "WatchPulse '$t'")
            AgentWiring.pushConfigs(openInProcess).fetch(oidc, identity(), t)
            assertNoAuthorization(seenHeaders.last(), "GetPushConfig '$t'")
        }
    }
}
