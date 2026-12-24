package io.github.marcobockelbrink.kubepulse.core.push

import io.github.marcobockelbrink.kubepulse.core.CertLevel
import io.github.marcobockelbrink.kubepulse.core.CveLevel
import java.time.Instant
import java.time.ZoneOffset
import java.time.format.DateTimeFormatter
import java.time.temporal.ChronoUnit
import java.util.Locale

/** Texte der Benachrichtigung (de, sonst en); Name nur aus dem lokalen Speicher. */
object PushText {
    private const val MAX_NAME = 80
    private const val MAX_DETAIL_NAME = 64

    /**
     * Fremde Zeichenketten für die Anzeige. Zu einem Leerzeichen wird, was man nicht sieht oder was die
     * Anzeige verdrehen kann: Steuerzeichen, Zeilen- und Absatztrenner, alle Formatzeichen (Bidi, Zeichen
     * ohne Breite, weicher Trennstrich, Tag-Zeichen), halbe Surrogatpaare, private und nicht vergebene
     * Codepoints. Leerraum jeder Art (auch geschützte und breite Leerzeichen) wird zu einem Leerzeichen
     * zusammengezogen, am Rand entfernt. Danach höchstens [max] Codepoints, nie mitten in einem
     * Surrogatpaar. Das Ergebnis kann leer sein. Auch für alles, was der Agent im Puls sendet (Namen,
     * Gründe, Images, Version).
     */
    fun sanitise(s: String, max: Int): String {
        val sb = StringBuilder(minOf(s.length, max.coerceAtLeast(0)))
        var count = 0
        var pendingSpace = false
        var i = 0
        while (i < s.length && count < max) {
            val cp = s.codePointAt(i)
            i += Character.charCount(cp)
            if (isBlank(cp)) {
                // Leerraum am Anfang fällt weg; sonst erst schreiben, wenn noch ein Zeichen folgt.
                pendingSpace = count > 0
                continue
            }
            if (pendingSpace) {
                // Kein Platz mehr für Leerzeichen und Zeichen: lieber kürzer als mit Leerzeichen am Ende.
                if (count + 1 >= max) break
                sb.append(' ')
                count++
                pendingSpace = false
            }
            sb.appendCodePoint(cp)
            count++
        }
        return sb.toString()
    }

    /** Leerraum oder ein Zeichen, das nicht angezeigt werden soll. */
    private fun isBlank(cp: Int): Boolean = when (Character.getType(cp).toByte()) {
        Character.CONTROL, Character.LINE_SEPARATOR, Character.PARAGRAPH_SEPARATOR,
        Character.FORMAT, Character.SURROGATE, Character.PRIVATE_USE, Character.UNASSIGNED,
        -> true
        else -> Character.isWhitespace(cp) || Character.isSpaceChar(cp)
    }

    /**
     * Liefert (Titel, Text). Ohne Namen: allgemeiner Rückfall. Details nur, wenn entschlüsselt übergeben.
     * Hinweise: [renderNotice] ohne Kurztext.
     */
    fun render(notice: PushNotice, name: String?, details: PushDetails?, locale: Locale): Pair<String, String> {
        if (notice.status.isNotice) return renderNotice(notice, name, null, locale)
        val de = locale.language == "de"
        val fallback = (if (de) "Ein Cluster hat seinen Status geändert" else "A cluster changed its status") to ""
        if (notice.status == PushStatus.UNKNOWN) return fallback
        val n = name?.let { sanitise(it, MAX_NAME) }?.takeIf { it.isNotEmpty() } ?: return fallback
        val title = when (notice.status) {
            PushStatus.RED -> if (de) "$n ist rot" else "$n is red"
            PushStatus.YELLOW -> if (de) "$n ist gelb" else "$n is yellow"
            PushStatus.GREEN -> if (de) "$n ist wieder grün" else "$n is green again"
            PushStatus.UNREACHABLE -> if (de) "$n ist nicht erreichbar" else "$n is unreachable"
            PushStatus.NOT_AWAKE -> if (de) "$n ist nicht aufgewacht" else "$n did not wake up"
            PushStatus.REACHABLE -> if (de) "$n ist wieder erreichbar" else "$n is reachable again"
            PushStatus.NOTICE_NEW, PushStatus.NOTICE_RESOLVED, PushStatus.UNKNOWN -> return fallback // Hinweise: oben
        }
        // Details gibt es nur zu Rot, Gelb und Grün.
        return title to (details?.takeUnless { notice.status.isSilence }?.let { body(it, de) } ?: "")
    }

