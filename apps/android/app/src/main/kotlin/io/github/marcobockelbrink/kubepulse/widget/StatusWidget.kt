package io.github.marcobockelbrink.kubepulse.widget

import android.app.AlarmManager
import android.app.PendingIntent
import android.appwidget.AppWidgetManager
import android.appwidget.AppWidgetProvider
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.os.Bundle
import android.text.format.DateFormat
import android.view.View
import android.widget.RemoteViews
import androidx.annotation.ColorRes
import androidx.annotation.DrawableRes
import androidx.annotation.StringRes
import io.github.marcobockelbrink.kubepulse.MainActivity
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.push.PushNotice
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetBoard
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.push.PushNotifications
import io.github.marcobockelbrink.kubepulse.shared.R as SharedR
import io.github.marcobockelbrink.kubepulse.ui.appLocale
import io.github.marcobockelbrink.kubepulse.watch.WatchHost
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.launch
import kotlinx.coroutines.withTimeoutOrNull
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.util.UUID

/**
 * Liste der gewählten Cluster mit Namen. Nur für den Startbildschirm (`not_keyguard`): Auf dem Sperrbildschirm
 * sollen nie Clusternamen stehen, dafür gibt es [CompactWidgetProvider].
 */
class StatusWidgetProvider : WidgetProvider()

/** Farbe und Anzahl ohne Clusternamen; darf auch auf den Sperrbildschirm. */
class CompactWidgetProvider : WidgetProvider()

abstract class WidgetProvider : AppWidgetProvider() {
    override fun onUpdate(context: Context, manager: AppWidgetManager, ids: IntArray) = work(context) { app, data ->
        // Erst der bekannte Stand (ein altes Grün wird sofort grau), dann der frische vom Relay.
        ids.forEach { Widgets.draw(app, data, it) }
        val chosen = ids.map { data.chosen(it) }
        withTimeoutOrNull(FETCH_MS) { data.refresh(if (chosen.any { it == null }) null else chosen.filterNotNull().flatten().toSet()) }
        ids.forEach { Widgets.draw(app, data, it) }
        Widgets.schedule(app, data)
    }

    /** Ein Stand läuft ab ([Widgets.schedule]): neu zeichnen, ohne Netz. Oder eine Mitteilung kam ([Widgets.afterPush]): nachfragen. */
    override fun onReceive(context: Context, intent: Intent) {
        when (intent.action) {
            Widgets.ACTION_REDRAW -> work(context) { app, data -> Widgets.drawAll(app, data) }
            Widgets.ACTION_PUSHED -> {
                val notice = PushNotice.from((Widgets.PUSH_KEYS + Widgets.PUSH_DETAILS).mapNotNull { k -> intent.getStringExtra(k)?.let { k to it } }.toMap()) ?: return
                work(context) { app, data ->
                    val asked = Instant.now()
                    withTimeoutOrNull(FETCH_MS) { data.refreshAfterPush(notice) }
                    Widgets.drawAll(app, data)
                    // Erst danach: Die Uhr bekommt Fehler nur zur Farbe, die der Relay gerade nannte.
                    withTimeoutOrNull(WATCH_MS) { (app as? WatchHost)?.watchFeed()?.afterPush(notice, asked)?.join() }
                }
            }
            else -> super.onReceive(context, intent)
        }
    }

    override fun onAppWidgetOptionsChanged(context: Context, manager: AppWidgetManager, id: Int, options: Bundle) =
        work(context) { app, data -> Widgets.draw(app, data, id) }

    override fun onDeleted(context: Context, ids: IntArray) = work(context) { _, data -> ids.forEach(data::forget) }

    /** Abseits von Main, der Empfänger bleibt so lange am Leben (das System gibt rund 10 s). */
    private fun work(context: Context, block: suspend (Context, WidgetData) -> Unit) {
        val app = context.applicationContext
        val host = app as? WidgetHost ?: return
        val pending: PendingResult? = goAsync()
        Widgets.scope.launch {
            try {
                block(app, host.widgetData())
            } catch (_: Exception) {
                // Ablage oder Keystore nicht bereit: Das Widget behält sein Bild, der nächste Lauf versucht es neu.
            } finally {
                pending?.finish()
            }
        }
    }

    private companion object {
        const val FETCH_MS = 7_000L
        const val WATCH_MS = 2_000L
    }
}

/** Zeichnen der Widgets. */
object Widgets {
    internal val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    const val ACTION_PUSHED = "io.github.marcobockelbrink.kubepulse.widget.PUSHED"

    /** Cluster und Status aus der Mitteilung; mehr braucht die Nachfrage nicht. Die (verschlüsselten) Details nur für die Uhr. */
    internal val PUSH_KEYS = listOf("cid", "st")
    internal const val PUSH_DETAILS = "d"
    const val ACTION_REDRAW = "io.github.marcobockelbrink.kubepulse.widget.REDRAW"

