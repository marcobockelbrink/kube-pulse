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
import io.github.marcobockelbrink.kubepulse.store.KeystoreSealer
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.watch.DataLayer
import io.github.marcobockelbrink.kubepulse.watch.WatchFeed
import io.github.marcobockelbrink.kubepulse.watch.WatchHost
import io.github.marcobockelbrink.kubepulse.watch.WatchPublisher
import java.io.File
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.widget.WidgetData
import io.github.marcobockelbrink.kubepulse.widget.WidgetHost
import io.github.marcobockelbrink.kubepulse.widget.Widgets
import kotlinx.coroutines.flow.combine
import java.util.UUID
import okhttp3.OkHttpClient

/**
 * Hält Modell, Anmeldung und Sperre für die ganze Prozess-Lebensdauer (sie überleben das Neuanlegen der
 * Activity, z. B. während der Custom Tab vorne ist). Vorder-/Hintergrund kommt vom Prozess-Lebenszyklus.
 */
class KubePulsApplication : Application(), AppGraph, PushHost, LoginHost, WidgetHost, WatchHost {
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

    private val widgets by lazy {
        WidgetData(environment.repository, environment.push?.takeIf { it.enabled }?.relay, getSharedPreferences(WidgetData.PREFS, Context.MODE_PRIVATE))
    }

    /** Rührt sich erst mit einer Uhr, auf der unsere Uhr-App ist. */
    private val watch by lazy {
        val layer = DataLayer(this)
        WatchFeed(
            appScope, Dispatchers.IO,
            publisher = { WatchPublisher(layer, SecureFile(File(filesDir, "watch_link.bin"), KeystoreSealer("kp.watch"))) },
            devices = layer,
            widgets = { widgets },
            repository = { environment.repository },
            resources = { resources },
            prefs = { getSharedPreferences("kp.settings", Context.MODE_PRIVATE) },
        )
    }

    override fun watchFeed(): WatchFeed = watch

    private var seenIds: Set<UUID>? = null

    /** Schreiben und Zeichnen der Widgets strikt nacheinander. */
    private val widgetWrites = Dispatchers.IO.limitedParallelism(1)

    /** Letzte frische Ablesung je Cluster in diesem Prozess (für den Gang in den Hintergrund). */
    @Volatile private var seen: Map<UUID, WidgetReading> = emptyMap()

    override fun widgetData(): WidgetData = widgets

    private fun publishWidgets(readings: Map<UUID, WidgetReading>, force: Boolean) {
        appScope.launch(widgetWrites) {
            // Ein Fehler beim Zeichnen oder Speichern darf nie die App beenden.
            runCatching { if (widgets.publish(readings, force)) Widgets.drawAll(this@KubePulsApplication, widgets) }
        }
    }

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
                models.onForeground(watch)
            }

            override fun onStop(owner: LifecycleOwner) {
                lock.onBackground()
                models.onBackground(watch)
                publishWidgets(seen, force = true)
            }
        })
        // Stand für die Widgets; die Demo zählt nie (`publish` nimmt ohnehin nur gespeicherte Cluster).
        appScope.launch {
            val m = models.value.filterNotNull().first()
            combine(m.clusters, m.isDemo) { rows, demo -> if (demo) null else rows }.filterNotNull().collect { rows ->
                val fresh = rows.mapNotNull { r ->
                    val at = (r.state as? ClusterState.Live)?.receivedAt ?: return@mapNotNull null
                    WidgetLight.of(r.display)?.let { r.id to WidgetReading(it, at) }
                }.toMap()
                val ids = rows.map { it.id }.toSet()
                val next = seen.filterKeys { it in ids } + fresh
                if (next == seen && ids == seenIds) return@collect
                seen = next
                seenIds = ids
                publishWidgets(next, force = false)
            }
        }
        appScope.launch { watch.attach(models.value.filterNotNull().first()) }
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

// Modell und Uhr erfahren Vorder- und Hintergrund in derselben Reihenfolge, auch wenn das Modell beim Kaltstart noch entsteht.

internal fun ModelHost<AppModel>.onForeground(watch: WatchFeed) = whenReady {
    it.onForeground()
    watch.onForeground()
}

internal fun ModelHost<AppModel>.onBackground(watch: WatchFeed) = whenReady {
    watch.onBackground(it.ownRows()) // bevor die Verbindungen enden
    it.onBackground()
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
