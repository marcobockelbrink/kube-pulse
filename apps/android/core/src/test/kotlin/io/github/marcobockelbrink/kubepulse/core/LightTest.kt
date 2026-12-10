package io.github.marcobockelbrink.kubepulse.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

private fun pulse(status: PulseStatus, interval: Int = 30) =
    PulseSnapshot(status = status, intervalSeconds = interval)

private fun secs(s: Double): Long = (s * 1000).toLong()

class LightTest {
    private val now = Instant.ofEpochSecond(1_800_000_000)
    private fun at(offsetSeconds: Double): Instant = now.plusMillis(secs(offsetSeconds))

    @Test
    fun severityOrder() {
        assertTrue(Light.RED > Light.YELLOW)
        assertTrue(Light.YELLOW > Light.GREY)
        assertTrue(Light.GREY > Light.GREEN)
    }

    @Test
    fun freshStatusesMap() {
        val fresh = at(-5.0)
        assertEquals(Light.GREEN, light(ClusterState.Live(pulse(PulseStatus.GREEN), fresh), now))
        assertEquals(Light.YELLOW, light(ClusterState.Live(pulse(PulseStatus.YELLOW), fresh), now))
        assertEquals(Light.RED, light(ClusterState.Live(pulse(PulseStatus.RED), fresh), now))
    }

    @Test
    fun unspecifiedIsGrey() {
        assertEquals(Light.GREY, light(ClusterState.Live(pulse(PulseStatus.UNSPECIFIED), now), now))
    }

    @Test
    fun noConnectionIsNeverGreen() {
        assertEquals(Light.GREY, light(ClusterState.NoConnection, now))
        assertEquals(Light.GREY, light(ClusterState.LoginRequired, now))
        assertEquals(Light.GREY, light(ClusterState.DeviceExpired, now))
        assertEquals(Light.GREY, light(ClusterState.NotAuthorized, now))
    }

    @Test
    fun staleLiveIsGrey() {
        val old = at(-100.0) // Intervall 30 -> Schwelle 70 s
        assertEquals(Light.GREY, light(ClusterState.Live(pulse(PulseStatus.GREEN, 30), old), now))
        assertEquals(Light.GREY, light(ClusterState.Live(pulse(PulseStatus.RED, 30), old), now))
    }

    // Der Puls trägt keinen Agenten-Zeitstempel im Kotlin-Modell; nur die lokale
    // Empfangszeit zählt (Swift: agentTimestampInFutureDoesNotMatter).
    @Test
    fun agentTimestampInFutureDoesNotMatter() {
        assertFalse(isStale(now, 30, now))
        assertEquals(Light.GREEN, light(ClusterState.Live(pulse(PulseStatus.GREEN), now), now))
    }

    @Test
    fun agentTimestampLongPastDoesNotMatter() {
        assertEquals(Light.GREEN, light(ClusterState.Live(pulse(PulseStatus.GREEN), now), now))
    }

    @Test
    fun staleBoundary() {
        assertFalse(isStale(at(-70.0), 30, now))
        assertTrue(isStale(at(-70.5), 30, now))
        assertFalse(isStale(at(-70.0), 0, now))
        assertTrue(isStale(at(-71.0), 0, now))
        assertTrue(isStale(at(-71.0), -5, now))
    }

    @Test
    fun overallWorstWins() {
        val fresh = now
        val green = ClusterState.Live(pulse(PulseStatus.GREEN), fresh)
        assertEquals(Light.RED, overall(listOf(green, ClusterState.Live(pulse(PulseStatus.RED), fresh)), now))
        assertEquals(Light.GREY, overall(listOf(green, ClusterState.NoConnection), now))
        assertEquals(Light.YELLOW, overall(listOf(green, ClusterState.Live(pulse(PulseStatus.YELLOW), fresh)), now))
        assertEquals(Light.GREEN, overall(listOf(green), now))
    }

    @Test
    fun overallEmptyIsGrey() {
        assertEquals(Light.GREY, overall(emptyList(), now))
    }

    @Test
    fun futureAgentTimestampDoesNotRescueOldReceive() {
        val p = pulse(PulseStatus.GREEN, 30)
        assertEquals(Light.GREY, light(ClusterState.Live(p, at(-100.0)), now))
    }

    @Test
    fun clockMovedBackwardsIsStale() {
        val p = pulse(PulseStatus.GREEN)
        assertTrue(isStale(at(3600.0), 30, now))
        assertEquals(Light.GREY, light(ClusterState.Live(p, at(3600.0)), now))
        assertFalse(isStale(at(4.0), 30, now))
    }

    @Test
    fun hugeIntervalIsClamped() {
        val old = at(-1000.0)
        assertTrue(isStale(old, Int.MAX_VALUE, now))
        assertEquals(Light.GREY, light(ClusterState.Live(pulse(PulseStatus.GREEN, Int.MAX_VALUE), old), now))
        assertFalse(isStale(at(-600.0), 300, now))
    }
}
