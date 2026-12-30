package io.github.marcobockelbrink.kubepulse.ui

import androidx.annotation.DrawableRes
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.filled.Info
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.key
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind
import java.time.Instant
import java.time.ZoneId
import java.time.LocalDate
import java.util.UUID
import io.github.marcobockelbrink.kubepulse.shared.R as SharedR

/** Symbol einer Art (wie iOS `EventText.symbol`, als Material-Symbol). */
@DrawableRes
fun eventSymbol(kind: LogKind): Int = when (kind) {
    LogKind.CLUSTER_ADDED -> R.drawable.ic_event_plus
    LogKind.CLUSTER_REMOVED -> R.drawable.ic_event_minus
    LogKind.DEVICE_ENROLLED, LogKind.DEVICE_RENEWED -> R.drawable.ic_event_phone
    LogKind.LOGIN_REQUIRED -> R.drawable.ic_event_person
    LogKind.NOT_AUTHORIZED -> R.drawable.ic_event_lock
    LogKind.CONNECTION_LOST -> SharedR.drawable.ic_event_wifi_off
    LogKind.CONNECTION_RESTORED -> R.drawable.ic_event_wifi
    LogKind.COLOR_CHANGE, LogKind.AGENT_HISTORY_START -> R.drawable.ic_event_clock
    LogKind.HISTORY_GAP, LogKind.HISTORY_TRUNCATED -> R.drawable.ic_event_clock_alert
    LogKind.NODE_LOST -> SharedR.drawable.ic_event_warning
    LogKind.NODE_REMOVED_AUTOSCALER, LogKind.NODE_REMOVED_MAINTENANCE, LogKind.NODE_REMOVED -> R.drawable.ic_event_minus_circle
    LogKind.NODE_JOINED -> R.drawable.ic_event_plus_circle
    LogKind.NODE_CHANGED -> R.drawable.ic_event_stack
}

/**
 * Punkt eines Eintrags (iOS `EventDot`): Farbwechsel in der neuen Farbe mit dem Symbol der Ampel, App-Ereignisse grau
 * mit eigenem Symbol. Für TalkBack unsichtbar: die Zeile sagt alles in einem Eintrag.
 */
@Composable
private fun EventDot(entry: LogEntry, size: Int = 28) {
    val symbolSize = (size * 0.43f).dp
    Box(Modifier.size(size.dp).clearAndSetSemantics {}, contentAlignment = Alignment.Center) {
        if (entry.kind == LogKind.COLOR_CHANGE) {
            val style = lightStyle(entry.to ?: Light.GREY)
            Box(Modifier.size(size.dp).clip(CircleShape).background(style.core))
            LightSymbol(style, style.symbolColor, symbolSize.value.toInt())
        } else {
            Box(Modifier.size(size.dp).clip(CircleShape).background(Kp.colors.control))
            Icon(painterResource(eventSymbol(entry.kind)), contentDescription = null, tint = Kp.colors.secondary, modifier = Modifier.size(symbolSize))
        }
    }
}

/** ⓘ an einer Zeile: zeigt die Erklärung (iOS: Popover; hier ein Dialog). */
@Composable
private fun InfoButton(text: String) {
    var shown by remember { mutableStateOf(false) }
    // Sichtbar 28 dp (wie der Punkt), die Fläche zum Tippen bleibt 48 dp.
    IconButton(onClick = { shown = true }, modifier = Modifier.size(48.dp)) {
        Icon(Icons.Filled.Info, contentDescription = stringResource(R.string.history_explanation), tint = Kp.colors.secondary, modifier = Modifier.size(28.dp))
    }
    if (shown) {
        AlertDialog(
            onDismissRequest = { shown = false },
            text = { Text(text, style = MaterialTheme.typography.bodyMedium, color = Kp.colors.text) },
            confirmButton = { TextButton(onClick = { shown = false }) { Text(stringResource(R.string.error_ok)) } },
        )
    }
}

