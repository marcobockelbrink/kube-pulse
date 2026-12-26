package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.core.ServerCaFetchException

import io.github.marcobockelbrink.kubepulse.agent.ClientIdentity
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.eventlog.AgentHistory
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLog
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.channels.Channel
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import io.github.marcobockelbrink.kubepulse.agent.PushAvailability
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushException
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.RelaySupport
import io.github.marcobockelbrink.kubepulse.push.NotificationAccess
import io.github.marcobockelbrink.kubepulse.push.PushServices
import io.github.marcobockelbrink.kubepulse.push.RelayApi
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSource
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSourceException
import io.github.marcobockelbrink.kubepulse.security.DeviceKeyMissing
import io.github.marcobockelbrink.kubepulse.security.InviteKeys
import io.github.marcobockelbrink.kubepulse.security.IssuerKeys
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.store.Sealer
import io.github.marcobockelbrink.kubepulse.store.StoredChain
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.plus
import kotlin.coroutines.CoroutineContext
import io.github.marcobockelbrink.kubepulse.agent.EnrolledChain
import kotlinx.coroutines.awaitCancellation
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.TestScope
import okhttp3.Dispatcher
import okhttp3.tls.HeldCertificate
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
import java.security.PublicKey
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

/**
 * Merkt sich, auf welchem (markierten) Dispatcher gerade Code läuft, und sammelt Keystore-, Signatur-,
 * Ablage- und Netzzugriffe, die auf „main“ passieren.
 */
object ThreadMarks {
    val current = ThreadLocal<String?>()
    val onMain = mutableListOf<String>()
    var recorded = 0

    fun record(what: String) {
        recorded++
        if (current.get() == "main") onMain += what
    }

    fun reset() {
        onMain.clear()
        recorded = 0
    }
}

/**
 * Hält einen Block auf „io“ an, wenn [hold] für die Aufrufstelle `true` liefert (danach nicht mehr), bis [release].
 * So legt ein Test eine Nutzeraktion genau zwischen zwei Schritte einer laufenden Hintergrundarbeit.
 */
class HoldingDispatcher(private val delegate: CoroutineDispatcher, private val active: Boolean) : CoroutineDispatcher() {
    var hold: ((Array<StackTraceElement>) -> Boolean)? = null
        set(value) {
            require(active) { "TestEnv(holdableIo = true) setzen, sonst läuft io nicht über diese Hülle" }
            field = value
        }
    private var held: Pair<CoroutineContext, Runnable>? = null
    val holding: Boolean get() = held != null

    override fun dispatch(context: CoroutineContext, block: Runnable) {
        val h = hold
        if (h != null && h(Throwable().stackTrace)) {
            hold = null
            held = context to block
        } else {
            delegate.dispatch(context, block)
        }
    }

    fun release() {
        held?.let { (c, b) -> held = null; delegate.dispatch(c, b) }
    }
}

/** Testdispatcher mit Namen: setzt [ThreadMarks.current], solange ein Block darauf läuft. */
class MarkedDispatcher(private val delegate: CoroutineDispatcher, private val name: String) : CoroutineDispatcher() {
    override fun dispatch(context: CoroutineContext, block: Runnable) = delegate.dispatch(context) {
        val old = ThreadMarks.current.get()
        ThreadMarks.current.set(name)
        try {
            block.run()
        } finally {
            ThreadMarks.current.set(old)
        }
    }
}

/** Software-AES-GCM statt Keystore (Robolectric hat keinen); zählt jeden Zugriff. */
class SoftSealer : Sealer {
    private val key: SecretKey = KeyGenerator.getInstance("AES").apply { init(256) }.generateKey()
    var seals = 0
    var opens = 0

    /** Schreiben scheitert (z. B. Speicher voll); die Datei bleibt, wie sie war. */
    var failSeal = false

    override fun seal(plain: ByteArray): ByteArray {
        ThreadMarks.record("store write")
        if (failSeal) throw java.io.IOException("disk full")
        seals++
        val iv = ByteArray(12).also { SecureRandom().nextBytes(it) }
        val c = Cipher.getInstance("AES/GCM/NoPadding").apply { init(Cipher.ENCRYPT_MODE, key, GCMParameterSpec(128, iv)) }
        return iv + c.doFinal(plain)
    }

