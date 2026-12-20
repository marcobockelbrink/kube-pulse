package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.Duration as ProtoDuration
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.ClusterSettings
import io.github.marcobockelbrink.kubepulse.core.NodeGrace
import io.grpc.ManagedChannel
import io.grpc.Status
import kubepulse.v1.PulseOuterClass
import kubepulse.v1.PulseServiceGrpcKt
import java.util.concurrent.TimeUnit
import kotlin.coroutines.cancellation.CancellationException
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds

/** Antworten des Agenten auf `GetClusterSettings`/`SetClusterSettings`, die die Oberfläche anders behandelt als einen Fehler. */
sealed class SettingsException(message: String) : Exception(message) {
    /** `UNIMPLEMENTED`: ein Agent ohne die Aufrufe (älter als diese Funktion). */
    class Unsupported : SettingsException("settings: unsupported")

    /** `ABORTED`: Ein anderes Gerät hat inzwischen gespeichert (die Basisversion stimmt nicht mehr). */
    class Aborted : SettingsException("settings: aborted")

    /** `PERMISSION_DENIED`: Das Gerät darf nicht ändern (Einladung). */
    class Denied : SettingsException("settings: denied")

    /** `INVALID_ARGUMENT`: Werte außerhalb der Bereiche (die App hält sie ein). */
    class Invalid : SettingsException("settings: invalid")

    /** `RESOURCE_EXHAUSTED`: zu viele Änderungen in kurzer Zeit. */
    class Exhausted : SettingsException("settings: exhausted")
}

/**
 * `GetClusterSettings` und `SetClusterSettings` über einen Kanal aus [channels] (mTLS wie der Puls), mit `authorization`
 * (nur OIDC; eingeladen: ohne den Schlüssel) und `kp-protocol`, Frist [timeout]. Die Antworten kommen gesäubert: Fristen
 * in ganzen Minuten, gehalten in den Bereichen der App. Alle übrigen Fehler kommen als `PulseSourceException`.
 */
class ClusterSettingsFetcher(
    private val config: ClusterConfig,
    private val channels: () -> ManagedChannel,
    private val timeout: Duration = 15.seconds,
) {
    suspend fun get(accessToken: String?): ClusterSettings =
        call(accessToken) { stub, headers -> stub.getClusterSettings(PulseOuterClass.GetClusterSettingsRequest.getDefaultInstance(), headers) }

    /** Speichert [grace] gegen die Version [baseVersion]; [grace] muss in den Bereichen liegen. */
    suspend fun set(accessToken: String?, grace: NodeGrace, baseVersion: Long): ClusterSettings {
        require(grace.isValid) { "grace out of range" }
        val request = PulseOuterClass.SetClusterSettingsRequest.newBuilder()
            .setJoinGrace(minutes(grace.joinMinutes))
            .setMaintenanceGrace(minutes(grace.maintenanceMinutes))
            .setBaseVersion(baseVersion)
            .build()
        return call(accessToken) { stub, headers -> stub.setClusterSettings(request, headers) }
    }

    private suspend fun call(
        accessToken: String?,
        block: suspend (PulseServiceGrpcKt.PulseServiceCoroutineStub, io.grpc.Metadata) -> PulseOuterClass.ClusterSettings,
    ): ClusterSettings {
        val headers = AgentCalls.headers(if (config.oidc != null) accessToken else null)
        var channel: ManagedChannel? = null
        val reply = try {
            channel = channels()
            block(PulseServiceGrpcKt.PulseServiceCoroutineStub(channel).withDeadlineAfter(timeout.inWholeNanoseconds, TimeUnit.NANOSECONDS), headers)
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            if (AgentCalls.appTooOld(e) == null) {
                when (Status.fromThrowable(e).code) {
                    Status.Code.UNIMPLEMENTED -> throw SettingsException.Unsupported()
                    Status.Code.ABORTED -> throw SettingsException.Aborted()
                    Status.Code.PERMISSION_DENIED -> throw SettingsException.Denied()
                    Status.Code.INVALID_ARGUMENT -> throw SettingsException.Invalid()
                    Status.Code.RESOURCE_EXHAUSTED -> throw SettingsException.Exhausted()
                    else -> Unit
                }
            }
            throw AgentCalls.toPulseSourceException(e)
        } finally {
            channel?.shutdownNow()
        }
        return ClusterSettings(
            grace = NodeGrace(
                joinMinutes = wholeMinutes(reply.joinGrace).coerceIn(NodeGrace.JOIN_RANGE),
                maintenanceMinutes = wholeMinutes(reply.maintenanceGrace).coerceIn(NodeGrace.MAINTENANCE_RANGE),
            ),
            version = reply.version.coerceAtLeast(0),
            editable = reply.editable,
            persisted = reply.persisted,
        )
    }

    private fun minutes(m: Int): ProtoDuration = ProtoDuration.newBuilder().setSeconds(m * 60L).build()

    /** Ganze Minuten (abgerundet); riesige oder negative Werte eines kaputten Agenten ergeben nie einen Überlauf. */
    private fun wholeMinutes(d: ProtoDuration): Int = (d.seconds / 60).coerceIn(0L, 1_000_000L).toInt()
}
