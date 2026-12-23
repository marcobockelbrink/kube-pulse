package io.github.marcobockelbrink.kubepulse.ui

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
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.Info
import androidx.compose.material.icons.filled.Warning
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.ExperimentalMaterial3Api
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.material3.pulltorefresh.PullToRefreshBox
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.compose.LifecycleResumeEffect
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.ClusterInfo
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.CertCheck
import io.github.marcobockelbrink.kubepulse.core.CertEntry
import io.github.marcobockelbrink.kubepulse.core.CertTone
import io.github.marcobockelbrink.kubepulse.core.CveCheck
import io.github.marcobockelbrink.kubepulse.core.CveState
import io.github.marcobockelbrink.kubepulse.core.Vulnerability
import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.PlatformUpdate
import io.github.marcobockelbrink.kubepulse.core.NodeNotice
import io.github.marcobockelbrink.kubepulse.core.NodeState
import io.github.marcobockelbrink.kubepulse.core.NotReadyNode
import io.github.marcobockelbrink.kubepulse.core.ProblemGroup
import io.github.marcobockelbrink.kubepulse.core.ProblemPod
import io.github.marcobockelbrink.kubepulse.core.StuckRollout
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import java.time.Duration
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle

/**
 * Detail eines Clusters (iOS `ClusterDetailView`): Farbe und Zahlen, Erklärung ohne Daten (inkl. App- bzw.
 * Agent-Update), Auslastung als Tachos ([LoadGauges]), nicht bereite Nodes und Hinweise an Nodes,
 * hängende Rollouts, abstürzende und hängende Pods je Namespace, Auslastung je Node ([NodeLoad]), Versionen im Cluster
 * ([Versions]), Sicherheitslücken, letzter Puls, angemeldet als, Gerät gültig bis.
 * In der Demo gibt es nichts zu erneuern oder zu entfernen. [timeStyle] legt fest, wie Uhrzeiten geschrieben
 * werden; ohne Angabe gilt, was das Gerät sagt ([rememberTimeStyle]).
 */
@OptIn(ExperimentalMaterial3Api::class)
@Composable
fun ClusterDetail(
    row: ClusterRow,
    now: Instant,
    isDemo: Boolean,
    busy: Boolean,
    onBack: () -> Unit,
    onRenew: () -> Unit,
    onRemove: () -> Unit,
    refreshing: Boolean = false,
    onRefresh: () -> Unit = {},
    /** Eingeladener Cluster mit entzogenem oder abgelaufenem Zugang: nur eine neue Einladung hilft. */
    needsNewInvitation: Boolean = false,
    onScanNewInvitation: () -> Unit = {},
    timeStyle: TimeStyle? = null,
    /** Der Verlauf dieses Clusters (neueste zuerst): die letzten Einträge und „Alle anzeigen“. */
    events: List<LogEntry> = emptyList(),
    onShowAllEvents: () -> Unit = {},
) {
    val res = LocalResources.current
    val time = timeStyle ?: rememberTimeStyle()
    val s = row.summary(now)
    var confirmRemove by remember { mutableStateOf(false) }
    PullToRefreshBox(isRefreshing = refreshing, onRefresh = onRefresh, modifier = Modifier.fillMaxSize()) {
        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .readableColumn()
                .padding(horizontal = 20.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(18.dp),
        ) {
            BackButton(onBack)
            Header(res, row, s)
            // Direkt unter dem Kopf, auch bei Rot; die Listen darunter bleiben, wie sie sind.
            s.update?.let { PlatformUpdateCard(res, it, now, time) }
            val invite = row.record.config.isInvite
            // Eingeladen: nie anmelden (verlängert selbst); entzogen oder abgelaufen → neue Einladung scannen.
            if (!isDemo && !invite && (row.record.needsRenewal(now) || s.state == ClusterState.LoginRequired || s.state == ClusterState.DeviceExpired)) {
                Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                    RenewalBanner()
                    PrimaryButton(stringResource(R.string.detail_renew), onRenew, enabled = !busy)
                }
            }
            if (!isDemo && invite && needsNewInvitation) {
                PrimaryButton(stringResource(R.string.detail_scan_new_invitation), onScanNewInvitation, enabled = !busy)
            }
            s.note(res)?.let { note ->
                KpCard {
                    Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                        Icon(Icons.Filled.Info, contentDescription = null, tint = Kp.colors.secondary)
                        Text(note, style = MaterialTheme.typography.bodyMedium, color = Kp.colors.secondary)
                    }
                }
            }
            if (s.state is ClusterState.UpdateRequired) {
                val context = LocalContext.current
                PrimaryButton(stringResource(R.string.update_open_store), { openPlayStore(context) })
            }
            if (s.pulse != null) {
                LoadGauges(res, s.pulse, s.isStale)
                Nodes(res, s, now)
                // Über den Pods: crashende Pods eines Rollouts verweisen auf ihn.
                if (s.showsRollouts) Rollouts(res, s, localDate(now, time.zone), time)
                Pods(res, s, localDate(now, time.zone), time)
                NodeLoad(res, s.pulse, s.isStale)
                s.clusterInfo?.let { Versions(res, it, now) }
                s.cve?.let { Vulnerabilities(res, it, now) }
                if (s.showsCerts) s.certs?.let { Certificates(res, it, now) }
            }
            ClusterHistorySection(events, now, time, onShowAllEvents)
            Info(res, row, s, now)
            if (!isDemo) {
                TextButton(
                    onClick = { confirmRemove = true },
                    enabled = !busy,
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 50.dp)
                        .clip(RoundedCornerShape(16.dp))
                        .background(Kp.colors.card),
                ) {
                    Text(stringResource(R.string.detail_remove), color = Kp.colors.error, fontWeight = FontWeight.SemiBold)
                }
            }
        }
    }
    if (confirmRemove) {
        RemoveDialog(onConfirm = {
            confirmRemove = false
            onRemove()
        }, onDismiss = { confirmRemove = false })
    }
}

