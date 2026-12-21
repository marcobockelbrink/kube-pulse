package io.github.marcobockelbrink.kubepulse.core

import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

/** Node-Zustände, Fristen und Schalter „Verschwundene Nodes“ (wie iOS). */
class NodeLifecycleTest {
    private fun pulse(total: Int, ready: Int, joining: Int = 0, maintenance: Int = 0) =
        PulseSnapshot(PulseStatus.GREEN, 30, nodesTotal = total, nodesReady = ready, nodesJoining = joining, nodesMaintenance = maintenance)

    @Test
    fun aNodeIsNotReadyUnlessTheAgentSaysOtherwise() {
        assertEquals(NodeState.NOT_READY, NotReadyNode("n", null, "r").state)
    }

    /** Nur der Rest zählt als „nicht bereit“ (rot); beitretende und gesperrte Nodes nicht. */
    @Test
    fun onlyTheRemainderIsNotReady() {
        assertEquals(1, pulse(5, 4).nodesNotReady)
        assertEquals(0, pulse(5, 4, joining = 1).nodesNotReady)
        assertEquals(0, pulse(6, 4, joining = 1, maintenance = 1).nodesNotReady)
        assertEquals(1, pulse(7, 4, joining = 1, maintenance = 1).nodesNotReady)
        // Ein kaputter Agent: nie negativ.
        assertEquals(0, pulse(2, 2, joining = 5).nodesNotReady)
    }

    @Test
    fun graceRangesAreWholeMinutes() {
        assertEquals(NodeGrace(10, 30), NodeGrace.DEFAULT)
        assertTrue(NodeGrace(2, 5).isValid)
        assertTrue(NodeGrace(60, 240).isValid)
        assertFalse(NodeGrace(1, 30).isValid)
        assertFalse(NodeGrace(61, 30).isValid)
        assertFalse(NodeGrace(10, 4).isValid)
        assertFalse(NodeGrace(10, 241).isValid)
    }

    @Test
    fun nodeThresholdIsOnOrOff() {
        assertEquals("lost", NodeThreshold.LOST.wire)
        assertEquals(NodeThreshold.LOST, NodeThreshold.parse("lost"))
        assertEquals(NodeThreshold.OFF, NodeThreshold.parse(""))
        assertEquals(NodeThreshold.OFF, NodeThreshold.parse(null))
        assertEquals(NodeThreshold.OFF, NodeThreshold.parse("everything"))
    }

    @Test
    fun newClustersGetLostNodesOn() {
        assertEquals(NodeThreshold.LOST, PushSwitches.DEFAULT_NEW.nodeMin)
        val onlyNodes = PushSwitches(false, false, false, false, nodeMin = NodeThreshold.LOST)
        assertTrue(onlyNodes.anyOn)
        assertFalse("Details gibt es zu Nodes nicht", PushSwitches(false, false, false, false, nodeMin = NodeThreshold.LOST).details)
        assertFalse(PushSwitches(false, false, false, false, cveMin = CveThreshold.OFF, certMin = CertThreshold.OFF).anyOn)
    }

    @Test
    fun demoLabHasAJoiningNode() {
        val p = ((io.github.marcobockelbrink.kubepulse.core.demo.DemoScenario.initial(Instant.parse("2026-12-20T12:00:00Z"))
            .first { it.config.name.contains("lab", true) }).state as ClusterState.Live).pulse
        assertEquals(1, p.nodesJoining)
        assertEquals(listOf(NodeState.JOINING), p.notReadyNodes.map { it.state })
        assertEquals(0, p.nodesNotReady)
        assertNull(p.notReadyNodes.firstOrNull { it.state == NodeState.NOT_READY })
    }
}
