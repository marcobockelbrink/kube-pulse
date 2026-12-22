package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.Close
import androidx.compose.material.icons.filled.Warning
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.unit.dp
import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.Light

private fun c(hex: Long) = Color(0xFF000000 or hex)

/** Farben aus iOS `Theme` (hell/dunkel) – dieselben Werte, damit beide Apps gleich aussehen. */
@Immutable
data class KpColors(
    val dark: Boolean,
    val background: Color,
    val card: Color,
    val text: Color,
    val secondary: Color,
    val separator: Color,
    val control: Color,
    val accent: Color,
    val primaryButton: Color,
    val primaryButtonText: Color,
    val infoBackground: Color,
    val infoText: Color,
    val warningBackground: Color,
    val warningText: Color,
    val ok: Color,
    val okBackground: Color,
    val error: Color,
) {
    companion object {
        val Light = KpColors(
            dark = false,
            background = c(0xF3F4F6), card = c(0xFFFFFF), text = c(0x0F172A), secondary = c(0x475569),
            separator = c(0xE5E7EB), control = c(0xE2E8F0), accent = c(0x1D4ED8),
            primaryButton = c(0x0F172A), primaryButtonText = c(0xFFFFFF),
            infoBackground = c(0xE0E7FF), infoText = c(0x312E81),
            warningBackground = c(0xFEF3C7), warningText = c(0x92400E),
            ok = c(0x15803D), okBackground = c(0xDCFCE7), error = c(0xB91C1C),
        )
        val Dark = KpColors(
            dark = true,
            background = c(0x0B1120), card = c(0x131C2E), text = c(0xF1F5F9), secondary = c(0x94A3B8),
            separator = c(0x1E293B), control = c(0x1E293B), accent = c(0x60A5FA),
            primaryButton = c(0xF1F5F9), primaryButtonText = c(0x0F172A),
            infoBackground = c(0x1E1B4B), infoText = c(0xC7D2FE),
            warningBackground = c(0x422006), warningText = c(0xFCD34D),
            ok = c(0x86EFAC), okBackground = c(0x052E16), error = c(0xFCA5A5),
        )
    }
}

val LocalKp = staticCompositionLocalOf { KpColors.Light }

/** Kurzzugriff in Composables: `Kp.colors.text`. */
object Kp {
    val colors: KpColors @Composable get() = LocalKp.current
}

/**
 * Material 3 mit den Kube-Puls-Farben. [dark] `null` = Systemeinstellung (Screenshots/Tests setzen es).
 */
@Composable
fun KubePulsTheme(dark: Boolean? = null, content: @Composable () -> Unit) {
    val k = if (dark ?: isSystemInDarkTheme()) KpColors.Dark else KpColors.Light
    val scheme = if (k.dark) {
        darkColorScheme(
            primary = k.accent, onPrimary = k.primaryButtonText, background = k.background, onBackground = k.text,
            surface = k.card, onSurface = k.text, surfaceVariant = k.control, onSurfaceVariant = k.secondary,
            surfaceContainerHigh = k.card, surfaceContainer = k.card, surfaceContainerHighest = k.control,
            outlineVariant = k.separator, error = k.error, secondaryContainer = k.control, onSecondaryContainer = k.text,
        )
    } else {
        lightColorScheme(
            primary = k.accent, onPrimary = k.primaryButtonText, background = k.background, onBackground = k.text,
            surface = k.card, onSurface = k.text, surfaceVariant = k.control, onSurfaceVariant = k.secondary,
            surfaceContainerHigh = k.card, surfaceContainer = k.card, surfaceContainerHighest = k.control,
            outlineVariant = k.separator, error = k.error, secondaryContainer = k.control, onSecondaryContainer = k.text,
        )
    }
    CompositionLocalProvider(LocalKp provides k) {
        MaterialTheme(colorScheme = scheme, content = content)
    }
}

/**
 * Darstellung einer Ampelfarbe wie iOS `LightStyle`: Farbton, Helligkeit **und** Symbol unterscheiden sich
 * (grün hell mit ✓, gelb mittel mit △, rot dunkel mit ✕, grau mit ?).
 */
