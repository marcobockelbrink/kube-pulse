package io.github.marcobockelbrink.kubepulse.core.push

import io.github.marcobockelbrink.kubepulse.core.watch.WatchRelayAccess
import kotlinx.coroutines.delay
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.put
import okhttp3.Call
import okhttp3.Callback
import okhttp3.CookieJar
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import java.io.IOException
import java.time.Clock
import java.time.Duration
import java.time.Instant
import kotlin.coroutines.cancellation.CancellationException
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/**
 * Was der Relay bei der Anmeldung angenommen hat (ältere, selbst betriebene Relays kennen nicht alles).
 *
 * @property unreachable „Nicht erreichbar“ und Schlafzeiten.
 * @property notices Hinweise (`notice_min`); `true` auch, wenn keine Schwelle verlangt war (dann ist nichts abgelehnt).
 * @property certNotices Zertifikats-Hinweise (`notice_min.cert`); `true` auch, wenn keine Schwelle verlangt war. Ein
 *   Relay, der nur `cve` kennt, lehnt `cert` ab: Dann gilt [notices] und [certNotices] ist `false`.
 * @property nodeNotices Hinweise zu verschwundenen Nodes (`notice_min.node`); `true` auch, wenn nichts verlangt war. Ein
 *   Relay mit `cve` und `cert`, aber ohne `node`, lehnt `node` ab: Dann bleiben [notices] und [certNotices].
 * @property supportNotices Hinweise zum Support-Ende (`notice_min.support`); `true` auch, wenn nichts verlangt war.
 */
data class RelaySupport(
    val unreachable: Boolean,
    val notices: Boolean,
    val certNotices: Boolean = true,
    val nodeNotices: Boolean = true,
    val supportNotices: Boolean = true,
) {
    companion object {
        val ALL = RelaySupport(unreachable = true, notices = true)
    }
}

/** Fehlerarten beim Relay, für die Oberfläche. */
enum class PushError {
    OFFLINE, UNAUTHORIZED, TOO_MANY_DEVICES, RATE_LIMITED, UNAVAILABLE, SERVER, INVALID_CONFIG, UNKNOWN_CLUSTER,

    /** `400 invalid_field`: bei der Anmeldung meist ein älterer Relay, der ein neues Feld nicht kennt. */
    INVALID_FIELD,

    /** `409 replayed` beim Lesen: Diese Unterschrift galt schon einmal. */
    REPLAYED,
}

class PushException(val error: PushError) : Exception("push: $error")

/**
 * Anmelden und Abmelden dieses Geräts beim Relay (`PUT/DELETE /v1/subscriptions/{cluster}/{device}`) sowie
 * Schlafzeit (`PUT/DELETE /v1/clusters/{cluster}/sleep/{device}`) und Stand (`GET …/state/{device}`) eines
 * Clusters, HMAC mit dem subscribe_key (der Stand auf der Uhr mit dem Leseschlüssel). Nur https, nie Weiterleitungen, keine Wiederholung nach Verbindungsfehler,
 * feste Zeitgrenzen, Körper begrenzt; Interceptors des Aufrufers werden entfernt. Token und Schlüssel
 * werden nie protokolliert. Ungültige Konfiguration (kein https, Zugangsdaten in der URL, falsche cluster_id/Schlüssel) und alle Netz-/Serverfehler
 * kommen als [Result] mit [PushException]; nur falsche app-gelieferte Werte (Geräte-ID, FCM-Token) sind
 * [IllegalArgumentException].
 */
