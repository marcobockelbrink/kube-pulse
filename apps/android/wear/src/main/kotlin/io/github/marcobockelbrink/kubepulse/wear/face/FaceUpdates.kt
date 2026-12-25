package io.github.marcobockelbrink.kubepulse.wear.face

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

    fun reload() {
        running.value = direct
        request()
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
