package io.github.marcobockelbrink.kubepulse

import java.util.UUID
import android.content.Intent
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

/** Welche Startdaten als Einrichtungs-Link gelten: nie aus der Liste der letzten Apps (dort läge ein alter Einmal-Code). */
class LinkIntentTest {
    private val link = "kubepulse://add?v=3&name=x"

    @Test
    fun linkFromHistoryIsIgnored() {
        assertEquals(link, setupLinkToHandle(link, 0))
        assertNull("aus den letzten Apps neu gestartet", setupLinkToHandle(link, Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY))
        assertNull("kein Link", setupLinkToHandle(null, 0))
        assertNull("anderes Schema", setupLinkToHandle("https://example.com/add", 0))
        assertEquals("Groß-/Kleinschreibung des Schemas egal", "KUBEPULSE://add?v=1", setupLinkToHandle("KUBEPULSE://add?v=1", 0))
    }

    @Test
    fun clusterLink() {
        val id = "3f2504e0-4f89-41d3-9a0c-0305e82c3301"
        val good = "kubepulse://cluster/$id"
        assertEquals(UUID.fromString(id), clusterLinkToOpen(good, 0))
        assertEquals(UUID.fromString(id), clusterLinkToOpen("KUBEPULSE://CLUSTER/" + id.uppercase(), 0))
        assertNull("aus den letzten Apps neu gestartet", clusterLinkToOpen(good, Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY))
        val bad = listOf(
            null, "", "kubepulse://cluster/", "kubepulse://cluster/quatsch", "kubepulse://cluster/1-1-1-1-1", "$good/", "$good/logs", "$good?x=1",
            "$good#x", "$good\n", " $good", "kubepulse://x@cluster/$id", "kubepulse://cluster:1/$id", "kubepulse:cluster/$id", "https://cluster/$id", link,
        )
        for (b in bad) assertNull("$b", clusterLinkToOpen(b, 0))
        // Kein Einrichtungs-Link: Der beendete die Demo und zeigte „Link ungültig“.
        for (l in bad.filterNotNull().filter { it != link } + good) assertNull(l, setupLinkToHandle(l, 0))
        assertNull(setupLinkToHandle("kubepulse://other", 0))
    }
}
