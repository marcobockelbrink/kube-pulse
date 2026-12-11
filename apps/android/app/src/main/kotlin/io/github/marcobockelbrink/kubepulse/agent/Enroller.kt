package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.ByteString
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.crypto.Csr
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.security.leafMatchesKey
import io.grpc.ManagedChannel
import io.grpc.Status
import kubepulse.v1.Enroll
import kubepulse.v1.EnrollServiceGrpcKt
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
) {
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

    private fun validate(r: Enroll.EnrollDeviceResponse, key: DeviceKeyMaterial): EnrolledChain {
        val der = r.certificateChainDerList.map { it.toByteArray() }
        if (der.size != 2 || !r.hasNotAfter()) throw EnrollException.InvalidChain()
        val notAfter = PulseMapper.instant(r.notAfter) ?: throw EnrollException.InvalidChain()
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
}