/**
 * Wie das Gerät Uhrzeiten schreibt. Die Seite wird jede Sekunde neu gezeichnet; gelesen wird die Einstellung
 * nur, wenn sich etwas ändern kann: neue Konfiguration (Sprache), Rückkehr in die App (12-/24-Stunden-Format
 * wird in den Systemeinstellungen umgestellt) oder eine andere Zeitzone.
 */
@Composable
fun rememberTimeStyle(): TimeStyle {
    val context = LocalContext.current
    val configuration = LocalConfiguration.current
    var resumes by remember { mutableIntStateOf(0) }
    LifecycleResumeEffect(Unit) {
        resumes++
        onPauseOrDispose {}
    }
    val zone = ZoneId.systemDefault()
    return remember(context, configuration, resumes, zone) { TimeStyle.of(context, zone) }
}

/** Bestätigung vor dem Entfernen (Detail und Cluster-Einstellungen). */
@Composable
fun RemoveDialog(onConfirm: () -> Unit, onDismiss: () -> Unit) {
    AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(stringResource(R.string.detail_remove_confirm)) },
        text = { Text(stringResource(R.string.detail_remove_message)) },
        confirmButton = { TextButton(onClick = onConfirm) { Text(stringResource(R.string.detail_remove), color = Kp.colors.error) } },
        dismissButton = { TextButton(onClick = onDismiss) { Text(stringResource(R.string.detail_remove_cancel)) } },
    )
}

@Composable
private fun Header(res: Resources, row: ClusterRow, s: ClusterSummary) {
    val style = lightStyle(s)
    val red = s.light == Light.RED
    Column(
        Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(24.dp))
            .background(style.headerBackground)
            .padding(20.dp),
        verticalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
            Box(
                Modifier.size(52.dp).clip(CircleShape).background(if (red) Color.White.copy(alpha = 0.18f) else style.core),
                contentAlignment = Alignment.Center,
            ) {
                LightSymbol(style, if (red) Color.White else style.symbolColor, 24)
            }
            val update = s.update.takeIf { s.isUpdating }
            // Blau: vorgelesen mit Komma statt Mittelpunkt („Produktion, Plattform-Update läuft, 3 von 14 Knoten fertig“).
            val spoken = update?.let { "${row.name}, ${platformUpdateSpoken(res, it)}" }
            Column(if (spoken != null) Modifier.clearAndSetSemantics { contentDescription = spoken } else Modifier.semantics(mergeDescendants = true) {}) {
                Text(row.name, fontSize = 28.sp, fontWeight = FontWeight.Bold, color = style.headerText, maxLines = 2, overflow = TextOverflow.Ellipsis)
                if (update != null) {
                    // Blau: statt „Grün · …“ der Satz zum Update.
                    Text(
                        unbreakable(platformUpdateHeadline(res, update)),
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = style.headerSecondary,
                    )
                } else {
                    Text(
                        // „Schläft bis …“, „Abgemeldet seit …“ stehen für sich, ohne „Grau“.
                        if (s.silence != null) s.reason(res).replaceFirstChar { it.uppercase() } else "${lightName(res, s.light)} · ${s.reason(res)}",
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = style.headerSecondary,
                    )
                }
            }
        }
        s.pulse?.let { p ->
            // Mit hängenden Pods zählt die dritte Kachel alle Pods mit Problemen; sonst wie bisher die crashenden.
            val problems = p.problemCount
            val label = if (p.stuckCount > 0) R.string.detail_pods_problems else R.string.detail_pods_crashing
            val nodesLabel = stringResource(R.string.detail_nodes_ready)
            val podsLabel = stringResource(R.string.detail_pods_running)
            val problemsLabel = stringResource(label)
            // Bei sehr großer Schrift untereinander, sonst bricht „13/14“ mitten in der Zahl um (wie iOS).
            if (LocalDensity.current.fontScale > 1.3f) {
                Column(Modifier.alpha(if (s.isStale) 0.55f else 1f), verticalArrangement = Arrangement.spacedBy(8.dp)) {
                    Tile(Modifier.fillMaxWidth(), "${p.nodesReady}/${p.nodesTotal}", nodesLabel, style)
                    Tile(Modifier.fillMaxWidth(), "${p.podsRunning}", podsLabel, style)
                    Tile(Modifier.fillMaxWidth(), "$problems", problemsLabel, style, if (problems > 0) style.headerSecondary else null)
                }
            } else {
                Row(Modifier.alpha(if (s.isStale) 0.55f else 1f), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    Tile(Modifier.weight(1f), "${p.nodesReady}/${p.nodesTotal}", nodesLabel, style)
                    Tile(Modifier.weight(1f), "${p.podsRunning}", podsLabel, style)
                    Tile(Modifier.weight(1f), "$problems", problemsLabel, style, if (problems > 0) style.headerSecondary else null)
                }
            }
        }
    }
}

