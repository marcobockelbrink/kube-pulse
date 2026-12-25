package io.github.marcobockelbrink.kubepulse.watch

import android.content.Context
import android.net.Uri
import com.google.android.gms.common.ConnectionResult
import com.google.android.gms.common.GoogleApiAvailability
import com.google.android.gms.common.api.ApiException
import com.google.android.gms.common.api.Status
import com.google.android.gms.tasks.Task
import com.google.android.gms.wearable.CapabilityClient
import com.google.android.gms.wearable.CapabilityInfo
import com.google.android.gms.wearable.DataEvent
import com.google.android.gms.wearable.DataEventBuffer
import com.google.android.gms.wearable.DataItem
import com.google.android.gms.wearable.DataMap
import com.google.android.gms.wearable.DataMapItem
import com.google.android.gms.wearable.PutDataMapRequest
import com.google.android.gms.wearable.Wearable
import com.google.android.gms.wearable.WearableListenerService
import kotlinx.coroutines.Job
import kotlinx.coroutines.joinAll
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import java.io.IOException
import java.util.UUID
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

// Verbindung zur Wear-OS-Uhr über die Data Layer. Die Play-Dienste stellen nur zwischen Apps mit gleicher App-ID und
// Signatur zu.
//
// Handy → Uhr: `/kp/state` {"p": String}, `WatchPayload` als JSON; keine Cluster darin heißt: alle entfernt oder abgewählt.
//   Haben alle Uhren bestätigt, verschwindet das Data Item; die Uhr ignoriert das und behält, was sie hat.
// Uhr → Handy: siehe `WatchMessage`.

private const val STATE_PATH = "/kp/state"
private const val ACK_PATH = "/kp/ack"
private const val NEED_PATH = "/kp/need"
private const val WATCH_CAPABILITY = "kube_pulse_watch"

/** Nur die übliche Schreibweise mit 36 Zeichen (`UUID.fromString` nimmt auch „1-1-1-1-1“). */
internal fun uuidOrNull(s: String): UUID? = s.takeIf(UUID_FORM::matches)?.let(UUID::fromString)

private val UUID_FORM = Regex("[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}")

/** Nachricht der Uhr. Alles, was nicht genau passt, wird ignoriert. */
sealed interface WatchMessage {
    /** `/kp/ack` {"epoch": UUID, "seq": Long}: Paket gespeichert. */
    data class Ack(val node: String, val epoch: UUID, val seq: Long) : WatchMessage

    /** `/kp/need` {"id": UUID}: Die Uhr hat nichts und will alles; die Kennung macht nur jede Bitte zu einer Änderung. */
    data class Need(val node: String) : WatchMessage

    companion object {
        /** Nur solange der Puffer von [item] offen ist. */
        fun parse(item: DataItem): WatchMessage? = runCatching { parse(item.uri, DataMapItem.fromDataItem(item).dataMap) }.getOrNull()

        fun parse(uri: Uri, data: DataMap): WatchMessage? {
            val node = uri.host?.takeIf { uri.scheme == "wear" && it.isNotEmpty() } ?: return null
            fun uuid(key: String) = data.get<Any>(key).let { it as? String }?.let(::uuidOrNull)
            return when {
                uri.path == ACK_PATH && data.keySet() == setOf("epoch", "seq") -> {
                    val epoch = uuid("epoch") ?: return null
                    val seq = (data.get<Any>("seq") as? Long)?.takeIf { it > 0 } ?: return null
                    Ack(node, epoch, seq)
                }
                uri.path == NEED_PATH && data.keySet() == setOf("id") && uuid("id") != null -> Need(node)
                else -> null
            }
        }
    }
}

/**
 * Heißt [e], dass dieses Gerät keine Wear-Anbindung hat? Alles andere (Zeitgrenze, Play-Dienste werden gerade aktualisiert) kann
 * beim nächsten Mal gehen. Scheitert die Verbindung, steht der Grund im `connectionResult`, der Statuscode ist dann nur allgemein.
 */