@Immutable
data class LightStyle(
    val core: Color,
    val symbolColor: Color,
    val dot: Color,
    /** `null` = Fragezeichen als Text (kein passendes Symbol im Kern-Satz). */
    val symbol: ImageVector?,
    val headerBackground: Color,
    val headerText: Color,
    val headerSecondary: Color,
    val tileBackground: Color,
    /** Zeichen statt eines Symbols, wenn [symbol] `null` ist. */
    val symbolText: String = "?",
) {
    companion object {
        /**
         * Ein Cluster, der laut Schlafzeit schläft: ruhiges Blauviolett mit Mond, weder Rot noch das Grau von
         * „Keine Verbindung“ (iOS `LightStyle.sleeping`).
         */
        fun sleeping(dark: Boolean) = LightStyle(
            core = if (dark) c(0x4F46E5) else c(0x6366F1), symbolColor = Color.White,
            dot = if (dark) c(0x6366F1) else c(0x818CF8), symbol = null,
            headerBackground = if (dark) c(0x1E1B4B) else c(0xE0E7FF),
            headerText = if (dark) c(0xE0E7FF) else c(0x0F172A),
            headerSecondary = if (dark) c(0xA5B4FC) else c(0x3730A3),
            tileBackground = (if (dark) c(0x0F172A) else c(0xFFFFFF)).copy(alpha = 0.7f),
            symbolText = "\u263E",
        )

        /** Laufendes Plattform-Update: klares Himmelblau mit zwei kreisenden Pfeilen (iOS `LightStyle.updating`). */
        fun updating(dark: Boolean) = LightStyle(
            core = c(0x0EA5E9), symbolColor = c(0x082F49), dot = if (dark) c(0x38BDF8) else c(0x0284C7),
            symbol = PlatformUpdateIcon,
            headerBackground = if (dark) c(0x082F49) else c(0xE0F2FE),
            headerText = if (dark) c(0xE0F2FE) else c(0x0F172A),
            headerSecondary = if (dark) c(0x7DD3FC) else c(0x0369A1),
            tileBackground = if (dark) c(0x0C4A6E) else c(0xFFFFFF),
        )

        fun of(display: DisplayLight, dark: Boolean): LightStyle = when (display) {
            DisplayLight.UPDATING -> updating(dark)
            DisplayLight.GREEN -> of(Light.GREEN, dark)
            DisplayLight.GREY -> of(Light.GREY, dark)
            DisplayLight.YELLOW -> of(Light.YELLOW, dark)
            DisplayLight.RED -> of(Light.RED, dark)
        }

        fun of(light: Light, dark: Boolean): LightStyle = when (light) {
            Light.GREEN -> LightStyle(
                core = c(0x22C55E), symbolColor = c(0x052E16), dot = if (dark) c(0x22C55E) else c(0x16A34A),
                symbol = Icons.Filled.Check,
                headerBackground = if (dark) c(0x052E16) else c(0xDCFCE7),
                headerText = if (dark) c(0xDCFCE7) else c(0x0F172A),
                headerSecondary = if (dark) c(0x86EFAC) else c(0x15803D),
                tileBackground = if (dark) c(0x14532D) else c(0xFFFFFF),
            )
            Light.YELLOW -> LightStyle(
                core = c(0xF59E0B), symbolColor = c(0x451A03), dot = if (dark) c(0xF59E0B) else c(0xD97706),
                symbol = Icons.Filled.Warning,
                headerBackground = if (dark) c(0x422006) else c(0xFEF3C7),
                headerText = if (dark) c(0xFEF3C7) else c(0x0F172A),
                headerSecondary = if (dark) c(0xFCD34D) else c(0x92400E),
                tileBackground = if (dark) c(0x713F12) else c(0xFFFFFF),
            )
            Light.RED -> LightStyle(
                core = c(0xB91C1C), symbolColor = Color.White, dot = if (dark) c(0xEF4444) else c(0xDC2626),
                symbol = Icons.Filled.Close,
                headerBackground = c(0xB91C1C), headerText = Color.White,
                headerSecondary = Color.White.copy(alpha = 0.95f), tileBackground = Color.White.copy(alpha = 0.14f),
            )
            Light.GREY -> LightStyle(
                core = if (dark) c(0x475569) else c(0x64748B), symbolColor = Color.White,
                dot = if (dark) c(0x64748B) else c(0x94A3B8), symbol = null,
                headerBackground = if (dark) c(0x1E293B) else c(0xE2E8F0),
                headerText = if (dark) c(0xF1F5F9) else c(0x0F172A),
                headerSecondary = if (dark) c(0xCBD5E1) else c(0x334155),
                tileBackground = (if (dark) c(0x0F172A) else c(0xFFFFFF)).copy(alpha = 0.7f),
            )
        }
    }
}

