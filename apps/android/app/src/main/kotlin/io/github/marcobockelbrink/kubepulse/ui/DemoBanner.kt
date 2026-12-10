package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.statusBars
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.semantics.heading
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.unit.dp
import io.github.marcobockelbrink.kubepulse.R

/**
 * Band oben in der Demo (iOS `DemoBanner`): „Demo · erfundene Daten“, „Eigenen Cluster hinzufügen“ und
 * „Beenden“. Bei wenig Platz bricht es um.
 */
@Composable
fun DemoBanner(onAddOwn: () -> Unit, onEnd: () -> Unit) {
    val k = Kp.colors
    FlowRow(
        Modifier
            .fillMaxWidth()
            .background(k.infoBackground)
            .windowInsetsPadding(WindowInsets.statusBars)
            .padding(horizontal = 16.dp, vertical = 6.dp),
        horizontalArrangement = Arrangement.spacedBy(8.dp),
        verticalArrangement = Arrangement.Center,
        itemVerticalAlignment = Alignment.CenterVertically,
    ) {
        Row(
            Modifier.heightIn(min = 40.dp).semantics(mergeDescendants = true) { heading() },
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Icon(Icons.Filled.PlayArrow, contentDescription = null, tint = k.infoText)
            Text(
                stringResource(R.string.demo_banner),
                color = k.infoText,
                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
            )
        }
        TextButton(onClick = onAddOwn) {
            Text(
                stringResource(R.string.demo_add_own),
                color = k.infoText,
                style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold, textDecoration = TextDecoration.Underline),
            )
        }
        Button(
            onClick = onEnd,
            shape = CircleShape,
            colors = ButtonDefaults.buttonColors(containerColor = k.infoText, contentColor = k.infoBackground),
        ) {
            Text(stringResource(R.string.demo_end), fontWeight = FontWeight.Bold)
        }
    }
}
