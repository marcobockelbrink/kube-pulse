package io.github.marcobockelbrink.kubepulse

import android.app.Application
import android.app.KeyguardManager
import android.content.Context
import android.content.Intent
import android.os.SystemClock
import androidx.biometric.BiometricManager
import androidx.biometric.BiometricManager.Authenticators.BIOMETRIC_WEAK
import androidx.biometric.BiometricManager.Authenticators.DEVICE_CREDENTIAL
import androidx.core.content.edit
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.DefaultLifecycleObserver
import androidx.lifecycle.LifecycleOwner
import androidx.lifecycle.ProcessLifecycleOwner
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.login.CustomTabsLogin
import io.github.marcobockelbrink.kubepulse.login.LoginActivity
import io.github.marcobockelbrink.kubepulse.login.LoginHost
import io.github.marcobockelbrink.kubepulse.login.OidcAuthCodeFlow
import io.github.marcobockelbrink.kubepulse.model.AppLock
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.LockSettings
import io.github.marcobockelbrink.kubepulse.model.ModelHost
import io.github.marcobockelbrink.kubepulse.model.ScreenLock
import io.github.marcobockelbrink.kubepulse.model.productionEnvironment
import io.github.marcobockelbrink.kubepulse.push.PushHost
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import okhttp3.OkHttpClient

/**
 * Hält Modell, Anmeldung und Sperre für die ganze Prozess-Lebensdauer (sie überleben das Neuanlegen der
 * Activity, z. B. während der Custom Tab vorne ist). Vorder-/Hintergrund kommt vom Prozess-Lebenszyklus.
 */
class KubePulsApplication : Application(), AppGraph, PushHost, LoginHost {
    private val appScope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)

    /** OkHttp richtet beim Bauen TLS und Vertrauensspeicher ein: nur auf IO anfassen. */
    private val oidc by lazy { OidcClient(OkHttpClient()) }

    override val login: CustomTabsLogin by lazy {
        CustomTabsLogin(OidcAuthCodeFlow { oidc }, Dispatchers.IO) { request ->
            startActivity(LoginActivity.intent(this, request).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK))
        }
    }

    /**
     * Die eine Umgebung des Prozesses (eine Ablage für Modell und FCM-Dienst). Ablage-Pfad (legt das
     * Verzeichnis an), OkHttp und Keystore-Hüllen entstehen auf IO bzw. dem Firebase-Thread, nie auf Main.
     */
    private val environment by lazy { productionEnvironment(this, oidc, login) }

    private lateinit var models: ModelHost<AppModel>
    override val model: StateFlow<AppModel?> get() = models.value

    override val lock: AppLock by lazy {
        AppLock(PrefsLockSettings(this), { screenLock(this) }, SystemClock::elapsedRealtime, appScope, Dispatchers.IO)
    }

    override fun prompter(activity: FragmentActivity, onResult: (Boolean) -> Unit): Prompter = BiometricPrompter(activity, onResult)

    override fun onCreate() {
        super.onCreate()
        models = ModelHost(appScope, Dispatchers.IO) { AppModel(environment, appScope) }
        ProcessLifecycleOwner.get().lifecycle.addObserver(object : DefaultLifecycleObserver {
            override fun onStart(owner: LifecycleOwner) {
                // Sperre zuerst und synchron: vor dem ersten Bild entschieden.
                lock.onForeground()
                models.whenReady { it.onForeground() }
            }

            override fun onStop(owner: LifecycleOwner) {
                lock.onBackground()
                models.whenReady { it.onBackground() }
            }
        })
        // Rücksprung aus dem Browser nach einem Prozess-Tod: Anmeldung fortsetzen.
        appScope.launch {
            login.resumable.filterNotNull().collect { request ->
                val m = models.value.filterNotNull().first()
                m.resumeLogin(request.config).join()
                login.dropOrphan()
            }
        }
    }

    override fun pushRepository(): ClusterRepository = environment.repository

    override fun onNewFcmToken(token: String) {
        appScope.launch { models.whenReady { it.onNewFcmToken(token) } }
    }

    companion object {
        /**
         * Displaysperre eingerichtet? Blockierend (auf IO aufrufen).
         *
         * - [ScreenLock.NO_SCREEN_LOCK] nur bei `KeyguardManager.isDeviceSecure == false` (wie iOS `passcodeNotSet`).
         * - Jeder Fehlerstatus, jede Ausnahme oder fehlende Antwort ist [ScreenLock.UNKNOWN]: Sperre bleibt.
         */
        fun screenLock(context: Context): ScreenLock = try {
            val keyguard = context.getSystemService(KeyguardManager::class.java)
            when {
                keyguard == null -> ScreenLock.UNKNOWN
                !keyguard.isDeviceSecure -> ScreenLock.NO_SCREEN_LOCK
                BiometricManager.from(context).canAuthenticate(BIOMETRIC_WEAK or DEVICE_CREDENTIAL) == BiometricManager.BIOMETRIC_SUCCESS -> ScreenLock.AVAILABLE
                else -> ScreenLock.UNKNOWN
            }
        } catch (_: RuntimeException) {
            ScreenLock.UNKNOWN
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
