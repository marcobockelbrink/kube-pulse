package io.github.marcobockelbrink.kubepulse.core

import java.time.Instant

/** Spiegel von `kubepulse.v1.Status` (proto: UNSPECIFIED=0, GREEN=1, YELLOW=2, RED=3). */
enum class PulseStatus { UNSPECIFIED, GREEN, YELLOW, RED }

data class NotReadyNode(val name: String, val since: Instant?, val reason: String, val state: NodeState = NodeState.NOT_READY)

/**
 * Abstürzender Pod. [reason] (z. B. „OOMKilled“), [exitCode], [container] und [image] gehören zum ersten
 * abstürzenden Container; ältere Agenten senden sie nicht (leer bzw. `null`). Exit-Code 0 ist ein echter
 * Wert, `null` heißt unbekannt. [image] bleibt auch leer, wenn der Betreiber Images verbirgt.
 */
data class CrashingPod(
    val namespace: String,
    val name: String,
    val restarts: Int,
    val since: Instant?,
    val reason: String = "",
    val exitCode: Int? = null,
    val container: String = "",
    val image: String = "",
    /** Name des hängenden Rollouts im selben Namespace, zu dem der Pod gehört; leer, wenn keiner (oder älterer Agent). */
    val rollout: String = "",
)

/**
 * Pod, der seit fünf Minuten nicht startet. [reason] ist „Unschedulable“ oder der Wartegrund des ersten
 * Containers, der nicht startet (z. B. „ImagePullBackOff“); unbekannte Werte werden gezeigt, wie sie sind.
 */
data class StuckPod(
    val namespace: String,
    val name: String,
    val reason: String,
    val container: String,
    val image: String,
    val since: Instant?,
)

/** Warum ein Rollout hängt (Wire-Werte `crashing`, `not_ready`, `deadline`); was die App nicht kennt, ist [UNKNOWN]. */
enum class RolloutReason {
    CRASHING, NOT_READY, DEADLINE, UNKNOWN;

    companion object {
        fun fromWire(raw: String): RolloutReason = when (raw) {
            "crashing" -> CRASHING
            "not_ready" -> NOT_READY
            "deadline" -> DEADLINE
            else -> UNKNOWN
        }
    }
}

/**
 * Rollout (Deployment, StatefulSet, DaemonSet), der nicht fertig wird. [kind] wie vom Agenten („Deployment“ …),
 * unbekannte Arten unverändert. [ready] bereite neue Pods, [updated] neue Pods, [desired] gewünschte Pods,
 * [restarts] Neustarts der neuen Pods.
 */
data class StuckRollout(
    val namespace: String,
    val name: String,
    val kind: String,
    val reason: RolloutReason,
    val ready: Int,
    val updated: Int,
    val desired: Int,
    val restarts: Int,
    val since: Instant?,
)

/** Node, der arbeitet, aber Aufmerksamkeit braucht (Druck auf Speicher, Platte, Prozesse oder gesperrt). */
data class NodeNotice(
    val name: String,
    val memoryPressure: Boolean = false,
    val diskPressure: Boolean = false,
    val pidPressure: Boolean = false,
    val unschedulable: Boolean = false,
)

/**
 * Kapazität, Reservierung und Verbrauch (`kubepulse.v1.Resources`): CPU in Tausendstel Kernen, Speicher in
 * Bytes. Kapazität ist, was Pods nutzen dürfen; reserviert ist, was der Scheduler vergeben hat. Der
 * Verbrauch ist `null`, wenn der Cluster keinen meldet (kein Metrics-Server oder abgeschaltet). 0 als
 * Kapazität heißt unbekannt.
 */
data class ResourceUse(
    val cpuCapacityMilli: Long = 0,
    val cpuRequestedMilli: Long = 0,
    val cpuUsedMilli: Long? = null,
    val memoryCapacityBytes: Long = 0,
    val memoryRequestedBytes: Long = 0,
    val memoryUsedBytes: Long? = null,
    /** Pods, die ihre Reservierung halten, und wie viele Pods Platz haben. */
    val pods: Int = 0,
    val podsCapacity: Int = 0,
)

/** Auslastung eines Nodes. */
data class NodeResourceUse(val name: String, val resources: ResourceUse)

