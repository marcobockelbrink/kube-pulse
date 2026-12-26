package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.agent.ClientIdentity
import io.github.marcobockelbrink.kubepulse.agent.EnrollException
import io.github.marcobockelbrink.kubepulse.agent.EnrolledChain
import io.github.marcobockelbrink.kubepulse.agent.InvitationApi
import io.github.marcobockelbrink.kubepulse.agent.InviteException
import io.github.marcobockelbrink.kubepulse.core.Invite
import io.github.marcobockelbrink.kubepulse.agent.ServerCaFetcher
import io.github.marcobockelbrink.kubepulse.agent.TlsServerCaFetcher
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.ClusterSettings
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.NodeGrace
import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.PlatformUpdate
import io.github.marcobockelbrink.kubepulse.core.displayLight
import io.github.marcobockelbrink.kubepulse.core.eventlog.AgentHistory
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLog
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLogStore
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcException
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushException
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo
import io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule
import io.github.marcobockelbrink.kubepulse.core.watch.DeviceKeyLost
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSourceException
import io.github.marcobockelbrink.kubepulse.push.NoFcmToken
import io.github.marcobockelbrink.kubepulse.push.PushServices
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSource
import io.github.marcobockelbrink.kubepulse.security.InviteKeys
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

/**
 * Ein Cluster in der Übersicht. [light] gilt zum Zeitpunkt der Berechnung (siehe [AppModel.tick]).
 *
 * @property update Das Update, das die Übersicht zeigt (frischer Puls, auch bei Rot; [shownUpdate]); sonst `null`.
 * @property silence Ohne Verbindung: was der Relay über den Cluster weiß (schläft, abgemeldet …); sonst `null`.
 * @property sleep Schlafzeit des Clusters beim Relay; `null` = keine oder unbekannt.
 * @property sleepAvailable Die Cluster-Seite zeigt „Schlafzeiten“ (die App spricht für den Cluster mit dem Relay).
 * @property silenceSupported Der Relay kennt „Nicht erreichbar“ (ältere, selbst betriebene nicht).
 * @property noticesSupported Der Relay kennt Hinweise (Schwelle für Sicherheitslücken); sonst ist die Auswahl gesperrt.
 * @property certNoticesSupported Der Relay kennt Zertifikats-Hinweise (ein Relay nur mit `cve` nicht); sonst ist die Auswahl gesperrt.
 * @property nodeNoticesSupported Der Relay kennt Hinweise zu verschwundenen Nodes (ein Relay ohne `node` nicht); sonst ist der Schalter gesperrt.
 * @property supportNoticesSupported Der Relay kennt Hinweise zum Support-Ende (`support`); sonst ist der Schalter gesperrt.
 */
data class ClusterRow(
    val record: ClusterRecord,
    val state: ClusterState,
    val light: Light,
    val silence: SilenceInfo? = null,
    val sleep: SleepSchedule? = null,
    val sleepAvailable: Boolean = false,
    val silenceSupported: Boolean = true,
    val noticesSupported: Boolean = true,
    val certNoticesSupported: Boolean = true,
    val nodeNoticesSupported: Boolean = true,
    val supportNoticesSupported: Boolean = true,
    val update: PlatformUpdate? = null,
) {
    val id: UUID get() = record.id

    /** Was die Übersicht zeigt: die Ampel, bei laufendem Plattform-Update Blau (Rot bleibt rot). */
    val display: DisplayLight get() = displayLight(light, update)

    /** Der Cluster schläft laut Schlafzeit: ruhige Farbe, zählt nicht in die große Ampel. */
    val isSleeping: Boolean get() = silence is SilenceInfo.Sleeping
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
 * @property eventSource `null`: kein Abruf des Agent-Verlaufs (Tests, Vorschau).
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
    /** Schlüssel eingeladener Cluster (Keystore); ohne: keine Einladungen (Fehler beim Einlösen). */
    val inviteKeys: InviteKeys = NoInviteKeys,
    /** Einlösen, Verlängern und Probeaufruf eingeladener Geräte (in der App `Enroller`). */
    val invitations: InvitationApi = NoInvitations,
    /** Vermerk „Einlösung läuft“ (synchron gespeichert); in der App `SharedPreferences`. */
    val inviteMarker: InviteMarker = MemoryInviteMarker(),
    /** Einstellungen eines Clusters beim Agenten (Anlaufzeit, Wartungsfrist); ohne: keine Einstellungen. */
    val settings: ClusterSettingsSource? = null,
    /** `ListEvents` beim Agenten (Agent-Verlauf); ohne: nur die Ereignisse der App. */
    val eventSource: EventSource? = null,
    /** Der Verlauf (in der App `EventLogs.of`, in Tests im Speicher). Nicht über den `AppGraph` holen. */
    val eventLog: EventLog = EventLog(MemoryEventLogStore()),
    /** Name of the first demo cluster in the app's language; read at every start of the demo. */
    val demoProductionName: () -> String = { "Production" },
)

