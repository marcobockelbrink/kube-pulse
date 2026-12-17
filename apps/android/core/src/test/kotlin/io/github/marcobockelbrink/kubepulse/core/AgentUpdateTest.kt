package io.github.marcobockelbrink.kubepulse.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

// Idee 2: Update-Hinweis, wenn Haupt- und Nebennummer des Agenten kleiner sind als die der App.
// Patch-Nummer zählt nicht; leere/unlesbare Version → kein Hinweis.
class AgentUpdateTest {

    @Test
    fun olderMajorMinorTriggersUpdate() {
        assertTrue(AgentUpdate.needsUpdate("1.0.4", "1.1.0"))
        assertTrue(AgentUpdate.needsUpdate("0.8.0", "1.1.0"))
        assertTrue(AgentUpdate.needsUpdate("1.1.9", "1.2.0"))
    }

    @Test
    fun patchOnlyDoesNotTrigger() {
        assertFalse(AgentUpdate.needsUpdate("1.1.3", "1.1.0"))
        // Patch-Release nur der Apps (z. B. 1.2.1) mit Agent 1.2.0: kein Hinweis.
        assertFalse(AgentUpdate.needsUpdate("1.2.0", "1.2.1"))
        assertFalse(AgentUpdate.needsUpdate("1.1.0", "1.1.0"))
    }

    @Test
    fun newerOrEqualAgentDoesNotTrigger() {
        assertFalse(AgentUpdate.needsUpdate("1.2.0", "1.1.0"))
        assertFalse(AgentUpdate.needsUpdate("2.0.0", "1.1.0"))
    }

    @Test
    fun emptyOrUnreadableAgentVersionDoesNotTrigger() {
        assertFalse(AgentUpdate.needsUpdate("", "1.1.0"))
        assertFalse(AgentUpdate.needsUpdate(null, "1.1.0"))
        assertFalse(AgentUpdate.needsUpdate("unbekannt", "1.1.0"))
        assertFalse(AgentUpdate.needsUpdate("1.1", "1.1.0")) // ohne Patch: gleiche Haupt-/Nebennummer
    }

    /** Ein unlesbarer Teil heißt „unbekannt“, nicht „ältere Version“. */
    @Test
    fun malformedVersionPartsDoNotTrigger() {
        assertFalse(AgentUpdate.needsUpdate("v1.0.0", "1.1.0"))
        assertFalse(AgentUpdate.needsUpdate("1.x.0", "1.1.0"))
    }

    @Test
    fun suffixesAreTolerated() {
        assertTrue(AgentUpdate.needsUpdate("1.0.0-dev", "1.1.0"))
        assertFalse(AgentUpdate.needsUpdate("1.1.0+build5", "1.1.0"))
    }

    /** Die Demo zeigt nie „Agent aktualisieren“ (ihre Cluster haben einen alten Agenten). */
    @Test
    fun demoNeverShowsUpdateHint() {
        assertFalse(AgentUpdate.showHint("0.4.0", "1.2", isDemo = true))
        assertTrue(AgentUpdate.showHint("0.4.0", "1.2", isDemo = false))
    }
}
