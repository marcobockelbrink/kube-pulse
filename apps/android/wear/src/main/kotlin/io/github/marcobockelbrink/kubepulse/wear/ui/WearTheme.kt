package io.github.marcobockelbrink.kubepulse.wear.ui

import androidx.annotation.DrawableRes
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.wear.compose.material3.ColorScheme
import androidx.wear.compose.material3.Icon
import androidx.wear.compose.material3.MaterialTheme
import androidx.wear.compose.material3.Text
import io.github.marcobockelbrink.kubepulse.wear.R
import io.github.marcobockelbrink.kubepulse.shared.R as SharedR

/** Schwarzer Hintergrund, Farben wie das dunkle Widget des Handys. */
@Composable
fun WearTheme(content: @Composable () -> Unit) {
    val context = LocalContext.current
    val colors = remember(context) {
        val dark = onBlack(context)
        val text = Color(dark.getColor(SharedR.color.kp_widget_text))
        val secondary = Color(dark.getColor(SharedR.color.kp_widget_secondary))
        val surface = Color(dark.getColor(SharedR.color.kp_widget_background))
        ColorScheme(
            background = Color.Black, onBackground = text, onSurface = text, onSurfaceVariant = secondary,
            surfaceContainerLow = surface, surfaceContainer = surface, surfaceContainerHigh = surface,
        )
    }
    MaterialTheme(colorScheme = colors, content = content)
}

/** Text, der umbricht und nie abgeschnitten wird, auch in Knöpfen (deren Vorgabe kürzt nach wenigen Zeilen). */
@Composable
internal fun WholeText(
    text: String,
    modifier: Modifier = Modifier,
    style: TextStyle = MaterialTheme.typography.bodyMedium,
    color: Color = MaterialTheme.colorScheme.onBackground,
    align: TextAlign = TextAlign.Center,
) = Text(text, modifier, color = color, style = style, textAlign = align, maxLines = Int.MAX_VALUE)

/**
 * Clustername oder Fehlertext (auf der Apple Watch `privacySensitive`). [hidden] im Dauerdisplay, das jeder mitlesen kann: Dann
 * steht dort „•••“, auch für Bedienungshilfen. Der Text behält unsichtbar seinen Platz, damit nichts verrutscht.
 */
@Composable
internal fun PrivateText(
    text: String,
    hidden: Boolean,
    modifier: Modifier = Modifier,
    style: TextStyle = MaterialTheme.typography.bodyMedium,
    color: Color = MaterialTheme.colorScheme.onBackground,
    align: TextAlign = TextAlign.Center,
) = Box(modifier, if (align == TextAlign.Start) Alignment.CenterStart else Alignment.Center, propagateMinConstraints = true) {
    WholeText(text, if (hidden) Modifier.alpha(0f).clearAndSetSemantics {} else Modifier, style, color, align)
    if (hidden) WholeText("•••", style = style, color = color, align = align)
}

/** Zeile der Liste ohne eigenen Kasten: mittig, mit Abstand zum runden Rand. */
internal fun Modifier.free(): Modifier = fillMaxWidth().padding(horizontal = 16.dp)

@Composable
internal fun Symbol(@DrawableRes icon: Int, tint: Color, size: Dp = 20.dp) =
    Icon(painterResource(icon), contentDescription = null, Modifier.size(size), tint)

@Composable
internal fun LightSymbol(look: LightLook) = Symbol(look.icon, Color(look.color(LocalContext.current)))

/** Beispiele des Handys sind immer als „Demo“ gekennzeichnet. */
@Composable
internal fun DemoBanner(modifier: Modifier = Modifier) = WholeText(
    stringResource(R.string.watch_demo),
    modifier.background(Color(0xFF1F1C4A), CircleShape).padding(horizontal = 12.dp, vertical = 2.dp),
    MaterialTheme.typography.labelMedium, Color(0xFFC7D1FF),
)
