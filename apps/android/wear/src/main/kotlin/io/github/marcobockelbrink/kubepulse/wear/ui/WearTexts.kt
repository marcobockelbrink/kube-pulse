package io.github.marcobockelbrink.kubepulse.wear.ui

import android.content.Context
import android.content.res.Configuration
import android.text.format.DateFormat
import androidx.annotation.ColorRes
import androidx.annotation.DrawableRes
import androidx.annotation.StringRes
import io.github.marcobockelbrink.kubepulse.core.saturatedSum
import io.github.marcobockelbrink.kubepulse.core.watch.WatchCluster
import io.github.marcobockelbrink.kubepulse.core.watch.WatchContent
import io.github.marcobockelbrink.kubepulse.core.watch.WatchFault
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetCluster
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetStatus
import io.github.marcobockelbrink.kubepulse.wear.OpenResult
import io.github.marcobockelbrink.kubepulse.wear.R
import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.Locale
import io.github.marcobockelbrink.kubepulse.shared.R as SharedR

/** Farbe, Symbol **und** Wort je Zustand (nie Farbe allein), wie im Widget des Handys. */
enum class LightLook(@param:DrawableRes val icon: Int, @param:ColorRes private val tint: Int, @param:StringRes val word: Int) {
    RED(SharedR.drawable.ic_widget_red, SharedR.color.kp_widget_red, SharedR.string.widget_light_red),
    YELLOW(SharedR.drawable.ic_event_warning, SharedR.color.kp_widget_yellow, SharedR.string.widget_light_yellow),
    UNREACHABLE(SharedR.drawable.ic_event_wifi_off, SharedR.color.kp_widget_grey, SharedR.string.widget_light_unreachable),
    STALE(SharedR.drawable.ic_widget_stale, SharedR.color.kp_widget_grey, SharedR.string.widget_light_stale),
    UPDATING(SharedR.drawable.ic_widget_updating, SharedR.color.kp_widget_blue, SharedR.string.widget_light_updating),
    GREEN(SharedR.drawable.ic_widget_green, SharedR.color.kp_widget_green, SharedR.string.widget_light_green),
    SLEEPING(SharedR.drawable.ic_widget_sleeping, SharedR.color.kp_widget_sleeping, SharedR.string.widget_light_sleeping),
    ;

    fun color(context: Context): Int = onBlack(context).getColor(tint)

    companion object {
        fun of(l: WidgetLight): LightLook = valueOf(l.name)
    }
}

/** Der Hintergrund ist immer schwarz: Farben aus `:shared` stets in der dunklen Fassung, was auch immer das System meldet. */
internal fun onBlack(context: Context): Context {
    val night = Configuration(context.resources.configuration).apply {
        uiMode = (uiMode and Configuration.UI_MODE_NIGHT_MASK.inv()) or Configuration.UI_MODE_NIGHT_YES
    }
    return context.createConfigurationContext(night)
}

/** Hinweis statt der Liste; `null`, wenn es Cluster zu zeigen gibt. */
internal fun hint(context: Context, content: WatchContent, phoneOutdated: Boolean): String? = when {
    content.clusters.isNotEmpty() -> null
    content.source == WatchContent.Source.UNREADABLE -> context.getString(R.string.watch_locked)
    content.source == WatchContent.Source.NOTHING -> context.getString(if (phoneOutdated) R.string.watch_phone_outdated else R.string.watch_empty)
    // Das Handy hat geantwortet, aber ohne Cluster.
    else -> context.getString(R.string.watch_none_selected)
}

internal fun OpenResult.text(context: Context): String = context.getString(
    when (this) {
        OpenResult.SHOWN -> R.string.watch_open_shown
        OpenResult.FAILED -> R.string.watch_open_failed
        OpenResult.UNREACHABLE -> R.string.watch_open_unreachable
    },
)

internal fun more(context: Context, n: Int): String = context.getString(SharedR.string.widget_more, n)

