package io.github.marcobockelbrink.kubepulse

import androidx.fragment.app.FragmentActivity
import io.github.marcobockelbrink.kubepulse.model.AppLock
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.LockReason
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
