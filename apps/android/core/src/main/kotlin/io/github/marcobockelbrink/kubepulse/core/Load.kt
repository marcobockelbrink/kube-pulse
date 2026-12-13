package io.github.marcobockelbrink.kubepulse.core

/**
 * Ein gezeigter Anteil der Kapazität. [percent] ist die große Zahl (`null` = Kapazität unbekannt);
 * [measured] sagt, ob sie der Verbrauch ist (sonst die Reservierung, weil der Cluster keinen Verbrauch
 * meldet). [requestedPercent] ist die Reservierung daneben; bei Pod-Plätzen gibt es keine (`null`).
 */
data class Share(val percent: Int?, val measured: Boolean, val requestedPercent: Int? = null) {
    /** Farbe nach der gezeigten Zahl. */
    val light: Light get() = Load.light(percent)

    /** Länge des Bogens bzw. Balkens, 0 bis 1. */
    val fraction: Float get() = (percent ?: 0).coerceIn(0, FULL) / FULL.toFloat()
}

private const val FULL = 100

/** Auslastung in Prozent und ihre Farbe. Die Zahlen ändern die Ampel des Clusters nie. */
object Load {
    /** Ab hier gelb. */
    const val HIGH_PERCENT = 80

    /** Ab hier rot. */
    const val CRITICAL_PERCENT = 90

    /** Größte gezeigte Zahl (mehr als 100 % gibt es nur mit schiefen Daten). */
    const val MAX_PERCENT = 999

    /** [part] in Prozent von [capacity], gerundet; `null` ohne Kapazität. Negatives zählt als 0. */
    fun percent(part: Long, capacity: Long): Int? {
        if (capacity <= 0) return null
        // Als Kommazahl gerechnet, damit riesige Werte nicht überlaufen.
        val exact = maxOf(part, 0L) * FULL.toDouble() / capacity
        return minOf(Math.round(exact), MAX_PERCENT.toLong()).toInt()
    }

    /** Unter 80 % grün, ab 80 % gelb, ab 90 % rot; ohne Zahl grau. */
    fun light(percent: Int?): Light = when {
        percent == null -> Light.GREY
        percent >= CRITICAL_PERCENT -> Light.RED
        percent >= HIGH_PERCENT -> Light.YELLOW
        else -> Light.GREEN
    }
}

/** CPU: Verbrauch, sonst Reservierung. */
fun ResourceUse.cpuShare(): Share = share(cpuUsedMilli, cpuRequestedMilli, cpuCapacityMilli)

/** Speicher: Verbrauch, sonst Reservierung. */
fun ResourceUse.memoryShare(): Share = share(memoryUsedBytes, memoryRequestedBytes, memoryCapacityBytes)

/** Belegte Pod-Plätze. */
fun ResourceUse.podShare(): Share = Share(Load.percent(pods.toLong(), podsCapacity.toLong()), measured = true)

private fun share(used: Long?, requested: Long, capacity: Long): Share {
    val requestedPercent = Load.percent(requested, capacity)
    return if (used == null) {
        Share(requestedPercent, measured = false, requestedPercent = requestedPercent)
    } else {
        Share(Load.percent(used, capacity), measured = true, requestedPercent = requestedPercent)
    }
}
