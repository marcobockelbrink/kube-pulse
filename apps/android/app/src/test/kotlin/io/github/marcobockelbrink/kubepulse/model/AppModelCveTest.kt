package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.push.PushRegistrar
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
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.time.Duration
import java.util.UUID

/** Schwelle für Sicherheitslücken beim Relay (wie iOS `KubePulseTests/CVETests`). */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AppModelCveTest {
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

    @Test
    fun subscribesWithHighByDefault() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        assertEquals(CveThreshold.HIGH, env.relay.calls.last().switches!!.cveMin)
        assertEquals(CveThreshold.HIGH, model.row(id).push.cveMin)
        assertTrue(model.row(id).noticesSupported)
        assertNull(env.reopen().deferredNotices(id))
    }

    /** Relay ohne Hinweise: angemeldet ohne Schwelle, die Schwelle wird vorgemerkt, die Auswahl gesperrt. */
    @Test
    fun relayWithoutNoticesDefersTheThreshold() = runTest {
        val env = TestEnv(this)
        env.relay.noNotices = true
        val (model, id) = subscribed(env)
        assertEquals(
            "ein Relay ohne Hinweise lehnt auch die Zertifikats-Schwelle ab",
            PushSwitches.DEFAULT_NEW.copy(cveMin = CveThreshold.OFF, certMin = io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.OFF, nodeMin = io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.OFF, supportMin = io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold.OFF),
            model.row(id).push,
        )
        assertFalse(model.row(id).noticesSupported)
        assertTrue("„Nicht erreichbar“ kennt er", model.row(id).silenceSupported)
        assertEquals(DeferredNotices(env.clock.instant(), CveThreshold.HIGH), env.reopen().deferredNotices(id))
        assertNull(model.problem.value)
    }

    /** Einmal am Tag still neu fragen; nimmt der Relay an, gilt die Schwelle wieder. */
    @Test
    fun deferredThresholdIsRetriedTheNextDay() = runTest {
        val env = TestEnv(this)
        env.relay.noNotices = true
        val (model, id) = subscribed(env)
        val before = env.relay.calls.size

        env.clockOffset = Duration.ofHours(23)
        model.onBackground()
        model.onForeground().join()
        runCurrent()
        assertEquals("vor 24 h kein Aufruf", before, env.relay.calls.size)

        env.relay.noNotices = false
        env.clockOffset = Duration.ofHours(24).plusSeconds(1)
        model.onBackground()
        model.onForeground().join()
        runCurrent()
        assertEquals("einmal neu gefragt", before + 1, env.relay.calls.size)
        assertEquals(PushSwitches.DEFAULT_NEW, env.relay.calls.last().switches)
        assertEquals(CveThreshold.HIGH, model.row(id).push.cveMin)
        assertTrue(model.row(id).noticesSupported)
        assertNull(env.reopen().deferredNotices(id))
        assertNull(model.problem.value)
    }

    @Test
    fun deferredRetryRejectedAgainWaitsAnotherDay() = runTest {
        val env = TestEnv(this)
        env.relay.noNotices = true
        val (model, id) = subscribed(env)
        env.clockOffset = Duration.ofHours(25)
        model.onBackground()
        model.onForeground().join()
        runCurrent()
        assertEquals(CveThreshold.HIGH, env.relay.calls.last().switches!!.cveMin)
        assertEquals(CveThreshold.OFF, model.row(id).push.cveMin)
        assertEquals(DeferredNotices(env.clock.instant(), CveThreshold.HIGH), env.reopen().deferredNotices(id))
        assertNull(model.problem.value)
    }

    /** Ein anderer Schalter sagt nichts über Hinweise: die Vormerkung bleibt. */
    @Test
    fun unrelatedToggleKeepsTheDeferral() = runTest {
        val env = TestEnv(this)
        env.relay.noNotices = true
        val (model, id) = subscribed(env)
        val since = env.clock.instant()
        model.setPush(id, model.row(id).push.copy(yellow = true))!!.join()
        runCurrent()
        assertTrue(model.row(id).push.yellow)
        assertEquals(DeferredNotices(since, CveThreshold.HIGH), env.reopen().deferredNotices(id))
        assertFalse(model.row(id).noticesSupported)
    }

    /** Eine eigene Wahl, die scheitert, wird gemeldet (nicht still). */
    @Test
    fun ownChoiceFailureIsReported() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        env.relay.failure = PushError.UNAVAILABLE
        model.setPush(id, model.row(id).push.copy(cveMin = CveThreshold.CRITICAL))!!.join()
        runCurrent()
        assertNotNull(model.problem.value)
        assertEquals(CveThreshold.HIGH, model.row(id).push.cveMin)
    }

    /** Ablage der vorigen Version: ohne `cve` in den Schaltern und ohne Vermerk. */
    private fun TestScope.previousVersionStore(env: TestEnv, push: PushSwitches): UUID {
        val cfg = testConfig("Produktion")
        val r = env.reopen()
        val now = env.clock.instant()
        val key = env.keys.forIssuer(cfg.issuer.toString())
        r.putCluster(
            io.github.marcobockelbrink.kubepulse.store.ClusterRecord(cfg, now, now.plus(Duration.ofDays(30)), "alice", push),
            StoredChain(DeviceChains.chainFor(key.publicKey), now.plus(Duration.ofDays(30))),
        )
        r.saveTokens(cfg.issuer.toString(), env.tokens())
        r.savePushConfig(cfg.id, relayConfig(1))
        r.markPushSynced(cfg.id, PushRegistrar.tokenTag(TOKEN_A))
        val file = SecureFile(env.file, env.sealer)
        val root = Json.parseToJsonElement(file.read().toString(Charsets.UTF_8)) as JsonObject
        val clusters = (root.getValue("clusters") as JsonArray).map { c ->
            val o = c as JsonObject
            JsonObject(o + ("push" to JsonObject((o.getValue("push") as JsonObject) - "cve")))
        }
        file.write(JsonObject(root - "push_notices" + ("clusters" to JsonArray(clusters))).toString().toByteArray())
        env.keys.calls = 0
        return cfg.id
    }

    /** Bestand: einmal still mit „ab hoch“ neu anmelden; scheitert das, kein Hinweis, später erneut. */
    @Test
    fun previousVersionIsMigratedQuietly() = runTest {
        val env = TestEnv(this)
        val id = previousVersionStore(env, PushSwitches(true, false, false, false, unreachable = true))
        env.relay.failure = PushError.UNAVAILABLE
        val model = env.model()
        runCurrent()
        model.onBackground()
        model.onForeground().join()
        runCurrent()
        assertNull("still", model.problem.value)
        assertEquals("angezeigt wird schon die neue Schwelle", CveThreshold.HIGH, model.row(id).push.cveMin)

        env.relay.failure = null
        model.onBackground()
        model.onForeground().join()
        runCurrent()
        assertEquals(PushSwitches(true, false, false, false, unreachable = true, cveMin = CveThreshold.HIGH), env.relay.calls.single().switches)
        assertNull(model.problem.value)
        val stored = env.reopen()
        assertFalse("erledigt", stored.quietPush(id))
        assertEquals(CveThreshold.HIGH, stored.record(id)!!.push!!.cveMin)

        // Danach kein weiterer Aufruf (Token unverändert).
        model.onBackground()
        model.onForeground().join()
        runCurrent()
        assertEquals(1, env.relay.calls.size)
    }

    /** „Aus“ nach der Umstellung bleibt nach einem Neustart aus. */
    @Test
    fun explicitOffAfterMigrationSurvivesRestart() = runTest {
        val env = TestEnv(this)
        val id = previousVersionStore(env, PushSwitches(true, false, false, false, unreachable = true))
        env.notifications.allowed = true
        val model = env.model()
        runCurrent()
        model.onBackground()
        model.onForeground().join()
        runCurrent()
        model.setPush(id, model.row(id).push.copy(cveMin = CveThreshold.OFF))!!.join()
        runCurrent()
        assertEquals(CveThreshold.OFF, env.relay.calls.last().switches!!.cveMin)
        assertEquals(CveThreshold.OFF, env.reopen().record(id)!!.push!!.cveMin)
        assertFalse(env.reopen().quietPush(id))
    }

    /** Die Voreinstellung für neue Cluster bringt die Schwelle mit; in der Demo ist sie zu sehen. */
    @Test
    fun defaultsCarryTheThreshold() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        assertEquals(CveThreshold.HIGH, model.pushDefaults.value.cveMin)
        model.setPushDefaults(model.pushDefaults.value.copy(cveMin = CveThreshold.CRITICAL))!!.join()
        assertEquals(CveThreshold.CRITICAL, env.reopen().pushDefaults().cveMin)
    }
}