@Composable
private fun Tile(modifier: Modifier, value: String, label: String, style: LightStyle, highlight: Color? = null) {
    Column(
        modifier
            .clip(RoundedCornerShape(14.dp))
            .background(style.tileBackground)
            .padding(horizontal = 12.dp, vertical = 10.dp)
            .semantics(mergeDescendants = true) {},
    ) {
        Text(value, fontSize = 20.sp, fontWeight = FontWeight.Bold, color = highlight ?: style.headerText)
        Text(label, style = MaterialTheme.typography.labelSmall, color = style.headerText.copy(alpha = 0.85f))
    }
}

@Composable
private fun Nodes(res: Resources, s: ClusterSummary, now: Instant) {
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        SectionTitle(stringResource(R.string.detail_nodes))
        val nodes = s.pulse?.notReadyNodes.orEmpty()
        if (nodes.isEmpty() && s.hiddenNotReadyNodes == 0) {
            OkRow(stringResource(R.string.detail_all_nodes_ready))
        } else {
            Column(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
                nodes.forEachIndexed { i, n ->
                    NodeRow(res, n, now)
                    if (i < nodes.size - 1 || s.hiddenNotReadyNodes > 0) HorizontalDivider(color = Kp.colors.separator)
                }
                if (s.hiddenNotReadyNodes > 0) MoreRow(res.getString(R.string.detail_more_nodes, s.hiddenNotReadyNodes))
            }
        }
        // Hinweise (Druck, gesperrt) ändern die Ampel nicht und stehen deshalb für sich.
        val notices = s.pulse?.nodeNotices.orEmpty()
        if (notices.isNotEmpty() || s.hiddenNodeNotices > 0) {
            Column(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
                notices.forEachIndexed { i, n ->
                    NoticeRow(res, n)
                    if (i < notices.size - 1 || s.hiddenNodeNotices > 0) HorizontalDivider(color = Kp.colors.separator)
                }
                if (s.hiddenNodeNotices > 0) MoreRow(res.getString(R.string.detail_more_nodes, s.hiddenNodeNotices))
            }
        }
    }
}

@Composable
private fun NodeRow(res: Resources, n: NotReadyNode, now: Instant) {
    // Nur „nicht bereit“ ist rot; „tritt bei“ und „in Wartung“ sind grau (die Ampel bleibt, wie sie ist).
    val red = if (n.state == NodeState.NOT_READY) lightStyle(Light.RED).dot else Kp.colors.secondary
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 14.dp).semantics(mergeDescendants = true) {},
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Dot(red)
        Column(Modifier.weight(1f)) {
            Text(shownName(n.name), fontFamily = FontFamily.Monospace, fontWeight = FontWeight.Medium, color = Kp.colors.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (n.reason.isNotEmpty()) Text(n.reason, style = MaterialTheme.typography.labelSmall, color = Kp.colors.secondary, maxLines = 1)
        }
        Text(
            nodeStateText(res, n, now),
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold),
            color = red,
        )
    }
}

/** Node mit Hinweis: Name, darunter „Speicher knapp, gesperrt“. */
@Composable
private fun NoticeRow(res: Resources, n: NodeNotice) {
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 14.dp).semantics(mergeDescendants = true) {},
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Dot(lightStyle(Light.YELLOW).dot)
        Column(Modifier.weight(1f)) {
            Text(shownName(n.name), fontFamily = FontFamily.Monospace, fontWeight = FontWeight.Medium, color = Kp.colors.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
            val texts = noticeTexts(res, n)
            if (texts.isNotEmpty()) Text(texts.joinToString(NOTICE_SEPARATOR), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
        }
    }
}

