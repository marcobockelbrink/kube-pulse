package io.github.marcobockelbrink.kubepulse.agent

import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.grpc.ManagedChannel
import io.grpc.Status
import kubepulse.v1.PulseOuterClass
import kubepulse.v1.PulseServiceGrpcKt
import java.util.concurrent.TimeUnit
import kotlin.coroutines.cancellation.CancellationException
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds

/** Kann dieser Cluster Push? */
sealed interface PushAvailability {
    /** Schlüssel und Relay des Agenten (Prüfung der Werte beim Relay-Aufruf, `RelayClient`). */
    data class Available(val config: PushClusterConfig) : PushAvailability

    /** `FAILED_PRECONDITION`: Push ist am Agenten abgeschaltet. */
    data object Disabled : PushAvailability

    /** `UNIMPLEMENTED`: Agent älter als 0.5. */
    data object AgentTooOld : PushAvailability
}

/**
 * `GetPushConfig` über einen Kanal aus [channels] (mTLS wie der Puls), mit `authorization` (ohne Token,
 * eingeladenes Gerät: ohne den Schlüssel) und
 * `kp-protocol`, Frist [timeout] (Systemuhr von gRPC, pausiert im Tiefschlaf; für diesen Aufruf hingenommen).
 * Alle übrigen Fehler kommen als `PulseSourceException`, auch beim Öffnen des Kanals und `AppTooOld` bei
 * `FAILED_PRECONDITION` `app_too_old`.
 */
class PushConfigFetcher(
    /** Nur bei OIDC geht ein Token mit; eingeladen fehlt `authorization` ganz, egal was übergeben wird. */
    private val config: ClusterConfig,
    private val channels: () -> ManagedChannel,
    private val timeout: Duration = 15.seconds,
) {
    suspend fun fetch(accessToken: String?): PushAvailability {
        val headers = AgentCalls.headers(if (config.oidc != null) accessToken else null)
        var channel: ManagedChannel? = null
        val cfg = try {
            channel = channels()
            PulseServiceGrpcKt.PulseServiceCoroutineStub(channel)
                .withDeadlineAfter(timeout.inWholeNanoseconds, TimeUnit.NANOSECONDS)
                .getPushConfig(PulseOuterClass.GetPushConfigRequest.getDefaultInstance(), headers)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (AgentCalls.appTooOld(e) == null) {
                when (Status.fromThrowable(e).code) {
                    Status.Code.FAILED_PRECONDITION -> return PushAvailability.Disabled
                    Status.Code.UNIMPLEMENTED -> return PushAvailability.AgentTooOld
                    else -> Unit
                }
            }
            throw AgentCalls.toPulseSourceException(e)
        } finally {
            channel?.shutdownNow()
        }
        return PushAvailability.Available(
            PushClusterConfig(cfg.relayUrl, cfg.clusterId, cfg.subscribeKey.toByteArray(), cfg.detailKey.toByteArray()),
        )
    }
}
