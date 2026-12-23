package io.github.marcobockelbrink.kubepulse.ui

import io.github.marcobockelbrink.kubepulse.core.ClusterInfo
import io.github.marcobockelbrink.kubepulse.core.PatchState
import io.github.marcobockelbrink.kubepulse.core.VersionCount
import io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo
import android.content.Context
import android.content.res.Resources
import android.icu.text.DateFormat
import android.icu.util.TimeZone
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.CertCheck
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.CveCheck
import io.github.marcobockelbrink.kubepulse.core.CveLevel
import io.github.marcobockelbrink.kubepulse.core.KubeletCerts
import io.github.marcobockelbrink.kubepulse.core.Vulnerability
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLog
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind
import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.PlatformUpdate
import io.github.marcobockelbrink.kubepulse.core.displayLight
import io.github.marcobockelbrink.kubepulse.core.shownUpdate
import io.github.marcobockelbrink.kubepulse.core.NodeNotice
import io.github.marcobockelbrink.kubepulse.core.NodeState
import io.github.marcobockelbrink.kubepulse.core.NotReadyNode
import io.github.marcobockelbrink.kubepulse.core.NodeResourceUse
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.RolloutReason
import io.github.marcobockelbrink.kubepulse.core.StuckRollout
import io.github.marcobockelbrink.kubepulse.core.ResourceUse
import io.github.marcobockelbrink.kubepulse.core.Share
import io.github.marcobockelbrink.kubepulse.core.ShownTime
import io.github.marcobockelbrink.kubepulse.core.cpuShare
import io.github.marcobockelbrink.kubepulse.core.isStale
import io.github.marcobockelbrink.kubepulse.core.light
import io.github.marcobockelbrink.kubepulse.core.memoryShare
import io.github.marcobockelbrink.kubepulse.core.podShare
import io.github.marcobockelbrink.kubepulse.core.saturatedSum
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.Problem
import java.math.RoundingMode
import java.text.NumberFormat
import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.ZoneOffset
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle
import java.util.Date
import java.util.Locale

/**
 * Aufbereiteter Zustand eines Clusters für Übersicht und Detail (wie iOS `ClusterSummary`). [invite]: eingeladenes
 * Gerät (ein abgelaufenes Zertifikat heißt dann „neue Einladung nötig“ statt „Gerät neu anmelden“).
 */
class ClusterSummary(
    val state: ClusterState,
    private val now: Instant,
    val invite: Boolean = false,
    silence: SilenceInfo? = null,
) {
    val light: Light = light(state, now)

    /** Ohne Verbindung: was der Relay über den Cluster weiß (schläft, abgemeldet …); sonst `null`. */
    val silence: SilenceInfo? = silence.takeIf { state == ClusterState.NoConnection }

    /** Der Cluster schläft laut Schlafzeit: ruhige Farbe statt Grau. */
    val isSleeping: Boolean get() = silence is SilenceInfo.Sleeping
    val pulse: PulseSnapshot? = (state as? ClusterState.Live)?.pulse

    /** Laufendes Plattform-Update bei frischem Puls (auch bei Rot); veraltet, ohne Verbindung oder ohne Feld `null`. */
    val update: PlatformUpdate? get() = shownUpdate(state, now)

    /** Was Übersicht und Kopf zeigen: die Ampel, bei laufendem Update Blau (Rot bleibt rot). */
    val display: DisplayLight get() = displayLight(light, update)

    /** Blau: laufendes Update bei grüner oder gelber Ampel. */
    val isUpdating: Boolean get() = display == DisplayLight.UPDATING

    /** Sicherheitslücken laut Puls; `null` ohne Puls. Ändern die Farbe nie. */
    val cve: CveCheck? get() = pulse?.cve

    /** Versionen im Cluster; `null` ohne Puls oder bei älteren Agenten. Ändern die Farbe nie. */
    val clusterInfo: ClusterInfo? get() = pulse?.clusterInfo

    /** Kern-Zertifikate laut Puls; `null` ohne Puls oder bei einem Agenten ohne die Prüfung. Ändern die Farbe nie. */
    val certs: CertCheck? get() = pulse?.certs

    /** Ob es den Abschnitt „Zertifikate“ gibt: Der Agent liefert die Prüfung, und die erste ist durch. */
    val showsCerts: Boolean get() = certs?.checkedTime != null
    val receivedAt: Instant? = (state as? ClusterState.Live)?.receivedAt
    val isStale: Boolean = (state as? ClusterState.Live)?.let { isStale(it.receivedAt, it.pulse.intervalSeconds, now) } ?: false

    /**
     * Crashende und hängende Pods, nicht bereite Nodes und Nodes mit Hinweis, die der Agent nicht mehr
     * aufgelistet hat (Listen sind begrenzt). Die Summe läuft auch bei riesigen Zahlen nicht über.
     */
    val hiddenCrashingPods: Int get() = pulse?.let { it.crashingCount - it.crashingPods.size } ?: 0
    val hiddenStuckPods: Int get() = pulse?.let { it.stuckCount - it.stuckPods.size } ?: 0
    val hiddenProblemPods: Int get() = saturatedSum(hiddenCrashingPods, hiddenStuckPods)
    /** Hängende Rollouts, die der Agent nur gezählt hat („+N weitere“); nie negativ. */
    val hiddenRollouts: Int get() = pulse?.let { it.rolloutCount - it.stuckRollouts.size } ?: 0

    /** Den Abschnitt „Rollouts“ gibt es nur, wenn einer hängt (ältere Agenten senden keine). */
    val showsRollouts: Boolean get() = (pulse?.rolloutCount ?: 0) > 0
    val hiddenNodeNotices: Int get() = maxOf(0, (pulse?.nodesNoticed ?: 0) - (pulse?.nodeNotices?.size ?: 0))

    /** Hängende Pods gemeldet (nur neuere Agenten): das Detail spricht dann von „Pods mit Problemen“. */
    val hasStuckPods: Boolean get() = (pulse?.stuckCount ?: 0) > 0
    val hiddenNotReadyNodes: Int
        get() = pulse?.let { maxOf(0, it.nodesTotal - it.nodesReady - it.notReadyNodes.size) } ?: 0

    /** Kurzer Grund („1 Node nicht bereit“, „Keine Verbindung“ …). */
    fun reason(res: Resources): String = when (state) {
        ClusterState.NoConnection -> silence?.let { silenceLine(res, it, now) } ?: res.getString(R.string.state_no_connection)
        ClusterState.LoginRequired -> res.getString(R.string.state_login_required)
        ClusterState.DeviceExpired -> res.getString(if (invite) R.string.state_invite_expired else R.string.state_device_expired)
        ClusterState.NotAuthorized -> res.getString(R.string.state_not_authorized)
        is ClusterState.UpdateRequired -> res.getString(R.string.state_update_required)
        ClusterState.AgentTooOld -> res.getString(R.string.state_agent_too_old)
        ClusterState.AccessRevoked -> res.getString(R.string.state_access_revoked)
        is ClusterState.Live -> {
            val p = state.pulse
            if (isStale) {
                res.getString(R.string.state_stale)
            } else {
                when (light) {
                    Light.RED -> if (p.nodesTotal <= 0) {
                        res.getString(R.string.reason_no_nodes)
                    } else {
                        // Nur die wirklich nicht bereiten; beitretende und gesperrte Nodes färben nicht rot.
                        val n = maxOf(1, p.nodesNotReady)
                        res.getQuantityString(R.plurals.reason_nodes_not_ready, n, n)
                    }
                    // Auch gelb nur wegen hängender Pods oder Rollouts hat einen Grund. Ohne jeden bekannten
                    // Grund (z. B. künftige Ursache) nur die Farbe, nie „0 Pods crashen“ (wie iOS).
                    Light.YELLOW -> podProblems(res, p.crashingCount, p.stuckCount, p.rolloutCount)
                        ?: lightName(res, light)
                    Light.GREEN -> nodesLine(res, p)
                    Light.GREY -> res.getString(R.string.state_unknown)
                }
            }
        }
    }

    /** Erklärung bei Zuständen ohne (frische) Daten; `null`, wenn es keine braucht. */
    fun note(res: Resources): String? = when (state) {
        ClusterState.NoConnection -> res.getString(if (isSleeping) R.string.note_sleeping else R.string.note_no_connection)
        ClusterState.NotAuthorized -> res.getString(R.string.note_not_authorized)
        is ClusterState.UpdateRequired -> res.getString(R.string.note_update_required)
        ClusterState.AgentTooOld -> res.getString(R.string.note_agent_too_old)
        ClusterState.AccessRevoked -> res.getString(R.string.note_access_revoked)
        ClusterState.DeviceExpired -> if (invite) res.getString(R.string.note_invite_expired) else null
        ClusterState.LoginRequired -> null
        is ClusterState.Live -> if (isStale) res.getString(R.string.note_stale) else null
    }
}

