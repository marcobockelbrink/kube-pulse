package io.github.marcobockelbrink.kubepulse.core.push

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
import kotlin.coroutines.cancellation.CancellationException
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/** Fehlerarten beim Relay, für die Oberfläche. */
enum class PushError { OFFLINE, UNAUTHORIZED, TOO_MANY_DEVICES, RATE_LIMITED, UNAVAILABLE, SERVER, INVALID_CONFIG, UNKNOWN_CLUSTER }

class PushException(val error: PushError) : Exception("push: $error")

/**
 * Anmelden und Abmelden dieses Geräts beim Relay (`PUT/DELETE /v1/subscriptions/{cluster}/{device}`,
 * HMAC mit dem subscribe_key). Nur https, nie Weiterleitungen, keine Wiederholung nach Verbindungsfehler,
 * feste Zeitgrenzen, Körper begrenzt; Interceptors des Aufrufers werden entfernt. Token und Schlüssel
 * werden nie protokolliert. Ungültige Konfiguration (kein https, Zugangsdaten in der URL, falsche cluster_id/Schlüssel) und alle Netz-/Serverfehler
 * kommen als [Result] mit [PushException]; nur falsche app-gelieferte Werte (Geräte-ID, FCM-Token) sind
 * [IllegalArgumentException].
 */
class RelayClient internal constructor(
    http: OkHttpClient,
    private val clock: Clock,
    private val newCall: ((OkHttpClient, Request) -> Call)?,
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

    suspend fun subscribe(cfg: PushClusterConfig, deviceId: String, fcmToken: String, switches: PushSwitches): Result<Unit> {
        require(TOKEN.matches(fcmToken)) { "invalid fcm token" }
        val body = buildJsonObject {
            put("platform", "android")
            put("token", fcmToken)
            put("environment", "production")
            put("red", switches.red)
            put("yellow", switches.yellow)
            put("green", switches.green)
            put("details", switches.details)
        }.toString().toByteArray(Charsets.UTF_8)
        return call(cfg, deviceId, "PUT", body)
    }

    suspend fun unsubscribe(cfg: PushClusterConfig, deviceId: String): Result<Unit> =
        call(cfg, deviceId, "DELETE", ByteArray(0))

    private suspend fun call(cfg: PushClusterConfig, deviceId: String, method: String, body: ByteArray): Result<Unit> {
        // App-gelieferte Werte: Programmierfehler
        require(ID.matches(deviceId)) { "invalid device id" }
        // Aus der Konfiguration (Einrichtungslink): nie werfen, sondern als Ergebnis melden
        val base = cfg.relayUrl.toHttpUrlOrNull()
        if (base == null || !base.isHttps || base.username.isNotEmpty() || base.password.isNotEmpty() ||
            !ID.matches(cfg.clusterId) || cfg.subscribeKey.size != KEY_BYTES
        ) {
            return Result.failure(PushException(PushError.INVALID_CONFIG))
        }
        // Basis-Pfad bleibt (wie url.JoinPath in Go), Query und Fragment entfallen
        val url = base.newBuilder().query(null).fragment(null)
            .addPathSegments("v1/subscriptions/${cfg.clusterId}/$deviceId").build()
        val ts = clock.instant().epochSecond
        return try {
            val rb = Request.Builder().url(url)
                .header("Accept", "application/json")
                .header(RelaySignature.HEADER_TIMESTAMP, ts.toString())
                .header(RelaySignature.HEADER_SIGNATURE, RelaySignature.sign(cfg.subscribeKey, method, url.encodedPath, ts, body))
            val req = if (method == "PUT") rb.put(body.toRequestBody(JSON)).build() else rb.delete().build()
            val (status, text) = (newCall?.invoke(http, req) ?: http.newCall(req)).awaitRead()
            map(status, text)
        } catch (_: IOException) {
            Result.failure(PushException(PushError.OFFLINE))
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            Result.failure(PushException(PushError.SERVER))
        }
    }

    private fun map(status: Int, body: String): Result<Unit> {
        val code = (try {
            (Json.parseToJsonElement(body) as? JsonObject)?.get("error") as? JsonPrimitive
        } catch (_: IllegalArgumentException) {
            null
        })?.takeIf { it.isString }?.content
        val err = when {
            status == 200 -> return Result.success(Unit)
            status == 409 && code == "replayed" -> return Result.success(Unit)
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

/** Main-safe: Senden und Lesen auf OkHttps Threads; Abbruch bricht den Aufruf ab. Liefert Status und Körper (begrenzt). */
private suspend fun Call.awaitRead(): Pair<Int, String> = suspendCancellableCoroutine { cont ->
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

private fun readBody(r: Response): Pair<Int, String> {
    // 3xx und https-Verstoß nie folgen/auswerten: Status zählt, Körper nicht
    val limit = 64 * 1024
    val bytes = r.body?.byteStream()?.use { it.readNBytes(limit + 1) } ?: ByteArray(0)
    val text = if (bytes.size > limit || r.code in 300..399) "" else String(bytes, Charsets.UTF_8)
    return r.code to text
}
