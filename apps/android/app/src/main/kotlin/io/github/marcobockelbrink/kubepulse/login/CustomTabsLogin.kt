package io.github.marcobockelbrink.kubepulse.login

import android.os.Bundle
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.crypto.Pkce
import io.github.marcobockelbrink.kubepulse.core.oidc.Discovery
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcException
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import io.github.marcobockelbrink.kubepulse.model.LoginCancelled
import io.github.marcobockelbrink.kubepulse.model.LoginProvider
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.withContext
import java.net.URI
import java.util.Base64
import java.util.UUID

/**
 * Eine laufende Anmeldung im Browser. Liegt als Extra im Intent der `LoginActivity` und übersteht so den
 * Prozess-Tod, während der Custom Tab vorne ist (wie AppAuth). Der Verifier allein nützt niemandem: Der
 * Code ist an den Geräteschlüssel gebunden (`dpop_jkt`) und nur einmal einlösbar. Nie protokollieren.
 */
data class LoginRequest(
    val authUrl: String,
    val state: String,
    val verifier: String,
    val config: ClusterConfig,
) {
    override fun toString(): String = "LoginRequest(cluster=${config.id})"

    fun toBundle(): Bundle = Bundle().apply {
        putString(K_URL, authUrl)
        putString(K_STATE, state)
        putString(K_VERIFIER, verifier)
        putString(K_ID, config.id.toString())
        putString(K_NAME, config.name)
        putString(K_ADDR, config.addr)
        putString(K_ENROLL, config.enrollAddr)
        putString(K_ISSUER, config.issuer.toString())
        putString(K_CLIENT, config.clientId)
        putString(K_CA, Base64.getEncoder().encodeToString(config.serverCaDer))
    }

    companion object {
        private const val K_URL = "kp.login.url"
        private const val K_STATE = "kp.login.state"
        private const val K_VERIFIER = "kp.login.verifier"
        private const val K_ID = "kp.login.id"
        private const val K_NAME = "kp.login.name"
        private const val K_ADDR = "kp.login.addr"
        private const val K_ENROLL = "kp.login.enroll"
        private const val K_ISSUER = "kp.login.issuer"
        private const val K_CLIENT = "kp.login.client"
        private const val K_CA = "kp.login.ca"

        /** `null`, wenn etwas fehlt oder nicht lesbar ist (z. B. fremder Start ohne Anfrage). */
        fun fromBundle(b: Bundle?): LoginRequest? {
            if (b == null) return null
            return try {
                LoginRequest(
                    authUrl = b.getString(K_URL) ?: return null,
                    state = b.getString(K_STATE)?.takeIf { it.isNotEmpty() } ?: return null,
                    verifier = b.getString(K_VERIFIER)?.takeIf { it.isNotEmpty() } ?: return null,
                    config = ClusterConfig(
                        id = UUID.fromString(b.getString(K_ID) ?: return null),
                        name = b.getString(K_NAME) ?: return null,
                        addr = b.getString(K_ADDR) ?: return null,
                        enrollAddr = b.getString(K_ENROLL) ?: return null,
                        issuer = URI(b.getString(K_ISSUER) ?: return null),
                        clientId = b.getString(K_CLIENT) ?: return null,
                        serverCaDer = Base64.getDecoder().decode(b.getString(K_CA) ?: return null),
                    ),
                )
            } catch (_: IllegalArgumentException) {
                null
            } catch (_: java.net.URISyntaxException) {
                null
            }
        }
    }
}

/** Ergebnis aus dem Browser (über `RedirectActivity` → `LoginActivity`). */
sealed interface LoginResult {
    /** Rücksprung-URI; geprüft wird sie erst beim Tausch (Schema, Pfad, `state`). */
    data class Redirect(val uri: String) : LoginResult {
        override fun toString(): String = "Redirect"
    }

    /** Browser ohne Rücksprung geschlossen. */
    data object Cancelled : LoginResult

    /** Kein Browser für Custom Tabs vorhanden o. Ä. */
    data object Failed : LoginResult
}

/** Die OIDC-Schritte, die die Anmeldung braucht (in Tests ersetzbar). */
interface AuthCodeFlow {
    suspend fun discover(issuer: String): Discovery
    fun authorizationUrl(discovery: Discovery, clientId: String, pkce: Pkce, key: DeviceKeyMaterial): String
    fun parseCallback(uri: String, expectedState: String): String
    suspend fun exchange(discovery: Discovery, clientId: String, code: String, verifier: String, key: DeviceKeyMaterial): Tokens
}

