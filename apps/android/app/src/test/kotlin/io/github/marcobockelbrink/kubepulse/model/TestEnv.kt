package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.agent.ClientIdentity
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSource
import io.github.marcobockelbrink.kubepulse.security.DeviceKeyMissing
import io.github.marcobockelbrink.kubepulse.security.IssuerKeys
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.store.Sealer
import io.github.marcobockelbrink.kubepulse.store.StoredChain
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import okhttp3.Dispatcher
import okhttp3.Dns
import java.net.InetAddress
import okhttp3.OkHttpClient
import java.io.File
import java.net.URI
import java.net.UnknownHostException
import java.nio.file.Files
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.PrivateKey
import java.security.SecureRandom
import java.security.Signature
import java.security.interfaces.ECPublicKey
import java.security.spec.ECGenParameterSpec
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.time.ZoneOffset
import java.util.UUID
import java.util.concurrent.AbstractExecutorService
import java.util.concurrent.TimeUnit
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec
import kotlin.random.Random

const val ISSUER = "https://login.example.org/realms/kube-pulse"

/** Software-AES-GCM statt Keystore (Robolectric hat keinen); zählt jeden Zugriff. */
class SoftSealer : Sealer {
    private val key: SecretKey = KeyGenerator.getInstance("AES").apply { init(256) }.generateKey()
    var seals = 0
    var opens = 0

    override fun seal(plain: ByteArray): ByteArray {
        seals++
        val iv = ByteArray(12).also { SecureRandom().nextBytes(it) }
        val c = Cipher.getInstance("AES/GCM/NoPadding").apply { init(Cipher.ENCRYPT_MODE, key, GCMParameterSpec(128, iv)) }
        return iv + c.doFinal(plain)
    }

    override fun open(sealed: ByteArray): ByteArray {
        opens++
        val c = Cipher.getInstance("AES/GCM/NoPadding")
            .apply { init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(128, sealed, 0, 12)) }
        return c.doFinal(sealed, 12, sealed.size - 12)
    }
}

/** Geräteschlüssel in Software; zählt jeden Zugriff. [existingError] simuliert einen kaputten Keystore. */
class FakeKeys : IssuerKeys {
    private val keys = HashMap<String, KeyPair>()
    var calls = 0
    var existingError: Exception? = null

    private fun material(kp: KeyPair) = DeviceKeyMaterial(kp.public as ECPublicKey) { data ->
        Signature.getInstance("SHA256withECDSA").run {
            initSign(kp.private)
            update(data)
            sign()
        }
    }

    override fun forIssuer(issuer: String): DeviceKeyMaterial {
        calls++
        return material(keys.getOrPut(issuer) { newKeyPair() })
    }

    override fun existing(issuer: String): DeviceKeyMaterial {
        calls++
        existingError?.let { throw it }
        return material(keys[issuer] ?: throw DeviceKeyMissing())
    }

    override fun privateKey(issuer: String): PrivateKey {
        calls++
        return keys[issuer]?.private ?: throw DeviceKeyMissing()
    }

    override fun has(issuer: String): Boolean {
        calls++
        return issuer in keys
    }

    override fun delete(issuer: String) {
        calls++
        keys.remove(issuer)
    }

    companion object {
        fun newKeyPair(): KeyPair = KeyPairGenerator.getInstance("EC").apply { initialize(ECGenParameterSpec("secp256r1")) }.generateKeyPair()
    }
}

/** Führt OkHttp-Aufrufe sofort im aufrufenden Thread aus (deterministisch mit virtueller Zeit). */
object DirectExecutor : AbstractExecutorService() {
    override fun execute(command: Runnable) = command.run()
    override fun shutdown() {}
    override fun shutdownNow(): MutableList<Runnable> = mutableListOf()
    override fun isShutdown() = false
    override fun isTerminated() = false
    override fun awaitTermination(timeout: Long, unit: TimeUnit) = true
}

class FixedRandom(private val value: Double) : Random() {
    override fun nextBits(bitCount: Int): Int = 0
    override fun nextDouble(): Double = value
}

