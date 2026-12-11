package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.agent.ClientIdentity
import io.github.marcobockelbrink.kubepulse.agent.EnrollException
import io.github.marcobockelbrink.kubepulse.agent.EnrolledChain
import io.github.marcobockelbrink.kubepulse.agent.ServerCaFetcher
import io.github.marcobockelbrink.kubepulse.agent.TlsServerCaFetcher
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcException
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushException
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.watch.DeviceKeyLost
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSourceException
import io.github.marcobockelbrink.kubepulse.push.NoFcmToken
import io.github.marcobockelbrink.kubepulse.push.PushServices
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSource
import io.github.marcobockelbrink.kubepulse.security.IssuerKeys
import io.github.marcobockelbrink.kubepulse.security.NoSecureHardware
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.StoreUnavailable
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import java.io.IOException
import java.security.MessageDigest
import java.time.Clock
import java.util.Base64
import java.util.UUID
import kotlin.random.Random
import kotlin.time.TimeSource

/** Ein Cluster in der Übersicht. [light] gilt zum Zeitpunkt der Berechnung (siehe [AppModel.tick]). */
data class ClusterRow(val record: ClusterRecord, val state: ClusterState, val light: Light) {
    val id: UUID get() = record.id
    val name: String get() = record.config.name

    /** Push-Schalter; nie eingestellt (ältere Einträge) = alles aus. */
    val push: PushSwitches get() = record.push ?: PUSH_OFF

    companion object {
        val PUSH_OFF = PushSwitches(red = false, yellow = false, green = false, details = false)
    }
}

/**
 * Frische Anmeldung im Browser (`prompt=login`, DPoP mit [key]); liefert die Tokens. Ungebundene Tokens
 * kommen mit `isBound == false` zurück – ob sie gelten, entscheidet [AppModel] (Warnung, Zustimmung je
 * Issuer). Abbruch durch den Nutzer: [LoginCancelled]. Umsetzung mit Custom Tabs folgt in der Oberfläche.
 */
fun interface LoginProvider {
    suspend fun login(config: ClusterConfig, key: DeviceKeyMaterial): Tokens
}

/** Der Nutzer hat die Anmeldung abgebrochen (keine Fehlermeldung). */
class LoginCancelled : Exception("login cancelled")

/** Registrierung des Geräts beim Agenten (`Enroller`). */
fun interface DeviceEnroller {
    suspend fun enroll(config: ClusterConfig, accessToken: String, idToken: String?, key: DeviceKeyMaterial): EnrolledChain
}

/** Puls-Strom eines Clusters mit der Geräte-Identität (mTLS). */
fun interface PulseSources {
    fun source(config: ClusterConfig, identity: ClientIdentity): PulseSource
}

/**
 * Abhängigkeiten des [AppModel] (in Tests ersetzbar).
 *
 * @property pulseSources `null`: keine Verbindungen (Tests, Vorschau).
 * @property timeSource monotone Zeit für `PulseWatcher`; in der App `ElapsedRealtime` (läuft im
 *   Tiefschlaf weiter, `TimeSource.Monotonic` nicht).
 * @property io Dispatcher für Datei- und Keystore-Zugriffe.
 */
class AppEnvironment(
    val repository: ClusterRepository,
    val keys: IssuerKeys,
    val oidc: OidcClient,
    val login: LoginProvider,
    val enroller: DeviceEnroller,
    val pulseSources: PulseSources?,
    val timeSource: TimeSource,
    val clock: Clock = Clock.systemUTC(),
    val io: CoroutineDispatcher = Dispatchers.IO,
    val random: Random = Random.Default,
    val push: PushServices? = null,
    val serverCaFetcher: ServerCaFetcher = TlsServerCaFetcher(),
)

/** Push eines Clusters für die Cluster-Seite. */
sealed interface PushState {
    /** Wird beim Agenten abgefragt. */
    data object Loading : PushState

    /** Schalter verfügbar. */
    data object Ready : PushState

    /** Push ist am Agenten (Helm-Chart) ausgeschaltet. */
    data object Disabled : PushState