/** Für die Anzeige: „3 von 14“ / „3 of 14“ bricht nie mitten in der Zahlengruppe um (geschützte Leerzeichen). */
fun unbreakable(text: String): String = UNBREAKABLE.replace(text, "$1\u00A0$2\u00A0$3")

private val UNBREAKABLE = Regex("""(\d+) (von|of) (\d+)""")

/** Kopf und großer Satz: „Plattform-Update läuft · 3 von 14 Knoten fertig“; ohne Gesamtzahl nur „Plattform-Update läuft“. */
fun platformUpdateHeadline(res: Resources, u: PlatformUpdate): String =
    if (u.total > 0) res.getString(R.string.platform_update_headline_total, u.done, u.total) else res.getString(R.string.platform_update_headline)

/** Vorlesen (TalkBack): „Plattform-Update läuft, 3 von 14 Knoten fertig“ (Komma statt Mittelpunkt). */
fun platformUpdateSpoken(res: Resources, u: PlatformUpdate): String =
    if (u.total > 0) res.getString(R.string.platform_update_spoken_total, u.done, u.total) else res.getString(R.string.platform_update_headline)

/** Zeile in der Übersicht: „Update läuft · 3 von 14“; ohne Gesamtzahl „Update läuft“. */
fun platformUpdateRow(res: Resources, u: PlatformUpdate): String =
    if (u.total > 0) res.getString(R.string.platform_update_row_total, u.done, u.total) else res.getString(R.string.platform_update_row)

/** Titel der Karte: „Plattform-Update“. */
fun platformUpdateCardTitle(res: Resources): String = res.getString(R.string.platform_update_card_title)

/** Stand der Karte: „3 von 14 fertig“; ohne Gesamtzahl leer. */
fun platformUpdateCardProgress(res: Resources, u: PlatformUpdate): String =
    if (u.total > 0) res.getString(R.string.platform_update_card_progress, u.done, u.total) else ""

/** Beginn der Karte: „seit 17:21“ (wie an den Pods); ohne Beginn leer. */
fun platformUpdateCardSince(res: Resources, u: PlatformUpdate, now: Instant, style: TimeStyle): String {
    val since = u.since ?: return ""
    // Wie iOS: ICU setzt vor „PM“ ein schmales geschütztes Leerzeichen (U+202F); die Karte zeigt ein gewöhnliches.
    return sinceText(res, since, now, style)?.replace('\u202F', ' ')?.replace('\u00A0', ' ') ?: ""
}

/** „4/5 Nodes · 1 tritt bei · 1 in Wartung“: die Nodes mit den beitretenden und den gesperrten, die die Ampel nicht färben. */
fun nodesLine(res: Resources, p: PulseSnapshot): String = listOfNotNull(
    res.getString(R.string.reason_nodes_ready, p.nodesReady, p.nodesTotal),
    p.joiningShown.takeIf { it > 0 }?.let { res.getQuantityString(R.plurals.reason_nodes_joining, it, it) },
    p.maintenanceShown.takeIf { it > 0 }?.let { res.getString(R.string.reason_nodes_maintenance, it) },
).joinToString(" · ")

