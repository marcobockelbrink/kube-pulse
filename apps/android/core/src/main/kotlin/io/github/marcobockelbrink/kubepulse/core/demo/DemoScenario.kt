package io.github.marcobockelbrink.kubepulse.core.demo

import io.github.marcobockelbrink.kubepulse.core.CertCheck
import io.github.marcobockelbrink.kubepulse.core.CertEntry
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.ClusterInfo
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.CrashingPod
import io.github.marcobockelbrink.kubepulse.core.CveCheck
import io.github.marcobockelbrink.kubepulse.core.CveLevel
import io.github.marcobockelbrink.kubepulse.core.CveState
import io.github.marcobockelbrink.kubepulse.core.KubeletCerts
import io.github.marcobockelbrink.kubepulse.core.NodeNotice
import io.github.marcobockelbrink.kubepulse.core.NodeResourceUse
import io.github.marcobockelbrink.kubepulse.core.NodeState
import io.github.marcobockelbrink.kubepulse.core.NotReadyNode
import io.github.marcobockelbrink.kubepulse.core.PlatformUpdate
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.ResourceUse
import io.github.marcobockelbrink.kubepulse.core.RolloutReason
import io.github.marcobockelbrink.kubepulse.core.StuckPod
import io.github.marcobockelbrink.kubepulse.core.StuckRollout
import io.github.marcobockelbrink.kubepulse.core.VersionCount
import io.github.marcobockelbrink.kubepulse.core.Vulnerability
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLog
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind
import java.net.URI
import java.time.Duration
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.UUID

/** Ein erfundener Cluster des Demo-Modus mit seinem Zustand. */
data class DemoCluster(
    val config: ClusterConfig,
    val enrolledAt: Instant,
    val deviceNotAfter: Instant,
    val signedInAs: String,
    val state: ClusterState,
    /** Nur für Vorschauen ([DemoPreview]): ohne Verbindung und „schläft“ bis dahin (kein Relay nötig). */
    val sleepingUntil: Instant? = null,
)

/**
 * Feste Zustände nur für Bildschirmfotos (Debug-Builds, siehe `MainActivity`); die Demo für Nutzer zeigt immer das
 * Drehbuch. Wie iOS `-KPDemo updating` und `-KPDemoSleeping`.
 */
enum class DemoPreview { UPDATING, UPDATING_WITH_SLEEPING }

/**
 * Erfundene Cluster für den Demo-Modus (wie `DemoScenario.swift`, Protokoll-Notizen §6). Nur Daten:
 * kein Netz, kein Keystore, keine Geräteschlüssel.
 */
object DemoScenario {
    /**
     * Drei Cluster im Startzustand des Drehbuchs: Produktion rot (worker-4), Staging gelb (abstürzende
     * und hängende Pods, ein hängender Rollout, ein Node mit Hinweis), docker-lab grün. Jeder Cluster zeigt seine Auslastung:
     * Produktion und Staging mit Messwerten, docker-lab ohne (kein Metrics-Server).
     * [productionName]: name of the first cluster in the app's language (this module has no resources).
     */
    fun initial(now: Instant, productionName: String = "Production"): List<DemoCluster> {
        val states = listOf(
            ClusterState.Live(productionRed(now), now.minusSeconds(6)),
            ClusterState.Live(stagingYellow(now), now.minusSeconds(4)),
            ClusterState.Live(labGreen(now), now.minusSeconds(8)),
        )
        val live = listOf(productionName to 3L, "Staging" to 4L, "docker-lab" to 8L).zip(states).mapIndexed { i, (cluster, state) ->
            val (name, days) = cluster
            val enrolled = now.minus(Duration.ofDays(days))
            DemoCluster(
                config = config(idSeeds[i], name),
                enrolledAt = enrolled,
                deviceNotAfter = enrolled.plus(Duration.ofDays(30)),
                signedInAs = "alice",
                state = state,
            )
        }
        return live
    }

