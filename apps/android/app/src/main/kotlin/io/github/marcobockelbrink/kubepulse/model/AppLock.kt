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

/** Ob sich die App sperren lässt: Displaysperre da, sicher keine, oder unklar (Fehler, Hardware gerade weg). */
enum class ScreenLock { AVAILABLE, NO_SCREEN_LOCK, UNKNOWN }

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
 * - Nur wenn sicher keine Displaysperre eingerichtet ist ([ScreenLock.NO_SCREEN_LOCK]), wird nie gesperrt
 *   (sonst käme niemand mehr hinein). Eine unklare Antwort ([ScreenLock.UNKNOWN], Fehler) lässt die Sperre,
 *   wie sie ist; die Abfrage läuft dann wie sonst.
 * - Bis der Schalter gelesen ist ([ready] `false`), zeigt die Oberfläche nichts vom Inhalt.
 *
 * @param elapsedMillis monotone Zeit inkl. Tiefschlaf (`SystemClock.elapsedRealtime`).
 */
class AppLock(
    private val settings: LockSettings,
    private val screenLock: () -> ScreenLock,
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

    /** Eine Displaysperre ist sicher eingerichtet (nur dann lässt sich die Sperre einschalten). */
    val available: StateFlow<Boolean> = mutableAvailable.asStateFlow()

    private var backgroundedAt: Long? = null
    private var asking = false

    /** Zuletzt bekannte Antwort; nur [ScreenLock.NO_SCREEN_LOCK] darf eine Sperre lösen oder auslassen. */
    private var lastScreenLock = ScreenLock.UNKNOWN

    private val loaded: Job = scope.launch {
        // Unlesbare Einstellung: an (im Zweifel sicher).
        val (on, status) = withContext(io) { (runCatching { settings.load() }.getOrDefault(true)) to checkScreenLock() }
        apply(status)
        mutableEnabled.value = on
        mutableLocked.value = on && status != ScreenLock.NO_SCREEN_LOCK
        mutableReady.value = true
    }

    /** Fehler beim Nachsehen zählen als unklar (nie als „keine Displaysperre“). */
    private fun checkScreenLock(): ScreenLock = try {
        screenLock()
    } catch (e: kotlinx.coroutines.CancellationException) {
        throw e
    } catch (_: Exception) {
        ScreenLock.UNKNOWN
    }

    private fun apply(status: ScreenLock) {
        lastScreenLock = status
        mutableAvailable.value = status == ScreenLock.AVAILABLE
    }

    /** App im Hintergrund; gesperrt wird erst beim Zurückkommen. */
    fun onBackground() {
        if (backgroundedAt == null) backgroundedAt = elapsedMillis()
    }

    /**
     * App im Vordergrund: nach Ablauf der Karenzzeit sperren – synchron, bevor das erste Bild entsteht
     * (wie iOS `sceneBecameActive`). Entschieden wird mit der zuletzt bekannten Displaysperre; die Prüfung
     * auf IO danach entsperrt nur, wenn inzwischen keine Displaysperre mehr eingerichtet ist.
     */
    fun onForeground(): Job {
        val since = backgroundedAt
        backgroundedAt = null
        val due = since != null && elapsedMillis() - since >= GRACE_MILLIS
        if (due && loaded.isCompleted && mutableEnabled.value && lastScreenLock != ScreenLock.NO_SCREEN_LOCK) mutableLocked.value = true
        return scope.launch {
            loaded.join()
            if (since == null) return@launch
            // Displaysperre kann inzwischen ein- oder ausgeschaltet worden sein.
            val status = withContext(io) { checkScreenLock() }
            apply(status)
            when (status) {
                // Sicher keine Displaysperre: sonst käme niemand mehr hinein (wie iOS ohne Gerätecode).
                ScreenLock.NO_SCREEN_LOCK -> mutableLocked.value = false
                // Unklar oder vorhanden: sperren, falls fällig; eine bestehende Sperre bleibt in jedem Fall.
                ScreenLock.AVAILABLE, ScreenLock.UNKNOWN -> if (due && mutableEnabled.value) mutableLocked.value = true
            }
        }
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
