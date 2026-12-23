package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.Timestamp
import io.github.marcobockelbrink.kubepulse.core.CertCheck
import io.github.marcobockelbrink.kubepulse.core.CertEntry
import io.github.marcobockelbrink.kubepulse.core.CrashingPod
import io.github.marcobockelbrink.kubepulse.core.CveCheck
import io.github.marcobockelbrink.kubepulse.core.CveLevel
import io.github.marcobockelbrink.kubepulse.core.CveState
import io.github.marcobockelbrink.kubepulse.core.ClusterInfo
import io.github.marcobockelbrink.kubepulse.core.KubeletCerts
import io.github.marcobockelbrink.kubepulse.core.NodeNotice
import io.github.marcobockelbrink.kubepulse.core.NodeState
import io.github.marcobockelbrink.kubepulse.core.NodeResourceUse
import io.github.marcobockelbrink.kubepulse.core.NotReadyNode
import io.github.marcobockelbrink.kubepulse.core.PlatformUpdate
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.ResourceUse
import io.github.marcobockelbrink.kubepulse.core.ShownTime
import io.github.marcobockelbrink.kubepulse.core.RolloutReason
import io.github.marcobockelbrink.kubepulse.core.StuckPod
import io.github.marcobockelbrink.kubepulse.core.StuckRollout
import io.github.marcobockelbrink.kubepulse.core.VersionCount
import io.github.marcobockelbrink.kubepulse.core.Vulnerability
import io.github.marcobockelbrink.kubepulse.core.push.PushText
import kubepulse.v1.PulseOuterClass
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.eventlog.AgentEvent
import io.github.marcobockelbrink.kubepulse.core.eventlog.AgentHistory
import io.github.marcobockelbrink.kubepulse.core.eventlog.AgentNodeChange
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLog
import java.time.DateTimeException
import java.time.Instant

/**
 * `kubepulse.v1.Pulse` → [PulseSnapshot]. Der Zeitstempel des Agenten wird nicht übernommen (Frische
 * zählt ab der lokalen Empfangszeit). Unbekannte Status-Werte (neuerer Agent) werden UNSPECIFIED, also
 * Grau, nie Grün. Fehlende Protokollstufen bleiben 0 (= Stufe 1).
 *
 * Alles vom Agenten ist fremd: Zeichenketten werden gesäubert und gekürzt ([PushText.sanitise]), Listen
 * auf [MAX_ENTRIES] begrenzt, Anzahlen auf 0 bis [MAX_COUNT], negative Zahlen der Auslastung verworfen,
 * Zeiten außerhalb von [ShownTime] gelten als unbekannt. Felder, die ein älterer Agent nicht sendet,
 * bleiben leer bzw. `null`.
 */
object PulseMapper {
    /** So viele Einträge listet der Agent höchstens je Liste; mehr übernimmt die App nicht. */
    const val MAX_ENTRIES = 20

    /** Längster Name in Kubernetes (DNS-Subdomain). */
    private const val MAX_NAME = 253
    private const val MAX_REASON = 64
    private const val MAX_IMAGE = 253
    private const val MAX_VERSION = 64

    /** Größte Anzahl (Pods, Nodes, Neustarts), die die App übernimmt: Summen daraus laufen nie über. */
    const val MAX_COUNT = 1_000_000

    private const val MAX_NANOS = 999_999_999

    fun toSnapshot(p: PulseOuterClass.Pulse): PulseSnapshot {
        // Hinweis ohne bekanntes Merkmal (neuere Art von Hinweis): keine Zeile nur mit dem Namen.
        val listed = p.nodeNoticesList.take(MAX_ENTRIES)
        val notices = listed
            .filter { it.memoryPressure || it.diskPressure || it.pidPressure || it.unschedulable }
            .map { NodeNotice(name(it.name), it.memoryPressure, it.diskPressure, it.pidPressure, it.unschedulable) }
        // … und er zählt nicht mit, sonst stünde „+1 weitere“ für einen Node, den die App nie zeigt.
        val noticed = maxOf(notices.size, count(p.nodesNoticed) - (listed.size - notices.size))
        return snapshot(p, notices, noticed)
    }

