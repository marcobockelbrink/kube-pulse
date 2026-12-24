package io.github.marcobockelbrink.kubepulse.push

import io.github.marcobockelbrink.kubepulse.agent.ClientIdentity
import io.github.marcobockelbrink.kubepulse.agent.PushAvailability
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushException
import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold
import io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold
import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.RelaySupport
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.DeferredCerts
import io.github.marcobockelbrink.kubepulse.store.DeferredNodes
import io.github.marcobockelbrink.kubepulse.store.DeferredSupport
import io.github.marcobockelbrink.kubepulse.store.DeferredNotices
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.security.MessageDigest
import java.time.Clock
import java.time.Duration
import java.util.UUID

/** Anmelden/Abmelden beim Relay sowie Schlafzeit und Stand eines Clusters (in der App: `RelayClient`). */
interface RelayApi {
    /** Was der Relay angenommen hat: Ältere gelten ohne Hinweise bzw. ohne „Nicht erreichbar“. */
    suspend fun subscribe(cfg: PushClusterConfig, deviceId: String, fcmToken: String, switches: PushSwitches): Result<RelaySupport>
    suspend fun unsubscribe(cfg: PushClusterConfig, deviceId: String): Result<Unit>
    suspend fun putSleep(cfg: PushClusterConfig, deviceId: String, schedule: SleepSchedule): Result<Unit>
    suspend fun deleteSleep(cfg: PushClusterConfig, deviceId: String): Result<Unit>
    suspend fun state(cfg: PushClusterConfig, deviceId: String): Result<ClusterRelayState>
}

/** Es gab kein FCM-Token (Build ohne Firebase, keine Play-Dienste, Fehler); für die Oberfläche wie „Push-Dienst nicht erreichbar“. */
class NoFcmToken : Exception("push: no FCM token")

/** Aktuelles FCM-Token; `null`, wenn es keins gibt (Build ohne Firebase, keine Play-Dienste, Fehler). */
fun interface FcmTokens {
    suspend fun current(): String?
}

/** `GetPushConfig` beim Agenten (mTLS-Identität und Access-Token des Clusters; eingeladen: `null`, kein Token). */
fun interface PushConfigSource {
    suspend fun fetch(config: ClusterConfig, identity: ClientIdentity, accessToken: String?): PushAvailability
}

/** Darf die App Benachrichtigungen zeigen, und darf sie (noch) fragen? */
interface NotificationAccess {
    /** Benachrichtigungen erlaubt (ab Android 13: `POST_NOTIFICATIONS` erteilt; davor: nicht abgeschaltet). */
    fun allowed(): Boolean

    /** Die Systemabfrage ist möglich (ab Android 13) und wurde noch nie gezeigt. */
    fun canAsk(): Boolean

    /** Vor dem Zeigen der Abfrage: merkt sich, dass gefragt wurde (nur einmal fragen). */
    fun markAsked()

    /** Nimmt die Benachrichtigung des Clusters mit diesem Tag (`cluster_id`) weg, falls sie noch angezeigt wird. */
    fun cancel(tag: String)
}

/**
 * Push-Abhängigkeiten des Modells.
 *
 * @property enabled Build mit Firebase (`google-services.json` beim Bauen vorhanden); sonst kein Push.
 */
class PushServices(
    val enabled: Boolean,
    val relay: RelayApi,
    val fcm: FcmTokens,
    val configs: PushConfigSource,
    val notifications: NotificationAccess,
)

/**
 * Hält die Anmeldungen beim Relay im Einklang mit der Ablage (wie viele Cluster, welche Schalter, welches
 * FCM-Token). Alle Aufrufe nacheinander (ein [Mutex]); blockiert auf Datei-E/A, also nur auf IO aufrufen.
 *
 * - [apply]: Schalter eines Clusters beim Relay setzen und erst danach speichern (der gespeicherte Stand
 *   ist der, den der Relay kennt).
 * - [sync]: nachholen, was offen ist – vorgemerkte Abmeldungen entfernter Cluster und Cluster, die noch
 *   nicht mit dem aktuellen Token angemeldet sind (neues Token, Anmeldung gescheitert, Push-Zugang neu), stille
 *   Umstellungen ([ClusterRepository.quietPush]) und, einmal am Tag, eine vom Relay abgelehnte Schwelle (für
 *   Sicherheitslücken und für Zertifikate).
 *
 * FCM-Tokens werden nie gespeichert oder protokolliert, nur eine Kennung ([tokenTag]).
 */