    /** Kleinstes Fenster, das Android für ungenaue Wecker zulässt. */
    private const val ALARM_WINDOW_MS = 10 * 60_000L

    /** Höhe einer Zeile und des Kopfs samt Rand in dp (siehe `widget_status.xml`). */
    private const val ROW_DP = 28
    private const val HEAD_DP = 52
    private const val MAX_ROWS = 12

    /** Alle Widgets aus dem bekannten Stand neu zeichnen (blockiert; ohne Netz). */
    fun drawAll(context: Context, data: WidgetData) {
        val manager = AppWidgetManager.getInstance(context) ?: return
        for (p in listOf(StatusWidgetProvider::class.java, CompactWidgetProvider::class.java)) {
            manager.getAppWidgetIds(ComponentName(context, p)).forEach { draw(context, data, it) }
        }
        schedule(context, data)
    }

    /**
     * Gezeichnete Widgets altern nicht von selbst. Zum nächsten Ablauf stellt die App deshalb einen ungenauen Wecker, der das
     * Gerät nicht aufweckt (keine Berechtigung nötig): Ein altes Grün wird so spätestens rund 10 min nach dem Ablauf
     * grau, bei ausgeschaltetem Bildschirm, sobald er angeht.
     */
    fun schedule(context: Context, data: WidgetData, now: Instant = Instant.now()) {
        val alarms = context.getSystemService(AlarmManager::class.java) ?: return
        val redraw = PendingIntent.getBroadcast(
            context, 0, Intent(context, StatusWidgetProvider::class.java).setAction(ACTION_REDRAW),
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val at = if (hasWidgets(context)) data.clusters()?.let { WidgetBoard.nextChange(it, now) } else null
        if (at == null) alarms.cancel(redraw) else alarms.setWindow(AlarmManager.RTC, at.toEpochMilli(), ALARM_WINDOW_MS, redraw)
    }

    private fun hasWidgets(context: Context): Boolean {
        val manager = AppWidgetManager.getInstance(context) ?: return false
        return listOf(StatusWidgetProvider::class.java, CompactWidgetProvider::class.java)
            .any { manager.getAppWidgetIds(ComponentName(context, it)).isNotEmpty() }
    }

    /**
     * Nach einer Statusmitteilung den Relay fragen und neu zeichnen, ohne den Aufrufer aufzuhalten. Das übernimmt der eigene
     * Empfänger: Solange er arbeitet (`goAsync`), hält Android den Prozess am Leben, auch wenn die App im Hintergrund ist.
     */
    fun afterPush(context: Context, message: Map<String, String>) {
        val notice = PushNotice.from(message)?.takeIf { !it.status.isNotice } ?: return
        val watch = try {
            (context.applicationContext as? WatchHost)?.watchFeed()?.wantsPush(notice) == true
        } catch (_: Exception) {
            false
        }
        if (!watch && !hasWidgets(context)) return
        val intent = Intent(context, StatusWidgetProvider::class.java).setAction(ACTION_PUSHED)
        (if (watch) PUSH_KEYS + PUSH_DETAILS else PUSH_KEYS).forEach { k -> message[k]?.let { intent.putExtra(k, it) } }
        context.sendBroadcast(intent)
    }

    /** Lesen und Zeichnen unter einem Schloss: Ein langsamer Lauf mit älteren Daten zeichnet nie über einen neueren. */
    @Synchronized
    fun draw(context: Context, data: WidgetData, id: Int) {
        val manager = AppWidgetManager.getInstance(context) ?: return
        val info = manager.getAppWidgetInfo(id) ?: return
        val now = Instant.now()
        val clusters = data.clusters()
        val board = clusters?.let { WidgetBoard.of(it, data.chosen(id), now) }
        val views = if (info.provider.className == CompactWidgetProvider::class.java.name) {
            compact(context, board, now)
        } else {
            val height = manager.getAppWidgetOptions(id).getInt(AppWidgetManager.OPTION_APPWIDGET_MIN_HEIGHT, 110)
            list(context, board, slots(height), now)
        }
        manager.updateAppWidget(id, views)
    }

    fun slots(heightDp: Int): Int = ((heightDp - HEAD_DP) / ROW_DP).coerceIn(1, MAX_ROWS)

    /** [board] `null`: Ablage nicht lesbar. */
    fun list(context: Context, board: WidgetBoard?, slots: Int, now: Instant): RemoteViews {
        val v = RemoteViews(context.packageName, R.layout.widget_status)
        head(context, v, board, now)
        v.removeAllViews(R.id.widget_rows)
        val fit = board?.fitting(slots) ?: WidgetBoard.Fit(emptyList(), 0)
        for (r in fit.rows) {
            val look = Look.of(r.status.light)
            val row = RemoteViews(context.packageName, R.layout.widget_row)
            icon(context, row, R.id.widget_row_icon, look)
            row.setTextViewText(R.id.widget_row_name, r.name)
            row.setTextViewText(R.id.widget_row_state, context.getString(look.label))
            row.setOnClickPendingIntent(R.id.widget_row, open(context, r.id))
            v.addView(R.id.widget_rows, row)
        }
        v.setViewVisibility(R.id.widget_more, if (fit.more > 0) View.VISIBLE else View.GONE)
        if (fit.more > 0) v.setTextViewText(R.id.widget_more, context.getString(SharedR.string.widget_more, fit.more))
        v.setOnClickPendingIntent(android.R.id.background, open(context, null))
        return v
    }

    /** Ohne Clusternamen. */
    fun compact(context: Context, board: WidgetBoard?, now: Instant): RemoteViews {
        val v = RemoteViews(context.packageName, R.layout.widget_compact)
        head(context, v, board, now)
        v.setOnClickPendingIntent(android.R.id.background, open(context, null))
        return v
    }

    private fun head(context: Context, v: RemoteViews, board: WidgetBoard?, now: Instant) {
        val worst = board?.worst
        icon(context, v, R.id.widget_icon, Look.of(worst ?: WidgetLight.STALE))
        v.setTextViewText(
            R.id.widget_title,
            when {
                board == null -> context.getString(R.string.widget_locked)
                worst == null -> context.getString(R.string.widget_empty)
                worst == WidgetLight.GREEN && board.counts().size == 1 -> context.getString(R.string.widget_all_green)
                else -> counts(context, board, 3)
            },
        )
        v.setTextViewText(R.id.widget_stand, if (worst == null) "" else stand(context, board.stand, now))
    }

    fun counts(context: Context, board: WidgetBoard, limit: Int): String =
        board.counts().take(limit).joinToString(" · ") { (l, n) -> "$n ${context.getString(Look.of(l).count)}" }

    /** „Stand 14:32“, an einem anderen Tag mit Datum; ohne Stand „Noch kein Stand“. */
    fun stand(context: Context, at: Instant?, now: Instant, zone: ZoneId = ZoneId.systemDefault()): String {
        at ?: return context.getString(SharedR.string.widget_no_stand)
        val locale = appLocale(context.resources)
        val sameDay = at.atZone(zone).toLocalDate() == now.atZone(zone).toLocalDate()
        val skeleton = (if (sameDay) "" else "dMM") + if (DateFormat.is24HourFormat(context)) "Hm" else "hma"
        val pattern = DateFormat.getBestDateTimePattern(locale, skeleton)
        return context.getString(SharedR.string.widget_stand, DateTimeFormatter.ofPattern(pattern, locale).withZone(zone).format(at))
    }

    private fun icon(context: Context, v: RemoteViews, id: Int, look: Look) {
        v.setImageViewResource(id, look.icon)
        v.setInt(id, "setColorFilter", context.getColor(look.color))
        v.setContentDescription(id, context.getString(look.label))
    }

    /** Öffnet die App, mit [cluster] dessen Seite; App-Sperre wie immer. */
    private fun open(context: Context, cluster: UUID?): PendingIntent {
        val intent = Intent(context, MainActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
            .setIdentifier("widget-${cluster ?: "all"}")
        cluster?.let { intent.putExtra(PushNotifications.EXTRA_CLUSTER, it.toString()) }
        return PendingIntent.getActivity(context, 0, intent, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
    }

    /** Farbe **und** Symbol je Zustand (nie Farbe allein). */
    enum class Look(@DrawableRes val icon: Int, @ColorRes val color: Int, @StringRes val label: Int, @StringRes val count: Int) {
        RED(SharedR.drawable.ic_widget_red, SharedR.color.kp_widget_red, SharedR.string.widget_light_red, R.string.widget_count_red),
        YELLOW(SharedR.drawable.ic_event_warning, SharedR.color.kp_widget_yellow, SharedR.string.widget_light_yellow, R.string.widget_count_yellow),
        UNREACHABLE(SharedR.drawable.ic_event_wifi_off, SharedR.color.kp_widget_grey, SharedR.string.widget_light_unreachable, R.string.widget_count_unreachable),
        STALE(SharedR.drawable.ic_widget_stale, SharedR.color.kp_widget_grey, SharedR.string.widget_light_stale, R.string.widget_count_stale),
        UPDATING(SharedR.drawable.ic_widget_updating, SharedR.color.kp_widget_blue, SharedR.string.widget_light_updating, R.string.widget_count_updating),
        GREEN(SharedR.drawable.ic_widget_green, SharedR.color.kp_widget_green, SharedR.string.widget_light_green, R.string.widget_count_green),
        SLEEPING(SharedR.drawable.ic_widget_sleeping, SharedR.color.kp_widget_sleeping, SharedR.string.widget_light_sleeping, R.string.widget_count_sleeping),
        ;

        companion object {
            fun of(l: WidgetLight): Look = valueOf(l.name)
        }
    }
}
