package io.github.marcobockelbrink.kubepulse

import android.app.Application
import android.content.Context
import android.content.Intent
import android.os.SystemClock
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricManager.Authenticators.BIOMETRIC_WEAK
import androidx.biometric.BiometricManager.Authenticators.DEVICE_CREDENTIAL
import androidx.core.content.edit
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.ProcessLifecycleOwner
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.login.CustomTabsLogin
import io.github.marcobockelbrink.kubepulse.login.LoginActivity
import io.github.marcobockelbrink.kubepulse.login.OidcAuthCodeFlow
import io.github.marcobockelbrink.kubepulse.model.AppLock
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.LockSettings
import io.github.marcobockelbrink.kubepulse.model.productionEnvironment
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.launch
import okhttp3.OkHttpClient

/**
 * Hält Modell, Anmeldung und Sperre für die ganze Prozess-Lebensdauer (sie überleben das Neuanlegen der
 * Activity, z. B. während der Custom Tab vorne ist). Vorder-/Hintergrund kommt vom Prozess-Lebenszyklus.
 */
class KubePulsApplication : Application() {
    private val appScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val oidc by lazy { OidcClient(OkHttpClient()) }

    val login: CustomTabsLogin by lazy {
        CustomTabsLogin(OidcAuthCodeFlow(oidc), Dispatchers.IO) { request ->
            startActivity(LoginActivity.intent(this, request).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        }
    }

    val model: AppModel by lazy { AppModel(productionEnvironment(this, oidc, login), appScope) }

    val lock: AppLock by lazy {
        AppLock(PrefsLockSettings(this), { canAuthenticate(this) }, SystemClock::elapsedRealtime, appScope, Dispatchers.IO)
    }

    override fun onCreate() {
        super.onCreate()
        ProcessLifecycleOwner.get().lifecycle.addObserver(object : DefaultLifecycleObserver {
            override fun onStart(owner: LifecycleOwner) {
                model.onForeground()
                lock.onForeground()
            }

            override fun onStop(owner: LifecycleOwner) {
                model.onBackground()
                lock.onBackground()
            }
        })
        // Rücksprung aus dem Browser nach einem Prozess-Tod: Anmeldung fortsetzen.
        appScope.launch {
            login.resumable.filterNotNull().collect { request ->
                model.resumeLogin(request.config).join()
                login.dropOrphan()
            }
        }
    }

    companion object {
        /** Fingerabdruck/Gesicht oder Displaysperre eingerichtet? (Sonst sperrt die App nie.) */
        fun canAuthenticate(context: Context): Boolean = try {
            BiometricManager.from(context).canAuthenticate(BIOMETRIC_WEAK or DEVICE_CREDENTIAL) == BiometricManager.BIOMETRIC_SUCCESS
        } catch (_: RuntimeException) {
            false
        }
    }
}

/** Schalter der App-Sperre in den SharedPreferences (kein Geheimnis; Sicherung ist ohnehin aus). */
private class PrefsLockSettings(private val context: Context) : LockSettings {
    private val prefs get() = context.getSharedPreferences("kp.settings", Context.MODE_PRIVATE)
    override fun load(): Boolean = prefs.getBoolean(KEY, true)
    override fun save(enabled: Boolean) {
        prefs.edit(commit = true) { putBoolean(KEY, enabled) }
    }

    private companion object {
        const val KEY = "lockEnabled"
    }
}