    private fun snapshot(p: PulseOuterClass.Pulse, notices: List<NodeNotice>, noticed: Int): PulseSnapshot = PulseSnapshot(
        status = status(p.status),
        intervalSeconds = p.intervalSeconds,
        podsTotal = count(p.podsTotal),
        podsRunning = count(p.podsRunning),
        podsPending = count(p.podsPending),
        podsFailed = count(p.podsFailed),
        podsSucceeded = count(p.podsSucceeded),
        podsUnknown = count(p.podsUnknown),
        nodesTotal = count(p.nodesTotal),
        nodesReady = count(p.nodesReady),
        notReadyNodes = p.notReadyNodesList.take(MAX_ENTRIES).map {
            NotReadyNode(name(it.name), if (it.hasSince()) instant(it.since) else null, reason(it.reason), nodeState(it.state))
        },
        nodesJoining = count(p.nodesJoining),
        nodesMaintenance = count(p.nodesMaintenance),
        crashingPods = p.crashingPodsList.take(MAX_ENTRIES).map {
            CrashingPod(
                namespace = name(it.namespace),
                name = name(it.name),
                restarts = count(it.restarts),
                since = if (it.hasSince()) instant(it.since) else null,
                reason = reason(it.reason),
                exitCode = if (it.hasExitCode()) it.exitCode else null,
                container = name(it.container),
                image = image(it.image),
                rollout = name(it.rollout),
            )
        },
        podsCrashing = count(p.podsCrashing),
        stuckPods = p.stuckPodsList.take(MAX_ENTRIES).map {
            StuckPod(
                namespace = name(it.namespace),
                name = name(it.name),
                reason = reason(it.reason),
                container = name(it.container),
                image = image(it.image),
                since = if (it.hasSince()) instant(it.since) else null,
            )
        },
        podsStuck = count(p.podsStuck),
        stuckRollouts = p.stuckRolloutsList.take(MAX_ENTRIES).map {
            StuckRollout(
                namespace = name(it.namespace),
                name = name(it.name),
                // Art wie vom Agenten (unbekannte unverändert), gekürzt wie ein Grund.
                kind = reason(it.kind),
                reason = RolloutReason.fromWire(it.reason),
                ready = count(it.ready),
                updated = count(it.updated),
                desired = count(it.desired),
                restarts = count(it.restarts),
                since = if (it.hasSince()) instant(it.since) else null,
            )
        },
        rolloutsStuck = count(p.rolloutsStuck),
        nodeNotices = notices,
        nodesNoticed = noticed,
        resources = if (p.hasResources()) resources(p.resources) else null,
        nodeResources = p.nodeResourcesList.take(MAX_ENTRIES).map { NodeResourceUse(name(it.name), resources(it.resources)) },
        agentVersion = PushText.sanitise(p.agentVersion, MAX_VERSION),
        protocolLevel = p.protocolLevel,
        minAppLevel = p.minAppLevel,
        cve = cve(p),
        certs = certs(p),
        platformUpdate = platformUpdate(p),
        clusterInfo = clusterInfo(p),
    )

    /**
     * Laufendes Plattform-Update (wie iOS `PlatformUpdate.init?`): ohne Feld `null`. Die Gesamtzahl liegt in 0 bis
     * [MAX_COUNT], „fertig“ in 0 bis zur Gesamtzahl; ein fehlender oder unsinniger Beginn ([ShownTime]) ist unbekannt.
     * Ändert die Ampel nie.
     */
    private fun platformUpdate(p: PulseOuterClass.Pulse): PlatformUpdate? {
        if (!p.hasPlatformUpdate()) return null
        val u = p.platformUpdate
        val total = count(u.nodesTotal)
        return PlatformUpdate(
            since = if (u.hasSince()) instant(u.since) else null,
            done = u.nodesDone.coerceIn(0, total),
            total = total,
        )
    }

    private const val MAX_SYSTEM = 96

    /** So viele Versionen nennt der Agent höchstens je Liste; mehr übernimmt die App nicht. */
    private const val MAX_VERSIONS = 10

