package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.ui.draw.clipToBounds
import androidx.compose.ui.unit.Constraints
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.platform.testTag
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.BoxWithConstraints
import android.content.res.Resources
import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material.icons.filled.Settings
import androidx.compose.material.icons.filled.Info
import androidx.compose.material.icons.filled.Warning
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.marcobockelbrink.kubepulse.BuildConfig
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.AgentUpdate
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.CertCheck
import io.github.marcobockelbrink.kubepulse.core.CveCheck
import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import java.time.Instant
import java.util.UUID

/**
 * Startseite (iOS `OverviewView`): großer Kreis mit dem schlimmsten Zustand, ein Satz dazu, je Cluster
 * eine Zeile (schlimmste zuerst). Ohne Cluster die Begrüßung ([WelcomeContent]) mit „Cluster hinzufügen“
 * und „Demo ansehen“. Ziehen verbindet graue Cluster sofort neu.
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun OverviewScreen(
    rows: List<ClusterRow>,
    overall: DisplayLight,
    now: Instant,
    refreshing: Boolean,
    onRefresh: () -> Unit,
    onOpen: (UUID) -> Unit,
    onSettings: () -> Unit,
    onAdd: () -> Unit,
    onStartDemo: () -> Unit,
    isDemo: Boolean = false,
    /** Der Verlauf aller Cluster (neueste zuerst); der Knopf „Verlauf“ zeigt das Alter des neuesten Eintrags. */
    events: List<LogEntry> = emptyList(),
    onHistory: () -> Unit = {},
) {
    val res = LocalResources.current
    PullToRefreshBox(isRefreshing = refreshing, onRefresh = onRefresh, modifier = Modifier.fillMaxSize()) {
        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .readableColumn()
                .padding(horizontal = 20.dp)
                .padding(bottom = 28.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(20.dp),
        ) {
            Header(onSettings, onAdd)
            when (OverviewLayout.light()) {
                LightSize.LARGE -> {
                    BigLight(overall)
                    Headline(res, overall, rows, now)
                }
                // Wenig Höhe (quer): Ampel klein neben dem Satz, die Liste bleibt sichtbar.
                LightSize.SMALL -> Row(Modifier.fillMaxWidth().testTag("overview.smallLight"), verticalAlignment = Alignment.CenterVertically) {
                    BigLight(overall, size = LightSize.SMALL)
                    Spacer(Modifier.size(16.dp))
                    Headline(res, overall, rows, now, alignStart = true)
                }
            }
            if (rows.any { it.state is ClusterState.UpdateRequired }) {
                NoticeBox(stringResource(R.string.update_banner), Kp.colors.warningBackground, Kp.colors.warningText, icon = Icons.Filled.Warning)
            }
            if (rows.any { it.record.needsRenewal(now) }) RenewalBanner()
            Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
                rows.forEach { r -> ClusterLine(res, r, now, isDemo) { onOpen(r.id) } }
            }
            if (rows.isNotEmpty() || events.isNotEmpty()) {
                Box(Modifier.fillMaxWidth()) { HistoryButton(events.firstOrNull { it.kind != LogKind.AGENT_HISTORY_START }, now, onHistory) }
            }
            if (rows.isEmpty()) WelcomeContent(onAdd, onStartDemo)
            Footer()
        }
    }
}

@Composable
private fun Header(onSettings: () -> Unit, onAdd: () -> Unit) {
    Row(Modifier.fillMaxWidth().padding(top = 8.dp), verticalAlignment = Alignment.Bottom) {
        Column(Modifier.weight(1f)) {
            Text(
                "KUBE PULSE",
                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold, letterSpacing = 1.sp),
                color = Kp.colors.secondary,
            )
            Text(stringResource(R.string.overview_title), fontSize = 34.sp, fontWeight = FontWeight.Bold, color = Kp.colors.text)
        }
        CircleIconButton(Icons.Filled.Settings, stringResource(R.string.settings_title), onSettings)
        Spacer(Modifier.size(10.dp))
        CircleIconButton(Icons.Filled.Add, stringResource(R.string.add_title), onAdd)
    }
}

@Composable
private fun Headline(res: Resources, light: DisplayLight, rows: List<ClusterRow>, now: Instant, alignStart: Boolean = false) {
    val align = if (alignStart) TextAlign.Start else TextAlign.Center
    Column(
        Modifier.semantics(mergeDescendants = true) {},
        horizontalAlignment = if (alignStart) Alignment.Start else Alignment.CenterHorizontally,
    ) {
        Text(
            sentence(res, light, rows, now),
            fontSize = if (rows.isEmpty() || light == DisplayLight.GREEN) 30.sp else 24.sp,
            fontWeight = FontWeight.Bold,
            textAlign = align,
            color = Kp.colors.text,
        )
        Spacer(Modifier.size(6.dp))
        Text(subline(res, rows, now), style = MaterialTheme.typography.bodyMedium, textAlign = align, color = Kp.colors.secondary)
    }
}

