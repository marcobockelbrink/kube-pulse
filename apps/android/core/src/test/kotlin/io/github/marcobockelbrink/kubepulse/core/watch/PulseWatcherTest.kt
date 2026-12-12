package io.github.marcobockelbrink.kubepulse.core.watch

import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.light
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcException
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.FlowCollector
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.flow.onCompletion
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Clock
import java.time.Instant
import java.time.ZoneOffset
import kotlin.random.Random
import kotlin.time.Duration
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds

/** Zufall mit festem Wert (0,5 = ohne Streuung). */
internal class FixedRandom(private val value: Double) : Random() {
    override fun nextBits(bitCount: Int): Int = 0
    override fun nextDouble(): Double = value
}

/** Wanduhr auf der virtuellen Zeit des Tests. */
@OptIn(ExperimentalCoroutinesApi::class)
internal fun TestScope.virtualClock(start: Instant = Instant.ofEpochSecond(1_800_000_000)): Clock = object : Clock() {
    override fun getZone() = ZoneOffset.UTC
    override fun withZone(zone: java.time.ZoneId?) = this
    override fun instant(): Instant = start.plusMillis(testScheduler.currentTime)
}

internal fun pulse(status: PulseStatus, interval: Int = 30) = PulseSnapshot(status = status, intervalSeconds = interval)

/**
 * Agent-Attrappe: je Verbindung ein Skript (das letzte wiederholt sich, mit [cycle] reihum).
 * Pulse kommen nach den Abständen [Script.gaps]; danach [Script.end] (null = Stream endet regulär),
 * oder der Stream bleibt offen ([Script.hold]).
 */
internal class ScriptedSource(
    private val scripts: List<Script>,
    private val cycle: Boolean = false,
    private val now: () -> Long = { 0 },
) : PulseSource {
    data class Script(
        val gaps: List<Duration> = emptyList(),
        val end: Throwable? = PulseSourceException.Unauthenticated(),
        val hold: Boolean = false,
        val pulses: List<PulseSnapshot> = emptyList(),
        /** Ablehnung schon beim Öffnen. */
        val reject: Throwable? = null,
    )

    val tokens = mutableListOf<String>()
    val openedAt = mutableListOf<Long>()

    /** Anzahl der Ströme, die von außen abgebrochen wurden (stop(), neues start(), Frist). */
    var cancelled = 0

    override suspend fun open(token: String): Flow<PulseSnapshot> {
        val i = tokens.size
        tokens += token
        openedAt += now()
        val s = if (cycle) scripts[i % scripts.size] else scripts[minOf(i, scripts.size - 1)]
        s.reject?.let { throw it }
        return flow {
            s.gaps.forEachIndexed { n, gap ->
                delay(gap)
                emit(s.pulses.getOrElse(n) { pulse(PulseStatus.GREEN) })
            }
            if (s.hold) awaitCancellation()
            s.end?.let { throw it }
        }.onCompletion { cause -> if (cause is CancellationException) cancelled++ }
    }
}

@OptIn(ExperimentalCoroutinesApi::class)
class PulseWatcherTest {
    private val green = ScriptedSource.Script(gaps = listOf(Duration.ZERO), hold = true)

    private class Harness(
        val watcher: PulseWatcher,
        val source: ScriptedSource,
        val seen: MutableList<ClusterState>,
        val forced: MutableList<Boolean>,
    )

    private fun TestScope.harness(
        source: ScriptedSource,
        tokens: (suspend (Boolean) -> String)? = null,
        chainValid: () -> Boolean = { true },
        scope: CoroutineScope = backgroundScope,
        backoff: Backoff = Backoff(1.seconds, 30.seconds, 0.0),
    ): Harness {
        val forced = mutableListOf<Boolean>()
        val watcher = PulseWatcher(
            source = source,
            tokens = tokens ?: { force -> forced += force; "tok" },
            chainValid = { chainValid() },
            scope = scope,
            clock = virtualClock(),
            random = FixedRandom(0.5),
            timeSource = testScheduler.timeSource,
            backoff = backoff,
        )
        val seen = mutableListOf<ClusterState>()
        backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { watcher.state.toList(seen) }
        return Harness(watcher, source, seen, forced)
    }

