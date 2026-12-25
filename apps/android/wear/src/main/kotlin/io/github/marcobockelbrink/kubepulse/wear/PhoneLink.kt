package io.github.marcobockelbrink.kubepulse.wear

import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.concurrent.futures.await
import androidx.core.net.toUri
import androidx.wear.remote.interactions.RemoteActivityHelper
import com.google.android.gms.common.ConnectionResult
import com.google.android.gms.common.GoogleApiAvailability
import com.google.android.gms.tasks.Task
import com.google.android.gms.wearable.CapabilityClient
import com.google.android.gms.wearable.DataEvent
import com.google.android.gms.wearable.DataEventBuffer
import com.google.android.gms.wearable.DataMap
import com.google.android.gms.wearable.DataMapItem
import com.google.android.gms.wearable.PutDataMapRequest
import com.google.android.gms.wearable.Wearable
import com.google.android.gms.wearable.WearableListenerService
import io.github.marcobockelbrink.kubepulse.wear.face.FaceUpdates
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import java.io.IOException
import java.util.UUID
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

// Verbindung zum Handy über die Data Layer; das Gegenstück ist `WatchLink` in :app. Die Play-Dienste stellen nur zwischen
// Apps mit gleicher App-ID und Signatur zu.
//
// Handy → Uhr: `/kp/state` {"p": String}, `WatchPayload` als JSON. Verschwindet es, haben alle Uhren bestätigt; die Uhr
//   behält, was sie hat.
// Uhr → Handy: `/kp/ack` {"epoch": UUID, "seq": Long} und `/kp/need` {"id": UUID}; die Kennung macht nur jede Bitte zu
//   einer Änderung.

private const val STATE_PATH = "/kp/state"
private const val ACK_PATH = "/kp/ack"
private const val NEED_PATH = "/kp/need"
private const val PHONE_CAPABILITY = "kube_pulse_phone"
private const val OPEN_MS = 15_000L

/** Was aus „Auf dem Handy zeigen“ wurde. */
enum class OpenResult {
    SHOWN,

    /** Handy ohne unsere App, abgelehnt oder keine Antwort. */
    FAILED,
    UNREACHABLE,
}

/** Weg zum Handy. Bis auf den Abbruch wirft nichts: Was nicht ankam, holt das nächste Öffnen nach. */
interface PhoneLink {
    /** Paket gespeichert. */
    suspend fun ack(epoch: UUID, seq: Long)

    /** Nichts da: bitte alles schicken. */
    suspend fun need()

    /** Paket, das noch in der Data Layer liegt (bis das Handy die Bestätigung bekam); `null`: keins da, Fehler: nicht zu erfahren. */
    suspend fun latest(): Result<String?>
    suspend fun open(id: UUID): OpenResult

    /** Ein Handy ist verbunden, aber keines hat eine Fassung unserer App, die mit der Uhr spricht. `false` auch, wenn es nicht zu erfahren ist. */
    suspend fun appMissing(): Boolean
}

/** Geräte, die die Uhr gerade erreicht. */
interface PhoneNodes {
    /** Handys mit unserer App. */
    suspend fun withApp(): List<String>

    /** Alle, auch ohne unsere App. */
    suspend fun connected(): List<String>

    /** Öffnet [link] dort; kehrt erst zurück, wenn es geklappt hat. */
    suspend fun start(node: String, link: Uri)
}

/**
 * Öffnet die Seite des Clusters auf dem Handy mit unserer App, nie auf einem anderen Gerät. Wartet höchstens 15 s.
 *
 * Ab Wear OS 6 kann das System das genannte Gerät übergehen und das gekoppelte Handy nehmen (`RemoteActivityHelper`).
 * Deshalb wird vorher geprüft, ob ein erreichbares Handy unsere App hat; der Link trägt ohnehin nur die Kennung.
 */
internal suspend fun showOnPhone(nodes: PhoneNodes, id: UUID): OpenResult = withTimeoutOrNull(OPEN_MS) {
    val node = try {
        nodes.withApp().firstOrNull() ?: return@withTimeoutOrNull if (nodes.connected().isEmpty()) OpenResult.UNREACHABLE else OpenResult.FAILED
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
        return@withTimeoutOrNull OpenResult.UNREACHABLE
    }
    try {
        nodes.start(node, "kubepulse://cluster/$id".toUri())
        OpenResult.SHOWN
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
        OpenResult.FAILED
    }
} ?: OpenResult.FAILED

internal suspend fun appMissing(nodes: PhoneNodes): Boolean = try {
    nodes.connected().isNotEmpty() && nodes.withApp().isEmpty()
} catch (e: CancellationException) {
    throw e
} catch (_: Exception) {
    false
}