    /**
     * Produktion mitten im Plattform-Update (blau), Staging grün, docker-lab grün; mit [DemoPreview.UPDATING_WITH_SLEEPING]
     * schläft docker-lab (blau gegen das Blauviolett von „schläft“).
     */
    fun preview(
        kind: DemoPreview,
        now: Instant,
        productionName: String = "Production",
    ): List<DemoCluster> = initial(now, productionName).map { c ->
        when (c.config.name) {
            productionName -> c.copy(state = ClusterState.Live(productionUpdating(now), now.minusSeconds(5)))
            "Staging" -> c.copy(state = ClusterState.Live(stagingGreen(now), now.minusSeconds(3)))
            "docker-lab" ->
                if (kind == DemoPreview.UPDATING_WITH_SLEEPING) {
                    c.copy(state = ClusterState.NoConnection, sleepingUntil = now.plus(Duration.ofHours(8)))
                } else {
                    c
                }
            else -> c
        }
    }

    /**
     * Produktion mit 14 Nodes mitten im Plattform-Update (wie iOS): 3 fertig, `worker-2` in Wartung, 2 Pods hängen
     * (deshalb gelb, mit dem Update blau).
     */
    internal fun productionUpdating(now: Instant): PulseSnapshot {
        val stuck = stuckPods(now)
        val nodes = (1..14).map { n ->
            val k = (n % 4).toLong()
            node(
                productionSize, "worker-$n", pods = 70 + (n % 5) * 4, cpu = 8_000 + k * 700, memory = 34 + k * 2.5,
                cpuUsed = 6_000 + k * 600, memoryUsed = 30 + k * 2.0,
            )
        }
        return pulse(PulseStatus.YELLOW, ready = 13, total = 14, running = 1_040, now).copy(
            nodesMaintenance = 1,
            notReadyNodes = listOf(NotReadyNode("worker-2", now.minusSeconds(120), "NodeUnschedulable", NodeState.MAINTENANCE)),
            stuckPods = stuck,
            podsStuck = stuck.size,
            platformUpdate = PlatformUpdate(now.minusSeconds(17 * 60), done = 3, total = 14),
            cve = productionCve(now),
            clusterInfo = productionVersions(now, updating = true),
        ).withLoad(nodes)
    }

    /** Fixed seeds of the cluster IDs: an ID does not depend on the language of the name. */
    private val idSeeds = listOf("Produktion", "Staging", "docker-lab")

    private fun config(idSeed: String, name: String): ClusterConfig {
        val host = name.lowercase()
        return ClusterConfig(
            id = UUID.nameUUIDFromBytes("kube-pulse-demo:$idSeed".toByteArray()),
            name = name,
            addr = "$host.example.org:9090",
            enrollAddr = "$host.example.org:9443",
            issuer = URI("https://login.example.org/realms/kube-pulse"),
            clientId = "kube-pulse",
            serverCaDer = ByteArray(0),
        )
    }

    // Bausteine (auch für DemoDriver)

    /** Die CVE-Prüfung läuft überall, ohne Fund (Produktion bekommt einen, [productionCve]); Liste von vor 2 h. */
    internal fun pulse(status: PulseStatus, ready: Int, total: Int, running: Int, now: Instant) = PulseSnapshot(
        status = status,
        intervalSeconds = 15,
        podsTotal = running,
        podsRunning = running,
        nodesTotal = total,
        nodesReady = ready,
        agentVersion = "0.4.0",
        cve = CveCheck(CveState.OK, now.minus(CVE_LIST_AGE), emptyList(), 0),
        // Die Zertifikatsprüfung läuft ebenfalls, ohne Fund (Staging bekommt welche, [stagingCerts]).
        certs = certCheck(emptyList(), now),
        clusterInfo = clusterInfo("v1.36.8", listOf(VersionCount("v1.36.8", total)), supportDays = 187, now = now),
    )

    /** Versionen im Cluster; [patch] = neuerer Patch, [supportDays] = Tage bis zum Ende des Supports. */
    private fun clusterInfo(version: String, nodes: List<VersionCount>, patch: String? = null, supportDays: Long, now: Instant) = ClusterInfo(
        apiServer = version,
        kubelets = nodes,
        systems = listOf(VersionCount("Talos (v1.13.1)", nodes.sumOf { it.nodes })),
        newerPatch = patch,
        supportEnds = now.truncatedTo(ChronoUnit.DAYS).plus(Duration.ofDays(supportDays)),
        listTime = now.minus(Duration.ofHours(3)),
    )

