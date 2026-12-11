package io.github.marcobockelbrink.kubepulse.ui

import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.model.AppEnvironment
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.FakeKeys
import io.github.marcobockelbrink.kubepulse.model.LoginCancelled
import io.github.marcobockelbrink.kubepulse.model.SoftSealer
import io.github.marcobockelbrink.kubepulse.push.PushServices
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.store.Sealer
import io.github.marcobockelbrink.kubepulse.store.StoredChain
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import okhttp3.OkHttpClient
import java.io.File
import java.nio.file.Files
import java.security.GeneralSecurityException
import java.time.Clock
import java.time.Duration
import kotlin.time.TimeSource

/** Ablage, die sich (noch) nicht entschlüsseln lässt – wie ein verlorener `kp.store`-Schlüssel. */
class BrokenSealer(private val inner: Sealer = SoftSealer()) : Sealer {
    var broken = true
    override fun seal(plain: ByteArray): ByteArray = inner.seal(plain)
    override fun open(sealed: ByteArray): ByteArray {
        if (broken) throw GeneralSecurityException("key gone")
        return inner.open(sealed)
    }
}

/**
 * Modell für Compose-Tests unter Robolectric: Modell auf `Dispatchers.Main` (Main-Looper), Arbeit
 * unmittelbar (die Tests prüfen Oberfläche, nicht Threads), keine Verbindungen.
 */
class UiEnv(val sealer: Sealer = SoftSealer(), push: PushServices? = null) {
    val dir: File = Files.createTempDirectory("kp-ui").toFile()
    val file = File(dir, "store.bin")
    var wipes = 0
    val repo = ClusterRepository(SecureFile(file, sealer)) { wipes++ }
    val keys = FakeKeys()
    val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main)

    val env = AppEnvironment(
        repository = repo,
        keys = keys,
        oidc = OidcClient(OkHttpClient()),
        login = { _, _ -> throw LoginCancelled() },
        enroller = { _, _, _, _ -> throw IllegalStateException("no agent in ui tests") },
        pulseSources = null,
        timeSource = TimeSource.Monotonic,
        clock = Clock.systemUTC(),
        io = Dispatchers.Unconfined,
        push = push,
    )

    fun model() = AppModel(env, scope)

    /** Ein eingerichteter Cluster (vor dem Modell anlegen). */
    fun seed(config: ClusterConfig): ClusterRecord {
        check(repo.open())
        val now = Clock.systemUTC().instant()
        val record = ClusterRecord(config, now, now.plus(Duration.ofDays(30)), "alice", null)
        repo.putCluster(record, StoredChain(listOf(byteArrayOf(9)), now.plus(Duration.ofDays(30))))
        return record
    }

    /** Eine Ablage-Datei schreiben, die der [BrokenSealer] dann nicht lesen kann. */
    fun writeUnreadableStore(config: ClusterConfig) {
        val b = sealer as BrokenSealer
        val writer = ClusterRepository(SecureFile(file, b)) {}
        check(writer.open())
        val now = Clock.systemUTC().instant()
        writer.putCluster(ClusterRecord(config, now, now.plus(Duration.ofDays(30)), null, null), StoredChain(listOf(byteArrayOf(9)), now))
    }

    fun close() = scope.cancel()
}
