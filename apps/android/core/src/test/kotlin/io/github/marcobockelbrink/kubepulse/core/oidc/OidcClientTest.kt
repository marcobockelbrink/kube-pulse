package io.github.marcobockelbrink.kubepulse.core.oidc

import io.github.marcobockelbrink.kubepulse.core.crypto.Jwk
import io.github.marcobockelbrink.kubepulse.core.crypto.Pkce
import io.github.marcobockelbrink.kubepulse.core.crypto.TestKeys
import kotlinx.coroutines.async
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.Cookie
import okhttp3.CookieJar
import okhttp3.HttpUrl
import okhttp3.OkHttpClient
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.SocketPolicy
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.MessageDigest
import java.security.Signature
import java.time.Instant
import java.util.Base64
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit
import java.util.concurrent.atomic.AtomicInteger

inline fun <reified T : Throwable> expectThrows(noinline block: suspend () -> Unit): T =
    assertThrows(T::class.java) { runBlocking { block() } }

/** Portiert aus `OIDCTests.swift` (gleiche Erwartungen), dazu Android-Ergänzungen (Nonce-Prüfung, Deckel). */
class OidcClientTest {
    private val key = TestKeys.material()
    private val redirect = "io.github.marcobockelbrink.kubepulse:/oauth/callback"

    private fun client(idp: FakeIdp, clock: TestClock = TestClock()) = OidcClient(idp.http, clock)

    private fun tokens(access: String = "at", refresh: String? = "rt", type: String = "DPoP") =
        FakeIdp.keycloak { r -> if (r.path == TOKEN_PATH) json(tokenJson(access, refresh, type = type)) else MockResponse() }

    // Discovery

    @Test
    fun httpIssuerIsRejectedWithoutRequest() = FakeIdp.keycloak().use { idp ->
        val c = client(idp)
        expectThrows<OidcException.InsecureUrl> { c.discover(idp.issuer().replace("https://", "http://")) }
        assertTrue(idp.requests.isEmpty())
    }

    @Test
    fun discoveryUrlIsBelowIssuer() = FakeIdp.keycloak().use { idp ->
        runBlocking { client(idp).discover(idp.issuer()) }
        assertEquals(listOf(DISCOVERY_PATH), idp.requests.map { it.path })
        assertEquals("GET", idp.requests[0].method)
    }

    @Test
    fun discoveryReturnsEndpoints() = FakeIdp.keycloak().use { idp ->
        val d = runBlocking { client(idp).discover(idp.issuer()) }
        assertEquals(idp.issuer(), d.issuer)
        assertEquals(idp.url(TOKEN_PATH), d.tokenEndpoint.toString())
        assertEquals(idp.url(REVOKE_PATH), d.revocationEndpoint.toString())
        assertNull(idp.requests[0].header("DPoP"))
    }

    @Test
    fun httpEndpointsInDiscoveryAreRejected() {
        val docs = listOf<(String) -> String>(
            { discoveryJson(it, authorization = "http://idp.example.test/auth") },
            { discoveryJson(it, token = "http://idp.example.test/token") },
            { discoveryJson(it, revocation = "http://idp.example.test/revoke") },
        )
        for (doc in docs) FakeIdp.keycloak(discovery = doc).use { idp ->
            expectThrows<OidcException.InsecureUrl> { client(idp).discover(idp.issuer()) }
        }
    }

    @Test
    fun issuerMismatchIsRejected() {
        val others = listOf<(String) -> String>(
            { "https://evil.example.test/realms/kube-pulse" },
            { "$it/" },
            { it.uppercase() },
        )
        for (other in others) FakeIdp.keycloak(discovery = { discoveryJson(other(it)) }).use { idp ->
            expectThrows<OidcException.IssuerMismatch> { client(idp).discover(idp.issuer()) }
        }
    }

    @Test
    fun discoveryWithoutS256IsRejected() =
        FakeIdp.keycloak(discovery = { discoveryJson(it, methods = """["plain"]""") }).use { idp ->
            expectThrows<OidcException.InvalidDiscovery> { client(idp).discover(idp.issuer()) }
            Unit
        }

