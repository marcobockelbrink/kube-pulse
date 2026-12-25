package io.github.marcobockelbrink.kubepulse.ui

import androidx.annotation.StringRes
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.watch.WatchNotice
import io.github.marcobockelbrink.kubepulse.watch.WatchSettings
import java.util.UUID

/**
 * Seite „Uhr“: welche Cluster und welche Arten von Mitteilungen auf die Uhr kommen. Sie kann nur weglassen und ändert keine
 * Schalter der Cluster.
 */
@Composable
fun WatchSettingsScreen(
    rows: List<ClusterRow>,
    settings: WatchSettings,
    onSelect: (UUID, Boolean) -> Unit,
    onNotice: (WatchNotice, Boolean) -> Unit,
    onBack: () -> Unit,
) {
    Column(
        Modifier
            .fillMaxSize()
            .verticalScroll(rememberScrollState())
            .padding(horizontal = 20.dp)
            .padding(bottom = 28.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        BackButton(onBack)
        Text(stringResource(R.string.watch_title), fontSize = 30.sp, fontWeight = FontWeight.Bold, color = Kp.colors.text)
        Section(stringResource(R.string.watch_clusters), footer = stringResource(R.string.watch_clusters_footer)) {
            if (rows.isEmpty()) Text(stringResource(R.string.settings_no_clusters), Modifier.padding(16.dp), color = Kp.colors.secondary)
            rows.forEachIndexed { i, r ->
                if (i > 0) HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                val note = if (r.sleepAvailable) null else stringResource(R.string.watch_phone_only)
                SwitchRow(r.name, r.id !in settings.deselected, true, note) { onSelect(r.id, it) }
            }
        }
        Section(stringResource(R.string.watch_notifications), footer = stringResource(R.string.watch_notifications_footer)) {
            WatchNotice.entries.forEachIndexed { i, n ->
                if (i > 0) HorizontalDivider(Modifier.padding(start = 16.dp), color = Kp.colors.separator)
                SwitchRow(stringResource(noticeName(n)), n !in settings.muted, true) { onNotice(n, it) }
            }
        }
        Section(stringResource(R.string.watch_face)) {
            Text(stringResource(R.string.watch_face_text), Modifier.fillMaxWidth().padding(16.dp), color = Kp.colors.text)
        }
    }
}

@StringRes
private fun noticeName(n: WatchNotice): Int = when (n) {
    WatchNotice.STATUS -> R.string.watch_notice_status
    WatchNotice.CVE -> R.string.push_cve
    WatchNotice.CERT -> R.string.push_cert
    WatchNotice.NODE -> R.string.push_node
    WatchNotice.SUPPORT -> R.string.push_support
}