/** `ListEvents` eines Clusters mit der Geräte-Identität (mTLS) und dem Access-Token (eingeladen: `null`, es geht keins mit). */
fun interface EventSource {
    suspend fun listEvents(config: ClusterConfig, identity: ClientIdentity, since: java.time.Instant?, accessToken: String?): AgentHistory
}

/** Verlauf ohne Datei (Vorschau, Tests). */
class MemoryEventLogStore : EventLogStore {
    private var entries: List<LogEntry> = emptyList()

    override fun load(): List<LogEntry> = entries

    override fun save(entries: List<LogEntry>) {
        this.entries = entries
    }
}

/** `GetClusterSettings`/`SetClusterSettings` beim Agenten (mTLS-Identität und Access-Token des Clusters; eingeladen: `null`). */
interface ClusterSettingsSource {
    suspend fun get(config: ClusterConfig, identity: ClientIdentity, accessToken: String?): ClusterSettings

    suspend fun set(config: ClusterConfig, identity: ClientIdentity, accessToken: String?, grace: NodeGrace, baseVersion: Long): ClusterSettings
}

/** Zustand der Einstellungen „Nodes“ eines Clusters für die Cluster-Seite. */
sealed interface SettingsState {
    data object Loading : SettingsState

    /** Der Agent kennt die Einstellungen nicht (älter): der Abschnitt entfällt. */
    data object Unsupported : SettingsState

    data class Failed(val problem: Problem) : SettingsState

    /**
     * @property saving Ein Speichern läuft.
     * @property changedMeanwhile Beim Speichern war schon ein anderer Stand da (`ABORTED`): neu geladen, die Anzeige sagt es.
     * @property loadError Das (Neu-)Laden ist gescheitert; der zuletzt gelesene Stand bleibt sichtbar, der Fehler steht dabei.
     */
    data class Ready(
        val settings: ClusterSettings,
        val saving: Boolean = false,
        val changedMeanwhile: Boolean = false,
        val loadError: Problem? = null,
    ) : SettingsState
}

/** Ohne Keystore für Einladungen (Vorschau, ältere Tests): jedes Anlegen scheitert, es gibt keine Schlüssel. */
object NoInviteKeys : InviteKeys {
    override fun createInviteKey(alias: String): DeviceKeyMaterial = throw NoSecureHardware()
    override fun inviteKey(alias: String): DeviceKeyMaterial = throw io.github.marcobockelbrink.kubepulse.security.DeviceKeyMissing()
    override fun invitePrivateKey(alias: String): java.security.PrivateKey = throw io.github.marcobockelbrink.kubepulse.security.DeviceKeyMissing()
    override fun inviteAliases(clusterId: UUID): List<String> = emptyList()
    override fun deleteInviteKey(alias: String) = Unit
}