fun testConfig(name: String, issuer: String = ISSUER, id: UUID = UUID.nameUUIDFromBytes(name.toByteArray())) = ClusterConfig(
    id = id,
    name = name,
    addr = "${name.lowercase()}.example.org:9090",
    enrollAddr = "${name.lowercase()}.example.org:9443",
    issuer = URI(issuer),
    clientId = "kube-pulse",
    serverCaDer = byteArrayOf(1, 2, 3),
)

/** Echte Ablage in einer temporären Datei, alles andere als zählende Attrappen. */
@OptIn(ExperimentalCoroutinesApi::class)
class TestEnv(private val test: TestScope) {
    val dir: File = Files.createTempDirectory("kp-store").toFile()
    val file = File(dir, "store.bin")
    val sealer = SoftSealer()
    var wipes = 0
    val repo = ClusterRepository(SecureFile(file, sealer)) { wipes++ }
    val keys = FakeKeys()
    var dnsCalls = 0
    var logins = 0
    var enrolls = 0
    var sourceOpens = 0

    val clock: Clock = object : Clock() {
        private val start = Instant.ofEpochSecond(1_800_000_000)
        override fun getZone() = ZoneOffset.UTC
        override fun withZone(zone: java.time.ZoneId?) = this
        override fun instant(): Instant = start.plusMillis(test.testScheduler.currentTime)
    }

    val oidc = OidcClient(
        OkHttpClient.Builder()
            .dispatcher(Dispatcher(DirectExecutor))
            .dns(object : Dns {
                override fun lookup(hostname: String): List<InetAddress> {
                    dnsCalls++
                    throw UnknownHostException("offline")
                }
            })
            .build(),
        clock,
    )

    val env = AppEnvironment(
        repository = repo,
        keys = keys,
        oidc = oidc,
        login = { _, _ -> logins++; throw LoginCancelled() },
        enroller = { _, _, _ -> enrolls++; throw IllegalStateException("no agent in tests") },
        pulseSources = { _: ClusterConfig, _: ClientIdentity ->
            object : PulseSource {
                override suspend fun open(token: String): Flow<PulseSnapshot> {
                    sourceOpens++
                    return flow { awaitCancellation() }
                }
            }
        },
        timeSource = test.testScheduler.timeSource,
        clock = clock,
        io = StandardTestDispatcher(test.testScheduler),
        random = FixedRandom(0.5),
    )

    fun model() = AppModel(env, test.backgroundScope)

    /** Neue Instanz auf derselben Datei (wie ein Neustart der App). */
    fun reopen(): ClusterRepository = ClusterRepository(SecureFile(file, sealer)) { wipes++ }.also { check(it.open()) }

    fun tokens(expiresIn: Duration = Duration.ofHours(1), refresh: String? = "refresh-1") = Tokens(
        accessToken = "access-1",
        refreshToken = refresh,
        idToken = null,
        expiresAt = clock.instant().plus(expiresIn),
        isBound = true,
        clientId = "kube-pulse",
    )

    /** Ein eingerichteter Cluster mit Schlüssel, Kette, Tokens und optional Push-Eintrag. */
    fun seed(
        config: ClusterConfig,
        tokens: Tokens? = tokens(),
        push: PushClusterConfig? = null,
        consent: Boolean = false,
    ): ClusterRecord {
        check(repo.open())
        val issuer = config.issuer.toString()
        keys.forIssuer(issuer)
        val now = clock.instant()
        val record = ClusterRecord(config, now, now.plus(Duration.ofDays(30)), "alice", null)
        repo.putCluster(record, StoredChain(listOf(byteArrayOf(9), byteArrayOf(8)), now.plus(Duration.ofDays(30))))
        tokens?.let { repo.saveTokens(issuer, it) }
        push?.let { repo.savePushConfig(config.id, it) }
        if (consent) repo.saveUnboundConsent(issuer)
        keys.calls = 0
        return record
    }
}
