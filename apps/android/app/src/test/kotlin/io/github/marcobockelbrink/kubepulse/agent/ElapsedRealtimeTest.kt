package io.github.marcobockelbrink.kubepulse.agent

import org.junit.Assert.assertEquals
import org.junit.Test
import kotlin.time.Duration.Companion.seconds

class ElapsedRealtimeTest {
    @Test
    fun timeSourceAndTickerFollowTheInjectedClock() {
        var nanos = 5_000_000_000L
        val clock = ElapsedRealtime { nanos }
        val mark = clock.timeSource.markNow()
        val start = clock.ticker.nanoTime()
        nanos += 42_000_000_000L // z. B. Tiefschlaf: elapsedRealtime zählt weiter
        assertEquals(42.seconds, mark.elapsedNow())
        assertEquals(42_000_000_000L, clock.ticker.nanoTime() - start)
    }
}
