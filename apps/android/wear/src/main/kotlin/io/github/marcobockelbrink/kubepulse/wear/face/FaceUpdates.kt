package io.github.marcobockelbrink.kubepulse.wear.face

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.withTimeoutOrNull

/**
 * Bittet das System, das Zifferblatt neu zu laden, und weiß, was davon noch aussteht.
 *
 * @param direct ab Android 16: Die Bibliothek fragt [StatusComplicationService] dann aus unserem eigenen Prozess und gibt
 *   das Ergebnis selbst weiter. Lief der Prozess nur für ein Paket an, darf er vorher nicht enden, siehe [settle].
 *   Davor holt das System die Daten und hält den Prozess so lange selbst.
 */
class FaceUpdates(private val direct: Boolean, private val request: () -> Unit) {
    /** [asked]: Bitten bisher, [done]: so viele davon sind erledigt, [loading]: Plätze, die gerade laden. */
    private data class State(val asked: Int = 0, val done: Int = 0, val loading: Int = 0) {
        val idle get() = done >= asked && loading == 0
    }

    private val state = MutableStateFlow(State())

    /**
     * Scheitert die Bitte gleich, etwa weil dem System Klassen fehlen, bleibt es vorerst beim Alten; das Paket selbst ist davon
     * nicht betroffen. Fehler, die erst danach in der Bibliothek auftreten, fängt [FaceCrashGuard].
     */
    fun reload() {
        if (direct) state.update { it.copy(asked = it.asked + 1) }
        try {
            request()
        } catch (e: CancellationException) {
            failed()
            throw e
        } catch (_: Exception) {
            failed()
        } catch (_: LinkageError) {
            failed()
        }
    }

    /** Auf diese Bitten folgt nichts mehr. */
    fun failed() = closed(state.value.asked)

    /** Der Dienst startet oder lädt: Alle Bitten bis zur genannten gehören zu ihm. */
    fun opened(): Int = state.value.asked

    /** Der Dienst, der bis zur Bitte [upTo] zuständig war, endet. Die Bibliothek startet und beendet ihn auch, wenn kein Zifferblatt uns zeigt. */
    fun closed(upTo: Int) = state.update { it.copy(done = maxOf(it.done, upTo)) }

    /** Ein Platz lädt; mehrere laden nebeneinander. */
    suspend fun <T> loading(block: suspend () -> T): T {
        state.update { it.copy(loading = it.loading + 1) }
        try {
            return block()
        } finally {
            state.update { it.copy(loading = it.loading - 1) }
        }
    }

    /** Wartet, bis alles Bestellte fertig ist, höchstens [SETTLE_MS]. */
    suspend fun settle() {
        withTimeoutOrNull(SETTLE_MS) { state.first { it.idle } } ?: failed()
    }

    private companion object {
        /** Etwas mehr, als der Dienst auf den Relay wartet. */
        const val SETTLE_MS = 10_000L
    }
}
