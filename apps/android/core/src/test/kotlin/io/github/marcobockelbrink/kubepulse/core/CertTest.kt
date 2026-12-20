package io.github.marcobockelbrink.kubepulse.core

import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Duration
import java.time.Instant

/** Ablaufende Zertifikate: Stufen, Farben, Schild, Liste, Schwelle (wie iOS `KubePulseKit/CertTests`). */
class CertTest {
    private val now = Instant.ofEpochSecond(1_800_000_000)

    private fun entry(remaining: Duration, lastRead: Instant? = null, more: Int = 0) =
        CertEntry("kubelet", "node-3", more, now.plus(remaining), lastRead)

    @Test
    fun levelsByRemainingTime() {
        fun level(r: Duration) = CertLevel.forRemaining(r)
        assertEquals(CertLevel.EXPIRED, level(Duration.ZERO))
        assertEquals(CertLevel.EXPIRED, level(Duration.ofDays(-3)))
        assertEquals(CertLevel.D1, level(Duration.ofSeconds(1)))
        assertEquals(CertLevel.D1, level(Duration.ofHours(24)))
        assertEquals(CertLevel.D7, level(Duration.ofHours(24).plusSeconds(1)))
        assertEquals(CertLevel.D7, level(Duration.ofDays(7)))
        assertEquals(CertLevel.D30, level(Duration.ofDays(7).plusSeconds(1)))
        assertEquals(CertLevel.D30, level(Duration.ofDays(30)))
        assertNull(level(Duration.ofDays(30).plusSeconds(1)))
        assertEquals(listOf("d30", "d7", "d1", "expired"), CertLevel.entries.map { it.wire })
        assertTrue(CertLevel.D30 < CertLevel.D7 && CertLevel.D7 < CertLevel.D1 && CertLevel.D1 < CertLevel.EXPIRED)
        assertEquals(CertLevel.D7, CertLevel.parse("d7"))
        assertNull(CertLevel.parse("d9"))
        assertNull(CertLevel.parse(null))
    }

    /** Gelb ab 30 Tagen, rot ab 7 Tagen und abgelaufen, sonst neutral. */
    @Test
    fun tonesByRemainingTime() {
        assertEquals(CertTone.NEUTRAL, entry(Duration.ofDays(31)).tone(now))
        assertEquals(CertTone.WARNING, entry(Duration.ofDays(30)).tone(now))
        assertEquals(CertTone.WARNING, entry(Duration.ofDays(8)).tone(now))
        assertEquals(CertTone.CRITICAL, entry(Duration.ofDays(7)).tone(now))
        assertEquals(CertTone.CRITICAL, entry(Duration.ofHours(5)).tone(now))
        assertEquals(CertTone.CRITICAL, entry(Duration.ofDays(-1)).tone(now))
        assertTrue(CertTone.NEUTRAL < CertTone.WARNING && CertTone.WARNING < CertTone.CRITICAL)
    }

    private fun check(list: List<CertEntry>, total: Int = list.size, checked: Instant? = now) = CertCheck(checked, list, total, KubeletCerts.Ok)

    @Test
    fun badgeCountsEntriesAtThirtyDaysOrWorse() {
        val list = check(listOf(entry(Duration.ofDays(-2)), entry(Duration.ofDays(20)), entry(Duration.ofDays(400))))
        assertEquals(CertCheck.Badge(2, CertTone.CRITICAL), list.badge(now))
        assertEquals(CertCheck.Badge(1, CertTone.WARNING), check(listOf(entry(Duration.ofDays(20)), entry(Duration.ofDays(90)))).badge(now))
        assertNull("nichts in 30 Tagen: kein Symbol", check(listOf(entry(Duration.ofDays(31)))).badge(now))
        assertNull(check(emptyList()).badge(now))
        // Mit der Zeit wird es schlimmer: dieselbe Liste später gelesen.
        assertEquals(CertCheck.Badge(1, CertTone.CRITICAL), check(listOf(entry(Duration.ofDays(20)))).badge(now.plus(Duration.ofDays(14))))
    }

    @Test
    fun hiddenIsTheRestOfTheTotal() {
        assertEquals(3, check(listOf(entry(Duration.ofDays(1))), total = 4).hidden)
        assertEquals(0, check(listOf(entry(Duration.ofDays(1))), total = 1).hidden)
        assertEquals(0, check(listOf(entry(Duration.ofDays(1))), total = 0).hidden)
    }

    /** „zuletzt gelesen“ nur, wenn der Eintrag mehr als eine Minute älter ist als die Prüfung. */
    @Test
    fun lastReadIsStaleAfterOneMinute() {
        val c = check(emptyList())
        assertFalse(c.isLastReadStale(entry(Duration.ofDays(1), lastRead = now)))
        assertFalse(c.isLastReadStale(entry(Duration.ofDays(1), lastRead = now.minusSeconds(60))))
        assertTrue(c.isLastReadStale(entry(Duration.ofDays(1), lastRead = now.minusSeconds(61))))
        assertFalse("ohne Lesezeit nichts zu sagen", c.isLastReadStale(entry(Duration.ofDays(1))))
        assertFalse("ohne Prüfzeit auch nicht", check(emptyList(), checked = null).isLastReadStale(entry(Duration.ofDays(1), lastRead = now.minusSeconds(600))))
    }

    @Test
    fun thresholdWireDefaultAndSwitches() {
        assertEquals(listOf("", "d30", "d7"), CertThreshold.entries.map { it.wire })
        assertEquals(CertThreshold.D30, PushSwitches.DEFAULT_NEW.certMin)
        assertEquals(CertThreshold.OFF, PushSwitches(true, false, false, false).certMin)
        assertTrue("nur die Schwelle hält die Anmeldung", PushSwitches(false, false, false, false, certMin = CertThreshold.D7).anyOn)
        assertTrue("Details gibt es auch zu Zertifikaten", PushSwitches(false, false, false, false, certMin = CertThreshold.D30).hasDetails)
        assertEquals(CertThreshold.D7, CertThreshold.parse("d7"))
        assertEquals(CertThreshold.OFF, CertThreshold.parse("d1"))
        assertEquals(CertThreshold.OFF, CertThreshold.parse(null))
    }

    @Test
    fun snapshotWithoutCertsHasNone() {
        assertNull(PulseSnapshot(PulseStatus.GREEN, 15).certs)
    }
}