/** „Alles grün“ bzw. „Produktion: 1 Node nicht bereit“ (schlimmster Cluster). */
private fun sentence(res: Resources, light: DisplayLight, rows: List<ClusterRow>, now: Instant): String {
    val worst = rows.firstOrNull() ?: return res.getString(R.string.overview_no_clusters)
    if (light == DisplayLight.GREEN) return res.getString(R.string.overview_all_green)
    val s = worst.summary(now)
    // Blau: der Satz zum Update („Hetzner Prod: Plattform-Update läuft · 3 von 14 Knoten fertig“).
    val update = s.update.takeIf { light == DisplayLight.UPDATING }
    return unbreakable("${worst.name}: ${if (update != null) platformUpdateHeadline(res, update) else s.reason(res)}")
}

private fun subline(res: Resources, rows: List<ClusterRow>, now: Instant): String {
    if (rows.isEmpty()) return res.getString(R.string.overview_no_clusters_hint)
    // Über alle Cluster in Long gerechnet: riesige Zahlen eines kaputten Agenten laufen nicht über.
    var ready = 0L
    var crashing = 0L
    var stuck = 0L
    var rollouts = 0L
    var others = 0
    for (r in rows) {
        val s = r.summary(now)
        val p = s.pulse
        if (p != null && !s.isStale) {
            ready += p.nodesReady
            crashing += p.crashingCount
            stuck += p.stuckCount
            rollouts += p.rolloutCount
        }
        // Blaue Cluster (Plattform-Update) zählen nicht mit.
        if (s.display > DisplayLight.UPDATING && !s.isSleeping) others++
    }
    val nodes = shownCount(ready)
    val parts = mutableListOf(
        res.getQuantityString(R.plurals.overview_clusters, rows.size, rows.size),
        res.getQuantityString(R.plurals.overview_nodes_ready, nodes, nodes),
        podProblems(res, shownCount(crashing), shownCount(stuck), shownCount(rollouts)) ?: res.getString(R.string.overview_no_crashes),
    )
    if (others > 1) parts += res.getString(R.string.overview_not_green, others)
    return parts.joinToString(" · ")
}

/** Eine Summe als Anzahl für die Anzeige: nie negativ, nie mehr als [Int.MAX_VALUE]. */
private fun shownCount(sum: Long): Int = sum.coerceIn(0L, Int.MAX_VALUE.toLong()).toInt()

/** Eine Cluster-Zeile: Punkt, Name, „6/6 Nodes · vor 5 s“ bzw. Grund ohne Daten. */
@Composable
private fun ClusterLine(res: Resources, r: ClusterRow, now: Instant, isDemo: Boolean, onClick: () -> Unit) {
    val s = r.summary(now)
    val at = s.receivedAt
    val update = s.update.takeIf { s.isUpdating }
    // Blau: nur der Stand, ohne Alter des Pulses („Update läuft · 3 von 14“).
    val detail = when {
        update != null -> unbreakable(platformUpdateRow(res, update))
        at != null && (s.light == Light.GREEN || s.isStale) -> "${s.reason(res)} · ${age(res, at, now)}"
        else -> s.reason(res)
    }
    // Wie iOS (`layoutPriority(1)` am Namen): Name und Symbole bekommen zuerst ihre Breite, zusammen höchstens 60 % des
    // Karteninhalts (Aufteilung darin: [NameWithBadges]). Der Status füllt den Rest und wird gekürzt, der Pfeil bleibt
    // immer. Vorher hatte der Name das Gewicht und wurde zuletzt gemessen: Ein langer
    // Status ließ ihm die Breite 0.
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val groupMax = (maxWidth - 32.dp) * 0.6f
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
            Dot(lightStyle(s).dot)
            NameWithBadges(
                Modifier.widthIn(max = groupMax),
                name = {
                    Text(
                        r.name,
                        fontWeight = FontWeight.SemiBold,
                        color = Kp.colors.text,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                },
            ) {
                val agentVersion = (r.state as? ClusterState.Live)?.pulse?.agentVersion
                if (AgentUpdate.showHint(agentVersion, BuildConfig.VERSION_NAME, isDemo)) {
                    Icon(
                        Icons.Filled.Info,
                        contentDescription = stringResource(R.string.overview_agent_update),
                        tint = Kp.colors.warningText,
                        modifier = Modifier.size(18.dp),
                    )
                }
                // Sicherheitslücken: Schild und Anzahl, gefärbt nach dem höchsten Schweregrad; ändern die Ampel nie.
                s.cve?.badge?.let { CveBadge(res, it) }
                // Zertifikate, die in 30 Tagen oder früher ablaufen: Schlüssel und Anzahl, gefärbt nach der schlimmsten Restlaufzeit.
                s.certs?.badge(now)?.let { CertBadge(res, it) }
            }
            Text(
                detail,
                style = MaterialTheme.typography.bodySmall,
                color = Kp.colors.secondary,
                // Blau: bei Platzmangel lieber zwei Zeilen als „Update läuft ·…“ ohne den Stand.
                maxLines = if (update != null) 2 else 1,
                overflow = TextOverflow.Ellipsis,
                textAlign = TextAlign.End,
                modifier = Modifier.weight(1f),
            )
            Icon(
                Icons.AutoMirrored.Filled.KeyboardArrowRight,
                contentDescription = null,
                tint = Kp.colors.secondary.copy(alpha = 0.6f),
                modifier = Modifier.testTag("kp.overview.arrow"),
            )
        }
    }
}

