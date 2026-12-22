package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.ArrowBack
import androidx.compose.material.icons.filled.Warning
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.IconButtonDefaults
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.Light

val CardShape = RoundedCornerShape(18.dp)

/** Karte wie iOS `Card`. */
@Composable
fun KpCard(modifier: Modifier = Modifier, content: @Composable ColumnScope.() -> Unit) {
    Column(
        modifier
            .fillMaxWidth()
            .clip(CardShape)
            .background(Kp.colors.card)
            .padding(horizontal = 16.dp, vertical = 14.dp),
        content = content,
    )
}

@Composable
fun Dot(color: Color, size: Int = 12) {
    Box(Modifier.size(size.dp).clip(CircleShape).background(color))
}

/** Überschrift über einer Gruppe (wie iOS `SectionTitle`, in Material-3-Schreibweise ohne Großbuchstaben). */
@Composable
fun SectionTitle(text: String, modifier: Modifier = Modifier) {
    Text(
        text,
        modifier.padding(horizontal = 4.dp).semantics { heading() },
        style = MaterialTheme.typography.titleSmall.copy(fontWeight = FontWeight.SemiBold),
        color = Kp.colors.secondary,
    )
}

/** Symbol der Ampel: Icon oder „?“ für grau. */
@Composable
fun LightSymbol(light: Light, color: Color, size: Int) = LightSymbol(lightStyle(light), color, size)

/** Symbol einer Darstellung: Icon oder Zeichen („?“ für grau, Mond für schlafend). */
@Composable
fun LightSymbol(style: LightStyle, color: Color, size: Int) {
    val icon = style.symbol
    if (icon != null) {
        Icon(icon, contentDescription = null, tint = color, modifier = Modifier.size(size.dp))
    } else {
        Text(style.symbolText, color = color, fontSize = (size * 0.95f).sp, fontWeight = FontWeight.Bold)
    }
}

/** Großer Kreis mit zwei Ringen, Farbe und Symbol des Zustands (iOS `BigLight`). */
@Composable
fun BigLight(display: DisplayLight, size: LightSize = LightSize.LARGE) {
    val style = lightStyle(display)
    val name = displayName(androidx.compose.ui.platform.LocalResources.current, display)
    // Klein (Telefon quer): gleiche Ringe, auf ein Drittel verkleinert.
    val k = if (size == LightSize.LARGE) 1f else 64f / 184f
    Box(Modifier.size((184 * k).dp).semantics { contentDescription = name }, contentAlignment = Alignment.Center) {
        Box(Modifier.size((184 * k).dp).clip(CircleShape).background(style.core.copy(alpha = 0.10f)))
        Box(Modifier.size((136 * k).dp).clip(CircleShape).background(style.core.copy(alpha = 0.18f)))
        Box(Modifier.size((96 * k).dp).clip(CircleShape).background(style.core), contentAlignment = Alignment.Center) {
            LightSymbol(style, style.symbolColor, (44 * k).toInt())
        }
    }
}

@Composable
fun CircleIconButton(icon: ImageVector, label: String, onClick: () -> Unit) {
    IconButton(
        onClick = onClick,
        modifier = Modifier.size(44.dp),
        colors = IconButtonDefaults.iconButtonColors(containerColor = Kp.colors.control, contentColor = Kp.colors.text),
    ) {
        Icon(icon, contentDescription = label)
    }
}

@Composable
fun BackButton(onBack: () -> Unit) {
    IconButton(onClick = onBack) {
        Icon(Icons.AutoMirrored.Filled.ArrowBack, contentDescription = stringResource(R.string.nav_back), tint = Kp.colors.text)
    }
}

/** Großer Hauptknopf (dunkel auf hell bzw. hell auf dunkel, wie iOS `primaryButton`). */
@Composable
fun PrimaryButton(text: String, onClick: () -> Unit, modifier: Modifier = Modifier, enabled: Boolean = true, leading: (@Composable () -> Unit)? = null) {
    Button(
        onClick = onClick,
        enabled = enabled,
        modifier = modifier.fillMaxWidth().heightIn(min = 54.dp),
        shape = RoundedCornerShape(16.dp),
        colors = ButtonDefaults.buttonColors(
            containerColor = Kp.colors.primaryButton,
            contentColor = Kp.colors.primaryButtonText,
            disabledContainerColor = Kp.colors.primaryButton.copy(alpha = 0.4f),
            disabledContentColor = Kp.colors.primaryButtonText.copy(alpha = 0.8f),
        ),
    ) {
        leading?.let {
            it()
            Spacer(Modifier.width(8.dp))
        }
        Text(text, style = MaterialTheme.typography.titleMedium)
    }
}

/** Zweitknopf auf Steuerfläche. */
@Composable
fun SecondaryButton(text: String, onClick: () -> Unit, modifier: Modifier = Modifier, leading: (@Composable () -> Unit)? = null) {
    Button(
        onClick = onClick,
        modifier = modifier.fillMaxWidth().heightIn(min = 54.dp),
        shape = RoundedCornerShape(16.dp),
        colors = ButtonDefaults.buttonColors(containerColor = Kp.colors.control, contentColor = Kp.colors.text),
    ) {
        leading?.let {
            it()
            Spacer(Modifier.width(8.dp))
        }
        Text(text, style = MaterialTheme.typography.titleMedium)
    }
}

/** Hinweisfläche (Info, Warnung, Fehler). */
@Composable
fun NoticeBox(text: String, background: Color, foreground: Color, modifier: Modifier = Modifier, icon: ImageVector? = null) {
    Row(
        modifier
            .fillMaxWidth()
            .clip(CardShape)
            .background(background)
            .padding(horizontal = 16.dp, vertical = 14.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.Top,
    ) {
        if (icon != null) Icon(icon, contentDescription = null, tint = foreground)
        Text(text, color = foreground, style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold))
    }
}

/** Hinweis ab Tag 20 der Kettenlaufzeit (iOS `RenewalBanner`). */
@Composable
fun RenewalBanner() {
    NoticeBox(stringResource(R.string.renewal_banner), Kp.colors.warningBackground, Kp.colors.warningText, icon = Icons.Filled.Warning)
}