    override fun open(sealed: ByteArray): ByteArray {
        ThreadMarks.record("store read")
        opens++
        val c = Cipher.getInstance("AES/GCM/NoPadding")
            .apply { init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(128, sealed, 0, 12)) }
        return c.doFinal(sealed, 12, sealed.size - 12)
    }
}

/**
 * Geräteschlüssel in Software; zählt jeden Zugriff. [existingError] simuliert einen kaputten Keystore. Einladungen:
 * Schlüssel je Alias; [failCreate] lässt das Anlegen scheitern, [failDelete] das Löschen (z. B. Absturz davor),
 * [failDeletesAfter] erst nach so vielen gelungenen Löschungen.
 */
class FakeKeys : IssuerKeys, InviteKeys {
    private val keys = HashMap<String, KeyPair>()
    private val invite = LinkedHashMap<String, KeyPair>()
    var calls = 0
    var existingError: Exception? = null
    var failCreate = false
    var failDelete = false
    var failDeletesAfter: Int? = null
    var inviteCreates = 0

    /** Aufzählungen der Einladungs-Aliasse (Kosten der Reparatur). */
    var aliasListings = 0

    /** Ein vorübergehender Keystore-Fehler beim nächsten Lesen eines Einladungsschlüssels (kein verlorener Schlüssel). */
    var inviteKeyErrorOnce: Exception? = null

    /** Alle Einladungs-Aliasse (für Prüfungen). */
    fun inviteAliases(): Set<String> = invite.keys.toSet()

    fun invitePublic(alias: String): java.security.PublicKey? = invite[alias]?.public

    override fun createInviteKey(alias: String): DeviceKeyMaterial {
        ThreadMarks.record("keystore createInviteKey")
        calls++
        if (failCreate) throw java.security.ProviderException("keystore busy")
        inviteCreates++
        return material(newKeyPair().also { invite[alias] = it })
    }

    override fun inviteKey(alias: String): DeviceKeyMaterial {
        ThreadMarks.record("keystore inviteKey")
        calls++
        inviteKeyErrorOnce?.let { inviteKeyErrorOnce = null; throw it }
        return material(invite[alias] ?: throw DeviceKeyMissing())
    }

    override fun invitePrivateKey(alias: String): PrivateKey {
        ThreadMarks.record("keystore invitePrivateKey")
        calls++
        return invite[alias]?.private ?: throw DeviceKeyMissing()
    }

    override fun inviteAliases(clusterId: UUID): List<String> {
        ThreadMarks.record("keystore inviteAliases")
        calls++
        aliasListings++
        return invite.keys.filter { it.startsWith("kp.invite.$clusterId.") }
    }

    override fun deleteInviteKey(alias: String) {
        ThreadMarks.record("keystore deleteInviteKey")
        calls++
        if (failDelete) throw java.security.KeyStoreException("delete failed")
        failDeletesAfter?.let { n ->
            if (n <= 0) throw java.security.KeyStoreException("delete failed")
            failDeletesAfter = n - 1
        }
        invite.remove(alias)
    }

    private fun material(kp: KeyPair) = DeviceKeyMaterial(kp.public as ECPublicKey) { data ->
        ThreadMarks.record("sign")
        Signature.getInstance("SHA256withECDSA").run {
            initSign(kp.private)
            update(data)
            sign()
        }
    }

    override fun forIssuer(issuer: String): DeviceKeyMaterial {
        ThreadMarks.record("keystore forIssuer")
        calls++
        return material(keys.getOrPut(issuer) { newKeyPair() })
    }

    override fun existing(issuer: String): DeviceKeyMaterial {
        ThreadMarks.record("keystore existing")
        calls++
        existingError?.let { throw it }
        return material(keys[issuer] ?: throw DeviceKeyMissing())
    }

    override fun privateKey(issuer: String): PrivateKey {
        ThreadMarks.record("keystore privateKey")
        calls++
        return keys[issuer]?.private ?: throw DeviceKeyMissing()
    }

    override fun has(issuer: String): Boolean {
        ThreadMarks.record("keystore has")
        calls++
        return issuer in keys
    }