    /** Allgemeiner Text eines Hinweises (Cluster unbekannt, fremde Art, kein Name). */
    fun genericNotice(locale: Locale): String =
        if (locale.language == "de") "Neuer Hinweis zu einem Cluster" else "New notice about a cluster"

    /**
     * Hinweis zu Sicherheitslücken (wie iOS `PushText.render(_:name:notice:)`): Titel „Cluster {name}“, Text mit
     * Kurztext ([details], genau ein Fund, entschlüsselt) oder Anzahl und höchster Stufe. Ohne Namen oder bei
     * fremdem Status bzw. fremder Art: allgemeiner Text.
     */
    fun renderNotice(notice: PushNotice, name: String?, details: CveDetails?, locale: Locale): Pair<String, String> {
        if (notice.status.isNotice && notice.kind == "cert") return renderCert(notice, name, null, locale)
        if (notice.status.isNotice && notice.kind == "node") return renderNode(notice, name, null, locale)
        if (notice.status.isNotice && notice.kind == "support") return renderSupport(notice, name, null, locale)
        val de = locale.language == "de"
        val fallback = genericNotice(locale) to ""
        if (!notice.status.isNotice || notice.kind != "cve") return fallback
        val n = name?.let { sanitise(it, MAX_NAME) }?.takeIf { it.isNotEmpty() } ?: return fallback
        val title = "Cluster $n"
        val count = maxOf(1, notice.count)
        if (notice.status == PushStatus.NOTICE_RESOLVED) {
            if (details != null) return title to (if (de) "${details.id} behoben" else "${details.id} fixed")
            val what = if (de) (if (count == 1) "Sicherheitslücke" else "Sicherheitslücken") else (if (count == 1) "vulnerability" else "vulnerabilities")
            return title to (if (de) "$count $what behoben" else "$count $what fixed")
        }
        if (details != null) {
            val body = StringBuilder(details.id)
            (details.level ?: CveLevel.parse(notice.level))?.let { body.append(" (").append(levelName(it, de)).append(')') }
            if (details.component.isNotEmpty()) {
                body.append(" in ").append(details.component)
                if (details.current.isNotEmpty()) body.append(' ').append(list(details.current))
            }
            body.append(
                when {
                    details.fixed.isNotEmpty() -> if (de) ", behoben in ${list(details.fixed)}" else ", fixed in ${list(details.fixed)}"
                    de -> ", noch kein Fix"
                    else -> ", no fix yet"
                },
            )
            return title to body.toString()
        }
        var body = if (de) {
            "$count ${if (count == 1) "neue Sicherheitslücke" else "neue Sicherheitslücken"}"
        } else {
            "$count ${if (count == 1) "new vulnerability" else "new vulnerabilities"}"
        }
        CveLevel.parse(notice.level)?.let { body += if (de) ", höchste: ${levelName(it, true)}" else ", highest: ${levelName(it, false)}" }
        return title to body
    }

