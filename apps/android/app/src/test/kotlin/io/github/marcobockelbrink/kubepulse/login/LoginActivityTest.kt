package io.github.marcobockelbrink.kubepulse.login

import android.app.Application
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.crypto.Pkce
import io.github.marcobockelbrink.kubepulse.core.oidc.Discovery
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import io.github.marcobockelbrink.kubepulse.model.FakeKeys
import io.github.marcobockelbrink.kubepulse.model.LoginCancelled
import io.github.marcobockelbrink.kubepulse.model.testConfig
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import okhttp3.HttpUrl.Companion.toHttpUrl
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/** Application für [LoginActivityTest]: nur der Login-Dienst, der Browser-Start wird gemerkt. */
class LoginTestApp : Application(), LoginHost {
    val launched = mutableListOf<LoginRequest>()
    override val login = CustomTabsLogin(NoNetworkFlow, Dispatchers.Unconfined) { launched += it }

    private object NoNetworkFlow : AuthCodeFlow {
        override suspend fun discover(issuer: String) =
            Discovery(issuer, "https://idp.example.org/auth".toHttpUrl(), "https://idp.example.org/token".toHttpUrl(), null)

        override fun authorizationUrl(discovery: Discovery, clientId: String, pkce: Pkce, key: DeviceKeyMaterial) =
            "https://idp.example.org/auth?state=${pkce.state}"

        override fun parseCallback(uri: String, expectedState: String) = error("kein Rücksprung im Test")

        override suspend fun exchange(discovery: Discovery, clientId: String, code: String, verifier: String, key: DeviceKeyMaterial): Tokens =
            error("kein Tausch im Test")
    }
}

/** Die LoginActivity meldet immer ein Ergebnis, damit `busy` nie bei „Anmelden …“ hängen bleibt. */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(application = LoginTestApp::class)
class LoginActivityTest {
    @Test
    fun destroyedForGoodWithoutResultCancels() = runTest(UnconfinedTestDispatcher()) {
        val app = org.robolectric.RuntimeEnvironment.getApplication() as LoginTestApp
        val config = testConfig("Produktion")
        val key = FakeKeys().forIssuer(config.issuer.toString())
        val result = async { runCatching { app.login.login(config, key) } }
        runCurrent()
        val request = app.launched.single()

        // Browser geöffnet, dann wird die Activity endgültig beendet (z. B. Aufgabe weggewischt), ohne Rücksprung.
        val controller = Robolectric.buildActivity(LoginActivity::class.java, LoginActivity.intent(app, request))
            .create().start().resume().pause().stop()
        controller.get().finish()
        controller.destroy()
        runCurrent()

        assertTrue("Anmeldung beendet", result.isCompleted)
        assertTrue(result.await().exceptionOrNull() is LoginCancelled)
    }

    @Test
    fun destroyedForRecreationKeepsWaiting() = runTest(UnconfinedTestDispatcher()) {
        val app = org.robolectric.RuntimeEnvironment.getApplication() as LoginTestApp
        val config = testConfig("Produktion")
        val key = FakeKeys().forIssuer(config.issuer.toString())
        val result = async { runCatching { app.login.login(config, key) } }
        runCurrent()
        val request = app.launched.single()

        // Drehen o. Ä.: die Activity wird neu angelegt und wartet weiter auf den Rücksprung.
        Robolectric.buildActivity(LoginActivity::class.java, LoginActivity.intent(app, request))
            .create().start().resume().pause().stop().destroy()
        runCurrent()

        assertFalse("wartet weiter", result.isCompleted)
        app.login.onResult(request, LoginResult.Cancelled)
        runCurrent()
        assertTrue(result.await().exceptionOrNull() is LoginCancelled)
    }
}