    private fun TestScope.source(vararg scripts: ScriptedSource.Script, cycle: Boolean = false) =
        ScriptedSource(scripts.toList(), cycle) { testScheduler.currentTime }

    private fun kinds(states: List<ClusterState>) = states.map {
        when (it) {
            is ClusterState.Live -> "live"
            ClusterState.NoConnection -> "none"
            else -> "other"
        }
    }

    // MARK: Verbindung, Abbruch, Neuaufbau

    @Test
    fun reconnectsAfterStreamFailure() = runTest {
        val yellow = pulse(PulseStatus.YELLOW)
        val src = source(
            ScriptedSource.Script(
                gaps = listOf(Duration.ZERO, 1.seconds), pulses = listOf(pulse(PulseStatus.GREEN), yellow),
                end = PulseSourceException.Other(),
            ),
            ScriptedSource.Script(gaps = listOf(Duration.ZERO), pulses = listOf(pulse(PulseStatus.RED)), hold = true),
        )
        val h = harness(src)
        h.watcher.start()
        runCurrent()
        advanceTimeBy(1.seconds)
        runCurrent()
        // Zwei Pulse, dann Abbruch → sofort .NoConnection (nie das letzte Grün stehen lassen).
        assertEquals(listOf("none", "live", "live", "none"), kinds(h.seen))
        assertEquals(
            listOf(PulseStatus.GREEN, PulseStatus.YELLOW),
            h.seen.filterIsInstance<ClusterState.Live>().map { it.pulse.status },
        )
        assertEquals(Light.GREY, light(h.watcher.state.value, virtualClock().instant()))

        // Nach dem Backoff (1 s) wieder live; receivedAt ist die lokale Empfangszeit.
        advanceTimeBy(1.seconds)
        runCurrent()
        val back = h.watcher.state.value as ClusterState.Live
        assertEquals(PulseStatus.RED, back.pulse.status)
        assertEquals(virtualClock().instant(), back.receivedAt)
        h.watcher.stop()
    }

    @Test
    fun endOfStreamIsNoConnectionThenRetries() = runTest {
        val src = source(ScriptedSource.Script(gaps = listOf(Duration.ZERO), end = null))
        var n = 0
        val h = harness(src, tokens = { n += 1; "tok-$n" })
        h.watcher.start()
        advanceTimeBy(1500.milliseconds)
        runCurrent()
        h.watcher.stop()
        // Nach jedem Ende sofort grau, dann neuer Aufbau mit frischem Token je Verbindung.
        assertEquals(listOf("none", "live", "none", "live"), kinds(h.seen).take(4))
        assertEquals(listOf("tok-1", "tok-2"), src.tokens.take(2))
    }

    @Test
    fun loginRequiredStopsRetrying() = runTest {
        val src = source(green)
        var tokenCalls = 0
        val h = harness(src, tokens = { tokenCalls += 1; throw OidcException.LoginRequired() })
        h.watcher.start()
        runCurrent()
        assertEquals(ClusterState.LoginRequired, h.watcher.state.value)
        advanceTimeBy(10.minutes) // weit mehr als mehrere Backoff-Runden
        runCurrent()
        assertEquals("nach LoginRequired keine weiteren Versuche", 1, tokenCalls)
        assertEquals(ClusterState.LoginRequired, h.watcher.state.value)
        assertTrue(src.tokens.isEmpty())

        // start() versucht es erneut.
        h.watcher.start()
        runCurrent()
        assertEquals(2, tokenCalls)
        h.watcher.stop()
    }

    @Test
    fun refreshNetworkErrorIsNoConnectionWithRetries() = runTest {
        val src = source(green)
        var tokenCalls = 0
        val h = harness(src, tokens = { tokenCalls += 1; throw OidcException.Network(java.io.IOException("offline")) })
        h.watcher.start()
        runCurrent()
        assertEquals(ClusterState.NoConnection, h.watcher.state.value)
        advanceTimeBy(3500.milliseconds) // Versuche bei 0, 1, 3 s
        runCurrent()
        assertEquals(3, tokenCalls)
        h.watcher.stop()
    }