/** „nicht bereit · 3 min“, „tritt bei · 3 min“ oder „in Wartung · 3 min“; ohne Zeit nur der Zustand. */
fun nodeStateText(res: Resources, n: NotReadyNode, now: Instant): String {
    val since = n.since
    val (plain, withTime) = when (n.state) {
        NodeState.NOT_READY -> R.string.detail_not_ready to R.string.detail_not_ready_for
        NodeState.JOINING -> R.string.detail_node_joining to R.string.detail_node_joining_for
        NodeState.MAINTENANCE -> R.string.detail_node_maintenance to R.string.detail_node_maintenance_for
    }
    return if (since == null) res.getString(plain) else res.getString(withTime, duration(res, since, now))
}

/**
 * „3 Pods crashen“, „2 Pods hängen“, „1 Rollout hängt“ oder, wenn mehreres vorkommt, alles mit Komma
 * („3 Pods crashen, 2 Pods hängen, 1 Rollout hängt“; wie iOS `ProblemText.pods`, der Rollout-Teil wortgleich
 * zum Push-Text); `null` ohne Probleme. Ohne hängende Pods und Rollouts (ältere Agenten) der Text wie bisher.
 */
fun podProblems(res: Resources, crashing: Int, stuck: Int, rollouts: Int = 0): String? = listOfNotNull(
    crashing.takeIf { it > 0 }?.let { res.getQuantityString(R.plurals.reason_pods_crashing, it, it) },
    stuck.takeIf { it > 0 }?.let { res.getQuantityString(R.plurals.reason_pods_stuck, it, it) },
    rollouts.takeIf { it > 0 }?.let { res.getQuantityString(R.plurals.reason_rollouts_stuck, it, it) },
).takeIf { it.isNotEmpty() }?.joinToString(", ")

/** Grund eines hängenden Pods in Alltagssprache; unbekannte Werte bleiben, wie der Agent sie sendet. */
fun stuckReason(res: Resources, reason: String): String = when (reason) {
    "Unschedulable" -> res.getString(R.string.stuck_unschedulable)
    "ImagePullBackOff", "ErrImagePull", "ErrImageNeverPull", "InvalidImageName" -> res.getString(R.string.stuck_image)
    "CreateContainerConfigError" -> res.getString(R.string.stuck_config)
    "CreateContainerError", "RunContainerError" -> res.getString(R.string.stuck_container_start)
    "ContainerCreating" -> res.getString(R.string.stuck_container_creating)
    else -> reason
}

/**
 * Warum ein Rollout hängt (wie iOS `ProblemText.rollout`): „Rollout von web hängt: neue Pods werden nicht bereit
 * (1 von 3)“; unbekannter Grund (neuerer Agent): nur „Rollout von web hängt“.
 */
fun rolloutText(res: Resources, r: StuckRollout): String {
    val name = shownName(r.name)
    return when (r.reason) {
        RolloutReason.NOT_READY -> res.getString(R.string.rollout_not_ready, name, r.ready, r.desired)
        RolloutReason.CRASHING -> res.getString(R.string.rollout_crashing, name, res.getQuantityString(R.plurals.detail_restarts, r.restarts, r.restarts))
        RolloutReason.DEADLINE -> res.getString(R.string.rollout_deadline, name)
        RolloutReason.UNKNOWN -> res.getString(R.string.rollout_stuck, name)
    }
}

/** Was statt eines leeren Namens dasteht. */
private const val NO_NAME = "–"

/**
 * Name eines Namespace, Pods oder Nodes für Anzeige und Ansage: „–“, wenn nach dem Säubern nichts übrig ist
 * (der Agent hat nur unsichtbare Zeichen gesendet). So bleibt keine Zeile ohne Beschriftung.
 */
fun shownName(name: String): String = name.ifEmpty { NO_NAME }

/** Trenner zwischen mehreren Hinweisen an einem Node („Speicher knapp, Platte knapp“, wie iOS). */
const val NOTICE_SEPARATOR = ", "

/** Hinweise an einem Node („Speicher knapp“, „gesperrt“ …), in fester Reihenfolge. */
fun noticeTexts(res: Resources, n: NodeNotice): List<String> = listOfNotNull(
    R.string.notice_memory.takeIf { n.memoryPressure },
    R.string.notice_disk.takeIf { n.diskPressure },
    R.string.notice_pid.takeIf { n.pidPressure },
    R.string.notice_cordoned.takeIf { n.unschedulable },
).map(res::getString)

/** „42 %“; ohne Zahl (Kapazität unbekannt) „–“. */
fun percentText(res: Resources, percent: Int?): String =
    if (percent == null) res.getString(R.string.resources_unknown) else res.getString(R.string.resources_percent, percent)

private const val MILLI = 1000.0
private const val MIB = 1024L * 1024
private const val GIB = 1024L * MIB

/** Zahl mit höchstens einer Nachkommastelle in der Sprache der App („4,2“, „8“). */
private fun amount(res: Resources, value: Double): String =
    NumberFormat.getNumberInstance(appLocale(res)).apply {
        maximumFractionDigits = 1
        isGroupingUsed = false
        roundingMode = RoundingMode.HALF_UP
    }.format(maxOf(0.0, value))

/** „4,2 von 8 Kernen“ aus Tausendstel Kernen. */
fun coresText(res: Resources, milli: Long, capacityMilli: Long): String {
    val capacity = amount(res, capacityMilli / MILLI)
    // „von 1 Kern“, sonst „Kernen“ (auch bei 0,5 oder 1,5).
    val quantity = if (capacityMilli == MILLI.toLong()) 1 else 2
    return res.getQuantityString(R.plurals.resources_cores, quantity, amount(res, milli / MILLI), capacity)
}