    /**
     * Produktion passt zum Beispiel-Fund ([productionCve]): 1.31.2 auf 6 Nodes, der Support ist vorbei. Beim
     * Plattform-Update (14 Nodes) laufen die übrigen 8 schon auf 1.31.6 (wie iOS).
     */
    private fun productionVersions(now: Instant, updating: Boolean = false) = clusterInfo(
        if (updating) "v1.31.6" else "v1.31.2",
        listOfNotNull(if (updating) VersionCount("v1.31.6", 8) else null, VersionCount("v1.31.2", 6)),
        "1.31.14", supportDays = 0, now = now,
    ).copy(supportEnds = Instant.parse("2025-11-11T00:00:00Z"))

    /** Staging hinkt hinterher (wie iOS): ein Node älter, neuer Patch da, Support endet bald. */
    private fun stagingVersions(now: Instant) =
        clusterInfo("v1.35.6", listOf(VersionCount("v1.35.6", 2), VersionCount("v1.35.4", 1)), "1.35.12", supportDays = 45, now = now)

    private val CVE_LIST_AGE: Duration = Duration.ofHours(2)

    /**
     * Ein Beispiel-Fund in Produktion (wie iOS): Kubelet auf 1.31.2 (alle 6 Nodes), behoben in 1.31.6; Liste von
     * vor 2 h. Ändert die Farbe nicht.
     */
    internal fun productionCve(now: Instant) = CveCheck(
        CveState.OK,
        now.minus(CVE_LIST_AGE),
        listOf(
            Vulnerability(
                id = "CVE-2025-1767",
                component = "kubelet",
                level = CveLevel.HIGH,
                current = listOf(VersionCount("1.31.2", 6)),
                fixed = listOf("1.31.6"),
                url = "https://www.cve.org/CVERecord?id=CVE-2025-1767",
                managed = false,
            ),
        ),
        total = 1,
    )

    /**
     * Zertifikate in Staging (wie iOS): kubelet node-3 in 5 Tagen (rot), apiserver in 24 Tagen (gelb), cluster-ca in
     * 9 Jahren; Kubelet-Prüfung ohne Fehler. Die Stunde Spielraum sorgt dafür, dass abgerundet 5/24/9 dasteht. Ändern
     * die Farbe nicht.
     */
    internal fun stagingCerts(now: Instant) = certCheck(
        listOf(
            Triple("kubelet", "node-3", Duration.ofDays(5).plusHours(1)),
            Triple("apiserver", "10.0.0.10:6443", Duration.ofDays(24).plusHours(1)),
            Triple("cluster-ca", "cluster-ca", Duration.ofDays(9 * 365L).plusHours(1)),
        ),
        now,
    )

    /** Zertifikatsprüfung von vor 2 Minuten mit den Zertifikaten (Art, Fundort, Restlaufzeit). */
    private fun certCheck(list: List<Triple<String, String, Duration>>, now: Instant): CertCheck {
        val checked = now.minusSeconds(120)
        return CertCheck(
            checkedTime = checked,
            certificates = list.map { (kind, name, remaining) -> CertEntry(kind, name, 0, now.plus(remaining), checked) },
            total = list.size,
            kubelet = KubeletCerts.Ok,
        )
    }

    /** Nicht bereiter Node `worker-4` (Produktion rot). */
    internal fun worker4(since: Instant) = NotReadyNode(name = "worker-4", since = since, reason = "KubeletNotReady")

    /** Neuer Node `worker-5` im docker-lab, der gerade beitritt (nicht bereit, aber nicht rot): 4 von 5 bereit, 1 tritt bei. */
    private fun PulseSnapshot.withJoining(now: Instant) = copy(
        nodesReady = nodesTotal - 1,
        nodesJoining = 1,
        notReadyNodes = listOf(NotReadyNode("worker-5", now.minusSeconds(120), "KubeletNotReady", NodeState.JOINING)),
    )