/** Ein Pod mit Problem für die Liste im Detail: stürzt ab oder hängt. */
sealed interface ProblemPod {
    val namespace: String
    val name: String

    data class Crashing(val pod: CrashingPod) : ProblemPod {
        override val namespace: String get() = pod.namespace
        override val name: String get() = pod.name
    }

    data class Stuck(val pod: StuckPod) : ProblemPod {
        override val namespace: String get() = pod.namespace
        override val name: String get() = pod.name
    }
}

/** Die Pods mit Problemen eines Namespace. */
data class ProblemGroup(val namespace: String, val pods: List<ProblemPod>)

/** Summe, die bei [Int.MAX_VALUE] bzw. [Int.MIN_VALUE] stehen bleibt, statt überzulaufen. */
fun saturatedSum(vararg parts: Int): Int =
    parts.fold(0L) { sum, part -> sum + part }.coerceIn(Int.MIN_VALUE.toLong(), Int.MAX_VALUE.toLong()).toInt()

/**
 * Zeiten, die die App anzeigt: ab 1970-01-01T00:00:01Z bis Ende des Jahres 9999. Alles andere (auch die 0
 * eines nicht gesetzten Felds) gilt als unbekannt; so kann keine Zeit vom Agenten eine Rechnung sprengen.
 */
object ShownTime {
    const val MIN_EPOCH_SECOND = 1L

    /** 9999-12-31T23:59:59Z. */
    const val MAX_EPOCH_SECOND = 253_402_300_799L

    fun isShown(epochSecond: Long): Boolean = epochSecond in MIN_EPOCH_SECOND..MAX_EPOCH_SECOND

    fun isShown(at: Instant): Boolean = isShown(at.epochSecond)
}