/** Elemente mit genau diesem Pfad von allen Geräten: `*` als Gerät ist die dafür dokumentierte Form (`DataClient`). */
internal fun itemsOfAnyNode(path: String): Uri = Uri.Builder().scheme("wear").authority("*").path(path).build()

/** Das Paket aus einem Data Item; `null` bei allem, was nicht genau passt. Den Inhalt prüft `WatchStore.accept`. */
internal fun statePayload(uri: Uri, data: DataMap): String? {
    if (uri.scheme != "wear" || uri.host.isNullOrEmpty() || uri.path != STATE_PATH || data.keySet() != setOf("p")) return null
    return data.get<Any>("p") as? String
}

/** Die Data Layer der Play-Dienste. */
class DataLayerPhone(context: Context) : PhoneLink {
    private val app = context.applicationContext

    override suspend fun ack(epoch: UUID, seq: Long) = put(ACK_PATH) {
        putString("epoch", epoch.toString())
        putLong("seq", seq)
    }

    override suspend fun need() = put(NEED_PATH) { putString("id", UUID.randomUUID().toString()) }

    override suspend fun latest(): Result<String?> = attempt {
        val items = call { Wearable.getDataClient(app).getDataItems(itemsOfAnyNode(STATE_PATH)) }
        try {
            items.firstNotNullOfOrNull { statePayload(it.uri, DataMapItem.fromDataItem(it).dataMap) }
        } finally {
            items.release()
        }
    }

    override suspend fun open(id: UUID): OpenResult = showOnPhone(nodes, id)

    override suspend fun appMissing(): Boolean = appMissing(nodes)

    private val nodes = object : PhoneNodes {
        override suspend fun withApp() =
            call { Wearable.getCapabilityClient(app).getCapability(PHONE_CAPABILITY, CapabilityClient.FILTER_REACHABLE) }.nodes.map { it.id }

        override suspend fun connected() = call { Wearable.getNodeClient(app).connectedNodes }.map { it.id }

        override suspend fun start(node: String, link: Uri) {
            val intent = Intent(Intent.ACTION_VIEW, link).addCategory(Intent.CATEGORY_BROWSABLE)
            RemoteActivityHelper(app, Runnable::run).startRemoteActivity(intent, node).await()
        }
    }

    private suspend fun put(path: String, fill: DataMap.() -> Unit) {
        attempt { call { Wearable.getDataClient(app).putDataItem(PutDataMapRequest.create(path).apply { dataMap.fill() }.asPutDataRequest().setUrgent()) } }
    }

    private suspend fun <T> attempt(work: suspend () -> T): Result<T> = try {
        Result.success(work())
    } catch (e: CancellationException) {
        throw e
    } catch (e: Exception) {
        Result.failure(e)
    }

    /** Vorher selbst nach den Play-Diensten sehen: Ihre Bibliothek zeigte sonst eine eigene Mitteilung (wie in :app). */
    private suspend fun <T> call(start: () -> Task<T>): T {
        if (GoogleApiAvailability.getInstance().isGooglePlayServicesAvailable(app) != ConnectionResult.SUCCESS) throw IOException("no play services")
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
 * Gibt die Pakete weiter und bleibt, bis auch das Zifferblatt sie hat. Zu jeder Statusmitteilung schickt das Handy ein Paket,
 * auch ohne Neues darin: Deshalb fragt [askRelay] danach den Relay und lädt das Zifferblatt neu, wenn er etwas anderes sagt.
 */
internal suspend fun deliver(payloads: List<String>, model: WearModel, face: FaceUpdates, askRelay: suspend () -> Unit) {
    if (payloads.isEmpty()) return
    payloads.forEach { model.received(it) }
    askRelay()
    face.settle()
}

/**
 * Empfängt die Pakete des Handys, auch bei beendeter App; Löschungen und alles andere verwirft er. Die Play-Dienste rufen
 * auf einem Hintergrundthread. Er wartet auf das Ergebnis: Solange läuft der Prozess.
 */
class PhoneListener : WearableListenerService() {
    override fun onDataChanged(events: DataEventBuffer) {
        val payloads = events.filter { it.type == DataEvent.TYPE_CHANGED }.mapNotNull { e ->
            runCatching { statePayload(e.dataItem.uri, DataMapItem.fromDataItem(e.dataItem).dataMap) }.getOrNull()
        }
        val app = application as? WearApplication ?: return
        runBlocking { withTimeoutOrNull(WORK_MS) { deliver(payloads, app.model, app.face, app.faceLoader::refresh) } }
    }

    private companion object {
        const val WORK_MS = 30_000L
    }
}