    @Test
    fun unreadableDiscoveryIsRejected() {
        for (doc in listOf("kaputt", "{}", """{"issuer":1}""")) FakeIdp.keycloak(discovery = { doc }).use { idp ->
            expectThrows<OidcException.InvalidDiscovery> { client(idp).discover(idp.issuer()) }
        }
    }

    // Autorisierungs-URL

    @Test
    fun authorizationUrlUsesPkceS256() = FakeIdp.keycloak().use { idp ->
        val c = client(idp)
        val d = runBlocking { c.discover(idp.issuer()) }
        val pkce = Pkce.new()
        val url = c.authorizationUrl(d, CLIENT_ID, pkce, key, fresh = false)
        assertTrue(url.startsWith(idp.issuer() + "/protocol/openid-connect/auth?"))
        val q = queryOf(url)
        assertEquals("code", q["response_type"])
        assertEquals(CLIENT_ID, q["client_id"])
        assertEquals(redirect, q["redirect_uri"])
        assertEquals("openid profile offline_access", q["scope"])
        assertEquals("S256", q["code_challenge_method"])
        val challenge = Base64.getUrlEncoder().withoutPadding()
            .encodeToString(MessageDigest.getInstance("SHA-256").digest(pkce.verifier.toByteArray()))
        assertEquals(challenge, q["code_challenge"])
        assertEquals(pkce.state, q["state"])
        assertNull(q["prompt"])
        assertNull(q["max_age"])
    }

    @Test
    fun freshLoginForcesPromptAndMaxAge() = FakeIdp.keycloak().use { idp ->
        val c = client(idp)
        val d = runBlocking { c.discover(idp.issuer()) }
        // Standard: neue Anmeldung (Geräte-Registrierung braucht `auth_time` ≤ 5 min)
        val q = queryOf(c.authorizationUrl(d, CLIENT_ID, Pkce.new(), key))
        assertEquals("login", q["prompt"])
        assertEquals("0", q["max_age"])
        assertEquals("S256", q["code_challenge_method"])
    }

    @Test
    fun authorizationUrlCarriesDpopJkt() = FakeIdp.keycloak().use { idp ->
        val c = client(idp)
        val d = runBlocking { c.discover(idp.issuer()) }
        val q = queryOf(c.authorizationUrl(d, CLIENT_ID, Pkce.new(), key))
        assertEquals(Jwk.thumbprint(key.publicKey), q["dpop_jkt"])
        assertEquals(43, q["dpop_jkt"]!!.length)
    }

    // Rückkehr (Callback)

    @Test
    fun callbackWithMatchingStateYieldsCode() = FakeIdp.keycloak().use { idp ->
        assertEquals("abc", client(idp).parseCallback("$redirect?state=s1&code=abc", "s1"))
        assertEquals("a b+c", client(idp).parseCallback("$redirect?state=s1&code=a%20b%2Bc", "s1"))
    }

    @Test
    fun callbackStateMismatchIsRejected() = FakeIdp.keycloak().use { idp ->
        for (s in listOf("?state=other&code=abc", "?code=abc", "?state=&code=abc", "?state=s1&state=other&code=abc")) {
            assertThrows(s, OidcException.StateMismatch::class.java) { client(idp).parseCallback(redirect + s, "s1") }
        }
        assertThrows(OidcException.StateMismatch::class.java) { client(idp).parseCallback("$redirect?state=&code=abc", "") }
        Unit
    }

    @Test
    fun callbackForOtherRedirectIsRejected() = FakeIdp.keycloak().use { idp ->
        for (u in listOf(
            "kubepulse://add?state=s1&code=abc",
            "io.github.marcobockelbrink.kubepulse:/other?state=s1&code=abc",
            "io.github.marcobockelbrink.kubepulse://evil/oauth/callback?state=s1&code=abc",
            "https://idp.example.test/oauth/callback?state=s1&code=abc",
            "nicht einmal eine URL",
        )) {
            assertThrows(u, OidcException.InvalidCallback::class.java) { client(idp).parseCallback(u, "s1") }
        }
    }

