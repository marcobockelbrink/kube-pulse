package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.material.icons.Icons
import androidx.compose.material.icons.filled.Lock
import androidx.compose.material3.Button
import androidx.compose.material3.ButtonDefaults
import androidx.compose.material3.Icon
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.res.stringResource
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import io.github.marcobockelbrink.kubepulse.R

/**
 * Sperrbildschirm (iOS `LockView`): deckt alles ab und zeigt nichts vom Inhalt.
 * Ohne [onUnlock] nur die Abdeckung (App nicht im Vordergrund, nicht gesperrt).
 */
@Composable
fun LockScreen(onUnlock: (() -> Unit)?) {
    val k = Kp.colors
    Column(
        Modifier.fillMaxSize().background(k.background).padding(32.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(18.dp, Alignment.CenterVertically),
    ) {
        Box(Modifier.size(96.dp).clip(CircleShape).background(k.control), contentAlignment = Alignment.Center) {
            Icon(Icons.Filled.Lock, contentDescription = null, tint = k.text, modifier = Modifier.size(40.dp))
        }
        Text("Kube Pulse", style = MaterialTheme.typography.headlineSmall.copy(fontWeight = FontWeight.Bold), color = k.text)
        if (onUnlock == null) return@Column
        Text(stringResource(R.string.lock_locked), style = MaterialTheme.typography.bodyMedium, color = k.secondary)
        Button(
            onClick = onUnlock,
            modifier = Modifier.padding(top = 8.dp).heightIn(min = 50.dp),
            shape = CircleShape,
            colors = ButtonDefaults.buttonColors(containerColor = k.primaryButton, contentColor = k.primaryButtonText),
        ) {
            Text(stringResource(R.string.lock_unlock), modifier = Modifier.padding(horizontal = 16.dp), style = MaterialTheme.typography.titleMedium)
        }
    }
}
