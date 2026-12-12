package io.github.marcobockelbrink.kubepulse.core.watch

import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.MAX_PULSE_INTERVAL_SECONDS
import io.github.marcobockelbrink.kubepulse.core.Protocol
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.Job
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.currentCoroutineContext
import kotlinx.coroutines.delay
import kotlinx.coroutines.ensureActive
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.launch
import java.time.Clock
import kotlin.random.Random
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds
import kotlin.time.TimeMark
import kotlin.time.TimeSource

/** Puls-Strom eines Agenten (Task 8: gRPC `WatchPulse` über mTLS). */
interface PulseSource {
    /**
     * Öffnet `WatchPulse` mit [token] (`authorization: Bearer`). Fehler beim Öffnen oder im Strom als
     * [PulseSourceException]; jeder andere Fehler gilt als [PulseSourceException.Other]. Ein regulär
     * endender Flow gilt als Verbindungsende.
     */
    suspend fun open(token: String): Flow<PulseSnapshot>
}

/** Antworten des Agenten, wie [PulseWatcher] sie einordnet. */
sealed class PulseSourceException(message: String, cause: Throwable? = null) : Exception(message, cause) {
    /** Token fehlt, ist abgelaufen oder nicht gebunden: einmal erzwungen erneuern. */
    class Unauthenticated : PulseSourceException("agent: unauthenticated")

    /**
     * RBAC oder Identität passt nicht: nicht berechtigt, keine Neuversuche. [reason] ist die Meldung des
     * Agenten (z. B. `revoked`, `access_denied`), genau verglichen; nie anzeigen.
     */
    class PermissionDenied(val reason: String? = null) : PulseSourceException("agent: permission denied")

    /** Der Agent lehnt diese App als zu alt ab (`FAILED_PRECONDITION` `app_too_old`, Metadatum `min_app_level`). */
    class AppTooOld(val minAppLevel: Int) : PulseSourceException("agent: app too old")

    /** Alles andere (Netz, Handshake, `Unavailable`, `ResourceExhausted`): Neuversuch mit Backoff. */
    class Other(cause: Throwable? = null) : PulseSourceException("agent: unavailable", cause)
}

/**
 * Der Geräteschlüssel des Issuers ist weg oder unbrauchbar (Keystore geleert, Schlüssel dauerhaft
 * ungültig). Die App wirft das aus dem Token-Abruf bzw. der Verbindung; [PulseWatcher] zeigt dann
 * [ClusterState.DeviceExpired], denn eine neue Anmeldung allein bindet keinen neuen Schlüssel an Kette
 * und Tokens.
 */
class DeviceKeyLost(cause: Throwable? = null) : Exception("device key lost", cause)

/**
 * Exponentieller Backoff mit Streuung: [initial], dann je Versuch doppelt, höchstens [maximum]; die
 * Streuung verschiebt um ±[jitter] (Anteil, höchstens 0,5, damit die Wartezeit nie 0 wird). An der
 * Obergrenze streut sie nur nach unten (Ergebnis nie über [maximum]).
 */
class Backoff(val initial: Duration, val maximum: Duration, jitter: Double) {
    val jitter: Double = jitter.coerceIn(0.0, 0.5)

    /**
     * Wartezeit vor dem Versuch nach [attempt] Fehlschlägen in Folge (ab 0).
     * @param random Zufallswert 0…1 (0,5 = ohne Streuung).
     */
    fun delay(attempt: Int, random: Double): Duration {
        val base = initial * (1L shl attempt.coerceIn(0, 30)).toDouble()
        val capped = minOf(base, maximum)
        val factor = 1 + jitter * (2 * random.coerceIn(0.0, 1.0) - 1)
        return minOf(capped * factor, maximum)
    }

    companion object {
        /** 1 s → 30 s, ±20 %. */
        val STANDARD = Backoff(1.seconds, 30.seconds, 0.2)
    }
}

