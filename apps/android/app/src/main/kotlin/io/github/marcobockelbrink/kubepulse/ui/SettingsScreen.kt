package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.automirrored.filled.KeyboardArrowRight
import androidx.compose.material.icons.filled.Info
import androidx.compose.material.icons.filled.Lock
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.painter.Painter
import androidx.compose.ui.graphics.vector.rememberVectorPainter
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.PushState
import java.util.UUID

/** Zustand der App-Sperre für die Einstellungen; `null` = keine Sperre (Demo, Tests). */
data class LockOption(val enabled: Boolean, val available: Boolean)

/**
 * Einstellungen (iOS `SettingsView`): Sicherheit (App-Sperre) · Cluster (Unterseite je Cluster) ·
 * Benachrichtigungen (Voreinstellung für neue Cluster) · Demo ·
 * Über (nur lesend, Datenschutz, Impressum, Quellcode, Version). Links in der Sprache der App-Texte.
 */
@Composable
fun SettingsScreen(
    rows: List<ClusterRow>,
    isDemo: Boolean,
    lock: LockOption?,
    versionLine: String,
    onToggleLock: (Boolean) -> Unit,
    onOpenCluster: (UUID) -> Unit,
    onStartDemo: () -> Unit,
    onBack: () -> Unit,
    pushStates: Map<UUID, PushState> = emptyMap(),
    /** Voreinstellung für neue Cluster; `null` = keine Zeile (Demo, Build ohne Push). */
    pushDefaults: PushSwitches? = null,
    onOpenPushDefaults: () -> Unit = {},
    /** Seite „Uhr“; `null` = keine Zeile (keine Uhr mit unserer Uhr-App, Demo). */
    onOpenWatch: (() -> Unit)? = null,
) {
    val context = LocalContext.current
    Column(
        Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 20.dp)
            .padding(bottom = 28.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        BackButton(onBack)
        Text(stringResource(R.string.settings_title), fontSize = 30.sp, fontWeight = FontWeight.Bold, color = Kp.colors.text)

        // In der Demo keine App-Sperre (wie iOS).
        if (!isDemo && lock != null) {
            Section(stringResource(R.string.settings_security), footer = stringResource(if (lock.available) R.string.settings_lock_footer else R.string.settings_lock_unavailable)) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .heightIn(min = 52.dp)
                        .clickable(enabled = lock.available, role = Role.Switch) { onToggleLock(!lock.enabled) }
                        .padding(horizontal = 16.dp, vertical = 8.dp)
                        .semantics(mergeDescendants = true) {},
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Icon(Icons.Filled.Lock, contentDescription = null, tint = Kp.colors.secondary)
                    Text(stringResource(R.string.settings_lock), Modifier.weight(1f).padding(start = 14.dp), color = Kp.colors.text)
                    Switch(checked = lock.enabled && lock.available, onCheckedChange = null, enabled = lock.available)
                }
            }
        }

        Section(stringResource(R.string.settings_clusters), footer = if (!isDemo && rows.isNotEmpty()) stringResource(R.string.settings_clusters_footer) else null) {
            if (rows.isEmpty()) {
                Text(stringResource(R.string.settings_no_clusters), Modifier.padding(16.dp), color = Kp.colors.secondary)
            }
            rows.forEachIndexed { i, r ->
                if (i > 0) HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                Row(
                    Modifier
                        .fillMaxWidth()
                        .clickable(role = Role.Button) { onOpenCluster(r.id) }
                        .padding(horizontal = 16.dp, vertical = 12.dp)
                        .semantics(mergeDescendants = true) {},
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(Modifier.weight(1f)) {
                        Text(r.name, color = Kp.colors.text)
                        Text(accessText(LocalResources.current, r), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
                    }
                    // Kurzfassung der Push-Schalter („Rot · Gelb“, „aus“), wenn der Cluster Push kann.
                    if (pushStates[r.id] == PushState.Ready) {
                        Text(pushSummary(r.push), Modifier.padding(start = 8.dp), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
                    }
                    Icon(Icons.AutoMirrored.Filled.KeyboardArrowRight, contentDescription = null, tint = Kp.colors.secondary)
                }
            }
        }

        pushDefaults?.let { d ->
            Section(stringResource(R.string.settings_notifications)) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .heightIn(min = 52.dp)
                        .clickable(role = Role.Button, onClick = onOpenPushDefaults)
                        .padding(horizontal = 16.dp, vertical = 12.dp)
                        .semantics(mergeDescendants = true) {},
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(stringResource(R.string.settings_push_defaults), Modifier.weight(1f), color = Kp.colors.text)
                    Text(pushSummary(d), Modifier.padding(start = 8.dp), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary)
                    Icon(Icons.AutoMirrored.Filled.KeyboardArrowRight, contentDescription = null, tint = Kp.colors.secondary)
                }
            }
        }

        onOpenWatch?.let { open ->
            Column(Modifier.padding(top = 16.dp).fillMaxWidth().clip(CardShape).background(Kp.colors.card)) {
                Row(
                    Modifier
                        .fillMaxWidth()
                        .heightIn(min = 52.dp)
                        .clickable(role = Role.Button, onClick = open)
                        .padding(horizontal = 16.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Text(stringResource(R.string.watch_title), Modifier.weight(1f), color = Kp.colors.text)
                    Icon(Icons.AutoMirrored.Filled.KeyboardArrowRight, contentDescription = null, tint = Kp.colors.secondary)
                }
            }
        }

        if (!isDemo) {
            Section(stringResource(R.string.settings_demo)) {
                Column(Modifier.padding(16.dp)) { DemoStartButton(onStartDemo) }
            }
        }

        Section(stringResource(R.string.settings_about)) {
            LinkRow(painterResource(R.drawable.ic_eye), stringResource(R.string.settings_read_only), null)
            HorizontalDivider(Modifier.padding(start = 52.dp), color = Kp.colors.separator)
            val privacy = stringResource(R.string.url_privacy)
            LinkRow(rememberVectorPainter(Icons.Filled.Lock), stringResource(R.string.settings_privacy)) { openUrl(context, privacy) }
            HorizontalDivider(Modifier.padding(start = 52.dp), color = Kp.colors.separator)
            val imprint = stringResource(R.string.url_imprint)
            LinkRow(rememberVectorPainter(Icons.Filled.Info), stringResource(R.string.settings_imprint)) { openUrl(context, imprint) }
            HorizontalDivider(Modifier.padding(start = 52.dp), color = Kp.colors.separator)
            LinkRow(painterResource(R.drawable.ic_link), stringResource(R.string.settings_github)) { openUrl(context, SiteLinks.GITHUB) }
        }
        Text(
            versionLine,
            Modifier.fillMaxWidth().padding(top = 24.dp),
            style = MaterialTheme.typography.bodySmall,
            color = Kp.colors.secondary,
            textAlign = TextAlign.Center,
        )
    }
}