    /**
     * Hinweis zu ablaufenden Zertifikaten (wie iOS `PushText.render(_:name:cert:)`): Titel „Cluster {name}“. Ein
     * Zertifikat mit Kurztext: Stufe, Art und Fundort („Zertifikat läuft in 6 Tagen ab: kubelet node-3“); mehrere:
     * Sammeltext; ohne Kurztext der allgemeine Satz. Die Tage rechnet die App aus dem Ablaufdatum (abgerundet),
     * innerhalb der Grenzen der Stufe (d30: 8 bis 30, d7: 2 bis 7). Ohne Namen oder bei fremdem Status bzw. fremder
     * Art: allgemeiner Text.
     */
    fun renderCert(notice: PushNotice, name: String?, details: CertDetails?, locale: Locale, now: Instant = Instant.now()): Pair<String, String> {
        val de = locale.language == "de"
        val fallback = genericNotice(locale) to ""
        if (!notice.status.isNotice || notice.kind != "cert") return fallback
        val n = name?.let { sanitise(it, MAX_NAME) }?.takeIf { it.isNotEmpty() } ?: return fallback
        val title = "Cluster $n"
        val count = maxOf(1, notice.count)
        val what = details?.let { listOf(it.kind, it.name).filter { s -> s.isNotEmpty() }.joinToString(" ") }
        if (notice.status == PushStatus.NOTICE_RESOLVED) {
            if (count > 1) return title to (if (de) "$count Zertifikate erneuert" else "$count certificates renewed")
            val head = if (de) "Zertifikat erneuert" else "Certificate renewed"
            return title to (what?.let { "$head: $it" } ?: head)
        }
        if (count > 1) return title to (if (de) "$count Zertifikate laufen bald ab" else "$count certificates expire soon")
        val level = CertLevel.parse(notice.level)
        if (details == null || what == null || level == null) {
            return title to (if (de) "Ein Zertifikat läuft bald ab" else "A certificate expires soon")
        }
        if (level == CertLevel.EXPIRED) return title to (if (de) "Zertifikat abgelaufen: $what" else "Certificate expired: $what")
        val days = certDays(level, details.notAfter, now)
        val unit = if (de) (if (days == 1) "Tag" else "Tagen") else (if (days == 1) "day" else "days")
        return title to (if (de) "Zertifikat läuft in $days $unit ab: $what" else "Certificate expires in $days $unit: $what")
    }

    /**
     * Hinweis zu verschwundenen Nodes (wie iOS `PushText.render(_:name:node:)`): Titel „Cluster {name}“. Ein Node mit
     * Kurztext nennt ihn („Node node-3 ist verschwunden (nicht vom Autoscaler entfernt)“); mehrere: Sammeltext; ohne
     * Kurztext der allgemeine Satz. Die Art wird nie „behoben“: Ohne Namen oder bei fremdem Status (auch
     * `notice_resolved`) bzw. fremder Art gibt es den allgemeinen Text.
     */
    fun renderNode(notice: PushNotice, name: String?, details: NodeDetails?, locale: Locale): Pair<String, String> {
        val de = locale.language == "de"
        val fallback = genericNotice(locale) to ""
        if (notice.status != PushStatus.NOTICE_NEW || notice.kind != "node") return fallback
        val n = name?.let { sanitise(it, MAX_NAME) }?.takeIf { it.isNotEmpty() } ?: return fallback
        val title = "Cluster $n"
        val count = maxOf(1, notice.count)
        if (count > 1) return title to (if (de) "$count Nodes verschwunden" else "$count nodes disappeared")
        if (details == null) return title to (if (de) "Ein Node ist verschwunden" else "A node disappeared")
        val node = sanitise(details.name, MAX_DETAIL_NAME)
        return title to (
            if (de) "Node $node ist verschwunden (nicht vom Autoscaler entfernt)"
            else "Node $node disappeared (not removed by an autoscaler)"
            )
    }

    /**
     * Hinweis zum Support-Ende (wie iOS `PushText.render(_:name:support:)`): Titel „Cluster {name}“, „Kubernetes 1.35:
     * Support endet in 60 Tagen (28.02.2027)“. Die Tage rechnet die App in UTC-Tagen, damit der Text auch bei verspäteter
     * Zustellung stimmt. Ohne Kurztext ein Satz ohne Version und Zeitpunkt. Die Art wird nie „behoben“.
     */
    fun renderSupport(notice: PushNotice, name: String?, details: SupportDetails?, locale: Locale, now: Instant = Instant.now()): Pair<String, String> {
        val de = locale.language == "de"
        val fallback = genericNotice(locale) to ""
        if (notice.status != PushStatus.NOTICE_NEW || notice.kind != "support") return fallback
        val n = name?.let { sanitise(it, MAX_NAME) }?.takeIf { it.isNotEmpty() } ?: return fallback
        val title = "Cluster $n"
        if (details == null || notice.count > 1) {
            return title to (if (de) "Support-Ende der Kubernetes-Version: Näheres in der App" else "End of support for the Kubernetes version: see the app")
        }
        val day = (if (de) DAY_DE else DAY_EN).format(details.ends)
        val left = ChronoUnit.DAYS.between(now.atZone(ZoneOffset.UTC).toLocalDate(), details.ends)
        val text = when {
            left < 0 -> if (de) "Support endete am $day" else "support ended on $day"
            left == 0L -> if (de) "Support endet heute ($day)" else "support ends today ($day)"
            left == 1L -> if (de) "Support endet morgen ($day)" else "support ends tomorrow ($day)"
            else -> if (de) "Support endet in $left Tagen ($day)" else "support ends in $left days ($day)"
        }
        return title to "Kubernetes ${details.version}: $text"
    }