class PushRegistrar(
    private val repo: ClusterRepository,
    private val relay: RelayApi,
    private val fcm: FcmTokens,
    private val clock: Clock,
) {
    private val mutex = Mutex()

    /**
     * Schalter beim Relay setzen (an: anmelden, alle aus: abmelden), dann speichern. Ist der Cluster
     * inzwischen entfernt, geschieht nichts (kein PUT für einen entfernten Cluster; dessen Abmeldung holt
     * [sync] nach).
     */
    suspend fun apply(id: UUID, cfg: PushClusterConfig, switches: PushSwitches): Result<Unit> = mutex.withLock {
        if (repo.record(id) == null) return@withLock Result.success(Unit)
        val device = repo.deviceId()
        when {
            switches.anyOn -> {
                val token = fcm.current() ?: return@withLock Result.failure(NoFcmToken())
                relay.subscribe(cfg, device, token, switches).map { support -> applied(id, switches, support, tokenTag(token)) }
            }
            // Immer abmelden, auch ohne bestätigte Anmeldung (die Antwort kann verloren gegangen sein).
            else -> relay.unsubscribe(cfg, device).gone().onSuccess { repo.applyPush(id, switches, null) }
        }
    }

    /**
     * Offenes nachholen (Fehler bleiben still und werden beim nächsten Mal wieder versucht). [token]: gerade
     * gemeldetes neues FCM-Token; sonst wird es nur geholt, wenn ein Cluster es braucht.
     */
    suspend fun sync(token: String? = null) = mutex.withLock {
        if (!repo.isOpen) return@withLock
        val now = clock.instant()
        for (p in repo.pendingUnsubscribes()) {
            if (p.since.plus(UNSUBSCRIBE_EXPIRY).isBefore(now)) {
                repo.dropPendingUnsubscribe(p) // der Relay räumt Anmeldungen ohne Meldungen selbst auf
                continue
            }
            val r = relay.unsubscribe(p.config, repo.deviceId()).gone()
            if (r.isSuccess || r.permanentFailure()) repo.dropPendingUnsubscribe(p)
        }
        val wanted = repo.records().filter { it.push?.anyOn == true || (it.push != null && repo.hasDeferred(it.id)) }.mapNotNull { r -> repo.pushConfig(r.id)?.let { r to it } }
        if (wanted.isEmpty()) return@withLock
        val current = token ?: fcm.current() ?: return@withLock
        val tag = tokenTag(current)
        for ((record, cfg) in wanted) {
            val push = record.push!!
            // Vom Relay abgelehnte Schwellen: einmal am Tag still neu fragen (er kann inzwischen aktualisiert sein).
            fun due(since: java.time.Instant) = !Duration.between(since, now).minus(NOTICES_RETRY).isNegative
            val retryCve = repo.deferredNotices(record.id)?.takeIf { it.cve != null && due(it.since) }?.cve
            val retryCert = repo.deferredCerts(record.id)?.takeIf { it.cert != null && due(it.since) }?.cert
            val retryNode = repo.deferredNodes(record.id)?.takeIf { it.node != null && due(it.since) }?.node
            val retrySupport = repo.deferredSupport(record.id)?.takeIf { it.support != null && due(it.since) }?.support
            if (repo.pushSynced(record.id) == tag && !repo.quietPush(record.id) && retryCve == null && retryCert == null && retryNode == null && retrySupport == null) continue
            val switches = push.copy(
                cveMin = retryCve ?: push.cveMin, certMin = retryCert ?: push.certMin, nodeMin = retryNode ?: push.nodeMin,
                supportMin = retrySupport ?: push.supportMin,
            )
            if (!switches.anyOn) continue // nur Vorgemerktes, und das ist noch nicht fällig
            relay.subscribe(cfg, repo.deviceId(), current, switches).onSuccess { support -> applied(record.id, switches, support, tag) }
        }
    }

    /**
     * Angenommene Anmeldung speichern. Älterer Relay: angemeldet ohne „Nicht erreichbar“ bzw. ohne Hinweise; so wird
     * es auch gespeichert. Nur eine gesendete Schwelle sagt etwas darüber, ob der Relay Hinweise (bzw. Zertifikats-
     * Hinweise) kann: angenommen → Vormerkung gelöscht, abgelehnt → vorgemerkt (täglich still neu, siehe [sync]).
     * Alles gilt getrennt: Ein Relay, der nur `cve` kennt, lehnt `cert` und `node` ab; ein Relay mit `cve` und `cert` lehnt nur
     * `node` und `support` ab; die Schwelle für `cve` geht nie verloren.
     */
    private fun applied(id: UUID, switches: PushSwitches, support: RelaySupport, tag: String) {
        var stored = switches
        if (!support.unreachable) stored = stored.copy(unreachable = false)
        if (!support.notices) stored = stored.copy(cveMin = CveThreshold.OFF)
        if (!support.certNotices) stored = stored.copy(certMin = CertThreshold.OFF)
        if (!support.nodeNotices) stored = stored.copy(nodeMin = NodeThreshold.OFF)
        if (!support.supportNotices) stored = stored.copy(supportMin = SupportThreshold.OFF)
        val sentSupport = switches.supportMin != SupportThreshold.OFF
        val sentNode = switches.nodeMin != NodeThreshold.OFF
        val sentCve = switches.cveMin != CveThreshold.OFF
        val sentCert = switches.certMin != CertThreshold.OFF
        repo.applyPush(
            id, stored, tag, support.unreachable,
            notices = if (sentCve && !support.notices) DeferredNotices(clock.instant(), switches.cveMin) else null,
            noticesAccepted = sentCve && support.notices,
            certs = if (sentCert && !support.certNotices) DeferredCerts(clock.instant(), switches.certMin) else null,
            certsAccepted = sentCert && support.certNotices,
            nodes = if (sentNode && !support.nodeNotices) DeferredNodes(clock.instant(), switches.nodeMin) else null,
            nodesAccepted = sentNode && support.nodeNotices,
            support = if (sentSupport && !support.supportNotices) DeferredSupport(clock.instant(), switches.supportMin) else null,
            supportAccepted = sentSupport && support.supportNotices,
        )
    }

    /**
     * Die App spricht für diesen Cluster mit dem Relay: angemeldet, mindestens ein Schalter an, Relay kennt
     * Schlafzeiten. Ohne das hält sie weder Schlafzeit noch Stand (wie bisher keine Schlüssel-Nutzung ohne Schalter).
     */
    fun relayActive(id: UUID): Boolean =
        repo.record(id)?.push?.anyOn == true && repo.pushConfig(id) != null && repo.pushSynced(id) != null && !repo.noSilence(id)

    /** Stand des Clusters beim Relay lesen und vorhalten; `null`, wenn nicht gefragt wird oder es scheitert. */
    suspend fun readState(id: UUID): ClusterRelayState? {
        // Die Abfrage selbst läuft ohne das Schloss: Ein hängender Relay soll An- und Abmelden nicht aufhalten.
        val (cfg, device, writes) = mutex.withLock {
            if (!repo.isOpen || !relayActive(id)) return null
            Triple(repo.pushConfig(id) ?: return null, repo.deviceId(), sleepWrites[id] ?: 0)
        }
        val state = relay.state(cfg, device).getOrNull() ?: return null
        return mutex.withLock {
            // Inzwischen abgemeldet, oder die Schlafzeit wurde gespeichert (diese Antwort ist dann älter).
            if (!relayActive(id) || repo.pushConfig(id) != cfg || (sleepWrites[id] ?: 0) != writes) return@withLock null
            repo.setRelayState(id, state)
            state
        }
    }

    /** Zähler der gespeicherten Schlafzeit-Änderungen je Cluster. */
    private val sleepWrites = HashMap<UUID, Int>()

    /**
     * Schlafzeit des Clusters setzen ([schedule] `null`: keine); sie gilt für alle Geräte. Nach Erfolg steht
     * sie sofort im vorgehaltenen Stand.
     */
    suspend fun setSleep(id: UUID, schedule: SleepSchedule?, now: java.time.Instant = clock.instant()): Result<Unit> = mutex.withLock {
        if (!relayActive(id)) return@withLock Result.failure(PushException(PushError.INVALID_CONFIG))
        val cfg = repo.pushConfig(id) ?: return@withLock Result.failure(PushException(PushError.INVALID_CONFIG))
        val r = if (schedule != null) relay.putSleep(cfg, repo.deviceId(), schedule) else relay.deleteSleep(cfg, repo.deviceId())
        r.onSuccess {
            sleepWrites[id] = (sleepWrites[id] ?: 0) + 1
            // Ohne bekannten Stand nachlesen, statt eine letzte Meldung zu erfinden (sie stünde sonst als
            // „nicht erreichbar seit …“ da); scheitert das, die gespeicherte Schlafzeit trotzdem zeigen.
            val known = repo.relayStates()[id] ?: relay.state(cfg, repo.deviceId()).getOrNull() ?: ClusterRelayState(null, now, null)
            repo.setRelayState(id, known.copy(sleep = schedule))
        }
    }

    /** Abmelden: „Relay kennt den Cluster nicht“ heißt, es gibt nichts mehr abzumelden. */
    private fun Result<Unit>.gone(): Result<Unit> =
        if ((exceptionOrNull() as? PushException)?.error == PushError.UNKNOWN_CLUSTER) Result.success(Unit) else this

    private fun Result<Unit>.permanentFailure(): Boolean =
        (exceptionOrNull() as? PushException)?.error.let { it == PushError.INVALID_CONFIG || it == PushError.UNAUTHORIZED }

    companion object {
        /** Danach wird eine Abmeldung nicht mehr versucht (der Relay vergisst still gewordene Cluster nach 90 Tagen). */
        val UNSUBSCRIBE_EXPIRY: Duration = Duration.ofDays(90)

        /** So oft fragt die App einen Relay, der Hinweise abgelehnt hat, still neu (wie iOS `noticesRetryInterval`). */
        val NOTICES_RETRY: Duration = Duration.ofHours(24)

        /** Kennung eines FCM-Tokens zum Vergleichen (gekürzter SHA-256, nicht umkehrbar). */
        fun tokenTag(token: String): String =
            MessageDigest.getInstance("SHA-256").digest(token.toByteArray(Charsets.UTF_8)).take(16).joinToString("") { "%02x".format(it) }
    }
}
