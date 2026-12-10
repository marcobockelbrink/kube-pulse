package io.github.marcobockelbrink.kubepulse.core.push

import java.util.Locale

/** Texte der Benachrichtigung (de, sonst en); Name nur aus dem lokalen Speicher. */
object PushText {
    private const val MAX_NAME = 80

    /** Liefert (Titel, Text). Ohne Namen: allgemeiner Rückfall. Details nur, wenn entschlüsselt übergeben. */
    fun render(notice: PushNotice, name: String?, details: PushDetails?, locale: Locale): Pair<String, String> {
        val de = locale.language == "de"
        val n = name?.trim()?.take(MAX_NAME)?.takeIf { it.isNotEmpty() }
            ?: return (if (de) "Ein Cluster hat seinen Status geändert" else "A cluster changed its status") to ""
        val title = when (notice.status) {
            PushStatus.RED -> if (de) "$n ist rot" else "$n is red"
            PushStatus.YELLOW -> if (de) "$n ist gelb" else "$n is yellow"
            PushStatus.GREEN -> if (de) "$n ist wieder grün" else "$n is green again"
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
        val names = d.names.joinToString(", ")
        return when {
            head.isEmpty() -> names
            names.isEmpty() -> head
            else -> "$head: $names"
        }
    }
}