    @Test
    fun callbackErrorAndMissingCode() = FakeIdp.keycloak().use { idp ->
        val c = client(idp)
        val base = "$redirect?state=s1"
        val e = assertThrows(OidcException.AuthorizationFailed::class.java) { c.parseCallback("$base&error=access_denied", "s1") }
        assertEquals("access_denied", e.code)
        assertThrows(OidcException.InvalidCallback::class.java) { c.parseCallback(base, "s1") }
        assertThrows(OidcException.InvalidCallback::class.java) { c.parseCallback("$base&code=a&code=b", "s1") }
        // Fehlercodes des Dienstes werden nicht ungeprüft weitergereicht
        val odd = assertThrows(OidcException.AuthorizationFailed::class.java) { c.parseCallback("$base&error=%3Cscript%3E", "s1") }
        assertEquals("unknown", odd.code)
    }

    // Token-Endpunkt

    @Test
    fun exchangeSendsVerifierAndParsesTokens() = tokens().use { idp ->
        val clock = TestClock()
        val c = client(idp, clock)
        val t = runBlocking { c.exchange(c.discover(idp.issuer()), CLIENT_ID, "the-code", "the-verifier", key) }
        assertEquals("at", t.accessToken)
        assertEquals("rt", t.refreshToken)
        assertEquals("idt", t.idToken)
        assertEquals(clock.now.plusSeconds(300), t.expiresAt)
        assertEquals(CLIENT_ID, t.clientId)
        assertTrue(t.isBound)

        val posts = idp.requests(TOKEN_PATH)
        assertEquals(1, posts.size)
        assertEquals("POST", posts[0].method)
        assertEquals("application/x-www-form-urlencoded", posts[0].header("Content-Type")?.substringBefore(';'))
        val f = posts[0].form
        assertEquals("authorization_code", f["grant_type"])
        assertEquals("the-code", f["code"])
        assertEquals("the-verifier", f["code_verifier"])
        assertEquals(redirect, f["redirect_uri"])
        assertEquals(CLIENT_ID, f["client_id"])
    }