/** „12,4 von 32 GiB“; unter 1 GiB Kapazität in MiB. */
fun memoryText(res: Resources, bytes: Long, capacityBytes: Long): String {
    val (unit, name) = if (capacityBytes >= GIB) GIB to "GiB" else MIB to "MiB"
    return res.getString(R.string.resources_amount, amount(res, bytes.toDouble() / unit), amount(res, capacityBytes.toDouble() / unit), name)
}

/**
 * Texte eines Tachos: [title] („CPU“), die große Zahl [value], darunter [kind] (was die Zahl zeigt:
 * „genutzt“, „belegt“ oder „reserviert“) und klein [note] („reserviert 63 %“, „keine Messwerte“,
 * „212 / 550“). [spoken] ist die eine Ansage für TalkBack, mit den absoluten Werten.
 */
data class GaugeTexts(val title: String, val value: String, val kind: String, val note: String, val spoken: String)

private const val SPOKEN_SEPARATOR = ", "

/** Tacho ohne Kapazität: „–“ und „keine Angabe“. */
private fun unknownGauge(res: Resources, title: String): GaugeTexts {
    val noData = res.getString(R.string.resources_no_data)
    return GaugeTexts(title, percentText(res, null), kind = "", note = noData, spoken = "$title: $noData")
}

/** Tacho für CPU oder Speicher; [absolute] macht aus einem Wert „4,2 von 8 Kernen“. */
private fun usageGauge(res: Resources, title: String, share: Share, used: Long?, requested: Long, absolute: (Long) -> String): GaugeTexts {
    val percent = share.percent ?: return unknownGauge(res, title)
    val spokenRequested = share.requestedPercent?.let { res.getString(R.string.resources_spoken_requested, it) }
    return if (used != null) {
        GaugeTexts(
            title = title,
            value = percentText(res, percent),
            kind = res.getString(R.string.resources_used),
            note = res.getString(R.string.resources_requested_percent, percentText(res, share.requestedPercent)),
            spoken = "$title: " +
                listOfNotNull(res.getString(R.string.resources_spoken_used, percent), spokenRequested, absolute(used)).joinToString(SPOKEN_SEPARATOR),
        )
    } else {
        val noMetrics = res.getString(R.string.resources_no_metrics)
        GaugeTexts(
            title = title,
            value = percentText(res, percent),
            kind = res.getString(R.string.resources_requested),
            note = noMetrics,
            spoken = "$title: " + listOfNotNull(spokenRequested, absolute(requested), noMetrics).joinToString(SPOKEN_SEPARATOR),
        )
    }
}

fun cpuGauge(res: Resources, r: ResourceUse): GaugeTexts =
    usageGauge(res, res.getString(R.string.resources_cpu), r.cpuShare(), r.cpuUsedMilli, r.cpuRequestedMilli) {
        coresText(res, it, r.cpuCapacityMilli)
    }

fun memoryGauge(res: Resources, r: ResourceUse): GaugeTexts =
    usageGauge(res, res.getString(R.string.resources_memory), r.memoryShare(), r.memoryUsedBytes, r.memoryRequestedBytes) {
        memoryText(res, it, r.memoryCapacityBytes)
    }

fun podsGauge(res: Resources, r: ResourceUse): GaugeTexts {
    val title = res.getString(R.string.resources_pods)
    val percent = r.podShare().percent ?: return unknownGauge(res, title)
    return GaugeTexts(
        title = title,
        value = percentText(res, percent),
        kind = res.getString(R.string.resources_pods_used),
        note = res.getString(R.string.resources_pods_count, r.pods, r.podsCapacity),
        spoken = "$title: " + res.getString(R.string.resources_spoken_pods_used, percent) + SPOKEN_SEPARATOR +
            res.getString(R.string.resources_pods_of, r.pods, r.podsCapacity),
    )
}

/** „65 Prozent genutzt“, „80 Prozent reserviert“ oder „keine Angabe“. */
private fun spokenShare(res: Resources, share: Share): String {
    val percent = share.percent ?: return res.getString(R.string.resources_no_data)
    return res.getString(if (share.measured) R.string.resources_spoken_used else R.string.resources_spoken_requested, percent)
}

/** Ansage einer Node-Zeile: „worker-2: CPU 65 Prozent genutzt, RAM 91 Prozent genutzt“. */
fun nodeLoadSpoken(res: Resources, n: NodeResourceUse): String {
    val cpu = "${res.getString(R.string.resources_cpu)} ${spokenShare(res, n.resources.cpuShare())}"
    val memory = "${res.getString(R.string.resources_memory)} ${spokenShare(res, n.resources.memoryShare())}"
    return "${shownName(n.name)}: $cpu$SPOKEN_SEPARATOR$memory"
}

/** „Die 20 am stärksten ausgelasteten von 37 Nodes“; `null`, wenn alle Nodes gelistet sind. */
fun nodesListedNote(res: Resources, listed: Int, total: Int): String? =
    if (total > listed) res.getString(R.string.resources_nodes_listed, listed, total) else null

fun ClusterRow.summary(now: Instant) = ClusterSummary(state, now, record.config.isInvite, silence)

/** Zeile für einen Cluster ohne Verbindung: „schläft bis Mo 07:00“, „abgemeldet seit 14:32“ … */
fun silenceLine(res: Resources, info: SilenceInfo, now: Instant, zone: java.time.ZoneId = java.time.ZoneId.systemDefault()): String = when (info) {
    is SilenceInfo.Sleeping -> res.getString(R.string.silence_sleeping, silenceTime(res, info.until, now, zone))
    is SilenceInfo.SignedOff -> res.getString(R.string.silence_signed_off, silenceTime(res, info.since, now, zone))
    is SilenceInfo.Unreachable -> res.getString(R.string.silence_unreachable, silenceTime(res, info.since, now, zone))
    is SilenceInfo.Overslept -> res.getString(R.string.silence_overslept, silenceTime(res, info.since, now, zone))
}

