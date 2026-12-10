package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.Timestamp
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.CrashingPod
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.NotReadyNode
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.light
import kubepulse.v1.PulseOuterClass
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import java.time.Instant

class PulseMapperTest {
    private fun ts(i: Instant): Timestamp = Timestamp.newBuilder().setSeconds(i.epochSecond).setNanos(i.nano).build()

    private val nodeSince = Instant.parse("2026-12-10T08:00:00.5Z")
    private val podSince = Instant.parse("2026-12-10T08:30:00Z")

    private fun fullPulse(): PulseOuterClass.Pulse.Builder = PulseOuterClass.Pulse.newBuilder()
        .setTimestamp(ts(Instant.parse("2026-12-10T09:00:00Z")))
        .setPodsTotal(10).setPodsRunning(5).setPodsPending(1).setPodsFailed(2).setPodsSucceeded(1).setPodsUnknown(1)
        .setNodesTotal(3).setNodesReady(2)
        .setStatus(PulseOuterClass.Status.STATUS_RED)
        .addNotReadyNodes(PulseOuterClass.NotReadyNode.newBuilder().setName("node-a").setSince(ts(nodeSince)).setReason("KubeletNotReady"))
        .addCrashingPods(PulseOuterClass.CrashingPod.newBuilder().setNamespace("shop").setName("web-7d9f").setRestarts(12).setSince(ts(podSince)))
        .addCrashingPods(PulseOuterClass.CrashingPod.newBuilder().setNamespace("ops").setName("job-1").setRestarts(3))
        .setPodsCrashing(25)
        .setIntervalSeconds(15)
        .setAgentVersion("0.6.0")
        .setProtocolLevel(2)
        .setMinAppLevel(1)

    @Test
    fun mapsAllFields() {
        val s = PulseMapper.toSnapshot(fullPulse().build())
        assertEquals(PulseStatus.RED, s.status)
        assertEquals(listOf(10, 5, 1, 2, 1, 1), listOf(s.podsTotal, s.podsRunning, s.podsPending, s.podsFailed, s.podsSucceeded, s.podsUnknown))
        assertEquals(3, s.nodesTotal)
        assertEquals(2, s.nodesReady)
        assertEquals(listOf(NotReadyNode("node-a", nodeSince, "KubeletNotReady")), s.notReadyNodes)
        assertEquals(listOf(CrashingPod("shop", "web-7d9f", 12, podSince), CrashingPod("ops", "job-1", 3, null)), s.crashingPods)
        assertEquals(25, s.podsCrashing)
        assertEquals(15, s.intervalSeconds)
        assertEquals("0.6.0", s.agentVersion)
        assertEquals(2, s.protocolLevel)
        assertEquals(1, s.minAppLevel)
    }

    @Test
    fun mapsEachKnownStatus() {
        val expected = mapOf(
            PulseOuterClass.Status.STATUS_GREEN to PulseStatus.GREEN,
            PulseOuterClass.Status.STATUS_YELLOW to PulseStatus.YELLOW,
            PulseOuterClass.Status.STATUS_RED to PulseStatus.RED,
            PulseOuterClass.Status.STATUS_UNSPECIFIED to PulseStatus.UNSPECIFIED,
        )
        for ((proto, status) in expected) {
            assertEquals(proto.name, status, PulseMapper.toSnapshot(fullPulse().setStatus(proto).build()).status)
        }
    }

    @Test
    fun unknownStatusFromNewerAgentIsGreyNeverGreen() {
        val now = Instant.parse("2026-12-10T09:00:00Z")
        for (value in listOf(0, 4, 99, -1)) {
            val pulse = PulseOuterClass.Pulse.parseFrom(fullPulse().setStatusValue(value).build().toByteArray())
            val s = PulseMapper.toSnapshot(pulse)
            assertEquals("status value $value", PulseStatus.UNSPECIFIED, s.status)
            assertEquals("status value $value", Light.GREY, light(ClusterState.Live(s, now), now))
        }
    }

    @Test
    fun oldAgentWithoutLevelsCountsAsLevelOne() {
        val s = PulseMapper.toSnapshot(fullPulse().clearProtocolLevel().clearMinAppLevel().build())
        assertEquals(0, s.protocolLevel)
        assertEquals(0, s.minAppLevel)
        assertEquals(1, s.effectiveProtocolLevel)
        assertEquals(1, s.effectiveMinAppLevel)
    }

    @Test
    fun futureAgentTimestampIsIgnored() {
        // Die Frische hängt an der lokalen Empfangszeit; eine Agentenuhr in der Zukunft ändert nichts.
        val future = fullPulse().setTimestamp(ts(Instant.parse("2100-01-01T00:00:00Z"))).build()
        val none = fullPulse().clearTimestamp().build()
        assertEquals(PulseMapper.toSnapshot(none), PulseMapper.toSnapshot(future))
    }

    @Test
    fun timestampsOutsideInstantRangeBecomeNull() {
        val huge = Timestamp.newBuilder().setSeconds(Long.MAX_VALUE).build()
        val pulse = fullPulse()
            .setTimestamp(huge)
            .setNotReadyNodes(0, PulseOuterClass.NotReadyNode.newBuilder().setName("n").setSince(huge))
            .setCrashingPods(0, PulseOuterClass.CrashingPod.newBuilder().setNamespace("a").setName("b").setSince(huge))
            .build()
        val s = PulseMapper.toSnapshot(pulse)
        assertNull(s.notReadyNodes[0].since)
        assertNull(s.crashingPods[0].since)
    }
}
