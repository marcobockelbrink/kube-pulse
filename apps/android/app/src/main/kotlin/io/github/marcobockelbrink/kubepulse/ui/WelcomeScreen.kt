package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Add
import androidx.compose.material.icons.filled.PlayArrow
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import io.github.marcobockelbrink.kubepulse.R

/** Begrüßung ohne Cluster: hinzufügen oder die Demo ansehen. */
@Composable
fun WelcomeContent(onAdd: () -> Unit, onStartDemo: () -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(12.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        PrimaryButton(stringResource(R.string.overview_add_first), onAdd, leading = { Icon(Icons.Filled.Add, null) })
        DemoStartButton(onStartDemo)
    }
}

/** „Demo ansehen“ mit kurzem Hinweis darunter (Begrüßung und Einstellungen). */
@Composable
fun DemoStartButton(onStart: () -> Unit) {
    Column(verticalArrangement = Arrangement.spacedBy(8.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        SecondaryButton(stringResource(R.string.demo_start), onStart, leading = { Icon(Icons.Filled.PlayArrow, null) })
        Text(
            stringResource(R.string.demo_start_hint),
            style = MaterialTheme.typography.bodySmall,
            textAlign = TextAlign.Center,
            color = Kp.colors.secondary,
        )
    }
}