/** „07:00“, an einem anderen Tag als heute „Mo 07:00“ (Uhrzeit des Telefons, 24 Stunden). */
fun silenceTime(res: Resources, at: Instant, now: Instant, zone: java.time.ZoneId = java.time.ZoneId.systemDefault()): String {
    val t = at.atZone(zone)
    // Immer Ziffern 0–9 (Locale.ROOT), wie im Text daneben; mit der Gerätesprache wären es z. B. arabische.
    val clock = String.format(Locale.ROOT, "%02d:%02d", t.hour, t.minute)
    if (t.toLocalDate() == now.atZone(zone).toLocalDate()) return clock
    // Mehr als sechs Tage entfernt: mit Datum, sonst wäre der Wochentag mehrdeutig.
    if (java.time.Duration.between(at, now).abs() > java.time.Duration.ofDays(6)) {
        val date = if (appLocale(res).language == "de") {
            String.format(Locale.ROOT, "%02d.%02d.", t.dayOfMonth, t.monthValue)
        } else {
            "${t.dayOfMonth} ${res.getStringArray(R.array.months_short)[t.monthValue - 1]}"
        }
        return "$date $clock"
    }
    return "${res.getStringArray(R.array.days_short)[t.dayOfWeek.value - 1]} $clock"
}

/** Zugang eines Clusters für Listen und Einstellungen: Host des Anmeldedienstes bzw. „Per Einladung als …“. */
fun accessText(res: Resources, row: ClusterRow): String = when (val a = row.record.config.access) {
    is io.github.marcobockelbrink.kubepulse.core.Access.Oidc -> a.issuer.host ?: a.issuer.toString()
    is io.github.marcobockelbrink.kubepulse.core.Access.Invite -> res.getString(R.string.cluster_via_invite, a.person)
}

fun lightName(res: Resources, light: Light): String = res.getString(
    when (light) {
        Light.GREEN -> R.string.light_green
        Light.YELLOW -> R.string.light_yellow
        Light.RED -> R.string.light_red
        Light.GREY -> R.string.light_grey
    },
)

/** Name der Anzeige (Vorlesen am großen Licht): die Ampelfarbe, bei Blau „Plattform-Update läuft“. */
fun displayName(res: Resources, display: DisplayLight): String = when (display) {
    DisplayLight.GREEN -> lightName(res, Light.GREEN)
    DisplayLight.GREY -> lightName(res, Light.GREY)
    DisplayLight.YELLOW -> lightName(res, Light.YELLOW)
    DisplayLight.RED -> lightName(res, Light.RED)
    DisplayLight.UPDATING -> res.getString(R.string.platform_update_headline)
}

/** „vor 5 s“, „vor 3 min“ … */
/** Bis hierhin (Sekunden) heißt ein Puls „gerade eben“ statt „vor 0 s“. */
private const val JUST_NOW_SECONDS = 5L

fun age(res: Resources, since: Instant, now: Instant): String {
    val s = maxOf(0L, Duration.between(since, now).seconds)
    return when {
        s < JUST_NOW_SECONDS -> res.getString(R.string.age_just_now)
        s < 60 -> res.getString(R.string.age_seconds, s.toInt())
        s < 3600 -> res.getString(R.string.age_minutes, (s / 60).toInt())
        s < 86_400 -> res.getString(R.string.age_hours, (s / 3600).toInt())
        else -> (s / 86_400).toInt().let { res.getQuantityString(R.plurals.age_days, it, it) }
    }
}

/**
 * Sprache für Datums- und Zahlenformate: die Sprache, in der Android die App-Texte gewählt hat (`app_language`), mit
 * der Region des Geräts. Auf einem französischen Gerät (keine französischen Texte, also Englisch) heißt ein Datum so
 * „Saturday …“ statt „samedi …“ und passt zu den Texten darum herum.
 */
fun appLocale(res: Resources): Locale {
    val device = res.configuration.locales[0] ?: Locale.getDefault()
    val language = res.getString(R.string.app_language)
    if (device.language == language) return device
    return runCatching { Locale.Builder().setLanguage(language).setRegion(device.country).build() }
        .getOrDefault(Locale.forLanguageTag(language))
}

/** Wie Uhrzeiten geschrieben werden: Sprache, Zeitzone und die 12-/24-Stunden-Einstellung des Geräts. */
data class TimeStyle(val locale: Locale, val zone: ZoneId, val use24Hour: Boolean) {
    companion object {
        fun of(context: Context, zone: ZoneId = ZoneId.systemDefault()) = TimeStyle(
            locale = appLocale(context.resources),
            zone = zone,
            use24Hour = android.text.format.DateFormat.is24HourFormat(context),
        )
    }
}

/** Größe der Zahl im Tacho bei normaler Schrift, in dp. */
private const val GAUGE_VALUE_DP = 18f

/** Anteil der Tachobreite, den die Schrift der Zahl höchstens hoch sein darf, damit „100 %“ in den Bogen passt. */
private const val GAUGE_VALUE_PER_WIDTH = 0.2f

/**
 * Schriftgröße der Zahl im Tacho in dp: 18 dp mal der Schriftgröße des Geräts, aber höchstens ein Fünftel
 * der Tachobreite. Die Zahl steht in einem Halbkreis; mehr passt nicht hinein, ohne abgeschnitten zu werden
 * (bei 90 dp Breite sind das 18 dp, bei 132 dp gut 26 dp).
 */
fun gaugeValueSizeDp(widthDp: Float, fontScale: Float): Float =
    minOf(GAUGE_VALUE_DP * fontScale, GAUGE_VALUE_PER_WIDTH * widthDp)

/** Kalendertag von [at] in [zone]; `null` für Zeiten, die die App nicht anzeigt ([ShownTime]). */
fun localDate(at: Instant, zone: ZoneId): LocalDate? = if (ShownTime.isShown(at)) at.atZone(zone).toLocalDate() else null

/**
 * „seit 12:31“; an einem anderen Tag als [now] mit Datum („seit 12. Dez., 12:31“), in einem anderen Jahr
 * mit Jahr („seit 12. Dez. 2025, 12:31“). Wie iOS `ProblemText.since`. Eine Zeit in der Zukunft (Uhr des
 * Agenten geht vor) steht da wie jede andere. `null` für Zeiten, die die App nicht anzeigt ([ShownTime]);
 * die Funktion wirft für kein [Instant].
 */
