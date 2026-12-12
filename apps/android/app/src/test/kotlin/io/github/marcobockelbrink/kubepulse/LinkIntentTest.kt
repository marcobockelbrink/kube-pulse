package io.github.marcobockelbrink.kubepulse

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
}
