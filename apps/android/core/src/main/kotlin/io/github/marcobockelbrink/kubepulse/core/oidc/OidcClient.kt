package io.github.marcobockelbrink.kubepulse.core.oidc

import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.crypto.Dpop
import io.github.marcobockelbrink.kubepulse.core.crypto.Jwk
import io.github.marcobockelbrink.kubepulse.core.crypto.Pkce
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.doubleOrNull
import okhttp3.Call
import okhttp3.Callback
import okhttp3.CookieJar
import okhttp3.HttpUrl
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.Response
import java.io.IOException
import java.net.URI
import java.net.URISyntaxException
import java.net.URLDecoder
import java.security.MessageDigest
import java.time.Clock
import java.time.Duration
import kotlin.coroutines.resume
import kotlin.coroutines.resumeWithException

/**
 * Fehler bei Anmeldung, Erneuerung und Abmeldung, getrennt nach Art wie `OIDCError` in `OIDC.swift`.
 * Enthält nie Tokens, Codes, Verifier oder `state`, höchstens den (geprüften) OAuth-Fehlercode.
 *
 * Für die Oberfläche: [endsSession] = Sitzung ist weg, neu anmelden; [isRetryable] = später erneut
 * versuchen, Tokens bleiben.
 */
sealed class OidcException(message: String, cause: Throwable? = null) : Exception(message, cause) {
    /** Issuer oder Endpunkt ist kein https (oder hat keinen Host). */
    class InsecureUrl : OidcException("oidc: insecure url")

    /** `issuer` im Discovery-Dokument weicht vom eingerichteten ab. */
    class IssuerMismatch : OidcException("oidc: issuer mismatch")

    /** Discovery-Dokument unlesbar, unvollständig oder ohne PKCE S256. */
    class InvalidDiscovery : OidcException("oidc: invalid discovery document")

    /** Rückkehr-URL gehört nicht zu unserer Redirect-URI oder ist unvollständig. */
    class InvalidCallback : OidcException("oidc: invalid callback")

    /** `state` der Rückkehr passt nicht zur Anfrage. */
    class StateMismatch : OidcException("oidc: state mismatch")

    /** Der Anmeldedienst hat die Anmeldung abgelehnt (`error=` in der Rückkehr). */
    class AuthorizationFailed(val code: String) : OidcException("oidc: authorization failed: $code")

    /** Code oder Refresh-Token ungültig/abgelaufen (`invalid_grant`). */
    class InvalidGrant : OidcException("oidc: invalid grant")

    /** Anderer OAuth-Fehler des Token- oder Widerrufs-Endpunkts. */
    class TokenEndpoint(val code: String) : OidcException("oidc: token endpoint error: $code")

    /** Der Anmeldedienst wollte weiterleiten (3xx); wir folgen nie. */
    class RedirectNotAllowed : OidcException("oidc: redirect not allowed")

    /** Unerwarteter HTTP-Status ohne OAuth-Fehler. */
    class HttpStatus(val status: Int) : OidcException("oidc: http status $status")

    /** Antwort unlesbar oder unvollständig, oder unbekannter `token_type`. */
    class InvalidResponse : OidcException("oidc: invalid response")

    /** Netz nicht erreichbar, TLS, Zeitüberschreitung; Tokens bleiben erhalten. */
    class Network(cause: IOException) : OidcException("oidc: network error (${cause.javaClass.simpleName})", cause)

    /** Kein `revocation_endpoint`: nur lokal abmelden. */
    class RevocationUnsupported : OidcException("oidc: revocation unsupported")

    /** Keine (gültige) Sitzung mehr für diesen Issuer: neu anmelden. [cause] nennt den Grund, falls einer vorliegt. */
    class LoginRequired(cause: OidcException? = null) : OidcException("oidc: login required", cause)

    /** Token nicht an den Geräteschlüssel gebunden (`token_type` nicht DPoP) ohne Zustimmung, oder gebundene Sitzung würde ungebunden. */
    class NotSenderConstrained : OidcException("oidc: token not sender-constrained")

    /** Später erneut versuchen sinnvoll (Netz, Überlast); die Sitzung bleibt. */
    val isRetryable: Boolean
        get() = when (this) {
            is Network -> true
            is HttpStatus -> status == 429 || status in 500..599
            else -> false
        }