/** Ohne Gegenstelle: nichts wird gesendet. */
object NoInvitations : InvitationApi {
    override suspend fun redeem(config: ClusterConfig, invitationId: String, code: ByteArray, key: DeviceKeyMaterial, onSent: () -> Unit) =
        throw InviteException.NotSent()
    override suspend fun renew(config: ClusterConfig, current: ClientIdentity, newKey: DeviceKeyMaterial): EnrolledChain = throw InviteException.NotSent()
    override suspend fun probe(config: ClusterConfig, identity: ClientIdentity) = throw InviteException.NotSent()
}

/**
 * Vermerk der Cluster-IDs, deren Einlösen gerade läuft (nur IDs, nichts Geheimes). [add] schreibt **synchron**
 * (vor dem Senden; scheitert es, wird nicht eingelöst); [entries] liefert die rohen Einträge (auch unlesbare).
 */
interface InviteMarker {
    fun entries(): List<String>

    /** @throws IOException wenn der Vermerk nicht gespeichert werden konnte. */
    fun add(id: UUID)

    /** Entfernt den rohen Eintrag [entry] (bestmöglich). */
    fun remove(entry: String)
}

/** Vermerk im Speicher (Tests, Vorschau). [failAdd]: Speichern scheitert. */
class MemoryInviteMarker : InviteMarker {
    private val list = mutableListOf<String>()
    var failAdd = false

    /** Nur für diese IDs scheitert das Speichern. */
    var failAddFor: Set<UUID> = emptySet()

    @Synchronized override fun entries(): List<String> = list.toList()

    @Synchronized override fun add(id: UUID) {
        if (failAdd || id in failAddFor) throw IOException("marker not saved")
        if (id.toString() !in list) list += id.toString()
    }

    @Synchronized override fun remove(entry: String) {
        list.remove(entry)
    }

    /** Für Tests: rohe Einträge setzen (z. B. einen kaputten). */
    @Synchronized fun set(entries: List<String>) {
        list.clear()
        list += entries
    }
}

/**
 * Angaben der Cluster-Einstellungen (nur Anzeige; Texte in der Oberfläche).
 *
 * @property invitePerson Einladung: „Per Einladung als <Person>“; sonst `null`.
 * @property issuerHost OIDC: Host des Anmeldedienstes; sonst `null`.
 * @property deviceId nur Einladung: die ersten 8 Zeichen der Geräte-Kennung (nie vollständig).
 * @property certificateExpiry Ablauf des gespeicherten aktuellen Gerätezertifikats.
 * @property serial nur OIDC: Seriennummer des Gerätezertifikats wie Go `big.Int.Text(16)` (für `kubepulse device revoke`).
 */
