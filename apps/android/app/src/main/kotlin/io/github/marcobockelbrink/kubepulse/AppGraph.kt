package io.github.marcobockelbrink.kubepulse

import android.content.Context
import androidx.fragment.app.FragmentActivity
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLog
import io.github.marcobockelbrink.kubepulse.model.AppLock
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.LockReason
import io.github.marcobockelbrink.kubepulse.store.EventLogs
import kotlinx.coroutines.flow.StateFlow

/**
 * Was die `MainActivity` von der Application braucht (in Tests eine eigene Application).
 *
 * - [model] ist `null`, bis das Modell abseits von Main gebaut ist (Ablage-Pfad, TLS, Keystore).
 * - [lock] steht sofort bereit; er entscheidet beim Zurückkommen ohne Warten.
 */
interface AppGraph {
    val model: StateFlow<AppModel?>
    val lock: AppLock

    /** Abfrage für [activity] (im `onCreate` anlegen); [onResult] bekommt das Ergebnis, auch nach Neuanlegen. */
    fun prompter(activity: FragmentActivity, onResult: (Boolean) -> Unit): Prompter
}

/** Fingerabdruck/Gesicht/Displaysperre abfragen. */
interface Prompter {
    fun show(reason: LockReason)
    fun cancel()
}

/**
 * Der Verlauf dieses Prozesses (eine Instanz, Datei `filesDir/event_log.bin`). Der Graph ist in der App die
 * `Application`; die Instanz entsteht erst beim ersten Aufruf und ist nicht blockierend (gelesen wird beim
 * ersten Zugriff auf [EventLog]).
 */
fun AppGraph.eventLog(): EventLog =
    EventLogs.of((this as? Context ?: error("AppGraph ohne Context")).applicationContext)
