package io.github.marcobockelbrink.kubepulse.login

import io.github.marcobockelbrink.kubepulse.agent.EnrolledChain
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.crypto.Pkce
import io.github.marcobockelbrink.kubepulse.core.oidc.Discovery
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcClient
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcException
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import io.github.marcobockelbrink.kubepulse.model.AddProgress
import io.github.marcobockelbrink.kubepulse.model.DeviceChains
import io.github.marcobockelbrink.kubepulse.model.LoginCancelled
import io.github.marcobockelbrink.kubepulse.model.Problem
import io.github.marcobockelbrink.kubepulse.model.TestEnv
import io.github.marcobockelbrink.kubepulse.model.ThreadMarks
import io.github.marcobockelbrink.kubepulse.model.testConfig
import io.github.marcobockelbrink.kubepulse.model.validLink
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withContext
import okhttp3.HttpUrl.Companion.toHttpUrl
import okhttp3.OkHttpClient
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.time.Duration

/** Anmeldung mit Custom Tabs: Tausch und DPoP nie auf Main, Abbruch, Prozess-Tod während des Logins. */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class CustomTabsLoginTest {
    /** Wie der echte Ablauf: Discovery und Tausch sind Netz, der Tausch signiert DPoP mit dem Schlüssel. */
    private inner class FakeFlow(private val tokens: () -> Tokens) : AuthCodeFlow {
        val parser = OidcClient(OkHttpClient())
        var exchanges = 0
        var lastVerifier: String? = null

        override suspend fun discover(issuer: String): Discovery {
            ThreadMarks.record("network")
            return Discovery(issuer, "https://idp.example.org/auth".toHttpUrl(), "https://idp.example.org/token".toHttpUrl(), null)
        }

        override fun authorizationUrl(discovery: Discovery, clientId: String, pkce: Pkce, key: DeviceKeyMaterial): String =
            "https://idp.example.org/auth?state=${pkce.state}"

        override fun parseCallback(uri: String, expectedState: String): String = parser.parseCallback(uri, expectedState)

        override suspend fun exchange(discovery: Discovery, clientId: String, code: String, verifier: String, key: DeviceKeyMaterial): Tokens {
            ThreadMarks.record("network")
            key.signer.signDer(byteArrayOf(1)) // DPoP-Nachweis
            exchanges++
            lastVerifier = verifier
            assertEquals("code-1", code)
            return tokens()
        }
    }

    private fun redirect(state: String) = "io.github.marcobockelbrink.kubepulse:/oauth/callback?code=code-1&state=$state"

    @Before
    fun reset() = ThreadMarks.reset()

    @Test
    fun exchangeAndDpopRunOffMain() = runTest {
        val env = TestEnv(this, marked = true)
        val flow = FakeFlow { env.tokens(access = "fresh") }
        val launched = mutableListOf<LoginRequest>()
        val login = CustomTabsLogin(flow, env.io) { launched += it }
        val key = env.keys.forIssuer(testConfig("Produktion").issuer.toString())
        ThreadMarks.reset()

        val result = async(env.main!!) { login.login(testConfig("Produktion"), key) }
        runCurrent()
        val req = launched.single()
        withContext(env.main!!) { login.onResult(req, LoginResult.Redirect(redirect(req.state))) }
        val t = result.await()

        assertEquals("fresh", t.accessToken)
        assertEquals(req.verifier, flow.lastVerifier)
        assertTrue("Netz und Signatur liefen", ThreadMarks.recorded >= 3)
        assertEquals("auf Main: ${ThreadMarks.onMain}", emptyList<String>(), ThreadMarks.onMain)
    }

    @Test
    fun returningWithoutRedirectCancels() = runTest {
        val env = TestEnv(this)
        val flow = FakeFlow { env.tokens() }
        val launched = mutableListOf<LoginRequest>()
        val login = CustomTabsLogin(flow, env.io) { launched += it }
        val key = env.keys.forIssuer(testConfig("Produktion").issuer.toString())

        val result = async { runCatching { login.login(testConfig("Produktion"), key) } }
        runCurrent()
        login.onResult(launched.single(), LoginResult.Cancelled)
        assertTrue(result.await().exceptionOrNull() is LoginCancelled)
        assertEquals(0, flow.exchanges)
    }

    @Test
    fun foreignStateIsRejected() = runTest {
        val env = TestEnv(this)
        val flow = FakeFlow { env.tokens() }
        val launched = mutableListOf<LoginRequest>()
        val login = CustomTabsLogin(flow, env.io) { launched += it }
        val key = env.keys.forIssuer(testConfig("Produktion").issuer.toString())

        val result = async { runCatching { login.login(testConfig("Produktion"), key) } }
        runCurrent()
        login.onResult(launched.single(), LoginResult.Redirect(redirect("someone-elses-state")))
        assertTrue(result.await().exceptionOrNull() is OidcException.StateMismatch)
        assertEquals(0, flow.exchanges)
    }

    @Test
    fun requestSurvivesAsBundle() {
        val req = LoginRequest(authUrl = "https://idp.example.org/auth?x", state = "state-1", verifier = "verifier-1", config = testConfig("Produktion"))
        val back = LoginRequest.fromBundle(req.toBundle())
        assertEquals(req, back)
        assertTrue("nie Verifier/state im Text", !req.toString().contains("verifier-1") && !req.toString().contains("state-1"))
        assertNull(LoginRequest.fromBundle(android.os.Bundle()))
    }

    /**
     * Prozess-Tod, während der Custom Tab vorne ist: Der neue Prozess bekommt den Rücksprung über die
     * wiederhergestellte LoginActivity (Anfrage aus ihrem Intent) und setzt das Hinzufügen fort.
     */
    @Test
    fun addResumesAfterProcessDeath() = runTest {
        val env = TestEnv(this)
        env.enroll = { _, key ->
            key.signer.signDer(byteArrayOf(1))
            EnrolledChain(DeviceChains.chainFor(key.publicKey), env.clock.instant().plus(Duration.ofDays(30)))
        }
        // Erster Prozess: Bestätigen startet den Browser, dann stirbt der Prozess.
        val launched = mutableListOf<LoginRequest>()
        val first = CustomTabsLogin(FakeFlow { env.tokens() }, env.io) { launched += it }
        env.login = { c, k -> first.login(c, k) }
        val dying = env.model()
        runCurrent()
        dying.add(validLink())
        dying.confirmAdd()
        runCurrent()
        val saved = LoginRequest.fromBundle(launched.single().toBundle())!!

        // Zweiter Prozess: frischer Login-Dienst und frisches Modell auf derselben Ablage und denselben Schlüsseln.
        val flow = FakeFlow { env.tokens(access = "after-restart") }
        val second = CustomTabsLogin(flow, env.io) { fail("kein zweiter Browser-Start") }
        env.login = { c, k -> second.login(c, k) }
        second.onResult(saved, LoginResult.Redirect(redirect(saved.state)))
        assertEquals(saved, second.resumable.value)

        val fresh = env.model()
        runCurrent()
        fresh.resumeLogin(second.resumable.value!!.config).join()
        second.dropOrphan()

        assertEquals(AddProgress.Done, fresh.addProgress.value)
        runCurrent()
        assertEquals(saved.config.id, fresh.clusters.value.single().id)
        assertEquals(saved.verifier, flow.lastVerifier)
        assertNull(second.resumable.value)
    }

    @Test
    fun orphanWithForeignStateEndsCleanly() = runTest {
        val env = TestEnv(this)
        val launched = mutableListOf<LoginRequest>()
        val first = CustomTabsLogin(FakeFlow { env.tokens() }, env.io) { launched += it }
        env.login = { c, k -> first.login(c, k) }
        val dying = env.model()
        runCurrent()
        dying.add(validLink())
        dying.confirmAdd()
        runCurrent()
        val saved = launched.single()

        val second = CustomTabsLogin(FakeFlow { env.tokens() }, env.io) { fail("kein zweiter Browser-Start") }
        env.login = { c, k -> second.login(c, k) }
        second.onResult(saved, LoginResult.Redirect(redirect("forged")))
        val fresh = env.model()
        runCurrent()
        fresh.resumeLogin(saved.config).join()

        val progress = assertNotNull(fresh.addProgress.value).let { fresh.addProgress.value }
        assertEquals(AddProgress.Failed(Problem.LOGIN), progress)
        runCurrent()
        assertTrue(fresh.clusters.value.isEmpty())
    }
}