/** Hängende Rollouts (der am längsten hängende zuerst), darunter „+N weitere“; nur, wenn einer hängt. */
@Composable
private fun Rollouts(res: Resources, s: ClusterSummary, today: LocalDate?, time: TimeStyle) {
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        SectionTitle(stringResource(R.string.detail_rollouts))
        val rollouts = s.pulse?.stuckRollouts.orEmpty()
        Column(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
            rollouts.forEachIndexed { i, r ->
                RolloutRow(res, r, today, time)
                if (i < rollouts.size - 1 || s.hiddenRollouts > 0) HorizontalDivider(color = Kp.colors.separator)
            }
            if (s.hiddenRollouts > 0) MoreRow(res.getString(R.string.detail_more_crashing, s.hiddenRollouts))
        }
    }
}

/** Ein hängender Rollout: Name und Art, darunter der Grund, dann Namespace und seit wann. Texte schon gesäubert. */
@Composable
private fun RolloutRow(res: Resources, r: StuckRollout, today: LocalDate?, time: TimeStyle) {
    val text = remember(res, r) { rolloutText(res, r) }
    val place = remember(res, r, today, time) {
        listOfNotNull(shownName(r.namespace), r.since?.let { sinceText(res, it, today, time) }).joinToString(SEPARATOR)
    }
    Column(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp).semantics(mergeDescendants = true) {},
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(
                shownName(r.name),
                Modifier.weight(1f),
                fontFamily = FontFamily.Monospace,
                fontWeight = FontWeight.Medium,
                color = Kp.colors.text,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (r.kind.isNotEmpty()) {
                Text(r.kind, style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold), color = Kp.colors.warningText, maxLines = 1)
            }
        }
        Text(text, style = MaterialTheme.typography.bodySmall, color = Kp.colors.text)
        Text(place, style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary, maxLines = 1, overflow = TextOverflow.Ellipsis)
    }
}

/**
 * Abstürzende und hängende Pods je Namespace. Ohne hängende Pods (ältere Agenten) heißt der Abschnitt
 * weiter „Crashende Pods“.
 */
@Composable
private fun Pods(res: Resources, s: ClusterSummary, today: LocalDate?, time: TimeStyle) {
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        SectionTitle(stringResource(if (s.hasStuckPods) R.string.detail_problem_pods else R.string.detail_crashing_pods))
        // Derselbe Puls ergibt dieselben Gruppen: nicht jede Sekunde neu sortieren.
        val pulse = s.pulse
        val groups = remember(pulse) { pulse?.problemGroups().orEmpty() }
        if (groups.isEmpty() && s.hiddenProblemPods == 0) {
            OkRow(stringResource(R.string.detail_no_crashing_pods))
        } else {
            groups.forEach { g -> key(g.namespace) { NamespaceCard(res, g, today, time) } }
            if (s.hiddenProblemPods > 0) {
                Box(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
                    MoreRow(res.getString(R.string.detail_more_crashing, s.hiddenProblemPods))
                }
            }
        }
    }
}

/** Ein Namespace: Kopf mit Name und Anzahl, darunter je Pod eine Zeile. */
@Composable
private fun NamespaceCard(res: Resources, group: ProblemGroup, today: LocalDate?, time: TimeStyle) {
    Column(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
        val namespace = shownName(group.namespace)
        val spoken = res.getQuantityString(R.plurals.detail_namespace_problems, group.pods.size, namespace, group.pods.size)
        Row(
            Modifier
                .fillMaxWidth()
                .padding(start = 16.dp, end = 16.dp, top = 14.dp, bottom = 10.dp)
                .clearAndSetSemantics {
                    heading()
                    contentDescription = spoken
                },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Text(namespace, Modifier.weight(1f), fontWeight = FontWeight.SemiBold, color = Kp.colors.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
            Text("${group.pods.size}", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold), color = Kp.colors.secondary)
        }
        group.pods.forEach { pod ->
            HorizontalDivider(color = Kp.colors.separator)
            key(pod is ProblemPod.Stuck, pod.name) { ProblemRow(res, pod, today, time) }
        }
    }
}

/** Texte einer Pod-Zeile: Art, zweite Zeile, und was erst nach dem Antippen erscheint. */
internal class ProblemTexts(val kind: String, val line: String, val more: List<String>)

private const val SEPARATOR = " · "

internal fun problemTexts(res: Resources, pod: ProblemPod, now: Instant, time: TimeStyle): ProblemTexts =
    problemTexts(res, pod, localDate(now, time.zone), time)

