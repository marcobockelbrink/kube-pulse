package io.github.marcobockelbrink.kubepulse.wear.face

/**
 * Lässt die App weiterlaufen, wenn das Neuladen in der Bibliothek scheitert. Ab Android 16 fragt sie (1.3.0) in einer eigenen
 * Coroutine ohne Auffangnetz nach den aktiven Plätzen und bindet unseren Dienst; jeder Fehler dort beendete den Prozess, und das
 * bei jedem Paket wieder. Entfernen, sobald die Bibliothek diese Fehler selbst fängt.
 *
 * Erkannt wird nur, was abseits von [main] auftritt und im Verlauf oder in dessen Ursachen die Bibliothek nennt (die Namen hält
 * `proguard-rules.pro`) oder den Verbindungsabbruch zum Uhr-Dienst: Dieser Fehler entsteht im System, ohne die Bibliothek im
 * Verlauf. Alles andere geht an [previous].
 */
class FaceCrashGuard(
    private val main: Thread,
    private val previous: Thread.UncaughtExceptionHandler?,
    private val failed: () -> Unit,
) : Thread.UncaughtExceptionHandler {
    override fun uncaughtException(t: Thread, e: Throwable) {
        if (t !== main && fromReload(e)) failed() else previous?.uncaughtException(t, e)
    }

    private fun fromReload(e: Throwable): Boolean {
        val chain = generateSequence(e) { it.cause }.take(MAX_CAUSES).toList()
        return chain.none { it is VirtualMachineError } &&
            chain.any { x -> x.stackTrace.any { f -> f.className.startsWith(LIBRARY) || f.className == SYSTEM_DIED } }
    }

    private companion object {
        /** `…UpdateRequesterImpl` und, was nur sie benutzt (`WearSdkComplicationsApi`); im selben Paket liegt sonst nur unser Dienst, der auf [main] läuft. */
        const val LIBRARY = "androidx.wear.watchface.complications.datasource."

        /** Meldet laufenden Fragen, dass der Uhr-Dienst weg ist. */
        const val SYSTEM_DIED = "com.google.wear.services.manager.WearServiceManager\$1"
        const val MAX_CAUSES = 10
    }
}
