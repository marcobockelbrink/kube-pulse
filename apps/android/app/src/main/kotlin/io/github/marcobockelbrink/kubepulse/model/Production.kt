package io.github.marcobockelbrink.kubepulse.model

import android.content.Context
import io.github.marcobockelbrink.kubepulse.agent.AgentChannel
import io.github.marcobockelbrink.kubepulse.agent.ElapsedRealtime
import io.github.marcobockelbrink.kubepulse.agent.Enroller
import io.github.marcobockelbrink.kubepulse.agent.GrpcPulseSource
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.security.DeviceKeys
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.KeystoreSealer
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import okhttp3.OkHttpClient
import java.io.File

/** Ort der verschlüsselten Ablage: No-Backup-Verzeichnis (nie in Backups oder Gerätewechseln). */
fun storeFile(context: Context): File = File(context.noBackupFilesDir, "kube-puls-store.bin")

/**
 * Echte Abhängigkeiten: verschlüsselte Ablage (Keystore-AES-GCM), Geräteschlüssel in StrongBox/TEE,
 * gRPC mit gepinntem mTLS, `PulseWatcher` mit `elapsedRealtime` (läuft im Tiefschlaf weiter).
 */
fun productionEnvironment(context: Context, login: LoginProvider): AppEnvironment {
    val repository = ClusterRepository(SecureFile(storeFile(context), KeystoreSealer()), DeviceKeys::wipeAppEntries)
    val enroller = Enroller()
    return AppEnvironment(
        repository = repository,
        keys = DeviceKeys(),
        oidc = OidcClient(OkHttpClient()),
        login = login,
        enroller = { config, token, key -> enroller.enroll(config, token, key) },
        pulseSources = { config, identity ->
            GrpcPulseSource { AgentChannel.open(config.addr, config.serverCaDer, identity) }
        },
        timeSource = ElapsedRealtime().timeSource,
    )
}
