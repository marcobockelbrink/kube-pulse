package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.ByteString
import com.google.protobuf.Timestamp
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.crypto.Csr
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.security.leafMatchesKey
import io.grpc.ManagedChannel
import io.grpc.Status
import kubepulse.v1.Enroll
import kubepulse.v1.EnrollServiceGrpcKt
import kubepulse.v1.PulseOuterClass
import kubepulse.v1.PulseServiceGrpcKt
import java.io.ByteArrayInputStream
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.time.Instant
import java.util.concurrent.TimeUnit
import kotlin.coroutines.cancellation.CancellationException
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds

/** Gerätekette `[leaf, enrollment CA]` (DER) und ihr Ablauf. Nicht geheim. */
class EnrolledChain(chainDer: List<ByteArray>, val notAfter: Instant) {
    val chainDer: List<ByteArray> = chainDer.map { it.copyOf() }
}

/** Ergebnis von `EnrollDevice`, für die Oberfläche. Enthält nie Token, CSR oder Zertifikate. */
sealed class EnrollException(message: String, cause: Throwable? = null) : Exception(message, cause) {
    /** `RESOURCE_EXHAUSTED`: zu viele Versuche. */
    class RateLimited : EnrollException("enroll: rate limited")

    /** `UNAUTHENTICATED`: Login zu alt oder Token ungültig, neu anmelden. */
    class LoginRequired : EnrollException("enroll: login required")

    /** `PERMISSION_DENIED`: Token nicht gebunden, acr oder RBAC. */
    class NotAuthorized : EnrollException("enroll: not authorized")

    /** `INVALID_ARGUMENT`: der Agent lehnt die CSR ab. */
    class Rejected : EnrollException("enroll: request rejected")

    /** `FAILED_PRECONDITION` `app_too_old`. */
    class AppTooOld(val minAppLevel: Int) : EnrollException("enroll: app too old")

    /** Antwort passt nicht: Kette nicht `[leaf, CA]`, Leaf mit anderem Schlüssel oder ohne Ablauf. */
    class InvalidChain : EnrollException("enroll: invalid certificate chain")

    /** Netz, Frist, `UNAVAILABLE` und alles andere. */
    class Unavailable(cause: Throwable? = null) : EnrollException("enroll: unavailable", cause)
}

/**
 * Ablehnungen rund um die Einladung (Einlösen, Verlängern, Probeaufruf eines eingeladenen Geräts), getypt nach
 * dem, was die App daraus macht (wie iOS `InviteError`). Enthält nie Code, Schlüssel oder Geräte-Kennung.
 */
sealed class InviteException(message: String, cause: Throwable? = null) : Exception(message, cause) {
    /** `PERMISSION_DENIED` `invite_invalid`: unbekannt, abgelaufen, schon benutzt oder falscher Code (nicht unterscheidbar). */
    class Invalid : InviteException("invite: invalid")

    /** `PERMISSION_DENIED` `access_denied`: Einladung bzw. Gerät in Ordnung, aber keine Berechtigung; nicht endgültig. */
    class AccessDenied : InviteException("invite: access denied")

    /** `PERMISSION_DENIED` `revoked`: Eintrag des Geräts gelöscht/geändert oder Zertifikat gesperrt; endgültig. */
    class Revoked : InviteException("invite: revoked")

    /** `UNAVAILABLE`, `ABORTED`, Zeitlimit: gerade nicht prüfbar; nach dem Einlösen evtl. schon verbraucht. */
    class Unavailable(cause: Throwable? = null) : InviteException("invite: unavailable", cause)

    /** `RESOURCE_EXHAUSTED`: zu viele Versuche bzw. vor weniger als 10 Minuten verlängert. */
    class RateLimited : InviteException("invite: rate limited")

    /** `UNIMPLEMENTED`: Agent zu alt oder Einladungen ausgeschaltet. */
    class NotSupported : InviteException("invite: not supported")

    /** `FAILED_PRECONDITION` (nicht `app_too_old`): Verlängern zu früh oder kein eingeladenes Gerät. */
    class TooEarly : InviteException("invite: too early")

    /** Andere Ablehnung (anderes `PERMISSION_DENIED`, `UNAUTHENTICATED`, `INVALID_ARGUMENT`). */
    class Rejected : InviteException("invite: rejected")

    /** `FAILED_PRECONDITION` `app_too_old`. */
    class AppTooOld(val minAppLevel: Int) : InviteException("invite: app too old")

