package io.github.marcobockelbrink.kubepulse.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class LoadTest {
    private val gib = 1024L * 1024 * 1024

    /** Gerundet auf ganze Prozent. */
    @Test
    fun percentIsRounded() {
        assertEquals(42, Load.percent(4_200, 10_000))
        assertEquals(80, Load.percent(795, 1_000))
        assertEquals(79, Load.percent(794, 1_000))
        assertEquals(0, Load.percent(0, 8_000))
        assertEquals(100, Load.percent(8_000, 8_000))
    }

    /** Ohne Kapazität gibt es keine Zahl – nie eine Division durch null. */
    @Test
    fun noCapacityMeansUnknown() {
        assertNull(Load.percent(500, 0))
        assertNull(Load.percent(500, -8_000))
        assertNull(Load.percent(0, 0))
    }

    /** Schiefe Daten: Negatives zählt als 0, mehr als 999 % zeigt die App nicht; riesige Werte laufen nicht über. */
    @Test
    fun oddNumbersStaySane() {
        assertEquals(0, Load.percent(-500, 8_000))
        assertEquals(130, Load.percent(10_400, 8_000))
        assertEquals(999, Load.percent(1_000_000, 8_000))
        assertEquals(999, Load.percent(Long.MAX_VALUE, 1))
        assertEquals(100, Load.percent(Long.MAX_VALUE, Long.MAX_VALUE))
    }

    /** Unter 80 % grün, ab 80 % gelb, ab 90 % rot; ohne Zahl grau. */
    @Test
    fun colourFollowsTheShownNumber() {
        assertEquals(
            listOf(Light.GREEN, Light.GREEN, Light.YELLOW, Light.YELLOW, Light.RED, Light.RED, Light.RED),
            listOf(0, 79, 80, 89, 90, 100, 999).map { Load.light(it) },
        )
        assertEquals(Light.GREY, Load.light(null))
    }

    /** Der Bogen endet bei 100 %, auch wenn die Zahl größer ist. */
    @Test
    fun arcIsClamped() {
        assertEquals(0.42f, Share(42, measured = true).fraction, 0.0001f)
        assertEquals(1f, Share(130, measured = false).fraction, 0.0001f)
        assertEquals(0f, Share(null, measured = false).fraction, 0.0001f)
    }

    /** Mit Messwerten ist die große Zahl der Verbrauch, die Reservierung steht daneben. */
    @Test
    fun usageIsShownWhenMeasured() {
        val r = ResourceUse(
            cpuCapacityMilli = 8_000, cpuRequestedMilli = 5_040, cpuUsedMilli = 3_360,
            memoryCapacityBytes = 32 * gib, memoryRequestedBytes = 26 * gib, memoryUsedBytes = 29 * gib,
        )
        assertEquals(Share(42, measured = true, requestedPercent = 63), r.cpuShare())
        assertEquals(Share(91, measured = true, requestedPercent = 81), r.memoryShare())
        assertEquals(Light.GREEN, r.cpuShare().light)
        assertEquals(Light.RED, r.memoryShare().light)
    }

    /** Ohne Messwerte zeigt die große Zahl die Reservierung; ein Verbrauch von 0 ist dagegen ein echter Wert. */
    @Test
    fun requestedIsShownWithoutMetrics() {
        val r = ResourceUse(cpuCapacityMilli = 8_000, cpuRequestedMilli = 6_800, memoryCapacityBytes = 32 * gib, memoryRequestedBytes = 8 * gib)
        assertEquals(Share(85, measured = false, requestedPercent = 85), r.cpuShare())
        assertEquals(Share(25, measured = false, requestedPercent = 25), r.memoryShare())
        assertEquals(Light.YELLOW, r.cpuShare().light)
        assertEquals(Share(0, measured = true, requestedPercent = 85), r.copy(cpuUsedMilli = 0).cpuShare())
    }

    @Test
    fun podSlotsInUse() {
        assertEquals(Share(39, measured = true), ResourceUse(pods = 212, podsCapacity = 550).podShare())
        assertEquals(Share(null, measured = true), ResourceUse(pods = 212).podShare())
    }

    /** Älterer Agent oder leere Angaben: keine Zahl, grauer leerer Tacho. */
    @Test
    fun emptyResourcesHaveNoNumbers() {
        val r = ResourceUse()
        for (share in listOf(r.cpuShare(), r.memoryShare(), r.podShare())) {
            assertNull(share.percent)
            assertEquals(Light.GREY, share.light)
            assertEquals(0f, share.fraction, 0.0001f)
        }
    }
}
