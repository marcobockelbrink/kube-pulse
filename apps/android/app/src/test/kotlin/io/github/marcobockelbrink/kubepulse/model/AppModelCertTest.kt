package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.push.PushRegistrar
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.DeferredCerts
import io.github.marcobockelbrink.kubepulse.store.DeferredNotices
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.store.StoredChain
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.time.Duration
import java.util.UUID

/** Schwelle für Zertifikate beim Relay (wie iOS `KubePulseTests/CertTests`). */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AppModelCertTest {
    private fun relayConfig(n: Int) = PushClusterConfig("https://relay.example.org", "%032x".format(n), ByteArray(32) { n.toByte() }, ByteArray(32) { (n + 100).toByte() })

    private suspend fun TestScope.subscribed(env: TestEnv): Pair<AppModel, UUID> {
        val cfg = testConfig("Produktion")
        env.seed(cfg, push = relayConfig(1))
        env.notifications.allowed = true
        val model = env.model()
        runCurrent()
        model.setPush(cfg.id, PushSwitches.DEFAULT_NEW)!!.join()
        runCurrent()
        return model to cfg.id
    }

    private fun AppModel.row(id: UUID) = clusters.value.first { it.id == id }

    /** Die Uhr springt um [offset] vor, die App geht in den Hintergrund und wieder nach vorn (dabei holt sie Offenes nach). */
    private suspend fun TestScope.retryAfter(model: AppModel, env: TestEnv, offset: Duration) {
        env.clockOffset = offset
        model.onBackground()
        model.onForeground().join()
        runCurrent()
    }

    @Test
    fun subscribesWithThirtyDaysByDefault() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        assertEquals(CertThreshold.D30, env.relay.calls.last().switches!!.certMin)
        assertEquals(CveThreshold.HIGH, env.relay.calls.last().switches!!.cveMin)
        assertEquals(CertThreshold.D30, model.row(id).push.certMin)
        assertTrue(model.row(id).certNoticesSupported)
        assertNull(env.reopen().deferredCerts(id))
    }

    /** Relay, der nur `cve` kennt: angemeldet mit `cve` (bleibt!), `cert` vorgemerkt, Auswahl gesperrt. */
    @Test
    fun cveOnlyRelayKeepsCveAndDefersTheCertThreshold() = runTest {
        val env = TestEnv(this)
        env.relay.noCertNotices = true
        val (model, id) = subscribed(env)
        assertEquals(PushSwitches.DEFAULT_NEW.copy(certMin = CertThreshold.OFF, nodeMin = io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.OFF, supportMin = io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold.OFF), model.row(id).push)
        assertFalse(model.row(id).certNoticesSupported)
        assertTrue("Sicherheitslücken kennt er", model.row(id).noticesSupported)
        assertEquals(DeferredCerts(env.clock.instant(), CertThreshold.D30), env.reopen().deferredCerts(id))
        assertNull("cve wurde nicht abgelehnt", env.reopen().deferredNotices(id))
        assertNull(model.problem.value)
    }

    /** Relay ganz ohne Hinweise: beide Schwellen vorgemerkt, beide Auswahlen gesperrt. */
    @Test
    fun relayWithoutNoticesDefersBoth() = runTest {
        val env = TestEnv(this)
        env.relay.noNotices = true
        val (model, id) = subscribed(env)
        assertEquals(PushSwitches.DEFAULT_NEW.copy(cveMin = CveThreshold.OFF, certMin = CertThreshold.OFF, nodeMin = io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.OFF, supportMin = io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold.OFF), model.row(id).push)
        assertFalse(model.row(id).noticesSupported)
        assertFalse(model.row(id).certNoticesSupported)
        assertEquals(DeferredNotices(env.clock.instant(), CveThreshold.HIGH), env.reopen().deferredNotices(id))
        assertEquals(DeferredCerts(env.clock.instant(), CertThreshold.D30), env.reopen().deferredCerts(id))
    }

    /** Einmal am Tag still neu fragen; nimmt der Relay an, gilt die Schwelle wieder, `cve` bleibt unberührt. */
    @Test
    fun deferredCertThresholdIsRetriedTheNextDay() = runTest {
        val env = TestEnv(this)
        env.relay.noCertNotices = true
        val (model, id) = subscribed(env)
        val before = env.relay.calls.size

        retryAfter(model, env, Duration.ofHours(23))
        assertEquals("vor 24 h kein Aufruf", before, env.relay.calls.size)

        env.relay.noCertNotices = false
        retryAfter(model, env, Duration.ofHours(24).plusSeconds(1))
        assertEquals("einmal neu gefragt", before + 1, env.relay.calls.size)
        assertEquals(PushSwitches.DEFAULT_NEW, env.relay.calls.last().switches)
        assertEquals(CertThreshold.D30, model.row(id).push.certMin)
        assertEquals(CveThreshold.HIGH, model.row(id).push.cveMin)
        assertTrue(model.row(id).certNoticesSupported)
        assertNull(env.reopen().deferredCerts(id))
        assertNull(model.problem.value)
    }

    @Test
    fun deferredCertRetryRejectedAgainWaitsAnotherDay() = runTest {
        val env = TestEnv(this)
        env.relay.noCertNotices = true
        val (model, id) = subscribed(env)
        retryAfter(model, env, Duration.ofHours(25))
        assertEquals(CertThreshold.D30, env.relay.calls.last().switches!!.certMin)
        assertEquals(CveThreshold.HIGH, model.row(id).push.cveMin)
        assertEquals(CertThreshold.OFF, model.row(id).push.certMin)
        assertEquals(DeferredCerts(env.clock.instant(), CertThreshold.D30), env.reopen().deferredCerts(id))
        assertNull(model.problem.value)
        val calls = env.relay.calls.size
        retryAfter(model, env, Duration.ofHours(26))
        assertEquals("am selben Tag nicht noch einmal", calls, env.relay.calls.size)
    }

    /** Eine eigene Wahl einer anderen Schwelle ersetzt die vorgemerkte. */
    @Test
    fun ownChoiceReplacesTheDeferral() = runTest {
        val env = TestEnv(this)
        env.relay.noCertNotices = true
        val (model, id) = subscribed(env)
        env.relay.noCertNotices = false
        model.setPush(id, model.row(id).push.copy(certMin = CertThreshold.D7))!!.join()
        runCurrent()
        assertEquals(CertThreshold.D7, model.row(id).push.certMin)
        assertNull(env.reopen().deferredCerts(id))
        assertTrue(model.row(id).certNoticesSupported)
        retryAfter(model, env, Duration.ofHours(25))
        // Die Zertifikats-Schwelle ist erledigt; nur die vorgemerkte Schwelle für Nodes wird einmal nachgeholt.
        assertEquals(CertThreshold.D7, env.relay.calls.last().switches!!.certMin)
        assertEquals(io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.LOST, env.relay.calls.last().switches!!.nodeMin)
        assertEquals(3, env.relay.calls.size)
    }

    /** Ein anderer Schalter sagt nichts über Zertifikate: die Vormerkung bleibt. */
    @Test
    fun unrelatedToggleKeepsTheDeferral() = runTest {
        val env = TestEnv(this)
        env.relay.noCertNotices = true
        val (model, id) = subscribed(env)
        val since = env.clock.instant()
        model.setPush(id, model.row(id).push.copy(yellow = true))!!.join()
        runCurrent()
        assertEquals(DeferredCerts(since, CertThreshold.D30), env.reopen().deferredCerts(id))
        assertFalse(model.row(id).certNoticesSupported)
    }

    /** Turning on only the certificate threshold needs the notification permission. */
    @Test
    fun turningOnCertificatesAsksForNotifications() = runTest {
        val env = TestEnv(this)
        val cfg = testConfig("Produktion")
        env.seed(cfg, push = relayConfig(1))
        env.notifications.asks = 1 // schon einmal gefragt: keine Abfrage mehr
        val model = env.model()
        runCurrent()
        model.setPush(cfg.id, PushSwitches(false, false, false, false, certMin = CertThreshold.D30))!!.join()
        runCurrent()
        assertEquals(Problem.NOTIFICATIONS_OFF, model.problem.value)
        assertTrue("kein Relay-Aufruf", env.relay.calls.isEmpty())
    }

    /** Ablage der vorigen Version: ohne `cert` in den Schaltern und ohne den Vermerk `push_certs`. */
    private fun TestScope.beforeCertsStore(env: TestEnv, push: PushSwitches): UUID {
        val cfg = testConfig("Produktion")
        val r = env.reopen()
        val now = env.clock.instant()
        val key = env.keys.forIssuer(cfg.issuer.toString())
        r.putCluster(
            ClusterRecord(cfg, now, now.plus(Duration.ofDays(30)), "alice", push),
            StoredChain(DeviceChains.chainFor(key.publicKey), now.plus(Duration.ofDays(30))),
        )
        r.saveTokens(cfg.issuer.toString(), env.tokens())
        r.savePushConfig(cfg.id, relayConfig(1))
        r.markPushSynced(cfg.id, PushRegistrar.tokenTag(TOKEN_A))
        val file = SecureFile(env.file, env.sealer)
        val root = Json.parseToJsonElement(file.read().toString(Charsets.UTF_8)) as JsonObject
        val clusters = (root.getValue("clusters") as JsonArray).map { c ->
            val o = c as JsonObject
            JsonObject(o + ("push" to JsonObject((o.getValue("push") as JsonObject) - "cert")))
        }
        file.write(JsonObject(root - "push_certs" + ("clusters" to JsonArray(clusters))).toString().toByteArray())
        env.keys.calls = 0
        return cfg.id
    }

    /** Bestand: einmal still mit „ab 30 Tagen“ neu anmelden; scheitert das, kein Hinweis, später erneut. */
    @Test
    fun previousVersionIsMigratedQuietly() = runTest {
        val env = TestEnv(this)
        val id = beforeCertsStore(env, PushSwitches(true, false, false, false, unreachable = true, cveMin = CveThreshold.HIGH))
        env.relay.failure = PushError.UNAVAILABLE
        val model = env.model()
        runCurrent()
        model.onBackground()
        model.onForeground().join()
        runCurrent()
        assertNull("still", model.problem.value)
        assertEquals("angezeigt wird schon die neue Schwelle", CertThreshold.D30, model.row(id).push.certMin)

        env.relay.failure = null
        model.onBackground()
        model.onForeground().join()
        runCurrent()
        assertEquals(
            PushSwitches(true, false, false, false, unreachable = true, cveMin = CveThreshold.HIGH, certMin = CertThreshold.D30),
            env.relay.calls.single().switches,
        )
        assertNull(model.problem.value)
        val stored = env.reopen()
        assertFalse("erledigt", stored.quietPush(id))
        assertEquals(CertThreshold.D30, stored.record(id)!!.push!!.certMin)

        // Danach kein weiterer Aufruf (Token unverändert).
        model.onBackground()
        model.onForeground().join()
        runCurrent()
        assertEquals(1, env.relay.calls.size)
    }

    /** Alles aus bleibt aus, und „Aus“ nach der Umstellung bleibt nach einem Neustart aus. */
    @Test
    fun explicitOffAfterMigrationSurvivesRestart() = runTest {
        val env = TestEnv(this)
        val id = beforeCertsStore(env, PushSwitches(true, false, false, false, unreachable = true))
        env.notifications.allowed = true
        val model = env.model()
        runCurrent()
        model.onBackground()
        model.onForeground().join()
        runCurrent()
        model.setPush(id, model.row(id).push.copy(certMin = CertThreshold.OFF))!!.join()
        runCurrent()
        assertEquals(CertThreshold.OFF, env.relay.calls.last().switches!!.certMin)
        assertEquals(CertThreshold.OFF, env.reopen().record(id)!!.push!!.certMin)
        assertFalse(env.reopen().quietPush(id))
    }

    /** Die Voreinstellung für neue Cluster bringt die Schwelle mit. */
    @Test
    fun defaultsCarryTheThreshold() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        assertEquals(CertThreshold.D30, model.pushDefaults.value.certMin)
        model.setPushDefaults(model.pushDefaults.value.copy(certMin = CertThreshold.D7))!!.join()
        assertEquals(CertThreshold.D7, env.reopen().pushDefaults().certMin)
    }
}
