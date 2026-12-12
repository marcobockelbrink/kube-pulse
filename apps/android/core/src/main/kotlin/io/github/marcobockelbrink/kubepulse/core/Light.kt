package io.github.marcobockelbrink.kubepulse.core

import java.time.Duration
import java.time.Instant

/** Schwere der Ampel: RED > YELLOW > GREY > GREEN (Reihenfolge der Konstanten). Grün gibt es nur mit frischen Daten. */
enum class Light { GREEN, GREY, YELLOW, RED }

/** Obergrenze für das gemeldete Intervall; ein riesiger Wert soll die Veraltung nicht abschalten. */
const val MAX_PULSE_INTERVAL_SECONDS = 300

/** So weit darf der Empfang in der Zukunft liegen (Uhrenabweichung), bevor wir eine zurückgestellte Uhr annehmen. */
const val CLOCK_SKEW_TOLERANCE_SECONDS = 5

private const val DEFAULT_INTERVAL_SECONDS = 30

/**
 * Veraltet, wenn seit dem lokalen Empfang mehr als 2 × Intervall + 10 s vergangen sind
 * (Intervall <= 0 zählt wie 30 s, höchstens 300 s). Liegt der Empfang mehr als 5 s in
 * der Zukunft der Geräteuhr, gilt er als veraltet. Ein Zeitstempel im Puls fließt nie ein.
 */
fun isStale(receivedAt: Instant, intervalSeconds: Int, now: Instant): Boolean {
    val interval = if (intervalSeconds > 0) minOf(intervalSeconds, MAX_PULSE_INTERVAL_SECONDS) else DEFAULT_INTERVAL_SECONDS
    val age = Duration.between(receivedAt, now)
    return age < Duration.ofSeconds(-CLOCK_SKEW_TOLERANCE_SECONDS.toLong()) ||
        age > Duration.ofSeconds(2L * interval + 10)
}

fun light(state: ClusterState, now: Instant): Light = when (state) {
    is ClusterState.Live ->
        if (isStale(state.receivedAt, state.pulse.intervalSeconds, now)) {
            Light.GREY
        } else {
            when (state.pulse.status) {
                PulseStatus.GREEN -> Light.GREEN
                PulseStatus.YELLOW -> Light.YELLOW
                PulseStatus.RED -> Light.RED
                PulseStatus.UNSPECIFIED -> Light.GREY
            }
        }
    ClusterState.NoConnection,
    ClusterState.LoginRequired,
    ClusterState.DeviceExpired,
    ClusterState.NotAuthorized,
    is ClusterState.UpdateRequired,
    ClusterState.AgentTooOld,
    ClusterState.AccessRevoked -> Light.GREY
}

/** Der schlimmste Zustand gewinnt; ohne Cluster grau. */
fun overall(lights: List<ClusterState>, now: Instant): Light =
    lights.maxOfOrNull { light(it, now) } ?: Light.GREY