    @Test
    fun lostDeviceKeyFromTokensMeansDeviceExpired() = runTest {
        // Geräteschlüssel weg (Keystore geleert, Schlüssel ungültig): Anmelden allein hilft nicht, das
        // Gerät muss neu registriert werden. Keine Neuversuche bis zum nächsten start().
        val src = source(green)
        var tokenCalls = 0
        val h = harness(src, tokens = { tokenCalls += 1; throw DeviceKeyLost(java.security.UnrecoverableKeyException("gone")) })
        h.watcher.start()
        runCurrent()
        assertEquals(ClusterState.DeviceExpired, h.watcher.state.value)
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals(1, tokenCalls)
        assertTrue(src.tokens.isEmpty())
        h.watcher.stop()
    }

    @Test
    fun invalidChainMeansDeviceExpired() = runTest {
        val src = source(green)
        var checks = 0
        val h = harness(src, chainValid = { checks += 1; false })
        h.watcher.start()
        runCurrent()
        assertEquals(ClusterState.DeviceExpired, h.watcher.state.value)
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals(1, checks)
        assertTrue("ohne gültige Kette keine Verbindung", src.tokens.isEmpty())
        assertTrue(h.forced.isEmpty())
        h.watcher.stop()
    }

    @Test
    fun silentStreamTurnsGreyAfterStallTimeout() = runTest {
        // Agent sendet einen Puls und schweigt dann (z. B. Netz weg ohne RST): nach 2 × 15 s + 10 s grau.
        val src = source(ScriptedSource.Script(gaps = listOf(Duration.ZERO), pulses = listOf(pulse(PulseStatus.GREEN, 15)), hold = true))
        val h = harness(src, backoff = Backoff(10.seconds, 10.seconds, 0.0))
        h.watcher.start()
        runCurrent()
        advanceTimeBy(39_999.milliseconds)
        runCurrent()
        assertTrue(h.watcher.state.value is ClusterState.Live)
        advanceTimeBy(1.milliseconds)
        runCurrent()
        assertEquals(listOf("none", "live", "none"), kinds(h.seen))
        h.watcher.stop()
    }

    @Test
    fun silentConnectionWithoutPulseUsesFallbackInterval() = runTest {
        // Ohne Puls gilt Intervall 30 s: Frist 70 s ab Verbindungsbeginn, dann neuer Aufbau.
        val src = source(ScriptedSource.Script(hold = true))
        val h = harness(src, backoff = Backoff(1.seconds, 1.seconds, 0.0))
        h.watcher.start()
        advanceTimeBy(70_999.milliseconds)
        runCurrent()
        assertEquals(listOf(0L), src.openedAt)
        advanceTimeBy(1.seconds)
        runCurrent()
        assertEquals(listOf(0L, 71_000L), src.openedAt)
        h.watcher.stop()
    }

    @Test
    fun stallTimeoutIsTwiceIntervalPlusTenSeconds() {
        assertEquals(40.seconds, PulseWatcher.stallTimeout(15))
        assertEquals("Intervall <= 0 zählt wie 30 s", 70.seconds, PulseWatcher.stallTimeout(0))
        assertEquals(70.seconds, PulseWatcher.stallTimeout(-5))
        assertEquals("höchstens 300 s", 610.seconds, PulseWatcher.stallTimeout(10_000))
    }

    @Test
    fun stopCancelsOpenStream() = runTest {
        val src = source(green)
        val h = harness(src)
        h.watcher.start()
        runCurrent()
        assertEquals(0, src.cancelled)
        h.watcher.stop()
        runCurrent()
        assertEquals("stop() bricht den offenen Strom sofort ab", 1, src.cancelled)
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals("kein neuer Aufbau nach stop()", 1, src.tokens.size)
    }

    @Test
    fun secondStartCancelsOpenStream() = runTest {
        val src = source(green)
        val h = harness(src)
        h.watcher.start()
        runCurrent()
        h.watcher.start()
        runCurrent()
        assertEquals("neues start() bricht den alten Strom sofort ab", 1, src.cancelled)
        assertEquals(2, src.tokens.size)
        h.watcher.stop()
    }