    /** Agent kennt `GetPushConfig` noch nicht. */
    data object AgentTooOld : PushState

    /** Diese App-Version wurde ohne Firebase gebaut. */
    data object NotInBuild : PushState

    /** Abfrage beim Agenten gescheitert (Neuversuch möglich). */
    data class Failed(val problem: Problem) : PushState
}

/** Was gerade läuft (sperrt weitere Aktionen). */
enum class BusyStep { SIGNING_IN, REGISTERING, REMOVING }

/** Sichtbarer Fortschritt beim Hinzufügen bzw. Neu-Anmelden (wie iOS `AddProgress`). */
sealed interface AddProgress {
    /** v2-Link: Server-CA wird beim Agenten geholt und gegen den Fingerabdruck geprüft. */
    data object CheckingServer : AddProgress
    data object SigningIn : AddProgress
    data object SignedIn : AddProgress
    data object Registering : AddProgress
    data object Done : AddProgress
    data class Failed(val problem: Problem) : AddProgress
}

data class RenewProgress(val id: UUID, val step: AddProgress)

/** Warnung: Der Anmeldedienst bindet Tokens nicht an das Gerät (kein DPoP). */
data class UnboundPrompt(val id: UUID, val issuerHost: String)

/** Verständliche Fehlerart für die Oberfläche (Texte dort); nie Details, Tokens oder Namen. */
enum class Problem {
    INVALID_LINK,
    DUPLICATE,
    PENDING_OPEN,
    STORE_UNREADABLE,
    STORE_WRITE,
    NETWORK,
    LOGIN,
    NOT_SENDER_CONSTRAINED,
    NOT_AUTHORIZED,
    RATE_LIMITED,
    APP_TOO_OLD,
    NO_SECURE_HARDWARE,
    AGENT,
    NOTIFICATIONS_OFF,
    PUSH_UNAVAILABLE,
    PUSH_REJECTED,
    PUSH_TOO_MANY_DEVICES,
    /** v2-Link: Die CA des Agenten passt nicht zum Fingerabdruck. */
    CA_MISMATCH,
    /** v2-Link: Der Agent schickt seine CA nicht mit. */
    CA_NOT_SENT,
    UNKNOWN,
    ;

    companion object {
        fun of(e: Throwable): Problem = when (e) {
            is StoreUnavailable -> STORE_UNREADABLE
            is NoSecureHardware -> NO_SECURE_HARDWARE
            is OidcException.NotSenderConstrained -> NOT_SENDER_CONSTRAINED
            is OidcException -> if (e.isRetryable) NETWORK else LOGIN
            is EnrollException.RateLimited -> RATE_LIMITED
            is EnrollException.NotAuthorized -> NOT_AUTHORIZED
            is EnrollException.AppTooOld -> APP_TOO_OLD
            is EnrollException.LoginRequired -> LOGIN
            is EnrollException.Unavailable -> NETWORK
            is EnrollException -> AGENT
            is NoFcmToken -> PUSH_UNAVAILABLE
            is PushException -> when (e.error) {
                PushError.OFFLINE -> NETWORK
                PushError.UNAUTHORIZED -> PUSH_REJECTED
                PushError.TOO_MANY_DEVICES -> PUSH_TOO_MANY_DEVICES
                PushError.RATE_LIMITED -> RATE_LIMITED
                PushError.UNAVAILABLE, PushError.UNKNOWN_CLUSTER, PushError.SERVER, PushError.INVALID_CONFIG -> PUSH_UNAVAILABLE
            }
            is PulseSourceException.AppTooOld -> APP_TOO_OLD
            is PulseSourceException.PermissionDenied -> NOT_AUTHORIZED
            is PulseSourceException.Unauthenticated, is DeviceKeyLost -> LOGIN
            is PulseSourceException -> AGENT
            is IOException -> NETWORK
            else -> UNKNOWN
        }
    }
}

