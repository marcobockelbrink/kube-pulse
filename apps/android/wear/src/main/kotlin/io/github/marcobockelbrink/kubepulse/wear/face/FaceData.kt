package io.github.marcobockelbrink.kubepulse.wear.face

import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.graphics.Color
import android.graphics.drawable.Icon
import androidx.annotation.DrawableRes
import androidx.annotation.StringRes
import androidx.wear.watchface.complications.data.ComplicationData
import androidx.wear.watchface.complications.data.ComplicationText
import androidx.wear.watchface.complications.data.ComplicationType
import androidx.wear.watchface.complications.data.LongTextComplicationData
import androidx.wear.watchface.complications.data.MonochromaticImage
import androidx.wear.watchface.complications.data.MonochromaticImageComplicationData
import androidx.wear.watchface.complications.data.PlainComplicationText
import androidx.wear.watchface.complications.data.ShortTextComplicationData
import androidx.wear.watchface.complications.data.SmallImage
import androidx.wear.watchface.complications.data.SmallImageComplicationData
import androidx.wear.watchface.complications.data.SmallImageType
import androidx.wear.watchface.complications.datasource.ComplicationDataTimeline
import androidx.wear.watchface.complications.datasource.TimeInterval
import androidx.wear.watchface.complications.datasource.TimelineEntry
import io.github.marcobockelbrink.kubepulse.core.watch.FaceContent
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.wear.R
import io.github.marcobockelbrink.kubepulse.wear.WearActivity
import io.github.marcobockelbrink.kubepulse.wear.ui.LightLook
import java.time.Instant
import io.github.marcobockelbrink.kubepulse.shared.R as SharedR

/**
 * Was das Zifferblatt in der Form [type] zeigt; `null` bei Formen, die wir nicht anbieten. Nie Namen, und nie Farbe allein:
 * Jeder Zustand hat ein eigenes Symbol, dazu Worte für TalkBack. Einfarbige Zifferblätter färben das Symbol selbst.
 */
fun faceData(c: FaceContent, type: ComplicationType, context: Context): ComplicationData? {
    val look = c.light?.let(LightLook::of)
    val icon = look?.icon ?: SharedR.drawable.ic_notification
    val mono = MonochromaticImage.Builder(Icon.createWithResource(context, icon)).build()
    val coloured = SmallImage.Builder(coloured(context, icon, look), SmallImageType.ICON).build()
    val spoken = text(spoken(c, context))
    val tap = openApp(context)
    return when (type) {
        ComplicationType.SHORT_TEXT -> ShortTextComplicationData.Builder(text(short(c, context)), spoken)
            .setMonochromaticImage(mono).setSmallImage(coloured).setTapAction(tap).build()
        ComplicationType.LONG_TEXT -> LongTextComplicationData.Builder(text(long(c, context)), spoken)
            .setMonochromaticImage(mono).setSmallImage(coloured).setTapAction(tap).build()
        ComplicationType.SMALL_IMAGE -> SmallImageComplicationData.Builder(coloured, spoken).setTapAction(tap).build()
        ComplicationType.MONOCHROMATIC_IMAGE -> MonochromaticImageComplicationData.Builder(mono, spoken).setTapAction(tap).build()
        else -> null
    }
}

/**
 * Der Zeitplan (`faceSchedule`) als lückenlose Abschnitte. Der letzte Zustand ist der Standardwert und gilt danach weiter:
 * So wird ein altes Grün grau, auch wenn das System nicht mehr neu lädt.
 */
internal fun faceTimeline(schedule: List<Pair<Instant, FaceContent>>, type: ComplicationType, context: Context): ComplicationDataTimeline? {
    val last = faceData(schedule.last().second, type, context) ?: return null
    val sections = schedule.zipWithNext { (from, content), (until, _) ->
        faceData(content, type, context)?.let { TimelineEntry(TimeInterval(from, until), it) }
    }
    return ComplicationDataTimeline(last, sections.filterNotNull())
}

private fun coloured(context: Context, @DrawableRes icon: Int, look: LightLook?): Icon =
    Icon.createWithResource(context, icon).setTint(look?.color(context) ?: Color.WHITE)

private fun text(s: String): ComplicationText = PlainComplicationText.Builder(s).build()

/** Neben dem Symbol, höchstens 7 Zeichen: die Zahl der Cluster mit Problem, sonst ein kurzes Wort. */
private fun short(c: FaceContent, context: Context): String =
    if (c.problems > 0) c.problems.toString() else context.getString(shortWord(c.light))

@StringRes
private fun shortWord(light: WidgetLight?): Int = when (light) {
    null -> R.string.watch_face_short_none
    WidgetLight.GREEN -> R.string.watch_ok
    WidgetLight.UPDATING -> R.string.watch_face_short_updating
    WidgetLight.STALE -> R.string.watch_face_short_stale
    WidgetLight.UNREACHABLE -> R.string.watch_face_short_unreachable
    WidgetLight.SLEEPING -> R.string.watch_face_short_sleeping
    // Kommt nur mit einer Zahl vor.
    WidgetLight.RED, WidgetLight.YELLOW -> LightLook.of(light).word
}

/** „2 mit Problem“, sonst der Zustand. */
private fun long(c: FaceContent, context: Context): String =
    if (c.problems > 0) context.resources.getQuantityString(R.plurals.watch_face_problems, c.problems, c.problems) else state(c, context)

/** „Rot, 2 Cluster mit Problem“, sonst der Zustand. */
private fun spoken(c: FaceContent, context: Context): String = if (c.problems > 0) {
    "${state(c, context)}, ${context.resources.getQuantityString(R.plurals.watch_face_spoken, c.problems, c.problems)}"
} else {
    state(c, context)
}

private fun state(c: FaceContent, context: Context): String = context.getString(
    when (val light = c.light) {
        null -> R.string.app_name
        WidgetLight.GREEN -> R.string.watch_face_green
        else -> LightLook.of(light).word
    },
)

private fun openApp(context: Context): PendingIntent =
    PendingIntent.getActivity(context, 0, Intent(context, WearActivity::class.java), PendingIntent.FLAG_IMMUTABLE)