fun sinceText(res: Resources, at: Instant, now: Instant, style: TimeStyle): String? =
    sinceText(res, at, localDate(now, style.zone), style)

/** Wie oben, mit dem heutigen Kalendertag [today] statt der Uhrzeit: nur von ihm hängt der Text ab. */
fun sinceText(res: Resources, at: Instant, today: LocalDate?, style: TimeStyle): String? {
    val zoned = if (ShownTime.isShown(at)) at.atZone(style.zone) else return null
    val day = zoned.toLocalDate()
    val time = if (style.use24Hour) "Hm" else "hm"
    val skeleton = when {
        day == today -> time
        day.year == today?.year -> "MMMd$time"
        else -> "yMMMd$time"
    }
    val format = DateFormat.getInstanceForSkeleton(skeleton, style.locale)
    // Die Ortszeit rechnet dieselbe Zone aus wie den Tagesvergleich; ICU schreibt sie nur noch hin (in GMT,
    // um den Abstand verschoben). ICU kennt nicht jede Zonen-ID (z. B. „UTC+02:00“) und schriebe sonst still
    // in GMT. Das Muster nennt keine Zone.
    format.timeZone = TimeZone.GMT_ZONE
    val localMillis = at.toEpochMilli() + zoned.offset.totalSeconds * MILLIS_PER_SECOND
    return res.getString(R.string.detail_since, format.format(Date(localMillis)))
}

private const val MILLIS_PER_SECOND = 1000L

/** „3 min“, „2 h“ … (Dauer ohne „vor“). */
fun duration(res: Resources, since: Instant, now: Instant): String {
    val s = maxOf(0L, Duration.between(since, now).seconds)
    return when {
        s < 60 -> res.getString(R.string.duration_seconds, s.toInt())
        s < 3600 -> res.getString(R.string.duration_minutes, (s / 60).toInt())
        s < 86_400 -> res.getString(R.string.duration_hours, (s / 3600).toInt())
        else -> (s / 86_400).toInt().let { res.getQuantityString(R.plurals.duration_days, it, it) }
    }
}

/** Verständliche Meldung; enthält nie Tokens, Zertifikate oder Namen. */
fun problemText(res: Resources, p: Problem): String = res.getString(
    when (p) {
        Problem.INVALID_LINK -> R.string.problem_invalid_link
        Problem.DUPLICATE -> R.string.problem_duplicate
        Problem.PENDING_OPEN -> R.string.problem_pending_open
        Problem.STORE_UNREADABLE -> R.string.problem_store_unreadable
        Problem.STORE_WRITE -> R.string.problem_store_write
        Problem.NETWORK -> R.string.problem_network
        Problem.LOGIN -> R.string.problem_login
        Problem.NOT_SENDER_CONSTRAINED -> R.string.problem_not_sender_constrained
        Problem.NOT_AUTHORIZED -> R.string.problem_not_authorized
        Problem.RATE_LIMITED -> R.string.problem_rate_limited
        Problem.APP_TOO_OLD -> R.string.problem_app_too_old
        Problem.NO_SECURE_HARDWARE -> R.string.problem_no_secure_hardware
        Problem.AGENT -> R.string.problem_agent
        Problem.NOTIFICATIONS_OFF -> R.string.problem_notifications_off
        Problem.PUSH_UNAVAILABLE -> R.string.problem_push_unavailable
        Problem.PUSH_REJECTED -> R.string.problem_push_rejected
        Problem.PUSH_TOO_MANY_DEVICES -> R.string.problem_push_too_many_devices
        Problem.CA_MISMATCH -> R.string.problem_ca_mismatch
        Problem.CA_NOT_SENT -> R.string.problem_ca_not_sent
        Problem.INVITE_INVALID -> R.string.problem_invite_invalid
        Problem.INVITE_USED -> R.string.problem_invite_used
        Problem.INVITE_NO_ACCESS -> R.string.problem_invite_no_access
        Problem.INVITE_UNREACHABLE -> R.string.problem_invite_unreachable
        Problem.INVITE_AGENT_TOO_OLD -> R.string.problem_invite_agent_too_old
        Problem.INVITE_RATE_LIMITED -> R.string.problem_invite_rate_limited
        Problem.SETTINGS_TOO_MANY -> R.string.problem_settings_too_many
        Problem.SETTINGS_RANGE -> R.string.problem_settings_range
        Problem.UNKNOWN -> R.string.problem_unknown
    },
)

/** „niedrig“, „mittel“, „hoch“, „kritisch“ (gleich `PushText.levelName`). */
fun cveLevel(res: Resources, l: CveLevel): String = res.getString(
    when (l) {
        CveLevel.LOW -> R.string.cve_level_low
        CveLevel.MEDIUM -> R.string.cve_level_medium
        CveLevel.HIGH -> R.string.cve_level_high
        CveLevel.CRITICAL -> R.string.cve_level_critical
    },
)

/** „1.31.2 (3 Nodes), 1.31.4 (1 Node) → behoben in 1.31.6“; ohne Node-Zahl beim API-Server (wie iOS `CVEText.versions`). */
fun cveVersions(res: Resources, v: Vulnerability): String {
    val current = v.current.joinToString(", ") { c ->
        if (c.nodes == 0) c.version else "${c.version} (${res.getQuantityString(R.plurals.cve_nodes, c.nodes, c.nodes)})"
    }
    val fix = if (v.fixed.isEmpty()) res.getString(R.string.cve_no_fix) else res.getString(R.string.cve_fixed_in, v.fixed.joinToString(", "))
    return if (current.isEmpty()) fix else "$current → $fix"
}

/** Ansage des Schilds: „2 Sicherheitslücken, höchste: kritisch“. */
fun cveBadge(res: Resources, b: CveCheck.Badge): String = res.getQuantityString(R.plurals.cve_badge, b.count, b.count, cveLevel(res, b.level))