/** Die Texte hängen von der Uhrzeit nur über den heutigen Kalendertag [today] ab („seit 12:31“ oder mit Datum). */
internal fun problemTexts(res: Resources, pod: ProblemPod, today: LocalDate?, time: TimeStyle): ProblemTexts {
    fun since(at: Instant?) = at?.let { sinceText(res, it, today, time) }
    fun container(name: String) = name.takeIf { it.isNotEmpty() }?.let { res.getString(R.string.detail_container, it) }
    fun image(name: String) = name.takeIf { it.isNotEmpty() }?.let { res.getString(R.string.detail_image, it) }
    fun lines(vararg parts: List<String?>) = parts.map { it.filterNotNull().joinToString(SEPARATOR) }.filter { it.isNotEmpty() }
    return when (pod) {
        is ProblemPod.Crashing -> pod.pod.let { p ->
            ProblemTexts(
                kind = res.getString(R.string.detail_pod_crashing),
                line = listOfNotNull(
                    p.reason.takeIf { it.isNotEmpty() },
                    p.exitCode?.let { res.getString(R.string.detail_exit_code, it) },
                    res.getQuantityString(R.plurals.detail_restarts, p.restarts, p.restarts),
                    p.rollout.takeIf { it.isNotEmpty() }?.let { res.getString(R.string.rollout_part_of, it) },
                ).joinToString(SEPARATOR),
                more = lines(listOf(container(p.container), since(p.since)), listOf(image(p.image))),
            )
        }
        is ProblemPod.Stuck -> pod.pod.let { p ->
            ProblemTexts(
                kind = res.getString(R.string.detail_pod_stuck),
                line = listOfNotNull(stuckReason(res, p.reason).takeIf { it.isNotEmpty() }, since(p.since)).joinToString(SEPARATOR),
                more = lines(listOf(container(p.container)), listOf(image(p.image))),
            )
        }
    }
}

/**
 * Ein Pod mit Problem: Name und Art („stürzt ab“ / „hängt“), darunter Grund und Zahlen. Antippen zeigt
 * Container und Image; ohne solche Angaben ist die Zeile nicht antippbar. Aufgeklappt bleibt sie auch nach
 * dem Drehen des Geräts.
 */
@Composable
private fun ProblemRow(res: Resources, pod: ProblemPod, today: LocalDate?, time: TimeStyle) {
    // Die Seite wird jede Sekunde neu gezeichnet; formatiert wird nur, wenn sich Pod, Tag, Sprache oder Zeitformat ändern.
    val texts = remember(res, pod, today, time) { problemTexts(res, pod, today, time) }
    // Der Platz der Zeile ist durch key(Namespace) und key(Art, Name) bestimmt; daran hängt auch der gesicherte Zustand.
    var expanded by rememberSaveable(pod.namespace, pod.name, pod is ProblemPod.Stuck) { mutableStateOf(false) }
    val toggle = if (texts.more.isEmpty()) {
        Modifier
    } else {
        Modifier.clickable(
            role = Role.Button,
            onClickLabel = stringResource(if (expanded) R.string.detail_hide_details else R.string.detail_show_details),
        ) { expanded = !expanded }
    }
    Column(
        Modifier
            .fillMaxWidth()
            .then(toggle)
            .padding(horizontal = 16.dp, vertical = 12.dp)
            .semantics(mergeDescendants = true) {},
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(
                shownName(pod.name),
                Modifier.weight(1f),
                fontFamily = FontFamily.Monospace,
                fontWeight = FontWeight.Medium,
                color = Kp.colors.text,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(texts.kind, style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold), color = Kp.colors.warningText)
        }
        if (texts.line.isNotEmpty()) Text(texts.line, style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
        if (expanded) {
            texts.more.forEach { Text(it, style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary) }
        }
    }
}

/**
 * Offene CVEs im Kubernetes-Kern (vom Agenten abgeglichen; wie iOS): „Stand: vor …“ (älter als 24 h gelb mit
 * Warnsymbol), je Fund ID, Stufe, Komponente, Versionen und Fix, Managed-Hinweis, „Details“ nur bei geprüftem
 * https-Link; „+N weitere“; Hinweise ohne Liste. Ändern die Farbe nie.
 */
