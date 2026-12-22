package io.github.marcobockelbrink.kubepulse.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

/** Blau ist ein Anzeigezustand neben der Ampel, kein neuer Wert in [Light] (Entwurf `2026-12-22-platform-update-design.md`). */
class PlatformUpdateTest {
    private val update = PlatformUpdate(Instant.parse("2026-12-22T17:21:00Z"), done = 3, total = 14)

    /** Grün und Gelb mit Update sind Blau (Pods hängen, weil Knoten wechseln). */
    @Test
    fun greenAndYellowWithUpdateAreBlue() {
        assertEquals(DisplayLight.UPDATING, displayLight(Light.GREEN, update))
        assertEquals(DisplayLight.UPDATING, displayLight(Light.YELLOW, update))
    }

    /** Rot bleibt rot, Grau (veraltet, ohne Verbindung, unbekannt) bleibt grau. */
    @Test
    fun redAndGreyStayWithUpdate() {
        assertEquals(DisplayLight.RED, displayLight(Light.RED, update))
        assertEquals(DisplayLight.GREY, displayLight(Light.GREY, update))
    }

    /** Ohne Update wie heute: die Ampelfarbe. */
    @Test
    fun withoutUpdateEverythingIsAsToday() {
        assertEquals(DisplayLight.GREEN, displayLight(Light.GREEN, null))
        assertEquals(DisplayLight.YELLOW, displayLight(Light.YELLOW, null))
        assertEquals(DisplayLight.RED, displayLight(Light.RED, null))
        assertEquals(DisplayLight.GREY, displayLight(Light.GREY, null))
    }

    /** Schwere: grün < blau < grau < gelb < rot (Reihenfolge der Konstanten). */
    @Test
    fun severityOrder() {
        assertEquals(
            listOf(DisplayLight.GREEN, DisplayLight.UPDATING, DisplayLight.GREY, DisplayLight.YELLOW, DisplayLight.RED),
            DisplayLight.entries,
        )
        assertTrue(DisplayLight.UPDATING > DisplayLight.GREEN && DisplayLight.UPDATING < DisplayLight.GREY)
    }

    /** `Light` bleibt unverändert: Seine Werte stehen im gespeicherten Verlauf. */
    @Test
    fun lightHasNoNewValue() {
        assertEquals(listOf(Light.GREEN, Light.GREY, Light.YELLOW, Light.RED), Light.entries)
    }

    private val now = Instant.parse("2026-12-22T18:00:00Z")

    /** Das Drehbuch der Demo für Nutzer kennt kein Update und beginnt weiter mit Produktion rot. */
    @Test
    fun scriptedDemoHasNoUpdate() {
        val live = io.github.marcobockelbrink.kubepulse.core.demo.DemoScenario.initial(now).map { (it.state as ClusterState.Live).pulse }
        assertTrue(live.all { it.platformUpdate == null })
        assertEquals(PulseStatus.RED, live.first().status)
    }

    /** Vorschau für Bildschirmfotos: Produktion gelb mit Update (14 Nodes, 3 fertig), also blau; nur sie hat ein Update. */
    @Test
    fun previewShowsProductionUpdating() {
        val clusters = io.github.marcobockelbrink.kubepulse.core.demo.DemoScenario.preview(io.github.marcobockelbrink.kubepulse.core.demo.DemoPreview.UPDATING, now)
        val prod = (clusters.first { it.config.name == "Produktion" }.state as ClusterState.Live).pulse
        assertEquals(PulseStatus.YELLOW, prod.status)
        assertEquals(14, prod.nodesTotal)
        assertEquals(PlatformUpdate(now.minusSeconds(17 * 60), 3, 14), prod.platformUpdate)
        assertEquals(1, prod.nodesMaintenance)
        assertEquals(2, prod.stuckPods.size)
        assertEquals(1, clusters.count { (it.state as? ClusterState.Live)?.pulse?.platformUpdate != null })
        assertTrue(clusters.all { it.sleepingUntil == null })
    }

    /** Mit Schlafwerten schläft nur docker-lab (ohne Verbindung). */
    @Test
    fun previewWithSleepingPutsTheLabToSleep() {
        val clusters = io.github.marcobockelbrink.kubepulse.core.demo.DemoScenario.preview(io.github.marcobockelbrink.kubepulse.core.demo.DemoPreview.UPDATING_WITH_SLEEPING, now)
        val lab = clusters.first { it.config.name == "docker-lab" }
        assertEquals(ClusterState.NoConnection, lab.state)
        assertTrue(lab.sleepingUntil != null)
        assertEquals(1, clusters.count { it.sleepingUntil != null })
    }

    private fun live(received: Instant, withUpdate: Boolean = true) =
        ClusterState.Live(PulseSnapshot(PulseStatus.GREEN, 15, platformUpdate = if (withUpdate) update else null), received)

    /** Eine Regel für „welches Update zeigen wir“: frischer Puls ja, veraltet, ohne Verbindung oder ohne Feld nein. */
    @Test
    fun shownUpdateFollowsTheOneRule() {
        assertEquals(update, shownUpdate(live(now), now))
        assertEquals(null, shownUpdate(live(now.minusSeconds(3600)), now))
        assertEquals(null, shownUpdate(live(now, withUpdate = false), now))
        assertEquals(null, shownUpdate(ClusterState.NoConnection, now))
    }

    /** Veraltet mit Update: grau, ohne Update. */
    @Test
    fun staleWithUpdateIsGreyWithoutUpdate() {
        val state = live(now.minusSeconds(3600))
        val shown = shownUpdate(state, now)
        assertEquals(null, shown)
        assertEquals(DisplayLight.GREY, displayLight(light(state, now), shown))
    }
}