/** „Aus“, „ab mittel“, „ab hoch“, „ab kritisch“. */
fun cveThreshold(res: Resources, t: CveThreshold): String = res.getString(
    when (t) {
        CveThreshold.OFF -> R.string.push_cve_off
        CveThreshold.MEDIUM -> R.string.push_cve_medium
        CveThreshold.HIGH -> R.string.push_cve_high
        CveThreshold.CRITICAL -> R.string.push_cve_critical
    },
)

/** „Neuer Patch: v1.35.12“ oder „Aktueller Patch“; `null`, wenn nichts dazu bekannt ist (wie iOS `ClusterInfoText.patch`). */
fun versionPatch(res: Resources, info: ClusterInfo, now: Instant): String? = when (val p = info.patch(now)) {
    is PatchState.Newer -> res.getString(R.string.versions_newer_patch, "v" + p.version.removePrefix("v"))
    PatchState.Current -> res.getString(R.string.versions_current_patch)
    null -> null
}

/** „Support bis 28.02.2027“, danach „Support endete am …“; bei Anbieter-Versionen als Angabe des Projekts. */
fun versionSupport(res: Resources, info: ClusterInfo, now: Instant): String? {
    // Der Tag ist als Mitternacht UTC gemeint, sonst stünde westlich davon der Vortag da.
    val day = DateTimeFormatter.ofLocalizedDate(FormatStyle.MEDIUM).withLocale(appLocale(res))
        .format((info.supportEnds ?: return null).atZone(ZoneOffset.UTC))
    val ended = info.supportEnded(now)
    val text = when {
        info.managed -> if (ended) R.string.versions_project_support_ended else R.string.versions_project_support_until
        else -> if (ended) R.string.versions_support_ended else R.string.versions_support_until
    }
    return res.getString(text, day)
}

/** Je Version eine Zeile „12 × v1.35.6“, am Ende „+2 weitere“. */
fun versionLines(res: Resources, counts: List<VersionCount>, hidden: Int): List<String> =
    counts.map { "${it.nodes} × ${it.version}" } + listOfNotNull(if (hidden > 0) res.getString(R.string.versions_more, hidden) else null)

/** Dasselbe zum Vorlesen: „12 Nodes: v1.35.6“. */
fun versionLinesSpoken(res: Resources, counts: List<VersionCount>, hidden: Int): String =
    (counts.map { "${res.getQuantityString(R.plurals.cve_nodes, it.nodes, it.nodes)}: ${it.version}" } +
        listOfNotNull(if (hidden > 0) res.getString(R.string.versions_more, hidden) else null)).joinToString(", ")

/** Ab so vielen Tagen zählt die Restlaufzeit eines Zertifikats in Jahren. */
const val CERT_YEARS_FROM_DAYS = 730

/**
 * „läuft ab in 5 Tagen“ (Tage abgerundet), ab 2 Jahren „läuft ab in 9 Jahren“, unter 24 Stunden „läuft heute ab“,
 * „abgelaufen“ (wie iOS `CertText.remaining`).
 */
fun certRemaining(res: Resources, notAfter: Instant, now: Instant): String {
    val r = Duration.between(now, notAfter)
    if (r <= Duration.ZERO) return res.getString(R.string.cert_expired)
    val days = r.toDays().toInt()
    return when {
        days < 1 -> res.getString(R.string.cert_expires_today)
        days >= CERT_YEARS_FROM_DAYS -> res.getString(R.string.cert_expires_in_years, days / 365)
        else -> res.getQuantityString(R.plurals.cert_expires_in_days, days, days)
    }
}

/** Zeile zum Stand der Kubelet-Prüfung; `null`, wenn der Agent nichts dazu sagt. */
fun certKubelet(res: Resources, c: CertCheck): String? = when (val k = c.kubelet) {
    KubeletCerts.Ok -> res.getString(R.string.cert_kubelet_ok)
    KubeletCerts.NoAccess -> res.getString(R.string.cert_kubelet_no_access)
    is KubeletCerts.Partial -> res.getQuantityString(R.plurals.cert_kubelet_partial, k.unreachable, k.unreachable)
    KubeletCerts.Off -> res.getString(R.string.cert_kubelet_off)
    null -> null
}

/**
 * Alle Zeilen zum Stand der Kubelet-Prüfung. Bei teils nicht erreichten Kubelets
 * kommt zur Zahl auch der Hinweis „nur Serving-Zertifikat sichtbar“ hinzu, denn auch
 * die erreichten Kubelets zeigen nur dieses. Leer, wenn der Agent nichts sagt.
 */
fun certKubeletLines(res: Resources, c: CertCheck): List<String> {
    val line = certKubelet(res, c) ?: return emptyList()
    return if (c.kubelet is KubeletCerts.Partial) listOf(line, res.getString(R.string.cert_kubelet_ok)) else listOf(line)
}

/** Ansage des Symbols: „2 Zertifikate laufen in 30 Tagen oder früher ab“. */
fun certBadge(res: Resources, count: Int): String = res.getQuantityString(R.plurals.cert_badge, count, count)

/** „Aus“, „Alle Stufen (ab 30 Tagen)“, „Nur 7 Tage und kürzer“. */
fun certThreshold(res: Resources, t: CertThreshold): String = res.getString(
    when (t) {
        CertThreshold.OFF -> R.string.push_cert_off
        CertThreshold.D30 -> R.string.push_cert_d30
        CertThreshold.D7 -> R.string.push_cert_d7
    },
)

// Verlauf (wie iOS `EventText`): Das Log speichert Gründe sprachneutral (Node-Name, `ns/pod (N×)`, `ns/pod [Grund]`, `+N`);
// die Wörter kommen erst hier dazu.