    /** Crashende Pods in Staging (payments/api zuerst, die meisten Neustarts). */
    internal fun crashingPods(now: Instant): List<CrashingPod> = (0 until 20).map { n ->
        CrashingPod(
            namespace = if (n == 0) "payments" else "monitoring",
            name = if (n == 0) "api-7f9c4d8b6-x2kqp" else "metrics-exporter-5b7d9-$n",
            restarts = maxOf(1, 14 - n),
            since = now.minusSeconds(60L * (22 - n)),
            reason = if (n == 0) "OOMKilled" else "Error",
            exitCode = if (n == 0) OOM_EXIT_CODE else 1,
            container = if (n == 0) "api" else "exporter",
            image = if (n == 0) "registry.example.org/payments/api:3.8.2" else "registry.example.org/monitoring/metrics-exporter:1.9.0",
        )
    }

    /** Exit-Code eines wegen Speicher beendeten Containers (128 + SIGKILL). */
    private const val OOM_EXIT_CODE = 137

    /** Hängende Pods in Staging wie iOS: bei einem lässt sich das Image nicht laden, einer passt auf keinen Node. */
    internal fun stuckPods(now: Instant): List<StuckPod> = listOf(
        StuckPod(
            namespace = "payments",
            name = "worker-6c8d5f7b9-hq4zt",
            reason = "ImagePullBackOff",
            container = "worker",
            image = "registry.example.org/payments/worker:2.9.0",
            since = now.minusSeconds(60L * 34),
        ),
        StuckPod("monitoring", "loki-0", "Unschedulable", container = "", image = "", since = now.minusSeconds(60L * 18)),
    )

    /** Hängender Rollout in Staging (wie iOS): Deployment `web`, neue Pods werden nicht bereit (1 von 3), seit 15 min. */
    internal fun stuckRollouts(now: Instant): List<StuckRollout> = listOf(
        StuckRollout(
            namespace = "shop",
            name = "web",
            kind = "Deployment",
            reason = RolloutReason.NOT_READY,
            ready = 1,
            updated = 3,
            desired = 3,
            restarts = 0,
            since = now.minusSeconds(60L * 15),
        ),
    )

    /** Hinweis an einem bereiten Node in Staging (ändert die Ampel nicht). */
    internal fun nodeNotices(): List<NodeNotice> = listOf(NodeNotice("worker-2", memoryPressure = true))

    /** Gesamtzahl crashender Pods in Staging (über die 20 gelisteten hinaus). */
    internal const val STAGING_CRASHING = 25

    private const val GIB = 1024L * 1024 * 1024

    /** Pod-Plätze je Node (Vorgabe des Kubelet). */
    private const val PODS_PER_NODE = 110

    /** Größe der Nodes eines Clusters: Kerne und Speicher in GiB. */
    private class NodeSize(val cores: Int, val memoryGib: Int)

    private val productionSize = NodeSize(cores = 16, memoryGib = 64)
    private val stagingSize = NodeSize(cores = 8, memoryGib = 32)
    private val labSize = NodeSize(cores = 4, memoryGib = 16)

    /** Ein Node: reserviert und genutzt in Tausendstel Kernen bzw. GiB; ohne [cpuUsed] gibt es keine Messwerte. */
    private fun node(size: NodeSize, name: String, pods: Int, cpu: Long, memory: Double, cpuUsed: Long? = null, memoryUsed: Double? = null) =
        NodeResourceUse(
            name,
            ResourceUse(
                cpuCapacityMilli = size.cores * 1000L,
                cpuRequestedMilli = cpu,
                cpuUsedMilli = cpuUsed,
                memoryCapacityBytes = size.memoryGib * GIB,
                memoryRequestedBytes = (memory * GIB).toLong(),
                memoryUsedBytes = memoryUsed?.let { (it * GIB).toLong() },
                pods = pods,
                podsCapacity = PODS_PER_NODE,
            ),
        )