    /**
     * Versionen im Cluster (wie iOS `ClusterInfo.init?`): `null` bei einem älteren Agenten oder ohne eine einzige
     * brauchbare Angabe. Texte gesäubert, je Liste höchstens [ClusterInfo.MAX_SHOWN], Zeiten außerhalb von [ShownTime]
     * unbekannt. Ändern die Ampel nie.
     */
    private fun clusterInfo(p: PulseOuterClass.Pulse): ClusterInfo? {
        if (!p.hasClusterInfo()) return null
        val c = p.clusterInfo
        val api = PushText.sanitise(c.apiServerVersion, MAX_VERSION).ifEmpty { null }
        val kubelets = versions(c.kubeletsList.take(MAX_VERSIONS), MAX_VERSION)
        val systems = versions(c.systemsList.take(MAX_VERSIONS), MAX_SYSTEM)
        if (api == null && kubelets.isEmpty() && systems.isEmpty()) return null
        return ClusterInfo(
            apiServer = api,
            kubelets = kubelets.take(ClusterInfo.MAX_SHOWN),
            hiddenKubelets = hidden(kubelets.size, maxOf(c.kubeletsTotal, c.kubeletsCount)),
            systems = systems.take(ClusterInfo.MAX_SHOWN),
            hiddenSystems = hidden(systems.size, maxOf(c.systemsTotal, c.systemsCount)),
            newerPatch = PushText.sanitise(c.newerPatch, MAX_VERSION).ifEmpty { null },
            supportEnds = if (c.hasSupportEnds()) instant(c.supportEnds) else null,
            managed = c.managed,
            listTime = if (c.hasListTime()) instant(c.listTime) else null,
        )
    }

    private fun versions(list: List<PulseOuterClass.VersionCount>, max: Int): List<VersionCount> =
        list.mapNotNull { v -> PushText.sanitise(v.version, max).ifEmpty { null }?.let { VersionCount(it, count(v.nodes)) } }

    private fun hidden(listed: Int, total: Int): Int = maxOf(count(total), listed) - minOf(listed, ClusterInfo.MAX_SHOWN)

    /** „Tritt bei“ und „in Wartung“ nur, wenn der Agent es sagt; Wert 0 (älterer Agent) und Unbekanntes gelten als nicht bereit. */
    private fun nodeState(s: PulseOuterClass.NodeState): NodeState = when (s) {
        PulseOuterClass.NodeState.NODE_STATE_JOINING -> NodeState.JOINING
        PulseOuterClass.NodeState.NODE_STATE_MAINTENANCE -> NodeState.MAINTENANCE
        else -> NodeState.NOT_READY
    }

    /** So viele Funde, Versionen und Fixes listet der Agent höchstens; mehr übernimmt die App nicht. */
    private const val MAX_VULNERABILITIES = 50
    private const val MAX_CURRENT = 20
    private const val MAX_FIXED = 10
    private const val MAX_CVE_ID = 64
    private const val MAX_COMPONENT = 64

    /**
     * Sicherheitslücken (wie iOS `CVEList`): ohne Feld Agent zu alt, unbekannter Zustand wie „noch keine Liste“;
     * Funde nur im Zustand OK, gesäubert, gekappt, Links nur `https` mit Host. Ändern die Ampel nie.
     */
    private fun cve(p: PulseOuterClass.Pulse): CveCheck {
        if (!p.hasCve()) return CveCheck.AGENT_TOO_OLD
        val c = p.cve
        val state = when (c.state) {
            PulseOuterClass.CveState.CVE_STATE_NO_PUSH -> CveState.NO_PUSH
            PulseOuterClass.CveState.CVE_STATE_OK -> CveState.OK
            PulseOuterClass.CveState.CVE_STATE_UNSPECIFIED -> CveState.AGENT_TOO_OLD
            else -> CveState.PENDING // PENDING, UNRECOGNIZED (neuerer Agent)
        }
        val listTime = if (c.hasListTime()) instant(c.listTime) else null
        if (state != CveState.OK) return CveCheck(state, listTime, emptyList(), 0)
        val list = c.vulnerabilitiesList.take(MAX_VULNERABILITIES).map { v ->
            Vulnerability(
                id = PushText.sanitise(v.id, MAX_CVE_ID),
                component = PushText.sanitise(v.component, MAX_COMPONENT),
                level = level(v.severity),
                current = v.currentList.take(MAX_CURRENT).mapNotNull { vc ->
                    PushText.sanitise(vc.version, MAX_VERSION).takeIf { it.isNotEmpty() }?.let { VersionCount(it, count(vc.nodes)) }
                },
                fixed = v.fixedVersionsList.take(MAX_FIXED).map { PushText.sanitise(it, MAX_VERSION) }.filter { it.isNotEmpty() },
                url = Vulnerability.safeUrl(v.url),
                managed = v.managed,
            )
        }
        return CveCheck(state, listTime, list, maxOf(count(c.vulnerabilitiesTotal), list.size))
    }

