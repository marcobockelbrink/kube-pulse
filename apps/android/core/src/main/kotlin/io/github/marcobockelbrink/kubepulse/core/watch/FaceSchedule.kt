package io.github.marcobockelbrink.kubepulse.core.watch

import io.github.marcobockelbrink.kubepulse.core.widget.WidgetBoard
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import java.time.Duration
import java.time.Instant

/**
 * Was das Zifferblatt zeigt: schlimmste Farbe und Zahl der Cluster mit Problem (rot oder gelb), nie Namen.
 *
 * @property light `null`: nichts Eigenes zu zeigen (Demo, keine Cluster, Ablage nicht lesbar), dann nur das neutrale
 *   Symbol der App.
 */
data class FaceContent(val light: WidgetLight?, val problems: Int)

/**
 * Was das Zifferblatt ab wann zeigt, der erste Eintrag ab [now]. Auch ohne neues Laden wird ein alter Stand grau: Diese
 * Momente stehen schon darin. Benachbarte Einträge unterscheiden sich immer; der zweite nennt also das Ende des
 * jetzigen Stands (`until` für [faceReloadNeeded]).
 */
fun faceSchedule(c: WatchContent, now: Instant): List<Pair<Instant, FaceContent>> {
    if (c.source != WatchContent.Source.PHONE) return listOf(now to FaceContent(null, 0))
    val clusters = c.clusters.map { it.second }
    val all = (listOf(now) + WidgetBoard.changes(clusters, now)).map { at ->
        val board = WidgetBoard.of(clusters, null, at)
        at to FaceContent(board.worst, board.problems)
    }
    return all.filterIndexed { i, entry -> i == 0 || entry.second != all[i - 1].second }
}

private val RELOAD_SHIFT: Duration = Duration.ofMinutes(20)

/**
 * Ob die Uhr-App das Zifferblatt nach einer Abfrage oder einem neuen Paket neu laden soll: Das System begrenzt das, also
 * nie im Minutentakt. [changed]: Es ist etwas anderes zu sehen; [shown]: Ende des Stands beim letzten Neuladen,
 * [until]: Ende des jetzigen (`null`: ändert sich nicht von selbst).
 */
fun faceReloadNeeded(changed: Boolean, shown: Instant?, until: Instant?, now: Instant): Boolean = when {
    changed -> true
    until == null -> false
    shown == null -> true
    // Schon abgelaufen, oder um 20 min verschoben (auch zurück: Uhr verstellt).
    else -> shown <= now || Duration.between(shown, until).abs() >= RELOAD_SHIFT
}