    override fun delete(issuer: String) {
        ThreadMarks.record("keystore delete")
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

/** Ungeprüftes ID-Token (nur Nutzlast zählt). */
fun idToken(user: String, sid: String?): String {
    val json = buildString {
        append("{\"preferred_username\":\"").append(user).append('"')
        sid?.let { append(",\"sid\":\"").append(it).append('"') }
        append('}')
    }
    return "e30." + java.util.Base64.getUrlEncoder().withoutPadding().encodeToString(json.toByteArray()) + ".sig"
}

/** Gültiger Einrichtungs-Link aus den gemeinsamen Testvektoren (Issuer [LINK_ISSUER]). */
fun validLink(): String {
    val dir = System.getProperty("kp.testdata") ?: error("kp.testdata not set")
    val root = kotlinx.serialization.json.Json.parseToJsonElement(File(dir, "setuplink/cases.json").readText())
    val first = (root as kotlinx.serialization.json.JsonObject)["valid"].let { it as kotlinx.serialization.json.JsonArray }[0]
    return ((first as kotlinx.serialization.json.JsonObject)["link"] as kotlinx.serialization.json.JsonPrimitive).content
}

/** Einrichtungs-Link v2 aus den gemeinsamen Testvektoren (Fingerabdruck von [linkCaDer]). */
fun validLinkV2(): String = casesLink("v2 basic")

/** Einladungs-Link v3 aus den gemeinsamen Testvektoren. */
fun validLinkV3(): String = casesLink("v3 basic")

/** Die Server-CA (DER) der gemeinsamen Testvektoren, wie sie der Agent für [validLinkV2] mitschickt. */
fun linkCaDer(): ByteArray =
    java.util.Base64.getUrlDecoder().decode(validLink().substringAfter("&ca="))

private fun casesLink(name: String): String {
    val dir = System.getProperty("kp.testdata") ?: error("kp.testdata not set")
    val root = kotlinx.serialization.json.Json.parseToJsonElement(File(dir, "setuplink/cases.json").readText())
    val valid = (root as kotlinx.serialization.json.JsonObject)["valid"] as kotlinx.serialization.json.JsonArray
    val c = valid.map { it as kotlinx.serialization.json.JsonObject }.single {
        (it["name"] as kotlinx.serialization.json.JsonPrimitive).content == name
    }
    return (c["link"] as kotlinx.serialization.json.JsonPrimitive).content
}

const val LINK_ISSUER = "https://idp.example.com/realms/ops"

/** FCM-Tokens in der Form, die der Relay annimmt. */
val TOKEN_A = "a".repeat(40) + ":" + "A1_-".repeat(30)
val TOKEN_B = "b".repeat(40) + ":" + "B2_-".repeat(30)

/** Ein Aufruf beim Relay (ohne Schlüssel). */
data class RelayCall(val method: String, val clusterId: String, val token: String?, val switches: PushSwitches?)

/** Relay-Attrappe: merkt sich Aufrufe; [failure] simuliert Fehler (z. B. offline). */
class FakeRelay : RelayApi {
    val calls = mutableListOf<RelayCall>()
    val devices = mutableListOf<String>()
    var failure: PushError? = null

    /** Älterer Relay: kennt „Nicht erreichbar“ und Hinweise nicht (die Anmeldung gilt ohne beides). */
    var oldRelay = false

    /** Relay ohne Hinweise: kennt „Nicht erreichbar“, lehnt aber eine Schwelle für Sicherheitslücken ab. */
    var noNotices = false

    /** Relay, der nur `cve` kennt: lehnt die Schwelle für Zertifikate ab (die für Sicherheitslücken nimmt er an). */
    var noCertNotices = false

    /** Relay mit `cve` und `cert`, aber ohne `node`: lehnt die Schwelle für verschwundene Nodes ab. */
    var noNodeNotices = false

    /** Relay ohne `support`: lehnt nur den Schalter „Support-Ende“ ab. */
    var noSupportNotices = false

    /** Antwort auf die Abfrage des Stands (letzte Meldung: lange her); [stateFailure] lässt sie scheitern. */
    var state = ClusterRelayState(null, Instant.parse("2000-01-01T00:00:00Z"), null)
    var stateFailure: PushError? = null

    /** Aufrufe zu Schlafzeit und Stand: "PUT sleep <cluster>", "DELETE sleep <cluster>", "GET state <cluster>". */
    val sleepCalls = mutableListOf<String>()

    private fun result(): Result<Unit> = failure?.let { Result.failure(PushException(it)) } ?: Result.success(Unit)

    override suspend fun subscribe(cfg: PushClusterConfig, deviceId: String, fcmToken: String, switches: PushSwitches): Result<RelaySupport> {
        ThreadMarks.record("network")
        devices += deviceId
        val noThreshold = switches.cveMin == io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.OFF
        val noCertThreshold = switches.certMin == io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.OFF
        val noNodeThreshold = switches.nodeMin == io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.OFF
        val noSupport = switches.supportMin == io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold.OFF
        return result().also { if (it.isSuccess) calls += RelayCall("PUT", cfg.clusterId, fcmToken, switches) }
            .map {
                RelaySupport(
                    unreachable = !oldRelay,
                    notices = noThreshold || !(oldRelay || noNotices),
                    certNotices = noCertThreshold || !(oldRelay || noNotices || noCertNotices),
                    nodeNotices = noNodeThreshold || !(oldRelay || noNotices || noCertNotices || noNodeNotices),
                    supportNotices = noSupport || !(oldRelay || noNotices || noCertNotices || noNodeNotices || noSupportNotices),
                )
            }
    }

    override suspend fun putSleep(cfg: PushClusterConfig, deviceId: String, schedule: SleepSchedule): Result<Unit> {
        sleepCalls += "PUT sleep ${cfg.clusterId}"
        return result().onSuccess { state = state.copy(sleep = schedule) }
    }

    override suspend fun deleteSleep(cfg: PushClusterConfig, deviceId: String): Result<Unit> {
        sleepCalls += "DELETE sleep ${cfg.clusterId}"
        return result().onSuccess { state = state.copy(sleep = null) }
    }

    override suspend fun state(cfg: PushClusterConfig, deviceId: String): Result<ClusterRelayState> {
        sleepCalls += "GET state ${cfg.clusterId}"
        return stateFailure?.let { Result.failure(PushException(it)) } ?: Result.success(state)
    }

    override suspend fun unsubscribe(cfg: PushClusterConfig, deviceId: String): Result<Unit> {
        ThreadMarks.record("network")
        devices += deviceId
        return result().also { if (it.isSuccess) calls += RelayCall("DELETE", cfg.clusterId, null, null) }
    }
}

/** Benachrichtigungs-Erlaubnis wie ab Android 13 ([runtime]): [asks] zählt, wie oft gefragt wurde. */
class FakeNotifications(var allowed: Boolean = false, private val runtime: Boolean = true) : NotificationAccess {
    var asks = 0

    /** Tags (cluster_id) der weggenommenen Benachrichtigungen. */
    val cancelled = mutableListOf<String>()
    override fun allowed(): Boolean = allowed
    override fun canAsk(): Boolean = runtime && asks == 0
    override fun markAsked() {
        asks++
    }

    override fun cancel(tag: String) {
        cancelled += tag
    }
}

/** Test-CA der Geräteketten: `[leaf, CA]` wie vom Agenten, Leaf mit dem gegebenen öffentlichen Schlüssel. */
object DeviceChains {
    private val ca: HeldCertificate = HeldCertificate.Builder().certificateAuthority(0).ecdsa256().build()

    fun chainFor(publicKey: PublicKey): List<ByteArray> {
        // Den privaten Teil braucht der Builder nur zum Halten; signiert wird mit der CA.
        val leaf = HeldCertificate.Builder().keyPair(KeyPair(publicKey, ca.keyPair.private)).signedBy(ca).build()
        return listOf(leaf.certificate.encoded, ca.certificate.encoded)
    }
}

/** Echte Ablage in einer temporären Datei, alles andere als zählende Attrappen. */
@OptIn(ExperimentalCoroutinesApi::class)
class TestEnv(
    private val test: TestScope,
    marked: Boolean = false,
    withSettings: Boolean = true,
    eventStore: io.github.marcobockelbrink.kubepulse.core.eventlog.EventLogStore = MemoryEventLogStore(),
    /** `true`: „io“ läuft über [ioHold] (ein Aufruf lässt sich anhalten). Nur wo nötig: Die Hülle reicht keine
     *  Wartezeiten (`delay`) an den Testdispatcher weiter. */
    holdableIo: Boolean = false,
) {
    /** `marked`: Modell auf „main“, Arbeit auf „io“ (beide markiert, siehe [ThreadMarks]). */
    val main: CoroutineDispatcher? = if (marked) MarkedDispatcher(StandardTestDispatcher(test.testScheduler), "main") else null
    val ioHold = HoldingDispatcher(StandardTestDispatcher(test.testScheduler), active = holdableIo)
    val io: CoroutineDispatcher = (if (holdableIo) ioHold else StandardTestDispatcher(test.testScheduler))
        .let { if (marked) MarkedDispatcher(it, "io") else it }

    /** Anmeldung im Browser (Standard: abgebrochen). */
    var login: suspend (ClusterConfig, DeviceKeyMaterial) -> Tokens = { _, _ -> throw LoginCancelled() }

    /** Registrierung beim Agenten (Standard: scheitert). Signiert wie die echte CSR mit dem Schlüssel. */
    var enroll: suspend (ClusterConfig, DeviceKeyMaterial) -> EnrolledChain = { _, _ -> throw IllegalStateException("no agent in tests") }

    val dir: File = Files.createTempDirectory("kp-store").toFile()
    val file = File(dir, "store.bin")
    val sealer = SoftSealer()
    var wipes = 0
    val repo = ClusterRepository(SecureFile(file, sealer)) { wipes++ }
    val keys = FakeKeys()
    var dnsCalls = 0
    val relay = FakeRelay()
    val notifications = FakeNotifications()

    /** Einstellungen eines Clusters beim Agenten (Anlaufzeit, Wartungsfrist). */
    val settings = FakeSettings()

    /** Aktuelles FCM-Token (`null`: kein Push-Dienst). */
    var fcmToken: String? = TOKEN_A

    /** Antwort des Agenten auf `GetPushConfig` (Standard: Push im Chart aus). */
    var pushAvailability: suspend (ClusterConfig) -> PushAvailability = { PushAvailability.Disabled }

    /** Wie oft das FCM-Token geholt wurde (Kontakt zu Google) bzw. `GetPushConfig` gefragt wurde. */
    var fcmCalls = 0
    var pushConfigCalls = 0

    /** Access-Token je `GetPushConfig` (eingeladen: `null`). */
    val pushTokens = mutableListOf<String?>()
    var logins = 0
    /** Abruf der Server-CA (v2-Links); Standard: Agent nicht erreichbar. */
    var caFetch: suspend (String, ByteArray) -> ByteArray = { _, _ -> throw ServerCaFetchException.Unreachable(null) }
    /** Enroll-Adressen der CA-Abrufe, in Reihenfolge. */
    val caFetches = mutableListOf<String>()
    var enrolls = 0
    /** `idToken` je Registrierung, in Reihenfolge. */
    val enrolledIdTokens = mutableListOf<String?>()
    var sourceOpens = 0

    /** Offene Puls-Ströme der OIDC-Cluster (der jüngste je Cluster). */
    private val streams = HashMap<UUID, Channel<Throwable?>>()

    /** Der Puls, den [pulse] als Nächstes für den Cluster sendet (Standard: grün, ein Node). */
    private val nextSnapshot = HashMap<UUID, PulseSnapshot>()

    /** Ein Puls auf dem Strom des Clusters, ohne Angabe grün. */
    fun pulse(id: UUID, snapshot: PulseSnapshot? = null) {
        if (snapshot != null) nextSnapshot[id] = snapshot else nextSnapshot.remove(id)
        streams.getValue(id).trySend(null)
    }

    /** Der Strom des Clusters endet mit [e] (Verbindung weg). */
    fun breakStream(id: UUID, e: Throwable = PulseSourceException.Other()) {
        streams.getValue(id).trySend(e)
    }

    /** Agent-Verlauf (`ListEvents`) und der Verlauf der App, im Speicher. */
    val events = FakeEvents()
    val eventLog = EventLog(eventStore, now = { clock.instant() }, ioDispatcher = io)

    /** Sprung der Wanduhr ohne virtuelle Zeit (Tage vorspulen, ohne dass Watcher-Fristen ablaufen). */
    var clockOffset: Duration = Duration.ZERO

    val clock: Clock = object : Clock() {
        private val start = Instant.ofEpochSecond(1_800_000_000)
        override fun getZone() = ZoneOffset.UTC
        override fun withZone(zone: java.time.ZoneId?) = this
        override fun instant(): Instant = start.plusMillis(test.testScheduler.currentTime).plus(clockOffset)
    }

    val oidc = OidcClient(
        OkHttpClient.Builder()
            .dispatcher(Dispatcher(DirectExecutor))
            .dns(object : Dns {
                override fun lookup(hostname: String): List<InetAddress> {
                    ThreadMarks.record("network")
                    dnsCalls++
                    throw UnknownHostException("offline")
                }
            })
            .build(),
        clock,
    )

    /** Agent für eingeladene Geräte (Einlösen, Verlängern, Puls je Zertifikat). */
    val agent = FakeInviteAgent { clock.instant() }
    val marker = MemoryInviteMarker()

    val env = AppEnvironment(
        repository = repo,
        keys = keys,
        oidc = oidc,
        login = { config, key -> logins++; login(config, key) },
        enroller = { config, _, idToken, key -> enrolls++; enrolledIdTokens += idToken; enroll(config, key) },
        pulseSources = { config: ClusterConfig, identity: ClientIdentity ->
            if (config.isInvite) agent.source(identity) else object : PulseSource {
                override suspend fun open(token: String): Flow<PulseSnapshot> {
                    sourceOpens++
                    val stream = Channel<Throwable?>(Channel.UNLIMITED)
                    streams[config.id] = stream
                    // Ohne [pulse] bleibt der Strom still (wie bisher); [breakStream] beendet ihn mit Fehler.
                    return flow {
                        for (x in stream) {
                            if (x != null) throw x
                            emit(nextSnapshot[config.id] ?: PulseSnapshot(PulseStatus.GREEN, 15, nodesTotal = 1, nodesReady = 1))
                        }
                    }
                }
            }
        },
        eventSource = events,
        eventLog = eventLog,
        // Read only when a demo starts, which needs Robolectric.
        demoProductionName = { demoProductionName(org.robolectric.RuntimeEnvironment.getApplication())() },
        timeSource = test.testScheduler.timeSource,
        clock = clock,
        io = io,
        random = FixedRandom(0.5),
        push = PushServices(
            enabled = true,
            relay = relay,
            fcm = { fcmCalls++; fcmToken },
            configs = { config, _, token -> pushConfigCalls++; pushTokens += token; pushAvailability(config) },
            notifications = notifications,
        ),
        serverCaFetcher = { addr, sha -> caFetches += addr; caFetch(addr, sha) },
        inviteKeys = keys,
        invitations = agent,
        inviteMarker = marker,
        settings = if (withSettings) settings else null,
    )

    fun model() = AppModel(env, main?.let { test.backgroundScope + it } ?: test.backgroundScope)

    /** Neue Instanz auf derselben Datei (wie ein Neustart der App). */
    fun reopen(): ClusterRepository = ClusterRepository(SecureFile(file, sealer)) { wipes++ }.also { check(it.open()) }

    fun tokens(
        expiresIn: Duration = Duration.ofHours(1),
        refresh: String? = "refresh-1",
        access: String = "access-1",
        idToken: String? = null,
        bound: Boolean = true,
    ) = Tokens(
        accessToken = access,
        refreshToken = refresh,
        idToken = idToken,
        expiresAt = clock.instant().plus(expiresIn),
        isBound = bound,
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
        val key = keys.forIssuer(issuer)
        val now = clock.instant()
        val record = ClusterRecord(config, now, now.plus(Duration.ofDays(30)), "alice", null)
        repo.putCluster(record, StoredChain(DeviceChains.chainFor(key.publicKey), now.plus(Duration.ofDays(30))))
        tokens?.let { repo.saveTokens(issuer, it) }
        push?.let { repo.savePushConfig(config.id, it) }
        if (consent) repo.saveUnboundConsent(issuer)
        keys.calls = 0
        return record
    }
}

/** Einladungs-Link v3 wie `kubepulse invite` (kanonisch), Fingerabdruck der Server-CA [ca]. */
fun inviteLink(name: String = "Prod Cluster", person: String = "anna", host: String = "kp.example.com", ca: ByteArray = linkCaDer()): String {
    fun esc(s: String) = s.toByteArray().joinToString("") { b ->
        val c = b.toInt() and 0xFF
        if (c in 0x41..0x5A || c in 0x61..0x7A || c in 0x30..0x39 || c == '-'.code || c == '_'.code || c == '.'.code || c == '~'.code) c.toChar().toString() else "%%%02X".format(c)
    }
    val b64 = java.util.Base64.getUrlEncoder().withoutPadding()
    val caf = b64.encodeToString(java.security.MessageDigest.getInstance("SHA-256").digest(ca))
    return "kubepulse://add?v=3&name=${esc(name)}&as=$person&addr=${esc("$host:9090")}&enroll=${esc("$host:9443")}" +
        "&caf=$caf&inv=inv-7k2m9x.${b64.encodeToString(ByteArray(32) { 0x11 })}"
}

/** Agent für `GetClusterSettings`/`SetClusterSettings`: hält den Stand, prüft die Basisversion wie der echte. */
class FakeSettings : io.github.marcobockelbrink.kubepulse.model.ClusterSettingsSource {
    var current = io.github.marcobockelbrink.kubepulse.core.ClusterSettings(
        io.github.marcobockelbrink.kubepulse.core.NodeGrace.DEFAULT, version = 0, editable = true, persisted = true,
    )

    /** Scheitert jeder Abruf bzw. jedes Speichern mit diesem Fehler. */
    var failure: Throwable? = null
    var setFailure: Throwable? = null

    /** Scheitert nur jeder Abruf (nicht das Speichern) mit diesem Fehler. */
    var getFailure: Throwable? = null

    /** Ob nach dem Speichern `persisted` gilt (Push an). */
    var persistedAfterSet = true
    var gets = 0

    /** Gespeichert: (Werte, Basisversion, Token). */
    val sets = mutableListOf<Triple<io.github.marcobockelbrink.kubepulse.core.NodeGrace, Long, String?>>()

    /** Token je Abruf. */
    val tokens = mutableListOf<String?>()

    override suspend fun get(config: ClusterConfig, identity: ClientIdentity, accessToken: String?): io.github.marcobockelbrink.kubepulse.core.ClusterSettings {
        gets++
        tokens += accessToken
        failure?.let { throw it }
        getFailure?.let { throw it }
        return current
    }

    override suspend fun set(
        config: ClusterConfig, identity: ClientIdentity, accessToken: String?,
        grace: io.github.marcobockelbrink.kubepulse.core.NodeGrace, baseVersion: Long,
    ): io.github.marcobockelbrink.kubepulse.core.ClusterSettings {
        sets += Triple(grace, baseVersion, accessToken)
        failure?.let { throw it }
        setFailure?.let { f -> setFailure = null; throw f }
        if (baseVersion != current.version) throw io.github.marcobockelbrink.kubepulse.agent.SettingsException.Aborted()
        current = current.copy(grace = grace, version = current.version + 1, persisted = persistedAfterSet)
        return current
    }
}

/** Ein Aufruf von `ListEvents`. */
data class EventCall(val cluster: UUID, val since: Instant?, val token: String?)

/** Agent-Attrappe für `ListEvents`: [history] als Antwort, [failure] und [gate] steuern den Ablauf, [maxActive] zeigt Parallelität. */
class FakeEvents : EventSource {
    var history = AgentHistory(emptyList(), null, null, null)
    var failure: Throwable? = null

    /** Hält den nächsten Aufruf an, bis es abgeschlossen wird. */
    var gate: CompletableDeferred<Unit>? = null
    val calls = mutableListOf<EventCall>()
    private var active = 0
    var maxActive = 0

    override suspend fun listEvents(config: ClusterConfig, identity: ClientIdentity, since: Instant?, accessToken: String?): AgentHistory {
        calls += EventCall(config.id, since, accessToken)
        active++
        maxActive = maxOf(maxActive, active)
        try {
            gate?.let { gate = null; it.await() }
            failure?.let { throw it }
            return history
        } finally {
            active--
        }
    }
}
