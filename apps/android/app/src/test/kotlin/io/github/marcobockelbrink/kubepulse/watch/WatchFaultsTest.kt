package io.github.marcobockelbrink.kubepulse.watch

import android.content.res.Resources
import androidx.test.core.app.ApplicationProvider
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.CrashingPod
import io.github.marcobockelbrink.kubepulse.core.NodeState
import io.github.marcobockelbrink.kubepulse.core.NotReadyNode
import io.github.marcobockelbrink.kubepulse.core.PlatformUpdate
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.RolloutReason
import io.github.marcobockelbrink.kubepulse.core.StuckPod
import io.github.marcobockelbrink.kubepulse.core.StuckRollout
import io.github.marcobockelbrink.kubepulse.core.push.PushDetails
import io.github.marcobockelbrink.kubepulse.core.watch.WatchFault
import io.github.marcobockelbrink.kubepulse.ui.ClusterSummary
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.time.Instant

/** Aus Puls und Mitteilung werden Kurzfehler für die Uhr. */
@RunWith(RobolectricTestRunner::class)
@Config(qualifiers = "de")
class WatchFaultsTest {
    private val res: Resources = ApplicationProvider.getApplicationContext<android.app.Application>().resources
    private val now = Instant.ofEpochSecond(1_766_500_000)

    private fun crash(name: String, reason: String, restarts: Int = 3) = CrashingPod("shop", name, restarts, now, reason)

    /** Ein Node, drei abstürzende Pods (einer nur gezählt), zwei hängende Pods, ein Rollout: 7 Fehler. */
    private fun broken(status: PulseStatus = PulseStatus.RED) = PulseSnapshot(
        status, 15,
        nodesTotal = 5, nodesReady = 2, nodesJoining = 1, nodesMaintenance = 1,
        notReadyNodes = listOf(
            NotReadyNode("worker-5", now, "", NodeState.JOINING),
            NotReadyNode("worker-6", now, "", NodeState.MAINTENANCE),
            NotReadyNode("worker-4", now, "KubeletNotReady"),
        ),
        crashingPods = listOf(crash("api-1", "OOMKilled"), crash("checkout-1", "")), podsCrashing = 3,
        stuckPods = listOf(
            StuckPod("shop", "bild-0", "ImagePullBackOff", "", "", now),
            StuckPod("shop", "loki-0", "Unschedulable", "", "", now),
        ),
        podsStuck = 2,
        stuckRollouts = listOf(StuckRollout("shop", "web", "Deployment", RolloutReason.DEADLINE, 1, 1, 3, 0, now)), rolloutsStuck = 1,
    )

    private fun faults(p: PulseSnapshot, ageSeconds: Long = 0) =
        watchFaults(res, ClusterSummary(ClusterState.Live(p, now.minusSeconds(ageSeconds)), now))

    @Test
    fun faultsInOrder() {
        val (shown, more) = faults(broken())
        assertEquals(
            listOf(
                WatchFault("worker-4", "nicht bereit"),
                WatchFault("api-1", "stürzt ab · OOMKilled"),
                WatchFault("checkout-1", "stürzt ab"),
                WatchFault("bild-0", "hängt · Image nicht ladbar"),
                WatchFault("loki-0", "hängt · passt auf keinen Node"),
            ),
            shown,
        )
        assertEquals(2, more)

        val rollout = faults(broken(PulseStatus.YELLOW).copy(nodesTotal = 0, nodesReady = 0, notReadyNodes = emptyList(), crashingPods = emptyList(), podsCrashing = 0, stuckPods = emptyList(), podsStuck = 0))
        assertEquals(listOf(WatchFault("web", "1 Rollout hängt")) to 0, rollout)
    }

    @Test
    fun hugeCountsDoNotOverflow() {
        val (shown, more) = faults(broken().copy(podsCrashing = Int.MAX_VALUE, podsStuck = Int.MAX_VALUE, rolloutsStuck = Int.MAX_VALUE))
        assertEquals(5, shown.size)
        assertEquals(Int.MAX_VALUE, more)
    }

    @Test
    fun textsAreCleanAndShort() {
        val p = broken().copy(
            notReadyNodes = listOf(NotReadyNode("node\u202E\u0007" + "x".repeat(300), now, "")),
            crashingPods = listOf(crash("a\nb\u200B", "💥".repeat(300))),
        )
        val shown = faults(p).first
        assertTrue(shown.first().subject.startsWith("nodexxx"))
        for (s in shown.flatMap { listOf(it.subject, it.text) }) {
            assertTrue(s.codePointCount(0, s.length) <= 80)
            assertFalse(s.codePoints().anyMatch { Character.getType(it).toByte() in listOf(Character.CONTROL, Character.FORMAT) })
        }
    }

    /** Neustarts ändern sich dauernd; stünden sie im Text, ginge jeder Puls an die Uhr. */
    @Test
    fun textsDoNotChangeWithCounters() {
        val later = broken().let { p -> p.copy(crashingPods = p.crashingPods.map { it.copy(restarts = it.restarts + 5) }) }
        assertEquals(faults(broken()), faults(later))
    }

    @Test
    fun noFaultsUnlessRedOrYellow() {
        val none = emptyList<WatchFault>() to 0
        assertEquals("grün", none, faults(broken(PulseStatus.GREEN)))
        assertEquals("veraltet", none, faults(broken(), ageSeconds = 3600))
        assertEquals("blau", none, faults(broken(PulseStatus.YELLOW).copy(platformUpdate = PlatformUpdate(now, 3, 14))))
        assertEquals("ohne Verbindung", none, watchFaults(res, ClusterSummary(ClusterState.NoConnection, now)))
    }

    @Test
    fun pushDetailsBecomeFaults() {
        assertEquals(
            listOf(WatchFault("api", "stürzt ab"), WatchFault("db", "stürzt ab")) to 3,
            watchFaults(res, PushDetails(nodesNotReady = 0, podsCrashing = 5, names = listOf("api", "db"))),
        )
        assertEquals(listOf(WatchFault("n1", "nicht bereit")) to 0, watchFaults(res, PushDetails(1, 0, listOf("n1"))))
        assertEquals(listOf(WatchFault("p", "hängt")) to 0, watchFaults(res, PushDetails(0, 0, listOf("p"), podsStuck = 1)))
        assertEquals(listOf(WatchFault("web", "1 Rollout hängt")) to 0, watchFaults(res, PushDetails(0, 0, listOf("web"), rolloutsStuck = 1)))
        // Zwei Arten: Welcher Name wozu gehört, steht nicht in der Mitteilung.
        assertEquals(
            listOf(WatchFault("n1", ""), WatchFault("api", "")) to 1,
            watchFaults(res, PushDetails(nodesNotReady = 1, podsCrashing = 2, names = listOf("n1", "api"))),
        )
        assertEquals(emptyList<WatchFault>() to Int.MAX_VALUE, watchFaults(res, PushDetails(Int.MAX_VALUE, Int.MAX_VALUE, emptyList())))
    }
}
