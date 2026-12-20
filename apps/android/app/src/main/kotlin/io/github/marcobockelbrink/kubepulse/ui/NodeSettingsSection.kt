package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.NodeGrace
import io.github.marcobockelbrink.kubepulse.model.SettingsState

/**
 * Abschnitt „Nodes“ der Cluster-Seite: Anlaufzeit neuer Nodes (2 bis 60 min) und Wartungsfrist gesperrter Nodes (5 bis
 * 240 min). Nur änderbar, wenn der Agent es dem Gerät erlaubt (`editable`); sonst gesperrt mit Hinweis. Ein Agent ohne
 * die Einstellungen ([SettingsState.Unsupported]) und ein noch nicht gelesener Stand zeigen nichts.
 */
@Composable
internal fun NodeSettingsSection(state: SettingsState?, onSave: (NodeGrace) -> Unit) {
    when (state) {
        null, SettingsState.Unsupported -> Unit
        SettingsState.Loading -> Section(stringResource(R.string.nodes_title)) {
            Row(Modifier.fillMaxWidth().padding(16.dp), verticalAlignment = Alignment.CenterVertically) {
                CircularProgressIndicator(Modifier.size(18.dp), strokeWidth = 2.dp)
            }
        }
        is SettingsState.Failed -> Section(stringResource(R.string.nodes_title)) {
            Text(problemText(LocalResources.current, state.problem), Modifier.fillMaxWidth().padding(16.dp), color = Kp.colors.secondary)
        }
        is SettingsState.Ready -> NodeSettingsReady(state, onSave)
    }
}

@Composable
private fun NodeSettingsReady(state: SettingsState.Ready, onSave: (NodeGrace) -> Unit) {
    val s = state.settings
    // Der Entwurf gilt, bis ein anderer Stand ankommt (gespeichert, neu geladen).
    var join by remember(s.grace, s.version) { mutableIntStateOf(s.grace.joinMinutes) }
    var maintenance by remember(s.grace, s.version) { mutableIntStateOf(s.grace.maintenanceMinutes) }
    val enabled = s.editable && !state.saving
    val draft = NodeGrace(join, maintenance)
    val footer = listOfNotNull(
        stringResource(R.string.nodes_footer),
        stringResource(R.string.nodes_readonly_hint).takeIf { !s.editable },
        stringResource(R.string.nodes_not_persisted_hint).takeIf { !s.persisted && s.version > 0 },
        stringResource(R.string.nodes_changed_hint).takeIf { state.changedMeanwhile },
        state.loadError?.let { problemText(LocalResources.current, it) },
    ).joinToString("\n\n")
    Section(stringResource(R.string.nodes_title), footer = footer) {
        MinutesRow(
            stringResource(R.string.nodes_join_grace), join, NodeGrace.JOIN_RANGE, step = 1, enabled = enabled,
            minusTag = JOIN_MINUS_TAG, plusTag = JOIN_PLUS_TAG,
        ) { join = it }
        HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
        MinutesRow(
            stringResource(R.string.nodes_maintenance_grace), maintenance, NodeGrace.MAINTENANCE_RANGE, step = 5, enabled = enabled,
            minusTag = MAINT_MINUS_TAG, plusTag = MAINT_PLUS_TAG,
        ) { maintenance = it }
        if (s.editable) {
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            val canSave = enabled && draft != s.grace && draft.isValid
            Text(
                stringResource(R.string.nodes_save),
                Modifier
                    .fillMaxWidth()
                    .clickable(enabled = canSave, role = Role.Button) { onSave(draft) }
                    .padding(16.dp),
                color = if (canSave) Kp.colors.accent else Kp.colors.secondary,
                fontWeight = FontWeight.SemiBold,
            )
        }
    }
}

/** Zeile „Name  −  10 min  +“; die Knöpfe halten den Wert in [range] und gehen in Schritten von [step]. */
@Composable
private fun MinutesRow(
    label: String,
    value: Int,
    range: IntRange,
    step: Int,
    enabled: Boolean,
    minusTag: String,
    plusTag: String,
    onChange: (Int) -> Unit,
) {
    val less = stringResource(R.string.nodes_less)
    val more = stringResource(R.string.nodes_more)
    Row(
        Modifier.fillMaxWidth().heightIn(min = 52.dp).padding(start = 16.dp, end = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Text(label, Modifier.weight(1f), color = if (enabled) Kp.colors.text else Kp.colors.secondary)
        TextButton(
            onClick = { onChange((value - step).coerceAtLeast(range.first)) },
            enabled = enabled && value > range.first,
            modifier = Modifier.testTag(minusTag).semantics { contentDescription = "$less: $label" },
        ) { Text("−") }
        Text(stringResource(R.string.nodes_minutes, value), color = Kp.colors.text)
        TextButton(
            onClick = { onChange((value + step).coerceAtMost(range.last)) },
            enabled = enabled && value < range.last,
            modifier = Modifier.testTag(plusTag).semantics { contentDescription = "$more: $label" },
        ) { Text("+") }
    }
}

internal const val JOIN_MINUS_TAG = "joinMinus"
internal const val JOIN_PLUS_TAG = "joinPlus"
internal const val MAINT_MINUS_TAG = "maintenanceMinus"
internal const val MAINT_PLUS_TAG = "maintenancePlus"
