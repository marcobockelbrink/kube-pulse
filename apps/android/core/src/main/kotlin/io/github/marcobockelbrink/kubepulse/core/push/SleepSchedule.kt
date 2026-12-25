package io.github.marcobockelbrink.kubepulse.core.push

import java.util.Locale
import io.github.marcobockelbrink.kubepulse.core.Light
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.intOrNull
import java.time.DayOfWeek
import java.time.Duration
import java.time.Instant
import java.time.LocalDateTime
import java.time.ZoneId
import java.time.temporal.TemporalAdjusters

/**
 * Uhrzeit als "HH:MM", wie der Relay sie erwartet (`internal/pushproto/sleep.go`: nur 0–9). Immer mit `Locale.ROOT`:
 * Mit der Gerätesprache schriebe Java auf Arabisch oder Persisch eigene Ziffern („٠٧:٠٥“).
 */
fun clockText(hour: Int, minute: Int): String = String.format(java.util.Locale.ROOT, "%02d:%02d", hour, minute)

/** Zeitpunkt in der Woche, auf die Minute: [day] 1 = Montag … 7 = Sonntag, [time] "HH:MM". */
data class WeekTime(val day: Int, val time: String) {
    internal val minuteOfDay: Int? get() = SleepSchedule.minutes(time)
    internal val isValid: Boolean get() = day in 1..7 && minuteOfDay != null
    internal val minuteOfWeek: Int get() = (day - 1) * 1440 + (minuteOfDay ?: 0)
}

/** Wochenfenster; darf über Mitternacht und über das Wochenende laufen. Der Beginn gehört dazu, das Ende nicht. */
data class SleepWindow(val from: WeekTime, val to: WeekTime)

/**
 * Schlafzeit eines Clusters, wie sie der Relay speichert (`docs/relay.md`). Die Rechnung ist dieselbe wie im
 * Relay (`internal/pushproto/sleep.go`) und in iOS; die gemeinsamen Vektoren in `testdata/push/vectors.json`
 * legen sie fest. [tz] ist ein IANA-Name, z. B. "Europe/Berlin".
 */
data class SleepSchedule(val tz: String, val windows: List<SleepWindow>) {
    /** Die Zeitzone; "Local", leere und ungewöhnliche Namen sind keine (nur, was auch der Relay kennt). */
    internal val zone: ZoneId?
        get() {
            val ok = tz.all { it in 'a'..'z' || it in 'A'..'Z' || it in '0'..'9' || it in "/_-+" }
            if (!ok || tz.isEmpty() || tz == "Local" || tz.length > 64) return null
            if (tz != "UTC" && tz !in ZoneId.getAvailableZoneIds()) return null
            return runCatching { ZoneId.of(tz) }.getOrNull()
        }

    val isValid: Boolean
        get() = zone != null && windows.size in 1..MAX_WINDOWS &&
            windows.all { it.from.isValid && it.to.isValid && it.from.minuteOfWeek != it.to.minuteOfWeek }

    /** Body für `PUT …/sleep/…` in fester Reihenfolge (die Unterschrift gilt über die Bytes). */
    fun wireJson(): String {
        fun t(w: WeekTime) = """{"day":${w.day},"time":${JsonPrimitive(w.time)}}"""
        val ws = windows.joinToString(",") { """{"from":${t(it.from)},"to":${t(it.to)}}""" }
        return """{"tz":${JsonPrimitive(tz)},"windows":[$ws]}"""
    }

