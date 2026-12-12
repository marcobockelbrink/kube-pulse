package io.github.marcobockelbrink.kubepulse.model

import android.content.Context
import android.os.UserManager
import io.github.marcobockelbrink.kubepulse.agent.AgentChannel
import io.github.marcobockelbrink.kubepulse.agent.ElapsedRealtime
import io.github.marcobockelbrink.kubepulse.agent.Enroller
import io.github.marcobockelbrink.kubepulse.agent.GrpcPulseSource
import io.github.marcobockelbrink.kubepulse.agent.PushConfigFetcher
import io.github.marcobockelbrink.kubepulse.BuildConfig
import io.github.marcobockelbrink.kubepulse.core.push.RelayClient
import io.github.marcobockelbrink.kubepulse.push.AndroidNotificationAccess
import io.github.marcobockelbrink.kubepulse.push.FirebaseTokens
import io.github.marcobockelbrink.kubepulse.push.PushServices
import io.github.marcobockelbrink.kubepulse.push.RelayClientApi
import okhttp3.OkHttpClient
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.security.DeviceKeys
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.KeystoreSealer
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import java.io.File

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
    return AppEnvironment(
        repository = repository,
        keys = DeviceKeys(),
        oidc = oidc,
        login = login,
        enroller = { config, token, idToken, key -> enroller.enroll(config, token, idToken, key) },
        pulseSources = { config, identity ->
            GrpcPulseSource(channels = { AgentChannel.open(config.addr, config.serverCaDer, identity) }, sendToken = !config.isInvite)
        },
        timeSource = ElapsedRealtime().timeSource,
        push = PushServices(
            enabled = BuildConfig.PUSH_ENABLED,
            // Eigener OkHttp-Client (RelayClient setzt Zeitgrenzen, keine Weiterleitungen, nur https).
            relay = RelayClientApi(RelayClient(OkHttpClient())),
            fcm = FirebaseTokens(BuildConfig.PUSH_ENABLED),
            configs = { config, identity, accessToken ->
                PushConfigFetcher({ AgentChannel.open(config.addr, config.serverCaDer, identity) }).fetch(accessToken)
            },
            notifications = AndroidNotificationAccess(context.applicationContext),
        ),
    )
}
