package io.github.marcobockelbrink.kubepulse.model

import android.content.Context
import android.os.UserManager
import io.github.marcobockelbrink.kubepulse.agent.AgentWiring
import io.github.marcobockelbrink.kubepulse.agent.ElapsedRealtime
import io.github.marcobockelbrink.kubepulse.agent.Enroller
import io.github.marcobockelbrink.kubepulse.BuildConfig
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.push.RelayClient
import io.github.marcobockelbrink.kubepulse.push.AndroidNotificationAccess
import io.github.marcobockelbrink.kubepulse.push.FirebaseTokens
import io.github.marcobockelbrink.kubepulse.push.PushServices
import io.github.marcobockelbrink.kubepulse.push.RelayClientApi
import okhttp3.OkHttpClient
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.security.DeviceKeys
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.EventLogs
import io.github.marcobockelbrink.kubepulse.store.KeystoreSealer
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import java.io.File
import java.io.IOException
import java.util.UUID

/** Ort der verschlüsselten Ablage: No-Backup-Verzeichnis (nie in Backups oder Gerätewechseln). */
fun storeFile(context: Context): File = File(context.noBackupFilesDir, "kube-puls-store.bin")

/**
 * Echte Abhängigkeiten: verschlüsselte Ablage (Keystore-AES-GCM), Geräteschlüssel in StrongBox/TEE,
 * gRPC mit gepinntem mTLS, `PulseWatcher` mit `elapsedRealtime` (läuft im Tiefschlaf weiter), Push über
 * Relay und FCM. Blockiert (Dateipfad, TLS, Keystore-Hüllen): nie auf Main aufrufen.
 */
fun productionEnvironment(context: Context, oidc: OidcClient, login: LoginProvider): AppEnvironment {
    val userManager = context.getSystemService(UserManager::class.java)
    val repository = ClusterRepository(
        SecureFile(storeFile(context), KeystoreSealer()),
        // Vor dem ersten Entsperren (z. B. Start durch eine Push-Nachricht) nie als Neuinstallation werten.
        userUnlocked = { userManager?.isUserUnlocked ?: false },
        wipeKeys = DeviceKeys::wipeAppEntries,
    )
    val enroller = Enroller()
    val deviceKeys = DeviceKeys()
    return AppEnvironment(
        repository = repository,
        keys = deviceKeys,
        oidc = oidc,
        login = login,
        enroller = { config, token, idToken, key -> enroller.enroll(config, token, idToken, key) },
        pulseSources = { config, identity -> AgentWiring.pulseSource(config, identity) },
        timeSource = ElapsedRealtime().timeSource,
        push = PushServices(
            enabled = BuildConfig.PUSH_ENABLED,
            // Eigener OkHttp-Client (RelayClient setzt Zeitgrenzen, keine Weiterleitungen, nur https).
            relay = RelayClientApi(RelayClient(OkHttpClient())),
            fcm = FirebaseTokens(BuildConfig.PUSH_ENABLED),
            configs = AgentWiring.pushConfigs(),
            notifications = AndroidNotificationAccess(context.applicationContext),
        ),
        inviteKeys = deviceKeys,
        invitations = enroller,
        inviteMarker = PrefsInviteMarker(context.applicationContext),
        settings = AgentWiring.clusterSettings(),
        eventSource = AgentWiring.eventSource(),
        eventLog = EventLogs.of(context),
        demoProductionName = demoProductionName(context),
    )
}

/** Name of the first demo cluster from the resources, so in the app's current language. */
fun demoProductionName(context: Context): () -> String = { context.getString(R.string.demo_cluster_production) }

/**
 * Vermerk „Einlösung läuft“ in den App-Einstellungen (`kp.invite`, nur Cluster-IDs, nichts Geheimes; Sicherungen
 * schließen alle SharedPreferences aus). Hinzufügen schreibt **synchron** (`commit()`), damit der Vermerk vor dem
 * Senden auf dem Datenträger steht.
 */
// `edit { }` (KTX) verbirgt das Ergebnis von commit(); hier muss ein gescheitertes Speichern gemeldet werden.
@android.annotation.SuppressLint("UseKtx")
class PrefsInviteMarker(private val openPrefs: () -> android.content.SharedPreferences) : InviteMarker {
    constructor(context: android.content.Context) : this({ context.getSharedPreferences("kp.invite", android.content.Context.MODE_PRIVATE) })

    private val prefs get() = openPrefs()

    private fun read(): List<String> = prefs.getString(KEY, null)?.split(',')?.filter { it.isNotEmpty() } ?: emptyList()

    override fun entries(): List<String> = synchronized(LOCK) { read() }

    override fun add(id: UUID) = synchronized(LOCK) {
        val list = read()
        if (id.toString() in list) return
        if (!prefs.edit().putString(KEY, (list + id.toString()).joinToString(",")).commit()) throw IOException("invite marker not saved")
    }

    override fun remove(entry: String) {
        synchronized(LOCK) {
            val list = read()
            if (entry !in list) return
            if (!prefs.edit().putString(KEY, (list - entry).joinToString(",")).commit()) throw IOException("invite marker not saved")
        }
    }

    private companion object {
        const val KEY = "inFlight"
        val LOCK = Any()
    }
}