/**
 * Name und Symbole einer Übersichtszeile: Der Name behält mindestens [nameMin] (oder seine eigene Breite, wenn er
 * kürzer ist), die Symbole bekommen den Rest der Reihe nach; ein Symbol, das nicht ganz passt, wird weggelassen (nie
 * gequetscht). Erst dann bekommt der Name allen übrigen Platz und wird gekürzt. So verdrängt weder ein langer Name die
 * Symbole noch eine große Schrift mit vielen Symbolen den Namen. TalkBack sagt weiter alle Symbole an, auch weggelassene.
 */
@Composable
private fun NameWithBadges(
    modifier: Modifier,
    nameMin: androidx.compose.ui.unit.Dp = 64.dp,
    spacing: androidx.compose.ui.unit.Dp = 12.dp,
    name: @Composable () -> Unit,
    badges: @Composable () -> Unit,
) {
    Layout(
        contents = listOf(name, badges),
        modifier = modifier.clipToBounds(),
    ) { (nameMeasurables, badgeMeasurables), constraints ->
        require(constraints.hasBoundedWidth) { "NameWithBadges braucht eine begrenzte Breite" }
        val gap = spacing.roundToPx()
        val max = constraints.maxWidth
        val nameMeasurable = nameMeasurables.single()
        val reserved = minOf(nameMeasurable.maxIntrinsicWidth(constraints.maxHeight), nameMin.roundToPx(), max)
        var left = max - reserved
        // Nur ganz oder gar nicht: Ein Symbol, das nicht vollständig passt, wird nicht gemessen und nicht gezeigt.
        val shown = badgeMeasurables.mapNotNull { m ->
            val need = m.maxIntrinsicWidth(constraints.maxHeight)
            if (need == 0 || gap + need > left) return@mapNotNull null
            m.measure(Constraints(maxWidth = need, maxHeight = constraints.maxHeight)).also { left -= gap + it.width }
        }
        val namePlaceable = nameMeasurable.measure(Constraints(maxWidth = (left + reserved).coerceIn(0, max), maxHeight = constraints.maxHeight))
        val width = (namePlaceable.width + shown.sumOf { gap + it.width }).coerceAtMost(max)
        val height = (listOf(namePlaceable) + shown).maxOf { it.height }
        layout(width, height) {
            namePlaceable.placeRelative(0, (height - namePlaceable.height) / 2)
            var x = namePlaceable.width
            shown.forEach { p ->
                x += gap
                p.placeRelative(x, (height - p.height) / 2)
                x += p.width
            }
        }
    }
}

/** Schild mit Anzahl (wie iOS `CVEBadge`); TalkBack sagt „2 Sicherheitslücken, höchste: kritisch“. */
@Composable
private fun CveBadge(res: Resources, badge: CveCheck.Badge) {
    val color = cveColor(badge.level)
    val spoken = cveBadge(res, badge)
    Row(
        Modifier.clearAndSetSemantics { contentDescription = spoken },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        Icon(painterResource(R.drawable.ic_shield), contentDescription = null, tint = color, modifier = Modifier.size(14.dp))
        Text("${badge.count}", style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold), color = color, maxLines = 1)
    }
}

/** Schlüssel mit Anzahl (wie iOS `CertBadge`); TalkBack sagt „2 Zertifikate laufen in 30 Tagen oder früher ab“. */
@Composable
private fun CertBadge(res: Resources, badge: CertCheck.Badge) {
    val color = certColor(badge.tone)
    val spoken = certBadge(res, badge.count)
    Row(
        Modifier.clearAndSetSemantics { contentDescription = spoken },
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(3.dp),
    ) {
        Icon(painterResource(R.drawable.ic_key), contentDescription = null, tint = color, modifier = Modifier.size(14.dp))
        Text("${badge.count}", style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold), color = color, maxLines = 1)
    }
}

@Composable
private fun Footer() {
    Row(Modifier.padding(top = 8.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
        Icon(painterResource(R.drawable.ic_eye), contentDescription = null, tint = Kp.colors.secondary, modifier = Modifier.size(16.dp))
        Text(stringResource(R.string.overview_footer), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
    }
}
