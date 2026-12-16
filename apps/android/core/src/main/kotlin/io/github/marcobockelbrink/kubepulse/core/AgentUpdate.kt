package io.github.marcobockelbrink.kubepulse.core

import java.net.URI

/**
 * Update-Hinweis (Idee 2): Haupt- und Nebennummer des Agenten kleiner als die der App → Badge in der
 * Übersicht. Patch-Nummer zählt nicht; leere/unlesbare Agent-Version → kein Hinweis.
 */
object AgentUpdate {
    /** Upgrade-Anleitung auf der Webseite. */
    val LINK: URI = URI("https://kube-pulse.app/update")

    @JvmStatic
    fun needsUpdate(agent: String?, app: String): Boolean {
        val a = parse(agent ?: return false) ?: return false
        val b = parse(app) ?: return false
        return a.first < b.first || (a.first == b.first && a.second < b.second)
    }

    /** "1.2.3", "1.2", "1.2.3-dev", "1.2+build" → (1, 2); sonst null. */
    private fun parse(v: String): Pair<Int, Int>? {
        val core = v.substringBefore('+').substringBefore('-')
        val parts = core.split('.').mapNotNull { it.toIntOrNull() }
        return if (parts.size >= 2) parts[0] to parts[1] else null
    }
}