    /** Der Cluster ist die Summe seiner Nodes; Verbrauch nur von denen, die ihn melden (wie der Agent). */
    private fun PulseSnapshot.withLoad(nodes: List<NodeResourceUse>): PulseSnapshot {
        val all = nodes.map { it.resources }
        return copy(
            resources = ResourceUse(
                cpuCapacityMilli = all.sumOf { it.cpuCapacityMilli },
                cpuRequestedMilli = all.sumOf { it.cpuRequestedMilli },
                cpuUsedMilli = all.mapNotNull { it.cpuUsedMilli }.takeIf { it.isNotEmpty() }?.sum(),
                memoryCapacityBytes = all.sumOf { it.memoryCapacityBytes },
                memoryRequestedBytes = all.sumOf { it.memoryRequestedBytes },
                memoryUsedBytes = all.mapNotNull { it.memoryUsedBytes }.takeIf { it.isNotEmpty() }?.sum(),
                pods = all.sumOf { it.pods },
                podsCapacity = all.sumOf { it.podsCapacity },
            ),
            nodeResources = nodes,
        )
    }

    /**
     * Nodes der Produktion, der am stärksten ausgelastete zuerst. Solange `worker-4` nicht bereit ist,
     * meldet er keinen Verbrauch ([worker4Measured] = false).
     */
    private fun productionNodes(worker4Measured: Boolean): List<NodeResourceUse> = productionSize.let { s ->
        listOf(
            node(s, "worker-1", pods = 92, cpu = 11_200, memory = 49.6, cpuUsed = 9_900, memoryUsed = 44.2),
            node(s, "worker-5", pods = 88, cpu = 10_800, memory = 47.4, cpuUsed = 9_100, memoryUsed = 45.0),
            node(s, "worker-2", pods = 85, cpu = 10_400, memory = 44.8, cpuUsed = 8_300, memoryUsed = 40.1),
            node(s, "worker-3", pods = 81, cpu = 9_600, memory = 42.2, cpuUsed = 7_400, memoryUsed = 37.6),
            node(s, "worker-6", pods = 76, cpu = 9_000, memory = 39.0, cpuUsed = 6_800, memoryUsed = 33.9),
            if (worker4Measured) {
                node(s, "worker-4", pods = 65, cpu = 8_200, memory = 35.2, cpuUsed = 5_600, memoryUsed = 30.4)
            } else {
                node(s, "worker-4", pods = 65, cpu = 8_200, memory = 35.2)
            },
        )
    }

    /** Nodes in Staging: `worker-2` (Hinweis „Speicher knapp“) ist beim Speicher über 90 %. */
    private fun stagingNodes(): List<NodeResourceUse> = stagingSize.let { s ->
        listOf(
            node(s, "worker-2", pods = 84, cpu = 6_400, memory = 27.2, cpuUsed = 5_200, memoryUsed = 29.1),
            node(s, "worker-1", pods = 71, cpu = 5_200, memory = 24.0, cpuUsed = 3_900, memoryUsed = 22.4),
            node(s, "worker-3", pods = 57, cpu = 4_000, memory = 18.8, cpuUsed = 2_100, memoryUsed = 17.3),
        )
    }

    /** Nodes im docker-lab: ohne Metrics-Server, also nur Reservierungen. */
    private fun labNodes(): List<NodeResourceUse> = labSize.let { s ->
        listOf(
            node(s, "worker-1", pods = 29, cpu = 2_600, memory = 9.6),
            node(s, "worker-2", pods = 26, cpu = 2_200, memory = 8.0),
            node(s, "worker-3", pods = 22, cpu = 1_800, memory = 7.2),
            node(s, "worker-4", pods = 19, cpu = 1_400, memory = 5.8),
            // Der beitretende Node hat noch keine Pods.
            node(s, "worker-5", pods = 0, cpu = 0, memory = 0.0),
        )
    }

    internal fun productionRed(now: Instant) =
        pulse(PulseStatus.RED, ready = 5, total = 6, running = 487, now)
            .copy(notReadyNodes = listOf(worker4(now.minusSeconds(180))), cve = productionCve(now), clusterInfo = productionVersions(now))
            .withLoad(productionNodes(worker4Measured = false))

    internal fun productionGreen(now: Instant) =
        pulse(PulseStatus.GREEN, ready = 6, total = 6, running = 487, now).copy(cve = productionCve(now), clusterInfo = productionVersions(now))
            .withLoad(productionNodes(worker4Measured = true))