@Composable
fun lightStyle(light: Light): LightStyle = LightStyle.of(light, Kp.colors.dark)

/** Darstellung eines Clusters: seine Ampelfarbe, schlafend die ruhige. */
@Composable
fun lightStyle(summary: ClusterSummary): LightStyle = if (summary.isSleeping) LightStyle.sleeping(Kp.colors.dark) else LightStyle.of(summary.display, Kp.colors.dark)

@Composable
fun lightStyle(display: DisplayLight): LightStyle = LightStyle.of(display, Kp.colors.dark)

/** Farben der Schweregrade von Sicherheitslücken (wie iOS `CVELevel.color`; unabhängig von der Ampel). */
@Composable
fun cveColor(level: io.github.marcobockelbrink.kubepulse.core.CveLevel): Color {
    val k = Kp.colors
    return when (level) {
        io.github.marcobockelbrink.kubepulse.core.CveLevel.CRITICAL -> if (k.dark) c(0xF87171) else c(0xB91C1C)
        io.github.marcobockelbrink.kubepulse.core.CveLevel.HIGH -> if (k.dark) c(0xFB923C) else c(0xC2410C)
        io.github.marcobockelbrink.kubepulse.core.CveLevel.MEDIUM -> k.warningText
        io.github.marcobockelbrink.kubepulse.core.CveLevel.LOW -> k.secondary
    }
}

/** Farben der Zertifikate nach Restlaufzeit (wie iOS `CertTone.color`; unabhängig von der Ampel): gelb ab 30 Tagen, rot ab 7. */
@Composable
fun certColor(tone: io.github.marcobockelbrink.kubepulse.core.CertTone): Color {
    val k = Kp.colors
    return when (tone) {
        io.github.marcobockelbrink.kubepulse.core.CertTone.CRITICAL -> if (k.dark) c(0xF87171) else c(0xB91C1C)
        io.github.marcobockelbrink.kubepulse.core.CertTone.WARNING -> k.warningText
        io.github.marcobockelbrink.kubepulse.core.CertTone.NEUTRAL -> k.secondary
    }
}

/**
 * Zwei kreisende Pfeile (iOS `arrow.triangle.2.circlepath`) als eigener [ImageVector]: `material-icons-core` hat nur
 * `Refresh` mit einem Pfeil, eine zusätzliche Abhängigkeit kommt nicht infrage. Zwei Halbkreis-Bögen um (12, 12) mit
 * Radius 7, der zweite um 180° gedreht, am Ende je eine Pfeilspitze; steht still, ohne Animation.
 */
val PlatformUpdateIcon: ImageVector = ImageVector.Builder(
    name = "PlatformUpdate", defaultWidth = 24.dp, defaultHeight = 24.dp, viewportWidth = 24f, viewportHeight = 24f,
).apply {
    // Bogen oben von links nach rechts im Uhrzeigersinn, Bogen unten von rechts nach links.
    path(stroke = SolidColor(Color.Black), strokeLineWidth = 2f, strokeLineCap = StrokeCap.Round) {
        moveTo(5.1f, 10.8f)
        arcTo(7f, 7f, 0f, false, true, 18.06f, 8.5f)
        moveTo(18.9f, 13.2f)
        arcTo(7f, 7f, 0f, false, true, 5.94f, 15.5f)
    }
    // Pfeilspitzen an den Bogenenden, in Laufrichtung.
    path(fill = SolidColor(Color.Black)) {
        moveTo(20.14f, 7.3f)
        lineTo(15.98f, 9.7f)
        lineTo(19.36f, 10.75f)
        close()
        moveTo(3.86f, 16.7f)
        lineTo(8.02f, 14.3f)
        lineTo(4.64f, 13.25f)
        close()
    }
}.build()