    @Test
    fun tokenFinishingAfterStopDoesNotGoLive() = runTest {
        // Das Token kommt erst nach stop() (Erneuerung läuft nicht abbrechbar zu Ende), die Quelle
        // liefert sofort einen Puls: der alte Lauf darf den Zustand nicht mehr ändern.
        val src = object : PulseSource {
            override suspend fun open(token: String): Flow<PulseSnapshot> = object : Flow<PulseSnapshot> {
                // Ohne Abbruchprüfung (anders als flow {}), wie ein Strom, der schon Daten hat.
                override suspend fun collect(collector: FlowCollector<PulseSnapshot>) {
                    collector.emit(pulse(PulseStatus.GREEN))
                    awaitCancellation()
                }
            }
        }
        lateinit var watcher: PulseWatcher
        watcher = PulseWatcher(
            src,
            { withContext(NonCancellable) { delay(5.seconds) }; "tok" },
            { true }, backgroundScope, virtualClock(), FixedRandom(0.5), testScheduler.timeSource,
        )
        val seen = mutableListOf<ClusterState>()
        backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { watcher.state.toList(seen) }
        watcher.start()
        advanceTimeBy(1.seconds)
        watcher.stop()
        advanceTimeBy(10.seconds)
        runCurrent()
        assertEquals(listOf("none"), kinds(seen))
    }

    @Test
    fun stopCancelsAndDoesNotKeepGreen() = runTest {
        val h = harness(source(green))
        h.watcher.start()
        runCurrent()
        assertTrue(h.watcher.state.value is ClusterState.Live)
        h.watcher.stop()
        assertEquals(ClusterState.NoConnection, h.watcher.state.value)
    }

    @Test
    fun staleLoopNeverSetsStateAfterStop() = runTest {
        // Puls kommt erst nach 5 s; stop() davor: der alte Lauf ändert nichts mehr.
        val src = source(ScriptedSource.Script(gaps = listOf(5.seconds), hold = true))
        val h = harness(src)
        h.watcher.start()
        advanceTimeBy(1.seconds)
        h.watcher.stop()
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals(listOf("none"), kinds(h.seen))
        assertEquals(1, src.tokens.size)
    }

    @Test
    fun restartReplacesRunningLoop() = runTest {
        // Zweites start() ohne stop(): nur eine Schleife (ein Verbindungsversuch je Start).
        val src = source(ScriptedSource.Script(hold = true))
        val h = harness(src)
        h.watcher.start()
        runCurrent()
        h.watcher.start()
        runCurrent()
        assertEquals(2, src.tokens.size)
        advanceTimeBy(69.seconds)
        runCurrent()
        assertEquals("alter Lauf ist beendet", 2, src.tokens.size)
        h.watcher.stop()
    }

    // MARK: Ablehnung durch den Agenten

    @Test
    fun unauthenticatedForcesOneRefreshThenLive() = runTest {
        val forced = mutableListOf<Boolean>()
        val src = object : PulseSource {
            override suspend fun open(token: String): Flow<PulseSnapshot> {
                if (token != "fresh") throw PulseSourceException.Unauthenticated()
                return flow { emit(pulse(PulseStatus.GREEN)); awaitCancellation() }
            }
        }
        val watcher = PulseWatcher(
            src, { force -> forced += force; if (force) "fresh" else "stale" }, { true }, backgroundScope,
            virtualClock(), FixedRandom(0.5), testScheduler.timeSource, Backoff(10.seconds, 10.seconds, 0.0),
        )
        watcher.start()
        runCurrent()
        // Neuversuch ohne Backoff (virtuelle Zeit steht noch bei 0).
        assertTrue(watcher.state.value is ClusterState.Live)
        assertEquals(0L, testScheduler.currentTime)
        assertEquals(listOf(false, true), forced)
        watcher.stop()
    }

    @Test
    fun unauthenticatedAfterRefreshMeansLoginRequired() = runTest {
        val src = source(ScriptedSource.Script(reject = PulseSourceException.Unauthenticated()))
        val h = harness(src)
        h.watcher.start()
        runCurrent()
        assertEquals(ClusterState.LoginRequired, h.watcher.state.value)
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals("genau eine erzwungene Erneuerung, dann keine Versuche mehr", listOf(false, true), h.forced)
        assertEquals(2, src.tokens.size)
    }

