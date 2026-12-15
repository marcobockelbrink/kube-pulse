package io.github.marcobockelbrink.kubepulse.core.push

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

    /** Liefert (Titel, Text). Ohne Namen: allgemeiner Rückfall. Details nur, wenn entschlüsselt übergeben. */
    fun render(notice: PushNotice, name: String?, details: PushDetails?, locale: Locale): Pair<String, String> {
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
            PushStatus.UNKNOWN -> return fallback
        }
        // Details gibt es nur zu Rot, Gelb und Grün.
        return title to (details?.takeUnless { notice.status.isSilence }?.let { body(it, de) } ?: "")
    }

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
        val head = parts.joinToString(", ")
        val names = d.names.map { sanitise(it, MAX_DETAIL_NAME) }.filter { it.isNotEmpty() }.joinToString(", ")
        return when {
            head.isEmpty() -> names
            names.isEmpty() -> head
            else -> "$head: $names"
        }
    }
}
