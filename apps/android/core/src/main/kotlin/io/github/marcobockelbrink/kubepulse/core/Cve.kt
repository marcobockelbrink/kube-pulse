package io.github.marcobockelbrink.kubepulse.core

import java.net.URI
import java.net.URISyntaxException
import java.time.Duration
import java.time.Instant

/** Schweregrad einer Sicherheitslücke, aufsteigend (wie iOS `CVELevel`). */
enum class CveLevel(val wire: String) {
    LOW("low"), MEDIUM("medium"), HIGH("high"), CRITICAL("critical");

    companion object {
        /** `null` bei unbekanntem oder fehlendem Wert. */
        fun parse(s: String?): CveLevel? = entries.firstOrNull { it.wire == s }
    }
}

/** Eine Version im Einsatz und wie viele Nodes sie fahren (0 beim API-Server). */
data class VersionCount(val version: String, val nodes: Int)

/**
 * Eine Sicherheitslücke, die den Cluster betrifft, gesäubert für die Anzeige (`kubepulse.v1.Vulnerability`).
 *
 * @property url nur `https` mit Host und ohne Benutzerangaben ([safeUrl]), sonst `null`.
 * @property managed Managed-Cluster (Anbieter-Zusatz erkannt): Bulletin des Anbieters prüfen.
 */
data class Vulnerability(
    val id: String,
    val component: String,
    val level: CveLevel,
    val current: List<VersionCount>,
    val fixed: List<String>,
    val url: String?,
    val managed: Boolean,
) {
    companion object {
        const val MAX_URL = 512

        /** Link nur, wenn er `https` mit Host ist, ohne Benutzerangaben (sonst gar keiner). */
        fun safeUrl(s: String): String? {
            if (s.isEmpty() || s.length > MAX_URL) return null
            val u = try {
                URI(s)
            } catch (_: URISyntaxException) {
                return null
            }
            if (!u.scheme.equals("https", ignoreCase = true) || u.host.isNullOrEmpty() || u.rawUserInfo != null) return null
            return s
        }
    }
}

/** Was der Puls zu Sicherheitslücken sagt (`Pulse.cve`). */
enum class CveState {
    /** Agent ohne CVE-Prüfung. */
    AGENT_TOO_OLD,

    /** Push ist nicht eingerichtet, der Agent hat keine Liste. */
    NO_PUSH,

    /** Push eingerichtet, die erste Liste fehlt noch. */
    PENDING,
    OK,
}

/**
 * Sicherheitslücken laut Puls (wie iOS `CVEList`): Liste schwerste zuerst, [total] alle offenen Funde (nie
 * weniger als gelistet). Ändert die Ampel nie.
 */
data class CveCheck(val state: CveState, val listTime: Instant?, val vulnerabilities: List<Vulnerability>, val total: Int) {
    /** Schild in der Übersicht: Anzahl und höchster Schweregrad. */
    data class Badge(val count: Int, val level: CveLevel)

    /** Funde, die nicht in der Liste stehen („+N weitere“). */
    val hidden: Int get() = maxOf(0, total - vulnerabilities.size)

    val highest: CveLevel? get() = vulnerabilities.maxOfOrNull { it.level }

    /** `null`, solange nichts offen ist (oder keine Liste da ist). */
    val badge: Badge?
        get() {
            val level = highest ?: return null
            return if (state == CveState.OK && total > 0) Badge(total, level) else null
        }

    /** Älter als [STALE_AFTER]: Stand in Gelb. */
    fun isStale(now: Instant): Boolean {
        val at = listTime ?: return false
        return state == CveState.OK && Duration.between(at, now) > STALE_AFTER
    }

    companion object {
        val STALE_AFTER: Duration = Duration.ofHours(24)
        val AGENT_TOO_OLD = CveCheck(CveState.AGENT_TOO_OLD, null, emptyList(), 0)
    }
}