    /**
     * Schlafenszeiten rund um [t] (zwei Wochen zurück, eine vor), aufsteigend; überlappende und anstoßende
     * Fenster sind zusammengefasst.
     */
    internal fun spans(t: Instant): List<Pair<Instant, Instant>> {
        val zone = zone ?: return emptyList()
        val monday = LocalDateTime.ofInstant(t, zone).toLocalDate()
            .with(TemporalAdjusters.previousOrSame(DayOfWeek.MONDAY)).atStartOfDay()
        fun at(week: Int, w: WeekTime, extraDays: Int): Instant =
            wallTime(monday.plusMinutes(((7 * week + w.day - 1 + extraDays) * 1440 + (w.minuteOfDay ?: 0)).toLong()), zone)
        val all = mutableListOf<Pair<Instant, Instant>>()
        for (w in windows) {
            if (!w.from.isValid || !w.to.isValid || w.from.minuteOfWeek == w.to.minuteOfWeek) continue
            val wrap = if (w.to.minuteOfWeek < w.from.minuteOfWeek) 7 else 0
            for (week in -2..1) {
                val from = at(week, w.from, 0)
                val to = at(week, w.to, wrap)
                if (to > from) all += from to to // sonst von der Sommerzeit verschluckt
            }
        }
        all.sortBy { it.first }
        val merged = mutableListOf<Pair<Instant, Instant>>()
        for (s in all) {
            val last = merged.lastOrNull()
            if (last != null && s.first <= last.second) {
                if (s.second > last.second) merged[merged.size - 1] = last.first to s.second
            } else {
                merged += s
            }
        }
        return merged
    }

    /** Liegt [t] in der Schlafzeit, das Ende der zusammenhängenden Schlafenszeit (die Weckzeit); sonst null. */
    fun asleep(t: Instant): Instant? = spans(t).firstOrNull { it.first <= t && t < it.second }?.second

    /** Die jüngste Weckzeit, die nicht nach [t] liegt. */
    fun prevWake(t: Instant): Instant? = spans(t).lastOrNull { it.second <= t }?.second

    companion object {
        const val MAX_WINDOWS = 14

        internal fun minutes(s: String): Int? {
            if (s.length != 5 || s[2] != ':' || listOf(0, 1, 3, 4).any { s[it] !in '0'..'9' }) return null
            val h = (s[0] - '0') * 10 + (s[1] - '0')
            val m = (s[3] - '0') * 10 + (s[4] - '0')
            return if (h <= 23 && m <= 59) h * 60 + m else null
        }

        /**
         * Zeitpunkt mit dieser Ortszeit. Zwei Sonderfälle der Zeitumstellung, wie im Relay: Gibt es die Uhrzeit
         * nicht, rückt sie um die Länge der Lücke vor; gibt es sie zweimal, gilt das erste Vorkommen.
         */
        internal fun wallTime(local: LocalDateTime, zone: ZoneId): Instant {
            val rules = zone.rules
            val offsets = rules.getValidOffsets(local)
            val offset = offsets.firstOrNull() ?: rules.getTransition(local).offsetBefore
            return local.toInstant(offset)
        }

        /** Mo–Do 20:00 bis 07:00 und Fr 20:00 bis Mo 07:00. */
        fun eveningsAndWeekends(tz: String) = custom("20:00", "07:00", allWeekend = true, tz = tz)

        /** Fr 20:00 bis Mo 07:00. */
        fun weekendsOnly(tz: String) = SleepSchedule(tz, listOf(SleepWindow(WeekTime(5, "20:00"), WeekTime(1, "07:00"))))

        /**
         * Jede Nacht von [sleepAt] bis [wakeAt]; mit [allWeekend] von der Nacht nach Freitag durchgehend bis
         * Montag. Liegt [sleepAt] nach Mitternacht (vor [wakeAt]), beginnt die Nacht nach einem Tag am Folgetag.
         */
        fun custom(sleepAt: String, wakeAt: String, allWeekend: Boolean, tz: String): SleepSchedule {
            val sameDay = (minutes(sleepAt) ?: 0) < (minutes(wakeAt) ?: 0)
            fun next(d: Int) = d % 7 + 1
            fun night(d: Int) = SleepWindow(WeekTime(if (sameDay) next(d) else d, sleepAt), WeekTime(next(d), wakeAt))
            val windows = (1..(if (allWeekend) 4 else 7)).map(::night).toMutableList()
            if (allWeekend) windows += SleepWindow(night(5).from, WeekTime(1, wakeAt))
            return SleepSchedule(tz, windows)
        }

        /** Liest die JSON-Form des Relays; null, wenn sie nicht passt (Gültigkeit prüft [isValid]). */
        fun parse(json: String): SleepSchedule? =
            runCatching { fromJson(Json.parseToJsonElement(json)) }.getOrNull()

        internal fun fromJson(e: JsonElement): SleepSchedule? {
            val o = e as? JsonObject ?: return null
            val tz = (o["tz"] as? JsonPrimitive)?.takeIf { it.isString }?.content ?: return null
            val ws = o["windows"] as? JsonArray ?: return null
            fun wt(x: JsonElement?): WeekTime? {
                val w = x as? JsonObject ?: return null
                val day = (w["day"] as? JsonPrimitive)?.intOrNull ?: return null
                val time = (w["time"] as? JsonPrimitive)?.takeIf { it.isString }?.content ?: return null
                return WeekTime(day, time)
            }
            return SleepSchedule(tz, ws.map {
                val w = it as? JsonObject ?: return null
                SleepWindow(wt(w["from"]) ?: return null, wt(w["to"]) ?: return null)
            })
        }
    }
}

