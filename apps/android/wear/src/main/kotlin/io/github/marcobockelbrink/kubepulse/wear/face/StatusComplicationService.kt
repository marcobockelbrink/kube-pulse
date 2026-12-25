package io.github.marcobockelbrink.kubepulse.wear.face

import androidx.wear.watchface.complications.data.ComplicationData
import androidx.wear.watchface.complications.data.ComplicationType
import androidx.wear.watchface.complications.data.NoDataComplicationData
import androidx.wear.watchface.complications.datasource.ComplicationDataTimeline
import androidx.wear.watchface.complications.datasource.ComplicationRequest
import androidx.wear.watchface.complications.datasource.SuspendingTimelineComplicationDataSourceService
import io.github.marcobockelbrink.kubepulse.core.watch.FaceContent
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStore
import io.github.marcobockelbrink.kubepulse.core.watch.faceSchedule
import io.github.marcobockelbrink.kubepulse.wear.WearApplication
import kotlinx.coroutines.withTimeoutOrNull
import java.time.Clock
import java.time.Instant

/** Liefert dem Zifferblatt Farbe und Zahl; das System fragt etwa alle 20 min oder wenn [FaceUpdates] darum bittet. */
class StatusComplicationService : SuspendingTimelineComplicationDataSourceService() {
    private val app get() = application as WearApplication

    override suspend fun onComplicationRequest(request: ComplicationRequest): ComplicationDataTimeline {
        // Verlangt das Zifferblatt sofort eine Antwort, bleibt keine Zeit für den Relay.
        val schedule = loadFace(app.store, app.clock, app.shownFace, fetching = !request.immediateResponseRequired)
        // Nie `null`: Ab Android 16 wartete die Bibliothek darauf ewig.
        return faceTimeline(schedule, request.complicationType, this) ?: ComplicationDataTimeline(NoDataComplicationData(), emptyList())
    }

    /** In der Auswahl des Systems: nur unser Symbol, keine Beispiele und nichts Echtes. */
    override fun getPreviewData(type: ComplicationType): ComplicationData? = faceData(FaceContent(null, 0), type, this)

    override fun onDestroy() {
        super.onDestroy()
        app.face.finished()
    }
}

/** So lange darf das Zifferblatt auf den Relay warten. */
private const val RELAY_MS = 7_000L

/**
 * Was das Zifferblatt jetzt bekommt; [memory] merkt es sich. Mit [fetching] wird vorher der Relay gefragt. Dauert das zu
 * lange, gilt das Bekannte; die späte Antwort legt [WatchStore] trotzdem ab.
 */
internal suspend fun loadFace(store: WatchStore, clock: Clock, memory: FaceMemory, fetching: Boolean): List<Pair<Instant, FaceContent>> {
    val fresh = if (fetching) withTimeoutOrNull(RELAY_MS) { store.content(fetching = true) } else null
    return faceSchedule(fresh ?: store.content(fetching = false), clock.instant()).also { memory.schedule = it }
}
