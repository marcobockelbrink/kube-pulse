package io.github.marcobockelbrink.kubepulse.ui

import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import androidx.core.net.toUri

/** Feste Adressen; Datenschutz und Impressum kommen sprachabhängig aus den Texten (`url_privacy`, `url_imprint`). */
object SiteLinks {
    const val GITHUB = "https://github.com/marcobockelbrink/kube-pulse"
}

/** Öffnet den Store-Eintrag dieser App (Play Store, sonst die Webseite von Google Play). */
fun openPlayStore(context: Context) {
    val pkg = context.packageName
    val market = Intent(Intent.ACTION_VIEW, "market://details?id=$pkg".toUri())
    try {
        context.startActivity(market)
    } catch (_: ActivityNotFoundException) {
        try {
            context.startActivity(Intent(Intent.ACTION_VIEW, "https://play.google.com/store/apps/details?id=$pkg".toUri()))
        } catch (_: ActivityNotFoundException) {
            // Kein Store und kein Browser: nichts zu tun.
        }
    }
}

/** Öffnet eine Webseite im Browser; ohne Browser geschieht nichts. */
fun openUrl(context: Context, url: String) {
    try {
        context.startActivity(Intent(Intent.ACTION_VIEW, url.toUri()))
    } catch (_: ActivityNotFoundException) {
    }
}
