package io.github.marcobockelbrink.kubepulse.wear.face

import io.github.marcobockelbrink.kubepulse.core.watch.FaceContent
import io.github.marcobockelbrink.kubepulse.core.watch.faceReloadNeeded
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import java.time.Duration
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

    /** Eine Bitte um Neuladen, auf die noch kein Laden folgte. [tries]: Bitten in Folge ohne Antwort, samt dieser. */
    private data class Request(val schedule: List<Pair<Instant, FaceContent>>, val at: Instant, val tries: Int)

    /** Nur im Speicher: Endet der Prozess vor dem Laden, wird danach neu gebeten. */
    private var open: Request? = null

    /**
     * Für die App: ob sie um [next] bitten soll ([faceReloadNeeded]). Gezeigt gilt es erst mit [loaded]. Lädt niemand, bittet sie
     * um dasselbe frühestens nach [RETRY_AFTER] noch einmal. Nach [MAX_TRIES] Bitten in Folge zeigt uns wohl kein Zifferblatt:
     * Dann bittet sie nur noch, wenn sich etwas ändert oder viel länger gilt.
     */
    @Synchronized
    fun request(next: List<Pair<Instant, FaceContent>>, now: Instant): Boolean {
        val waiting = open
        val known = shownAt(waiting?.schedule ?: schedule, now)
        val news = faceReloadNeeded(
            changed = known?.first != next.first().second, shown = known?.second, until = next.getOrNull(1)?.first, now = now,
        )
        val unanswered = waiting != null && Duration.between(waiting.at, now).let { it.isNegative || it >= RETRY_AFTER }
        val again = waiting != null && unanswered && waiting.tries < MAX_TRIES
        // Ein schneller Wechsel ersetzt die Bitte, auf die noch keine Antwort zu erwarten war; er zählt nicht als erfolglos.
        if (news || again) open = Request(next, now, if (waiting == null) 1 else if (unanswered) waiting.tries + 1 else waiting.tries)
        return news || again
    }

    /** Für den Dienst: Ein Platz hat [next] geladen. `true`, wenn andere Plätze noch etwas anderes zeigen und niemand darum bat. */
    @Synchronized
    fun loaded(next: List<Pair<Instant, FaceContent>>, now: Instant): Boolean {
        val before = shownAt(schedule, now)?.first
        val asked = shownAt(open?.schedule, now)?.first
        val content = next.first().second
        schedule = next
        val others = before != null && before != content && asked != content
        open = if (others) Request(next, now, 1) else null
        return others
    }

    /**
     * Was ein Zifferblatt mit diesem Zeitplan jetzt zeigt und bis wann (`null`: bleibt so). Vor dem ersten Abschnitt (Uhr zurückgestellt) ist das
     * der Standardwert, also der letzte Zustand. Verglichen wird wie im System in ganzen Sekunden.
     */
    private fun shownAt(all: List<Pair<Instant, FaceContent>>?, now: Instant): Pair<FaceContent, Instant?>? {
        all ?: return null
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
        const val MAX_TRIES = 3
        val RETRY_AFTER: Duration = Duration.ofSeconds(30)
    }
}
