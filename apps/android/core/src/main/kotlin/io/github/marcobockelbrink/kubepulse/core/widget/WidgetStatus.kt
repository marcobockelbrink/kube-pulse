package io.github.marcobockelbrink.kubepulse.core.widget

import io.github.marcobockelbrink.kubepulse.core.CLOCK_SKEW_TOLERANCE_SECONDS
import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo
import java.time.Duration
import java.time.Instant
import java.util.UUID

// Was die Widgets zeigen. Zwei Quellen je Cluster: was die App zuletzt selbst sah und was der Relay zuletzt
// meldete; die jüngere gilt. iOS rechnet gleich (`KubePulseCore/WidgetStatus.swift`).

/** Anzeigezustand im Widget. [rank] ist die Schwere: schläft < grün < blau < grau < gelb < rot; beide Grau gleich. */
enum class WidgetLight(val rank: Int) {
    SLEEPING(-1),
    GREEN(0),
    UPDATING(1),

    /** Stand unbekannt oder zu alt. */
    STALE(2),

    /** Der Cluster meldet sich laut Relay nicht mehr (still oder abgemeldet). */
    UNREACHABLE(2),
    YELLOW(3),
    RED(4),
    ;

    companion object {
        fun of(l: Light): WidgetLight = when (l) {
            Light.GREEN -> GREEN
            Light.YELLOW -> YELLOW
            Light.RED -> RED
            Light.GREY -> STALE
        }

        /** Was die App sicher weiß; `null` bei Grau (keine Verbindung, veraltet): dann gilt die letzte Ablesung weiter. */
        fun of(d: DisplayLight): WidgetLight? = when (d) {
            DisplayLight.GREEN -> GREEN
            DisplayLight.UPDATING -> UPDATING
            DisplayLight.YELLOW -> YELLOW
            DisplayLight.RED -> RED
            DisplayLight.GREY -> null
        }
    }
}

/** Eine Ablesung der App ([at] = Empfangszeit des Pulses). */
data class WidgetReading(val light: WidgetLight, val at: Instant)

/** Eine Antwort des Relays und wann sie gelesen wurde. */
data class WidgetRelayReading(val state: ClusterRelayState, val at: Instant) {
    /** Farbe laut Relay. Läuft ein Plattform-Update, erscheinen Grün und Gelb wie am Handy als Blau; Rot geht vor. */
    internal val light: WidgetLight?
        get() = state.status?.let { s ->
            if (state.updating && (s == Light.GREEN || s == Light.YELLOW)) WidgetLight.UPDATING else WidgetLight.of(s)
        }

    /**
     * Nach einem Neustart kennt der Relay die Farbe erst wieder mit der nächsten Meldung (bis 15 min). Fehlt sie bei
     * unveränderter letzter Meldung und ist der Cluster nicht still, gilt die bisher gelesene weiter (samt laufendem Update):
     * Aus Rot würde sonst wieder ein älteres Grün der App.
     */
    fun keepingColor(old: WidgetRelayReading?): WidgetRelayReading {
        val color = old?.state?.status
        if (state.status != null || color == null || SilenceInfo.of(state, at) != null) return this
        val moved = Duration.between(old.state.lastReport, state.lastReport).abs()
        if (moved > Duration.ofSeconds(CLOCK_SKEW_TOLERANCE_SECONDS.toLong())) return this
        return copy(state = state.copy(status = color, updating = old.state.updating))
    }
}

/** @property at von wann der Stand ist; `null`, wenn es nie einen gab. */
data class WidgetStatus(val light: WidgetLight, val at: Instant?)

data class WidgetCluster(val id: UUID, val name: String, val app: WidgetReading?, val relay: WidgetRelayReading?) {
    override fun toString(): String = "WidgetCluster(id=$id)" // nie Namen ins Log

    /**
     * Welche Quelle gilt:
     * - Farbe des Relays: ab der letzten **Meldung** des Clusters gerechnet (sie kann beim Lesen 20 min alt sein). Sah die
     *   App ihn danach selbst, gilt die App (der Agent meldet Wechsel sofort, ein neuerer hätte eine jüngere Meldung), außer
     *   der Relay nannte beim späteren Lesen eine schlimmere Farbe.
     * - Stille laut Relay: gilt, wenn sie nach der App gelesen wurde.
     */
    fun status(now: Instant): WidgetStatus {
        // Uhr zurückgestellt: Eine Ablesung aus der Zukunft darf keine echte verdecken.
        val seen = app?.takeIf { Duration.between(it.at, now) >= SKEW }
        if (relay != null) {
            val light = relay.light
            if (light != null) {
                val valid = isFresh(relay.state.lastReport, now) && isFresh(relay.at, now)
                // Nach der App gelesen und schlimmer: vermutlich ein zweiter Agent, den die App nicht sieht. Im Zweifel gilt das
                // Schlimmere; nur Blau verdeckt wie in der App ein Gelb.
                val hides = if (seen?.light == WidgetLight.UPDATING) WidgetLight.YELLOW.rank else seen?.light?.rank ?: -1
                // Auch abgelaufen: Dann ist der Stand grau, nicht wieder das ältere Grün der App.
                val past = Duration.between(relay.at, now) >= SKEW
                val worse = past && (seen == null || relay.at >= seen.at) && light.rank > hides
                if (seen != null && !worse && seen.at > relay.state.lastReport && isFresh(seen.at, now)) {
                    return WidgetStatus(seen.light, seen.at)
                }
                return WidgetStatus(if (valid) light else WidgetLight.STALE, relay.at)
            }
            if (seen == null || relay.at >= seen.at) {
                val rests = restsUntil(relay)
                if (rests != null) return WidgetStatus(if (now < rests) WidgetLight.SLEEPING else WidgetLight.STALE, relay.at)
                if (SilenceInfo.of(relay.state, relay.at) != null) {
                    return WidgetStatus(if (isFresh(relay.at, now)) WidgetLight.UNREACHABLE else WidgetLight.STALE, relay.at)
                }
                // Relay ohne Farbe, Cluster nicht still: Es gilt, was die App sah.
            }
        }
        val a = seen ?: app ?: return WidgetStatus(WidgetLight.STALE, null)
        return WidgetStatus(if (isFresh(a.at, now)) a.light else WidgetLight.STALE, a.at)
    }