    /** So viele Zertifikate listet der Agent höchstens; mehr übernimmt die App nicht. */
    private const val MAX_CERTIFICATES = 50
    private const val MAX_CERT_KIND = 64
    private const val MAX_CERT_NAME = 128
    private const val MAX_CERT_LOCATIONS = 1_000

    /**
     * Kern-Zertifikate (wie iOS `CertList`): ohne Feld `null` (Agent ohne die Prüfung). Einträge ohne Fundort oder
     * ohne gültiges Ablaufdatum entfallen; Art und Name sind gesäubert, weitere Fundorte gezählt (gekappt). Ändern die
     * Ampel nie.
     */
    private fun certs(p: PulseOuterClass.Pulse): CertCheck? {
        if (!p.hasCerts()) return null
        val c = p.certs
        val list = c.certificatesList.take(MAX_CERTIFICATES).mapNotNull { x ->
            val main = x.sourcesList.firstOrNull() ?: return@mapNotNull null
            val notAfter = (if (x.hasNotAfter()) instant(x.notAfter) else null) ?: return@mapNotNull null
            CertEntry(
                kind = PushText.sanitise(main.kind, MAX_CERT_KIND),
                name = PushText.sanitise(main.name, MAX_CERT_NAME),
                moreLocations = minOf(x.sourcesCount - 1, MAX_CERT_LOCATIONS),
                notAfter = notAfter,
                lastRead = if (x.hasLastRead()) instant(x.lastRead) else null,
            )
        }
        val kubelet = when (c.kubeletState) {
            PulseOuterClass.KubeletCertState.KUBELET_CERT_STATE_OFF -> KubeletCerts.Off
            PulseOuterClass.KubeletCertState.KUBELET_CERT_STATE_NO_ACCESS -> KubeletCerts.NoAccess
            PulseOuterClass.KubeletCertState.KUBELET_CERT_STATE_OK -> KubeletCerts.Ok
            PulseOuterClass.KubeletCertState.KUBELET_CERT_STATE_PARTIAL -> KubeletCerts.Partial(count(c.kubeletsUnreachable))
            else -> null // UNSPECIFIED, UNRECOGNIZED (neuerer Agent): keine Angabe
        }
        return CertCheck(
            checkedTime = if (c.hasCheckedTime()) instant(c.checkedTime) else null,
            certificates = list,
            total = maxOf(count(c.certificatesTotal), list.size),
            kubelet = kubelet,
        )
    }

    /** Ohne Schweregrad der Quelle gilt „mittel“ (wie beim Agenten). */
    private fun level(s: PulseOuterClass.CveSeverity?): CveLevel = when (s) {
        PulseOuterClass.CveSeverity.CVE_SEVERITY_LOW -> CveLevel.LOW
        PulseOuterClass.CveSeverity.CVE_SEVERITY_HIGH -> CveLevel.HIGH
        PulseOuterClass.CveSeverity.CVE_SEVERITY_CRITICAL -> CveLevel.CRITICAL
        else -> CveLevel.MEDIUM
    }

    private fun name(s: String) = PushText.sanitise(s, MAX_NAME)
    private fun reason(s: String) = PushText.sanitise(s, MAX_REASON)
    private fun image(s: String) = PushText.sanitise(s, MAX_IMAGE)

    /** Anzahl vom Agenten: nie negativ, nie mehr als [MAX_COUNT]. */
    private fun count(n: Int) = n.coerceIn(0, MAX_COUNT)

    /** Negative Zahlen (kaputter Agent): Kapazität und Reservierung 0 (= unbekannt), Verbrauch unbekannt. */
    private fun resources(r: PulseOuterClass.Resources) = ResourceUse(
        cpuCapacityMilli = maxOf(0L, r.cpuCapacityMilli),
        cpuRequestedMilli = maxOf(0L, r.cpuRequestedMilli),
        cpuUsedMilli = if (r.hasCpuUsedMilli()) r.cpuUsedMilli.takeIf { it >= 0 } else null,
        memoryCapacityBytes = maxOf(0L, r.memoryCapacityBytes),
        memoryRequestedBytes = maxOf(0L, r.memoryRequestedBytes),
        memoryUsedBytes = if (r.hasMemoryUsedBytes()) r.memoryUsedBytes.takeIf { it >= 0 } else null,
        pods = count(r.pods),
        podsCapacity = count(r.podsCapacity),
    )

