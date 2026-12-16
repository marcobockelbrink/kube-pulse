package io.github.marcobockelbrink.kubepulse.core

/**
 * Update-Hinweis (Idee 2): Haupt- und Nebennummer des Agenten kleiner als die der App → Badge in der
 * Übersicht. Patch-Nummer zählt nicht; leere/unlesbare Agent-Version → kein Hinweis.
 */
object AgentUpdate {
    /** Hinweis zeigen? In der Demo nie (ihre Cluster laufen mit einem erfundenen, alten Agenten). */
    @JvmStatic
    fun showHint(agent: String?, app: String, isDemo: Boolean): Boolean = !isDemo && needsUpdate(agent, app)

    @JvmStatic
    fun needsUpdate(agent: String?, app: String): Boolean {
        val a = parse(agent ?: return false) ?: return false
        val b = parse(app) ?: return false
        return a.first < b.first || (a.first == b.first && a.second < b.second)
    }

    /** "1.2.3", "1.2", "1.2.3-dev", "1.2+build" → (1, 2); sonst null. */
    private fun parse(v: String): Pair<Int, Int>? {
        val core = v.substringBefore('+').substringBefore('-')
        // Ein unlesbarer Teil („v1“, „x“) heißt „unbekannt“, nicht „ältere Version“.
        val parts = core.split('.').map { it.toIntOrNull() ?: return null }
        return if (parts.size >= 2) parts[0] to parts[1] else null
    }
}
