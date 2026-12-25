package io.github.marcobockelbrink.kubepulse.wear

import io.github.marcobockelbrink.kubepulse.core.watch.WatchContent
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStore
import io.github.marcobockelbrink.kubepulse.core.watch.faceSchedule
import io.github.marcobockelbrink.kubepulse.wear.face.FaceMemory
import kotlinx.coroutines.CoroutineStart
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
 * @param reloadFace lädt das Zifferblatt neu; kommt nur, wenn dort etwas anderes stünde ([FaceMemory.request]).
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

    private val mutableOutdated = MutableStateFlow(false)

    /** Ein Handy ist verbunden, aber seine App spricht noch nicht mit der Uhr. Zählt nur, solange nichts da ist. */
    val phoneOutdated: StateFlow<Boolean> = mutableOutdated.asStateFlow()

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

    // Nur unter [showing]:
    private var asked: Instant? = null
    private var faceAsked: Instant? = null

    /** Die App ist zu sehen. */
    fun opened() {
        mayAsk = true
        mayReread = true
    }

    /** Neues Paket: speichern, dann bestätigen, dann das Zifferblatt neu laden. Unbekanntes ändert nichts und wird nicht bestätigt. */
    suspend fun received(json: String) {
        val saved = try {
            store.accept(json)
        } catch (_: IOException) {
            mayReread = true // Ablage gesperrt oder gestört: Das Paket bleibt in der Data Layer.
            return
        } ?: return // [mayReread] bleibt: Es kann einem anderen Paket gelten.
        show(face = false)
        if (saved.isNew) arrived.trySend(Unit)
        coroutineScope {
            // Vor dem Zifferblatt: Ein Fehler beim Neuladen darf die Bestätigung nicht verhindern, sonst käme das Paket immer
            // wieder. Hängen die Play-Dienste, wartet es aber nicht darauf.
            val ack = launch(start = CoroutineStart.UNDISPATCHED) { phone.ack(saved.epoch, saved.seq) }
            withTimeoutOrNull(ACK_FIRST_MS) { ack.join() }
            show(face = true)
        }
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
        mutableOutdated.value = nothingYet() && phone.appMissing()
    }

    private suspend fun nothingYet() = store.content(fetching = false).source == WatchContent.Source.NOTHING

    /** Eine Antwort des Relays kam erst, als das Zifferblatt schon geladen war: Ist jetzt etwas anderes zu sehen, einmal neu laden. */
    suspend fun checkFace() = show(face = true)

    /**
     * Das Zifferblatt hat nichts zu zeigen, und vielleicht öffnet niemand die App: nach einem verpassten Paket sehen, sonst das
     * Handy bitten. Höchstens einmal je Stunde und Prozess.
     */
    suspend fun faceFoundNothing() {
        val due = showing.withLock {
            val now = clock.instant()
            !within(faceAsked, FACE_ASKS_AFTER, now).also { if (!it) faceAsked = now }
        }
        if (!due) return
        opened()
        askPhone()
    }

    /** „Auf dem Handy zeigen“. */
    suspend fun open(id: UUID): OpenResult = phone.open(id)

    private suspend fun show(face: Boolean) = showing.withLock {
        val next = store.content(fetching = false)
        mutableContent.value = next
        // Ablage gesperrt: Auch das Zifferblatt könnte nichts lesen und verlöre nur, was es noch zeigt.
        if (face && next.source != WatchContent.Source.UNREADABLE) {
            val now = clock.instant()
            if (shown.request(faceSchedule(next, now), now)) reloadFace()
        }
    }

    /** Nichts da: einmal je Öffnen und höchstens einmal je Minute das Handy fragen. */
    private suspend fun askNow(): Boolean = showing.withLock {
        val now = clock.instant()
        if (!mayAsk || within(asked, REFRESH_AFTER, now) || !nothingYet()) return@withLock false
        mayAsk = false
        asked = now
        true
    }

    private companion object {
        val REFRESH_AFTER: Duration = Duration.ofMinutes(1)
        const val ACK_FIRST_MS = 1_000L
        val FACE_ASKS_AFTER: Duration = Duration.ofHours(1)

        /** Ein Zeitpunkt in der Zukunft (Uhr zurückgestellt) zählt nicht. */
        fun within(t: Instant?, span: Duration, now: Instant): Boolean =
            t != null && Duration.between(t, now).let { !it.isNegative && it < span }
    }
}
