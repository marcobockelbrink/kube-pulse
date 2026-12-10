package io.github.marcobockelbrink.kubepulse.core

/**
 * Protokollstufe von App und Agent (Spec `2026-12-10-protocol-level-design.md`). Die App sendet [LEVEL]
 * als gRPC-Metadatum `kp-protocol`; der Agent meldet im Puls `protocol_level` und `min_app_level`.
 * Fehlt eine Angabe (0, alter Agent), gilt Stufe 1 = heutiger Stand.
 */
object Protocol {
    /** Stufe dieser App. */
    const val LEVEL = 1

    /** Niedrigste Agenten-Stufe, mit der diese App arbeitet. */
    const val MIN_AGENT_LEVEL = 1

    /** 0 oder weniger (Feld fehlt) zählt als 1. */
    fun effective(level: Int): Int = if (level <= 0) 1 else level
}
