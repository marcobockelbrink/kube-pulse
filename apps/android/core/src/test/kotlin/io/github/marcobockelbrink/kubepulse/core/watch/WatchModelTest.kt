package io.github.marcobockelbrink.kubepulse.core.watch

import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetStatus
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant
import java.util.UUID

/** Was das Handy der Uhr gibt; Vorbild ist `WatchModel.swift`. */
class WatchModelTest {
    private val now = Instant.ofEpochSecond(1_766_500_000)
    private val seven = (1..7).map { WatchFault("pod-$it", "hängt") }

    private fun cluster(light: WidgetLight?, faultsAt: Instant? = now, update: String? = null) = WatchCluster(
        id = UUID.randomUUID(), name = "prod-1", reading = light?.let { WidgetReading(it, now) }, faults = seven, moreFaults = 2,
        faultsAt = faultsAt, updateText = update, relay = null,
    )

    @Test
    fun payloadRoundTrip() {
        val access = watchAccess(PROD_RELAY, key = -7)
        val full = WatchCluster(
            UUID.randomUUID(), "prod \"1\" ü\n", WidgetReading(WidgetLight.RED, now.plusNanos(123_456_789)),
            listOf(WatchFault("api", "startet ständig neu"), WatchFault("db", "")), 3, now.minusSeconds(5), "3 von 14 Nodes", access,
        )
        val bare = WatchCluster(UUID.randomUUID(), "labor", null, emptyList(), 0, null, null, null)
        for (p in listOf(
            WatchPayload(UUID.randomUUID(), Long.MAX_VALUE, false, listOf(full, bare)),
            WatchPayload(UUID.randomUUID(), 1, true, emptyList()),
        )) assertEquals(p, WatchPayload.parse(p.toJson()))
    }

    @Test
    fun accessIsComparedByContent() {
        assertEquals(watchAccess(PROD_RELAY), watchAccess(PROD_RELAY))
        assertEquals(watchAccess(PROD_RELAY).hashCode(), watchAccess(PROD_RELAY).hashCode())
        assertNotEquals(watchAccess(PROD_RELAY), watchAccess(PROD_RELAY, key = 2))
        assertNotEquals(watchAccess(PROD_RELAY), watchAccess(LAB_RELAY))
    }

    @Test
    fun unknownVersionIsRejected() {
        val json = WatchPayload(UUID.randomUUID(), 1, false, listOf(cluster(WidgetLight.RED))).toJson()
        assertTrue(json.contains("\"version\":1,"))
        assertNull(WatchPayload.parse(json.replace("\"version\":1,", "\"version\":2,")))
        assertNull(WatchPayload.parse(json.replace("\"version\":1,", "")))
        for (bad in listOf("", "quatsch", "[]", "{}", json.dropLast(1), json.replace("\"RED\"", "\"LILA\""), json.replace("\"name\"", "\"nam\""))) {
            assertNull(bad, WatchPayload.parse(bad))
        }
    }

    /** Mit solchen Zeiten lässt sich nicht rechnen (`plus` wirft): Das Zifferblatt stürzte bei jedem Laden ab. */
    @Test
    fun implausibleTimesAreRejected() {
        fun parsed(at: String, faultsAt: String): WatchPayload? {
            val c = cluster(WidgetLight.RED, faultsAt = now.minusSeconds(1)).copy(faults = emptyList())
            val json = WatchPayload(UUID.randomUUID(), 1, false, listOf(c)).toJson()
            return WatchPayload.parse(json.replace("$now", at).replace("${now.minusSeconds(1)}", faultsAt))
        }
        val fine = "2026-12-25T10:00:00Z"
        for (ok in listOf("2000-01-01T00:00:00Z", "9999-12-31T23:59:59Z")) assertNotNull(ok, parsed(ok, ok))
        for (bad in listOf("+1000000000-12-31T23:59:59Z", "-1000000000-01-01T00:00:00Z", "+10000-01-01T00:00:00Z", "1999-12-31T23:59:59Z")) {
            assertNull("at $bad", parsed(bad, fine))
            assertNull("faultsAt $bad", parsed(fine, bad))
        }
    }

