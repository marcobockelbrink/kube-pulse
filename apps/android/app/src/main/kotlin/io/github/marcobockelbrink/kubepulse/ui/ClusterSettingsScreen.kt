package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.size
import androidx.compose.ui.platform.testTag
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.ArrowDropDown
import androidx.compose.material.icons.filled.Check
import androidx.compose.material.icons.filled.Edit
import androidx.compose.foundation.selection.toggleable
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Switch
import androidx.compose.ui.platform.LocalResources
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.marcobockelbrink.kubepulse.BuildConfig
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.ClusterSettingsInfo
import io.github.marcobockelbrink.kubepulse.model.PushState
import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.NodeGrace
import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold
import io.github.marcobockelbrink.kubepulse.model.SettingsState
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold
import io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule

/**
 * Unterseite eines Clusters (iOS `ClusterSettingsView`): Name, Anmeldedienst, Agent-Version, Push-Schalter
 * (Rot, Gelb, Wieder grün, Details, Nicht erreichbar, Schwelle für Sicherheitslücken) bzw. ein Hinweis, warum es
 * keinen Push gibt, und Entfernen.
 *
 * Dazu der Zugang („Per Einladung als …“ bzw. der Anmeldedienst), bei Einladungen die Geräte-Kennung (8 Zeichen),
 * der Ablauf des Gerätezertifikats und bei OIDC dessen Seriennummer (für `kubepulse device revoke`).
 *
 * @param info Angaben aus [io.github.marcobockelbrink.kubepulse.model.AppModel.settingsInfo]; `null` = nur der Anmeldedienst.
 * @param push `null` = keinen Push-Abschnitt zeigen (App ohne Push-Dienst).
 * @param pushBusy die Schalter werden gerade beim Relay gesetzt.
 * @param notificationsBlocked Benachrichtigungen sind im System für die App aus (Hinweis mit Sprung dorthin).
 */
