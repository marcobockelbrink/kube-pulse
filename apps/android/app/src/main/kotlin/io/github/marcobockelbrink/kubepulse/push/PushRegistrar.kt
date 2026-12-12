package io.github.marcobockelbrink.kubepulse.push

import io.github.marcobockelbrink.kubepulse.agent.ClientIdentity
import io.github.marcobockelbrink.kubepulse.agent.PushAvailability
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushException
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import java.security.MessageDigest
import java.time.Clock
import java.time.Duration
import java.util.UUID

/** Anmelden/Abmelden beim Relay (in der App: `RelayClient`). */
interface RelayApi {
    suspend fun subscribe(cfg: PushClusterConfig, deviceId: String, fcmToken: String, switches: PushSwitches): Result<Unit>
    suspend fun unsubscribe(cfg: PushClusterConfig, deviceId: String): Result<Unit>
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
 *   nicht mit dem aktuellen Token angemeldet sind (neues Token, Anmeldung gescheitert, Push-Zugang neu).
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
                relay.subscribe(cfg, device, token, switches).onSuccess { repo.applyPush(id, switches, tokenTag(token)) }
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
        val wanted = repo.records().filter { it.push?.anyOn == true }.mapNotNull { r -> repo.pushConfig(r.id)?.let { r to it } }
        if (wanted.isEmpty()) return@withLock
        val current = token ?: fcm.current() ?: return@withLock
        val tag = tokenTag(current)
        for ((record, cfg) in wanted) {
            if (repo.pushSynced(record.id) == tag) continue
            relay.subscribe(cfg, repo.deviceId(), current, record.push!!).onSuccess { repo.markPushSynced(record.id, tag) }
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

        /** Kennung eines FCM-Tokens zum Vergleichen (gekürzter SHA-256, nicht umkehrbar). */
        fun tokenTag(token: String): String =
            MessageDigest.getInstance("SHA-256").digest(token.toByteArray(Charsets.UTF_8)).take(16).joinToString("") { "%02x".format(it) }
    }
}