    internal fun stagingYellow(now: Instant): PulseSnapshot {
        val stuck = stuckPods(now)
        val rollouts = stuckRollouts(now)
        val notices = nodeNotices()
        return pulse(PulseStatus.YELLOW, ready = 3, total = 3, running = 212, now).copy(
            podsCrashing = STAGING_CRASHING,
            crashingPods = crashingPods(now),
            stuckPods = stuck,
            podsStuck = stuck.size,
            stuckRollouts = rollouts,
            rolloutsStuck = rollouts.size,
            nodeNotices = notices,
            nodesNoticed = notices.size,
            certs = stagingCerts(now),
            clusterInfo = stagingVersions(now),
        ).withLoad(stagingNodes())
    }

    /**
     * Erfundener Verlauf (heute, gestern, vor drei Tagen) für die drei Demo-Cluster [ids] (Produktion, Staging, docker-lab);
     * Knoten-Ereignisse und Marken eingeschlossen, wie iOS `DemoScenario.events`; neueste zuerst. Leer, wenn es nicht drei Cluster sind.
     */
    fun events(ids: List<UUID>, now: Instant): List<LogEntry> {
        if (ids.size < 3) return emptyList()
        val (prod, staging, lab) = ids
        fun ago(seconds: Long) = now.minusSeconds(seconds)
        fun e(id: String, cluster: UUID, seconds: Long, kind: LogKind, from: Light? = null, to: Light? = null, reasons: List<String> = emptyList()) =
            LogEntry(id, cluster, ago(seconds), kind, from, to, reasons)
        val stuck = stuckPods(now)
        val stagingReasons = EventLog.reasons(
            emptyList(),
            crashingPods(now).take(2).map { io.github.marcobockelbrink.kubepulse.core.eventlog.CrashingPod(it.namespace, it.name, it.restarts) },
            stuck.take(1).map { io.github.marcobockelbrink.kubepulse.core.eventlog.StuckPod(it.namespace, it.name, it.reason) },
            STAGING_CRASHING,
            stuck.size,
        )
        return listOf(
            e("d1", prod, 180, LogKind.COLOR_CHANGE, Light.GREEN, Light.RED, listOf("worker-4")),
            LogEntry("d2", staging, ago(22 * 60), LogKind.COLOR_CHANGE, Light.GREEN, Light.YELLOW, stagingReasons),
            e("n1", lab, 150, LogKind.NODE_JOINED, reasons = listOf("worker-5")),
            e("n2", prod, 5 * 3600, LogKind.NODE_REMOVED_AUTOSCALER, reasons = listOf("worker-7")),
            e("n3", staging, 40 * 3600, LogKind.NODE_LOST, reasons = listOf("worker-3")),
            e("a1", lab, 40 * 60, LogKind.CONNECTION_RESTORED),
            e("a2", lab, 52 * 60, LogKind.CONNECTION_LOST),
            e("g1", prod, 20 * 3600, LogKind.HISTORY_GAP),
            e("d3", prod, 26 * 3600, LogKind.COLOR_CHANGE, Light.RED, Light.GREEN),
            e("d4", prod, 27 * 3600, LogKind.COLOR_CHANGE, Light.GREEN, Light.RED, listOf("worker-2")),
            e("a3", staging, 30 * 3600, LogKind.LOGIN_REQUIRED),
            e("d5", staging, 50 * 3600, LogKind.COLOR_CHANGE, Light.YELLOW, Light.GREEN),
            e("a4", prod, 3 * 86_400, LogKind.DEVICE_ENROLLED),
            e("a5", prod, 3 * 86_400 + 1, LogKind.CLUSTER_ADDED),
            e("agent-history-start", prod, 2 * 86_400, LogKind.AGENT_HISTORY_START),
            e("agent-history-start", staging, 60 * 3600, LogKind.AGENT_HISTORY_START),
        ).sortedWith(compareByDescending<LogEntry> { it.time }.thenByDescending { it.id }) // wie das echte Log: neueste zuerst
    }

    internal fun stagingGreen(now: Instant) =
        pulse(PulseStatus.GREEN, ready = 3, total = 3, running = 212, now).copy(certs = stagingCerts(now), clusterInfo = stagingVersions(now)).withLoad(stagingNodes())

    internal fun labGreen(now: Instant) =
        pulse(PulseStatus.GREEN, ready = 4, total = 5, running = 96, now).withJoining(now).withLoad(labNodes())
}