/** „Stand 14:32“, an einem anderen Tag mit Datum; ohne Stand „Noch kein Stand“ (wie im Widget des Handys). */
internal fun stand(context: Context, at: Instant?, now: Instant): String {
    at ?: return context.getString(SharedR.string.widget_no_stand)
    val zone = ZoneId.systemDefault()
    val sameDay = at.atZone(zone).toLocalDate() == now.atZone(zone).toLocalDate()
    return context.getString(SharedR.string.widget_stand, time(context, at, if (sameDay) "" else "dMM"))
}

private fun time(context: Context, at: Instant, day: String = ""): String {
    // Sprache der Texte, nicht des Geräts: sonst stünde auf einer französischen Uhr eine französische Zeit im englischen Satz.
    val device = context.resources.configuration.locales[0]
    val language = context.getString(R.string.app_language)
    val locale = if (device.language == language) device else Locale.forLanguageTag(language)
    val pattern = DateFormat.getBestDateTimePattern(locale, day + if (DateFormat.is24HourFormat(context)) "Hm" else "hma")
    return DateTimeFormatter.ofPattern(pattern, locale).withZone(ZoneId.systemDefault()).format(at)
}

private fun faultCount(context: Context, n: Int): String = context.resources.getQuantityString(R.plurals.watch_faults, n, n)

/** Was zu einem Cluster jetzt gezeigt wird; gerechnet wird nur in `:core`. */
class ClusterFacts(cluster: WatchCluster, widget: WidgetCluster, now: Instant) {
    val status: WidgetStatus = widget.status(now)
    val faults: List<WatchFault> = cluster.visibleFaults(status, now)

    /** Weitere Fehler, für die es keine Zeile gibt. */
    val more: Int = if (faults.isEmpty()) 0 else saturatedSum(cluster.moreFaults, cluster.faults.size - faults.size)
    val update: String? = cluster.visibleUpdate(status, now)

    /** Zeit der Fehler, wenn sie über 60 s älter sind als die Farbe: Dann dürfen sie nicht unter deren „Stand“ stehen. */
    private val seenAt: Instant? = cluster.faultsAt?.takeIf { seen ->
        faults.isNotEmpty() && status.at?.let { Duration.between(seen, it) > SAME_READING } == true
    }

    /** 0: rot oder gelb, aber ohne bekannte Einzelheiten, oder kein Problem. */
    private val count = saturatedSum(faults.size, more)

    /** Zahl, die neben der Farbe stehen darf; 0, wenn sie älter ist. */
    val listed: Int = if (seenAt == null) count else 0

    /** „3 Fehler · Stand 22:41“. */
    fun summary(context: Context, now: Instant): String =
        listOfNotNull(if (listed > 0) faultCount(context, listed) else null, stand(context, status.at, now)).joinToString(" · ")

    /** „8 Fehler, gesehen um 00:31“ über der Fehlerliste. */
    fun seen(context: Context): String? = seenAt?.let { context.getString(R.string.watch_faults_seen, faultCount(context, count), time(context, it)) }

    /** „Rot. Details am Handy“, wenn es keine Einzelheiten gibt. */
    fun details(context: Context): String? = when {
        faults.isNotEmpty() -> null
        status.light == WidgetLight.RED -> context.getString(R.string.watch_details_red)
        status.light == WidgetLight.YELLOW -> context.getString(R.string.watch_details_yellow)
        else -> null
    }

    /** Für TalkBack: Name (`null`: verborgen), Zustand als Wort, Fehlerzahl (nur, wenn sie so alt ist wie die Farbe) oder Fortschritt. */
    fun spoken(context: Context, name: String?): String = listOfNotNull(
        name, context.getString(LightLook.of(status.light).word), if (listed > 0) faultCount(context, listed) else null, update,
    ).joinToString(", ")

    private companion object {
        val SAME_READING: Duration = Duration.ofSeconds(60)
    }
}