/**
 * Zeile eines Eintrags (iOS `EventRow`). Mit [clusterName] (Verlauf aller Cluster) steht der Name oben, sonst das
 * Ereignis. [showDay]: Datum mit anzeigen, wenn nicht [today]. Bekommt nur den heutigen Tag, nicht die Uhrzeit: die Zeile soll
 * nicht jede Sekunde neu gebaut werden. Für TalkBack ein einziger Eintrag: Cluster, Ereignis, Gründe, Zeit.
 */
@Composable
fun EventRow(entry: LogEntry, today: LocalDate?, style: TimeStyle, clusterName: String? = null, showDay: Boolean = false) {
    val res = LocalResources.current
    val title = eventTitle(res, entry)
    val reasons = eventReasons(res, entry)
    val time = eventTimeText(entry.time, today, style, showDay)
    val spoken = listOfNotNull(clusterName, eventSpokenTitle(res, entry), reasons, time).filter { it.isNotEmpty() }.joinToString(", ")
    val help = eventHelp(res, entry)
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
        horizontalArrangement = Arrangement.spacedBy(12.dp),
        verticalAlignment = Alignment.Top,
    ) {
        Row(
            Modifier.weight(1f).clearAndSetSemantics { contentDescription = spoken },
            horizontalArrangement = Arrangement.spacedBy(12.dp),
            verticalAlignment = Alignment.Top,
        ) {
            EventDot(entry)
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Text(
                        clusterName ?: title,
                        Modifier.weight(1f).alignByBaseline(),
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = Kp.colors.text,
                        maxLines = if (clusterName != null) 1 else Int.MAX_VALUE, // das Ereignis bricht um, nur der Name wird gekürzt
                        overflow = TextOverflow.Ellipsis,
                    )
                    Text(time, Modifier.alignByBaseline(), style = MaterialTheme.typography.bodySmall.copy(fontFeatureSettings = "tnum"), color = Kp.colors.secondary)
                }
                if (clusterName != null) Text(title, style = MaterialTheme.typography.bodyMedium, color = Kp.colors.text)
                if (reasons.isNotEmpty()) {
                    Text(reasons, style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary, maxLines = 3, overflow = TextOverflow.Ellipsis) // Mitte (wie iOS) kürzt Android nur einzeilig
                }
            }
        }
        if (help != null) InfoButton(help)
    }
}

private data class Day(val day: LocalDate, val entries: List<LogEntry>)

/** Einträge (neueste zuerst) nach Kalendertag; die Reihenfolge bleibt. Linear: je Tag eine Liste, die nur wächst. */
private fun days(entries: List<LogEntry>, zone: ZoneId): List<Day> {
    val out = mutableListOf<Day>()
    var current: MutableList<LogEntry>? = null
    var currentDay: LocalDate? = null
    for (e in entries) {
        val d = e.time.atZone(zone).toLocalDate()
        if (d != currentDay) {
            current = mutableListOf()
            currentDay = d
            out += Day(d, current)
        }
        current!!.add(e)
    }
    return out
}

/** Name eines Clusters im Verlauf; ein unbekannter (entfernter) heißt „Entfernter Cluster“. */
private fun clusterNameOf(names: Map<UUID, String>, res: android.content.res.Resources, id: UUID) = names[id] ?: res.getString(R.string.history_removed_cluster)

/** Der heutige Tag, nur neu, wenn der Tag wechselt (nicht mit jeder Sekunde der Uhr), damit Zeilen nicht neu gebaut werden. */
@Composable
internal fun rememberToday(now: Instant, zone: ZoneId): LocalDate? {
    val today = localDate(now, zone)
    val key = today?.toEpochDay()
    return remember(key, zone) { today }
}

private fun entryKey(e: LogEntry) = "${e.clusterId}/${e.id}"