/** Die Vorlage, der eine Schlafzeit entspricht (für die Auswahl in der App). */
sealed interface SleepTemplate {
    data object Never : SleepTemplate
    data object EveningsAndWeekends : SleepTemplate
    data object WeekendsOnly : SleepTemplate
    data class Custom(val sleepAt: String, val wakeAt: String, val allWeekend: Boolean) : SleepTemplate

    /** Auf einem anderen Gerät gesetzt und hier nicht abbildbar. */
    data object Foreign : SleepTemplate

    /** Die Schlafzeit dieser Vorlage; null für „Nie“ und für eine fremde. */
    fun schedule(tz: String): SleepSchedule? = when (this) {
        Never, Foreign -> null
        EveningsAndWeekends -> SleepSchedule.eveningsAndWeekends(tz)
        WeekendsOnly -> SleepSchedule.weekendsOnly(tz)
        is Custom -> SleepSchedule.custom(sleepAt, wakeAt, allWeekend, tz)
    }

    companion object {
        fun of(s: SleepSchedule?): SleepTemplate {
            if (s == null) return Never
            if (s.windows == SleepSchedule.weekendsOnly(s.tz).windows) return WeekendsOnly
            if (s.windows == SleepSchedule.eveningsAndWeekends(s.tz).windows) return EveningsAndWeekends
            val first = s.windows.firstOrNull() ?: return Foreign
            for (flag in listOf(false, true)) {
                if (SleepSchedule.custom(first.from.time, first.to.time, flag, s.tz).windows == s.windows) {
                    return Custom(first.from.time, first.to.time, flag)
                }
            }
            return Foreign
        }
    }
}

/**
 * Zeitpunkt aus fremden oder gespeicherten Daten, nur in den Jahren 2000 bis 9999: Am Rand dessen, was [Instant] fasst,
 * wirft schon „eine Stunde später“. Wirft bei allem anderen.
 */
internal fun plausibleInstant(text: String): Instant = Instant.parse(text).also { require(it >= MIN_TIME && it < MAX_TIME) { "implausible time" } }

private val MIN_TIME: Instant = Instant.parse("2000-01-01T00:00:00Z")
private val MAX_TIME: Instant = Instant.parse("+10000-01-01T00:00:00Z")

/**
 * Antwort von `GET /v1/clusters/{cluster_id}/state/{device_id}`; die App hält die letzte je Cluster vor.
 *
 * @property status Ampelfarbe laut Relay; `null` ohne aktuelle Meldung, nach der Abmeldung und bei einem älteren Relay.
 * @property updating Ein Plattform-Update läuft; ohne das Feld (älterer Relay oder Agent) falsch.
 */
