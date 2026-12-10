package io.github.marcobockelbrink.kubepulse.core.oidc

import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.crypto.Jwk
import io.github.marcobockelbrink.kubepulse.core.crypto.TestKeys
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.MockResponse
import okhttp3.mockwebserver.SocketPolicy
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Duration
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.TimeUnit

/** Speicher-Ersatz für die verschlüsselte Ablage (Task 9). */
class MemoryTokenStore : TokenStore {
    val items = ConcurrentHashMap<String, Tokens>()
    val consents: MutableSet<String> = ConcurrentHashMap.newKeySet()
    override suspend fun load(issuer: String): Tokens? = items[issuer]
    override suspend fun save(issuer: String, tokens: Tokens) {
        items[issuer] = tokens
    }
    override suspend fun delete(issuer: String) {
        items.remove(issuer)
    }
    override suspend fun loadUnboundConsent(issuer: String): Boolean = issuer in consents
    override suspend fun saveUnboundConsent(issuer: String) {
        consents += issuer
    }
    override suspend fun deleteUnboundConsent(issuer: String) {
        consents -= issuer
    }
}

/**
 * Keycloak-Attrappe mit Refresh-Rotation wie `RotatingIdP` in `TokenManagerTests.swift`: jedes gültige
 * Refresh-Token gilt genau einmal und wird durch ein neues ersetzt.
 */
class RotatingIdp(delayMs: Long = 0, revocation: String? = null, revokeDelayMs: Long = 0) : AutoCloseable {
    @Volatile var tokenType = "DPoP"
    private val valid = mutableSetOf("r1")
    private var issued = 1

    val idp: FakeIdp = FakeIdp { MockResponse() }

    init {
        idp.handler = { r ->
            when (r.path) {
                DISCOVERY_PATH -> json(discoveryJson(idp.issuer(), revocation = revocation))
                TOKEN_PATH -> synchronized(this) {
                    if (!valid.remove(r.form["refresh_token"] ?: "")) {
                        json("""{"error":"invalid_grant"}""", 400)
                    } else {
                        issued += 1
                        valid += "r$issued"
                        json(tokenJson("a$issued", "r$issued", type = tokenType))
                    }
                }.setHeadersDelay(delayMs, TimeUnit.MILLISECONDS)
                REVOKE_PATH -> MockResponse().setHeadersDelay(revokeDelayMs, TimeUnit.MILLISECONDS)
                else -> MockResponse().setResponseCode(404)
            }
        }
    }

    val issuer: String get() = idp.issuer()

    override fun close() = idp.close()
}

/** Portiert aus `TokenManagerTests.swift` (gleiche Erwartungen). */
class TokenManagerTest {
    private val clock = TestClock()
    private val store = MemoryTokenStore()
    private val key: DeviceKeyMaterial = TestKeys.material()
    private val closeables = mutableListOf<AutoCloseable>()

    @After
    fun tearDown() = closeables.forEach { it.close() }

    private fun rotating(delayMs: Long = 0, revocation: String? = null, revokeDelayMs: Long = 0) =
        RotatingIdp(delayMs, revocation, revokeDelayMs).also { closeables += it }

    private fun manager(idp: FakeIdp) = TokenManager(store, OidcClient(idp.http, clock), clock)

    private fun bound(access: String, refresh: String?, expiresIn: Long, id: String? = null) =
        Tokens(access, refresh, id, clock.now.plusSeconds(expiresIn), isBound = true, clientId = CLIENT_ID)

    private fun unbound(access: String, refresh: String, expiresIn: Long) =
        Tokens(access, refresh, null, clock.now.plusSeconds(expiresIn), isBound = false, clientId = CLIENT_ID)