@Composable
private fun Vulnerabilities(res: Resources, cve: CveCheck, now: Instant) {
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            SectionTitle(stringResource(R.string.cve_title), Modifier.weight(1f))
            val at = cve.listTime
            if (cve.state == CveState.OK && at != null) {
                val stale = cve.isStale(now)
                val text = res.getString(R.string.cve_as_of, age(res, at, now))
                val spoken = if (stale) text + ", " + res.getString(R.string.cve_stale_hint) else text
                val color = if (stale) Kp.colors.warningText else Kp.colors.secondary
                Row(
                    Modifier.clearAndSetSemantics { contentDescription = spoken },
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(4.dp),
                ) {
                    // Veraltet: Stand in Gelb, damit niemand einer alten Lage traut.
                    if (stale) Icon(Icons.Filled.Warning, contentDescription = null, tint = color, modifier = Modifier.size(14.dp))
                    Text(
                        text,
                        style = MaterialTheme.typography.bodySmall.copy(fontWeight = if (stale) FontWeight.SemiBold else FontWeight.Normal),
                        color = color,
                    )
                }
            }
        }
        when (cve.state) {
            CveState.AGENT_TOO_OLD -> CveNote(stringResource(R.string.cve_agent_too_old))
            CveState.NO_PUSH -> CveNote(stringResource(R.string.cve_no_push))
            CveState.PENDING -> CveNote(stringResource(R.string.cve_pending))
            CveState.OK -> if (cve.total == 0) {
                OkRow(stringResource(R.string.cve_none))
            } else {
                Column(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
                    cve.vulnerabilities.forEachIndexed { i, v ->
                        VulnerabilityRow(res, v)
                        if (i < cve.vulnerabilities.size - 1 || cve.hidden > 0) HorizontalDivider(color = Kp.colors.separator)
                    }
                    if (cve.hidden > 0) MoreRow(res.getString(R.string.cve_more, cve.hidden))
                }
            }
        }
    }
}

/** Was im Cluster läuft, neuerer Patch und Ende des Supports (wie iOS); ändert die Farbe nie. */
@Composable
private fun Versions(res: Resources, info: ClusterInfo, now: Instant) {
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        SectionTitle(stringResource(R.string.versions_title))
        KpCard {
            Column(verticalArrangement = Arrangement.spacedBy(12.dp)) {
                info.apiServer?.let { api ->
                    VersionRow(stringResource(R.string.versions_kubernetes)) {
                        VersionValue(api)
                        versionPatch(res, info, now)?.let {
                            Text(it, style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary, textAlign = versionAlign())
                        }
                        versionSupport(res, info, now)?.let { SupportLine(it, info.supportTone(now)) }
                    }
                }
                if (info.kubelets.isNotEmpty()) {
                    VersionRow(stringResource(R.string.versions_nodes), versionLinesSpoken(res, info.kubelets, info.hiddenKubelets)) {
                        versionLines(res, info.kubelets, info.hiddenKubelets).forEach { VersionValue(it) }
                    }
                }
                if (info.systems.isNotEmpty()) {
                    VersionRow(stringResource(R.string.versions_system), versionLinesSpoken(res, info.systems, info.hiddenSystems)) {
                        versionLines(res, info.systems, info.hiddenSystems).forEach { VersionValue(it) }
                    }
                }
            }
        }
    }
}

/** Bei sehr großer Schrift stehen die Werte unter der Beschriftung, sonst bricht „12 × v1.35.6“ mitten in der Version um. */
@Composable
private fun versionsStacked() = LocalDensity.current.fontScale > 1.3f

@Composable
private fun versionAlign() = if (versionsStacked()) TextAlign.Start else TextAlign.End

/** Beschriftung links, Werte rechts (bei sehr großer Schrift darunter); [spoken] ersetzt beim Vorlesen die Zeilen („12 Nodes: …“ statt „12 ×“). */
@Composable
private fun VersionRow(label: String, spoken: String? = null, values: @Composable () -> Unit) {
    val semantics = if (spoken == null) {
        Modifier.semantics(mergeDescendants = true) {}
    } else {
        Modifier.clearAndSetSemantics { contentDescription = "$label, $spoken" }
    }
    if (versionsStacked()) {
        Column(Modifier.fillMaxWidth().then(semantics), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Text(label, style = MaterialTheme.typography.bodyMedium, color = Kp.colors.secondary)
            values()
        }
        return
    }
    Row(Modifier.fillMaxWidth().then(semantics), verticalAlignment = Alignment.Top) {
        Text(label, style = MaterialTheme.typography.bodyMedium, color = Kp.colors.secondary)
        Spacer(Modifier.size(12.dp))
        Column(Modifier.weight(1f), horizontalAlignment = Alignment.End, verticalArrangement = Arrangement.spacedBy(3.dp)) { values() }
    }
}

@Composable
private fun VersionValue(text: String) {
    Text(text, style = MaterialTheme.typography.bodyMedium, color = Kp.colors.text, textAlign = versionAlign())
}

/** Support-Ende; gelb und rot immer auch mit Symbol. */
@Composable
private fun SupportLine(text: String, tone: CertTone) {
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        if (tone != CertTone.NEUTRAL) {
            Icon(Icons.Filled.Warning, contentDescription = null, tint = certColor(tone), modifier = Modifier.size(14.dp).testTag("kp.versions.warning"))
        }
        Text(
            text,
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = if (tone == CertTone.NEUTRAL) FontWeight.Normal else FontWeight.SemiBold),
            color = certColor(tone),
            textAlign = versionAlign(),
        )
    }
}

