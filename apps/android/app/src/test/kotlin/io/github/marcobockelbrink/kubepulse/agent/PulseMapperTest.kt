package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.Timestamp
import io.github.marcobockelbrink.kubepulse.core.CertEntry
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.CrashingPod
import io.github.marcobockelbrink.kubepulse.core.CveState
import io.github.marcobockelbrink.kubepulse.core.KubeletCerts
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.NodeNotice
import io.github.marcobockelbrink.kubepulse.core.NodeState
import io.github.marcobockelbrink.kubepulse.core.NodeResourceUse
import io.github.marcobockelbrink.kubepulse.core.NotReadyNode
import io.github.marcobockelbrink.kubepulse.core.PlatformUpdate
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.ResourceUse
import io.github.marcobockelbrink.kubepulse.core.StuckPod
import io.github.marcobockelbrink.kubepulse.core.StuckRollout
import io.github.marcobockelbrink.kubepulse.core.RolloutReason
import io.github.marcobockelbrink.kubepulse.core.VersionCount
import io.github.marcobockelbrink.kubepulse.core.light
import kubepulse.v1.PulseOuterClass
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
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

    private fun withUpdate(f: PulseOuterClass.PlatformUpdate.Builder.() -> Unit): PulseSnapshot =
        PulseMapper.toSnapshot(fullPulse().setPlatformUpdate(PulseOuterClass.PlatformUpdate.newBuilder().apply(f)).build())

    private val updateSince = Instant.parse("2026-12-22T17:21:00Z")

    /** Ohne das Feld (älterer Agent, kein Update) verhält sich der Puls wie bisher: kein Update. */
    @Test
    fun pulseWithoutPlatformUpdateHasNone() {
        val s = PulseMapper.toSnapshot(fullPulse().build())
        assertNull(s.platformUpdate)
        assertEquals(PulseStatus.RED, s.status)
    }

    @Test
    fun mapsPlatformUpdate() {
        val u = withUpdate { since = ts(updateSince); nodesDone = 3; nodesTotal = 14 }.platformUpdate
        assertEquals(PlatformUpdate(updateSince, 3, 14), u)
    }

    /** Das Feld ändert die Ampel des Pulses nie. */
    @Test
    fun platformUpdateNeverChangesTheStatus() {
        val s = withUpdate { since = ts(updateSince); nodesDone = 3; nodesTotal = 14 }
        assertEquals(PulseStatus.RED, s.status)
    }

    /** 20 von 14 wird 14 von 14. */
    @Test
    fun doneIsCappedAtTotal() {
        assertEquals(PlatformUpdate(updateSince, 14, 14), withUpdate { since = ts(updateSince); nodesDone = 20; nodesTotal = 14 }.platformUpdate)
    }

    /** Negative Zahlen eines kaputten Agenten: 0 von 0. */
    @Test
    fun negativeNumbersBecomeZero() {
        assertEquals(PlatformUpdate(updateSince, 0, 0), withUpdate { since = ts(updateSince); nodesDone = -1; nodesTotal = -5 }.platformUpdate)
        assertEquals(PlatformUpdate(updateSince, 0, 14), withUpdate { since = ts(updateSince); nodesDone = -3; nodesTotal = 14 }.platformUpdate)
    }

    /** Eine riesige Gesamtzahl wird wie alle Anzahlen begrenzt. */
    @Test
    fun hugeTotalIsCapped() {
        val u = withUpdate { since = ts(updateSince); nodesDone = Int.MAX_VALUE; nodesTotal = Int.MAX_VALUE }.platformUpdate
        assertEquals(PlatformUpdate(updateSince, PulseMapper.MAX_COUNT, PulseMapper.MAX_COUNT), u)
    }

    /** Ohne Beginn (Feld fehlt, 0) und nach dem Jahr 9999 ist der Beginn unbekannt, das Update bleibt. */
    @Test
    fun missingOrSillySinceIsUnknown() {
        val afterYear9999 = Timestamp.newBuilder().setSeconds(253_402_300_800L).build()
        assertEquals(PlatformUpdate(null, 3, 14), withUpdate { nodesDone = 3; nodesTotal = 14 }.platformUpdate)
        assertEquals(PlatformUpdate(null, 3, 14), withUpdate { since = Timestamp.newBuilder().setSeconds(0).build(); nodesDone = 3; nodesTotal = 14 }.platformUpdate)
        assertEquals(PlatformUpdate(null, 3, 14), withUpdate { since = afterYear9999; nodesDone = 3; nodesTotal = 14 }.platformUpdate)
    }

    /** Ein leeres, aber gesetztes Feld ist ein Update ohne Zahlen: 0 von 0. */
    @Test
    fun emptyButPresentFieldIsAnUpdateWithoutNumbers() {
        assertEquals(PlatformUpdate(null, 0, 0), withUpdate { }.platformUpdate)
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

    private fun pulseWithSince(seconds: Long): PulseSnapshot {
        val t = Timestamp.newBuilder().setSeconds(seconds).build()
        return PulseMapper.toSnapshot(
            PulseOuterClass.Pulse.newBuilder()
                .addNotReadyNodes(PulseOuterClass.NotReadyNode.newBuilder().setName("n").setSince(t))
                .addCrashingPods(PulseOuterClass.CrashingPod.newBuilder().setNamespace("a").setName("b").setSince(t))
                .addStuckPods(PulseOuterClass.StuckPod.newBuilder().setNamespace("a").setName("c").setSince(t))
                .build(),
        )
    }

    private fun sinces(s: PulseSnapshot) = listOf(s.notReadyNodes[0].since, s.crashingPods[0].since, s.stuckPods[0].since)

    /**
     * Zeiten, die kein Kalender zeigen kann (10^16 Sekunden passen in ein Instant, aber nicht in Millisekunden),
     * und die 0 eines nicht gesetzten Felds gelten als unbekannt: Die App zeigt dann keine Zeit, statt abzustürzen.
     */
    @Test
    fun absurdTimestampsAreUnknown() {
        for (seconds in listOf(10_000_000_000_000_000L, -10_000_000_000_000_000L, 0L, -1L, Long.MIN_VALUE)) {
            assertEquals("seconds=$seconds", listOf<Instant?>(null, null, null), sinces(pulseWithSince(seconds)))
        }
        // Grenzen des Fensters: ab 1970-01-01T00:00:01Z bis Ende des Jahres 9999.
        val last = Instant.parse("9999-12-31T23:59:59Z")
        assertEquals(List(3) { Instant.ofEpochSecond(1) }, sinces(pulseWithSince(1)))
        assertEquals(List(3) { last }, sinces(pulseWithSince(last.epochSecond)))
        assertEquals(listOf<Instant?>(null, null, null), sinces(pulseWithSince(last.epochSecond + 1)))
    }

    /** Nanosekunden außerhalb von 0 bis 999 999 999 (kaputter Agent) verschieben die Zeit nicht. */
    @Test
    fun oddNanosDoNotMoveTheTime() {
        val odd = Timestamp.newBuilder().setSeconds(podSince.epochSecond).setNanos(Int.MIN_VALUE).build()
        assertEquals(podSince, PulseMapper.instant(odd))
        assertEquals(podSince.plusNanos(999_999_999), PulseMapper.instant(odd.toBuilder().setNanos(Int.MAX_VALUE).build()))
    }

    /** Jede Zahl vom Agenten liegt zwischen 0 und einer Million: nichts kann beim Addieren überlaufen. */
    @Test
    fun countsAreClamped() {
        val max = Int.MAX_VALUE
        val res = PulseOuterClass.Resources.newBuilder().setPods(max).setPodsCapacity(max)
        val huge = PulseMapper.toSnapshot(
            PulseOuterClass.Pulse.newBuilder()
                .setPodsTotal(max).setPodsRunning(max).setPodsPending(max).setPodsFailed(max).setPodsSucceeded(max).setPodsUnknown(max)
                .setNodesTotal(max).setNodesReady(max).setPodsCrashing(max).setPodsStuck(max).setNodesNoticed(max)
                .addCrashingPods(PulseOuterClass.CrashingPod.newBuilder().setNamespace("a").setName("b").setRestarts(max))
                .setResources(res)
                .addNodeResources(PulseOuterClass.NodeResources.newBuilder().setName("n").setResources(res))
                .build(),
        )
        val million = 1_000_000
        assertEquals(
            List(15) { million },
            listOf(
                huge.podsTotal, huge.podsRunning, huge.podsPending, huge.podsFailed, huge.podsSucceeded, huge.podsUnknown,
                huge.nodesTotal, huge.nodesReady, huge.podsCrashing, huge.podsStuck, huge.nodesNoticed,
                huge.crashingPods[0].restarts, huge.resources!!.pods, huge.resources!!.podsCapacity, huge.nodeResources[0].resources.pods,
            ),
        )
        assertEquals(2 * million, huge.problemCount)

        val min = Int.MIN_VALUE
        val negative = PulseMapper.toSnapshot(
            PulseOuterClass.Pulse.newBuilder()
                .setPodsTotal(min).setPodsRunning(-1).setPodsPending(min).setPodsFailed(min).setPodsSucceeded(min).setPodsUnknown(min)
                .setNodesTotal(min).setNodesReady(-7).setPodsCrashing(min).setPodsStuck(-3).setNodesNoticed(min)
                .addCrashingPods(PulseOuterClass.CrashingPod.newBuilder().setNamespace("a").setName("b").setRestarts(min))
                .build(),
        )
        assertEquals(
            List(12) { 0 },
            listOf(
                negative.podsTotal, negative.podsRunning, negative.podsPending, negative.podsFailed, negative.podsSucceeded,
                negative.podsUnknown, negative.nodesTotal, negative.nodesReady, negative.podsCrashing, negative.podsStuck,
                negative.nodesNoticed, negative.crashingPods[0].restarts,
            ),
        )
    }

    /** Die Version des Agenten steht in den Cluster-Einstellungen: gesäubert und höchstens 64 Zeichen. */
    @Test
    fun agentVersionIsSanitisedAndCapped() {
        assertEquals("0.6.0 evil", PulseMapper.toSnapshot(fullPulse().setAgentVersion("0.6.0\n\u202Eevil\u200B").build()).agentVersion)
        assertEquals("v".repeat(64), PulseMapper.toSnapshot(fullPulse().setAgentVersion("v".repeat(5000)).build()).agentVersion)
        assertEquals("", PulseMapper.toSnapshot(fullPulse().setAgentVersion("\u200B\u00A0").build()).agentVersion)
    }

    private val stuckSince = Instant.parse("2026-12-10T08:50:00Z")

    /** Angaben zum Absturz; Exit-Code 0 ist ein echter Wert, ein fehlender bleibt unbekannt. */
    @Test
    fun mapsCrashDetails() {
        val pulse = PulseOuterClass.Pulse.newBuilder()
            .addCrashingPods(
                PulseOuterClass.CrashingPod.newBuilder().setNamespace("owncloud").setName("appregistry").setRestarts(4).setSince(ts(podSince))
                    .setReason("OOMKilled").setExitCode(137).setContainer("registry").setImage("registry.example.org/app:1.2"),
            )
            .addCrashingPods(PulseOuterClass.CrashingPod.newBuilder().setNamespace("a").setName("zero").setReason("Completed").setExitCode(0))
            .addCrashingPods(PulseOuterClass.CrashingPod.newBuilder().setNamespace("a").setName("waiting").setReason("CrashLoopBackOff"))
            .build()
        val pods = PulseMapper.toSnapshot(pulse).crashingPods
        assertEquals(CrashingPod("owncloud", "appregistry", 4, podSince, "OOMKilled", 137, "registry", "registry.example.org/app:1.2"), pods[0])
        assertEquals(0, pods[1].exitCode)
        assertNull(pods[2].exitCode)
    }

    @Test
    fun mapsStuckPodsAndNodeNotices() {
        val pulse = PulseOuterClass.Pulse.newBuilder()
            .addStuckPods(
                PulseOuterClass.StuckPod.newBuilder().setNamespace("owncloud").setName("collaboration").setReason("ImagePullBackOff")
                    .setContainer("collab").setImage("registry.example.org/collab:9").setSince(ts(stuckSince)),
            )
            .addStuckPods(PulseOuterClass.StuckPod.newBuilder().setNamespace("monitoring").setName("loki-0").setReason("Unschedulable"))
            .setPodsStuck(7)
            .addNodeNotices(PulseOuterClass.NodeNotice.newBuilder().setName("worker-1").setMemoryPressure(true).setUnschedulable(true))
            .addNodeNotices(PulseOuterClass.NodeNotice.newBuilder().setName("worker-2").setDiskPressure(true).setPidPressure(true))
            .setNodesNoticed(3)
            .build()
        val s = PulseMapper.toSnapshot(pulse)
        assertEquals(
            listOf(
                StuckPod("owncloud", "collaboration", "ImagePullBackOff", "collab", "registry.example.org/collab:9", stuckSince),
                StuckPod("monitoring", "loki-0", "Unschedulable", "", "", null),
            ),
            s.stuckPods,
        )
        assertEquals(7, s.podsStuck)
        assertEquals(
            listOf(
                NodeNotice("worker-1", memoryPressure = true, unschedulable = true),
                NodeNotice("worker-2", diskPressure = true, pidPressure = true),
            ),
            s.nodeNotices,
        )
        assertEquals(3, s.nodesNoticed)
    }

    /** Hinweis ohne ein bekanntes Merkmal (neuere Art von Hinweis): keine Zeile nur mit dem Namen. */
    @Test
    fun nodeNoticeWithoutAnyFlagIsSkipped() {
        val pulse = PulseOuterClass.Pulse.newBuilder()
            .addNodeNotices(PulseOuterClass.NodeNotice.newBuilder().setName("worker-1"))
            .addNodeNotices(PulseOuterClass.NodeNotice.newBuilder().setName("worker-2").setPidPressure(true))
            .setNodesNoticed(2)
            .build()
        val s = PulseMapper.toSnapshot(pulse)
        assertEquals(listOf(NodeNotice("worker-2", pidPressure = true)), s.nodeNotices)
        // … und er zählt auch nicht mit: sonst stünde „+1 weitere“ für einen Node, den die App nie zeigt.
        assertEquals(1, s.nodesNoticed)
    }

    /** Nur ein Hinweis unbekannter Art: gar keine Karte, auch kein „+1 weitere“. */
    @Test
    fun onlyFlaglessNoticeLeavesNothingToShow() {
        val pulse = PulseOuterClass.Pulse.newBuilder()
            .addNodeNotices(PulseOuterClass.NodeNotice.newBuilder().setName("worker-1"))
            .setNodesNoticed(1)
            .build()
        val s = PulseMapper.toSnapshot(pulse)
        assertEquals(emptyList<NodeNotice>(), s.nodeNotices)
        assertEquals(0, s.nodesNoticed)
    }

    /** Die Zahl fällt nie unter die gezeigten Hinweise, auch wenn der Agent zu wenig meldet. */
    @Test
    fun noticedCountNeverDropsBelowTheShownNotices() {
        val pulse = PulseOuterClass.Pulse.newBuilder()
            .addNodeNotices(PulseOuterClass.NodeNotice.newBuilder().setName("worker-1"))
            .addNodeNotices(PulseOuterClass.NodeNotice.newBuilder().setName("worker-2").setPidPressure(true))
            .addNodeNotices(PulseOuterClass.NodeNotice.newBuilder().setName("worker-3").setDiskPressure(true))
            .setNodesNoticed(1)
            .build()
        val s = PulseMapper.toSnapshot(pulse)
        assertEquals(2, s.nodeNotices.size)
        assertEquals(2, s.nodesNoticed)
        // Über die Liste hinaus gezählte Nodes bleiben: 3 gelistet (1 unbekannt), 7 gemeldet → 6.
        assertEquals(6, PulseMapper.toSnapshot(pulse.toBuilder().setNodesNoticed(7).build()).nodesNoticed)
    }

    private val rolloutSince = Instant.parse("2026-12-10T08:45:00Z")

    /** Hängende Rollouts in der Reihenfolge des Agenten; ein crashender Pod nennt seinen Rollout. */
    @Test
    fun mapsStuckRollouts() {
        val pulse = PulseOuterClass.Pulse.newBuilder()
            .addStuckRollouts(
                PulseOuterClass.StuckRollout.newBuilder().setNamespace("shop").setName("web").setKind("Deployment").setReason("not_ready")
                    .setReady(1).setUpdated(3).setDesired(3).setSince(ts(rolloutSince)),
            )
            .addStuckRollouts(
                PulseOuterClass.StuckRollout.newBuilder().setNamespace("db").setName("pg").setKind("StatefulSet").setReason("crashing").setRestarts(5),
            )
            .addStuckRollouts(PulseOuterClass.StuckRollout.newBuilder().setNamespace("a").setName("x").setKind("Rollout").setReason("paused"))
            .setRolloutsStuck(4)
            .addCrashingPods(PulseOuterClass.CrashingPod.newBuilder().setNamespace("db").setName("pg-0").setRestarts(5).setRollout("pg"))
            .build()
        val s = PulseMapper.toSnapshot(pulse)
        assertEquals(
            listOf(
                StuckRollout("shop", "web", "Deployment", RolloutReason.NOT_READY, ready = 1, updated = 3, desired = 3, restarts = 0, since = rolloutSince),
                StuckRollout("db", "pg", "StatefulSet", RolloutReason.CRASHING, ready = 0, updated = 0, desired = 0, restarts = 5, since = null),
                // Unbekannte Art bleibt, wie sie ist; unbekannter Grund wird UNKNOWN.
                StuckRollout("a", "x", "Rollout", RolloutReason.UNKNOWN, ready = 0, updated = 0, desired = 0, restarts = 0, since = null),
            ),
            s.stuckRollouts,
        )
        assertEquals(4, s.rolloutsStuck)
        assertEquals("pg", s.crashingPods.single().rollout)
    }

    /** Zahlen eines Rollouts: nie negativ, nie mehr als eine Million; Texte gesäubert und gekürzt; höchstens 20. */
    @Test
    fun untrustedRolloutsAreTamed() {
        val evil = "a\nb\u202Ec\u0007d"
        val long = "x".repeat(1000)
        val b = PulseOuterClass.Pulse.newBuilder()
            .addStuckRollouts(
                PulseOuterClass.StuckRollout.newBuilder().setNamespace(evil).setName(long).setKind(long).setReason("not_ready")
                    .setReady(-1).setUpdated(Int.MIN_VALUE).setDesired(Int.MAX_VALUE).setRestarts(-5),
            )
            .setRolloutsStuck(Int.MIN_VALUE)
            .addCrashingPods(PulseOuterClass.CrashingPod.newBuilder().setNamespace("a").setName("b").setRollout(evil))
        repeat(30) { n -> b.addStuckRollouts(PulseOuterClass.StuckRollout.newBuilder().setNamespace("a").setName("r-$n")) }
        val s = PulseMapper.toSnapshot(b.build())
        val r = s.stuckRollouts.first()
        assertEquals("a b c d", r.namespace)
        assertEquals("x".repeat(253), r.name)
        assertEquals("x".repeat(64), r.kind)
        assertEquals(listOf(0, 0, 1_000_000, 0), listOf(r.ready, r.updated, r.desired, r.restarts))
        assertEquals("a b c d", s.crashingPods.single().rollout)
        assertEquals(20, s.stuckRollouts.size)
        assertEquals(0, s.rolloutsStuck)
        // Die Anzeige zählt nie weniger, als gelistet ist.
        assertEquals(20, s.rolloutCount)
    }

    /** Älterer Agent: keine hängenden Pods, keine Hinweise, keine Angaben zum Absturz. */
    @Test
    fun oldAgentSendsNoProblemDetails() {
        val s = PulseMapper.toSnapshot(fullPulse().build())
        assertEquals(emptyList<StuckPod>(), s.stuckPods)
        assertEquals(0, s.podsStuck)
        assertEquals(emptyList<NodeNotice>(), s.nodeNotices)
        assertEquals(0, s.nodesNoticed)
        assertEquals(emptyList<StuckRollout>(), s.stuckRollouts)
        assertEquals(0, s.rolloutsStuck)
        for (pod in s.crashingPods) {
            assertEquals(listOf("", null, "", "", ""), listOf(pod.reason, pod.exitCode, pod.container, pod.image, pod.rollout))
        }
    }

    /** Alles vom Agenten ist fremd: Steuer- und Bidi-Zeichen werden Leerzeichen, überlange Texte gekürzt. */
    @Test
    fun untrustedStringsAreSanitisedAndCapped() {
        val evil = "a\nb\u202Ec\u0007d"
        val long = "x".repeat(1000)
        val pulse = PulseOuterClass.Pulse.newBuilder()
            .addNotReadyNodes(PulseOuterClass.NotReadyNode.newBuilder().setName(evil).setReason(long))
            .addCrashingPods(
                PulseOuterClass.CrashingPod.newBuilder().setNamespace(evil).setName(long).setReason(evil).setContainer(evil).setImage(long),
            )
            .addStuckPods(PulseOuterClass.StuckPod.newBuilder().setNamespace(long).setName(evil).setReason(long).setContainer(long).setImage(evil))
            .addNodeNotices(PulseOuterClass.NodeNotice.newBuilder().setName(evil).setDiskPressure(true))
            .addNodeNotices(PulseOuterClass.NodeNotice.newBuilder().setName(long).setDiskPressure(true))
            .build()
        val s = PulseMapper.toSnapshot(pulse)
        val crash = s.crashingPods.single()
        val stuck = s.stuckPods.single()
        val node = s.notReadyNodes.single()
        val shown = listOf(
            node.name, node.reason,
            crash.namespace, crash.name, crash.reason, crash.container, crash.image,
            stuck.namespace, stuck.name, stuck.reason, stuck.container, stuck.image,
        ) + s.nodeNotices.map { it.name }
        for (text in shown) {
            assertFalse(text, text.any { it == '\n' || it == '\u202E' || it == '\u0007' })
            assertEquals(text, true, text.length <= 253)
        }
        assertEquals("a b c d", crash.namespace)
        assertEquals("a b c d", stuck.image)
        assertEquals("a b c d", s.nodeNotices[0].name)
        assertEquals("x".repeat(253), crash.name)
        assertEquals("x".repeat(64), stuck.reason)
        assertEquals("x".repeat(253), crash.image)
    }

    /** Der Agent listet höchstens 20 Einträge; mehr übernimmt die App auch von einem kaputten Agenten nicht. */
    @Test
    fun listsAreCappedAtTwenty() {
        val b = PulseOuterClass.Pulse.newBuilder()
        repeat(500) { n ->
            b.addNotReadyNodes(PulseOuterClass.NotReadyNode.newBuilder().setName("node-$n"))
            b.addCrashingPods(PulseOuterClass.CrashingPod.newBuilder().setNamespace("a").setName("crash-$n"))
            b.addStuckPods(PulseOuterClass.StuckPod.newBuilder().setNamespace("a").setName("stuck-$n"))
            b.addNodeNotices(PulseOuterClass.NodeNotice.newBuilder().setName("notice-$n").setDiskPressure(true))
        }
        val s = PulseMapper.toSnapshot(b.setPodsCrashing(500).setPodsStuck(500).setNodesNoticed(500).build())
        assertEquals(listOf(20, 20, 20, 20), listOf(s.notReadyNodes.size, s.crashingPods.size, s.stuckPods.size, s.nodeNotices.size))
        assertEquals("erste Einträge bleiben", "stuck-0" to "stuck-19", s.stuckPods.first().name to s.stuckPods.last().name)
        assertEquals(listOf(500, 500, 500), listOf(s.podsCrashing, s.podsStuck, s.nodesNoticed))
    }

    private fun resources(): PulseOuterClass.Resources.Builder = PulseOuterClass.Resources.newBuilder()
        .setCpuCapacityMilli(24_000).setCpuRequestedMilli(15_600).setCpuUsedMilli(11_200)
        .setMemoryCapacityBytes(96_000_000_000).setMemoryRequestedBytes(70_000_000_000).setMemoryUsedBytes(68_000_000_000)
        .setPods(212).setPodsCapacity(330)

    /** Auslastung des Clusters und je Node, in der Reihenfolge des Agenten. */
    @Test
    fun mapsResources() {
        val node = PulseOuterClass.Resources.newBuilder().setCpuCapacityMilli(8_000).setCpuRequestedMilli(6_400).setCpuUsedMilli(5_200)
            .setMemoryCapacityBytes(32_000).setMemoryRequestedBytes(27_000).setMemoryUsedBytes(29_000).setPods(84).setPodsCapacity(110)
        val pulse = fullPulse()
            .setResources(resources())
            .addNodeResources(PulseOuterClass.NodeResources.newBuilder().setName("worker-2").setResources(node))
            .addNodeResources(PulseOuterClass.NodeResources.newBuilder().setName("worker-1").setResources(node.clearCpuUsedMilli().clearMemoryUsedBytes()))
            .build()
        val s = PulseMapper.toSnapshot(pulse)
        assertEquals(ResourceUse(24_000, 15_600, 11_200, 96_000_000_000, 70_000_000_000, 68_000_000_000, 212, 330), s.resources)
        assertEquals(
            listOf(
                NodeResourceUse("worker-2", ResourceUse(8_000, 6_400, 5_200, 32_000, 27_000, 29_000, 84, 110)),
                NodeResourceUse("worker-1", ResourceUse(8_000, 6_400, null, 32_000, 27_000, null, 84, 110)),
            ),
            s.nodeResources,
        )
    }

    /** Ohne Metrics-Server fehlt der Verbrauch: unbekannt, nicht 0. Ein gemeldeter Verbrauch von 0 bleibt 0. */
    @Test
    fun missingUsageIsUnknownNotZero() {
        val none = PulseMapper.toSnapshot(fullPulse().setResources(resources().clearCpuUsedMilli().clearMemoryUsedBytes()).build()).resources!!
        assertEquals(listOf(null, null), listOf(none.cpuUsedMilli, none.memoryUsedBytes))
        val zero = PulseMapper.toSnapshot(fullPulse().setResources(resources().setCpuUsedMilli(0).setMemoryUsedBytes(0)).build()).resources!!
        assertEquals(listOf(0L, 0L), listOf(zero.cpuUsedMilli, zero.memoryUsedBytes))
    }

    /** Älterer Agent: keine Auslastung, also auch kein Abschnitt in der App. */
    @Test
    fun oldAgentSendsNoResources() {
        val s = PulseMapper.toSnapshot(fullPulse().build())
        assertNull(s.resources)
        assertEquals(emptyList<NodeResourceUse>(), s.nodeResources)
    }

    /** Fremde Zahlen und Namen: Negatives ist unbekannt bzw. 0, Namen werden gesäubert, die Liste endet bei 20. */
    @Test
    fun untrustedResourcesAreTamed() {
        val odd = PulseOuterClass.Resources.newBuilder()
            .setCpuCapacityMilli(-8_000).setCpuRequestedMilli(-1).setCpuUsedMilli(-5)
            .setMemoryCapacityBytes(-1).setMemoryRequestedBytes(-2).setMemoryUsedBytes(-3)
            .setPods(-4).setPodsCapacity(-110)
        val b = fullPulse().setResources(odd)
        b.addNodeResources(PulseOuterClass.NodeResources.newBuilder().setName("a\nb\u202Ec\u0007d").setResources(odd))
        b.addNodeResources(PulseOuterClass.NodeResources.newBuilder().setName("x".repeat(1000)))
        repeat(500) { n -> b.addNodeResources(PulseOuterClass.NodeResources.newBuilder().setName("node-$n")) }
        val s = PulseMapper.toSnapshot(b.build())

        assertEquals(ResourceUse(0, 0, null, 0, 0, null, 0, 0), s.resources)
        assertEquals(20, s.nodeResources.size)
        assertEquals(NodeResourceUse("a b c d", ResourceUse()), s.nodeResources[0])
        // Ein Node ohne Angaben bleibt in der Liste, mit leeren Zahlen.
        assertEquals(NodeResourceUse("x".repeat(253), ResourceUse()), s.nodeResources[1])
        assertEquals("node-17", s.nodeResources.last().name)
    }

    private fun vuln(id: String, sev: PulseOuterClass.CveSeverity = PulseOuterClass.CveSeverity.CVE_SEVERITY_HIGH) =
        PulseOuterClass.Vulnerability.newBuilder().setId(id).setComponent("kubelet").setSeverity(sev)
            .addCurrent(PulseOuterClass.VersionCount.newBuilder().setVersion("1.31.2").setNodes(6))
            .addFixedVersions("1.31.6").setUrl("https://www.cve.org/CVERecord?id=$id")

    private fun cve(b: PulseOuterClass.CveCheck.Builder) = PulseMapper.toSnapshot(fullPulse().setCve(b).build()).cve

    /** Sicherheitslücken: Zustände, gesäubert, gekappt, nur sichere Links; die Ampel bleibt (wie iOS `CVEList`). */
    @Test
    fun mapsVulnerabilities() {
        val listed = Instant.parse("2026-12-10T07:00:00Z")
        val c = cve(
            PulseOuterClass.CveCheck.newBuilder().setState(PulseOuterClass.CveState.CVE_STATE_OK).setListTime(ts(listed))
                .addVulnerabilities(vuln("CVE-2025-1767"))
                .addVulnerabilities(
                    vuln("CVE-\u202E2025-2", PulseOuterClass.CveSeverity.CVE_SEVERITY_UNSPECIFIED).setUrl("http://evil.example/").setManaged(true)
                        .addCurrent(PulseOuterClass.VersionCount.newBuilder().setVersion("1.31.4").setNodes(-5))
                        .addCurrent(PulseOuterClass.VersionCount.newBuilder().setVersion(" ").setNodes(1)),
                )
                .setVulnerabilitiesTotal(7),
        )
        assertEquals(io.github.marcobockelbrink.kubepulse.core.CveState.OK, c.state)
        assertEquals(listed, c.listTime)
        assertEquals(7, c.total)
        assertEquals(5, c.hidden)
        val (a, b) = c.vulnerabilities
        assertEquals(
            io.github.marcobockelbrink.kubepulse.core.Vulnerability(
                "CVE-2025-1767", "kubelet", io.github.marcobockelbrink.kubepulse.core.CveLevel.HIGH,
                listOf(io.github.marcobockelbrink.kubepulse.core.VersionCount("1.31.2", 6)), listOf("1.31.6"),
                "https://www.cve.org/CVERecord?id=CVE-2025-1767", false,
            ),
            a,
        )
        assertEquals("CVE- 2025-2", b.id)
        assertEquals("ohne Stufe gilt mittel", io.github.marcobockelbrink.kubepulse.core.CveLevel.MEDIUM, b.level)
        assertNull("kein https: kein Link", b.url)
        assertEquals(true, b.managed)
        assertEquals("leere Version fällt weg, negative Nodes 0", listOf("1.31.2" to 6, "1.31.4" to 0), b.current.map { it.version to it.nodes })
        assertEquals(PulseStatus.RED, PulseMapper.toSnapshot(fullPulse().setCve(PulseOuterClass.CveCheck.newBuilder().setState(PulseOuterClass.CveState.CVE_STATE_OK)).build()).status)
    }

    @Test
    fun vulnerabilityStatesAndCaps() {
        assertEquals("ohne Feld: Agent zu alt", CveState.AGENT_TOO_OLD, PulseMapper.toSnapshot(fullPulse().build()).cve.state)
        assertEquals(CveState.AGENT_TOO_OLD, cve(PulseOuterClass.CveCheck.newBuilder()).state)
        assertEquals(CveState.NO_PUSH, cve(PulseOuterClass.CveCheck.newBuilder().setState(PulseOuterClass.CveState.CVE_STATE_NO_PUSH)).state)
        assertEquals(CveState.PENDING, cve(PulseOuterClass.CveCheck.newBuilder().setState(PulseOuterClass.CveState.CVE_STATE_PENDING)).state)
        assertEquals("unbekannter Zustand eines neueren Agenten: wie „noch keine Liste“", CveState.PENDING, cve(PulseOuterClass.CveCheck.newBuilder().setStateValue(42)).state)
        // Ohne Liste keine Funde, auch wenn der Agent welche schickt.
        val noPush = cve(PulseOuterClass.CveCheck.newBuilder().setState(PulseOuterClass.CveState.CVE_STATE_NO_PUSH).addVulnerabilities(vuln("CVE-1")).setVulnerabilitiesTotal(3))
        assertEquals(emptyList<Any>(), noPush.vulnerabilities)
        assertEquals(0, noPush.total)
        // Höchstens 50 Funde, 20 Versionen, 10 Fixes; Gesamtzahl nie kleiner als gelistet, gekappt.
        val many = PulseOuterClass.CveCheck.newBuilder().setState(PulseOuterClass.CveState.CVE_STATE_OK).setVulnerabilitiesTotal(-1)
        repeat(60) { n ->
            many.addVulnerabilities(vuln("CVE-$n").apply {
                repeat(25) { addCurrent(PulseOuterClass.VersionCount.newBuilder().setVersion("1.$it").setNodes(1)) }
                repeat(15) { addFixedVersions("2.$it") }
            })
        }
        val c = cve(many)
        assertEquals(50, c.vulnerabilities.size)
        assertEquals(50, c.total)
        assertEquals(20, c.vulnerabilities[0].current.size)
        assertEquals(10, c.vulnerabilities[0].fixed.size)
        assertEquals(1_000_000, cve(PulseOuterClass.CveCheck.newBuilder().setState(PulseOuterClass.CveState.CVE_STATE_OK).setVulnerabilitiesTotal(Int.MAX_VALUE)).total)
    }

    private val certChecked = Instant.parse("2026-12-20T10:00:00Z")

    private fun cert(vararg sources: Pair<String, String>, notAfter: Instant? = Instant.parse("2027-01-04T00:00:00Z"), lastRead: Instant? = certChecked) =
        PulseOuterClass.Certificate.newBuilder().apply {
            sources.forEach { (k, n) -> addSources(PulseOuterClass.CertSource.newBuilder().setKind(k).setName(n)) }
            setSubject("CN=x")
            notAfter?.let { setNotAfter(ts(it)) }
            lastRead?.let { setLastRead(ts(it)) }
        }

    private fun certs(b: PulseOuterClass.CertCheck.Builder) = PulseMapper.toSnapshot(fullPulse().setCerts(b).build()).certs

    /** Zertifikate: Hauptfundort, weitere Fundorte, Zeiten, Kubelet-Zustand; die Ampel bleibt. */
    @Test
    fun mapsCertificates() {
        val c = certs(
            PulseOuterClass.CertCheck.newBuilder().setCheckedTime(ts(certChecked))
                .setKubeletState(PulseOuterClass.KubeletCertState.KUBELET_CERT_STATE_OK)
                .addCertificates(cert("kubelet" to "node-3"))
                .addCertificates(cert("apiserver" to "10.0.0.10:6443", "webhook-ca" to "wh", "apiservice-ca" to "metrics", lastRead = certChecked.minusSeconds(300)))
                .setCertificatesTotal(5),
        )!!
        assertEquals(certChecked, c.checkedTime)
        assertEquals(KubeletCerts.Ok, c.kubelet)
        assertEquals(5, c.total)
        assertEquals(3, c.hidden)
        val (a, b) = c.certificates
        assertEquals(CertEntry("kubelet", "node-3", 0, Instant.parse("2027-01-04T00:00:00Z"), certChecked), a)
        assertEquals("Hauptfundort zuerst, zwei weitere", listOf("apiserver", "10.0.0.10:6443", 2), listOf(b.kind, b.name, b.moreLocations))
        assertEquals(true, c.isLastReadStale(b))
        assertEquals(PulseStatus.RED, PulseMapper.toSnapshot(fullPulse().setCerts(PulseOuterClass.CertCheck.newBuilder()).build()).status)
    }

    @Test
    fun certificatesStatesAndFallbacks() {
        assertNull("ohne Feld: Agent ohne Prüfung", PulseMapper.toSnapshot(fullPulse().build()).certs)
        val empty = certs(PulseOuterClass.CertCheck.newBuilder())!!
        assertNull("noch nicht geprüft", empty.checkedTime)
        assertNull("Zustand unbekannt: keine Angabe", empty.kubelet)
        fun kubelet(st: PulseOuterClass.KubeletCertState, n: Int = 0) =
            certs(PulseOuterClass.CertCheck.newBuilder().setKubeletState(st).setKubeletsUnreachable(n))!!.kubelet
        assertEquals(KubeletCerts.Off, kubelet(PulseOuterClass.KubeletCertState.KUBELET_CERT_STATE_OFF))
        assertEquals(KubeletCerts.NoAccess, kubelet(PulseOuterClass.KubeletCertState.KUBELET_CERT_STATE_NO_ACCESS))
        assertEquals(KubeletCerts.Partial(2), kubelet(PulseOuterClass.KubeletCertState.KUBELET_CERT_STATE_PARTIAL, 2))
        assertEquals("negativ: 0", KubeletCerts.Partial(0), kubelet(PulseOuterClass.KubeletCertState.KUBELET_CERT_STATE_PARTIAL, -4))
        assertEquals("neuerer Agent: keine Angabe", null, certs(PulseOuterClass.CertCheck.newBuilder().setKubeletStateValue(42))!!.kubelet)
    }

    /** Fremde Werte: gesäubert, gekürzt, gekappt; Einträge ohne Ablauf oder Fundort fallen weg. */
    @Test
    fun certificatesAreSanitisedAndCapped() {
        val b = PulseOuterClass.CertCheck.newBuilder().setCheckedTime(ts(certChecked))
        b.addCertificates(cert("ku\u202Eb\nelet" to "n".repeat(300)))
        b.addCertificates(cert(notAfter = Instant.parse("2027-01-04T00:00:00Z")))
        b.addCertificates(cert("kubelet" to "ohne-ablauf", notAfter = null))
        b.addCertificates(cert("kubelet" to "x", notAfter = Instant.ofEpochSecond(0)))
        b.addCertificates(cert(*Array(1500) { "kubelet" to "n-$it" }))
        repeat(60) { n -> b.addCertificates(cert("kubelet" to "node-$n")) }
        b.setCertificatesTotal(Int.MAX_VALUE)
        val c = certs(b)!!
        assertEquals("die ersten 50 der Liste, davon 47 brauchbar", 47, c.certificates.size)
        assertEquals("ku b elet", c.certificates[0].kind)
        assertEquals(128, c.certificates[0].name.length)
        assertEquals("höchstens 1000 weitere Fundorte", 1_000, c.certificates.first { it.name == "n-0" }.moreLocations)
        assertEquals("ohne Fundort, Ablauf oder gültige Zeit entfällt der Eintrag", 0, c.certificates.count { it.name in listOf("ohne-ablauf", "x") })
        assertEquals(1_000_000, c.total)
        // Gesamtzahl nie kleiner als gelistet.
        val few = certs(PulseOuterClass.CertCheck.newBuilder().addCertificates(cert("kubelet" to "a")).addCertificates(cert("kubelet" to "b")).setCertificatesTotal(-1))!!
        assertEquals(2, few.total)
    }

    private fun nodeState(st: PulseOuterClass.NodeState) = PulseMapper.toSnapshot(
        fullPulse().clearNotReadyNodes().addNotReadyNodes(PulseOuterClass.NotReadyNode.newBuilder().setName("n").setState(st)).build(),
    ).notReadyNodes.single().state

    /** Zustände nicht bereiter Nodes: „tritt bei“, „in Wartung“; 0 (alter Agent) und Unbekanntes gelten als nicht bereit. */
    @Test
    fun mapsNodeStatesAndCounts() {
        assertEquals(NodeState.NOT_READY, nodeState(PulseOuterClass.NodeState.NODE_STATE_NOT_READY))
        assertEquals(NodeState.JOINING, nodeState(PulseOuterClass.NodeState.NODE_STATE_JOINING))
        assertEquals(NodeState.MAINTENANCE, nodeState(PulseOuterClass.NodeState.NODE_STATE_MAINTENANCE))
        assertEquals("alter Agent: nicht bereit", NodeState.NOT_READY, nodeState(PulseOuterClass.NodeState.NODE_STATE_UNSPECIFIED))
        assertEquals(
            "neuerer Agent: nicht bereit", NodeState.NOT_READY,
            PulseMapper.toSnapshot(
                fullPulse().clearNotReadyNodes().addNotReadyNodes(PulseOuterClass.NotReadyNode.newBuilder().setName("n").setStateValue(42)).build(),
            ).notReadyNodes.single().state,
        )
        val s = PulseMapper.toSnapshot(fullPulse().setNodesJoining(1).setNodesMaintenance(2).build())
        assertEquals(1 to 2, s.nodesJoining to s.nodesMaintenance)
        assertEquals("die Ampel bleibt, wie der Agent sie sendet", PulseStatus.RED, s.status)
        val none = PulseMapper.toSnapshot(fullPulse().build())
        assertEquals(0 to 0, none.nodesJoining to none.nodesMaintenance)
        val odd = PulseMapper.toSnapshot(fullPulse().setNodesJoining(-3).setNodesMaintenance(Int.MAX_VALUE).build())
        assertEquals(0 to 1_000_000, odd.nodesJoining to odd.nodesMaintenance)
    }

    private fun withInfo(f: PulseOuterClass.ClusterInfo.Builder.() -> Unit) =
        PulseMapper.toSnapshot(fullPulse().setClusterInfo(PulseOuterClass.ClusterInfo.newBuilder().apply(f)).build())

    private fun versionCount(v: String, n: Int) = PulseOuterClass.VersionCount.newBuilder().setVersion(v).setNodes(n).build()

    /** Versionen kommen gesäubert und gekappt an und ändern die Ampel nicht. */
    @Test
    fun mapsClusterInfo() {
        val eol = Instant.parse("2027-02-28T00:00:00Z")
        val s = withInfo {
            apiServerVersion = "v1.35.6"
            addKubelets(versionCount("v1.35.6", 12)).addKubelets(versionCount("v1.35.4\u202E\n", -3)).addKubelets(versionCount(" ", 1))
            kubeletsTotal = 3
            repeat(10) { addSystems(versionCount("OS $it", 1)) }
            systemsTotal = 12
            newerPatch = "1.35.12"
            supportEnds = ts(eol)
            listTime = ts(updateSince)
        }
        val c = s.clusterInfo!!
        assertEquals("v1.35.6", c.apiServer)
        assertEquals(listOf(VersionCount("v1.35.6", 12), VersionCount("v1.35.4", 0)), c.kubelets)
        assertEquals(1, c.hiddenKubelets)
        assertEquals(5 to 7, c.systems.size to c.hiddenSystems)
        assertEquals("1.35.12", c.newerPatch)
        assertEquals(eol to updateSince, c.supportEnds to c.listTime)
        assertEquals(PulseStatus.RED, s.status)
    }

    /** Älterer Agent, leeres Feld, unsinniges Datum. */
    @Test
    fun clusterInfoWithoutUsableData() {
        assertNull(PulseMapper.toSnapshot(fullPulse().build()).clusterInfo)
        assertNull(withInfo { }.clusterInfo)
        assertNull(withInfo { apiServerVersion = "v1.35.6"; supportEnds = Timestamp.newBuilder().setSeconds(-5).build() }.clusterInfo!!.supportEnds)
        for (seconds in listOf(Long.MIN_VALUE, Long.MAX_VALUE)) {
            val broken = Timestamp.newBuilder().setSeconds(seconds).build()
            val c = withInfo { apiServerVersion = "v1.35.6"; supportEnds = broken; listTime = broken }.clusterInfo!!
            assertEquals("$seconds", null to null, c.supportEnds to c.listTime)
        }
    }

    /** Zu viele Einträge und unsinnige Summen: gekappt, nie negativ. */
    @Test
    fun clusterInfoCapsHugeNumbers() {
        val c = withInfo {
            repeat(500) { addKubelets(versionCount("v1.35.$it", Int.MAX_VALUE)) }
            kubeletsTotal = Int.MIN_VALUE
            addSystems(versionCount("x".repeat(5_000), 1))
            systemsTotal = Int.MAX_VALUE
        }.clusterInfo!!
        assertEquals(5 to 495, c.kubelets.size to c.hiddenKubelets)
        assertEquals(1_000_000, c.kubelets.first().nodes)
        assertTrue(c.systems.single().version.length <= 96)
        assertEquals(999_999, c.hiddenSystems)
    }

    /** Beendeter Support und ein neuer Patch lassen einen grünen Cluster grün. */
    @Test
    fun endedSupportKeepsGreen() {
        val now = Instant.parse("2027-06-01T00:00:00Z")
        val pulse = PulseOuterClass.Pulse.newBuilder().setTimestamp(ts(now)).setIntervalSeconds(15)
            .setPodsTotal(3).setPodsRunning(3).setNodesTotal(1).setNodesReady(1).setStatus(PulseOuterClass.Status.STATUS_GREEN)
            .setClusterInfo(PulseOuterClass.ClusterInfo.newBuilder().setApiServerVersion("v1.35.6").setNewerPatch("1.35.12").setSupportEnds(ts(Instant.parse("2027-02-28T00:00:00Z"))))
        val s = PulseMapper.toSnapshot(pulse.build())
        assertTrue(s.clusterInfo!!.supportEnded(now))
        assertEquals(Light.GREEN, light(ClusterState.Live(s, now), now))
    }
}