internal fun wearMissing(e: Exception): Boolean {
    val status = (e as? ApiException)?.status ?: return false
    return when (status.connectionResult?.errorCode ?: status.statusCode) {
        ConnectionResult.API_UNAVAILABLE, ConnectionResult.SERVICE_MISSING, ConnectionResult.SERVICE_INVALID, ConnectionResult.SERVICE_DISABLED -> true
        else -> false
    }
}

/** Elemente mit genau diesem Pfad von allen Geräten: `*` als Gerät ist die dafür dokumentierte Form (`DataClient`). */
internal fun itemsOfAnyNode(path: String): Uri = itemOf("*", path)

/** Das eine Element, das [node] angelegt hat. */
internal fun itemOf(node: String, path: String): Uri = Uri.Builder().scheme("wear").authority(node).path(path).build()

/** Die Data Layer der Play-Dienste. Wirft auf Geräten ohne Play-Dienste oder ohne Wearable-API. */
class DataLayer(context: Context) : WatchChannel, WatchDevices {
    private val app = context.applicationContext

    override suspend fun push(json: String) {
        val request = PutDataMapRequest.create(STATE_PATH).apply { dataMap.putString("p", json) }.asPutDataRequest().setUrgent()
        call { Wearable.getDataClient(app).putDataItem(request) }
    }

    override suspend fun clear() {
        // Nur das eigene, nie das eines anderen Handys.
        val self = call { Wearable.getNodeClient(app).localNode }.id
        call { Wearable.getDataClient(app).deleteDataItems(itemOf(self, STATE_PATH)) }
    }

    override suspend fun watches(): Set<String> =
        call { Wearable.getCapabilityClient(app).getCapability(WATCH_CAPABILITY, CapabilityClient.FILTER_ALL) }.nodes.map { it.id }.toSet()

    override suspend fun acks(): List<WatchMessage.Ack> {
        val items = call { Wearable.getDataClient(app).getDataItems(itemsOfAnyNode(ACK_PATH)) }
        return try {
            items.mapNotNull { WatchMessage.parse(it) as? WatchMessage.Ack }
        } finally {
            items.release()
        }
    }

    /**
     * Vorher selbst nach den Play-Diensten sehen: Fehlen sie oder sind sie zu alt, zeigte ihre Bibliothek sonst eine eigene
     * Mitteilung („… wird ohne Google Play-Dienste nicht ausgeführt“).
     */
    private suspend fun <T> call(start: () -> Task<T>): T {
        val services = GoogleApiAvailability.getInstance().isGooglePlayServicesAvailable(app)
        if (services != ConnectionResult.SUCCESS) throw ApiException(Status(services))
        return withTimeoutOrNull(CALL_MS) {
            suspendCancellableCoroutine { cont ->
                start().addOnCompleteListener({ it.run() }) { t ->
                    if (t.isSuccessful) cont.resume(t.result) else cont.resumeWithException(t.exception ?: IOException("cancelled"))
                }
            }
        } ?: throw IOException("timeout")
    }

    private companion object {
        const val CALL_MS = 10_000L
    }
}

/**
 * Empfängt Bestätigung und Bitte der Uhr und den Wechsel der Uhr-App; alles andere verwirft er. Die Play-Dienste starten ihn
 * auch bei beendeter App und rufen auf einem Hintergrundthread. Er wartet auf das Ergebnis: Solange läuft der Prozess.
 */
class WatchLink : WearableListenerService() {
    private val feed get() = (application as? WatchHost)?.watchFeed()

    override fun onDataChanged(events: DataEventBuffer) {
        val messages = events.filter { it.type == DataEvent.TYPE_CHANGED }.mapNotNull { WatchMessage.parse(it.dataItem) }
        val feed = feed ?: return
        await(
            messages.map { m ->
                when (m) {
                    is WatchMessage.Ack -> feed.acknowledged(m.node, m.epoch, m.seq)
                    is WatchMessage.Need -> feed.needed(m.node)
                }
            },
        )
    }

    override fun onCapabilityChanged(info: CapabilityInfo) {
        if (info.name == WATCH_CAPABILITY) await(listOfNotNull(feed?.watchesChanged()))
    }

    private fun await(jobs: List<Job>) = runBlocking<Unit> { withTimeoutOrNull(WORK_MS) { jobs.joinAll() } }

    private companion object {
        const val WORK_MS = 30_000L
    }
}
