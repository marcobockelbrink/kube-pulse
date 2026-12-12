package io.github.marcobockelbrink.kubepulse.ui

import android.content.res.Resources
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.isStale
import io.github.marcobockelbrink.kubepulse.core.light
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.Problem
import java.time.Duration
import java.time.Instant

/**
 * Aufbereiteter Zustand eines Clusters für Übersicht und Detail (wie iOS `ClusterSummary`). [invite]: eingeladenes
 * Gerät (ein abgelaufenes Zertifikat heißt dann „neue Einladung nötig“ statt „Gerät neu anmelden“).
 */
class ClusterSummary(val state: ClusterState, now: Instant, val invite: Boolean = false) {
    val light: Light = light(state, now)
    val pulse: PulseSnapshot? = (state as? ClusterState.Live)?.pulse
    val receivedAt: Instant? = (state as? ClusterState.Live)?.receivedAt
    val isStale: Boolean = (state as? ClusterState.Live)?.let { isStale(it.receivedAt, it.pulse.intervalSeconds, now) } ?: false

    /** Crashende Pods bzw. nicht bereite Nodes, die der Agent nicht mehr aufgelistet hat (Listen sind begrenzt). */
    val hiddenCrashingPods: Int get() = maxOf(0, (pulse?.podsCrashing ?: 0) - (pulse?.crashingPods?.size ?: 0))
    val hiddenNotReadyNodes: Int
        get() = pulse?.let { maxOf(0, it.nodesTotal - it.nodesReady - it.notReadyNodes.size) } ?: 0

    /** Kurzer Grund („1 Node nicht bereit“, „Keine Verbindung“ …). */
    fun reason(res: Resources): String = when (state) {
        ClusterState.NoConnection -> res.getString(R.string.state_no_connection)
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
                        val n = maxOf(1, p.nodesTotal - p.nodesReady)
                        res.getQuantityString(R.plurals.reason_nodes_not_ready, n, n)
                    }
                    Light.YELLOW -> res.getQuantityString(R.plurals.reason_pods_crashing, p.podsCrashing, p.podsCrashing)
                    Light.GREEN -> res.getString(R.string.reason_nodes_ready, p.nodesReady, p.nodesTotal)
                    Light.GREY -> res.getString(R.string.state_unknown)
                }
            }
        }
    }

    /** Erklärung bei Zuständen ohne (frische) Daten; `null`, wenn es keine braucht. */
    fun note(res: Resources): String? = when (state) {
        ClusterState.NoConnection -> res.getString(R.string.note_no_connection)
        ClusterState.NotAuthorized -> res.getString(R.string.note_not_authorized)
        is ClusterState.UpdateRequired -> res.getString(R.string.note_update_required)
        ClusterState.AgentTooOld -> res.getString(R.string.note_agent_too_old)
        ClusterState.AccessRevoked -> res.getString(R.string.note_access_revoked)
        ClusterState.DeviceExpired -> if (invite) res.getString(R.string.note_invite_expired) else null
        ClusterState.LoginRequired -> null
        is ClusterState.Live -> if (isStale) res.getString(R.string.note_stale) else null
    }
}

fun ClusterRow.summary(now: Instant) = ClusterSummary(state, now, record.config.isInvite)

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
        Problem.UNKNOWN -> R.string.problem_unknown
    },
)
