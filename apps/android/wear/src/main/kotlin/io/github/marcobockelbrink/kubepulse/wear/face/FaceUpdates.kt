package io.github.marcobockelbrink.kubepulse.wear.face

import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.withTimeoutOrNull

/**
 * Bittet das System, das Zifferblatt neu zu laden.
 *
 * @param direct ab Android 16: Die Bibliothek fragt [StatusComplicationService] dann aus unserem eigenen Prozess und gibt
 *   das Ergebnis selbst weiter. Lief der Prozess nur für ein Paket an, darf er vorher nicht enden, siehe [settle].
 *   Davor holt das System die Daten und hält den Prozess so lange selbst.
 */
class FaceUpdates(private val direct: Boolean, private val request: () -> Unit) {
    private val running = MutableStateFlow(false)

    /**
     * Scheitert die Bitte gleich, etwa weil dem System Klassen fehlen, bleibt es beim nächsten Laden durch das System; das Paket
     * selbst ist davon nicht betroffen. Nicht abzufangen ist der Weg danach: Ab Android 16 fragt die Bibliothek (1.3.0) in einer
     * eigenen Coroutine nach den aktiven Plätzen (`getActiveConfigs`), und ein Fehler dort beendet den Prozess.
     */
    fun reload() {
        running.value = direct
        try {
            request()
        } catch (e: CancellationException) {
            finished()
            throw e
        } catch (_: Exception) {
            finished()
        } catch (_: LinkageError) {
            finished()
        }
    }

    /** Der Dienst ist fertig. Die Bibliothek startet und beendet ihn auch, wenn kein Zifferblatt uns zeigt. */
    fun finished() {
        running.value = false
    }

    /** Wartet, bis ein bestelltes Neuladen fertig ist, höchstens [SETTLE_MS]. */
    suspend fun settle() {
        withTimeoutOrNull(SETTLE_MS) { running.first { !it } }
        running.value = false
    }

    private companion object {
        /** Etwas mehr, als der Dienst auf den Relay wartet. */
        const val SETTLE_MS = 10_000L
    }
}