    /**
     * Ein erneuter Versuch mit demselben Refresh-Token gelingt nie: Sitzung löschen und neu anmelden
     * (`TokenManager.endsSession` in Swift).
     */
    val endsSession: Boolean
        get() = when (this) {
            is LoginRequired, is InvalidGrant, is IssuerMismatch, is InsecureUrl -> true
            is TokenEndpoint -> code == "invalid_client" || code == "unauthorized_client"
            else -> false
        }
}

/**
 * OIDC Authorization Code + PKCE (S256) für einen Public Client mit DPoP (RFC 9449), wie `OIDC.swift`.
 * Protokoll: `docs/superpowers/specs/2026-12-10-android-protocol-notes.md` §2.
 *
 * - Nur https; nie Weiterleitungen folgen (sonst gingen Code, Verifier oder Refresh-Token an das Ziel),
 *   keine Cookies, kein Cache – unabhängig davon, wie [http] eingestellt ist.
 * - DPoP-Nachweise nur für POSTs an Token- und Widerrufs-Endpunkt; bei `use_dpop_nonce` + gültigem
 *   `DPoP-Nonce` genau eine Wiederholung.
 * - `token_type: DPoP` = gebunden; `Bearer`/fehlend nur mit `allowUnbound` (Zustimmung je Issuer).
 * - Tokens und Codes nie protokollieren.
 */