    private val DAY_DE = DateTimeFormatter.ofPattern("dd.MM.yyyy", Locale.GERMAN)
    private val DAY_EN = DateTimeFormatter.ofPattern("MMM d, yyyy", Locale.ENGLISH)

    /** Ganze Tage bis zum Ablauf (abgerundet, wie in der App), gehalten in den Grenzen der Stufe; ohne Datum die obere Grenze. */
    internal fun certDays(level: CertLevel, notAfter: Instant?, now: Instant): Int {
        val range = when (level) {
            CertLevel.D30 -> 8..30
            CertLevel.D7 -> 2..7
            CertLevel.D1, CertLevel.EXPIRED -> 1..1
        }
        if (notAfter == null) return range.last
        val days = Math.floorDiv(java.time.Duration.between(now, notAfter).seconds, 86_400L)
        return days.coerceIn(range.first.toLong(), range.last.toLong()).toInt()
    }

    /** „niedrig“, „mittel“, „hoch“, „kritisch“ (en: low … critical); dieselben Wörter wie `cve_level_*` in der App. */
    fun levelName(l: CveLevel, de: Boolean): String = when (l) {
        CveLevel.LOW -> if (de) "niedrig" else "low"
        CveLevel.MEDIUM -> if (de) "mittel" else "medium"
        CveLevel.HIGH -> if (de) "hoch" else "high"
        CveLevel.CRITICAL -> if (de) "kritisch" else "critical"
    }

    /** "1.31.2×3,1.31.4" → "1.31.2×3, 1.31.4". */
    private fun list(s: String): String = s.split(',').map { it.trim() }.filter { it.isNotEmpty() }.joinToString(", ")

    private fun body(d: PushDetails, de: Boolean): String {
        val parts = mutableListOf<String>()
        if (d.nodesNotReady > 0) {
            parts += if (de) "${d.nodesNotReady} ${if (d.nodesNotReady == 1) "Node" else "Nodes"} nicht bereit"
            else "${d.nodesNotReady} ${if (d.nodesNotReady == 1) "node" else "nodes"} not ready"
        }
        if (d.podsCrashing > 0) {
            parts += if (de) "${d.podsCrashing} ${if (d.podsCrashing == 1) "Pod" else "Pods"} im Crash-Loop"
            else "${d.podsCrashing} ${if (d.podsCrashing == 1) "pod" else "pods"} crash-looping"
        }
        if (d.podsStuck > 0) {
            parts += if (de) "${d.podsStuck} ${if (d.podsStuck == 1) "Pod hängt" else "Pods hängen"}"
            else "${d.podsStuck} ${if (d.podsStuck == 1) "pod" else "pods"} stuck"
        }
        if (d.rolloutsStuck > 0) {
            parts += if (de) "${d.rolloutsStuck} ${if (d.rolloutsStuck == 1) "Rollout hängt" else "Rollouts hängen"}"
            else "${d.rolloutsStuck} ${if (d.rolloutsStuck == 1) "rollout" else "rollouts"} stuck"
        }
        val head = parts.joinToString(", ")
        val names = d.names.map { sanitise(it, MAX_DETAIL_NAME) }.filter { it.isNotEmpty() }.joinToString(", ")
        return when {
            head.isEmpty() -> names
            names.isEmpty() -> head
            else -> "$head: $names"
        }
    }
}
