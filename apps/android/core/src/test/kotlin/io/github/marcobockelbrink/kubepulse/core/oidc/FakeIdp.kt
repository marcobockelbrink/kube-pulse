package io.github.marcobockelbrink.kubepulse.core.oidc

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.Dispatcher
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.MockWebServer
import okhttp3.mockwebserver.RecordedRequest
import okhttp3.tls.HandshakeCertificates
import okhttp3.tls.HeldCertificate
import java.net.InetAddress
import java.net.URLDecoder
import java.time.Clock
import java.time.Instant
import java.time.ZoneId
import java.time.ZoneOffset
import java.util.Base64

const val DISCOVERY_PATH = "/realms/kube-pulse/.well-known/openid-configuration"
const val TOKEN_PATH = "/realms/kube-pulse/protocol/openid-connect/token"
const val REVOKE_PATH = "/realms/kube-pulse/protocol/openid-connect/revoke"
const val CLIENT_ID = "kube-pulse"

/** Einmal erzeugtes Testzertifikat für `localhost` (HTTPS wie in Produktion). */
private object TestTls {
    val held: HeldCertificate = HeldCertificate.Builder()
        .addSubjectAlternativeName("localhost")
        .addSubjectAlternativeName("127.0.0.1")
        .build()
    val server: HandshakeCertificates = HandshakeCertificates.Builder().heldCertificate(held).build()
    val client: HandshakeCertificates = HandshakeCertificates.Builder().addTrustedCertificate(held.certificate).build()
}

/** Ein aufgezeichneter Aufruf beim Anmeldedienst (Formular schon dekodiert). */
class Recorded(val method: String, val path: String, val headers: okhttp3.Headers, val body: String, val query: String? = null) {
    val form: Map<String, String> by lazy {
        if (body.isEmpty()) emptyMap() else body.split('&').associate {
            val (k, v) = it.split('=', limit = 2)
            URLDecoder.decode(k, "UTF-8") to URLDecoder.decode(v, "UTF-8")
        }
    }

    fun header(name: String): String? = headers[name]
}

/**
 * HTTPS-Attrappe eines Anmeldedienstes (MockWebServer) wie `HTTPStub.swift`. Antworten liefert
 * [handler]; Aufrufe werden in [requests] gesammelt.
 */
class FakeIdp(var handler: (Recorded) -> MockResponse) : AutoCloseable {
    private val server = MockWebServer()
    private val recorded = mutableListOf<Recorded>()

    init {
        server.useHttps(TestTls.server.sslSocketFactory(), false)
        server.dispatcher = object : Dispatcher() {
            override fun dispatch(request: RecordedRequest): MockResponse {
                val r = Recorded(
                    request.method ?: "",
                    request.requestUrl?.encodedPath ?: "",
                    request.headers,
                    request.body.readUtf8(),
                    request.requestUrl?.encodedQuery,
                )
                synchronized(recorded) { recorded += r }
                return handler(r)
            }
        }
        server.start(InetAddress.getByName("localhost"), 0)
    }

    val requests: List<Recorded> get() = synchronized(recorded) { recorded.toList() }

    fun requests(to: String): List<Recorded> = requests.filter { it.path == to }

    /** `https://localhost:<port>/realms/<realm>` ohne Schrägstrich am Ende. */
    fun issuer(realm: String = "kube-pulse"): String = server.url("/realms/$realm").toString()

    fun url(path: String): String = server.url(path).toString()

    /** Vertraut nur dem Testzertifikat; folgt Weiterleitungen (Standard), damit der Client sie selbst abschalten muss. */
    val http: OkHttpClient = OkHttpClient.Builder()
        .sslSocketFactory(TestTls.client.sslSocketFactory(), TestTls.client.trustManager)
        .build()

    override fun close() = server.shutdown()

    companion object {
        /** Gültiges Discovery-Dokument und Tokens (Standard: DPoP-gebunden) für [tokenBody]. */
        fun keycloak(
            discovery: ((issuer: String) -> String)? = null,
            token: (Recorded) -> MockResponse = { MockResponse() },
        ): FakeIdp {
            lateinit var idp: FakeIdp
            idp = FakeIdp { r ->
                when (r.path) {
                    DISCOVERY_PATH -> json(discovery?.invoke(idp.issuer()) ?: discoveryJson(idp.issuer()))
                    else -> token(r)
                }
            }
            return idp
        }
    }
}

/**
 * Discovery-Dokument wie `discoveryJSON` in `HTTPStub.swift`. [revocation]: `null` = Standard-Endpunkt,
 * [NO_REVOCATION] = keiner.
 */
fun discoveryJson(
    issuer: String,
    authorization: String? = null,
    token: String? = null,
    revocation: String? = null,
    methods: String = """["plain","S256"]""",
): String {
    val auth = authorization ?: "$issuer/protocol/openid-connect/auth"
    val tok = token ?: "$issuer/protocol/openid-connect/token"
    var doc = """{"issuer":"$issuer","authorization_endpoint":"$auth","token_endpoint":"$tok",""" +
        """"code_challenge_methods_supported":$methods"""
    when (revocation) {
        NO_REVOCATION -> {}
        null -> doc += ""","revocation_endpoint":"$issuer/protocol/openid-connect/revoke""""
        else -> doc += ""","revocation_endpoint":"$revocation""""
    }
    return "$doc}"
}

const val NO_REVOCATION = "<none>"

/** Token-Antwort wie `tokenJSON` in `HTTPStub.swift`; standardmäßig `token_type: DPoP`. */
fun tokenJson(access: String, refresh: String?, expiresIn: Long = 300, type: String = "DPoP"): String {
    var s = """{"access_token":"$access","token_type":"$type","expires_in":$expiresIn,"id_token":"idt""""
    if (refresh != null) s += ""","refresh_token":"$refresh""""
    return "$s}"
}

fun json(body: String, status: Int = 200): MockResponse =
    MockResponse().setResponseCode(status).setHeader("Content-Type", "application/json").setBody(body)

fun queryOf(url: String): Map<String, String> {
    val u = url.toHttpUrl()
    return u.queryParameterNames.associateWith { u.queryParameter(it) ?: "" }
}

/** DPoP-Nachweis zerlegt (Header, Claims, Signatur-Eingabe, rohe Signatur). */
class DecodedProof(jws: String) {
    private val parts = jws.split('.')
    val header: JsonObject = part(0)
    val claims: JsonObject = part(1)
    val signingInput: ByteArray = (parts[0] + "." + parts[1]).toByteArray(Charsets.US_ASCII)
    val signature: ByteArray = Base64.getUrlDecoder().decode(parts[2])

    private fun part(i: Int): JsonObject =
        Json.parseToJsonElement(String(Base64.getUrlDecoder().decode(parts[i]), Charsets.UTF_8)).jsonObject
}

/** Verstellbare Uhr für Tests. */
class TestClock(@Volatile var now: Instant = Instant.parse("2026-12-10T12:00:00Z")) : Clock() {
    override fun getZone(): ZoneId = ZoneOffset.UTC
    override fun withZone(zone: ZoneId?): Clock = this
    override fun instant(): Instant = now
    fun advance(seconds: Long) {
        now = now.plusSeconds(seconds)
    }
}
