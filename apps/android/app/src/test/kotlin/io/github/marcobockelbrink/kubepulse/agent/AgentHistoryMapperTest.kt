package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.Timestamp
import io.github.marcobockelbrink.kubepulse.core.Light
import kubepulse.v1.PulseOuterClass
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import java.time.Instant

/** `ListEventsResponse` → `AgentHistory`: Zeiten, Farben, Knoten-Ereignisse und Gründe wie iOS (`EventLog.entry(from:)`, `reasons(of:)`). */
class AgentHistoryMapperTest {
    private fun ts(seconds: Long, nanos: Int = 0): Timestamp = Timestamp.newBuilder().setSeconds(seconds).setNanos(nanos).build()

    private fun event(
        id: String = "aaaa",
        time: Timestamp? = ts(1_800_000_000, 123_456_789),
        from: PulseOuterClass.Status = PulseOuterClass.Status.STATUS_GREEN,
        to: PulseOuterClass.Status = PulseOuterClass.Status.STATUS_RED,
        build: PulseOuterClass.PulseEvent.Builder.() -> Unit = {},
    ): PulseOuterClass.PulseEvent = PulseOuterClass.PulseEvent.newBuilder().setId(id).setFrom(from).setTo(to)
        .also { b -> time?.let { b.setTime(it) } }.apply(build).build()

    private fun history(vararg events: PulseOuterClass.PulseEvent, build: PulseOuterClass.ListEventsResponse.Builder.() -> Unit = {}) =
        PulseOuterClass.ListEventsResponse.newBuilder().addAllEvents(events.toList()).apply(build).build().toHistory()

    private fun crashing(ns: String, name: String, restarts: Int) =
        PulseOuterClass.CrashingPod.newBuilder().setNamespace(ns).setName(name).setRestarts(restarts).build()

    private fun stuck(ns: String, name: String, reason: String) =
        PulseOuterClass.StuckPod.newBuilder().setNamespace(ns).setName(name).setReason(reason).build()

    @Test
    fun colorsAndTimeKeepFullPrecision() {
        val e = history(event()).events.single()
        assertEquals("aaaa", e.id)
        assertEquals(Instant.ofEpochSecond(1_800_000_000, 123_456_789), e.time)
        assertEquals(Light.GREEN, e.from)
        assertEquals(Light.RED, e.to)
        assertNull(e.node)
    }

    @Test
    fun unspecifiedStatusIsNullNeverGrey() {
        val start = history(event(from = PulseOuterClass.Status.STATUS_UNSPECIFIED, to = PulseOuterClass.Status.STATUS_GREEN)).events.single()
        assertNull("Start-Eintrag des Agenten: from unbekannt", start.from)
        assertEquals(Light.GREEN, start.to)
        val unknownTo = history(event(to = PulseOuterClass.Status.STATUS_UNSPECIFIED)).events.single()
        assertNull(unknownTo.to)
        val unrecognized = history(event(build = { setFromValue(99) })).events.single()
        assertNull(unrecognized.from)
    }

    @Test
    fun eventWithoutTimeIsDropped() {
        val h = history(event(id = "bbbb", time = null), event(id = "cccc"))
        assertEquals(listOf("cccc"), h.events.map { it.id })
    }

    @Test
    fun eventWithTimeOutsideTheCalendarIsDropped() {
        val h = history(event(id = "bbbb", time = ts(Long.MAX_VALUE)), event(id = "cccc"))
        assertEquals(listOf("cccc"), h.events.map { it.id })
    }

    @Test
    fun recordingTimesKeepFullPrecisionAndAreNullWhenUnset() {
        val h = history(event()) {
            setRecordingSince(ts(1_700_000_000, 5))
            setCoveredSince(ts(1_700_000_100, 999_999_999))
            setTruncatedBefore(ts(1_700_000_200, 1))
        }
        assertEquals(Instant.ofEpochSecond(1_700_000_000, 5), h.recordingSince)
        assertEquals(Instant.ofEpochSecond(1_700_000_100, 999_999_999), h.coveredSince)
        assertEquals(Instant.ofEpochSecond(1_700_000_200, 1), h.truncatedBefore)
        val none = history(event())
        assertNull(none.recordingSince)
        assertNull(none.coveredSince)
        assertNull(none.truncatedBefore)
    }

    @Test
    fun nodeEventsPassRawAndWithoutReasons() {
        val e = history(
            event(id = "dddd", from = PulseOuterClass.Status.STATUS_GREEN, to = PulseOuterClass.Status.STATUS_GREEN) {
                setNodeEvent(PulseOuterClass.NodeEvent.newBuilder().setKind("removed").setName("worker-\u001B2").setReason("autoscaler"))
            },
        ).events.single()
        val node = e.node!!
        assertEquals("removed", node.kind)
        assertEquals("worker-\u001B2", node.name) // roh; säubern macht der Verlauf
        assertEquals("autoscaler", node.reason)
        assertEquals(emptyList<String>(), e.reasons)
    }

    @Test
    fun reasonsForNodesCrashingPodsAndRemainderAsOnIos() {
        val e = history(
            event {
                addNotReadyNodes(PulseOuterClass.NotReadyNode.newBuilder().setName("node-1"))
                addNotReadyNodes(PulseOuterClass.NotReadyNode.newBuilder().setName("no\u001B[2Jde-2\n"))
                addCrashingPods(crashing("kube\u0007-system", "dns\u202E", 4))
                setPodsCrashing(7)
            },
        ).events.single()
        assertEquals(listOf("node-1", "no[2Jde-2", "kube-system/dns (4×)", "+6"), e.reasons)
    }

    @Test
    fun stuckPodsShareOneRemainderWithCrashingPods() {
        val e = history(
            event(to = PulseOuterClass.Status.STATUS_YELLOW) {
                addCrashingPods(crashing("ns", "web", 4))
                setPodsCrashing(3)
                addStuckPods(stuck("shop", "cart-0", "ImagePullBackOff"))
                addStuckPods(stuck("mon", "loki-0", "Unschedulable"))
                setPodsStuck(5)
            },
        ).events.single()
        assertEquals(listOf("ns/web (4×)", "shop/cart-0 [ImagePullBackOff]", "mon/loki-0 [Unschedulable]", "+5"), e.reasons)
    }

    @Test
    fun stuckReasonIsStrippedAndCannotBreakTheFormat() {
        val e = history(
            event(to = PulseOuterClass.Status.STATUS_YELLOW) {
                addStuckPods(stuck("n\u001Bs", "p [od]", "Err [Image]\u202EPull\n"))
            },
        ).events.single()
        assertEquals(listOf("ns/p [od] [Err ImagePull]"), e.reasons)
    }

    @Test
    fun noEventsGivesEmptyHistory() {
        assertEquals(emptyList<Any>(), history().events)
    }
}