class RelayClient internal constructor(
    http: OkHttpClient,
    private val clock: Clock,
    private val newCall: ((OkHttpClient, Request) -> Call)?,
    private val pause: suspend (Duration) -> Unit = { delay(it.toMillis()) },
) {
    constructor(http: OkHttpClient, clock: Clock = Clock.systemUTC()) : this(http, clock, null)

    private val http: OkHttpClient = http.newBuilder()
        .followRedirects(false)
        .followSslRedirects(false)
        .cookieJar(CookieJar.NO_COOKIES)
        .cache(null)
        .retryOnConnectionFailure(false)
        .connectTimeout(Duration.ofSeconds(10))
        .readTimeout(Duration.ofSeconds(15))
        .writeTimeout(Duration.ofSeconds(15))
        .callTimeout(Duration.ofSeconds(30))
        .apply {
            interceptors().clear()
            networkInterceptors().clear()
        }
        .build()

    /** Welche Arten von Hinweisen eine Anmeldung trägt (`notice_min`). */
    private data class Kinds(val cve: Boolean, val cert: Boolean, val node: Boolean, val support: Boolean) {
        val any get() = cve || cert || node || support
    }

    private val noKinds = Kinds(cve = false, cert = false, node = false, support = false)

    /**
     * Meldet das Gerät an. Ein älterer Relay lehnt neue Felder ab (`400 invalid_field`); dann fallen die Arten einzeln
     * weg, die neueste zuerst (`support`, `node`, `cert`), `cve` zuletzt: Ein Relay mit `cve` und `cert` behält beide, einer nur mit `cve`
     * behält `cve`. Kennt er gar keine Hinweise (`notice_min`), gilt die Anmeldung ohne das Feld, beim noch älteren auch
     * ohne „Nicht erreichbar“ (und ohne Schlafzeiten); das sagt das Ergebnis ([RelaySupport]).
     */
    suspend fun subscribe(cfg: PushClusterConfig, deviceId: String, fcmToken: String, switches: PushSwitches): Result<RelaySupport> {
        require(TOKEN.matches(fcmToken)) { "invalid fcm token" }
        val wanted = Kinds(
            cve = switches.cveMin != CveThreshold.OFF,
            cert = switches.certMin != CertThreshold.OFF,
            node = switches.nodeMin != NodeThreshold.OFF,
            support = switches.supportMin != SupportThreshold.OFF,
        )
        fun body(withUnreachable: Boolean, k: Kinds) = buildJsonObject {
            put("platform", "android")
            put("token", fcmToken)
            put("environment", "production")
            put("red", switches.red)
            put("yellow", switches.yellow)
            put("green", switches.green)
            put("details", switches.details)
            if (withUnreachable) put("unreachable", switches.unreachable)
            if (k.any) {
                put("notice_min", buildJsonObject {
                    if (k.cve) put("cve", switches.cveMin.wire)
                    if (k.cert) put("cert", switches.certMin.wire)
                    if (k.node) put("node", switches.nodeMin.wire)
                    if (k.support) put("support", switches.supportMin.wire)
                })
            }
        }.toString().toByteArray(Charsets.UTF_8)
        // Ohne Schwelle ist nichts abgelehnt: die Art gilt dann als bekannt.
        fun support(unreachable: Boolean, sent: Kinds) = RelaySupport(
            unreachable = unreachable,
            notices = !wanted.cve || sent.cve,
            certNotices = !wanted.cert || sent.cert,
            nodeNotices = !wanted.node || sent.node,
            supportNotices = !wanted.support || sent.support,
        )
        val path = "v1/subscriptions/${cfg.clusterId}/$deviceId"
        // Von allem über weniger bis nichts; gleiche Stufen nur einmal.
        val steps = buildList {
            fun step(k: Kinds) { if (lastOrNull() != k) add(k) }
            step(wanted)
            step(wanted.copy(support = false))
            step(wanted.copy(support = false, node = false))
            step(wanted.copy(support = false, node = false, cert = false))
            step(noKinds)
        }
        for ((i, k) in steps.withIndex()) {
            val r = call(cfg, deviceId, "PUT", path, body(withUnreachable = true, k))
            if (errorOf(r) != PushError.INVALID_FIELD) return r.map { support(unreachable = true, k) }
            if (i == steps.lastIndex) break
        }
        // Älterer Relay: einmal ohne die neuen Felder. Scheitert auch das, lag es nicht an ihnen.
        return call(cfg, deviceId, "PUT", path, body(withUnreachable = false, noKinds))
            .map { support(unreachable = false, noKinds) }.notInvalidField()
    }

    suspend fun unsubscribe(cfg: PushClusterConfig, deviceId: String): Result<Unit> =
        call(cfg, deviceId, "DELETE", "v1/subscriptions/${cfg.clusterId}/$deviceId", null).map { }

    /** Setzt die Schlafzeit des Clusters; sie gilt für alle Geräte. */
    suspend fun putSleep(cfg: PushClusterConfig, deviceId: String, schedule: SleepSchedule): Result<Unit> {
        if (!schedule.isValid) return Result.failure(PushException(PushError.INVALID_CONFIG))
        val body = schedule.wireJson().toByteArray(Charsets.UTF_8)
        return call(cfg, deviceId, "PUT", "v1/clusters/${cfg.clusterId}/sleep/$deviceId", body).map { }.notInvalidField()
    }

    suspend fun deleteSleep(cfg: PushClusterConfig, deviceId: String): Result<Unit> =
        call(cfg, deviceId, "DELETE", "v1/clusters/${cfg.clusterId}/sleep/$deviceId", null).map { }

    /**
     * Liest Schlafzeit, letzte Meldung und Abmeldung. Jede Unterschrift gilt dabei einmal (Sekundenraster):
     * Bei `409 replayed` fragt die App eine Sekunde später einmal neu.
     */
    suspend fun state(cfg: PushClusterConfig, deviceId: String): Result<ClusterRelayState> = state(Target(cfg, deviceId))

    /**
     * Wie oben, für die Uhr mit ihrem Leseschlüssel ([stateReadKey]). Hier kommt auch die Geräte-ID von außen (vom Handy):
     * Eine ungültige ist [PushError.INVALID_CONFIG].
     */
    suspend fun state(access: WatchRelayAccess): Result<ClusterRelayState> {
        if (!ID.matches(access.deviceId)) return Result.failure(PushException(PushError.INVALID_CONFIG))
        return state(Target(access.url, access.clusterId, access.deviceId, access.readKey))
    }

    private suspend fun state(to: Target): Result<ClusterRelayState> {
        val path = "v1/clusters/${to.clusterId}/state/${to.deviceId}"
        var r = exchange(to, "GET", path, null, replayIsSuccess = false)
        if (errorOf(r) == PushError.REPLAYED) {
            pause(Duration.ofSeconds(1))
            r = exchange(to, "GET", path, null, replayIsSuccess = false)
            if (errorOf(r) == PushError.REPLAYED) return Result.failure(PushException(PushError.SERVER))
        }
        return r.mapCatching { a ->
            ClusterRelayState.parse(a.body)?.inPhoneTime(a.date, clock.instant()) ?: throw PushException(PushError.SERVER)
        }
    }

    private fun errorOf(r: Result<*>): PushError? = (r.exceptionOrNull() as? PushException)?.error

    /** Außerhalb der Anmeldung ist `invalid_field` ein gewöhnlicher Fehler des Relays. */
    private fun <T> Result<T>.notInvalidField(): Result<T> =
        if (errorOf(this) == PushError.INVALID_FIELD) Result.failure(PushException(PushError.SERVER)) else this

    /** Wohin eine Anfrage geht und womit sie unterschrieben wird ([key]: `subscribe_key` oder Leseschlüssel). */
    private class Target(val relayUrl: String, val clusterId: String, val deviceId: String, val key: ByteArray) {
        constructor(cfg: PushClusterConfig, deviceId: String) : this(cfg.relayUrl, cfg.clusterId, deviceId, cfg.subscribeKey)
    }

    /** @property date Uhr des Relays (`Date`-Kopf), falls genannt. */
    private class Answer(val body: String, val date: Instant?)

    private suspend fun call(cfg: PushClusterConfig, deviceId: String, method: String, path: String, body: ByteArray?): Result<String> =
        exchange(Target(cfg, deviceId), method, path, body).map { it.body }

    /** Schickt eine unterschriebene Anfrage und liefert die Antwort. [body] `null`: kein Körper. */
    private suspend fun exchange(
        to: Target,
        method: String,
        path: String,
        body: ByteArray?,
        replayIsSuccess: Boolean = true,
    ): Result<Answer> {
        // App-gelieferte Werte: Programmierfehler
        require(ID.matches(to.deviceId)) { "invalid device id" }
        // Aus der Konfiguration (Einrichtungslink): nie werfen, sondern als Ergebnis melden
        val base = to.relayUrl.toHttpUrlOrNull()
        if (base == null || !base.isHttps || base.username.isNotEmpty() || base.password.isNotEmpty() ||
            !ID.matches(to.clusterId) || to.key.size != KEY_BYTES
        ) {
            return Result.failure(PushException(PushError.INVALID_CONFIG))
        }
        // Basis-Pfad bleibt (wie url.JoinPath in Go), Query und Fragment entfallen
        val url = base.newBuilder().query(null).fragment(null)
            .addPathSegments(path).build()
        val ts = clock.instant().epochSecond
        return try {
            val rb = Request.Builder().url(url)
                .header("Accept", "application/json")
                .header(RelaySignature.HEADER_TIMESTAMP, ts.toString())
                .header(RelaySignature.HEADER_SIGNATURE, RelaySignature.sign(to.key, method, url.encodedPath, ts, body ?: ByteArray(0)))
            val req = when (method) {
                "PUT" -> rb.put((body ?: ByteArray(0)).toRequestBody(JSON))
                "GET" -> rb.get()
                else -> rb.delete()
            }.build()
            val (status, text, date) = (newCall?.invoke(http, req) ?: http.newCall(req)).awaitRead()
            map(status, text, replayIsSuccess).map { Answer(it, date) }
        } catch (_: IOException) {
            Result.failure(PushException(PushError.OFFLINE))
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            Result.failure(PushException(PushError.SERVER))
        }
    }

    private fun map(status: Int, body: String, replayIsSuccess: Boolean): Result<String> {
        val code = (try {
            (Json.parseToJsonElement(body) as? JsonObject)?.get("error") as? JsonPrimitive
        } catch (_: IllegalArgumentException) {
            null
        })?.takeIf { it.isString }?.content
        val err = when {
            status == 200 -> return Result.success(body)
            // Eine Änderung, die schon gewirkt hat, ist erledigt; eine Abfrage braucht eine neue Unterschrift
            status == 409 && code == "replayed" -> if (replayIsSuccess) return Result.success(body) else PushError.REPLAYED
            status == 400 && code == "invalid_field" -> PushError.INVALID_FIELD
            status == 409 && code == "too_many_devices" -> PushError.TOO_MANY_DEVICES
            status == 401 -> PushError.UNAUTHORIZED
            status == 429 -> PushError.RATE_LIMITED
            // Relay kennt den Cluster nicht (noch nie gemeldet oder vergessen): beim Abmelden heißt das „schon weg“
            status == 404 && code == "unknown_cluster" -> PushError.UNKNOWN_CLUSTER
            status == 502 || status == 503 || status == 504 -> PushError.UNAVAILABLE
            else -> PushError.SERVER
        }
        return Result.failure(PushException(err))
    }

    private companion object {
        val JSON = "application/json".toMediaType()
        val ID = Regex("[0-9a-f]{32}")
        const val KEY_BYTES = 32

        /** FCM-Token wie vom Relay angenommen. */
        val TOKEN = Regex("[A-Za-z0-9_:-]{100,1024}")
    }
}

/** Main-safe: Senden und Lesen auf OkHttps Threads; Abbruch bricht den Aufruf ab. Liefert Status, Körper (begrenzt) und `Date`. */
private suspend fun Call.awaitRead(): Triple<Int, String, Instant?> = suspendCancellableCoroutine { cont ->
    enqueue(object : Callback {
        override fun onResponse(call: Call, response: Response) {
            runCatching { response.use(::readBody) }.fold(cont::resume, cont::resumeWithException)
        }

        override fun onFailure(call: Call, e: IOException) {
            cont.resumeWithException(e)
        }
    })
    cont.invokeOnCancellation { cancel() }
}

private fun readBody(r: Response): Triple<Int, String, Instant?> {
    // 3xx und https-Verstoß nie folgen/auswerten: Status zählt, Körper nicht
    val limit = 64 * 1024
    val bytes = r.body?.byteStream()?.use { it.readNBytes(limit + 1) } ?: ByteArray(0)
    val text = if (bytes.size > limit || r.code in 300..399) "" else String(bytes, Charsets.UTF_8)
    return Triple(r.code, text, r.headers.getInstant("Date"))
}
