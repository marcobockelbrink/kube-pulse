package io.github.marcobockelbrink.kubepulse.core.watch

import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant
import java.util.UUID

/** Inhalt und Zeitplan des Zifferblatts; dieselben Fälle wie `ComplicationTests.swift`. */
class FaceScheduleTest {
    private val now = Instant.ofEpochSecond(1_766_500_000)

    private fun content(vararg seen: Pair<WidgetLight, Long>, source: WatchContent.Source = WatchContent.Source.PHONE) =
        WatchContent(source, seen.map { (light, age) ->
            val c = WatchCluster(UUID.randomUUID(), "geheim", WidgetReading(light, now.minusSeconds(age)), emptyList(), 0, null, null, null)
            c to c.shown(null)
        })

    private fun face(vararg lights: WidgetLight, age: Long = 90, source: WatchContent.Source = WatchContent.Source.PHONE) =
        faceSchedule(content(*lights.map { it to age }.toTypedArray(), source = source), now).first().also { assertEquals(now, it.first) }.second

    @Test
    fun worstColourAndNumberOfProblems() {
        assertEquals(FaceContent(WidgetLight.RED, 2), face(WidgetLight.GREEN, WidgetLight.YELLOW, WidgetLight.RED))
        assertEquals(FaceContent(WidgetLight.YELLOW, 1), face(WidgetLight.YELLOW, WidgetLight.GREEN))
        assertEquals(FaceContent(WidgetLight.UPDATING, 0), face(WidgetLight.UPDATING, WidgetLight.GREEN))
        assertEquals(FaceContent(WidgetLight.GREEN, 0), face(WidgetLight.GREEN, WidgetLight.GREEN))
        assertEquals(FaceContent(WidgetLight.STALE, 0), face(WidgetLight.RED, WidgetLight.YELLOW, age = 3601))
    }

    /** Demo, leere Liste, noch nie ein Paket, Ablage gesperrt: nichts Eigenes zu zeigen, auch später nicht. */
    @Test
    fun nothingToShow() {
        val nothing = listOf(now to FaceContent(null, 0))
        assertEquals(nothing, faceSchedule(content(WidgetLight.RED to 90, source = WatchContent.Source.DEMO), now))
        for (s in WatchContent.Source.entries) assertEquals(s.name, nothing, faceSchedule(content(source = s), now))
    }

    @Test
    fun greenTurnsGreyWithoutNewData() {
        assertEquals(
            listOf(now to FaceContent(WidgetLight.GREEN, 0), now.plusSeconds(3601) to FaceContent(WidgetLight.STALE, 0)),
            faceSchedule(content(WidgetLight.GREEN to 0), now),
        )
        assertEquals("schon grau", 1, faceSchedule(content(WidgetLight.GREEN to 3601), now).size)
    }

    /** Jeder Wechsel steht genau einmal darin; Momente, in denen gleich viel zu sehen bleibt, fehlen. */
    @Test
    fun everyChangeAppearsOnce() {
        val c = content(WidgetLight.RED to 600, WidgetLight.YELLOW to 60, WidgetLight.GREEN to 1200, WidgetLight.RED to 600)
        assertEquals(
            listOf(
                now to FaceContent(WidgetLight.RED, 3), now.plusSeconds(3001) to FaceContent(WidgetLight.YELLOW, 1),
                now.plusSeconds(3541) to FaceContent(WidgetLight.STALE, 0),
            ),
            faceSchedule(c, now),
        )
    }

    @Test
    fun reloadDecision() {
        fun needed(shown: Long?, until: Long?, changed: Boolean = false) =
            faceReloadNeeded(changed, shown?.let(now::plusSeconds), until?.let(now::plusSeconds), now)
        assertTrue(needed(3000, 3000, changed = true))
        assertFalse(needed(1800, 1800 + 1199))
        assertTrue(needed(1800, 1800 + 1200))
        assertTrue("auf dem Zifferblatt schon abgelaufen, der Stand gilt aber noch", needed(-1, 600))
        assertTrue(needed(0, 60))
        assertTrue("unbekannt, was das Zifferblatt hat", needed(null, 3000))
        assertTrue("Uhr zurückgestellt", needed(9000, 3000))
        assertFalse("grau bleibt grau", needed(-1, null))
        assertFalse(needed(null, null))
    }
}