class OidcClient internal constructor(
    http: OkHttpClient,
    private val clock: Clock,
    val redirectUri: String,
    timeouts: Timeouts,
) {
    constructor(
        http: OkHttpClient,
        clock: Clock = Clock.systemUTC(),
        redirectUri: String = REDIRECT_URI,
    ) : this(http, clock, redirectUri, Timeouts.DEFAULT)

    /** Feste Zeitgrenzen je Aufruf (überschreiben die des übergebenen Clients); nur Tests ändern sie. */
    internal data class Timeouts(val connect: Duration, val read: Duration, val write: Duration, val call: Duration) {
        companion object {
            val DEFAULT = Timeouts(
                connect = Duration.ofSeconds(10),
                read = Duration.ofSeconds(15),
                write = Duration.ofSeconds(15),
                call = Duration.ofSeconds(30),
            )
        }
    }

    internal val http: OkHttpClient = http.newBuilder()
        .followRedirects(false)
        .followSslRedirects(false)
        .cookieJar(CookieJar.NO_COOKIES)
        .cache(null)
        // eine POST-Wiederholung nach Verbindungsfehler wäre ein zweiter Token-Tausch (Refresh-Rotation)
        .retryOnConnectionFailure(false)
        // feste Zeitgrenzen: die Erneuerung im TokenManager ist nicht abbrechbar und hält die Sperre des Issuers
        .connectTimeout(timeouts.connect)
        .readTimeout(timeouts.read)
        .writeTimeout(timeouts.write)
        .callTimeout(timeouts.call)
        // Interceptors des Aufrufers sähen Codes, Verifier und Refresh-Tokens
        .apply {
            interceptors().clear()
            networkInterceptors().clear()
        }
        .build()

    // Discovery

    /** Lädt und prüft das Discovery-Dokument (ohne DPoP). */
    suspend fun discover(issuer: String): Discovery {
        val url = Discovery.url(issuer)
        val req = Request.Builder().url(url).header("Accept", "application/json").get().build()
        val (status, body) = send(req)
        if (status != 200) throw OidcException.HttpStatus(status)
        return Discovery.parse(issuer, body)
    }

    // Anmeldung

    /**
     * Autorisierungs-URL für Custom Tabs. [pkce] (Verifier, `state`) bis zur Rückkehr nur im Speicher
     * halten. [fresh] (Standard) erzwingt eine neue Anmeldung (`prompt=login`, `max_age=0`), nötig für
     * die Geräte-Registrierung. `dpop_jkt` bindet schon den Code an den Geräteschlüssel.
     */
    fun authorizationUrl(
        discovery: Discovery,
        clientId: String,
        pkce: Pkce,
        key: DeviceKeyMaterial,
        fresh: Boolean = true,
    ): String {
        val b = discovery.authorizationEndpoint.newBuilder()
            .addQueryParameter("response_type", "code")
            .addQueryParameter("client_id", clientId)
            .addQueryParameter("redirect_uri", redirectUri)
            .addQueryParameter("scope", SCOPE)
            .addQueryParameter("state", pkce.state)
            .addQueryParameter("code_challenge", pkce.challenge)
            .addQueryParameter("code_challenge_method", Pkce.METHOD)
        if (fresh) {
            b.addQueryParameter("prompt", "login")
            b.addQueryParameter("max_age", "0")
        }
        b.addQueryParameter("dpop_jkt", Jwk.thumbprint(key.publicKey))
        val url = b.build()
        if (!url.isHttps) throw OidcException.InsecureUrl()
        return url.toString()
    }

    /**
     * Prüft die Rückkehr-URL (Schema, kein Host, Pfad, genau ein `state` in konstanter Zeit verglichen)
     * und liefert den Code. `error=` → [OidcException.AuthorizationFailed].
     */
    fun parseCallback(uri: String, expectedState: String): String {
        val expected = parseUri(redirectUri) ?: throw OidcException.InvalidCallback()
        val got = parseUri(uri) ?: throw OidcException.InvalidCallback()
        if (got.isOpaque || !got.scheme.equals(expected.scheme, ignoreCase = true) ||
            !got.rawAuthority.isNullOrEmpty() || !expected.rawAuthority.isNullOrEmpty() ||
            got.rawPath != expected.rawPath
        ) {
            throw OidcException.InvalidCallback()
        }
        val items = parseQuery(got.rawQuery) ?: throw OidcException.InvalidCallback()

        val state = single(items, "state")
        if (state !is Single.One || state.value.isEmpty() || expectedState.isEmpty() ||
            !constantTimeEquals(state.value, expectedState)
        ) {
            throw OidcException.StateMismatch()
        }
        val error = single(items, "error")
        if (error is Single.One) throw OidcException.AuthorizationFailed(oauthCode(error.value))
        val code = single(items, "code")
        if (code !is Single.One || code.value.isEmpty()) throw OidcException.InvalidCallback()
        return code.value
    }

    // Token-Endpunkt

    /** Tauscht den Code gegen Tokens (PKCE-Verifier, DPoP-Nachweis). */
    suspend fun exchange(
        discovery: Discovery,
        clientId: String,
        code: String,
        verifier: String,
        key: DeviceKeyMaterial,
        allowUnbound: Boolean = false,
    ): Tokens = tokenRequest(
        discovery.tokenEndpoint,
        listOf(
            "grant_type" to "authorization_code",
            "code" to code,
            "code_verifier" to verifier,
            "redirect_uri" to redirectUri,
            "client_id" to clientId,
        ),
        clientId, key, allowUnbound,
    )

    /**
     * Erneuert mit dem Refresh-Token. Liefert der Dienst kein neues, bleibt das bisherige gültig
     * (RFC 6749 §6).
     */
    suspend fun refresh(
        discovery: Discovery,
        clientId: String,
        refreshToken: String,
        key: DeviceKeyMaterial,
        allowUnbound: Boolean = false,
    ): Tokens {
        val t = tokenRequest(
            discovery.tokenEndpoint,
            listOf("grant_type" to "refresh_token", "refresh_token" to refreshToken, "client_id" to clientId),
            clientId, key, allowUnbound,
        )
        return if (t.refreshToken == null) t.copy(refreshToken = refreshToken) else t
    }

    /**
     * Widerruft das Refresh-Token (RFC 7009). [key] `null`, wenn der Geräteschlüssel schon fehlt (dann
     * ohne Nachweis; der Dienst darf ablehnen). Ohne Endpunkt: [OidcException.RevocationUnsupported].
     */
    suspend fun revoke(discovery: Discovery, clientId: String, refreshToken: String, key: DeviceKeyMaterial?) {
        val endpoint = discovery.revocationEndpoint ?: throw OidcException.RevocationUnsupported()
        val (status, body) = post(
            endpoint,
            listOf("token" to refreshToken, "token_type_hint" to "refresh_token", "client_id" to clientId),
            key,
        )
        if (status != 200) throw oauthError(body, status)
    }

    // HTTP

    private suspend fun tokenRequest(
        endpoint: HttpUrl,
        form: List<Pair<String, String>>,
        clientId: String,
        key: DeviceKeyMaterial,
        allowUnbound: Boolean,
    ): Tokens {
        val (status, body) = post(endpoint, form, key)
        if (status != 200) throw oauthError(body, status)
        val r = parseObject(body) ?: throw OidcException.InvalidResponse()
        val access = r.string("access_token")?.takeIf { it.isNotEmpty() } ?: throw OidcException.InvalidResponse()
        val expiresIn = (r["expires_in"] as? JsonPrimitive)?.takeIf { !it.isString }?.doubleOrNull
        if (expiresIn == null || !expiresIn.isFinite() || expiresIn <= 0) throw OidcException.InvalidResponse()
        val bound = when (r.string("token_type")?.lowercase()) {
            "dpop" -> true
            "bearer", null -> false
            else -> throw OidcException.InvalidResponse()
        }
        if (!bound && !allowUnbound) throw OidcException.NotSenderConstrained()
        // höchstens einen Tag ansetzen, falls der Dienst Unsinn liefert
        val lifetimeMs = (minOf(expiresIn, MAX_LIFETIME_SECONDS) * 1000).toLong()
        return Tokens(
            accessToken = access,
            refreshToken = r.string("refresh_token")?.takeIf { it.isNotEmpty() },
            idToken = r.string("id_token"),
            expiresAt = clock.instant().plusMillis(lifetimeMs),
            isBound = bound,
            clientId = clientId,
        )
    }

    /** POST mit Formular; mit [key] DPoP-Nachweis und höchstens einer Nonce-Wiederholung. */
    private suspend fun post(endpoint: HttpUrl, form: List<Pair<String, String>>, key: DeviceKeyMaterial?): Pair<Int, String> {
        if (!endpoint.isHttps) throw OidcException.InsecureUrl()
        val body = form.joinToString("&") { (k, v) -> formEncode(k) + "=" + formEncode(v) }
            .toRequestBody(FORM)
        val base = Request.Builder().url(endpoint).header("Accept", "application/json").post(body)
        if (key == null) return send(base.build())

        val htu = endpoint.toUri()
        base.header("DPoP", Dpop.proof(key, "POST", htu, nonce = null, now = clock.instant()))
        val (status, text, nonce) = sendWithNonce(base.build())
        // Nonce verlangt (`use_dpop_nonce` + gültiger `DPoP-Nonce`): genau einmal wiederholen; sonst nie.
        if ((status != 400 && status != 401) || oauthErrorCode(text) != "use_dpop_nonce" ||
            nonce == null || !isValidNonce(nonce)
        ) {
            return status to text
        }
        base.header("DPoP", Dpop.proof(key, "POST", htu, nonce = nonce, now = clock.instant()))
        return send(base.build())
    }

    private suspend fun send(req: Request): Pair<Int, String> = sendWithNonce(req).let { it.first to it.second }

    /** Main-safe: Senden und Lesen des Körpers laufen auf OkHttps eigenen Threads. */
    private suspend fun sendWithNonce(req: Request): Triple<Int, String, String?> {
        if (!req.url.isHttps) throw OidcException.InsecureUrl()
        return try {
            http.newCall(req).awaitRead()
        } catch (e: IOException) {
            throw OidcException.Network(e)
        }
    }

    private sealed interface Single {
        object Absent : Single
        object Many : Single
        class One(val value: String) : Single
    }

    private fun single(items: List<Pair<String, String>>, name: String): Single {
        val v = items.filter { it.first == name }
        return when (v.size) {
            0 -> Single.Absent
            1 -> Single.One(v[0].second)
            else -> Single.Many
        }
    }

    companion object {
        /** Wie iOS; muss beim Anmeldedienst registriert sein (ein Schrägstrich, kein Host). */
        const val REDIRECT_URI = "io.github.marcobockelbrink.kubepulse:/oauth/callback"
        const val SCOPE = "openid profile offline_access"
        private const val MAX_LIFETIME_SECONDS = 86_400.0
        private val FORM = "application/x-www-form-urlencoded".toMediaType()

        /** RFC 9449 §8.1: `nonce = 1*NQCHAR` (sichtbares ASCII ohne `"` und `\`), höchstens 512 Zeichen. */
        internal fun isValidNonce(s: String): Boolean =
            s.isNotEmpty() && s.length <= 512 && s.all { it in '!'..'~' && it != '"' && it != '\\' }

        /** Nur `A-Za-z0-9-._~` bleiben, alles andere (UTF-8) als `%XX`. */
        internal fun formEncode(s: String): String {
            val sb = StringBuilder()
            for (b in s.toByteArray(Charsets.UTF_8)) {
                val c = b.toInt() and 0xff
                val ch = c.toChar()
                if (ch in 'A'..'Z' || ch in 'a'..'z' || ch in '0'..'9' || ch == '-' || ch == '.' || ch == '_' || ch == '~') {
                    sb.append(ch)
                } else {
                    sb.append('%').append(HEX[c shr 4]).append(HEX[c and 0x0f])
                }
            }
            return sb.toString()
        }

        private const val HEX = "0123456789ABCDEF"

        /** OAuth-Fehlercodes sind kurze ASCII-Wörter; alles andere nicht weiterreichen. */
        internal fun oauthCode(s: String): String =
            if (s.isNotEmpty() && s.length <= 64 && s.all { it in 'a'..'z' || it in 'A'..'Z' || it == '_' }) s else "unknown"

        private fun oauthErrorCode(body: String): String? = parseObject(body)?.string("error")

        private fun oauthError(body: String, status: Int): OidcException {
            val code = oauthErrorCode(body) ?: return OidcException.HttpStatus(status)
            if (code == "invalid_grant") return OidcException.InvalidGrant()
            return OidcException.TokenEndpoint(oauthCode(code))
        }

        private fun parseObject(body: String): JsonObject? = try {
            Json.parseToJsonElement(body) as? JsonObject
        } catch (_: IllegalArgumentException) {
            null
        }

        private fun JsonObject.string(name: String): String? =
            (this[name] as? JsonPrimitive)?.takeIf { it.isString }?.content

        private fun parseUri(s: String): URI? = try {
            URI(s)
        } catch (_: URISyntaxException) {
            null
        }

        /** Query in Paare; `%XX` wird dekodiert, `+` bleibt `+` (wie `URLComponents`). Unlesbar: `null`. */
        private fun parseQuery(raw: String?): List<Pair<String, String>>? {
            if (raw.isNullOrEmpty()) return emptyList()
            return try {
                raw.split('&').filter { it.isNotEmpty() }.map {
                    val i = it.indexOf('=')
                    val k = if (i < 0) it else it.substring(0, i)
                    val v = if (i < 0) "" else it.substring(i + 1)
                    decode(k) to decode(v)
                }
            } catch (_: IllegalArgumentException) {
                null
            }
        }

        private fun decode(s: String): String = URLDecoder.decode(s.replace("+", "%2B"), Charsets.UTF_8)

        private fun constantTimeEquals(a: String, b: String): Boolean =
            MessageDigest.isEqual(a.toByteArray(Charsets.UTF_8), b.toByteArray(Charsets.UTF_8))
    }
}