data class ClusterRelayState(
    val sleep: SleepSchedule?,
    val lastReport: Instant,
    val signedOff: Instant?,
    val status: Light? = null,
    val updating: Boolean = false,
) {
    /** Form zum Vorhalten; [parse] liest sie wieder. */
    fun toJson(): String = buildString {
        append("{")
        sleep?.let { append("\"sleep\":").append(it.wireJson()).append(",") }
        append("\"last_report\":\"").append(lastReport).append("\"")
        signedOff?.let { append(",\"signed_off\":\"").append(it).append("\"") }
        status?.takeIf { it != Light.GREY }?.let { append(",\"status\":\"").append(it.name.lowercase(Locale.ROOT)).append("\"") }
        if (updating) append(",\"updating\":true")
        append("}")
    }

    /**
     * Zeiten des Relays in die Uhr des Telefons umgerechnet: [server] ist die Uhr des Relays zum Zeitpunkt [phone]. Der Relay
     * nimmt bis zu 5 min Abweichung hin; ohne Umrechnung sähe eine frische Meldung alt oder künftig aus. Bis 2 s bleibt es
     * beim Alten (der Zeitstempel ist auf Sekunden gerundet).
     */
    fun inPhoneTime(server: Instant?, phone: Instant): ClusterRelayState {
        server ?: return this
        val ahead = Duration.between(server, phone)
        if (ahead.abs() <= Duration.ofSeconds(2)) return this
        return copy(lastReport = lastReport.plus(ahead), signedOff = signedOff?.plus(ahead))
    }

    companion object {
        /**
         * Liest die Antwort des Relays. Unbekannte Felder werden übergangen, eine ungültige Schlafzeit zählt
         * als keine, eine unmögliche Abmeldezeit ebenso; ohne lesbare letzte Meldung null.
         */
        fun parse(json: String): ClusterRelayState? {
            val o = runCatching { Json.parseToJsonElement(json) }.getOrNull() as? JsonObject ?: return null
            fun instant(k: String) = (o[k] as? JsonPrimitive)?.takeIf { it.isString }
                ?.let { runCatching { plausibleInstant(it.content) }.getOrNull() }
            val last = instant("last_report") ?: return null
            val sleep = o["sleep"]?.let { runCatching { SleepSchedule.fromJson(it) }.getOrNull() }?.takeIf { it.isValid }
            val status = when ((o["status"] as? JsonPrimitive)?.takeIf { it.isString }?.content) {
                "green" -> Light.GREEN
                "yellow" -> Light.YELLOW
                "red" -> Light.RED
                else -> null
            }
            // Nur ein echtes `true`, nicht "true" oder 1 (wie iOS).
            val updating = (o["updating"] as? JsonPrimitive)?.let { !it.isString && it.content == "true" } ?: false
            return ClusterRelayState(sleep, last, instant("signed_off"), status, updating)
        }
    }
}

/** Was die App über einen Cluster ohne Verbindung sagen kann, statt nur „Keine Verbindung“. */
sealed interface SilenceInfo {
    data class Sleeping(val until: Instant) : SilenceInfo
    data class SignedOff(val since: Instant) : SilenceInfo
    data class Unreachable(val since: Instant) : SilenceInfo

    /** Schlafzeit vorbei, keine Meldung seit der Weckzeit. */
    data class Overslept(val since: Instant) : SilenceInfo

    companion object {
        /** Schwelle wie beim Relay: so lange ohne Meldung gilt als nicht erreichbar. */
        val THRESHOLD: Duration = Duration.ofMinutes(20)

        fun of(state: ClusterRelayState?, now: Instant): SilenceInfo? {
            state ?: return null
            val off = state.signedOff?.takeIf { it >= state.lastReport }
            val lastSeen = off ?: state.lastReport
            val silent = Duration.between(state.lastReport, now) >= THRESHOLD
            // „Schläft“ nur, wenn er sich abgemeldet hat oder schon still ist: Wer in der Schlafzeit gerade noch
            // gemeldet hat, ist wach, und nur das Telefon erreicht ihn nicht.
            if (off != null || silent) state.sleep?.asleep(now)?.let { return Sleeping(it) }
            val wake = state.sleep?.prevWake(now)
            return when {
                wake != null && wake > lastSeen && Duration.between(wake, now) >= THRESHOLD -> Overslept(wake)
                off != null -> SignedOff(off)
                silent -> Unreachable(state.lastReport)
                else -> null
            }
        }
    }
}
