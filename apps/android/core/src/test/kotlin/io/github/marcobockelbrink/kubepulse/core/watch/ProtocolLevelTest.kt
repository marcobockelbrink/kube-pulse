package io.github.marcobockelbrink.kubepulse.core.watch

import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.Protocol
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.light
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.toList
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import kotlin.time.Duration
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds

/** Protokollstufe: App zu alt → UpdateRequired, Agent zu alt → AgentTooOld; beides grau, ohne Neuversuch-Schleife. */
@OptIn(ExperimentalCoroutinesApi::class)
class ProtocolLevelTest {
    private class Run(val watcher: PulseWatcher, val source: ScriptedSource, val seen: MutableList<ClusterState>)

    private fun TestScope.run(
        script: ScriptedSource.Script,
        appLevel: Int = Protocol.LEVEL,
        minAgentLevel: Int = Protocol.MIN_AGENT_LEVEL,
    ): Run {
        val src = ScriptedSource(listOf(script)) { testScheduler.currentTime }
        val watcher = PulseWatcher(
            src, { "tok" }, { true }, backgroundScope, virtualClock(), FixedRandom(0.5), testScheduler.timeSource,
            Backoff(1.seconds, 30.seconds, 0.0), appLevel, minAgentLevel,
        )
        val seen = mutableListOf<ClusterState>()
        backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) { watcher.state.toList(seen) }
        watcher.start()
        runCurrent()
        return Run(watcher, src, seen)
    }

    private fun sends(p: PulseSnapshot) = ScriptedSource.Script(gaps = listOf(Duration.ZERO), pulses = listOf(p), hold = true)

    private fun TestScope.assertStopsUntilStart(r: Run, expected: ClusterState) {
        assertEquals(expected, r.watcher.state.value)
        advanceTimeBy(10.minutes)
        runCurrent()
        assertEquals("keine Neuversuche", 1, r.source.tokens.size)
        assertEquals(expected, r.watcher.state.value)
        assertTrue("nie Live (also nie grün)", r.seen.none { it is ClusterState.Live })
        r.watcher.start()
        runCurrent()
        assertEquals("start() versucht es erneut", 2, r.source.tokens.size)
        r.watcher.stop()
    }

    @Test
    fun levelsStartAtOne() {
        assertEquals(1, Protocol.LEVEL)
        assertEquals(1, Protocol.MIN_AGENT_LEVEL)
    }

    @Test
    fun missingLevelsCountAsOne() {
        val old = PulseSnapshot(status = PulseStatus.GREEN, intervalSeconds = 15)
        assertEquals(0, old.protocolLevel)
        assertEquals(1, old.effectiveProtocolLevel)
        assertEquals(1, old.effectiveMinAppLevel)
        assertEquals(3, old.copy(protocolLevel = 3, minAppLevel = 2).effectiveProtocolLevel)
        assertEquals(2, old.copy(protocolLevel = 3, minAppLevel = 2).effectiveMinAppLevel)
    }

    @Test
    fun oldAgentSendingZeroStillWorks() = runTest {
        val r = run(sends(PulseSnapshot(status = PulseStatus.GREEN, intervalSeconds = 15, protocolLevel = 0, minAppLevel = 0)))
        val s = r.watcher.state.value as ClusterState.Live
        assertEquals(Light.GREEN, light(s, virtualClock().instant()))
        r.watcher.stop()
    }

    @Test
    fun appTooOldMeansUpdateRequiredAndStops() = runTest {
        val r = run(ScriptedSource.Script(reject = PulseSourceException.AppTooOld(minAppLevel = 2)))
        assertStopsUntilStart(r, ClusterState.UpdateRequired(2))
    }

    @Test
    fun appTooOldWithoutLevelStillAsksForNewerApp() = runTest {
        // Metadatum fehlt (0): die verlangte Stufe liegt jedenfalls über der eigenen.
        val r = run(ScriptedSource.Script(reject = PulseSourceException.AppTooOld(minAppLevel = 0)))
        assertStopsUntilStart(r, ClusterState.UpdateRequired(Protocol.LEVEL + 1))
    }

    @Test
    fun pulseDemandingNewerAppMeansUpdateRequired() = runTest {
        val r = run(sends(PulseSnapshot(status = PulseStatus.GREEN, intervalSeconds = 15, protocolLevel = 2, minAppLevel = 2)))
        assertStopsUntilStart(r, ClusterState.UpdateRequired(2))
    }

    @Test
    fun agentBelowMinAgentLevelMeansAgentTooOld() = runTest {
        val r = run(sends(PulseSnapshot(status = PulseStatus.GREEN, intervalSeconds = 15, protocolLevel = 1)), minAgentLevel = 2)
        assertStopsUntilStart(r, ClusterState.AgentTooOld)
    }

    @Test
    fun oldAgentWithoutFieldIsTooOldWhenAppNeedsLevelTwo() = runTest {
        val r = run(sends(PulseSnapshot(status = PulseStatus.GREEN, intervalSeconds = 15)), minAgentLevel = 2)
        assertStopsUntilStart(r, ClusterState.AgentTooOld)
    }

    @Test
    fun newerAgentAcceptingThisAppWorks() = runTest {
        val r = run(sends(PulseSnapshot(status = PulseStatus.GREEN, intervalSeconds = 15, protocolLevel = 5, minAppLevel = 1)))
        assertTrue(r.watcher.state.value is ClusterState.Live)
        r.watcher.stop()
    }

    @Test
    fun neverGreenInTheseStates() {
        val now = java.time.Instant.ofEpochSecond(1_800_000_000)
        assertEquals(Light.GREY, light(ClusterState.UpdateRequired(2), now))
        assertEquals(Light.GREY, light(ClusterState.AgentTooOld, now))
    }
}
