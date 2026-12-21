package io.github.marcobockelbrink.kubepulse.model

import android.security.keystore.KeyPermanentlyInvalidatedException
import io.github.marcobockelbrink.kubepulse.agent.EnrolledChain
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.launch
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.security.UnrecoverableKeyException
import java.time.Duration
import kotlin.time.Duration.Companion.minutes
import kotlin.time.Duration.Companion.seconds

@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AppModelTest {
    private val pushConfig = PushClusterConfig("https://relay.example.org", "c-1", ByteArray(32) { 1 }, ByteArray(32) { 2 })

    @Test
    fun removeClusterDeletesChainTokensAndPushEntry() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        env.seed(a, push = pushConfig, consent = true)
        val model = env.model()
        runCurrent()
        assertEquals(1, model.clusters.value.size)

        model.remove(a.id)!!.join()

        // Nach einem Neustart (neue Instanz, dieselbe Datei) ist nichts mehr da.
        val stored = env.reopen()
        assertTrue(stored.records().isEmpty())
        assertNull("Kette", stored.chain(a.id))
        assertNull("Push-Eintrag", stored.pushConfig(a.id))
        assertNull("Tokens des letzten Clusters des Issuers", stored.tokens(ISSUER))
        assertFalse("Zustimmung zu ungebundenen Tokens", stored.unboundConsent(ISSUER))
        assertFalse("Geräteschlüssel des Issuers", env.keys.has(ISSUER))
        runCurrent()
        assertTrue(model.clusters.value.isEmpty())
    }

    @Test
    fun removeKeepsIssuerSessionWhileOtherClustersUseIt() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        val b = testConfig("Staging")
        env.seed(a, push = pushConfig)
        env.seed(b)
        val model = env.model()
        runCurrent()

        model.remove(a.id)!!.join()

        val stored = env.reopen()
        assertEquals(listOf(b.id), stored.records().map { it.id })
        assertNull(stored.chain(a.id))
        assertNull(stored.pushConfig(a.id))
        assertEquals("access-1", stored.tokens(ISSUER)?.accessToken)
        assertTrue(env.keys.has(ISSUER))
        assertEquals("kein Widerruf, die Sitzung gilt weiter", 0, env.dnsCalls)
    }

    @Test
    fun demoNeverTouchesRealStore() = runTest {
        val env = TestEnv(this)
        val real = testConfig("Echt")
        env.seed(real, push = pushConfig)
        val model = env.model()
        runCurrent()
        val bytes = env.file.readBytes()
        val seals = env.sealer.seals
        val opens = env.sealer.opens

        model.startDemo()
        runCurrent()
        assertTrue(model.isDemo.value)
        assertEquals("drei mit Daten und die schlafende Testumgebung", 4, model.clusters.value.size)
        assertFalse(model.clusters.value.any { it.id == real.id })
        val demoId = model.clusters.value.first().id

        model.onForeground() // in der Demo: keine echten Watcher
        runCurrent()
        val all = PushSwitches(red = true, yellow = true, green = true, details = true)
        model.setPush(demoId, all)
        model.setPush(real.id, all)
        assertNull(model.remove(demoId))
        assertNull(model.signIn(demoId))
        assertNull(model.remove(real.id))
        assertNull(model.signIn(real.id))
        advanceTimeBy(5.minutes) // Drehbuch läuft
        runCurrent()
        assertEquals(all, model.clusters.value.first { it.id == demoId }.push)

        assertEquals("Ablage geschrieben", seals, env.sealer.seals)
        assertEquals("Ablage gelesen", opens, env.sealer.opens)
        assertArrayEquals(bytes, env.file.readBytes())
        assertEquals("Keystore", 0, env.keys.calls)
        assertEquals("Anmeldung", 0, env.logins)
        assertEquals("Registrierung", 0, env.enrolls)
        assertEquals("Verbindungen", 0, env.sourceOpens)
        assertEquals("Anmeldedienst (Tokens)", 0, env.dnsCalls)
        assertNull(env.repo.record(real.id)?.push)

        // Ende verwirft die Demo-Daten; ein neuer Start beginnt frisch.
        model.onBackground()
        model.endDemo()
        runCurrent()
        assertFalse(model.isDemo.value)
        assertEquals(listOf(real.id), model.clusters.value.map { it.id })
        model.startDemo()
        runCurrent()
        assertEquals(model.pushDefaults.value, model.clusters.value.first { it.id == demoId }.push)
        model.endDemo()
    }

    @Test
    fun lostDeviceKeyWhileFetchingTokenMeansDeviceExpired() {
        for (error in listOf(KeyPermanentlyInvalidatedException("invalidated"), UnrecoverableKeyException("gone"))) {
            runTest {
                val env = TestEnv(this)
                val a = testConfig("Produktion")
                env.seed(a)
                env.keys.existingError = error
                val model = env.model()
                model.onForeground()
                runCurrent()
                assertEquals(error.javaClass.simpleName, ClusterState.DeviceExpired, model.clusters.value.single().state)
                val calls = env.keys.calls
                advanceTimeBy(10.minutes)
                runCurrent()
                assertEquals("keine Neuversuche", calls, env.keys.calls)
                assertEquals(0, env.sourceOpens)
                model.onBackground()
            }
        }
    }

    @Test
    fun transientTokenErrorRetriesAndNeverAsksForLogin() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        // Abgelaufenes Access-Token: Erneuerung nötig, aber der Anmeldedienst ist nicht erreichbar.
        env.seed(a, tokens = env.tokens(expiresIn = Duration.ofHours(-1)))
        val model = env.model()
        val seen = mutableListOf<ClusterState>()
        backgroundScope.launch(UnconfinedTestDispatcher(testScheduler)) {
            model.clusters.collect { rows -> rows.firstOrNull()?.let { seen += it.state } }
        }
        model.onForeground()
        runCurrent()
        advanceTimeBy(10.seconds)
        runCurrent()
        assertEquals(ClusterState.NoConnection, model.clusters.value.single().state)
        assertTrue("Neuversuche mit Backoff, waren ${env.dnsCalls}", env.dnsCalls >= 3)
        assertFalse(seen.any { it == ClusterState.LoginRequired || it == ClusterState.DeviceExpired })
        assertEquals("Tokens bleiben", "access-1", env.reopen().tokens(ISSUER)?.accessToken)
        model.onBackground()
    }

    /**
     * Schlüssel verloren, zwei Cluster eines Issuers: Neu-Anmelden des einen legt einen neuen Schlüssel an.
     * Der andere hat noch eine Kette zum alten Schlüssel und muss „Gerät neu anmelden“ zeigen, nicht
     * endlos „keine Verbindung“ (wie iOS `reEnrollNeeded`).
     */
    @Test
    fun twoClustersSameIssuerReEnrollOneMarksOtherDeviceExpired() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        val b = testConfig("Staging")
        env.seed(a)
        env.seed(b)
        env.keys.delete(ISSUER) // z. B. nach einer Systemänderung
        env.login = { _, _ -> env.tokens(access = "access-2", refresh = "refresh-2") }
        env.enroll = { _, key -> EnrolledChain(DeviceChains.chainFor(key.publicKey), env.clock.instant().plus(Duration.ofDays(30))) }
        val model = env.model()
        model.onForeground()
        runCurrent()
        fun state(id: java.util.UUID) = model.clusters.value.first { it.id == id }.state
        assertEquals(ClusterState.DeviceExpired, state(a.id))
        assertEquals(ClusterState.DeviceExpired, state(b.id))

        model.signIn(a.id)!!.join()
        runCurrent()
        advanceTimeBy(2.minutes)
        runCurrent()

        assertEquals("neu angemeldet, verbindet sich", ClusterState.NoConnection, state(a.id))
        assertEquals("alte Kette passt nicht zum neuen Schlüssel", ClusterState.DeviceExpired, state(b.id))
        model.onBackground()
    }

    /**
     * Das Modell lässt sich auf einem Dispatcher bauen, der sofort startet (wie `Dispatchers.Main.immediate` auf dem
     * Hauptthread): Die Flows, die schon im Konstruktor gesammelt werden (`stateIn(Eagerly)`), dürfen keine Eigenschaft
     * nutzen, die erst weiter unten im Konstruktor gesetzt wird. Gefunden in den Gerätetests (NPE in `combine`).
     */
    @Test
    fun modelBuildsOnImmediateDispatcher() = runTest {
        val env = TestEnv(this)
        val model = AppModel(env.env, kotlinx.coroutines.CoroutineScope(backgroundScope.coroutineContext + kotlinx.coroutines.test.UnconfinedTestDispatcher(testScheduler)))
        runCurrent()
        assertEquals(emptyList<ClusterRow>(), model.clusters.value)
    }

}