/**
 * Verlauf (iOS `EventLogView`): neueste oben, nach Tagen gruppiert. [only] `null`: alle Cluster (mit dem Namen in jeder Zeile),
 * sonst nur dieser. [entries] sind alle Einträge, neueste zuerst; die Marken „Agent-Verlauf beginnt“ stehen am Ende als Hinweis.
 * Nimmt [now] nur, um den heutigen Tag zu bestimmen; die Liste darunter bekommt keine Uhrzeit und wird nicht jede Sekunde neu gebaut.
 */
@Composable
fun EventLogScreen(
    entries: List<LogEntry>,
    names: Map<UUID, String>,
    only: UUID?,
    now: Instant,
    timeStyle: TimeStyle,
    onBack: () -> Unit,
) {
    EventLogList(entries, names, only, rememberToday(now, timeStyle.zone), timeStyle, onBack)
}

@Composable
private fun EventLogList(
    entries: List<LogEntry>,
    names: Map<UUID, String>,
    only: UUID?,
    today: LocalDate?,
    timeStyle: TimeStyle,
    onBack: () -> Unit,
) {
    val res = LocalResources.current
    val all = remember(entries, only) { if (only == null) entries else entries.filter { it.clusterId == only } }
    val rows = remember(all) { all.filter { it.kind != LogKind.AGENT_HISTORY_START } }
    val markers = remember(all) { all.filter { it.kind == LogKind.AGENT_HISTORY_START } }
    val days = remember(rows, timeStyle.zone) { days(rows, timeStyle.zone) }
    val title = if (only != null && names[only] != null) res.getString(R.string.history_title_cluster, names.getValue(only)) else res.getString(R.string.history_title)
    val top = RoundedCornerShape(topStart = 18.dp, topEnd = 18.dp)
    val bottom = RoundedCornerShape(bottomStart = 18.dp, bottomEnd = 18.dp)
    // Rand aus der tatsächlichen Breite (nach Systemleisten), wie `readableColumn()`; Scrollen bleibt am Rand möglich.
    BoxWithConstraints(Modifier.fillMaxSize()) {
        val side = (20 + ReadableColumn.marginDp(maxWidth.value.toInt())).dp
        LazyColumn(Modifier.fillMaxSize().testTag("eventLog"), contentPadding = PaddingValues(start = side, end = side, bottom = 28.dp)) {
            item(key = "back") { BackButton(onBack) }
            item(key = "title") {
                Text(
                    title,
                    Modifier.padding(bottom = 18.dp).semantics { heading() },
                    fontSize = 34.sp,
                    fontWeight = FontWeight.Bold,
                    color = Kp.colors.text,
                )
            }
            if (rows.isEmpty()) {
                item(key = "empty") {
                    KpCard { Text(stringResource(R.string.history_empty), style = MaterialTheme.typography.bodyMedium, color = Kp.colors.secondary) }
                }
            }
            for (day in days) {
                item(key = "day/${day.day.toEpochDay()}") {
                    SectionTitle(eventDayTitle(res, day.day, today, timeStyle), Modifier.padding(bottom = 10.dp))
                }
                // Je Eintrag ein eigener Lazy-Eintrag; die Karte entsteht aus den Rundungen der ersten und der letzten Zeile.
                itemsIndexed(day.entries, key = { _, e -> entryKey(e) }) { i, e ->
                    val first = i == 0
                    val last = i == day.entries.lastIndex
                    val shape = when {
                        first && last -> CardShape
                        first -> top
                        last -> bottom
                        else -> RoundedCornerShape(0.dp)
                    }
                    Column(Modifier.padding(bottom = if (last) 18.dp else 0.dp)) {
                        Column(Modifier.fillMaxWidth().clip(shape).background(Kp.colors.card)) {
                            EventRow(e, today, timeStyle, clusterName = if (only == null) clusterNameOf(names, res, e.clusterId) else null)
                            if (!last) HorizontalDivider(color = Kp.colors.separator)
                        }
                    }
                }
            }
            itemsIndexed(markers, key = { _, m -> "marker/${entryKey(m)}" }) { _, m ->
                val text = agentSinceText(res, m, timeStyle)
                Text(
                    if (only == null) "${clusterNameOf(names, res, m.clusterId)}: $text" else text,
                    Modifier.padding(horizontal = 4.dp, vertical = 4.dp),
                    style = MaterialTheme.typography.bodySmall,
                    color = Kp.colors.secondary,
                )
            }
        }
    }
}