data class ClusterSettingsInfo(
    val invitePerson: String?,
    val issuerHost: String?,
    val deviceId: String?,
    val certificateExpiry: java.time.Instant,
    val serial: String?,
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

    /** Einladung: wird beim Agenten eingelöst. */
    data object Redeeming : AddProgress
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
    /** Einladung unbekannt, abgelaufen, schon benutzt oder falscher Code. */
    INVITE_INVALID,
    /** Wie [INVITE_INVALID] nach einem abgebrochenen Versuch: wohl schon verbraucht, neue Einladung nötig. */
    INVITE_USED,
    /** Einladung in Ordnung, Zugang noch nicht freigegeben (`access_denied`). */
    INVITE_NO_ACCESS,
    /** Agent nicht erreichbar bzw. kann die Einladung gerade nicht prüfen. */
    INVITE_UNREACHABLE,
    /** Agent zu alt oder Einladungen ausgeschaltet. */
    INVITE_AGENT_TOO_OLD,
    /** Zu viele Einlöseversuche. */
    INVITE_RATE_LIMITED,
    /** Einstellungen „Nodes“: zu viele Änderungen in kurzer Zeit (`RESOURCE_EXHAUSTED`). */
    SETTINGS_TOO_MANY,
    /** Einstellungen „Nodes“: Wert außerhalb des erlaubten Bereichs (`INVALID_ARGUMENT`). */
    SETTINGS_RANGE,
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
            is InviteException.Invalid -> INVITE_INVALID
            is InviteException.AccessDenied -> INVITE_NO_ACCESS
            is InviteException.Unavailable -> INVITE_UNREACHABLE
            is InviteException.RateLimited -> INVITE_RATE_LIMITED
            is InviteException.NotSupported -> INVITE_AGENT_TOO_OLD
            is InviteException.AppTooOld -> APP_TOO_OLD
            is InviteException -> AGENT
            is NoFcmToken -> PUSH_UNAVAILABLE
            is PushException -> when (e.error) {
                PushError.OFFLINE -> NETWORK
                PushError.UNAUTHORIZED -> PUSH_REJECTED
                PushError.TOO_MANY_DEVICES -> PUSH_TOO_MANY_DEVICES
                PushError.RATE_LIMITED -> RATE_LIMITED
                PushError.UNAVAILABLE, PushError.UNKNOWN_CLUSTER, PushError.SERVER, PushError.INVALID_CONFIG,
                PushError.INVALID_FIELD, PushError.REPLAYED,
                -> PUSH_UNAVAILABLE
            }
            is io.github.marcobockelbrink.kubepulse.agent.SettingsException.Exhausted -> SETTINGS_TOO_MANY
            is io.github.marcobockelbrink.kubepulse.agent.SettingsException.Invalid -> SETTINGS_RANGE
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
    /** Nur Einladung (v3): Einladungs-ID und Code; nie anzeigen oder protokollieren. */
    val invite: Invite? = null,
    /** Nur Einladung: entzogener bzw. abgelaufener eingeladener Cluster am selben Agenten, den diese Einladung ersetzt. */
    replaced: ClusterRecord? = null,
) {
    /** Person aus dem Link (`as`), nur Anzeige vor dem Einlösen; maßgeblich ist danach die Antwort des Agenten. */
    val invitePerson: String? get() = invite?.person

    val replaces: UUID? = replaced?.id

    /** Nur beim Ersetzen: Name des ersetzten Clusters. */
    val replacesName: String? = replaced?.config?.name

    /** Nur beim Ersetzen: die Server-CA aus dem Link (Fingerabdruck) ist nicht die bisherige des Clusters. */
    val caChanged: Boolean = replaced?.let {
        !MessageDigest.isEqual(MessageDigest.getInstance("SHA-256").digest(it.config.serverCaDer), caSha256)
    } ?: false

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
    /** OIDC: Host des Anmeldedienstes; Einladung: leer. */
    val issuerHost: String = config.oidc?.let { it.issuer.host ?: it.issuer.toString() } ?: ""
    val conflict: Conflict?
    val warnings: List<Warning>

    init {
        val oidc = config.oidc
        val sameIssuer = if (oidc == null) emptyList() else existing.filter { it.config.oidc?.issuer == oidc.issuer }
        conflict = if (sameIssuer.any { it.config.oidc?.clientId != oidc?.clientId }) Conflict.ClientIdMismatch(issuerHost) else null
        warnings = buildList {
            if (sameIssuer.isNotEmpty()) add(Warning.SharedLogin(issuerHost, agentHost))
            if (enrollHost != agentHost) add(Warning.EnrollHostDiffers(agentHost, enrollHost))
        }
    }

    companion object {
        /**
         * Einladung (v3): vorläufige Einrichtung bis zum Einlösen (ohne Aussteller, Geräte-Kennung noch leer, die
         * Server-CA wird bei der Bestätigung geholt).
         */
        fun invite(link: io.github.marcobockelbrink.kubepulse.core.ParsedSetupLink, replaced: ClusterRecord?): PendingCluster {
            val inv = requireNotNull(link.invite)
            val config = ClusterConfig(
                UUID.randomUUID(), link.name, link.addr, link.enrollAddr,
                io.github.marcobockelbrink.kubepulse.core.Access.Invite(inv.person, ""), ByteArray(0),
            )
            return PendingCluster(config, emptyList(), link.caSha256, inv, replaced)
        }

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