    @Test
    fun impossibleClustersAreRejected() {
        fun parsed(vararg c: WatchCluster) = WatchPayload.parse(WatchPayload(UUID.randomUUID(), 1, false, c.toList()).toJson())
        val good = cluster(WidgetLight.RED).copy(faults = seven.take(5))
        assertNotNull(parsed(good, good.copy(id = UUID.randomUUID())))
        assertNull("negativ", parsed(good.copy(moreFaults = -1)))
        assertNull("mehr als fünf", parsed(good.copy(faults = seven.take(6))))
        assertNull("doppelt", parsed(good, good.copy(name = "labor")))
    }

    /** Ein neueres Handy darf Felder ergänzen, ohne dass die Uhr das Paket verwirft. */
    @Test
    fun additionalFieldsAreIgnored() {
        val p = WatchPayload(UUID.randomUUID(), 1, false, emptyList())
        assertEquals(p, WatchPayload.parse(p.toJson().replaceFirst("{", "{\"neu\":[1],")))
    }

    @Test
    fun toStringHidesNamesTextsAndKeys() {
        val c = WatchCluster(
            UUID.randomUUID(), "geheim-1", WidgetReading(WidgetLight.RED, now), listOf(WatchFault("api-geheim", "stürzt ab")), 0, now,
            "3 von 14 Nodes", watchAccess(PROD_RELAY, key = 7),
        )
        val payload = WatchPayload(UUID.randomUUID(), 1, false, listOf(c))
        val content = WatchContent(WatchContent.Source.PHONE, listOf(c to c.shown(null)))
        for (text in listOf(c, c.faults, c.relay, payload, content).map { it.toString() }) {
            for (secret in listOf("geheim", "stürzt", "14 Nodes", PROD_RELAY, "7, 7", "BwcH", "relay.example")) {
                assertFalse("$secret in $text", text.contains(secret))
            }
        }
    }

    @Test
    fun visibleFaults() {
        fun shown(c: WatchCluster, light: WidgetLight, at: Instant = now) = c.visibleFaults(WidgetStatus(light, at), at)
        for (l in listOf(WidgetLight.RED, WidgetLight.YELLOW)) {
            assertEquals(seven.take(5), shown(cluster(l), l))
            assertEquals(seven.take(5), shown(cluster(l), l, now.plusSeconds(3600)))
            assertEquals("älter als eine Stunde", emptyList<WatchFault>(), shown(cluster(l), l, now.plusSeconds(3601)))
            assertEquals("ohne Zeit", emptyList<WatchFault>(), shown(cluster(l, faultsAt = null), l))
        }
        for (l in WidgetLight.entries - WidgetLight.RED - WidgetLight.YELLOW) assertEquals(l.name, emptyList<WatchFault>(), shown(cluster(l), l))
        // Das Handy schickte die Texte zu einer anderen Farbe, als der Relay jetzt nennt.
        assertEquals(emptyList<WatchFault>(), shown(cluster(WidgetLight.YELLOW), WidgetLight.RED))
        assertEquals(emptyList<WatchFault>(), shown(cluster(null), WidgetLight.RED))
    }

    @Test
    fun visibleUpdateOnlyForTheBlueThePhoneSaw() {
        fun shown(reading: WidgetLight, status: WidgetLight, at: Instant = now) =
            cluster(reading, update = "3 von 14 Nodes").visibleUpdate(WidgetStatus(status, at), at)
        assertEquals("3 von 14 Nodes", shown(WidgetLight.UPDATING, WidgetLight.UPDATING))
        assertNull(shown(WidgetLight.UPDATING, WidgetLight.UPDATING, now.plusSeconds(3601)))
        assertNull(shown(WidgetLight.GREEN, WidgetLight.UPDATING))
        assertNull(shown(WidgetLight.UPDATING, WidgetLight.RED))
    }
}
