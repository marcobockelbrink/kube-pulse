package io.github.marcobockelbrink.kubepulse.wear

import io.github.marcobockelbrink.kubepulse.core.watch.WatchContent
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStore
import io.github.marcobockelbrink.kubepulse.core.watch.faceReloadNeeded
import io.github.marcobockelbrink.kubepulse.core.watch.faceSchedule
import io.github.marcobockelbrink.kubepulse.wear.face.FaceMemory
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withTimeoutOrNull
import java.io.IOException
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.util.UUID

/**
 * Zustand der Uhr-App (wie iOS `WatchModel`): nimmt Pakete des Handys an, bestätigt sie, lädt nach und fragt bei leerer
 * Ablage das Handy. Aufrufe dürfen von jedem Thread kommen, auch gleichzeitig (Oberfläche und [PhoneListener]).
 *
 * @param reloadFace lädt das Zifferblatt neu; kommt nur, wenn dort etwas anderes stünde ([faceReloadNeeded]).
 * @param shown was das Zifferblatt zuletzt bekam, von hier oder vom Dienst selbst; ohne Kenntnis wird einmal neu geladen.
 */
class WearModel(
    private val store: WatchStore,
    private val phone: PhoneLink,
    private val reloadFace: () -> Unit,
    private val clock: Clock,
    private val shown: FaceMemory = FaceMemory(),
) {
    private val mutableContent = MutableStateFlow<WatchContent?>(null)

    /** `null`: noch nicht gelesen. */
    val content: StateFlow<WatchContent?> = mutableContent.asStateFlow()

    /** Lesen und Zeigen gehören zusammen: Sonst überschriebe ein früher begonnenes Laden ein neues Paket. */
    private val showing = Mutex()

    /** Neues Paket; weckt [keepFresh]. */
    private val arrived = Channel<Unit>(Channel.CONFLATED)

    @Volatile private var mayAsk = false

    /**
     * Nachsehen, ob in der Data Layer noch ein Paket liegt: einmal beim Öffnen (vor dem ersten Entsperren ging es verloren) und
     * nachdem eines nicht abzulegen war.
     */
    @Volatile private var mayReread = false

    /** Nur unter [showing]. */
    private var asked: Instant? = null

    /** Die App ist zu sehen. */
    fun opened() {
        mayAsk = true
        mayReread = true
    }

    /** Neues Paket: speichern, erst dann bestätigen. Unbekanntes ändert nichts und wird nicht bestätigt. */
    suspend fun received(json: String) {
        val saved = try {
            store.accept(json)
        } catch (_: IOException) {
            mayReread = true // Ablage gesperrt oder gestört: Das Paket bleibt in der Data Layer.
            return
        }
        mayReread = false
        if (saved == null) return
        show(face = true)
        if (saved.isNew) arrived.trySend(Unit)
        phone.ack(saved.epoch, saved.seq)
    }

    /** Zeigt sofort das Gespeicherte und fragt dann den Relay, daneben das Handy. */
    suspend fun refresh() = coroutineScope {
        launch { askPhone() }
        askRelay()
    }

    /**
     * Solange die App zu sehen ist: jede Minute neu laden, nach einem neuen Paket gleich. Endet nur durch Abbruch. Relay und
     * Handy getrennt: Hängen die Play-Dienste, kommt die Farbe trotzdem.
     */
    suspend fun keepFresh() = coroutineScope {
        launch {
            while (true) {
                askPhone()
                delay(REFRESH_AFTER.toMillis())
            }
        }
        while (true) {
            askRelay()
            withTimeoutOrNull(REFRESH_AFTER.toMillis()) { arrived.receive() }
        }
    }

    private suspend fun askRelay() {
        if (content.value == null) show(face = false)
        store.content(fetching = true)
        show(face = true)
    }

    /** Holt ein verpasstes Paket nach; ist sonst nichts da, bittet es das Handy darum. */
    private suspend fun askPhone() {
        if (mayReread) {
            mayReread = false // vorher: Scheitert daneben das Ablegen eines Pakets, darf das hier nicht wieder verschwinden
            phone.latest().onSuccess { missed -> missed?.let { received(it) } }.onFailure { mayReread = true }
        }
        if (askNow()) phone.need()
    }

    /** „Auf dem Handy zeigen“. */
    suspend fun open(id: UUID): OpenResult = phone.open(id)

    private suspend fun show(face: Boolean) = showing.withLock {
        val next = store.content(fetching = false)
        mutableContent.value = next
        // Ablage gesperrt: Auch das Zifferblatt könnte nichts lesen und verlöre nur, was es noch zeigt.
        if (face && next.source != WatchContent.Source.UNREADABLE) reloadIfNeeded(next)
    }

    private fun reloadIfNeeded(next: WatchContent) {
        val now = clock.instant()
        val schedule = faceSchedule(next, now)
        val old = shown.schedule.orEmpty()
        // Der Abschnitt, der auf dem Zifferblatt gerade gilt; bei zurückgestellter Uhr der erste.
        val section = old.indexOfLast { it.first <= now }.coerceAtLeast(0)
        val changed = old.getOrNull(section)?.second != schedule.first().second
        val until = schedule.getOrNull(1)?.first
        if (faceReloadNeeded(changed, shown = old.getOrNull(section + 1)?.first, until = until, now = now)) {
            shown.schedule = schedule
            reloadFace()
        }
    }

    /** Nichts da: einmal je Öffnen und höchstens einmal je Minute das Handy fragen. */
    private suspend fun askNow(): Boolean = showing.withLock {
        val now = clock.instant()
        val recently = asked?.let { Duration.between(it, now) }?.let { !it.isNegative && it < REFRESH_AFTER } ?: false
        if (!mayAsk || recently || store.content(fetching = false).source != WatchContent.Source.NOTHING) return@withLock false
        mayAsk = false
        asked = now
        true
    }

    private companion object {
        val REFRESH_AFTER: Duration = Duration.ofMinutes(1)
    }
}
