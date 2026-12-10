package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Warning
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import io.github.marcobockelbrink.kubepulse.R

/**
 * Die verschlüsselte Ablage ist vorhanden, aber nicht lesbar: erklären, erneut versuchen, und – nur nach
 * ausdrücklicher Bestätigung – zurücksetzen (Datei und alle `kp.*`-Schlüssel der App löschen).
 */
@Composable
fun StoreUnavailableScreen(busy: Boolean, onRetry: () -> Unit, onReset: () -> Unit) {
    val k = Kp.colors
    var confirm by remember { mutableStateOf(false) }
    Column(
        Modifier.fillMaxSize().background(k.background).verticalScroll(rememberScrollState()).padding(28.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(16.dp, Alignment.CenterVertically),
    ) {
        Icon(Icons.Filled.Warning, contentDescription = null, tint = k.warningText, modifier = Modifier.size(48.dp))
        Text(
            stringResource(R.string.store_unavailable_title),
            style = MaterialTheme.typography.headlineSmall.copy(fontWeight = FontWeight.Bold),
            color = k.text,
            textAlign = TextAlign.Center,
        )
        Text(stringResource(R.string.store_unavailable_text), style = MaterialTheme.typography.bodyMedium, color = k.secondary, textAlign = TextAlign.Center)
        PrimaryButton(stringResource(R.string.store_retry), onRetry, Modifier.padding(top = 8.dp), enabled = !busy)
        TextButton(onClick = { confirm = true }, enabled = !busy, modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp)) {
            Text(stringResource(R.string.store_reset), color = k.error, fontWeight = FontWeight.SemiBold)
        }
        Text(stringResource(R.string.store_reset_hint), style = MaterialTheme.typography.bodySmall, color = k.secondary, textAlign = TextAlign.Center)
    }
    if (confirm) {
        AlertDialog(
            onDismissRequest = { confirm = false },
            title = { Text(stringResource(R.string.store_reset_confirm_title)) },
            text = { Text(stringResource(R.string.store_reset_confirm_text)) },
            confirmButton = {
                TextButton(onClick = {
                    confirm = false
                    onReset()
                }) { Text(stringResource(R.string.store_reset_confirm), color = k.error) }
            },
            dismissButton = { TextButton(onClick = { confirm = false }) { Text(stringResource(R.string.store_reset_cancel)) } },
        )
    }
}
