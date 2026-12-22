package io.github.marcobockelbrink.kubepulse.core

import java.time.Instant

/**
 * Ein laufendes rollendes Plattform-Update („3 von 14 Nodes fertig“) aus dem Puls (wie iOS `PlatformUpdate`).
 * Die Zahlen sind begrenzt (siehe `PulseMapper`): [total] in 0 bis `MAX_COUNT`, [done] in 0 bis [total]; ein
 * fehlender oder unsinniger Beginn ([ShownTime]) ist `null`. Es ändert die Ampel nie.
 */
data class PlatformUpdate(val since: Instant?, val done: Int, val total: Int)

/**
 * Was die Übersicht von einem Cluster zeigt: die Ampel, dazu Blau ([UPDATING]) bei laufendem Plattform-Update.
 * Kein Wert in [Light], denn dessen Werte stehen im gespeicherten Verlauf. Die Reihenfolge ist die Schwere:
 * grün < blau < grau < gelb < rot.
 */
enum class DisplayLight { GREEN, UPDATING, GREY, YELLOW, RED }

/**
 * Das Update, das Übersicht, Liste und Detail zeigen: das des Pulses, solange er frisch ist ([isStale]); veraltet, ohne
 * Verbindung oder ohne Feld `null`. Die eine Regel für `ClusterRow` und `ClusterSummary`.
 */
fun shownUpdate(state: ClusterState, now: Instant): PlatformUpdate? =
    (state as? ClusterState.Live)?.takeUnless { isStale(it.receivedAt, it.pulse.intervalSeconds, now) }?.pulse?.platformUpdate

/**
 * Anzeige aus Ampel und Update: Blau nur bei Grün oder Gelb mit Update; Rot bleibt rot, Grau (veraltet, ohne
 * Verbindung, unbekannt) bleibt grau.
 */
fun displayLight(light: Light, update: PlatformUpdate?): DisplayLight = when (light) {
    Light.GREEN -> if (update != null) DisplayLight.UPDATING else DisplayLight.GREEN
    Light.GREY -> DisplayLight.GREY
    Light.YELLOW -> if (update != null) DisplayLight.UPDATING else DisplayLight.YELLOW
    Light.RED -> DisplayLight.RED
}