/** Ein Puls des Agenten (Feldnamen wie `kubepulse.v1.Pulse`, ohne Agenten-Zeitstempel). */
data class PulseSnapshot(
    val status: PulseStatus,
    val intervalSeconds: Int,
    val podsTotal: Int = 0,
    val podsRunning: Int = 0,
    val podsPending: Int = 0,
    val podsFailed: Int = 0,
    val podsSucceeded: Int = 0,
    val podsUnknown: Int = 0,
    val nodesTotal: Int = 0,
    val nodesReady: Int = 0,
    val notReadyNodes: List<NotReadyNode> = emptyList(),
    /** Nicht bereite Nodes, die beitreten (jünger als die Anlaufzeit); 0 bei älteren Agenten. Färben nicht rot. */
    val nodesJoining: Int = 0,
    /** Nicht bereite Nodes in Wartung (gesperrt, innerhalb der Wartungsfrist); 0 bei älteren Agenten. Färben nicht rot. */
    val nodesMaintenance: Int = 0,
    val crashingPods: List<CrashingPod> = emptyList(),
    val podsCrashing: Int = 0,
    /** Hängende Pods (höchstens 20, der am längsten hängende zuerst); leer bei älteren Agenten. */
    val stuckPods: List<StuckPod> = emptyList(),
    /** Gesamtzahl hängender Pods, auch über die Liste hinaus. */
    val podsStuck: Int = 0,
    /** Hängende Rollouts (höchstens 20, der am längsten hängende zuerst); leer bei älteren Agenten. */
    val stuckRollouts: List<StuckRollout> = emptyList(),
    /** Gesamtzahl hängender Rollouts, auch über die Liste hinaus. */
    val rolloutsStuck: Int = 0,
    /** Hinweise an Nodes (höchstens 20); sie ändern die Ampel nie. */
    val nodeNotices: List<NodeNotice> = emptyList(),
    /** Gesamtzahl der Nodes mit Hinweis, auch über die Liste hinaus. */
    val nodesNoticed: Int = 0,
    /** Auslastung des ganzen Clusters; `null` bei älteren Agenten. Sie ändert die Ampel nie. */
    val resources: ResourceUse? = null,
    /** Auslastung je Node (höchstens 20, der am stärksten ausgelastete zuerst). */
    val nodeResources: List<NodeResourceUse> = emptyList(),
    val agentVersion: String = "",
    /** Protokollstufe des Agenten; 0 = Feld fehlt (alter Agent) = Stufe 1. */
    val protocolLevel: Int = 0,
    /** Niedrigste App-Stufe, die der Agent bedient; 0 = Feld fehlt = Stufe 1. */
    val minAppLevel: Int = 0,
    val cve: CveCheck = CveCheck.AGENT_TOO_OLD,
    /** Kern-Zertifikate; `null` bei einem Agenten ohne die Prüfung. Sie ändern die Ampel nie. */
    val certs: CertCheck? = null,
    /** Laufendes rollendes Plattform-Update; `null` ohne Update und bei Agenten ohne das Feld. Es ändert die Ampel nie. */
    val platformUpdate: PlatformUpdate? = null,
    /** Versionen im Cluster; `null` bei älteren Agenten. Sie ändern die Ampel nie. */
    val clusterInfo: ClusterInfo? = null,
) {
    /**
     * Abstürzende bzw. hängende Pods für jede Anzeige: nie weniger, als gelistet sind (ein Agent, der eine
     * Liste, aber keine oder eine kleinere Zahl sendet, ergäbe sonst „0 Pods crashen“ über einer Liste).
     */
    val crashingCount: Int get() = maxOf(podsCrashing, crashingPods.size)
    val stuckCount: Int get() = maxOf(podsStuck, stuckPods.size)

    /** Nodes, die wirklich nicht bereit sind (rot): ohne die beitretenden und die in Wartung; nie negativ. */
    val nodesNotReady: Int get() = maxOf(0, nodesTotal - nodesReady - joiningShown - maintenanceShown)

    /** Beitretende Nodes für jede Anzeige: nie mehr, als nicht bereit sind (wie iOS `NodeCounts`). */
    val joiningShown: Int get() = nodesJoining.coerceIn(0, maxOf(0, nodesTotal - nodesReady))

    /** Nodes in Wartung für jede Anzeige: nie mehr, als nach den beitretenden noch nicht bereit sind. */
    val maintenanceShown: Int get() = nodesMaintenance.coerceIn(0, maxOf(0, nodesTotal - nodesReady - joiningShown))

    /** Hängende Rollouts für jede Anzeige: nie weniger, als gelistet sind. Rollouts zählen nicht zu [problemCount]. */
    val rolloutCount: Int get() = maxOf(rolloutsStuck, stuckRollouts.size)

    /** Alle Pods mit Problemen. Die Summe läuft nie über (riesige Zahlen eines kaputten Agenten). */
    val problemCount: Int get() = saturatedSum(crashingCount, stuckCount)

    /** [protocolLevel], 0 als 1 gelesen. */
    val effectiveProtocolLevel: Int get() = Protocol.effective(protocolLevel)

    /** [minAppLevel], 0 als 1 gelesen. */
    val effectiveMinAppLevel: Int get() = Protocol.effective(minAppLevel)

    /**
     * Abstürzende und hängende Pods je Namespace: der Namespace mit den meisten Problemen zuerst, bei
     * Gleichstand nach Name. In der Gruppe erst die abstürzenden, dann die hängenden (Reihenfolge des Agenten).
     */
    fun problemGroups(): List<ProblemGroup> =
        (crashingPods.map(ProblemPod::Crashing) + stuckPods.map(ProblemPod::Stuck))
            .groupBy { it.namespace }
            .map { (namespace, pods) -> ProblemGroup(namespace, pods) }
            .sortedWith(compareByDescending<ProblemGroup> { it.pods.size }.thenBy { it.namespace })
}

sealed interface ClusterState {
    /** Letzter Puls; [receivedAt] ist die lokale Empfangszeit. */
    data class Live(val pulse: PulseSnapshot, val receivedAt: Instant) : ClusterState
    data object NoConnection : ClusterState
    data object LoginRequired : ClusterState
    data object DeviceExpired : ClusterState
    /** Der Agent lehnt den Zugriff ab (RBAC). */
    data object NotAuthorized : ClusterState

    /** Der Agent verlangt eine neuere App (mindestens Protokollstufe [minAppLevel]). */
    data class UpdateRequired(val minAppLevel: Int) : ClusterState

    /** Der Agent liegt unter [Protocol.MIN_AGENT_LEVEL]: Admin muss ihn aktualisieren. */
    data object AgentTooOld : ClusterState

    /** Nur Einladung: der Agent hat den Zugang dieses Geräts entzogen (`revoked`); nur eine neue Einladung hilft. */
    data object AccessRevoked : ClusterState
}
