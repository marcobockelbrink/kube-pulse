package io.github.marcobockelbrink.kubepulse.model

import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/**
 * Baut ein Objekt mit blockierendem Aufbau (Ablage-Pfad mit `mkdir`, OkHttp/TLS, Keystore-Hüllen) auf [io]
 * statt auf dem Main-Thread.
 *
 * - [value] ist `null`, bis es fertig ist.
 * - [whenReady] (nur vom Thread von [scope] aufrufen) führt sofort aus oder merkt sich die Aktion und holt
 *   sie in der Reihenfolge der Aufrufe nach (z. B. Vorder-/Hintergrund vor dem Fertigwerden).
 */
class ModelHost<T : Any>(scope: CoroutineScope, io: CoroutineDispatcher, build: () -> T) {
    private val state = MutableStateFlow<T?>(null)
    val value: StateFlow<T?> = state.asStateFlow()
    private val queued = mutableListOf<(T) -> Unit>()

    init {
        scope.launch {
            val built = withContext(io) { build() }
            state.value = built
            queued.forEach { it(built) }
            queued.clear()
        }
    }

    fun whenReady(action: (T) -> Unit) {
        val built = state.value
        if (built != null) action(built) else queued += action
    }
}
