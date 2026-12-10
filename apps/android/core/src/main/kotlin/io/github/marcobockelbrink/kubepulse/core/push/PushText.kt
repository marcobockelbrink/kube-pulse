package io.github.marcobockelbrink.kubepulse.core.push

import java.util.Locale

/** Texte der Benachrichtigung (de, sonst en); Name nur aus dem lokalen Speicher. */
object PushText {
    private const val MAX_NAME = 80
    private const val MAX_DETAIL_NAME = 64
    private val SPACES = Regex("\\s+")

    /**
     * Fremde Zeichenketten für die Anzeige: Steuer-, Zeilen-/Absatztrenner- und Bidi-Formatzeichen
     * werden zu Leerzeichen, Leerraum zusammengezogen, auf [max] Codepoints gekürzt (nie mitten in einem
     * Surrogatpaar).
     */
    internal fun sanitise(s: String, max: Int): String {
        val sb = StringBuilder(s.length)
        var i = 0
        while (i < s.length) {
            val cp = s.codePointAt(i)
            i += Character.charCount(cp)
            val bad = when (Character.getType(cp).toByte()) {
                Character.CONTROL, Character.LINE_SEPARATOR, Character.PARAGRAPH_SEPARATOR -> true
                else -> cp == 0x200E || cp == 0x200F || cp in 0x202A..0x202E || cp in 0x2066..0x2069
            }
            sb.appendCodePoint(if (bad) ' '.code else cp)
        }
        val t = SPACES.replace(sb, " ").trim()
        return if (t.codePointCount(0, t.length) <= max) t else t.substring(0, t.offsetByCodePoints(0, max)).trim()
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
            PushStatus.UNKNOWN -> return fallback
        }
        return title to (details?.let { body(it, de) } ?: "")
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
        val head = parts.joinToString(", ")
        val names = d.names.map { sanitise(it, MAX_DETAIL_NAME) }.filter { it.isNotEmpty() }.joinToString(", ")
        return when {
            head.isEmpty() -> names
            names.isEmpty() -> head
            else -> "$head: $names"
        }
    }
}
