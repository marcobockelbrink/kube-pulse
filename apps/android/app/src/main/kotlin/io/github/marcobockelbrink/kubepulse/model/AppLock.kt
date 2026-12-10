package io.github.marcobockelbrink.kubepulse.model

import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** Wofür die Sperre nach Fingerabdruck, Gesicht oder Displaysperre fragt (Text im Dialog). */
enum class LockReason { UNLOCK, DISABLE }

/** Gespeicherter Schalter der App-Sperre (blockierend, nur auf dem IO-Dispatcher aufgerufen). */
interface LockSettings {
    fun load(): Boolean
    fun save(enabled: Boolean)
}

/**
 * App-Sperre wie iOS (`lockEnabled`/`isLocked`, Face ID → BiometricPrompt mit Displaysperre als Ausweich):
 *
 * - Voreinstellung an. Gesperrt beim Öffnen der App und nach mindestens [GRACE_MILLIS] im Hintergrund
 *   (früheste Hintergrund-Meldung zählt, im Zweifel sperren).
 * - Ausschalten nur nach erfolgreicher Abfrage, Einschalten ohne.
 * - Ohne eingerichtete Displaysperre ([canAuthenticate] `false`) wird nie gesperrt (sonst käme niemand mehr hinein).
 * - Bis der Schalter gelesen ist ([ready] `false`), zeigt die Oberfläche nichts vom Inhalt.
 *
 * @param elapsedMillis monotone Zeit inkl. Tiefschlaf (`SystemClock.elapsedRealtime`).
 */
class AppLock(
    private val settings: LockSettings,
    private val canAuthenticate: () -> Boolean,
    private val elapsedMillis: () -> Long,
    private val scope: CoroutineScope,
    private val io: CoroutineDispatcher,
) {
    private val mutableReady = MutableStateFlow(false)
    private val mutableEnabled = MutableStateFlow(true)
    private val mutableLocked = MutableStateFlow(false)
    private val mutableAvailable = MutableStateFlow(false)

    val ready: StateFlow<Boolean> = mutableReady.asStateFlow()
    val enabled: StateFlow<Boolean> = mutableEnabled.asStateFlow()
    val isLocked: StateFlow<Boolean> = mutableLocked.asStateFlow()

    /** Eine Displaysperre ist eingerichtet (sonst lässt sich die Sperre nicht nutzen). */
    val available: StateFlow<Boolean> = mutableAvailable.asStateFlow()

    private var backgroundedAt: Long? = null
    private var asking = false

    private val loaded: Job = scope.launch {
        // Unlesbare Einstellung: sperren (im Zweifel sicher), sofern eine Displaysperre da ist.
        val (on, possible) = withContext(io) { (runCatching { settings.load() }.getOrDefault(true)) to canAuthenticate() }
        mutableEnabled.value = on
        mutableAvailable.value = possible
        mutableLocked.value = on && possible
        mutableReady.value = true
    }

    /** App im Hintergrund; gesperrt wird erst beim Zurückkommen. */
    fun onBackground() {
        if (backgroundedAt == null) backgroundedAt = elapsedMillis()
    }

    /** App im Vordergrund: nach Ablauf der Karenzzeit sperren. */
    fun onForeground(): Job = scope.launch {
        loaded.join()
        val since = backgroundedAt ?: return@launch
        backgroundedAt = null
        // Displaysperre kann inzwischen ein- oder ausgeschaltet worden sein.
        val possible = withContext(io) { canAuthenticate() }
        mutableAvailable.value = possible
        if (!mutableEnabled.value || elapsedMillis() - since < GRACE_MILLIS) return@launch
        if (possible) mutableLocked.value = true
    }

    /** Fragt nach Fingerabdruck, Gesicht oder Displaysperre; entsperrt nur bei Erfolg. */
    fun unlock(authenticate: suspend (LockReason) -> Boolean): Job = scope.launch {
        loaded.join()
        if (!mutableLocked.value || asking) return@launch
        asking = true
        try {
            if (authenticate(LockReason.UNLOCK)) mutableLocked.value = false
        } finally {
            asking = false
        }
    }

    /** Einschalten sofort; Ausschalten erst nach erfolgreicher Abfrage. */
    fun setEnabled(on: Boolean, authenticate: suspend (LockReason) -> Boolean): Job = scope.launch {
        loaded.join()
        if (on == mutableEnabled.value) return@launch
        if (!on && !authenticate(LockReason.DISABLE)) return@launch
        try {
            withContext(io) { settings.save(on) }
        } catch (e: kotlinx.coroutines.CancellationException) {
            throw e
        } catch (_: Exception) {
            return@launch // nicht gespeichert: Schalter bleibt, wie er war
        }
        mutableEnabled.value = on
        if (!on) mutableLocked.value = false
    }

    companion object {
        /** Wie iOS `lockGracePeriod`: 5 Minuten. */
        const val GRACE_MILLIS = 5 * 60_000L
    }
}