/**
 * Beobachtet den Puls eines Clusters und hält den Zustand für die Ansicht (wie `PulseWatcher.swift`,
 * Protokoll-Notizen §4).
 *
 * - Je Versuch: [chainValid] prüfen, Token holen ([tokens]), [PulseSource.open].
 * - Bei jedem Fehler sofort [ClusterState.NoConnection] (nie das letzte Grün stehen lassen), dann
 *   Neuaufbau mit [Backoff]; zurückgesetzt nur nach mindestens einem Puls und ohne offene erzwungene
 *   Erneuerungen.
 * - Schweigt der Agent länger als [stallTimeout] (ab Versuchsbeginn bzw. letztem Puls), gilt die
 *   Verbindung als verloren (auch ohne TCP-Abbruch, z. B. Netzwechsel).
 * - [PulseSourceException.Unauthenticated] → erzwungene Erneuerung. Ohne Puls davor sofort neu
 *   verbinden, nach Pulsen mit Backoff. Budget: höchstens [MAX_FORCED_REFRESHES] erzwungene Versuche,
 *   gezählt beim Start des Versuchs; wieder voll erst nach einem Stream, der ab dem ersten Puls
 *   mindestens [STABLE_DURATION] lief ([timeSource], monoton). Budget erschöpft oder das erneuerte
 *   Token ohne Puls abgelehnt → [ClusterState.LoginRequired].
 * - [PulseSourceException.PermissionDenied] → [ClusterState.NotAuthorized]; Anmeldung weg →
 *   [ClusterState.LoginRequired]; Kette ungültig oder [DeviceKeyLost] → [ClusterState.DeviceExpired].
 * - Protokollstufe: [PulseSourceException.AppTooOld] oder ein Puls mit `minAppLevel` über [appLevel] →
 *   [ClusterState.UpdateRequired]; ein Puls mit `protocolLevel` unter [minAgentLevel] →
 *   [ClusterState.AgentTooOld] (fehlende Stufe 0 zählt als 1). Ein solcher Puls wird nie [ClusterState.Live].
 * - Diese Zustände beenden die Versuche bis zum nächsten [start].
 * - Nur der aktuelle Lauf (Generation) setzt den Zustand; nach [stop]/[start] ändert ein alter Lauf
 *   nichts mehr. Die Schleife läuft in [scope] und endet mit ihm.
 * - `receivedAt` ist die lokale Empfangszeit ([clock]). Es wird nichts protokolliert.
 */