    /** Zeitpunkte, zu denen sich der Zustand ohne neue Daten ändern kann. */
    internal val expiries: List<Instant>
        get() = listOfNotNull(app?.at, relay?.at, relay?.state?.takeIf { it.status != null }?.lastReport).map { it.plus(VALID_FOR) } +
            listOfNotNull(relay?.takeIf { it.state.status == null }?.let(::restsUntil))

    companion object {
        private val SKEW: Duration = Duration.ofSeconds(-CLOCK_SKEW_TOLERANCE_SECONDS.toLong())

        /** So lange gilt ein Stand, danach wird er grau. Das System lädt Widgets nur etwa alle 30 min neu. */
        val VALID_FOR: Duration = Duration.ofHours(1)

        fun isFresh(at: Instant, now: Instant): Boolean = Duration.between(at, now).let { it >= SKEW && it <= VALID_FOR }

        /**
         * Der Relay sah den Cluster beim Lesen schlafen, oder die Weckzeit war keine 20 min her (so lange wartet auch der
         * Relay): ruhig bis 20 min nach dem Wecken.
         */
        private fun restsUntil(r: WidgetRelayReading): Instant? {
            // Wer sich noch meldet, ist wach (auch ohne Farbe vom Relay).
            val silence = SilenceInfo.of(r.state, r.at) ?: return null
            if (silence is SilenceInfo.Sleeping) return silence.until.plus(SilenceInfo.THRESHOLD)
            val seen = maxOf(r.state.lastReport, r.state.signedOff ?: Instant.MIN)
            val wake = r.state.sleep?.prevWake(r.at) ?: return null
            return if (wake > seen && Duration.between(wake, r.at) < SilenceInfo.THRESHOLD) wake.plus(SilenceInfo.THRESHOLD) else null
        }
    }
}

/** Inhalt eines Widgets: die gewählten Cluster, schlimmster zuerst. */
data class WidgetBoard(val rows: List<Row>) {
    data class Row(val id: UUID, val name: String, val status: WidgetStatus) {
        override fun toString(): String = "Row(id=$id)"
    }

    data class Fit(val rows: List<Row>, val more: Int)

    /** Schlimmster Zustand; Schlafende zählen nur, wenn alle schlafen. `null` ohne Cluster. */
    val worst: WidgetLight? get() = rows.firstOrNull()?.status?.light

    /** Zahl der Cluster mit Problem (rot oder gelb). */
    val problems: Int get() = rows.count { it.status.light == WidgetLight.RED || it.status.light == WidgetLight.YELLOW }

    /** Ältester gezeigter Stand; veraltete und schlafende Cluster zählen nur, wenn es keine anderen gibt. */
    val stand: Instant?
        get() = rows.filter { it.status.light != WidgetLight.SLEEPING && it.status.light != WidgetLight.STALE }
            .ifEmpty { rows }.mapNotNull { it.status.at }.minOrNull()

    /** Anzahl je Zustand, schlimmster zuerst (ohne Clusternamen). */
    fun counts(): List<Pair<WidgetLight, Int>> = COUNT_ORDER.mapNotNull { l ->
        rows.count { it.status.light == l }.takeIf { it > 0 }?.let { l to it }
    }

    /** Was in [slots] Zeilen passt; reicht es nicht, bleibt die letzte Zeile für „+N weitere“. */
    fun fitting(slots: Int): Fit {
        if (rows.size <= slots) return Fit(rows, 0)
        val shown = maxOf(0, slots - 1)
        return Fit(rows.take(shown), rows.size - shown)
    }

    companion object {
        private val COUNT_ORDER = listOf(
            WidgetLight.RED, WidgetLight.YELLOW, WidgetLight.UNREACHABLE, WidgetLight.STALE,
            WidgetLight.UPDATING, WidgetLight.GREEN, WidgetLight.SLEEPING,
        )

        /** Nächster Zeitpunkt nach [now], zu dem sich die Anzeige ohne neue Daten ändern kann. */
        fun nextChange(clusters: List<WidgetCluster>, now: Instant): Instant? =
            changes(clusters, now).firstOrNull()

        /** Alle Zeitpunkte nach [now], zu denen sich die Anzeige ohne neue Daten ändern kann, aufsteigend. */
        internal fun changes(clusters: List<WidgetCluster>, now: Instant): List<Instant> =
            clusters.flatMap { it.expiries }.filter { it >= now }.distinct().sorted().map { it.plusSeconds(1) }

        /** [chosen] `null`: alle. Ein gewählter, inzwischen entfernter Cluster fehlt einfach. */
        fun of(clusters: List<WidgetCluster>, chosen: Set<UUID>?, now: Instant): WidgetBoard = WidgetBoard(
            clusters.filter { chosen == null || it.id in chosen }
                .map { Row(it.id, it.name, it.status(now)) }
                .sortedWith(compareByDescending<Row> { it.status.light.rank }.thenBy(String.CASE_INSENSITIVE_ORDER) { it.name }),
        )
    }
}