/**
 * Unterseite „Voreinstellung für neue Cluster“: dieselben Schalter und dieselbe Schwelle für Sicherheitslücken wie je Cluster. Gilt nur für Cluster,
 * die danach hinzukommen; kein Relay-Aufruf.
 */
@Composable
fun PushDefaultsScreen(defaults: PushSwitches, onChange: (PushSwitches) -> Unit, onBack: () -> Unit) {
    Column(
        Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 20.dp)
            .padding(bottom = 28.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        BackButton(onBack)
        Text(stringResource(R.string.settings_push_defaults), fontSize = 30.sp, fontWeight = FontWeight.Bold, color = Kp.colors.text)
        Section(stringResource(R.string.push_title), footer = stringResource(R.string.push_defaults_footer)) {
            SwitchRow(stringResource(R.string.push_red), defaults.red, true) { onChange(defaults.copy(red = it)) }
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            SwitchRow(stringResource(R.string.push_yellow), defaults.yellow, true) { onChange(defaults.copy(yellow = it)) }
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            SwitchRow(stringResource(R.string.push_green), defaults.green, true) { onChange(defaults.copy(green = it)) }
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            SwitchRow(stringResource(R.string.push_details), defaults.details, true) { onChange(defaults.copy(details = it)) }
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            SwitchRow(stringResource(R.string.push_unreachable), defaults.unreachable, true) { onChange(defaults.copy(unreachable = it)) }
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            CveThresholdRow(defaults.cveMin, true) { onChange(defaults.copy(cveMin = it)) }
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            CertThresholdRow(defaults.certMin, true) { onChange(defaults.copy(certMin = it)) }
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            SwitchRow(stringResource(R.string.push_node), defaults.nodeMin != io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.OFF, true) {
                onChange(defaults.copy(nodeMin = if (it) io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.LOST else io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.OFF))
            }
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            SwitchRow(stringResource(R.string.push_support), defaults.supportMin != SupportThreshold.OFF, true) {
                onChange(defaults.copy(supportMin = if (it) SupportThreshold.DUE else SupportThreshold.OFF))
            }
        }
    }
}

@Composable
internal fun Section(title: String, footer: String? = null, content: @Composable ColumnScope.() -> Unit) {
    Column(Modifier.padding(top = 16.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        SectionTitle(title)
        Column(Modifier.fillMaxWidth().clip(CardShape).background(Kp.colors.card), content = content)
        footer?.let { Text(it, Modifier.padding(horizontal = 4.dp), style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary) }
    }
}

@Composable
private fun LinkRow(icon: Painter, text: String, onClick: (() -> Unit)?) {
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = 52.dp)
            .then(if (onClick != null) Modifier.clickable(role = Role.Button, onClick = onClick) else Modifier)
            .padding(horizontal = 16.dp, vertical = 10.dp)
            .semantics(mergeDescendants = true) {},
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Icon(icon, contentDescription = null, tint = if (onClick != null) Kp.colors.accent else Kp.colors.secondary, modifier = Modifier.size(22.dp))
        Text(text, Modifier.weight(1f).padding(start = 14.dp), color = if (onClick != null) Kp.colors.accent else Kp.colors.text)
    }
}

/** „Rot · Gelb · Grün · Nicht erreichbar“ bzw. „aus“ (Details zählen nicht: allein lösen sie nichts aus). */
@Composable
fun pushSummary(p: PushSwitches): String {
    val parts = buildList {
        if (p.red) add(stringResource(R.string.push_red))
        if (p.yellow) add(stringResource(R.string.push_yellow))
        if (p.green) add(stringResource(R.string.push_summary_green))
        if (p.unreachable) add(stringResource(R.string.push_unreachable))
    }
    return if (parts.isEmpty()) stringResource(R.string.push_summary_off) else parts.joinToString(" · ")
}