    @Test
    fun permissionDeniedMeansNotAuthorizedAndStops() = runTest {
        val src = source(ScriptedSource.Script(reject = PulseSourceException.PermissionDenied()))
        val h = harness(src)
        h.watcher.start()
        runCurrent()
        assertEquals(ClusterState.NotAuthorized, h.watcher.state.value)
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals("keine Neuversuche nach PermissionDenied", 1, src.tokens.size)
        assertEquals(Light.GREY, light(h.watcher.state.value, virtualClock().instant()))
    }

    @Test
    fun otherErrorsStayNoConnectionWithBackoff() = runTest {
        // z. B. abgelehntes Client-Zertifikat im Handshake: kommt als Other und wird wiederholt.
        val src = source(ScriptedSource.Script(reject = PulseSourceException.Other()))
        val h = harness(src)
        h.watcher.start()
        advanceTimeBy(7500.milliseconds)
        runCurrent()
        assertEquals("Backoff 1, 2, 4 s", listOf(0L, 1000L, 3000L, 7000L), src.openedAt)
        assertEquals(ClusterState.NoConnection, h.watcher.state.value)
        h.watcher.stop()
    }

    @Test
    fun backoffResetsOnlyAfterPulse() = runTest {
        val fail = ScriptedSource.Script(reject = PulseSourceException.Other())
        val src = source(
            fail, fail, // t=0, t=1
            ScriptedSource.Script(gaps = listOf(Duration.ZERO), end = PulseSourceException.Other()), // t=3 mit Puls
            fail, fail, // t=4 (Backoff wieder 1 s), t=6
        )
        val h = harness(src)
        h.watcher.start()
        advanceTimeBy(6500.milliseconds)
        runCurrent()
        assertEquals(listOf(0L, 1000L, 3000L, 4000L, 6000L), src.openedAt)
        h.watcher.stop()
    }

    @Test
    fun streamFailingWithoutPulseKeepsBackingOff() = runTest {
        // Strom öffnet, scheitert aber ohne Puls: kein Zurücksetzen des Backoffs.
        val src = source(ScriptedSource.Script(gaps = emptyList(), end = PulseSourceException.Other()))
        val h = harness(src)
        h.watcher.start()
        advanceTimeBy(7500.milliseconds)
        runCurrent()
        assertEquals(listOf(0L, 1000L, 3000L, 7000L), src.openedAt)
        h.watcher.stop()
    }

    // MARK: Budget der erzwungenen Erneuerungen (virtuelle Zeit)

    private fun gaps(vararg s: Int) = ScriptedSource.Script(gaps = s.map { it.seconds }, pulses = s.map { pulse(PulseStatus.GREEN, 30) })

    @Test
    fun oneSecondPulsesCannotResetRefreshBudget() = runTest {
        // Feindlicher Agent: 3 Pulse im Sekundentakt, dann Ablehnung, bei jeder Verbindung.
        val h = harness(source(gaps(1, 1, 1)))
        h.watcher.start()
        advanceTimeBy(5.minutes)
        runCurrent()
        assertEquals(ClusterState.LoginRequired, h.watcher.state.value)
        assertTrue("höchstens 2 erzwungene Erneuerungen", h.forced.count { it } <= 2)
        assertEquals(listOf(false, true, true), h.forced)
    }

    @Test
    fun streamStableFor61sResetsRefreshBudget() = runTest {
        // Verbindung 3 läuft 61 s stabil, danach wieder Ablehnung: Budget zurückgesetzt, eine weitere
        // erzwungene Erneuerung erlaubt (ohne Zurücksetzen: LoginRequired nach Verbindung 3).
        val h = harness(source(gaps(1), gaps(1), gaps(1, 61), gaps(1), gaps(1)))
        h.watcher.start()
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals(ClusterState.LoginRequired, h.watcher.state.value)
        assertEquals(listOf(false, true, true, true, true), h.forced)
    }

    @Test
    fun closingInsteadOfRejectingDoesNotEvadeBudget() = runTest {
        // Agent wechselt ab: Puls → Unauthenticated, Puls → Stream schließen. Jeder erzwungene Versuch
        // zählt; der Backoff wird dabei nicht zurückgesetzt.
        val reject = gaps(1)
        val close = gaps(1).copy(end = null)
        val src = source(reject, close, cycle = true)
        val h = harness(src)
        h.watcher.start()
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals(ClusterState.LoginRequired, h.watcher.state.value)
        assertTrue(h.forced.count { it } <= 2)
        assertEquals(listOf(false, true, false, true, false), h.forced)
        // Verbindung je 1 s, dazwischen Backoff 1, 2, 4, 8 s (kein Zurücksetzen).
        assertEquals(listOf(0L, 2_000L, 5_000L, 10_000L, 19_000L), src.openedAt)
        assertTrue("alles innerhalb von 60 s", src.openedAt.last() + 1_000 < 60_000)
    }

