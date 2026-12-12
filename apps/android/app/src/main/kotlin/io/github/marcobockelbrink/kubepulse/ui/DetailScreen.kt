package io.github.marcobockelbrink.kubepulse.ui

import android.content.res.Resources
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.Info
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
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.CrashingPod
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.NotReadyNode
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import java.time.format.FormatStyle

/**
 * Detail eines Clusters (iOS `ClusterDetailView`): Farbe und Zahlen, Erklärung ohne Daten (inkl. App- bzw.
 * Agent-Update), nicht bereite Nodes, crashende Pods, letzter Puls, angemeldet als, Gerät gültig bis.
 * In der Demo gibt es nichts zu erneuern oder zu entfernen.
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
) {
    val res = LocalResources.current
    val s = row.summary(now)
    var confirmRemove by remember { mutableStateOf(false) }
    PullToRefreshBox(isRefreshing = refreshing, onRefresh = onRefresh, modifier = Modifier.fillMaxSize()) {
        Column(
            Modifier
                .fillMaxSize()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 20.dp)
                .padding(bottom = 28.dp),
            verticalArrangement = Arrangement.spacedBy(18.dp),
        ) {
            BackButton(onBack)
            Header(res, row, s)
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
                Nodes(res, s, now)
                Pods(res, s, now)
            }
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
    val style = lightStyle(s.light)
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
                LightSymbol(s.light, if (red) Color.White else style.symbolColor, 24)
            }
            Column(Modifier.semantics(mergeDescendants = true) {}) {
                Text(row.name, fontSize = 28.sp, fontWeight = FontWeight.Bold, color = style.headerText, maxLines = 2, overflow = TextOverflow.Ellipsis)
                Text(
                    "${lightName(res, s.light)} · ${s.reason(res)}",
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = style.headerSecondary,
                )
            }
        }
        s.pulse?.let { p ->
            Row(Modifier.alpha(if (s.isStale) 0.55f else 1f), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Tile("${p.nodesReady}/${p.nodesTotal}", stringResource(R.string.detail_nodes_ready), style)
                Tile("${p.podsRunning}", stringResource(R.string.detail_pods_running), style)
                Tile("${p.podsCrashing}", stringResource(R.string.detail_pods_crashing), style, if (p.podsCrashing > 0) style.headerSecondary else null)
            }
        }
    }
}

@Composable
private fun androidx.compose.foundation.layout.RowScope.Tile(value: String, label: String, style: LightStyle, highlight: Color? = null) {
    Column(
        Modifier
            .weight(1f)
            .clip(RoundedCornerShape(14.dp))
            .background(style.tileBackground)
            .padding(horizontal = 12.dp, vertical = 10.dp)
            .semantics(mergeDescendants = true) {},
    ) {
        Text(value, fontSize = 20.sp, fontWeight = FontWeight.Bold, color = highlight ?: style.headerText)
        Text(label, style = MaterialTheme.typography.labelSmall, color = style.headerText.copy(alpha = 0.85f), maxLines = 1)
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
    }
}

@Composable
private fun NodeRow(res: Resources, n: NotReadyNode, now: Instant) {
    val red = lightStyle(Light.RED).dot
    Row(
        Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 14.dp).semantics(mergeDescendants = true) {},
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Dot(red)
        Column(Modifier.weight(1f)) {
            Text(n.name, fontFamily = FontFamily.Monospace, fontWeight = FontWeight.Medium, color = Kp.colors.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (n.reason.isNotEmpty()) Text(n.reason, style = MaterialTheme.typography.labelSmall, color = Kp.colors.secondary, maxLines = 1)
        }
        val since = n.since
        Text(
            if (since == null) res.getString(R.string.detail_not_ready) else res.getString(R.string.detail_not_ready_for, duration(res, since, now)),
            style = MaterialTheme.typography.bodySmall.copy(fontWeight = FontWeight.SemiBold),
            color = red,
        )
    }
}

@Composable
private fun Pods(res: Resources, s: ClusterSummary, now: Instant) {
    Column(verticalArrangement = Arrangement.spacedBy(10.dp)) {
        SectionTitle(stringResource(R.string.detail_crashing_pods))
        val pods = s.pulse?.crashingPods.orEmpty()
        if (pods.isEmpty() && s.hiddenCrashingPods == 0) {
            OkRow(stringResource(R.string.detail_no_crashing_pods))
        } else {
            pods.forEach { PodCard(res, it, now) }
            if (s.hiddenCrashingPods > 0) {
                Box(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
                    MoreRow(res.getString(R.string.detail_more_crashing, s.hiddenCrashingPods))
                }
            }
        }
    }
}

@Composable
private fun PodCard(res: Resources, pod: CrashingPod, now: Instant) {
    KpCard(Modifier.semantics(mergeDescendants = true) {}) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Text(
                pod.name,
                Modifier.weight(1f),
                fontFamily = FontFamily.Monospace,
                fontWeight = FontWeight.Medium,
                color = Kp.colors.text,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            val restarts = res.getQuantityString(R.plurals.detail_restarts, pod.restarts, pod.restarts)
            Text(
                "${pod.restarts}×",
                Modifier
                    .semantics { contentDescription = restarts }
                    .clip(RoundedCornerShape(8.dp))
                    .background(Kp.colors.warningBackground)
                    .padding(horizontal = 8.dp, vertical = 3.dp),
                style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.SemiBold),
                color = Kp.colors.warningText,
            )
        }
        Spacer(Modifier.size(6.dp))
        val parts = mutableListOf(pod.namespace, res.getString(R.string.detail_pod_crashing))
        pod.since?.let { parts += res.getString(R.string.detail_since, duration(res, it, now)) }
        Text(parts.joinToString(" · "), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary, maxLines = 1)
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
        val date = DateTimeFormatter.ofLocalizedDate(FormatStyle.MEDIUM).withLocale(res.configuration.locales[0])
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
