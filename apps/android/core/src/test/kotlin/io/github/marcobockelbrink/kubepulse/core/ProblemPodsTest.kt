package io.github.marcobockelbrink.kubepulse.core

import org.junit.Assert.assertEquals
import org.junit.Test
import java.time.Instant

class ProblemPodsTest {
    private val t = Instant.ofEpochSecond(1_800_000_000)

    private fun crash(ns: String, name: String) = CrashingPod(ns, name, 3, t)
    private fun stuck(ns: String, name: String) = StuckPod(ns, name, "ImagePullBackOff", "c", "", t)

    private fun pulse(crashing: List<CrashingPod>, stuck: List<StuckPod>) =
        PulseSnapshot(status = PulseStatus.YELLOW, intervalSeconds = 15, crashingPods = crashing, stuckPods = stuck)

    /** Je Namespace eine Gruppe; die mit den meisten Problemen zuerst, bei Gleichstand nach Name. */
    @Test
    fun groupsByNamespaceMostProblemsFirst() {
        val groups = pulse(
            crashing = listOf(crash("owncloud", "appregistry"), crash("zeta", "z-1"), crash("owncloud", "authmachine")),
            stuck = listOf(stuck("monitoring", "loki-0"), stuck("owncloud", "collaboration")),
        ).problemGroups()

        assertEquals(listOf("owncloud" to 3, "monitoring" to 1, "zeta" to 1), groups.map { it.namespace to it.pods.size })
    }

    /** In der Gruppe erst die abstürzenden, dann die hängenden Pods, jeweils in der Reihenfolge des Agenten. */
    @Test
    fun keepsAgentOrderCrashingBeforeStuck() {
        val groups = pulse(
            crashing = listOf(crash("a", "second-most"), crash("a", "least")),
            stuck = listOf(stuck("a", "longest")),
        ).problemGroups()

        assertEquals(
            listOf(
                ProblemPod.Crashing(crash("a", "second-most")),
                ProblemPod.Crashing(crash("a", "least")),
                ProblemPod.Stuck(stuck("a", "longest")),
            ),
            groups.single().pods,
        )
        assertEquals(listOf("second-most", "least", "longest"), groups.single().pods.map { it.name })
    }

    /** Älterer Agent: nur abstürzende Pods, keine Angaben; ohne Probleme keine Gruppe. */
    @Test
    fun oldAgentWithoutStuckPods() {
        assertEquals(emptyList<ProblemGroup>(), pulse(emptyList(), emptyList()).problemGroups())
        val g = pulse(listOf(crash("shop", "web")), emptyList()).problemGroups().single()
        assertEquals("shop", g.namespace)
        val pod = (g.pods.single() as ProblemPod.Crashing).pod
        assertEquals(listOf("", null, "", ""), listOf(pod.reason, pod.exitCode, pod.container, pod.image))
    }

    /** Riesige Zahlen (kaputter Agent) laufen beim Addieren nicht über: die Summe bleibt beim größten Wert stehen. */
    @Test
    fun problemCountNeverOverflows() {
        val huge = pulse(emptyList(), emptyList()).copy(podsCrashing = Int.MAX_VALUE, podsStuck = Int.MAX_VALUE)
        assertEquals(Int.MAX_VALUE, huge.problemCount)
        assertEquals(5, huge.copy(podsCrashing = 2, podsStuck = 3).problemCount)
    }

    /** Hängende Rollouts: nie weniger, als gelistet sind; ältere Agenten senden keine. */
    @Test
    fun rolloutCountIsNeverBelowTheList() {
        val web = StuckRollout("shop", "web", "Deployment", RolloutReason.NOT_READY, ready = 1, updated = 3, desired = 3, restarts = 0, since = t)
        val p = pulse(emptyList(), emptyList())
        assertEquals(0, p.rolloutCount)
        assertEquals(1, p.copy(stuckRollouts = listOf(web)).rolloutCount)
        assertEquals(7, p.copy(stuckRollouts = listOf(web), rolloutsStuck = 7).rolloutCount)
        // Rollouts sind keine Pods: die Zahl der Pods mit Problemen bleibt.
        assertEquals(0, p.copy(stuckRollouts = listOf(web), rolloutsStuck = 7).problemCount)
    }

    /** Gründe vom Draht; was die App nicht kennt (neuerer Agent), ist UNKNOWN. */
    @Test
    fun rolloutReasonsFromWire() {
        assertEquals(
            listOf(RolloutReason.CRASHING, RolloutReason.NOT_READY, RolloutReason.DEADLINE, RolloutReason.UNKNOWN, RolloutReason.UNKNOWN),
            listOf("crashing", "not_ready", "deadline", "paused", "").map(RolloutReason::fromWire),
        )
    }
}