@Composable
fun ClusterSettingsScreen(
    row: ClusterRow,
    isDemo: Boolean,
    busy: Boolean,
    info: ClusterSettingsInfo? = null,
    push: PushState? = null,
    pushBusy: Boolean = false,
    notificationsBlocked: Boolean = false,
    renameError: io.github.marcobockelbrink.kubepulse.core.ClusterRenameException? = null,
    onRename: (String) -> Boolean = { true },
    validateName: (String) -> io.github.marcobockelbrink.kubepulse.core.ClusterRenameException? = { null },
    onClearRenameError: () -> Unit = {},
    onRestoreOriginalName: () -> Boolean = { true },
    nodeSettings: SettingsState? = null,
    onSaveNodeSettings: (NodeGrace) -> Unit = {},
    onPushChange: (PushSwitches) -> Unit = {},
    onSleepChange: (SleepSchedule?) -> Unit = {},
    onRetryPush: () -> Unit = {},
    onOpenNotificationSettings: () -> Unit = {},
    onBack: () -> Unit,
    onRemove: () -> Unit,
) {
    var confirm by androidx.compose.runtime.remember { androidx.compose.runtime.mutableStateOf(false) }
    // Startwert des Umbenennen-Dialogs; null = Dialog zu.
    var renameStart by androidx.compose.runtime.remember { androidx.compose.runtime.mutableStateOf<String?>(null) }
    val config = row.record.config
    val version = (row.state as? io.github.marcobockelbrink.kubepulse.core.ClusterState.Live)?.pulse?.agentVersion?.takeIf { it.isNotEmpty() }
        ?: stringResource(R.string.cluster_agent_version_unknown)
    Column(
        Modifier.fillMaxSize().verticalScroll(rememberScrollState()).padding(horizontal = 20.dp).padding(bottom = 28.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        BackButton(onBack)
        Text(row.name, fontSize = 30.sp, fontWeight = FontWeight.Bold, color = Kp.colors.text)
        Section(stringResource(R.string.settings_clusters)) {
            androidx.compose.foundation.layout.Row(
                Modifier
                    .fillMaxWidth()
                    .clickable(
                        enabled = !isDemo,
                        onClickLabel = stringResource(R.string.cluster_rename_action),
                        role = Role.Button,
                    ) { renameStart = config.name }
                    .padding(16.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = androidx.compose.ui.Alignment.CenterVertically,
            ) {
                Text(stringResource(R.string.cluster_name), color = Kp.colors.text)
                androidx.compose.foundation.layout.Row(verticalAlignment = androidx.compose.ui.Alignment.CenterVertically) {
                    Text(config.name, color = Kp.colors.secondary)
                    // Grauer Stift zeigt, dass der Name änderbar ist; im Demo-Modus geht Umbenennen nicht.
                    if (!isDemo) {
                        androidx.compose.material3.Icon(
                            Icons.Filled.Edit,
                            // Nur Schmuck: die Bedeutung trägt onClickLabel der Zeile (TalkBack sagt es sonst doppelt).
                            contentDescription = null,
                            tint = Kp.colors.secondary,
                            modifier = Modifier.padding(start = 8.dp).size(18.dp).testTag(RENAME_PENCIL_TAG),
                        )
                    }
                }
            }
            if (!isDemo && config.name != config.originalName) {
                HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                Text(
                    stringResource(R.string.cluster_restore_original_name),
                    Modifier
                        .fillMaxWidth()
                        .clickable {
                            // Name schon vergeben: Dialog mit dem Originalnamen, der Hinweis nennt den anderen Cluster.
                            if (!onRestoreOriginalName()) renameStart = config.originalName
                        }
                        .padding(16.dp),
                    color = Kp.colors.accent,
                )
            }
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            val invite = config.invite
            if (invite != null) {
                ValueRow(stringResource(R.string.cluster_access), stringResource(R.string.cluster_via_invite, invite.person))
                info?.deviceId?.let {
                    HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                    ValueRow(stringResource(R.string.cluster_device_id), it)
                }
            } else {
                val oidc = config.oidc
                ValueRow(stringResource(R.string.cluster_issuer), info?.issuerHost ?: oidc?.let { it.issuer.host ?: it.issuer.toString() } ?: "")
            }
            info?.let {
                HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                val date = java.time.format.DateTimeFormatter.ofLocalizedDate(java.time.format.FormatStyle.MEDIUM)
                    .withLocale(appLocale(LocalResources.current))
                    .format(it.certificateExpiry.atZone(java.time.ZoneId.systemDefault()))
                ValueRow(stringResource(R.string.cluster_certificate_expiry), date)
            }
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            ValueRow(stringResource(R.string.cluster_agent_version), version)
            val liveAgent = (row.state as? io.github.marcobockelbrink.kubepulse.core.ClusterState.Live)?.pulse?.agentVersion
            if (io.github.marcobockelbrink.kubepulse.core.AgentUpdate.showHint(liveAgent, BuildConfig.VERSION_NAME, isDemo)) {
                HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                val ctx = androidx.compose.ui.platform.LocalContext.current
                // Link in der Sprache der App-Texte (wie Datenschutz und Impressum).
                val url = stringResource(R.string.url_agent_update)
                Text(
                    stringResource(R.string.cluster_agent_update_hint),
                    Modifier
                        .fillMaxWidth()
                        .clickable(
                            onClickLabel = stringResource(R.string.cluster_agent_update_open),
                            role = androidx.compose.ui.semantics.Role.Button,
                        ) { openUrl(ctx, url) }
                        .padding(16.dp),
                    color = Kp.colors.accent,
                )
            }
        }
        info?.serial?.let { serial ->
            Section(stringResource(R.string.cluster_serial), footer = stringResource(R.string.cluster_serial_footer)) {
                androidx.compose.foundation.text.selection.SelectionContainer {
                    Text(serial, Modifier.fillMaxWidth().padding(16.dp), color = Kp.colors.text, fontFamily = androidx.compose.ui.text.font.FontFamily.Monospace)
                }
            }
        }
        push?.let {
            PushSection(it, row.push, pushBusy, notificationsBlocked, row.silenceSupported, row.noticesSupported, row.certNoticesSupported, row.nodeNoticesSupported, row.supportNoticesSupported, onPushChange, onRetryPush, onOpenNotificationSettings)
        }
        // Anlaufzeit und Wartungsfrist beim Agenten; nicht in der Demo ohne Zustand, nicht bei einem Agenten ohne sie.
        NodeSettingsSection(nodeSettings, onSaveNodeSettings)
        // Nur, wenn die App für den Cluster mit dem Relay spricht (ein Schalter an, Relay kennt Schlafzeiten).
        if (!isDemo && push == PushState.Ready && row.sleepAvailable) SleepSection(row.sleep, pushBusy, onChange = onSleepChange)
        // Die Demo hat nichts zu entfernen.
        if (!isDemo) {
            Section(" ") {
                Text(
                    stringResource(R.string.cluster_remove),
                    Modifier
                        .fillMaxWidth()
                        .clickable(enabled = !busy, role = Role.Button) { confirm = true }
                        .padding(16.dp),
                    color = Kp.colors.error,
                    fontWeight = FontWeight.SemiBold,
                )
            }
        }
    }
    if (confirm) {
        RemoveDialog(onConfirm = {
            confirm = false
            onRemove()
        }, onDismiss = { confirm = false })
    }
    renameStart?.let { start ->
        RenameDialog(
            initial = start,
            error = renameError,
            validate = validateName,
            onEdit = onClearRenameError,
            onSave = {
                onClearRenameError()
                if (onRename(it)) renameStart = null
            },
            onDismiss = { renameStart = null; onClearRenameError() },
        )
    }
}

@Composable
private fun RenameDialog(
    initial: String,
    error: io.github.marcobockelbrink.kubepulse.core.ClusterRenameException?,
    validate: (String) -> io.github.marcobockelbrink.kubepulse.core.ClusterRenameException?,
    onEdit: () -> Unit,
    onSave: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    var text by androidx.compose.runtime.remember(initial) { androidx.compose.runtime.mutableStateOf(initial) }
    androidx.compose.material3.AlertDialog(
        onDismissRequest = onDismiss,
        title = { Text(stringResource(R.string.cluster_rename_title)) },
        text = {
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                androidx.compose.material3.OutlinedTextField(
                    value = text,
                    onValueChange = { text = it; onEdit() },
                    singleLine = true,
                    label = { Text(stringResource(R.string.cluster_name)) },
                )
                // Wie iOS: beim Tippen prüfen; sonst der Fehler vom letzten „Sichern“.
                val problem = validate(text) ?: error
                val msg = when (problem) {
                    null -> null
                    is io.github.marcobockelbrink.kubepulse.core.ClusterRenameException.Empty -> stringResource(R.string.cluster_rename_empty)
                    is io.github.marcobockelbrink.kubepulse.core.ClusterRenameException.Duplicate ->
                        stringResource(R.string.cluster_rename_duplicate, problem.cluster.addr)
                }
                if (msg != null) Text(msg, color = Kp.colors.error, fontSize = 13.sp)
            }
        },
        confirmButton = {
            androidx.compose.material3.TextButton(onClick = { onSave(text) }, enabled = validate(text) == null) {
                Text(stringResource(R.string.cluster_rename_save))
            }
        },
        dismissButton = {
            androidx.compose.material3.TextButton(onClick = onDismiss) {
                Text(stringResource(R.string.cluster_rename_cancel))
            }
        },
    )
}

@Composable
private fun ValueRow(label: String, value: String) {
    Row(
        Modifier.fillMaxWidth().heightIn(min = 48.dp).padding(horizontal = 16.dp, vertical = 10.dp).semantics(mergeDescendants = true) {},
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Text(label, color = Kp.colors.text)
        Text(value, Modifier.weight(1f).padding(start = 12.dp), color = Kp.colors.secondary, textAlign = TextAlign.End)
    }
}

@Composable
private fun PushSection(
    state: PushState,
    switches: PushSwitches,
    busy: Boolean,
    blocked: Boolean,
    silenceSupported: Boolean,
    noticesSupported: Boolean,
    certNoticesSupported: Boolean,
    nodeNoticesSupported: Boolean,
    supportNoticesSupported: Boolean,
    onChange: (PushSwitches) -> Unit,
    onRetry: () -> Unit,
    onOpenSettings: () -> Unit,
) {
    val footer = if (state != PushState.Ready) {
        null
    } else {
        listOfNotNull(
            stringResource(R.string.push_footer),
            stringResource(R.string.push_unreachable_footer).takeIf { silenceSupported },
            stringResource(if (noticesSupported) R.string.push_cve_footer else R.string.push_cve_unsupported),
            stringResource(R.string.push_cert_unsupported).takeIf { !certNoticesSupported },
            stringResource(R.string.push_node_footer),
            stringResource(R.string.push_node_unsupported).takeIf { !nodeNoticesSupported },
            stringResource(R.string.push_support_footer),
            stringResource(R.string.push_support_unsupported).takeIf { !supportNoticesSupported },
        ).joinToString("\n\n")
    }
    // Details gibt es nur zu Rot, Gelb, Grün, Sicherheitslücken, Zertifikaten, verschwundenen Nodes und Support-Ende.
    val colours = switches.hasDetails
    fun set(next: PushSwitches) = onChange(if (next.hasDetails) next else next.copy(details = false))
    Section(stringResource(R.string.push_title), footer = footer) {
        when (state) {
            PushState.Ready -> {
                SwitchRow(stringResource(R.string.push_red), switches.red, !busy) { set(switches.copy(red = it)) }
                HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                SwitchRow(stringResource(R.string.push_yellow), switches.yellow, !busy) { set(switches.copy(yellow = it)) }
                HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                SwitchRow(stringResource(R.string.push_green), switches.green, !busy) { set(switches.copy(green = it)) }
                HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                SwitchRow(stringResource(R.string.push_details), switches.details, !busy && colours) { set(switches.copy(details = it)) }
                // Ältere, selbst betriebene Relays kennen den Schalter nicht.
                if (silenceSupported) {
                    HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                    SwitchRow(stringResource(R.string.push_unreachable), switches.unreachable, !busy) { set(switches.copy(unreachable = it)) }
                }
                // Älterer Relay ohne Hinweise: Auswahl gesperrt (die App fragt täglich neu), Grund im Fußtext.
                HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                CveThresholdRow(switches.cveMin, !busy && noticesSupported) { set(switches.copy(cveMin = it)) }
                // Relay, der nur `cve` kennt: ebenso gesperrt (die App fragt täglich neu), Grund im Fußtext.
                HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                CertThresholdRow(switches.certMin, !busy && certNoticesSupported) { set(switches.copy(certMin = it)) }
                // Relay ohne `node`: ebenso gesperrt (die App fragt täglich neu), Grund im Fußtext.
                HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                SwitchRow(stringResource(R.string.push_node), switches.nodeMin != NodeThreshold.OFF, !busy && nodeNoticesSupported) {
                    set(switches.copy(nodeMin = if (it) NodeThreshold.LOST else NodeThreshold.OFF))
                }
                // Relay ohne `support`: ebenso gesperrt.
                HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                SwitchRow(stringResource(R.string.push_support), switches.supportMin != SupportThreshold.OFF, !busy && supportNoticesSupported) {
                    set(switches.copy(supportMin = if (it) SupportThreshold.DUE else SupportThreshold.OFF))
                }
                if (blocked && switches.anyOn) {
                    HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                    HintText(stringResource(R.string.push_blocked))
                    ActionText(stringResource(R.string.push_open_settings), onOpenSettings)
                }
            }
            PushState.Loading -> Row(Modifier.fillMaxWidth().padding(16.dp), verticalAlignment = Alignment.CenterVertically) {
                CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
                Text(stringResource(R.string.push_loading), Modifier.padding(start = 12.dp), color = Kp.colors.secondary)
            }
            PushState.Disabled -> HintText(stringResource(R.string.push_disabled_hint))
            PushState.AgentTooOld -> HintText(stringResource(R.string.push_agent_too_old_hint))
            PushState.NotInBuild -> HintText(stringResource(R.string.push_not_in_build))
            is PushState.Failed -> {
                HintText(stringResource(R.string.push_failed) + " " + problemText(LocalResources.current, state.problem))
                ActionText(stringResource(R.string.push_retry), onRetry)
            }
        }
    }
}

@Composable
internal fun SwitchRow(label: String, checked: Boolean, enabled: Boolean, note: String? = null, onChange: (Boolean) -> Unit) {
    Row(
        Modifier
            .fillMaxWidth()
            .heightIn(min = 52.dp)
            .toggleable(value = checked, enabled = enabled, role = Role.Switch, onValueChange = onChange)
            .padding(horizontal = 16.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            Text(label, color = Kp.colors.text)
            note?.let { Text(it, style = MaterialTheme.typography.bodySmall, color = Kp.colors.secondary) }
        }
        Switch(checked = checked, onCheckedChange = null, enabled = enabled)
    }
}

/** Auswahl „Sicherheitslücken: Aus / ab mittel / ab hoch / ab kritisch“ (auch in der Voreinstellung). */
@Composable
internal fun CveThresholdRow(threshold: CveThreshold, enabled: Boolean, onChange: (CveThreshold) -> Unit) {
    val res = LocalResources.current
    ThresholdRow(stringResource(R.string.push_cve), CVE_THRESHOLD_TAG, threshold, CveThreshold.entries, { cveThreshold(res, it) }, enabled, onChange)
}

/** Auswahl „Zertifikate: Aus / Alle Stufen (ab 30 Tagen) / Nur 7 Tage und kürzer“ (auch in der Voreinstellung). */
@Composable
internal fun CertThresholdRow(threshold: CertThreshold, enabled: Boolean, onChange: (CertThreshold) -> Unit) {
    val res = LocalResources.current
    ThresholdRow(stringResource(R.string.push_cert), CERT_THRESHOLD_TAG, threshold, CertThreshold.entries, { certThreshold(res, it) }, enabled, onChange)
}

/** Zeile mit Auswahlmenü: Name links, gewählter Wert rechts; gesperrt, wenn [enabled] `false` ist. */
@Composable
private fun <T> ThresholdRow(label: String, tag: String, selected: T, options: List<T>, text: (T) -> String, enabled: Boolean, onChange: (T) -> Unit) {
    var open by androidx.compose.runtime.remember { androidx.compose.runtime.mutableStateOf(false) }
    Box(Modifier.fillMaxWidth().testTag(tag)) {
        Row(
            Modifier
                .fillMaxWidth()
                .heightIn(min = 52.dp)
                .clickable(enabled = enabled, role = Role.DropdownList) { open = true }
                .padding(horizontal = 16.dp, vertical = 8.dp)
                .semantics(mergeDescendants = true) {},
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(label, Modifier.weight(1f), color = if (enabled) Kp.colors.text else Kp.colors.secondary)
            Text(text(selected), color = Kp.colors.secondary)
            androidx.compose.material3.Icon(
                Icons.Filled.ArrowDropDown,
                contentDescription = null,
                tint = Kp.colors.secondary.copy(alpha = if (enabled) 1f else 0.5f),
            )
        }
        androidx.compose.material3.DropdownMenu(expanded = open, onDismissRequest = { open = false }) {
            options.forEach { t ->
                androidx.compose.material3.DropdownMenuItem(
                    text = { Text(text(t)) },
                    onClick = {
                        open = false
                        if (t != selected) onChange(t)
                    },
                    trailingIcon = if (t == selected) {
                        { androidx.compose.material3.Icon(Icons.Filled.Check, contentDescription = null) }
                    } else {
                        null
                    },
                )
            }
        }
    }
}

@Composable
private fun HintText(text: String) {
    Text(text, Modifier.fillMaxWidth().padding(16.dp), color = Kp.colors.secondary)
}

@Composable
private fun ActionText(text: String, onClick: () -> Unit) {
    Text(
        text,
        Modifier.fillMaxWidth().clickable(role = Role.Button, onClick = onClick).padding(16.dp),
        color = Kp.colors.accent,
        fontWeight = FontWeight.SemiBold,
    )
}

internal const val RENAME_PENCIL_TAG = "renamePencil"
internal const val CVE_THRESHOLD_TAG = "cveThreshold"
internal const val CERT_THRESHOLD_TAG = "certThreshold"