/**
 * Ausführen und Antwort lesen auf OkHttps Thread (blockiert den Aufrufer nie); Abbruch der Coroutine
 * bricht den Aufruf ab. Liefert Status, Körper (höchstens [MAX_BODY_BYTES]) und `DPoP-Nonce`.
 */
private suspend fun Call.awaitRead(): Triple<Int, String, String?> = suspendCancellableCoroutine { cont ->
    enqueue(object : Callback {
        override fun onResponse(call: Call, response: Response) {
            val read = runCatching { response.use(::read) }
            read.fold(cont::resume, cont::resumeWithException)
        }

        override fun onFailure(call: Call, e: IOException) {
            cont.resumeWithException(e)
        }
    })
    cont.invokeOnCancellation { cancel() }
}

private const val MAX_BODY_BYTES = 256 * 1024

private fun read(r: Response): Triple<Int, String, String?> {
    if (r.code in 300..399) throw OidcException.RedirectNotAllowed()
    if (!r.request.url.isHttps) throw OidcException.InsecureUrl()
    val bytes = r.body?.byteStream()?.use { it.readNBytes(MAX_BODY_BYTES + 1) } ?: ByteArray(0)
    if (bytes.size > MAX_BODY_BYTES) throw OidcException.InvalidResponse()
    return Triple(r.code, String(bytes, Charsets.UTF_8), r.header("DPoP-Nonce"))
}