/**
 * Ablaufende Kern-Zertifikate (vom Agenten ohne Secrets gelesen; wie iOS): „geprüft vor …“, je Zertifikat Art und
 * Restlaufzeit in der Farbe der Stufe, darunter der Name; „+N weitere“; die Kubelet-Zeile. Ändern die Farbe nie.
 */
@Composable
private fun Certificates(res: Resources, certs: CertCheck, now: Instant) {
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically) {
            SectionTitle(stringResource(R.string.cert_title), Modifier.weight(1f))
            certs.checkedTime?.let {
                Text(res.getString(R.string.cert_checked, age(res, it, now)), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
            }
        }
        if (certs.certificates.isNotEmpty()) {
            Column(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
                certs.certificates.forEachIndexed { i, c ->
                    CertificateRow(res, c, certs, now)
                    if (i < certs.certificates.size - 1 || certs.hidden > 0) HorizontalDivider(color = Kp.colors.separator)
                }
                if (certs.hidden > 0) MoreRow(res.getString(R.string.cert_more, certs.hidden))
            }
        }
        certKubeletLines(res, certs).forEach { line ->
            Row(Modifier.padding(horizontal = 4.dp), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                Icon(Icons.Filled.Info, contentDescription = null, tint = Kp.colors.secondary, modifier = Modifier.size(14.dp).padding(top = 2.dp))
                Text(line, style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
            }
        }
    }
}

/**
 * Erste Zeile Art und Restlaufzeit, zweite der Name über die volle Breite: Er wird nur gekürzt (in der Mitte), wenn er
 * auch dort nicht passt, nie wegen Art und Restlaufzeit. Darunter weitere Fundorte und „zuletzt gelesen“.
 */
@Composable
private fun CertificateRow(res: Resources, c: CertEntry, certs: CertCheck, now: Instant) {
    val tone = c.tone(now)
    val notes = buildList {
        if (c.moreLocations > 0) add(res.getString(R.string.cert_more_locations, c.moreLocations))
        val read = c.lastRead
        if (read != null && certs.isLastReadStale(c)) add(res.getString(R.string.cert_last_read, age(res, read, now)))
    }
    Column(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp).semantics(mergeDescendants = true) {},
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(
                c.kind,
                Modifier.weight(1f),
                style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold),
                color = Kp.colors.secondary,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            Text(
                certRemaining(res, c.notAfter, now),
                style = MaterialTheme.typography.bodySmall.copy(fontWeight = if (tone == CertTone.NEUTRAL) FontWeight.Normal else FontWeight.SemiBold),
                color = certColor(tone),
                maxLines = 1,
            )
        }
        Text(
            shownName(c.name),
            Modifier.fillMaxWidth(),
            fontFamily = FontFamily.Monospace,
            fontWeight = FontWeight.Medium,
            color = Kp.colors.text,
            maxLines = 1,
            overflow = TextOverflow.MiddleEllipsis,
        )
        if (notes.isNotEmpty()) {
            Text(notes.joinToString(" · "), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
        }
    }
}

@Composable
private fun CveNote(text: String) {
    KpCard {
        Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            Icon(Icons.Filled.Info, contentDescription = null, tint = Kp.colors.secondary)
            Text(text, style = MaterialTheme.typography.bodyMedium, color = Kp.colors.secondary)
        }
    }
}

/** CVE-Nummer, Schweregrad, Komponente; darunter Versionen und Fix; Link nur bei geprüftem `https`. */
@Composable
private fun VulnerabilityRow(res: Resources, v: Vulnerability) {
    Column(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
        verticalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Column(Modifier.semantics(mergeDescendants = true) {}, verticalArrangement = Arrangement.spacedBy(4.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Text(
                    shownName(v.id),
                    Modifier.widthIn(max = 240.dp),
                    fontFamily = FontFamily.Monospace,
                    fontWeight = FontWeight.Medium,
                    color = Kp.colors.text,
                    maxLines = 2,
                )
                Text(cveLevel(res, v.level), style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold), color = cveColor(v.level))
                Text(
                    v.component,
                    Modifier.weight(1f),
                    style = MaterialTheme.typography.bodySmall,
                    color = Kp.colors.secondary,
                    textAlign = TextAlign.End,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            Text(cveVersions(res, v), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
            if (v.managed) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    Icon(Icons.Filled.Info, contentDescription = null, tint = Kp.colors.secondary, modifier = Modifier.size(14.dp))
                    Text(stringResource(R.string.cve_managed), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
                }
            }
        }
        v.url?.let { url ->
            // Nur geprüfte https-Links (Vulnerability.safeUrl), geöffnet im Browser.
            val context = LocalContext.current
            Row(
                Modifier
                    .clip(RoundedCornerShape(8.dp))
                    .clickable(role = Role.Button) { openUrl(context, url) }
                    .heightIn(min = 32.dp)
                    .padding(vertical = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Text(stringResource(R.string.cve_details), style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold), color = Kp.colors.accent)
                Icon(painterResource(R.drawable.ic_open_in_new), contentDescription = null, tint = Kp.colors.accent, modifier = Modifier.size(14.dp))
            }
        }
    }
}

@Composable
private fun OkRow(text: String) {
    KpCard {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            Box(
                Modifier.size(32.dp).clip(RoundedCornerShape(10.dp)).background(Kp.colors.okBackground),
                contentAlignment = Alignment.Center,
            ) {
                Icon(Icons.Filled.Check, contentDescription = null, tint = Kp.colors.ok, modifier = Modifier.size(18.dp))
            }
            Text(text, style = MaterialTheme.typography.bodyMedium, color = Kp.colors.text)
        }
    }
}