    private fun status(s: PulseOuterClass.Status?): PulseStatus = when (s) {
        PulseOuterClass.Status.STATUS_GREEN -> PulseStatus.GREEN
        PulseOuterClass.Status.STATUS_YELLOW -> PulseStatus.YELLOW
        PulseOuterClass.Status.STATUS_RED -> PulseStatus.RED
        else -> PulseStatus.UNSPECIFIED // STATUS_UNSPECIFIED, UNRECOGNIZED
    }

    /**
     * Zeit vom Agenten; `null` (unbekannt) außerhalb von [ShownTime], also auch für die 0 eines nicht
     * gesetzten Felds und für Werte, die zwar in ein [Instant] passen, aber in keinen Kalender.
     * Nanosekunden außerhalb ihres Bereichs verschieben die Zeit nicht.
     */
    internal fun instant(t: Timestamp): Instant? =
        if (ShownTime.isShown(t.seconds)) Instant.ofEpochSecond(t.seconds, t.nanos.coerceIn(0, MAX_NANOS).toLong()) else null

    /**
     * `ListEventsResponse` → [AgentHistory] (wie iOS `EventLog.entry(from:)`): Zeiten mit voller Genauigkeit, ein Ereignis
     * ohne (oder außerhalb des Kalenders liegende) Zeit entfällt, `STATUS_UNSPECIFIED` ist `null` (nie Grau: der
     * Start-Eintrag des Agenten hat kein `from` und wird vom Verlauf verworfen), Knoten-Ereignisse gehen roh durch, die
     * Gründe baut [EventLog.reasons] aus den rohen Feldern. ID, Länge und Säuberung prüft der Verlauf.
     */
    fun toHistory(r: PulseOuterClass.ListEventsResponse): AgentHistory = AgentHistory(
        events = r.eventsList.mapNotNull(::event),
        recordingSince = if (r.hasRecordingSince()) exact(r.recordingSince) else null,
        coveredSince = if (r.hasCoveredSince()) exact(r.coveredSince) else null,
        truncatedBefore = if (r.hasTruncatedBefore()) exact(r.truncatedBefore) else null,
    )

    private fun event(e: PulseOuterClass.PulseEvent): AgentEvent? {
        if (!e.hasTime()) return null
        val time = exact(e.time) ?: return null
        val node = if (e.hasNodeEvent()) AgentNodeChange(e.nodeEvent.kind, e.nodeEvent.name, e.nodeEvent.reason) else null
        val reasons = if (node != null) {
            emptyList()
        } else {
            EventLog.reasons(
                notReadyNodes = e.notReadyNodesList.map { it.name },
                crashingPods = e.crashingPodsList.map { io.github.marcobockelbrink.kubepulse.core.eventlog.CrashingPod(it.namespace, it.name, it.restarts) },
                stuckPods = e.stuckPodsList.map { io.github.marcobockelbrink.kubepulse.core.eventlog.StuckPod(it.namespace, it.name, it.reason) },
                podsCrashing = e.podsCrashing,
                podsStuck = e.podsStuck,
            )
        }
        return AgentEvent(e.id, time, light(e.from), light(e.to), reasons, node)
    }

    /** Farbe des Verlaufs; unbekannt (`STATUS_UNSPECIFIED`, neuerer Agent) ist `null`, nie Grau. */
    private fun light(s: PulseOuterClass.Status): Light? = when (s) {
        PulseOuterClass.Status.STATUS_GREEN -> Light.GREEN
        PulseOuterClass.Status.STATUS_YELLOW -> Light.YELLOW
        PulseOuterClass.Status.STATUS_RED -> Light.RED
        else -> null
    }

    /** Zeit mit Nanosekunden, ohne Kürzung; `null` nur, wenn sie in keinen [Instant] passt. */
    private fun exact(t: Timestamp): Instant? = try {
        Instant.ofEpochSecond(t.seconds, t.nanos.toLong())
    } catch (_: DateTimeException) {
        null
    } catch (_: ArithmeticException) {
        null
    }
}

/** `ListEventsResponse` → [AgentHistory], siehe [PulseMapper.toHistory]. */
fun PulseOuterClass.ListEventsResponse.toHistory(): AgentHistory = PulseMapper.toHistory(this)
