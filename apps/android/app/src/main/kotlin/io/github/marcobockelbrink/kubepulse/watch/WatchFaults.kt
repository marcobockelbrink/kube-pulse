package io.github.marcobockelbrink.kubepulse.watch

import android.content.res.Resources
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.NodeState
import io.github.marcobockelbrink.kubepulse.core.ProblemPod
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLog
import io.github.marcobockelbrink.kubepulse.core.push.PushDetails
import io.github.marcobockelbrink.kubepulse.core.saturatedSum
import io.github.marcobockelbrink.kubepulse.core.watch.WatchFault
import io.github.marcobockelbrink.kubepulse.ui.ClusterSummary
import io.github.marcobockelbrink.kubepulse.ui.podProblems
import io.github.marcobockelbrink.kubepulse.ui.stuckReason

/** Mehr nimmt die Uhr nicht an (`WatchPayload.parse`). */
private const val MAX_FAULTS = 5
private const val MAX_TEXT = 80

/**
 * Was kaputt ist, in der Reihenfolge Nodes, abstürzende Pods, hängende Pods, Rollouts, und wie viele Fehler nicht dabei
 * sind; nur bei Rot oder Gelb. Zähler und Dauern stehen nicht im Text: Sie ändern sich mit fast jedem Puls und wären auf
 * der Uhr gleich veraltet.
 */
fun watchFaults(res: Resources, s: ClusterSummary): Pair<List<WatchFault>, Int> {
    val p = s.pulse?.takeIf { s.display == DisplayLight.RED || s.display == DisplayLight.YELLOW } ?: return emptyList<WatchFault>() to 0
    // Beitretende Nodes und Nodes in Wartung sind keine Fehler.
    val nodes = p.notReadyNodes.filter { it.state == NodeState.NOT_READY }
    val pods = p.problemGroups().flatMap { it.pods }
    val all = nodes.map { fault(it.name, res.getString(R.string.detail_not_ready)) } +
        pods.filterIsInstance<ProblemPod.Crashing>().map { fault(it.name, res.getString(R.string.detail_pod_crashing), it.pod.reason) } +
        pods.filterIsInstance<ProblemPod.Stuck>().map { fault(it.name, res.getString(R.string.detail_pod_stuck), stuckReason(res, it.pod.reason)) } +
        p.stuckRollouts.map { fault(it.name, stuckRollout(res)) }
    val more = saturatedSum(maxOf(0, all.size - MAX_FAULTS), maxOf(0, p.nodesNotReady - nodes.size), s.hiddenProblemPods, s.hiddenRollouts)
    return all.take(MAX_FAULTS) to more
}

/**
 * Aus den Details einer Mitteilung. Sie nennt Namen und Zähler, aber nicht, welcher Name wozu gehört: Die Art steht
 * deshalb nur dabei, wenn es nur eine gibt.
 */
fun watchFaults(res: Resources, d: PushDetails): Pair<List<WatchFault>, Int> {
    val kinds = listOfNotNull(
        res.getString(R.string.detail_not_ready).takeIf { d.nodesNotReady > 0 },
        res.getString(R.string.detail_pod_crashing).takeIf { d.podsCrashing > 0 },
        res.getString(R.string.detail_pod_stuck).takeIf { d.podsStuck > 0 },
        stuckRollout(res).takeIf { d.rolloutsStuck > 0 },
    )
    val shown = d.names.take(MAX_FAULTS).map { fault(it, kinds.singleOrNull().orEmpty()) }
    val total = saturatedSum(d.nodesNotReady, d.podsCrashing, d.podsStuck, d.rolloutsStuck)
    return shown to maxOf(0, total - shown.size)
}

private fun stuckRollout(res: Resources): String = podProblems(res, crashing = 0, stuck = 0, rollouts = 1).orEmpty()

private fun fault(subject: String, vararg text: String) = WatchFault(
    subject = EventLog.clean(subject, MAX_TEXT),
    text = EventLog.clean(text.filter { it.isNotEmpty() }.joinToString(" · "), MAX_TEXT),
)
