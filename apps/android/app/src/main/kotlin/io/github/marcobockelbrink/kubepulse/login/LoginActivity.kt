package io.github.marcobockelbrink.kubepulse.login

import android.app.Activity
import android.content.ActivityNotFoundException
import android.content.Context
import android.content.Intent
import android.os.Bundle
import androidx.browser.customtabs.CustomTabsIntent
import androidx.core.net.toUri

/** Die Application, die den Login-Dienst hält (in Tests ersetzbar). */
interface LoginHost {
    val login: CustomTabsLogin
}

/**
 * Hält die laufende Anmeldung (Anfrage im Intent, übersteht den Prozess-Tod) und öffnet den Custom Tab.
 * Kommt der Rücksprung ([RedirectActivity] → [onNewIntent]), geht er an [CustomTabsLogin]; kehrt der
 * Nutzer ohne Rücksprung zurück ([onResume] nach dem Start) oder wird sie endgültig beendet ([onDestroy]),
 * gilt die Anmeldung als abgebrochen.
 * Nicht exportiert: Nur die App selbst startet sie mit einer Anfrage.
 */
class LoginActivity : Activity() {
    private var request: LoginRequest? = null
    private var launched = false
    private var done = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        request = LoginRequest.fromBundle(intent.getBundleExtra(EXTRA_REQUEST))
        if (request == null) {
            // Fremder oder verspäteter Rücksprung ohne laufende Anmeldung: nichts tun.
            done = true
            finish()
            return
        }
        launched = savedInstanceState?.getBoolean(KEY_LAUNCHED) ?: false
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        val uri = intent.data?.toString()
        deliver(if (uri != null) LoginResult.Redirect(uri) else LoginResult.Cancelled)
    }

    override fun onResume() {
        super.onResume()
        if (done) return
        val r = request ?: return
        if (launched) {
            deliver(LoginResult.Cancelled) // Browser ohne Rücksprung geschlossen
            return
        }
        launched = true
        try {
            CustomTabsIntent.Builder().setShowTitle(true).build().launchUrl(this, r.authUrl.toUri())
        } catch (_: ActivityNotFoundException) {
            deliver(LoginResult.Failed)
        }
    }

    override fun onSaveInstanceState(outState: Bundle) {
        super.onSaveInstanceState(outState)
        outState.putBoolean(KEY_LAUNCHED, launched)
    }

    /**
     * Endgültig beendet (z. B. Aufgabe weggewischt), ohne dass ein Ergebnis gemeldet wurde: als Abbruch melden,
     * sonst wartete die Anmeldung ewig und „Anmelden …“ bliebe stehen. Neu anlegen (Drehen) meldet nichts.
     */
    override fun onDestroy() {
        if (isFinishing) report(LoginResult.Cancelled)
        super.onDestroy()
    }

    private fun deliver(result: LoginResult) {
        if (report(result)) finish()
    }

    /** Meldet [result] genau einmal; `false`, wenn schon gemeldet. */
    private fun report(result: LoginResult): Boolean {
        if (done) return false
        done = true
        request?.let { (application as? LoginHost)?.login?.onResult(it, result) }
        return true
    }

    companion object {
        private const val EXTRA_REQUEST = "kp.login.request"
        private const val KEY_LAUNCHED = "kp.login.launched"

        fun intent(context: Context, request: LoginRequest): Intent =
            Intent(context, LoginActivity::class.java).putExtra(EXTRA_REQUEST, request.toBundle())
    }
}
