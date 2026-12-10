package io.github.marcobockelbrink.kubepulse.ui

import android.os.Build

/**
 * Wie das Fenster Cluster-Inhalt vor der App-Übersicht (und Bildschirmfotos) schützt.
 *
 * @property secureFlag `FLAG_SECURE`: verbirgt Inhalt in der Übersicht, sperrt aber auch Bildschirmfotos.
 * @property recentsScreenshots Vorschaubild in der Übersicht erlaubt (`setRecentsScreenshotEnabled`, ab Android 13).
 */
data class WindowPrivacy(val secureFlag: Boolean, val recentsScreenshots: Boolean)

/**
 * Wie iOS (Abdeckung, sobald die App nicht aktiv ist): Die Übersicht zeigt nie Cluster-Inhalt.
 *
 * - Ab Android 13 genügt das abgeschaltete Vorschaubild; Bildschirmfotos in der App bleiben möglich.
 * - Android 10 bis 12L kennen dafür nur `FLAG_SECURE`; die erfundenen Demo-Daten brauchen es nicht.
 */
fun windowPrivacy(sdk: Int, isDemo: Boolean): WindowPrivacy =
    WindowPrivacy(secureFlag = sdk < Build.VERSION_CODES.TIRAMISU && !isDemo, recentsScreenshots = false)