/** Wartet auf Bestätigung; bis dahin ist nichts gespeichert oder kontaktiert (wie iOS `PendingCluster`). */
class PendingCluster(
    val config: ClusterConfig,
    existing: List<ClusterRecord>,
    /** SHA-256 der Server-CA aus dem Link; bei v2 ist `config.serverCaDer` noch leer. */
    val caSha256: ByteArray = MessageDigest.getInstance("SHA-256").digest(config.serverCaDer),
) {
    /** Blockiert die Übernahme: Issuer schon mit anderer Client-ID eingerichtet (Tokens gelten je Issuer). */
    sealed interface Conflict {
        data class ClientIdMismatch(val issuerHost: String) : Conflict
    }

    /** Deutlicher Hinweis vor der Bestätigung (Link kann von Fremden stammen). */
    sealed interface Warning {
        data class SharedLogin(val issuerHost: String, val agentHost: String) : Warning
        data class EnrollHostDiffers(val agentHost: String, val enrollHost: String) : Warning
    }

    val id: UUID get() = config.id
    val fingerprint: String = fingerprintOfSha256(caSha256)
    val agentHost: String = host(config.addr)
    val enrollHost: String = host(config.enrollAddr)
    val issuerHost: String = config.issuer.host ?: config.issuer.toString()
    val conflict: Conflict?
    val warnings: List<Warning>

    init {
        val sameIssuer = existing.filter { it.config.issuer == config.issuer }
        conflict = if (sameIssuer.any { it.config.clientId != config.clientId }) Conflict.ClientIdMismatch(issuerHost) else null
        warnings = buildList {
            if (sameIssuer.isNotEmpty()) add(Warning.SharedLogin(issuerHost, agentHost))
            if (enrollHost != agentHost) add(Warning.EnrollHostDiffers(agentHost, enrollHost))
        }
    }

    companion object {
        /** Host aus `host:port` bzw. `[v6]:port`. */
        fun host(addr: String): String {
            if (addr.startsWith("[")) {
                val close = addr.indexOf(']')
                if (close > 0) return addr.substring(1, close)
            }
            val colon = addr.lastIndexOf(':')
            return if (colon < 0) addr else addr.substring(0, colon)
        }

        /** „AB:CD:…“, 8 Bytes je Zeile. */
        fun fingerprint(der: ByteArray): String = fingerprintOfSha256(MessageDigest.getInstance("SHA-256").digest(der))

        fun fingerprintOfSha256(sha256: ByteArray): String =
            sha256.map { "%02X".format(it) }.chunked(8).joinToString("\n") { it.joinToString(":") }
    }
}

/**
 * Liest Angaben aus dem ID-Token **ohne** Signaturprüfung – nur für „Angemeldet als“ und die Frage, ob ein
 * Widerruf die gespeicherte Sitzung mitreißen könnte (wie iOS `IDTokenName`). Nie protokollieren.
 */
object IdTokenClaims {
    private fun claims(idToken: String?): JsonObject? {
        val parts = idToken?.split('.') ?: return null
        if (parts.size != 3) return null
        return try {
            val json = Base64.getUrlDecoder().decode(parts[1].trimEnd('=')).toString(Charsets.UTF_8)
            Json.parseToJsonElement(json) as? JsonObject
        } catch (_: IllegalArgumentException) {
            null
        }
    }

    private fun str(o: JsonObject, name: String): String? = (o[name] as? JsonPrimitive)?.takeIf { it.isString }?.content

    fun sessionId(idToken: String?): String? = claims(idToken)?.let { str(it, "sid") }?.takeIf { it.isNotEmpty() }

    fun displayName(idToken: String?): String? {
        val o = claims(idToken) ?: return null
        for (claim in listOf("preferred_username", "email", "name")) {
            val v = str(o, claim) ?: continue
            val clean = v.codePoints().filter { cp ->
                val type = Character.getType(cp)
                (cp == ' '.code || !Character.isWhitespace(cp)) && type != Character.CONTROL.toInt() &&
                    type != Character.FORMAT.toInt()
            }.limit(64).toArray().let { String(it, 0, it.size) }
            if (clean.isNotBlank()) return clean
        }
        return null
    }
}