class PulseWatcher(
    private val source: PulseSource,
    private val tokens: suspend (force: Boolean) -> String,
    private val chainValid: suspend () -> Boolean,
    private val scope: CoroutineScope,
    private val clock: Clock = Clock.systemUTC(),
    private val random: Random = Random.Default,
    private val timeSource: TimeSource = TimeSource.Monotonic,
    private val backoff: Backoff = Backoff.STANDARD,
    private val appLevel: Int = Protocol.LEVEL,
    private val minAgentLevel: Int = Protocol.MIN_AGENT_LEVEL,
    /** Eingeladenes Gerät: kein Token, also nie Anmeldung oder Token-Erneuerung (siehe [classifyInvite]). */
    private val invite: Boolean = false,
) {
    private val mutableState = MutableStateFlow<ClusterState>(ClusterState.NoConnection)

    /** Aktueller Zustand; gleiche Zustände hintereinander werden nicht wiederholt. */
    val state: StateFlow<ClusterState> = mutableState.asStateFlow()

    private val lock = Any()
    private var generation = 0
    private var job: Job? = null

    /** Startet (bzw. erneuert) die Beobachtung. */
    fun start() {
        val next = synchronized(lock) {
            job?.cancel()
            val gen = ++generation
            scope.launch(start = CoroutineStart.LAZY) { run(gen) }.also { job = it }
        }
        next.start()
    }

    /** Beendet die Beobachtung. Ein [ClusterState.Live]-Zustand wird zu [ClusterState.NoConnection]. */
    fun stop() {
        synchronized(lock) {
            job?.cancel()
            job = null
            generation++
            if (mutableState.value is ClusterState.Live) mutableState.value = ClusterState.NoConnection
        }
    }

    /** Zustand setzen; `false`, wenn der Lauf veraltet ist. */
    private fun update(new: ClusterState, gen: Int): Boolean = synchronized(lock) {
        if (gen != generation) return false
        mutableState.value = new
        true
    }

    private fun isCurrent(gen: Int): Boolean = synchronized(lock) { gen == generation }

    private suspend fun run(gen: Int) {
        var failures = 0
        var forceRefresh = false
        var forcedAttempts = 0 // erzwungene Versuche seit der letzten stabilen Phase
        while (isCurrent(gen)) {
            val last = LastPulse(timeSource.markNow())
            val forced = forceRefresh
            forceRefresh = false
            if (forced) forcedAttempts++
            var resetBackoff = false
            try {
                if (!chainValid()) throw ChainInvalid()
                watch(forced, last, gen) // endet immer mit Fehler
            } catch (e: Exception) { // Errors (z. B. OutOfMemoryError) laufen durch
                currentCoroutineContext().ensureActive() // gestoppt oder Bereich beendet
                if (!isCurrent(gen)) return
                val pulses = last.count
                val stable = last.firstAt?.let { it.elapsedNow() >= STABLE_DURATION } ?: false
                if (stable) forcedAttempts = 0
                when (val outcome = if (invite) classifyInvite(e, appLevel) else classify(e, appLevel)) {
                    is Outcome.Stop -> {
                        update(outcome.state, gen)
                        return
                    }
                    Outcome.TokenRejected -> {
                        if ((forced && pulses == 0) || forcedAttempts >= MAX_FORCED_REFRESHES) {
                            // Erneuertes Token sofort abgelehnt oder Budget erschöpft.
                            update(ClusterState.LoginRequired, gen)
                            return
                        }
                        if (!update(ClusterState.NoConnection, gen)) return
                        forceRefresh = true
                        // Erste Ablehnung ohne Puls: sofort mit erneuertem Token. Nach Pulsen normaler
                        // Backoff (zurückgesetzt nur nach stabiler Phase).
                        if (pulses == 0) continue
                        resetBackoff = stable
                    }
                    Outcome.NoConnection -> {
                        if (!update(ClusterState.NoConnection, gen)) return
                        // Mit offenen erzwungenen Versuchen kein Zurücksetzen (sonst ließe sich das
                        // Budget über Abbrüche statt Ablehnungen schneller verbrauchen).
                        resetBackoff = pulses > 0 && forcedAttempts == 0
                    }
                }
            }
            if (resetBackoff) failures = 0
            val wait = backoff.delay(failures, random.nextDouble())
            failures++
            delay(wait)
        }
    }

    /**
     * Token holen, Strom öffnen und lesen, bis er endet, ein Fehler kommt oder die Frist ohne Puls
     * abläuft. Endet immer mit einem Fehler.
     */
    private suspend fun watch(forced: Boolean, last: LastPulse, gen: Int): Nothing = coroutineScope {
        // Die Frist gilt ab Versuchsbeginn (auch für Token und Öffnen) und beginnt mit jedem Puls neu.
        // Läuft sie ab, scheitert dieser Bereich mit Stalled und bricht das Lesen ab.
        var stall = stallWatchdog(last)
        source.open(tokens(forced)).collect { pulse ->
            // Unverträglicher Agent: nie als Live anzeigen.
            incompatibility(pulse)?.let { throw Incompatible(it) }
            last.record(pulse.intervalSeconds, timeSource.markNow())
            stall.cancel()
            stall = stallWatchdog(last)
            if (!update(ClusterState.Live(pulse, clock.instant()), gen)) throw Superseded()
        }
        throw StreamEnded()
    }

    /** Passt der Agent laut Puls nicht zu dieser App: der Endzustand dafür, sonst `null`. */
    private fun incompatibility(pulse: PulseSnapshot): ClusterState? = when {
        pulse.effectiveProtocolLevel < minAgentLevel -> ClusterState.AgentTooOld
        pulse.effectiveMinAppLevel > appLevel -> ClusterState.UpdateRequired(pulse.effectiveMinAppLevel)
        else -> null
    }

    /** Wartet bis zur Frist und prüft danach erneut (ein Puls kann sie inzwischen verschoben haben). */
    private fun CoroutineScope.stallWatchdog(last: LastPulse): Job = launch {
        while (true) {
            val remaining = last.remaining()
            if (remaining <= Duration.ZERO) throw Stalled()
            delay(remaining)
        }
    }

    /** Zeitpunkt (monoton) und Intervall des letzten Pulses eines Versuchs. */
    private class LastPulse(@Volatile var since: TimeMark) {
        @Volatile var interval = 0
        var count = 0

        /** Zeitpunkt des ersten Pulses. */
        var firstAt: TimeMark? = null

        fun record(interval: Int, at: TimeMark) {
            since = at
            this.interval = interval
            count++
            if (firstAt == null) firstAt = at
        }

        /** Restzeit bis zur Frist ohne Puls (<= 0: abgelaufen). */
        fun remaining(): Duration = stallTimeout(interval) - since.elapsedNow()
    }

    private class ChainInvalid : Exception("device chain missing or expired")
    private class Stalled : Exception("no pulse within stall timeout")
    private class StreamEnded : Exception("stream ended")
    private class Superseded : Exception("watcher restarted")
    private class Incompatible(val state: ClusterState) : Exception("protocol level mismatch")

    internal sealed interface Outcome {
        data object NoConnection : Outcome
        data object TokenRejected : Outcome

        /** Endzustand bis zum nächsten [start]. */
        data class Stop(val state: ClusterState) : Outcome
    }

    companion object {
        /** So lange (monoton ab dem ersten Puls) muss ein Stream laufen, damit das Budget wieder voll ist. */
        val STABLE_DURATION: Duration = 60.seconds

        /** Höchstens so viele erzwungene Erneuerungen ohne stabile Phase dazwischen. */
        const val MAX_FORCED_REFRESHES = 2

        private const val DEFAULT_INTERVAL_SECONDS = 30

        /** Frist ohne Puls: 2 × Intervall + 10 s (Intervall <= 0 zählt wie 30 s, höchstens 300 s). */
        fun stallTimeout(intervalSeconds: Int): Duration {
            val i = if (intervalSeconds > 0) minOf(intervalSeconds, MAX_PULSE_INTERVAL_SECONDS) else DEFAULT_INTERVAL_SECONDS
            return (2L * i + 10).seconds
        }

        internal fun classify(error: Throwable, appLevel: Int = Protocol.LEVEL): Outcome = when (error) {
            is Incompatible -> Outcome.Stop(error.state)
            // Fehlt die verlangte Stufe, liegt sie jedenfalls über der eigenen.
            is PulseSourceException.AppTooOld ->
                Outcome.Stop(ClusterState.UpdateRequired(maxOf(error.minAppLevel, appLevel + 1)))
            is ChainInvalid, is DeviceKeyLost -> Outcome.Stop(ClusterState.DeviceExpired)
            is PulseSourceException.Unauthenticated -> Outcome.TokenRejected
            is PulseSourceException.PermissionDenied -> Outcome.Stop(ClusterState.NotAuthorized)
            // Sitzung weg (TokenManager meldet das als LoginRequired) oder ein gebundener Issuer liefert
            // plötzlich ungebundene Tokens: neu anmelden. Netz- und Dienstfehler: später erneut.
            is OidcException ->
                if (error is OidcException.NotSenderConstrained || error.endsSession) {
                    Outcome.Stop(ClusterState.LoginRequired)
                } else {
                    Outcome.NoConnection
                }
            else -> Outcome.NoConnection
        }

        /**
         * Eingeladenes Gerät (wie iOS `classifyInvite`): `PERMISSION_DENIED` `revoked` → [ClusterState.AccessRevoked]
         * (endgültig bis zum nächsten Start); `access_denied` und andere Ablehnungen → [ClusterState.NotAuthorized]
         * (nicht endgültig); `UNAUTHENTICATED` wird nie [ClusterState.LoginRequired], sondern bleibt „keine
         * Verbindung“ mit Backoff (es gibt kein Token); Kette ungültig → [ClusterState.DeviceExpired].
         */
        internal fun classifyInvite(error: Throwable, appLevel: Int = Protocol.LEVEL): Outcome = when (error) {
            is Incompatible -> Outcome.Stop(error.state)
            is PulseSourceException.AppTooOld ->
                Outcome.Stop(ClusterState.UpdateRequired(maxOf(error.minAppLevel, appLevel + 1)))
            is ChainInvalid, is DeviceKeyLost -> Outcome.Stop(ClusterState.DeviceExpired)
            is PulseSourceException.PermissionDenied ->
                Outcome.Stop(if (error.reason == REVOKED) ClusterState.AccessRevoked else ClusterState.NotAuthorized)
            // Unauthenticated, Netz, Dienst, alles andere: kein Token zu erneuern, also Neuversuch mit Backoff.
            else -> Outcome.NoConnection
        }

        /** Meldung des Agenten für ein entzogenes Gerät (genau verglichen). */
        const val REVOKED = "revoked"
    }
}