    @Test
    fun storeReturnsReplacedSession() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        assertNull(m.store(r.issuer, bound("a1", "r1", 120)))
        val replaced = m.store(r.issuer, bound("b1", "s1", 120))
        assertEquals("r1", replaced?.refreshToken)
        assertEquals("s1", store.items[r.issuer]?.refreshToken)
        assertTrue("kein Widerruf im TokenManager", r.idp.requests.isEmpty())
    }

    @Test
    fun validTokenIsReturnedWithoutNetwork() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", 120))
        assertEquals("a1", m.accessToken(r.issuer, key))
        assertTrue(r.idp.requests.isEmpty())
    }

    @Test
    fun tokenExpiringWithin60sIsRefreshedAndRotated() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", 60))
        assertEquals("a2", m.accessToken(r.issuer, key))
        val t = store.items.getValue(r.issuer)
        assertEquals("r2", t.refreshToken)
        assertEquals(clock.now.plusSeconds(300), t.expiresAt)

        // 61 s Rest: noch gültig, keine Erneuerung
        clock.advance(239)
        assertEquals("a2", m.accessToken(r.issuer, key))
        // nächste Erneuerung nutzt das rotierte Token
        clock.advance(1)
        assertEquals("a3", m.accessToken(r.issuer, key))
        assertEquals(listOf("r1", "r2"), r.idp.requests(TOKEN_PATH).map { it.form["refresh_token"] })
    }

    @Test
    fun parallelCallsTriggerExactlyOneRefresh() = runBlocking {
        val r = rotating(delayMs = 300)
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", -1))
        val results = listOf(
            async(Dispatchers.Default) { m.accessToken(r.issuer, key) },
            async(Dispatchers.Default) { m.accessToken(r.issuer, key) },
        ).awaitAll()
        assertEquals(listOf("a2", "a2"), results)
        assertEquals(1, r.idp.requests(TOKEN_PATH).size)
        assertEquals("r2", store.items[r.issuer]?.refreshToken)
    }

    @Test
    fun manyParallelCallsTriggerExactlyOneRefresh() = runBlocking {
        val r = rotating(delayMs = 300)
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", -1))
        val results = (0 until 20).map { async(Dispatchers.Default) { m.accessToken(r.issuer, key) } }.awaitAll()
        assertEquals(setOf("a2"), results.toSet())
        assertEquals(1, r.idp.requests(TOKEN_PATH).size)
    }

    @Test
    fun forceRefreshRenewsValidToken() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", 3600))
        assertEquals("a2", m.accessToken(r.issuer, key, force = true))
        assertEquals("danach gilt das neue Token ohne Netz", "a2", m.accessToken(r.issuer, key))
        assertEquals(1, r.idp.requests(TOKEN_PATH).size)
    }

    @Test
    fun parallelForcedRefreshesShareOneRequest() = runBlocking {
        val r = rotating(delayMs = 300)
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", 3600))
        val results = listOf(
            async(Dispatchers.Default) { m.accessToken(r.issuer, key, force = true) },
            async(Dispatchers.Default) { m.accessToken(r.issuer, key, force = true) },
        ).awaitAll()
        assertEquals(listOf("a2", "a2"), results)
        assertEquals(1, r.idp.requests(TOKEN_PATH).size)
    }

    @Test
    fun forcedRefreshesAreRateLimitedPerIssuer() = runBlocking {
        // Höchstens 2 erzwungene Erneuerungen je 60 s; danach gilt das aktuelle Token.
        val r = rotating()
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", 3600))
        assertEquals("a2", m.accessToken(r.issuer, key, force = true))
        clock.advance(10)
        assertEquals("a3", m.accessToken(r.issuer, key, force = true))
        clock.advance(10)
        assertEquals("drittes Mal ohne Erneuerung", "a3", m.accessToken(r.issuer, key, force = true))
        assertEquals(2, r.idp.requests(TOKEN_PATH).size)
        clock.advance(41) // erste Erneuerung liegt jetzt 61 s zurück
        assertEquals("a4", m.accessToken(r.issuer, key, force = true))
        assertEquals(3, r.idp.requests(TOKEN_PATH).size)
    }

    @Test
    fun clockSetBackDoesNotReopenForcedRefreshBudget() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", 3600))
        m.accessToken(r.issuer, key, force = true)
        m.accessToken(r.issuer, key, force = true)
        clock.advance(-3000) // Uhr zurückgestellt
        assertEquals("a3", m.accessToken(r.issuer, key, force = true))
        assertEquals(2, r.idp.requests(TOKEN_PATH).size)
    }

    @Test
    fun differentIssuersRefreshIndependently() = runBlocking {
        lateinit var idp: FakeIdp
        idp = FakeIdp { r ->
            val other = r.path.startsWith("/realms/other")
            if (r.path.endsWith("openid-configuration")) {
                json(discoveryJson(idp.issuer(if (other) "other" else "kube-pulse")))
            } else {
                val n = if (other) "o" else "k"
                json(tokenJson("$n-new", "$n-r2")).setHeadersDelay(200, TimeUnit.MILLISECONDS)
            }
        }
        closeables += idp
        val k = idp.issuer()
        val o = idp.issuer("other")
        val m = manager(idp)
        m.store(k, bound("k", "k-r1", -1))
        m.store(o, bound("o", "o-r1", -1))
        val results = listOf(
            async(Dispatchers.Default) { m.accessToken(k, key) },
            async(Dispatchers.Default) { m.accessToken(o, key) },
        ).awaitAll()
        assertEquals(listOf("k-new", "o-new"), results)
        assertEquals(2, idp.requests.count { it.path.endsWith("/token") })
    }

    @Test
    fun invalidGrantDeletesTokensAndRequiresLogin() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        m.store(r.issuer, bound("a0", "used-elsewhere", -1))
        val e = expectThrows<OidcException.LoginRequired> { m.accessToken(r.issuer, key) }
        assertTrue(e.endsSession)
        assertNull(store.items[r.issuer])
    }

    @Test
    fun networkErrorKeepsTokens() = runBlocking {
        lateinit var idp: FakeIdp
        idp = FakeIdp { r ->
            if (r.path == DISCOVERY_PATH) json(discoveryJson(idp.issuer()))
            else MockResponse().setSocketPolicy(SocketPolicy.DISCONNECT_AFTER_REQUEST)
        }
        closeables += idp
        val m = manager(idp)
        m.store(idp.issuer(), bound("a1", "r1", -1))
        val e = expectThrows<OidcException.Network> { m.accessToken(idp.issuer(), key) }
        assertTrue(e.isRetryable)
        assertFalse(e.endsSession)
        assertEquals("r1", store.items[idp.issuer()]?.refreshToken)
    }

    @Test
    fun missingTokensRequireLogin() {
        val r = rotating()
        expectThrows<OidcException.LoginRequired> { manager(r.idp).accessToken(r.issuer, key) }
    }

    @Test
    fun expiredWithoutRefreshTokenRequiresLogin() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", null, 0))
        expectThrows<OidcException.LoginRequired> { m.accessToken(r.issuer, key) }
        assertTrue(r.idp.requests.isEmpty())
    }

    @Test
    fun logoutRevokesAndDeletes() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", 300))
        assertEquals(LogoutResult.REVOKED, m.logout(r.issuer, key))
        assertEquals(listOf("r1"), r.idp.requests(REVOKE_PATH).map { it.form["token"] })
        assertNull(store.items[r.issuer])
    }

    @Test
    fun logoutWithoutStoredSession() = runBlocking {
        val r = rotating()
        assertEquals(LogoutResult.NOTHING_STORED, manager(r.idp).logout(r.issuer, key))
        assertTrue(r.idp.requests.isEmpty())
    }

    @Test
    fun logoutWithoutRevocationEndpointDeletesLocally() = runBlocking {
        val r = rotating(revocation = NO_REVOCATION)
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", 300))
        assertEquals(LogoutResult.REVOCATION_UNSUPPORTED, m.logout(r.issuer, key))
        assertNull(store.items[r.issuer])
    }

    @Test
    fun logoutWhileOfflineDeletesLocally() = runBlocking {
        val idp = FakeIdp { MockResponse().setSocketPolicy(SocketPolicy.DISCONNECT_AFTER_REQUEST) }.also { closeables += it }
        val m = manager(idp)
        m.store(idp.issuer(), bound("a1", "r1", 300))
        assertEquals(LogoutResult.REVOCATION_FAILED, m.logout(idp.issuer(), key))
        assertNull(store.items[idp.issuer()])
    }

    @Test
    fun logoutDuringRefreshRevokesRotatedTokenAndLeavesNothing() = runBlocking {
        val r = rotating(delayMs = 300)
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", -1))
        val refresh = async(Dispatchers.Default) { runCatching { m.accessToken(r.issuer, key) } }
        // warten, bis die Erneuerung beim Anmeldedienst angekommen ist
        while (r.idp.requests(TOKEN_PATH).isEmpty()) delay(5)
        assertEquals(LogoutResult.REVOKED, m.logout(r.issuer, key))
        refresh.await()
        assertEquals(listOf("r2"), r.idp.requests(REVOKE_PATH).map { it.form["token"] })
        assertNull(store.items[r.issuer])
    }

    @Test
    fun accessTokenDuringLogoutDoesNotRefreshOrResurrect() = runBlocking {
        val r = rotating(revokeDelayMs = 300)
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", -1))
        val logout = async(Dispatchers.Default) { m.logout(r.issuer, key) }
        // warten, bis der Widerruf beim Anmeldedienst angekommen ist
        while (r.idp.requests(REVOKE_PATH).isEmpty()) delay(5)
        expectThrows<OidcException.LoginRequired> { m.accessToken(r.issuer, key) }
        assertEquals(LogoutResult.REVOKED, logout.await())
        assertTrue(r.idp.requests(TOKEN_PATH).isEmpty())
        assertNull(store.items[r.issuer])
        expectThrows<OidcException.LoginRequired> { m.accessToken(r.issuer, key) }
        Unit
    }

    @Test
    fun loginDuringLogoutIsKept() = runBlocking {
        val r = rotating(revokeDelayMs = 300)
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", 300))
        val logout = async(Dispatchers.Default) { m.logout(r.issuer, key) }
        while (r.idp.requests(REVOKE_PATH).isEmpty()) delay(5)
        val fresh = bound("new", "new-r", 300)
        m.store(r.issuer, fresh)
        logout.await()
        assertEquals(fresh, store.items[r.issuer])
        assertEquals("new", m.accessToken(r.issuer, key))
    }

    @Test
    fun clientRejectedRequiresLogin() {
        for (body in listOf("""{"error":"invalid_client"}""", """{"error":"unauthorized_client"}""")) runBlocking {
            lateinit var idp: FakeIdp
            idp = FakeIdp { r -> if (r.path == DISCOVERY_PATH) json(discoveryJson(idp.issuer())) else json(body, 401) }
            closeables += idp
            val m = manager(idp)
            m.store(idp.issuer(), bound("a1", "r1", -1))
            expectThrows<OidcException.LoginRequired> { m.accessToken(idp.issuer(), key) }
            assertNull(body, store.items[idp.issuer()])
        }
    }

    @Test
    fun otherTokenEndpointErrorsKeepTokens() = runBlocking {
        lateinit var idp: FakeIdp
        idp = FakeIdp { r ->
            if (r.path == DISCOVERY_PATH) json(discoveryJson(idp.issuer())) else json("""{"error":"temporarily_unavailable"}""", 400)
        }
        closeables += idp
        val m = manager(idp)
        m.store(idp.issuer(), bound("a1", "r1", -1))
        val e = expectThrows<OidcException.TokenEndpoint> { m.accessToken(idp.issuer(), key) }
        assertFalse(e.endsSession)
        assertEquals("r1", store.items[idp.issuer()]?.refreshToken)
    }

    @Test
    fun untrustworthyIssuerDuringRefreshRequiresLogin() {
        val docs = listOf<(String) -> String>(
            { discoveryJson("https://evil.example.test/realms/kube-pulse") },
            { discoveryJson(it, token = "http://idp.example.test/token") },
        )
        for (doc in docs) runBlocking {
            lateinit var idp: FakeIdp
            idp = FakeIdp { json(doc(idp.issuer())) }
            closeables += idp
            val m = manager(idp)
            m.store(idp.issuer(), bound("a1", "r1", -1))
            expectThrows<OidcException.LoginRequired> { m.accessToken(idp.issuer(), key) }
            assertNull(store.items[idp.issuer()])
            assertTrue(idp.requests(TOKEN_PATH).isEmpty())
        }
    }

    @Test
    fun tokensRoundTripThroughJson() {
        val t = bound("a1", "r1", 300, id = "i1")
        assertEquals(t, Tokens.fromJson(t.toJson()))
        val u = unbound("a1", "r1", 300).copy(refreshToken = null)
        assertEquals(u, Tokens.fromJson(u.toJson()))
        assertFalse(t.toJson().isEmpty())
        assertNull(Tokens.fromJson("kaputt"))
        assertNull(Tokens.fromJson("""{"access_token":"a"}"""))
    }

    // DPoP

    @Test
    fun refreshAndRevokeUseTheIssuersKey() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", -1))
        assertEquals("a2", m.accessToken(r.issuer, key))
        m.logout(r.issuer, key)
        val posts = r.idp.requests(TOKEN_PATH) + r.idp.requests(REVOKE_PATH)
        assertEquals(2, posts.size)
        val x = Jwk.canonical(key.publicKey)
        for (p in posts) {
            val jwk = DecodedProof(p.header("DPoP")!!).header.getValue("jwk").jsonObject
            assertTrue(x.contains(jwk.getValue("x").jsonPrimitive.content))
        }
    }

    @Test
    fun unboundSessionNeedsExplicitOptIn() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        expectThrows<OidcException.NotSenderConstrained> { m.store(r.issuer, unbound("a1", "r1", 600)) }
        assertNull(store.items[r.issuer])
        assertFalse(m.allowsUnbound(r.issuer))

        m.allowUnbound(r.issuer)
        assertTrue(m.allowsUnbound(r.issuer))
        m.store(r.issuer, unbound("a1", "r1", 600))
        assertEquals("a1", m.accessToken(r.issuer, key))
        assertFalse("Zustimmung gilt nur für diesen Issuer", m.allowsUnbound("https://other.example.test/realms/y"))

        // erneute Anmeldung (ungebunden) bleibt mit der Zustimmung möglich
        m.store(r.issuer, unbound("b1", "s1", 600))
        assertTrue(m.allowsUnbound(r.issuer))
        assertEquals("b1", m.accessToken(r.issuer, key))
    }

    @Test
    fun optedInSessionRefreshesUnbound() = runBlocking {
        val r = rotating()
        r.tokenType = "Bearer"
        val m = manager(r.idp)
        m.allowUnbound(r.issuer)
        m.store(r.issuer, unbound("a1", "r1", -1))
        assertEquals("a2", m.accessToken(r.issuer, key))
        assertEquals(false, store.items[r.issuer]?.isBound)
    }

    @Test
    fun unboundSessionWithoutConsentIsNotRefreshedUnbound() = runBlocking {
        // Zustimmung fehlt (z. B. von außen gelöscht): die Erneuerung bleibt nicht still ungebunden.
        val r = rotating()
        r.tokenType = "Bearer"
        val m = manager(r.idp)
        m.allowUnbound(r.issuer)
        m.store(r.issuer, unbound("a1", "r1", -1))
        store.consents.clear()
        expectThrows<OidcException.NotSenderConstrained> { m.accessToken(r.issuer, key) }
        assertEquals("a1", store.items[r.issuer]?.accessToken)
    }

    @Test
    fun boundSessionIsNeverDowngraded() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", -1))
        r.tokenType = "Bearer"
        expectThrows<OidcException.NotSenderConstrained> { m.accessToken(r.issuer, key) }
        assertEquals("ungebundenes Token wird nicht gespeichert", "a1", store.items[r.issuer]?.accessToken)
    }

    @Test
    fun onceBoundOptInEnds() = runBlocking {
        // Zugestimmt (ungebunden), dann liefert der Dienst gebundene Tokens: ab da gilt die Sitzung
        // als gebunden, ein späteres ungebundenes Token wird abgelehnt.
        val r = rotating()
        val m = manager(r.idp)
        m.allowUnbound(r.issuer)
        m.store(r.issuer, unbound("a1", "r1", -1))
        assertEquals("a2", m.accessToken(r.issuer, key))
        assertEquals(true, store.items[r.issuer]?.isBound)
        assertFalse(m.allowsUnbound(r.issuer))

        r.tokenType = "Bearer"
        clock.advance(600)
        expectThrows<OidcException.NotSenderConstrained> { m.accessToken(r.issuer, key) }
        Unit
    }

    @Test
    fun storingBoundTokensEndsOptIn() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        m.allowUnbound(r.issuer)
        m.store(r.issuer, bound("a1", "r1", 600))
        assertFalse(m.allowsUnbound(r.issuer))
    }

    @Test
    fun logoutForgetsOptIn() = runBlocking {
        val r = rotating()
        val m = manager(r.idp)
        m.allowUnbound(r.issuer)
        m.store(r.issuer, unbound("a1", "r1", 600))
        m.logout(r.issuer, key)
        assertFalse(m.allowsUnbound(r.issuer))
        assertTrue(store.items.isEmpty())
        assertTrue(store.consents.isEmpty())
    }

    // Abbruch und gemeinsame Ergebnisse

    @Test
    fun cancelledCallerDoesNotLoseRotatedRefreshToken() = runBlocking {
        val r = rotating(delayMs = 300)
        val m = manager(r.idp)
        m.store(r.issuer, bound("a1", "r1", -1))
        val caller = launch(Dispatchers.Default) { m.accessToken(r.issuer, key) }
        // warten, bis die Erneuerung beim Anmeldedienst angekommen ist (r1 ist dort schon verbraucht)
        while (r.idp.requests(TOKEN_PATH).isEmpty()) delay(5)
        caller.cancelAndJoin()
        assertEquals("a2", m.accessToken(r.issuer, key))
        assertEquals("r2", store.items[r.issuer]?.refreshToken)
        assertEquals(1, r.idp.requests(TOKEN_PATH).size)
    }

    @Test
    fun waitersShareRefreshFailure() = runBlocking {
        lateinit var idp: FakeIdp
        idp = FakeIdp { req ->
            if (req.path == DISCOVERY_PATH) json(discoveryJson(idp.issuer()))
            else MockResponse().setResponseCode(503).setHeadersDelay(300, TimeUnit.MILLISECONDS)
        }
        closeables += idp
        val m = manager(idp)
        m.store(idp.issuer(), bound("a1", "r1", -1))
        val results = (0 until 5).map {
            async(Dispatchers.Default) { runCatching { m.accessToken(idp.issuer(), key) } }
        }.awaitAll()
        assertTrue(results.all { (it.exceptionOrNull() as? OidcException.HttpStatus)?.status == 503 })
        assertEquals(1, idp.requests(TOKEN_PATH).size)
        assertEquals("r1", store.items[idp.issuer()]?.refreshToken)
    }

    // Zeitgrenzen

    @Test(timeout = 10_000)
    fun refreshIsBoundedEvenWithCallerReadTimeoutZero() = runBlocking {
        val stall = java.util.concurrent.atomic.AtomicBoolean(true)
        lateinit var idp: FakeIdp
        idp = FakeIdp { req ->
            when {
                req.path == DISCOVERY_PATH -> json(discoveryJson(idp.issuer()))
                stall.get() -> MockResponse().setSocketPolicy(SocketPolicy.NO_RESPONSE)
                else -> json(tokenJson("a2", "r2"))
            }
        }
        closeables += idp
        val caller = idp.http.newBuilder().readTimeout(0, TimeUnit.SECONDS).callTimeout(0, TimeUnit.SECONDS).build()
        val fast = OidcClient.Timeouts(
            connect = Duration.ofMillis(500),
            read = Duration.ofMillis(300),
            write = Duration.ofMillis(300),
            call = Duration.ofMillis(1000),
        )
        val m = TokenManager(store, OidcClient(caller, clock, OidcClient.REDIRECT_URI, fast), clock)
        m.store(idp.issuer(), bound("a1", "r1", -1))
        val started = System.nanoTime()
        expectThrows<OidcException.Network> { m.accessToken(idp.issuer(), key) }
        assertTrue("nach höchstens ~1 s abgebrochen", System.nanoTime() - started < 2_000_000_000L)
        assertEquals("r1", store.items[idp.issuer()]?.refreshToken)
        // die Sperre ist wieder frei
        stall.set(false)
        assertEquals("a2", m.accessToken(idp.issuer(), key))
    }

    @Test
    fun cancellationInsideRefreshIsNotSharedAsCancellation() = runBlocking {
        // z. B. TimeoutCancellationException aus der Ablage: kein CancellationException an Aufrufer
        // und Wartende, die selbst nicht abgebrochen wurden.
        val r = rotating(delayMs = 300)
        store.items[r.issuer] = bound("a1", "r1", -1)
        val failing = object : TokenStore by store {
            override suspend fun save(issuer: String, tokens: Tokens) = throw CancellationException("store timed out")
        }
        val m = TokenManager(failing, OidcClient(r.idp.http, clock), clock)
        val results = (0 until 3).map {
            async(Dispatchers.Default) { runCatching { m.accessToken(r.issuer, key) } }
        }.awaitAll()
        for (res in results) {
            val e = res.exceptionOrNull()
            assertTrue("$e", e is OidcException.Network)
        }
        assertEquals(1, r.idp.requests(TOKEN_PATH).size)
    }
}