    @Test
    fun stabilityBelow60sDoesNotResetBudget() = runTest {
        val h = harness(source(gaps(1), gaps(1), gaps(1, 59), gaps(1)))
        h.watcher.start()
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals(ClusterState.LoginRequired, h.watcher.state.value)
        assertEquals(listOf(false, true, true), h.forced)
    }

    @Test
    fun repeatedRejectionAfterPulseIsBoundedAndBacksOff() = runTest {
        // Agent sendet je Verbindung einen Puls und lehnt dann das Token ab: höchstens 2 erzwungene
        // Erneuerungen, mit Backoff.
        val src = source(ScriptedSource.Script(gaps = listOf(Duration.ZERO)))
        val h = harness(src)
        h.watcher.start()
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals(ClusterState.LoginRequired, h.watcher.state.value)
        assertEquals(listOf(false, true, true), h.forced)
        assertEquals("Backoff auch bei Ablehnung nach Puls", listOf(0L, 1_000L, 3_000L), src.openedAt)
    }

    // MARK: Zustand über stop()/start() und Ende des Bereichs

    @Test
    fun stateSurvivesStopAndStart() = runTest {
        val h = harness(source(green))
        h.watcher.start()
        runCurrent()
        h.watcher.stop()
        h.watcher.start()
        runCurrent()
        assertEquals("nach stop()+start() kommen weiter Zustände an", listOf("none", "live", "none", "live"), kinds(h.seen))
        h.watcher.stop()
    }

    @Test
    fun cancelledScopeEndsLoop() = runTest {
        val scope = CoroutineScope(backgroundScope.coroutineContext + kotlinx.coroutines.Job())
        val src = source(ScriptedSource.Script(reject = PulseSourceException.Other()))
        val h = harness(src, scope = scope)
        h.watcher.start()
        advanceTimeBy(1500.milliseconds)
        runCurrent()
        assertEquals(2, src.tokens.size)
        scope.cancel()
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals("keine Verbindungsversuche mehr", 2, src.tokens.size)
    }

    // MARK: Backoff

    @Test
    fun backoffDoublesFromOneToThirtySeconds() {
        val b = Backoff.STANDARD
        assertEquals(1.seconds, b.initial)
        assertEquals(30.seconds, b.maximum)
        val base = (0 until 8).map { b.delay(it, 0.5) } // 0,5 = ohne Streuung
        assertEquals(listOf(1, 2, 4, 8, 16, 30, 30, 30).map { it.seconds }, base)
    }

    @Test
    fun backoffJitterIsClampedSoDelayNeverReachesZero() {
        val b = Backoff(1.seconds, 30.seconds, 1.0)
        assertEquals(0.5, b.jitter, 0.0)
        assertEquals(500.milliseconds, b.delay(0, 0.0))
        // An der Obergrenze streut der Wert nur nach unten.
        assertEquals(15.seconds, b.delay(10, 0.0))
        assertEquals(30.seconds, b.delay(10, 1.0))
    }

    @Test
    fun backoffJitterStaysWithinBoundsAndCap() {
        val b = Backoff.STANDARD
        assertEquals(800.milliseconds, b.delay(0, 0.0))
        assertEquals(1200.milliseconds, b.delay(0, 1.0))
        assertEquals("nie über 30 s", 30.seconds, b.delay(10, 1.0))
        assertEquals("kein Überlauf", 30.seconds, b.delay(1000, 0.5))
    }

    @Test
    fun watcherUsesInjectedRandomForJitter() = runTest {
        val src = source(ScriptedSource.Script(reject = PulseSourceException.Other()))
        val watcher = PulseWatcher(
            src, { "tok" }, { true }, backgroundScope, virtualClock(), FixedRandom(0.0),
            testScheduler.timeSource, Backoff.STANDARD,
        )
        watcher.start()
        advanceTimeBy(2500.milliseconds)
        runCurrent()
        // −20 %: 0,8 s, dann 1,6 s.
        assertEquals(listOf(0L, 800L, 2_400L), src.openedAt)
        watcher.stop()
    }

