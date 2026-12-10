package io.github.marcobockelbrink.kubepulse.agent

import org.junit.Assert.assertEquals
import org.junit.Test
import kotlin.time.Duration.Companion.seconds

class ElapsedRealtimeTest {
    @Test
    fun timeSourceFollowsTheInjectedClock() {
        var nanos = 5_000_000_000L
        val mark = ElapsedRealtime { nanos }.timeSource.markNow()
        nanos += 42_000_000_000L // z. B. Tiefschlaf: elapsedRealtime zählt weiter
        assertEquals(42.seconds, mark.elapsedNow())
    }
}