    @Test
    fun formValuesAreEncoded() = tokens().use { idp ->
        val c = client(idp)
        runBlocking { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "a+b/c=d&e f~ä", key) }
        val post = idp.requests(TOKEN_PATH).single()
        assertEquals("a+b/c=d&e f~ä", post.form["refresh_token"])
        assertTrue(post.body, post.body.contains("refresh_token=a%2Bb%2Fc%3Dd%26e%20f~%C3%A4"))
    }

    @Test
    fun refreshInvalidGrant() =
        FakeIdp.keycloak { json("""{"error":"invalid_grant","error_description":"Token is not active"}""", 400) }.use { idp ->
            val c = client(idp)
            val e = expectThrows<OidcException.InvalidGrant> { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "old", key) }
            assertTrue(e.endsSession)
            val f = idp.requests(TOKEN_PATH).single().form
            assertEquals("refresh_token", f["grant_type"])
            assertEquals("old", f["refresh_token"])
            assertEquals(CLIENT_ID, f["client_id"])
        }

    @Test
    fun refreshKeepsOldRefreshTokenWhenNoneReturned() = tokens(refresh = null).use { idp ->
        val c = client(idp)
        val t = runBlocking { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "old", key) }
        assertEquals("old", t.refreshToken)
    }

    @Test
    fun tokenResponseWithoutAccessTokenIsRejected() {
        for (body in listOf(
            """{"token_type":"DPoP","expires_in":300}""",
            """{"access_token":"","token_type":"DPoP","expires_in":300}""",
            """{"access_token":"at","token_type":"DPoP"}""",
            """{"access_token":"at","token_type":"DPoP","expires_in":0}""",
            """{"access_token":"at","token_type":"DPoP","expires_in":-5}""",
            """{"access_token":"at","token_type":"DPoP","expires_in":"300"}""",
            "kaputt",
        )) FakeIdp.keycloak { json(body) }.use { idp ->
            val c = client(idp)
            expectThrows<OidcException.InvalidResponse> { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "r", key) }
        }
    }

    @Test
    fun expiresInIsCappedAtOneDay() = FakeIdp.keycloak { json(tokenJson("at", "rt", expiresIn = 10_000_000)) }.use { idp ->
        val clock = TestClock()
        val c = client(idp, clock)
        val t = runBlocking { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "r", key) }
        assertEquals(clock.now.plusSeconds(86_400), t.expiresAt)
    }

    @Test
    fun networkErrorIsRetryable() =
        FakeIdp.keycloak { MockResponse().setSocketPolicy(SocketPolicy.DISCONNECT_AFTER_REQUEST) }.use { idp ->
            val c = client(idp)
            val e = expectThrows<OidcException.Network> { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "r", key) }
            assertTrue(e.isRetryable)
            assertFalse(e.endsSession)
        }

    @Test
    fun serverErrorsAreRetryableOthersNot() {
        for ((status, retryable) in listOf(500 to true, 503 to true, 429 to true, 404 to false)) {
            FakeIdp.keycloak { MockResponse().setResponseCode(status) }.use { idp ->
                val c = client(idp)
                val e = expectThrows<OidcException.HttpStatus> { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "r", key) }
                assertEquals(status, e.status)
                assertEquals("$status", retryable, e.isRetryable)
            }
        }
    }

    @Test
    fun revokeSendsRefreshToken() = FakeIdp.keycloak().use { idp ->
        val c = client(idp)
        runBlocking { c.revoke(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }
        val post = idp.requests(REVOKE_PATH).single()
        assertEquals("rt", post.form["token"])
        assertEquals("refresh_token", post.form["token_type_hint"])
        assertEquals(CLIENT_ID, post.form["client_id"])
    }

    @Test
    fun revokeWithoutEndpoint() = FakeIdp.keycloak(discovery = { discoveryJson(it, revocation = NO_REVOCATION) }).use { idp ->
        val c = client(idp)
        expectThrows<OidcException.RevocationUnsupported> { c.revoke(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }
        assertTrue(idp.requests(REVOKE_PATH).isEmpty())
    }

    // Weiterleitungen und Sitzung

    @Test
    fun tokenRequestRedirectIsRefused() {
        lateinit var steal: String
        FakeIdp.keycloak { r ->
            if (r.path == TOKEN_PATH) MockResponse().setResponseCode(307).setHeader("Location", steal) else json(tokenJson("at", "rt"))
        }.use { idp ->
            steal = idp.url("/steal")
            val c = client(idp)
            val d = runBlocking { c.discover(idp.issuer()) }
            expectThrows<OidcException.RedirectNotAllowed> { c.refresh(d, CLIENT_ID, "secret-rt", key) }
            expectThrows<OidcException.RedirectNotAllowed> { c.exchange(d, CLIENT_ID, "c", "v", key) }
            assertTrue(idp.requests("/steal").isEmpty())
        }
    }

    @Test
    fun revokeRedirectIsRefused() {
        lateinit var steal: String
        FakeIdp.keycloak { r ->
            if (r.path == REVOKE_PATH) MockResponse().setResponseCode(308).setHeader("Location", steal) else MockResponse()
        }.use { idp ->
            steal = idp.url("/steal")
            val c = client(idp)
            expectThrows<OidcException.RedirectNotAllowed> { c.revoke(c.discover(idp.issuer()), CLIENT_ID, "secret-rt", key) }
            assertTrue(idp.requests("/steal").isEmpty())
        }
    }

    @Test
    fun discoveryRedirectIsRefused() {
        lateinit var elsewhere: String
        FakeIdp { r ->
            if (r.path == DISCOVERY_PATH) MockResponse().setResponseCode(302).setHeader("Location", elsewhere) else MockResponse()
        }.use { idp ->
            elsewhere = idp.url("/elsewhere")
            expectThrows<OidcException.RedirectNotAllowed> { client(idp).discover(idp.issuer()) }
            assertTrue(idp.requests("/elsewhere").isEmpty())
        }
    }

    @Test
    fun cookiesAreNeverStoredOrSent() {
        // Ersatz für `makeSessionKeepsNothing`: auch ein übergebener Client mit Cookie-Speicher sendet nichts.
        val jar = object : CookieJar {
            val stored = mutableListOf<Cookie>()
            override fun saveFromResponse(url: HttpUrl, cookies: List<Cookie>) {
                stored += cookies
            }
            override fun loadForRequest(url: HttpUrl): List<Cookie> = stored
        }
        lateinit var issuer: String
        FakeIdp { r ->
            when (r.path) {
                DISCOVERY_PATH -> json(discoveryJson(issuer)).addHeader("Set-Cookie", "sid=abc; Path=/; Secure")
                else -> json(tokenJson("at", "rt"))
            }
        }.use { idp ->
            issuer = idp.issuer()
            val c = OidcClient(idp.http.newBuilder().cookieJar(jar).build(), TestClock())
            runBlocking { c.refresh(c.discover(issuer), CLIENT_ID, "rt", key) }
            assertTrue(jar.stored.isEmpty())
            assertTrue(idp.requests.all { it.header("Cookie") == null })
        }
    }

    @Test
    fun hardenedClientIgnoresCallerSettings() {
        val caller = OkHttpClient.Builder()
            .addInterceptor { it.proceed(it.request()) }
            .connectTimeout(0, TimeUnit.SECONDS)
            .readTimeout(0, TimeUnit.SECONDS)
            .writeTimeout(0, TimeUnit.SECONDS)
            .build()
        val c = OidcClient(caller, TestClock())
        // feste Zeitgrenzen, damit die nicht abbrechbare Erneuerung die Sperre nie endlos hält
        assertEquals(10_000, c.http.connectTimeoutMillis)
        assertEquals(15_000, c.http.readTimeoutMillis)
        assertEquals(15_000, c.http.writeTimeoutMillis)
        assertEquals(30_000, c.http.callTimeoutMillis)
        assertFalse(c.http.followRedirects)
        assertFalse(c.http.followSslRedirects)
        assertFalse(c.http.retryOnConnectionFailure)
        assertEquals(CookieJar.NO_COOKIES, c.http.cookieJar)
        assertNull(c.http.cache)
        assertTrue(c.http.interceptors.isEmpty())
        assertTrue(c.http.networkInterceptors.isEmpty())
    }

    @Test
    fun callerInterceptorsAreNotInvoked() = tokens().use { idp ->
        // Ein Interceptor des Aufrufers sähe Code, Verifier und Refresh-Token.
        val seen = AtomicInteger()
        val http = idp.http.newBuilder()
            .addInterceptor { seen.incrementAndGet(); it.proceed(it.request()) }
            .addNetworkInterceptor { seen.incrementAndGet(); it.proceed(it.request()) }
            .build()
        val c = OidcClient(http, TestClock())
        runBlocking { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }
        assertEquals(0, seen.get())
    }

    @Test
    fun bodyIsNotReadOnTheCallersThread() = FakeIdp.keycloak { r ->
        // Kopfzeilen sofort, Körper langsam (~700 ms): blockiert das Lesen den Aufrufer-Thread?
        if (r.path == TOKEN_PATH) json(tokenJson("at", "rt")).throttleBody(16, 100, TimeUnit.MILLISECONDS) else MockResponse()
    }.use { idp ->
        val single = Executors.newSingleThreadExecutor().asCoroutineDispatcher()
        try {
            runBlocking(single) {
                val c = client(idp)
                val d = c.discover(idp.issuer())
                val call = async { c.refresh(d, CLIENT_ID, "rt", key) }
                delay(150)
                assertTrue("der einzige Aufrufer-Thread war blockiert", call.isActive)
                assertEquals("at", call.await().accessToken)
            }
        } finally {
            single.close()
        }
    }

    @Test
    fun tokensDoNotPrintSecrets() {
        val t = Tokens("SECRET-A", "SECRET-R", "SECRET-I", Instant.now(), isBound = true, clientId = CLIENT_ID)
        assertFalse(t.toString(), t.toString().contains("SECRET"))
    }

    @Test
    fun errorsDoNotCarryTokens() = FakeIdp.keycloak { json("""{"error":"invalid_request","error_description":"SECRET-R"}""", 400) }.use { idp ->
        val c = client(idp)
        val e = expectThrows<OidcException.TokenEndpoint> { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "SECRET-R", key) }
        assertEquals("invalid_request", e.code)
        assertFalse(e.toString().contains("SECRET"))
    }

    // DPoP (RFC 9449)

    @Test
    fun tokenRefreshAndRevokeCarryProofsDiscoveryDoesNot() =
        FakeIdp.keycloak { r -> if (r.path == TOKEN_PATH) json(tokenJson("at", "rt")) else MockResponse() }.use { idp ->
            val c = client(idp)
            runBlocking {
                val d = c.discover(idp.issuer())
                assertTrue(c.exchange(d, CLIENT_ID, "c", "v", key).isBound)
                c.refresh(d, CLIENT_ID, "rt", key)
                c.revoke(d, CLIENT_ID, "rt", key)
            }
            for (r in idp.requests(DISCOVERY_PATH)) assertNull("kein Nachweis für Discovery", r.header("DPoP"))
            val posts = idp.requests(TOKEN_PATH) + idp.requests(REVOKE_PATH)
            assertEquals(3, posts.size)
            for (r in posts) {
                val p = DecodedProof(r.header("DPoP")!!)
                assertEquals("POST", p.claims["htm"]!!.jsonPrimitive.content)
                assertEquals(idp.url(r.path), p.claims["htu"]!!.jsonPrimitive.content)
                assertNull(p.claims["nonce"])
                val ok = Signature.getInstance("SHA256withECDSA").run {
                    initVerify(key.publicKey)
                    update(p.signingInput)
                    verify(rawToDer(p.signature))
                }
                assertTrue(ok)
            }
        }

    @Test
    fun nonceIsRetriedExactlyOnce() = FakeIdp.keycloak { r ->
        if (r.path != TOKEN_PATH) return@keycloak MockResponse()
        val nonce = DecodedProof(r.header("DPoP")!!).claims["nonce"]?.jsonPrimitive?.content
        if (nonce == "srv-nonce-1") json(tokenJson("at", "rt"))
        else json("""{"error":"use_dpop_nonce"}""", 400).setHeader("DPoP-Nonce", "srv-nonce-1")
    }.use { idp ->
        val c = client(idp)
        assertEquals("at", runBlocking { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }.accessToken)
        val posts = idp.requests(TOKEN_PATH)
        assertEquals(2, posts.size)
        assertEquals("Körper beim Wiederholen gleich", listOf("rt", "rt"), posts.map { it.form["refresh_token"] })
    }

    @Test
    fun nonceRetryHappensAtMostOnce() {
        val counter = AtomicInteger()
        FakeIdp.keycloak { r ->
            if (r.path != TOKEN_PATH) return@keycloak MockResponse()
            json("""{"error":"use_dpop_nonce"}""", 401).setHeader("DPoP-Nonce", "n${counter.incrementAndGet()}")
        }.use { idp ->
            val c = client(idp)
            val e = expectThrows<OidcException.TokenEndpoint> { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }
            assertEquals("use_dpop_nonce", e.code)
            assertEquals(2, idp.requests(TOKEN_PATH).size)
        }
    }

    @Test
    fun noRetryWithoutNonceHeader() = FakeIdp.keycloak { r ->
        if (r.path == TOKEN_PATH) json("""{"error":"invalid_grant"}""", 400) else MockResponse()
    }.use { idp ->
        val c = client(idp)
        expectThrows<OidcException.InvalidGrant> { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }
        assertEquals(1, idp.requests(TOKEN_PATH).size)
    }

    @Test
    fun otherErrorWithNonceHeaderIsNotRetried() {
        // Nur `use_dpop_nonce` löst die Wiederholung aus, nicht jeder 400/401 mit Nonce-Header.
        for ((status, body) in listOf(
            400 to """{"error":"invalid_grant"}""",
            401 to """{"error":"invalid_client"}""",
            400 to "{}",
            400 to "kaputt",
        )) FakeIdp.keycloak { r ->
            if (r.path == TOKEN_PATH) json(body, status).setHeader("DPoP-Nonce", "n1") else MockResponse()
        }.use { idp ->
            val c = client(idp)
            expectThrows<OidcException> { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }
            assertEquals("$status $body", 1, idp.requests(TOKEN_PATH).size)
        }
    }

    @Test
    fun invalidNonceIsNotSent() {
        // RFC 9449 §8.1: 1–512 sichtbare ASCII-Zeichen ohne `"` und `\`; sonst Fehler, keine Wiederholung.
        for (bad in listOf("", "a\"b", "a\\b", "mit leer", "n".repeat(513), "nä")) FakeIdp.keycloak { r ->
            if (r.path == TOKEN_PATH) json("""{"error":"use_dpop_nonce"}""", 400).addHeaderLenient("DPoP-Nonce", bad) else MockResponse()
        }.use { idp ->
            val c = client(idp)
            val e = expectThrows<OidcException.TokenEndpoint> { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }
            assertEquals("use_dpop_nonce", e.code)
            assertEquals(bad, 1, idp.requests(TOKEN_PATH).size)
        }
        // Grenze: genau 512 Zeichen sind erlaubt
        val max = "n".repeat(512)
        FakeIdp.keycloak { r ->
            when {
                r.path != TOKEN_PATH -> MockResponse()
                DecodedProof(r.header("DPoP")!!).claims["nonce"]?.jsonPrimitive?.content == max -> json(tokenJson("at", "rt"))
                else -> json("""{"error":"use_dpop_nonce"}""", 400).setHeader("DPoP-Nonce", max)
            }
        }.use { idp ->
            val c = client(idp)
            assertEquals("at", runBlocking { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }.accessToken)
        }
    }

    @Test
    fun revokeRetriesWithNonce() = FakeIdp.keycloak { r ->
        if (r.path != REVOKE_PATH) return@keycloak MockResponse()
        val nonce = DecodedProof(r.header("DPoP")!!).claims["nonce"]?.jsonPrimitive?.content
        if (nonce == "rn") MockResponse() else json("""{"error":"use_dpop_nonce"}""", 400).setHeader("DPoP-Nonce", "rn")
    }.use { idp ->
        val c = client(idp)
        runBlocking { c.revoke(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }
        assertEquals(2, idp.requests(REVOKE_PATH).size)
    }

    @Test
    fun unboundTokenIsRejectedUnlessAllowed() {
        for (type in listOf("Bearer", "bearer")) tokens(type = type).use { idp ->
            val c = client(idp)
            val d = runBlocking { c.discover(idp.issuer()) }
            expectThrows<OidcException.NotSenderConstrained> { c.exchange(d, CLIENT_ID, "c", "v", key) }
            expectThrows<OidcException.NotSenderConstrained> { c.refresh(d, CLIENT_ID, "rt", key) }
            val t = runBlocking { c.exchange(d, CLIENT_ID, "c", "v", key, allowUnbound = true) }
            assertFalse(t.isBound)
            assertEquals("at", t.accessToken)
        }
        // fehlender `token_type` = ungebunden
        FakeIdp.keycloak { json("""{"access_token":"at","expires_in":300}""") }.use { idp ->
            val c = client(idp)
            expectThrows<OidcException.NotSenderConstrained> { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }
        }
    }

    @Test
    fun dpopTokenTypeIsCaseInsensitive() = tokens(type = "dpop").use { idp ->
        val c = client(idp)
        assertTrue(runBlocking { c.refresh(c.discover(idp.issuer()), CLIENT_ID, "rt", key) }.isBound)
    }

    @Test
    fun unknownTokenTypeIsInvalid() = tokens(type = "mac").use { idp ->
        val c = client(idp)
        expectThrows<OidcException.InvalidResponse> {
            c.refresh(c.discover(idp.issuer()), CLIENT_ID, "rt", key, allowUnbound = true)
        }
        Unit
    }

    /** ES256 roh (r‖s) → DER zum Prüfen mit der JDK. */
    private fun rawToDer(raw: ByteArray): ByteArray {
        fun int(b: ByteArray): ByteArray {
            var v = b.dropWhile { it == 0.toByte() }.toByteArray()
            if (v.isEmpty()) v = byteArrayOf(0)
            if (v[0] < 0) v = byteArrayOf(0) + v
            return byteArrayOf(0x02, v.size.toByte()) + v
        }
        val body = int(raw.copyOfRange(0, 32)) + int(raw.copyOfRange(32, 64))
        return byteArrayOf(0x30, body.size.toByte()) + body
    }
}