    /** Antwort passt nicht (Kette, Schlüssel, Ablauf, Person oder Geräte-Kennung). */
    class InvalidResponse : InviteException("invite: invalid response")

    /** Kanal ließ sich nicht öffnen (Adresse, CA): nichts wurde gesendet. */
    class NotSent(cause: Throwable? = null) : InviteException("invite: not sent", cause)

    /** Jeder andere Fehler (z. B. `INTERNAL`). */
    class Other(cause: Throwable? = null) : InviteException("invite: failed", cause)
}

/** Antwort auf `RedeemInvitation`. Maßgeblich ist [person] aus der Antwort, nicht die aus dem Link. */
class InviteRedemption(val chain: EnrolledChain, val person: String, val deviceId: String) {
    override fun toString(): String = "InviteRedemption(person=$person, notAfter=${chain.notAfter})"
}

/** Gegenstelle eingeladener Geräte (in der App [Enroller], in Tests ersetzbar). */
interface InvitationApi {
    /**
     * Einlösen am Anmelde-Port (TLS mit der Server-CA, ohne Client-Zertifikat, ohne `authorization`). [onSent]
     * läuft unmittelbar bevor `RedeemInvitation` gesendet wird (danach kann die Einladung verbraucht sein).
     */
    suspend fun redeem(config: ClusterConfig, invitationId: String, code: ByteArray, key: DeviceKeyMaterial, onSent: () -> Unit): InviteRedemption

    /** `RenewDevice` mit dem **aktuellen** Gerätezertifikat [current] (mTLS, ohne Token), CSR mit dem neuen Schlüssel [newKey]. */
    suspend fun renew(config: ClusterConfig, current: ClientIdentity, newKey: DeviceKeyMaterial): EnrolledChain

    /** Kurzer Aufruf mit [identity] (`ListEvents` ab jetzt): macht ein ausstehendes Zertifikat zum gültigen. */
    suspend fun probe(config: ClusterConfig, identity: ClientIdentity)
}

/**
 * Geräteanmeldung `kubepulse.v1.EnrollService/EnrollDevice` auf `enroll` (Protokoll-Notizen §3): CSR mit dem
 * Geräteschlüssel, nur TLS-Serverprüfung, einmal `authorization: Bearer` (Access-Token des gerade erfolgten
 * interaktiven Logins), das ID-Token derselben Anmeldung im Feld `id_token` (Frischebeleg, wenn das Access-Token
 * kein `auth_time` trägt, RFC 9068 wie bei Zitadel) und `kp-protocol`, Frist [timeout], `waitForReady` aus. Die
 * Frist läuft auf der Systemuhr von gRPC und pausiert im Tiefschlaf; für diesen Aufruf im Vordergrund ist das
 * hingenommen. Die Antwort muss genau `[leaf, enrollment CA]` sein, der Leaf den Geräteschlüssel tragen und von der
 * CA signiert sein. Fehler kommen als [EnrollException], auch beim Öffnen des Kanals (Adresse, CA); nur ein
 * kaputter Geräteschlüssel (CSR-Selbstprüfung) als `KeyMaterialException`.
 */