/** Titel eines Eintrags: „Grün → Rot“ bei Farbwechseln, sonst der Text der Art; Node-Arten nennen den Node. */
fun eventTitle(res: Resources, e: LogEntry): String = when (e.kind) {
    LogKind.COLOR_CHANGE -> "${eventLightName(res, e.from)} → ${eventLightName(res, e.to)}"
    LogKind.CLUSTER_ADDED -> res.getString(R.string.event_cluster_added)
    LogKind.CLUSTER_REMOVED -> res.getString(R.string.event_cluster_removed)
    LogKind.DEVICE_ENROLLED -> res.getString(R.string.event_device_enrolled)
    LogKind.DEVICE_RENEWED -> res.getString(R.string.event_device_renewed)
    LogKind.LOGIN_REQUIRED -> res.getString(R.string.state_login_required)
    LogKind.NOT_AUTHORIZED -> res.getString(R.string.state_not_authorized)
    LogKind.CONNECTION_LOST -> res.getString(R.string.event_connection_lost)
    LogKind.CONNECTION_RESTORED -> res.getString(R.string.event_connection_restored)
    LogKind.AGENT_HISTORY_START -> res.getString(R.string.event_agent_history_start)
    LogKind.HISTORY_GAP -> res.getString(R.string.event_history_gap)
    LogKind.HISTORY_TRUNCATED -> res.getString(R.string.event_history_truncated)
    LogKind.NODE_LOST -> res.getString(R.string.event_node_lost, eventNodeName(e))
    LogKind.NODE_REMOVED_AUTOSCALER -> res.getString(R.string.event_node_removed_autoscaler, eventNodeName(e))
    LogKind.NODE_REMOVED_MAINTENANCE -> res.getString(R.string.event_node_removed_maintenance, eventNodeName(e))
    LogKind.NODE_REMOVED -> res.getString(R.string.event_node_removed, eventNodeName(e))
    LogKind.NODE_JOINED -> res.getString(R.string.event_node_joined, eventNodeName(e))
    LogKind.NODE_CHANGED -> res.getString(R.string.event_node_changed, eventNodeName(e))
}

/** Der Name steht im Titel (gesäubert, nie leer). */
private fun eventNodeName(e: LogEntry): String = e.reasons.firstOrNull() ?: EventLog.EMPTY_NAME

private fun eventLightName(res: Resources, light: Light?): String = lightName(res, light ?: Light.GREY)

/** Erklärung für Zeilen, die Fragen aufwerfen (Lücke, Kürzung); sonst `null`. */
fun eventHelp(res: Resources, e: LogEntry): String? = when (e.kind) {
    LogKind.HISTORY_GAP -> res.getString(R.string.event_history_gap_help)
    LogKind.HISTORY_TRUNCATED -> res.getString(R.string.event_history_truncated_help)
    else -> null
}

/** Für TalkBack: „von Grün zu Gelb“ statt des Pfeils. */
fun eventSpokenTitle(res: Resources, e: LogEntry): String =
    if (e.kind != LogKind.COLOR_CHANGE) eventTitle(res, e) else res.getString(R.string.event_color_change_spoken, eventLightName(res, e.from), eventLightName(res, e.to))

/**
 * Ein Grund: `+N` → „+N weitere“, `ns/pod (N×)` unverändert, `ns/pod [Grund]` (Pod startet nicht) → „ns/pod (Image nicht ladbar)“,
 * sonst Node → „… nicht bereit“.
 */
fun eventReason(res: Resources, raw: String): String {
    if (raw.startsWith("+")) raw.drop(1).toIntOrNull()?.let { return res.getString(R.string.detail_more_crashing, it) }
    if (raw.contains('/')) {
        val stuck = EventLog.stuckParts(raw) ?: return raw
        val why = if (stuck.second.isEmpty()) res.getString(R.string.detail_pod_stuck) else stuckReason(res, stuck.second)
        return "${stuck.first} ($why)"
    }
    return res.getString(R.string.event_reason_node_not_ready, raw)
}

/** Gründe einer Zeile, durch Komma getrennt; bei Node-Einträgen leer (der Name steht schon im Titel). */
fun eventReasons(res: Resources, e: LogEntry): String =
    if (e.kind.isNode) "" else e.reasons.joinToString(", ") { eventReason(res, it) }

/** Hinweis „Agent-Verlauf seit …“ zur Marke `agentHistoryStart` (Datum mit Jahr und Uhrzeit nach den Einstellungen des Geräts). */
fun agentSinceText(res: Resources, marker: LogEntry, style: TimeStyle): String =
    res.getString(R.string.history_agent_since, formatSkeleton(marker.time, style, "yMMMd" + if (style.use24Hour) "Hm" else "hm"))

/** Uhrzeit einer Zeile; mit [showDay] an einem anderen Tag als [today] mit Tag und Monat. */
fun eventTimeText(at: Instant, today: LocalDate?, style: TimeStyle, showDay: Boolean): String {
    val time = if (style.use24Hour) "Hm" else "hm"
    val other = showDay && at.atZone(style.zone).toLocalDate() != today
    return formatSkeleton(at, style, if (other) "MMMd$time" else time)
}

/** Überschrift eines Tages: „Heute“, „Gestern“, sonst „Mittwoch, 9. Dezember“. */
fun eventDayTitle(res: Resources, day: LocalDate, today: LocalDate?, style: TimeStyle): String = when (day) {
    today -> res.getString(R.string.history_today)
    today?.minusDays(1) -> res.getString(R.string.history_yesterday)
    else -> formatSkeleton(day.atStartOfDay(style.zone).toInstant(), style, "EEEEMMMMd")
}

/** Zeit oder Datum nach ICU-Muster [skeleton] in der Zeitzone aus [style]. */
private fun formatSkeleton(at: Instant, style: TimeStyle, skeleton: String): String {
    val format = DateFormat.getInstanceForSkeleton(skeleton, style.locale)
    // Wie in `sinceText`: die Ortszeit rechnet java.time aus, ICU schreibt sie nur hin (in GMT, um den Abstand verschoben).
    format.timeZone = TimeZone.GMT_ZONE
    val offset = at.atZone(style.zone).offset.totalSeconds
    return format.format(Date(at.toEpochMilli() + offset * MILLIS_PER_SECOND))
}
