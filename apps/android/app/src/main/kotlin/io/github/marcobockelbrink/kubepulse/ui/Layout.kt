package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.wrapContentWidth
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.unit.dp

/** Größe der Ampel auf der Übersicht (wie iOS `OverviewLayout`). */
enum class LightSize { LARGE, SMALL }

/**
 * Bei wenig Höhe (Telefon quer) steht die Ampel klein neben der Überschrift, damit die Clusterliste ohne
 * Scrollen sichtbar bleibt; sonst groß darüber. Grenze 480 dp: so hoch ist kein Telefon quer, jedes hochkant
 * (auch mit Systemleisten).
 */
object OverviewLayout {
    const val COMPACT_HEIGHT_DP = 480

    fun light(heightDp: Int): LightSize = if (heightDp < COMPACT_HEIGHT_DP) LightSize.SMALL else LightSize.LARGE

    @Composable
    fun light(): LightSize = light(LocalConfiguration.current.screenHeightDp)
}

/**
 * Lesbare Spalte auf breiten Bildschirmen (Tablet, Telefon quer; wie iOS `ReadableColumn`): Inhalt mittig,
 * höchstens [MAX_WIDTH_DP] breit (samt dem Rand von 20 dp je Seite). Gemessen wird die tatsächliche Breite des
 * Inhalts (nach Systemleisten und Aussparungen), nicht die des Bildschirms.
 */
object ReadableColumn {
    const val MAX_WIDTH_DP = 640

    /** Zusätzlicher Rand je Seite für einen Inhalt der Breite [widthDp]. */
    fun marginDp(widthDp: Int): Int = maxOf(0, (widthDp - MAX_WIDTH_DP) / 2)
}

/** Begrenzt eine Spalte mittig auf [ReadableColumn.MAX_WIDTH_DP]; vor das übliche `padding(horizontal = 20.dp)` setzen. */
fun Modifier.readableColumn(): Modifier = fillMaxWidth().wrapContentWidth().widthIn(max = ReadableColumn.MAX_WIDTH_DP.dp)
