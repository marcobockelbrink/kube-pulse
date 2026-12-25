package io.github.marcobockelbrink.kubepulse.wear.face

import io.github.marcobockelbrink.kubepulse.core.watch.FaceContent
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import java.time.Instant

/**
 * Was das Zifferblatt zuletzt bekam und ab wann was davon gilt: Farbe, Zahl und Zeit, nie Namen. Überlebt mit [load] und
 * [save] den Neustart der App; geht es verloren, kostet das ein zusätzliches Neuladen. Zugriffe aus jedem Thread.
 */
class FaceMemory(private val load: () -> String? = { null }, private val save: (String) -> Unit = {}) {
    private var known = false
    private var value: List<Pair<Instant, FaceContent>>? = null

    /** `null`: unbekannt; sonst nie leer. */
    @get:Synchronized
    @set:Synchronized
    var schedule: List<Pair<Instant, FaceContent>>?
        get() {
            if (!known) {
                value = load()?.let(::parse)
                known = true
            }
            return value
        }
        set(new) {
            // Denselben Stand nicht noch einmal schreiben.
            if (known && new == value) return
            value = new
            known = true
            save(new.orEmpty().joinToString(";") { (at, c) -> "$at ${c.light?.name ?: NOTHING} ${c.problems}" })
        }

    private fun parse(text: String): List<Pair<Instant, FaceContent>>? = runCatching {
        text.split(";").map { entry ->
            val (at, light, problems) = entry.split(" ")
            Instant.parse(at) to FaceContent(if (light == NOTHING) null else WidgetLight.valueOf(light), problems.toInt())
        }
    }.getOrNull()

    private companion object {
        const val NOTHING = "-"
    }
}
