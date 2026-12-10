package io.github.marcobockelbrink.kubepulse.login

import android.app.Activity
import android.content.Intent
import android.os.Bundle

/**
 * Nimmt die Redirect-URI `io.github.marcobockelbrink.kubepulse:/oauth/callback` aus dem Browser an und
 * reicht sie an die wartende [LoginActivity] weiter (die den Custom Tab dabei schließt). Ohne laufende
 * Anmeldung beendet sich die neue `LoginActivity` sofort; geprüft (`state`) wird erst beim Tausch.
 */
class RedirectActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        startActivity(
            Intent(this, LoginActivity::class.java)
                .setData(intent.data)
                .addFlags(Intent.FLAG_ACTIVITY_CLEAR_TOP or Intent.FLAG_ACTIVITY_SINGLE_TOP),
        )
        finish()
    }
}