    @Test
    fun unboundTokenFromRefreshMeansLoginRequired() {
        // Ein gebundener Issuer liefert plötzlich ungebundene Tokens: neu anmelden.
        assertEquals(
            PulseWatcher.Outcome.Stop(ClusterState.LoginRequired),
            PulseWatcher.classify(OidcException.NotSenderConstrained()),
        )
        assertEquals(
            PulseWatcher.Outcome.Stop(ClusterState.LoginRequired),
            PulseWatcher.classify(OidcException.InvalidGrant()),
        )
        assertEquals(PulseWatcher.Outcome.NoConnection, PulseWatcher.classify(OidcException.HttpStatus(503)))
    }

    /** Eingeladenes Gerät: `revoked` endgültig, `access_denied` nur „keine Berechtigung“, nie Anmeldung. OIDC bleibt unverändert. */
    @Test
    fun inviteClassification() {
        val stop = { s: ClusterState -> PulseWatcher.Outcome.Stop(s) }
        assertEquals(stop(ClusterState.AccessRevoked), PulseWatcher.classifyInvite(PulseSourceException.PermissionDenied("revoked")))
        assertEquals(stop(ClusterState.NotAuthorized), PulseWatcher.classifyInvite(PulseSourceException.PermissionDenied("access_denied")))
        assertEquals(stop(ClusterState.NotAuthorized), PulseWatcher.classifyInvite(PulseSourceException.PermissionDenied("Revoked")))
        assertEquals(stop(ClusterState.NotAuthorized), PulseWatcher.classifyInvite(PulseSourceException.PermissionDenied(null)))
        // Kein Token: nie „Anmeldung nötig“, keine erzwungene Erneuerung, sondern Neuversuch.
        assertEquals(PulseWatcher.Outcome.NoConnection, PulseWatcher.classifyInvite(PulseSourceException.Unauthenticated()))
        assertEquals(PulseWatcher.Outcome.NoConnection, PulseWatcher.classifyInvite(OidcException.InvalidGrant()))
        assertEquals(PulseWatcher.Outcome.NoConnection, PulseWatcher.classifyInvite(PulseSourceException.Other()))
        assertEquals(stop(ClusterState.DeviceExpired), PulseWatcher.classifyInvite(DeviceKeyLost()))
        assertEquals(stop(ClusterState.UpdateRequired(4)), PulseWatcher.classifyInvite(PulseSourceException.AppTooOld(4)))
        // OIDC: wie bisher (auch eine „revoked“-Meldung ist dort nur „keine Berechtigung“).
        assertEquals(stop(ClusterState.NotAuthorized), PulseWatcher.classify(PulseSourceException.PermissionDenied("revoked")))
        assertEquals(PulseWatcher.Outcome.TokenRejected, PulseWatcher.classify(PulseSourceException.Unauthenticated()))
    }

    /** Eingeladenes Gerät, `UNAUTHENTICATED`: Neuversuch mit Backoff, nie ein erzwungenes Token, nie „Anmeldung nötig“. */
    @Test
    fun inviteUnauthenticatedRetriesWithoutForcedToken() = runTest {
        val src = source(ScriptedSource.Script(reject = PulseSourceException.Unauthenticated()))
        val forced = mutableListOf<Boolean>()
        val watcher = PulseWatcher(
            source = src,
            tokens = { force -> forced += force; "" },
            chainValid = { true },
            scope = backgroundScope,
            clock = virtualClock(),
            random = FixedRandom(0.5),
            timeSource = testScheduler.timeSource,
            backoff = Backoff(1.seconds, 30.seconds, 0.0),
            invite = true,
        )
        watcher.start()
        advanceTimeBy(10.seconds)
        runCurrent()
        assertTrue("Neuversuche: ${src.tokens.size}", src.tokens.size >= 3)
        assertTrue("nie erzwungen: $forced", forced.none { it })
        assertEquals(ClusterState.NoConnection, watcher.state.value)
        watcher.stop()
    }
}
