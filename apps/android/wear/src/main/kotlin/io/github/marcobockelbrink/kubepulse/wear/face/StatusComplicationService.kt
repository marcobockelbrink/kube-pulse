package io.github.marcobockelbrink.kubepulse.wear.face

import androidx.wear.watchface.complications.data.ComplicationData
import androidx.wear.watchface.complications.data.ComplicationType
import androidx.wear.watchface.complications.data.NoDataComplicationData
import androidx.wear.watchface.complications.datasource.ComplicationDataTimeline
import androidx.wear.watchface.complications.datasource.ComplicationRequest
import androidx.wear.watchface.complications.datasource.SuspendingTimelineComplicationDataSourceService
import io.github.marcobockelbrink.kubepulse.core.watch.FaceContent
import io.github.marcobockelbrink.kubepulse.core.watch.WatchContent
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStore
import io.github.marcobockelbrink.kubepulse.core.watch.faceSchedule
import io.github.marcobockelbrink.kubepulse.wear.WearApplication
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.async
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import java.time.Clock
import java.time.Instant

/** Liefert dem Zifferblatt Farbe und Zahl; das System fragt etwa alle 20 min oder wenn [FaceUpdates] darum bittet. */
class StatusComplicationService : SuspendingTimelineComplicationDataSourceService() {
    private val app get() = application as WearApplication

    /** Bis zu dieser Bitte ist der laufende Dienst zuständig. */
    private var serves = 0

    override fun onCreate() {
        super.onCreate()
        serves = app.face.opened()
    }

    override suspend fun onComplicationRequest(request: ComplicationRequest): ComplicationDataTimeline = app.face.loading {
        serves = app.face.opened()
        // Verlangt das Zifferblatt sofort eine Antwort, bleibt keine Zeit für den Relay.
        val schedule = app.faceLoader.load(fetching = !request.immediateResponseRequired)
        // Nie `null`: Ab Android 16 wartete die Bibliothek darauf ewig.
        faceTimeline(schedule, request.complicationType, this) ?: ComplicationDataTimeline(NoDataComplicationData(), emptyList())
    }

    /** In der Auswahl des Systems: nur unser Symbol, keine Beispiele und nichts Echtes. */
    override fun getPreviewData(type: ComplicationType): ComplicationData? = faceData(FaceContent(null, 0), type, this)

    override fun onDestroy() {
        super.onDestroy()
        app.face.closed(serves)
    }
}

/**
 * Lädt, was das Zifferblatt bekommt, und merkt es sich in [memory]. Eine Instanz für alle Plätze, auf denen wir stehen.
 *
 * @param scope lebt so lange wie der Prozess: Dort läuft eine Abfrage weiter, auf die das Zifferblatt nicht mehr wartet.
 * @param reload lädt alle Plätze neu.
 * @param nothing Es gibt noch kein Paket: das Handy fragen (`WearModel.faceFoundNothing`); das Zifferblatt wartet nicht darauf.
 * @param recheck lädt neu, falls inzwischen etwas anderes zu sehen wäre (`WearModel.checkFace`); fragt nie den Relay.
 */
class FaceLoader(
    private val store: WatchStore,
    private val clock: Clock,
    private val memory: FaceMemory,
    private val scope: CoroutineScope,
    private val reload: () -> Unit,
    private val recheck: suspend () -> Unit,
    private val nothing: suspend () -> Unit,
) {
    /** Mit [fetching] wird vorher der Relay gefragt. Dauert das über 7 s, gilt das Bekannte, und die späte Antwort kommt nach. */
    suspend fun load(fetching: Boolean): List<Pair<Instant, FaceContent>> {
        val content = (if (fetching) fetched() else null) ?: store.content(fetching = false)
        // Gerade nicht lesbar: Was dort steht, stimmt weiter und wird von selbst grau.
        if (content.source == WatchContent.Source.UNREADABLE) memory.schedule?.let { return it }
        if (content.source == WatchContent.Source.NOTHING) scope.launch { nothing() }
        val now = clock.instant()
        val schedule = faceSchedule(content, now)
        // Das System lädt oft nur einen Platz, die anderen zeigten noch das Alte. Keine Schleife: Beim Neuladen steht schon
        // dasselbe in [memory], und den Relay fragt [WatchStore] höchstens einmal je Minute.
        if (memory.loaded(schedule, now)) reload()
        return schedule
    }

    /** Fragt den Relay und lädt das Zifferblatt neu, wenn er etwas anderes sagt; nach 7 s geschieht das ohne den Aufrufer. */
    suspend fun refresh() {
        if (fetched() != null) recheck()
    }

    private suspend fun fetched(): WatchContent? {
        val load = scope.async { store.content(fetching = true) }
        return try {
            withTimeoutOrNull(RELAY_MS) { load.await() }
        } finally {
            if (!load.isCompleted) {
                scope.launch {
                    load.join()
                    recheck()
                }
            }
        }
    }

    private companion object {
        /** So lange darf das Zifferblatt auf den Relay warten. */
        const val RELAY_MS = 7_000L
    }
}
