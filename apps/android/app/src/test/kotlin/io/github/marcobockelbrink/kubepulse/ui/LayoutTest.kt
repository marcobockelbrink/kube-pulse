package io.github.marcobockelbrink.kubepulse.ui

import org.junit.Assert.assertEquals
import org.junit.Test

/** Darstellung auf Telefon hoch und quer und auf dem Tablet (wie iOS `LayoutTests`). */
class LayoutTest {
    /** Wenig Höhe (Telefon quer): kleine Ampel neben der Überschrift, damit die Liste sichtbar bleibt. */
    @Test
    fun compactHeightShowsSmallLight() {
        assertEquals(LightSize.SMALL, OverviewLayout.light(heightDp = 360))
        assertEquals(LightSize.SMALL, OverviewLayout.light(heightDp = 479))
    }

    /** Genug Höhe (Telefon hoch, Tablet in jeder Lage): große Ampel wie bisher. */
    @Test
    fun regularHeightKeepsBigLight() {
        assertEquals(LightSize.LARGE, OverviewLayout.light(heightDp = 480))
        assertEquals(LightSize.LARGE, OverviewLayout.light(heightDp = 800))
    }

    /** Schmale Bildschirme: kein zusätzlicher Rand. */
    @Test
    fun narrowScreensUseFullWidth() {
        assertEquals(0, ReadableColumn.marginDp(widthDp = 412))
        assertEquals(0, ReadableColumn.marginDp(widthDp = ReadableColumn.MAX_WIDTH_DP))
    }

    /** Breite Bildschirme (Tablet, Telefon quer): Inhalt mittig, höchstens 640 dp breit. */
    @Test
    fun wideScreensCenterAColumn() {
        assertEquals(640, ReadableColumn.MAX_WIDTH_DP)
        assertEquals(80, ReadableColumn.marginDp(widthDp = 800))   // Tablet hoch
        assertEquals(320, ReadableColumn.marginDp(widthDp = 1280)) // Tablet quer
    }
}
