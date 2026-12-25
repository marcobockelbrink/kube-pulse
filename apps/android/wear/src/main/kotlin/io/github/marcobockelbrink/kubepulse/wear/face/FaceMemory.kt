package io.github.marcobockelbrink.kubepulse.wear.face

import io.github.marcobockelbrink.kubepulse.core.watch.FaceContent
import io.github.marcobockelbrink.kubepulse.core.watch.faceReloadNeeded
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
    var schedule: List<Pair<Instant, FaceContent>>?
        get() {
            if (!known) {
                value = load()?.let(::parse)
                known = true
            }
            return value
        }
        private set(new) {
            // Denselben Stand nicht noch einmal schreiben.
            if (known && new == value) return
            value = new
            known = true
            save(new.orEmpty().joinToString(";") { (at, c) -> "$at ${c.light?.name ?: NOTHING} ${c.problems}" })
        }

    /** Für die App: ob das Zifferblatt [next] braucht ([faceReloadNeeded]). Wenn ja, gilt es gleich als gezeigt. */
    @Synchronized
    fun renew(next: List<Pair<Instant, FaceContent>>, now: Instant): Boolean {
        val shown = shownAt(now)
        val needed = faceReloadNeeded(
            changed = shown?.first != next.first().second, shown = shown?.second, until = next.getOrNull(1)?.first, now = now,
        )
        if (needed) schedule = next
        return needed
    }

    /** Für den Dienst: Ein Platz hat [next] geladen. `true`, wenn bisher etwas anderes bekannt war, andere Plätze also alt sind. */
    @Synchronized
    fun loaded(next: List<Pair<Instant, FaceContent>>, now: Instant): Boolean {
        val shown = shownAt(now)
        schedule = next
        return shown != null && shown.first != next.first().second
    }

    /**
     * Was das Zifferblatt jetzt zeigt und bis wann (`null`: bleibt so). Vor dem ersten Abschnitt (Uhr zurückgestellt) ist das
     * der Standardwert, also der letzte Zustand. Verglichen wird wie im System in ganzen Sekunden.
     */
    private fun shownAt(now: Instant): Pair<FaceContent, Instant?>? {
        val all = schedule ?: return null
        val section = all.indexOfLast { it.first.epochSecond <= now.epochSecond }
        return (if (section < 0) all.last() else all[section]).second to all.getOrNull(section + 1)?.first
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
