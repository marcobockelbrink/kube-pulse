package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.Timestamp
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.eventlog.AgentHistory
import io.grpc.ManagedChannel
import kubepulse.v1.PulseOuterClass
import kubepulse.v1.PulseServiceGrpcKt
import java.time.Instant
import java.util.concurrent.TimeUnit
import kotlin.coroutines.cancellation.CancellationException
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds

/**
 * `ListEvents` über einen Kanal aus [channels] (mTLS wie der Puls), immer mit `include_node_events = true` (ein
 * älterer Agent kennt das Feld nicht und liefert dann nur Farbwechsel), mit `kp-protocol` und Frist [timeout]. Ob ein
 * Token mitgeht, folgt aus [config]: nur bei OIDC; bei einem eingeladenen Gerät fehlt `authorization` ganz. Fehler
 * kommen als `PulseSourceException` (auch `UNIMPLEMENTED`: dann `Other`); nichts wird protokolliert.
 */
class EventFetcher(
    private val config: ClusterConfig,
    private val channels: () -> ManagedChannel,
    private val timeout: Duration = 15.seconds,
) {
    /** Verlauf des Agenten ab [since] (`null`: alles). */
    suspend fun listEvents(since: Instant?, accessToken: String?): AgentHistory {
        val request = PulseOuterClass.ListEventsRequest.newBuilder().setIncludeNodeEvents(true)
            .apply { since?.let { setSince(Timestamp.newBuilder().setSeconds(it.epochSecond).setNanos(it.nano)) } }
            .build()
        val headers = AgentCalls.headers(if (config.oidc != null) accessToken else null)
        var channel: ManagedChannel? = null
        try {
            channel = channels()
            val stub = PulseServiceGrpcKt.PulseServiceCoroutineStub(channel).withDeadlineAfter(timeout.inWholeNanoseconds, TimeUnit.NANOSECONDS)
            return stub.listEvents(request, headers).toHistory()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            throw AgentCalls.toPulseSourceException(e)
        } finally {
            channel?.shutdownNow()
        }
    }
}
