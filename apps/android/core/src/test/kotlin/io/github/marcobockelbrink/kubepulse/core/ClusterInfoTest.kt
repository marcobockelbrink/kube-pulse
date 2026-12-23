package io.github.marcobockelbrink.kubepulse.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Duration
import java.time.Instant

/** Versionen im Cluster (Entwurf `2026-12-23-cluster-versions-design.md`), dieselben Regeln wie iOS. */
class ClusterInfoTest {
    private val eol = Instant.parse("2027-02-28T00:00:00Z")
    private val listed = eol.minus(Duration.ofDays(90))
    private val info = ClusterInfo("v1.35.6", supportEnds = eol, listTime = listed)

    @Test
    fun patchStates() {
        assertEquals(PatchState.Newer("1.35.12"), info.copy(newerPatch = "1.35.12").patch(listed))
        assertEquals(PatchState.Current, info.patch(listed))
        assertNull("ohne Liste", info.copy(supportEnds = null).patch(listed))
        assertNull("Anbieter", info.copy(managed = true).patch(listed))
        assertNull("Version unbekannt", info.copy(apiServer = null).patch(listed))
    }

    /** Eine alte Liste verspricht kein „aktuell“ mehr, ein neuerer Patch bleibt wahr. */
    @Test
    fun oldListDoesNotPromiseCurrent() {
        assertEquals(PatchState.Current, info.patch(listed.plus(Duration.ofDays(14))))
        assertNull("Liste aus der Zukunft", info.patch(listed.minus(Duration.ofHours(2))))
        val late = listed.plus(Duration.ofDays(15))
        assertNull(info.patch(late))
        assertNull(info.copy(listTime = null).patch(listed))
        assertEquals(PatchState.Newer("1.35.12"), info.copy(newerPatch = "1.35.12").patch(late))
    }

    /** Gelb ab 60 Tagen vorher, der letzte Tag zählt noch, danach rot; Anbieter-Versionen bleiben neutral. */
    @Test
    fun supportTone() {
        assertEquals(CertTone.NEUTRAL, info.supportTone(eol.minus(Duration.ofDays(61))))
        assertEquals(CertTone.WARNING, info.supportTone(eol.minus(Duration.ofDays(60))))
        val lastSecond = eol.plus(Duration.ofDays(1)).minusSeconds(1)
        assertEquals(CertTone.WARNING, info.supportTone(lastSecond))
        assertFalse(info.supportEnded(lastSecond))
        assertEquals(CertTone.CRITICAL, info.supportTone(eol.plus(Duration.ofDays(1))))
        assertTrue(info.supportEnded(eol.plus(Duration.ofDays(1))))
        assertEquals(CertTone.NEUTRAL, info.copy(managed = true).supportTone(eol.plus(Duration.ofDays(9))))
    }
}
