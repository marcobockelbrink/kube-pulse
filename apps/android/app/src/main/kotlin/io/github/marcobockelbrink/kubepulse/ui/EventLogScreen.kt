package io.github.marcobockelbrink.kubepulse.ui

import androidx.annotation.DrawableRes
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.verticalScroll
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
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalResources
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
import java.time.LocalDate
import java.util.UUID

/** Symbol einer Art (wie iOS `EventText.symbol`, als Material-Symbol). */
@DrawableRes
fun eventSymbol(kind: LogKind): Int = when (kind) {
    LogKind.CLUSTER_ADDED -> R.drawable.ic_event_plus
    LogKind.CLUSTER_REMOVED -> R.drawable.ic_event_minus
    LogKind.DEVICE_ENROLLED, LogKind.DEVICE_RENEWED -> R.drawable.ic_event_phone
    LogKind.LOGIN_REQUIRED -> R.drawable.ic_event_person
    LogKind.NOT_AUTHORIZED -> R.drawable.ic_event_lock
    LogKind.CONNECTION_LOST -> R.drawable.ic_event_wifi_off
    LogKind.CONNECTION_RESTORED -> R.drawable.ic_event_wifi
    LogKind.COLOR_CHANGE, LogKind.AGENT_HISTORY_START -> R.drawable.ic_event_clock
    LogKind.HISTORY_GAP, LogKind.HISTORY_TRUNCATED -> R.drawable.ic_event_clock_alert
    LogKind.NODE_LOST -> R.drawable.ic_event_warning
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
    IconButton(onClick = { shown = true }, modifier = Modifier.size(48.dp)) {
        Icon(Icons.Filled.Info, contentDescription = stringResource(R.string.history_explanation), tint = Kp.colors.secondary)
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
 * Ereignis. [showDay]: Datum mit anzeigen, wenn nicht heute. Für TalkBack ein einziger Eintrag: Cluster, Ereignis, Gründe, Zeit.
 */
@Composable
fun EventRow(entry: LogEntry, now: Instant, style: TimeStyle, clusterName: String? = null, showDay: Boolean = false) {
    val res = LocalResources.current
    val title = eventTitle(res, entry)
    val reasons = eventReasons(res, entry)
    val time = eventTimeText(entry.time, localDate(now, style.zone), style, showDay)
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
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                    Text(
                        clusterName ?: title,
                        Modifier.weight(1f),
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = Kp.colors.text,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    Text(time, style = MaterialTheme.typography.bodySmall.copy(fontFeatureSettings = "tnum"), color = Kp.colors.secondary)
                }
                if (clusterName != null) Text(title, style = MaterialTheme.typography.bodyMedium, color = Kp.colors.text)
                if (reasons.isNotEmpty()) {
                    Text(reasons, style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary, maxLines = 3, overflow = TextOverflow.Ellipsis)
                }
            }
        }
        if (help != null) InfoButton(help)
    }
}

private data class Day(val day: LocalDate, val entries: List<LogEntry>)

/** Einträge (neueste zuerst) nach Kalendertag; die Reihenfolge bleibt. */
private fun days(entries: List<LogEntry>, style: TimeStyle): List<Day> {
    val out = mutableListOf<Day>()
    for (e in entries) {
        val d = e.time.atZone(style.zone).toLocalDate()
        if (out.lastOrNull()?.day == d) out[out.lastIndex] = out.last().copy(entries = out.last().entries + e) else out += Day(d, listOf(e))
    }
    return out
}

/** Name eines Clusters im Verlauf; ein unbekannter (entfernter) heißt „Entfernter Cluster“. */
private fun clusterNameOf(names: Map<UUID, String>, res: android.content.res.Resources, id: UUID) = names[id] ?: res.getString(R.string.history_removed_cluster)

/**
 * Verlauf (iOS `EventLogView`): neueste oben, nach Tagen gruppiert. [only] `null`: alle Cluster (mit dem Namen in jeder Zeile),
 * sonst nur dieser. [entries] sind alle Einträge, neueste zuerst; die Marken „Agent-Verlauf beginnt“ stehen am Ende als Hinweis.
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
    val res = LocalResources.current
    val all = if (only == null) entries else entries.filter { it.clusterId == only }
    val rows = all.filter { it.kind != LogKind.AGENT_HISTORY_START }
    val markers = all.filter { it.kind == LogKind.AGENT_HISTORY_START }
    val today = localDate(now, timeStyle.zone)
    val title = if (only != null && names[only] != null) res.getString(R.string.history_title_cluster, names.getValue(only)) else res.getString(R.string.history_title)
    Column(Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).padding(bottom = 28.dp), verticalArrangement = Arrangement.spacedBy(18.dp)) {
        BackButton(onBack)
        Text(title, fontSize = 34.sp, fontWeight = FontWeight.Bold, color = Kp.colors.text, modifier = Modifier.semantics { heading() })
        if (rows.isEmpty()) KpCard { Text(stringResource(R.string.history_empty), style = MaterialTheme.typography.bodyMedium, color = Kp.colors.secondary) }
        for (day in days(rows, timeStyle)) {
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                SectionTitle(eventDayTitle(res, day.day, today, timeStyle))
                Column(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
                    day.entries.forEachIndexed { i, e ->
                        EventRow(e, now, timeStyle, clusterName = if (only == null) clusterNameOf(names, res, e.clusterId) else null)
                        if (i < day.entries.lastIndex) HorizontalDivider(color = Kp.colors.separator)
                    }
                }
            }
        }
        for (m in markers) {
            val text = agentSinceText(res, m, timeStyle)
            Text(
                if (only == null) "${clusterNameOf(names, res, m.clusterId)}: $text" else text,
                Modifier.padding(horizontal = 4.dp),
                style = MaterialTheme.typography.bodySmall,
                color = Kp.colors.secondary,
            )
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
    val rows = entries.filter { it.kind != LogKind.AGENT_HISTORY_START }
    val marker = entries.firstOrNull { it.kind == LogKind.AGENT_HISTORY_START }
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
                    EventRow(e, now, timeStyle, showDay = true)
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