@Composable
private fun MoreRow(text: String) {
    Text(
        text,
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 14.dp),
        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
        color = Kp.colors.secondary,
    )
}

@Composable
private fun Info(res: Resources, row: ClusterRow, s: ClusterSummary, now: Instant) {
    val record = row.record
    val invite = record.config.invite
    val accessLabel = if (invite != null) R.string.detail_access else R.string.detail_signed_in_as
    val signedIn = if (invite != null) {
        res.getString(R.string.cluster_via_invite, invite.person)
    } else {
        val host = record.config.oidc?.let { it.issuer.host ?: it.issuer.toString() } ?: ""
        record.signedInAs?.let { "$it · $host" } ?: host
    }
    val valid = if (!record.deviceNotAfter.isAfter(now)) {
        res.getString(R.string.detail_device_expired)
    } else {
        val date = DateTimeFormatter.ofLocalizedDate(FormatStyle.MEDIUM).withLocale(appLocale(res))
            .format(record.deviceNotAfter.atZone(ZoneId.systemDefault()))
        val days = maxOf(0, Duration.between(now, record.deviceNotAfter).toDays().toInt())
        res.getQuantityString(R.plurals.detail_valid_until, days, date, days)
    }
    KpCard {
        Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
            InfoRow(stringResource(R.string.detail_last_pulse), s.receivedAt?.let { age(res, it, now) } ?: stringResource(R.string.detail_no_pulse))
            InfoRow(stringResource(accessLabel), signedIn)
            InfoRow(stringResource(R.string.detail_device_valid), valid)
        }
    }
}

@Composable
private fun InfoRow(label: String, value: String) {
    Row(Modifier.fillMaxWidth().semantics(mergeDescendants = true) {}, verticalAlignment = Alignment.Top) {
        Text(label, style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
        Spacer(Modifier.size(12.dp))
        Text(
            value,
            Modifier.weight(1f),
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.Medium),
            color = Kp.colors.text,
            textAlign = TextAlign.End,
        )
    }
}

/**
 * Karte „Plattform-Update“ (wie iOS `platformUpdateCard`): Titel mit Symbol links, Beginn rechts, Balken und Stand.
 * Ohne Gesamtzahl kein Balken und kein Stand. Ein Element für TalkBack („Plattform-Update, 3 von 14 fertig, seit 17:21“);
 * das Symbol steht still, die Farbe ist nie das einzige Zeichen (Titel und Symbol stehen da). Bei großer Schrift stehen
 * Titel und Beginn untereinander.
 */
@Composable
private fun PlatformUpdateCard(res: Resources, u: PlatformUpdate, now: Instant, time: TimeStyle) {
    val style = lightStyle(DisplayLight.UPDATING)
    val title = platformUpdateCardTitle(res)
    val progress = platformUpdateCardProgress(res, u)
    val since = platformUpdateCardSince(res, u, now, time)
    val spoken = listOf(title, progress, since).filter { it.isNotEmpty() }.joinToString(", ")
    val large = LocalDensity.current.fontScale > 1.3f
    KpCard(Modifier.testTag("platformUpdate.card").clearAndSetSemantics { contentDescription = spoken }) {
        Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
            @Composable
            fun TitleText() = Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                LightSymbol(style, style.dot, 18)
                Text(title, style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold), color = Kp.colors.text)
            }
            @Composable
            fun SinceText() = Text(since, style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
            if (large) {
                Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
                    TitleText()
                    if (since.isNotEmpty()) SinceText()
                }
            } else {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    Box(Modifier.weight(1f)) { TitleText() }
                    if (since.isNotEmpty()) SinceText()
                }
            }
            if (u.total > 0) {
                Box(
                    Modifier.fillMaxWidth().height(8.dp).clip(CircleShape).background(Kp.colors.control).testTag("platformUpdate.bar"),
                ) {
                    Box(Modifier.fillMaxWidth(u.done.toFloat() / u.total).height(8.dp).clip(CircleShape).background(style.dot))
                }
                Text(unbreakable(progress), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
            }
        }
    }
}