/** [AuthCodeFlow] mit dem echten [OidcClient]: frische Anmeldung (`prompt=login`, `max_age=0`), DPoP. */
/** [client] wird erst beim ersten Aufruf (auf IO) gebaut: OkHttp richtet dabei TLS ein. */
class OidcAuthCodeFlow(private val client: () -> OidcClient) : AuthCodeFlow {
    private val oidc get() = client()

    override suspend fun discover(issuer: String) = oidc.discover(issuer)

    override fun authorizationUrl(discovery: Discovery, clientId: String, pkce: Pkce, key: DeviceKeyMaterial) =
        oidc.authorizationUrl(discovery, clientId, pkce, key, fresh = true)

    override fun parseCallback(uri: String, expectedState: String) = oidc.parseCallback(uri, expectedState)

    /** Ungebundene Tokens kommen mit `isBound == false` zurück; ob sie gelten, entscheidet `AppModel`. */
    override suspend fun exchange(discovery: Discovery, clientId: String, code: String, verifier: String, key: DeviceKeyMaterial) =
        oidc.exchange(discovery, clientId, code, verifier, key, allowUnbound = true)
}

/**
 * [LoginProvider] mit Custom Tabs. [launch] öffnet die `LoginActivity` (sie startet den Custom Tab und
 * meldet sich mit [onResult] zurück).
 *
 * - Discovery, PKCE, Tausch und DPoP-Signatur laufen auf [io], nie auf Main.
 * - Stirbt der Prozess, während der Browser vorne ist, kommt der Rücksprung im neuen Prozess ohne
 *   wartende Anmeldung an: Er wird als [resumable] gemerkt; die App setzt mit `AppModel.resumeLogin` fort,
 *   und [login] nimmt dann ihn statt den Browser erneut zu öffnen.
 */
class CustomTabsLogin(
    private val flow: AuthCodeFlow,
    private val io: CoroutineDispatcher,
    private val launch: (LoginRequest) -> Unit,
) : LoginProvider {
    private class Waiting(val request: LoginRequest, val result: CompletableDeferred<LoginResult>)

    private val lock = Any()
    private var waiting: Waiting? = null
    private var orphan: Pair<LoginRequest, String>? = null
    private val mutableResumable = MutableStateFlow<LoginRequest?>(null)

    /** Ein Rücksprung aus einem früheren Prozess wartet auf Fortsetzung. */
    val resumable: StateFlow<LoginRequest?> = mutableResumable.asStateFlow()

    override suspend fun login(config: ClusterConfig, key: DeviceKeyMaterial): Tokens {
        val resumed = synchronized(lock) {
            orphan?.takeIf { it.first.config.id == config.id }?.also {
                orphan = null
                mutableResumable.value = null
            }
        }
        if (resumed != null) return finish(resumed.first, resumed.second, key, null)

        val issuer = config.issuer.toString()
        val (discovery, request) = withContext(io) {
            val d = flow.discover(issuer)
            val pkce = Pkce.new()
            d to LoginRequest(flow.authorizationUrl(d, config.clientId, pkce, key), pkce.state, pkce.verifier, config)
        }
        val result = CompletableDeferred<LoginResult>()
        val mine = Waiting(request, result)
        synchronized(lock) {
            waiting?.result?.complete(LoginResult.Cancelled) // nie zwei Anmeldungen zugleich
            waiting = mine
        }
        try {
            launch(request)
            return when (val r = result.await()) {
                is LoginResult.Redirect -> finish(request, r.uri, key, discovery)
                LoginResult.Cancelled -> throw LoginCancelled()
                LoginResult.Failed -> throw OidcException.InvalidCallback()
            }
        } finally {
            synchronized(lock) { if (waiting === mine) waiting = null }
        }
    }

    private suspend fun finish(request: LoginRequest, uri: String, key: DeviceKeyMaterial, discovery: Discovery?): Tokens =
        withContext(io) {
            val code = flow.parseCallback(uri, request.state)
            val d = discovery ?: flow.discover(request.config.issuer.toString())
            flow.exchange(d, request.config.clientId, code, request.verifier, key)
        }

    /** Ergebnis aus der `LoginActivity` (Main). Ohne passende wartende Anmeldung: für die Fortsetzung merken. */
    fun onResult(request: LoginRequest, result: LoginResult) {
        synchronized(lock) {
            val w = waiting
            if (w != null && w.request.state == request.state) {
                w.result.complete(result)
                return
            }
            if (result is LoginResult.Redirect) {
                orphan = request to result.uri
                mutableResumable.value = request
            }
        }
    }

    /** Fortsetzung erledigt oder nicht mehr möglich: gemerkten Rücksprung verwerfen. */
    fun dropOrphan() {
        synchronized(lock) {
            orphan = null
            mutableResumable.value = null
        }
    }
}