/** Knopf „Verlauf“ unter den Clustern, mit dem Alter des neuesten Eintrags (iOS `HistoryButton`). */
@Composable
fun HistoryButton(latest: LogEntry?, now: Instant, onClick: () -> Unit) {
    val res = LocalResources.current
    Row(
        Modifier
            .fillMaxWidth()
            .clip(CardShape)
            .background(Kp.colors.card)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 16.dp, vertical = 14.dp)
            .semantics(mergeDescendants = true) {},
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Icon(painterResource(R.drawable.ic_event_history), contentDescription = null, tint = Kp.colors.secondary, modifier = Modifier.size(22.dp))
        Text(stringResource(R.string.history_title), Modifier.weight(1f), fontWeight = FontWeight.SemiBold, color = Kp.colors.text)
        if (latest != null) {
            Text(age(res, latest.time, now), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary, maxLines = 1)
        }
        Icon(Icons.AutoMirrored.Filled.KeyboardArrowRight, contentDescription = null, tint = Kp.colors.secondary.copy(alpha = 0.6f))
    }
}

/** Anzahl der letzten Einträge im Detail. */
const val HISTORY_PREVIEW_LIMIT = 5

/** Abschnitt „Verlauf“ im Detail: die letzten Einträge und „Alle anzeigen“ (iOS `ClusterHistorySection`). [entries]: Einträge dieses Clusters. */
@Composable
fun ClusterHistorySection(entries: List<LogEntry>, now: Instant, timeStyle: TimeStyle, onShowAll: () -> Unit) {
    val today = rememberToday(now, timeStyle.zone)
    val rows = remember(entries) { entries.filter { it.kind != LogKind.AGENT_HISTORY_START } }
    val marker = remember(entries) { entries.firstOrNull { it.kind == LogKind.AGENT_HISTORY_START } }
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        SectionTitle(stringResource(R.string.history_title))
        Column(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
            if (rows.isEmpty()) {
                Text(
                    stringResource(R.string.history_empty),
                    Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 14.dp),
                    style = MaterialTheme.typography.bodyMedium,
                    color = Kp.colors.secondary,
                )
            } else {
                val shown = rows.take(HISTORY_PREVIEW_LIMIT)
                shown.forEachIndexed { i, e ->
                    key(entryKey(e)) { EventRow(e, today, timeStyle, showDay = true) }
                    if (i < shown.lastIndex || rows.size > HISTORY_PREVIEW_LIMIT) HorizontalDivider(color = Kp.colors.separator)
                }
                if (rows.size > HISTORY_PREVIEW_LIMIT) {
                    Row(
                        Modifier.fillMaxWidth().heightIn(min = 48.dp).clickable(role = Role.Button, onClick = onShowAll).padding(horizontal = 16.dp, vertical = 14.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Text(stringResource(R.string.history_show_all), Modifier.weight(1f), fontWeight = FontWeight.SemiBold, color = Kp.colors.accent)
                        Icon(Icons.AutoMirrored.Filled.KeyboardArrowRight, contentDescription = null, tint = Kp.colors.secondary.copy(alpha = 0.6f))
                    }
                }
            }
        }
        if (marker != null) {
            Text(
                agentSinceText(LocalResources.current, marker, timeStyle),
                Modifier.padding(horizontal = 4.dp),
                style = MaterialTheme.typography.bodySmall,
                color = Kp.colors.secondary,
            )
        }
    }
}