class Enroller(
    private val channels: (ClusterConfig) -> ManagedChannel = { AgentChannel.open(it.enrollAddr, it.serverCaDer, null) },
    private val timeout: Duration = 30.seconds,
    /** Kanal zum Puls-Port mit der Geräte-Identität (mTLS) für [renew] und [probe]. */
    private val deviceChannels: (ClusterConfig, ClientIdentity) -> ManagedChannel = { c, id -> AgentChannel.open(c.addr, c.serverCaDer, id) },
    private val probeTimeout: Duration = 15.seconds,
    private val now: () -> Instant = Instant::now,
) : InvitationApi {
    suspend fun enroll(
        cfg: ClusterConfig,
        accessToken: String,
        idToken: String?,
        key: DeviceKeyMaterial,
    ): EnrolledChain {
        val request = Enroll.EnrollDeviceRequest.newBuilder().setCsrDer(ByteString.copyFrom(Csr.build(key)))
            .apply { if (idToken != null) setIdToken(idToken) }
            .build()
        val headers = AgentCalls.headers(accessToken)
        var channel: ManagedChannel? = null
        val response = try {
            channel = channels(cfg)
            EnrollServiceGrpcKt.EnrollServiceCoroutineStub(channel)
                .withDeadlineAfter(timeout.inWholeNanoseconds, TimeUnit.NANOSECONDS)
                .enrollDevice(request, headers)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            throw map(e)
        } finally {
            channel?.shutdownNow()
        }
        return validate(response, key)
    }

    /**
     * `RedeemInvitation` auf `enroll`: CSR mit [key], Einladungs-ID und Code, nur `kp-protocol` (kein
     * `authorization`), kein Client-Zertifikat. Die Antwort muss `[leaf, enrollment CA]` mit dem Schlüssel
     * [key] sein, mit Ablauf, gültiger Person und Geräte-Kennung (32 Hex-Zeichen). Fehler als [InviteException].
     */
    override suspend fun redeem(
        config: ClusterConfig,
        invitationId: String,
        code: ByteArray,
        key: DeviceKeyMaterial,
        onSent: () -> Unit,
    ): InviteRedemption {
        val request = Enroll.RedeemInvitationRequest.newBuilder()
            .setCsrDer(ByteString.copyFrom(Csr.build(key)))
            .setInvitationId(invitationId)
            .setCode(ByteString.copyFrom(code))
            .build()
        val channel = try {
            channels(config)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            throw InviteException.NotSent(e)
        }
        val response = try {
            onSent()
            EnrollServiceGrpcKt.EnrollServiceCoroutineStub(channel)
                .withDeadlineAfter(timeout.inWholeNanoseconds, TimeUnit.NANOSECONDS)
                .redeemInvitation(request, AgentCalls.headers(null))
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            throw mapRedeem(e)
        } finally {
            channel.shutdownNow()
        }
        if (!validPerson(response.person) || !validDeviceId(response.deviceId)) throw InviteException.InvalidResponse()
        val chain = inviteChain(response.certificateChainDerList.map { it.toByteArray() }, response.hasNotAfter(), response.notAfter, key)
        return InviteRedemption(chain, response.person, response.deviceId)
    }

    /** `RenewDevice` auf `addr` mit dem aktuellen Gerätezertifikat (mTLS), CSR mit dem neuen Schlüssel, ohne Token. */
    override suspend fun renew(config: ClusterConfig, current: ClientIdentity, newKey: DeviceKeyMaterial): EnrolledChain {
        val request = PulseOuterClass.RenewDeviceRequest.newBuilder().setCsrDer(ByteString.copyFrom(Csr.build(newKey))).build()
        val response = deviceCall(config, current, timeout) { stub ->
            stub.renewDevice(request, AgentCalls.headers(null))
        }
        return inviteChain(response.certificateChainDerList.map { it.toByteArray() }, response.hasNotAfter(), response.notAfter, newKey)
    }

    /** `ListEvents` ab jetzt mit [identity] (mTLS, ohne Token); Fehler als [InviteException]. */
    override suspend fun probe(config: ClusterConfig, identity: ClientIdentity) {
        val t = now()
        val request = PulseOuterClass.ListEventsRequest.newBuilder()
            .setSince(Timestamp.newBuilder().setSeconds(t.epochSecond).setNanos(t.nano))
            .build()
        deviceCall(config, identity, probeTimeout) { stub -> stub.listEvents(request, AgentCalls.headers(null)) }
    }

    private suspend fun <T> deviceCall(
        config: ClusterConfig,
        identity: ClientIdentity,
        deadline: Duration,
        call: suspend (PulseServiceGrpcKt.PulseServiceCoroutineStub) -> T,
    ): T {
        var channel: ManagedChannel? = null
        try {
            channel = deviceChannels(config, identity)
            return call(
                PulseServiceGrpcKt.PulseServiceCoroutineStub(channel).withDeadlineAfter(deadline.inWholeNanoseconds, TimeUnit.NANOSECONDS),
            )
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            throw mapDevice(e)
        } finally {
            channel?.shutdownNow()
        }
    }

    /** `[leaf, enrollment CA]`, Leaf mit [key] und von der CA signiert, mit Ablauf; sonst [InviteException.InvalidResponse]. */
    private fun inviteChain(der: List<ByteArray>, hasNotAfter: Boolean, notAfter: Timestamp, key: DeviceKeyMaterial): EnrolledChain = try {
        checkedChain(der, hasNotAfter, notAfter, key)
    } catch (_: EnrollException.InvalidChain) {
        throw InviteException.InvalidResponse()
    }

    private fun map(e: Exception): EnrollException {
        AgentCalls.appTooOld(e)?.let { return EnrollException.AppTooOld(it) }
        return when (Status.fromThrowable(e).code) {
            Status.Code.RESOURCE_EXHAUSTED -> EnrollException.RateLimited()
            Status.Code.UNAUTHENTICATED -> EnrollException.LoginRequired()
            Status.Code.PERMISSION_DENIED -> EnrollException.NotAuthorized()
            Status.Code.INVALID_ARGUMENT -> EnrollException.Rejected()
            else -> EnrollException.Unavailable(e)
        }
    }

    private fun validate(r: Enroll.EnrollDeviceResponse, key: DeviceKeyMaterial): EnrolledChain =
        checkedChain(r.certificateChainDerList.map { it.toByteArray() }, r.hasNotAfter(), r.notAfter, key)

    private fun checkedChain(der: List<ByteArray>, hasNotAfter: Boolean, notAfterTs: Timestamp, key: DeviceKeyMaterial): EnrolledChain {
        if (der.size != 2 || !hasNotAfter) throw EnrollException.InvalidChain()
        val notAfter = PulseMapper.instant(notAfterTs) ?: throw EnrollException.InvalidChain()
        val (leaf, ca) = try {
            val cf = CertificateFactory.getInstance("X.509")
            der.map { cf.generateCertificate(ByteArrayInputStream(it)) as X509Certificate }
        } catch (_: Exception) {
            throw EnrollException.InvalidChain()
        }
        if (!leafMatchesKey(der[0], key.publicKey)) throw EnrollException.InvalidChain()
        try {
            leaf.verify(ca.publicKey)
        } catch (_: Exception) {
            throw EnrollException.InvalidChain()
        }
        val leafEnd = leaf.notAfter.toInstant()
        return EnrolledChain(der, if (leafEnd.isBefore(notAfter)) leafEnd else notAfter)
    }

    internal companion object {
        /** Einlösen (wie iOS `InviteError.redeem`); Meldungen genau verglichen. */
        fun mapRedeem(e: Throwable): InviteException {
            if (e is InviteException) return e
            AgentCalls.appTooOld(e)?.let { return InviteException.AppTooOld(it) }
            val status = Status.fromThrowable(e)
            return when (status.code) {
                Status.Code.PERMISSION_DENIED -> when (status.description) {
                    "invite_invalid" -> InviteException.Invalid()
                    "access_denied" -> InviteException.AccessDenied()
                    else -> InviteException.Rejected()
                }
                Status.Code.UNAVAILABLE, Status.Code.DEADLINE_EXCEEDED, Status.Code.ABORTED -> InviteException.Unavailable(e)
                Status.Code.RESOURCE_EXHAUSTED -> InviteException.RateLimited()
                Status.Code.UNIMPLEMENTED -> InviteException.NotSupported()
                else -> InviteException.Other(e)
            }
        }

        /** Aufrufe eines eingeladenen Geräts am Puls-Port (wie iOS `InviteError.device`). */
        fun mapDevice(e: Throwable): InviteException {
            if (e is InviteException) return e
            AgentCalls.appTooOld(e)?.let { return InviteException.AppTooOld(it) }
            val status = Status.fromThrowable(e)
            return when (status.code) {
                Status.Code.PERMISSION_DENIED -> when (status.description) {
                    "revoked" -> InviteException.Revoked()
                    "access_denied" -> InviteException.AccessDenied()
                    else -> InviteException.Rejected()
                }
                Status.Code.FAILED_PRECONDITION -> InviteException.TooEarly()
                Status.Code.UNAVAILABLE, Status.Code.DEADLINE_EXCEEDED, Status.Code.ABORTED -> InviteException.Unavailable(e)
                Status.Code.RESOURCE_EXHAUSTED -> InviteException.RateLimited()
                Status.Code.UNIMPLEMENTED -> InviteException.NotSupported()
                Status.Code.UNAUTHENTICATED, Status.Code.INVALID_ARGUMENT -> InviteException.Rejected()
                else -> InviteException.Other(e)
            }
        }

        /** Person wie im Link (`^[a-z0-9]([a-z0-9-]{0,38}[a-z0-9])?$`). */
        fun validPerson(s: String): Boolean =
            s.isNotEmpty() && s.length <= 40 && s.first() != '-' && s.last() != '-' &&
                s.all { it in 'a'..'z' || it in '0'..'9' || it == '-' }

        /** 32 Hex-Zeichen in Kleinbuchstaben. */
        fun validDeviceId(s: String): Boolean = s.length == 32 && s.all { it in '0'..'9' || it in 'a'..'f' }
    }
}
