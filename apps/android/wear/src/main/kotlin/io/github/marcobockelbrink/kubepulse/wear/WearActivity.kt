package io.github.marcobockelbrink.kubepulse.wear

import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.compose.setContent
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.remember
import androidx.wear.compose.foundation.LocalAmbientModeManager
import androidx.wear.compose.foundation.rememberAmbientModeManager
import io.github.marcobockelbrink.kubepulse.wear.ui.WearApp

class WearActivity : ComponentActivity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        val app = application as WearApplication
        setContent { WithAmbientMode { WearApp(app.model, app.clock) } }
    }
}

/**
 * Ab Wear OS 6 bleibt die App im Dauerdisplay stehen (targetSdk 36) und muss dort weiterrechnen. Wear OS 3 bis 5 zeigen erst ein
 * unscharfes Bild der angehaltenen App mit der Uhrzeit und später das Zifferblatt; solange kann eine abgelaufene Farbe unscharf
 * stehen bleiben. Dort trotzdem nicht einschalten: Die Klassen dafür gehören zum System und können fehlen (`wear-sdk`).
 */
@Composable
private fun WithAmbientMode(content: @Composable () -> Unit) {
    val supported = remember {
        Build.VERSION.SDK_INT >= Build.VERSION_CODES.BAKLAVA && runCatching { Class.forName("com.google.wear.services.ambient.AmbientManager") }.isSuccess
    }
    if (supported) {
        CompositionLocalProvider(LocalAmbientModeManager provides rememberAmbientModeManager(), content)
    } else {
        content()
    }
}
