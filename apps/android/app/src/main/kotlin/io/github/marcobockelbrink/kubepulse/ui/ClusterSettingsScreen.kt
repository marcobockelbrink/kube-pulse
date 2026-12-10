package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.clickable
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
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
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.model.ClusterRow

/** Unterseite eines Clusters (iOS `ClusterSettingsView`): Name, Anmeldedienst, Agent-Version, Entfernen. */
@Composable
fun ClusterSettingsScreen(row: ClusterRow, isDemo: Boolean, busy: Boolean, onBack: () -> Unit, onRemove: () -> Unit) {
    var confirm by androidx.compose.runtime.remember { androidx.compose.runtime.mutableStateOf(false) }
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
            ValueRow(stringResource(R.string.cluster_name), config.name)
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            ValueRow(stringResource(R.string.cluster_issuer), config.issuer.host ?: config.issuer.toString())
            HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
            ValueRow(stringResource(R.string.cluster_agent_version), version)
        }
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
