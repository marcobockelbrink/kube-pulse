package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.agent.SettingsException
import io.github.marcobockelbrink.kubepulse.core.ClusterSettings
import io.github.marcobockelbrink.kubepulse.core.NodeGrace
import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSourceException
import io.github.marcobockelbrink.kubepulse.store.DeferredNodes
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.time.Duration
import java.util.UUID

/** Schalter „Verschwundene Nodes“ beim Relay und Einstellungen eines Clusters beim Agenten (wie iOS `NodeLifecycleTests`). */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AppModelNodeTest {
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

    private suspend fun TestScope.retryAfter(model: AppModel, env: TestEnv, offset: Duration) {
        env.clockOffset = offset
        model.onBackground()
        model.onForeground().join()
        runCurrent()
    }

    // ---- Schalter beim Relay ----

    @Test
    fun subscribesWithLostNodesOnByDefault() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        assertEquals(NodeThreshold.LOST, env.relay.calls.last().switches!!.nodeMin)
        assertEquals(NodeThreshold.LOST, model.row(id).push.nodeMin)
        assertTrue(model.row(id).nodeNoticesSupported)
        assertNull(env.reopen().deferredNodes(id))
    }

    /** Relay mit `cve` und `cert`, aber ohne `node` und `support`: beide bleiben, der Rest vorgemerkt, Auswahl gesperrt. */
    @Test
    fun relayWithoutNodeKeepsTheOthersAndDefersNode() = runTest {
        val env = TestEnv(this)
        env.relay.noNodeNotices = true
        val (model, id) = subscribed(env)
        assertEquals(PushSwitches.DEFAULT_NEW.copy(nodeMin = NodeThreshold.OFF, supportMin = SupportThreshold.OFF), model.row(id).push)
        assertFalse(model.row(id).nodeNoticesSupported)
        assertTrue(model.row(id).certNoticesSupported)
        assertTrue(model.row(id).noticesSupported)
        assertEquals(DeferredNodes(env.clock.instant(), NodeThreshold.LOST), env.reopen().deferredNodes(id))
        assertNull(model.problem.value)
    }

    @Test
    fun deferredNodeThresholdIsRetriedTheNextDay() = runTest {
        val env = TestEnv(this)
        env.relay.noNodeNotices = true
        val (model, id) = subscribed(env)
        val before = env.relay.calls.size
        retryAfter(model, env, Duration.ofHours(23))
        assertEquals("vor 24 h kein Aufruf", before, env.relay.calls.size)
        env.relay.noNodeNotices = false
        retryAfter(model, env, Duration.ofHours(24).plusSeconds(1))
        assertEquals(before + 1, env.relay.calls.size)
        assertEquals(PushSwitches.DEFAULT_NEW, env.relay.calls.last().switches)
        assertEquals(CveThreshold.HIGH to CertThreshold.D30, model.row(id).push.let { it.cveMin to it.certMin })
        assertTrue(model.row(id).nodeNoticesSupported)
        assertNull(env.reopen().deferredNodes(id))
    }

    @Test
    fun ownChoiceReplacesTheDeferral() = runTest {
        val env = TestEnv(this)
        env.relay.noNodeNotices = true
        val (model, id) = subscribed(env)
        env.relay.noNodeNotices = false
        model.setPush(id, model.row(id).push.copy(nodeMin = NodeThreshold.LOST, supportMin = SupportThreshold.DUE))!!.join()
        runCurrent()
        assertEquals(NodeThreshold.LOST, model.row(id).push.nodeMin)
        assertNull(env.reopen().deferredNodes(id))
        retryAfter(model, env, Duration.ofHours(25))
        assertEquals("nichts mehr nachzuholen", 2, env.relay.calls.size)
    }

    @Test
    fun turningOnLostNodesAsksForNotifications() = runTest {
        val env = TestEnv(this)
        val cfg = testConfig("Produktion")
        env.seed(cfg, push = relayConfig(1))
        env.notifications.asks = 1
        val model = env.model()
        runCurrent()
        model.setPush(cfg.id, PushSwitches(false, false, false, false, nodeMin = NodeThreshold.LOST))!!.join()
        runCurrent()
        assertEquals(Problem.NOTIFICATIONS_OFF, model.problem.value)
        assertTrue(env.relay.calls.isEmpty())
    }

    // ---- Einstellungen beim Agenten ----

    private suspend fun TestScope.opened(env: TestEnv): Pair<AppModel, UUID> {
        val cfg = testConfig("Produktion")
        env.seed(cfg)
        val model = env.model()
        runCurrent()
        return model to cfg.id
    }

    private fun AppModel.settings(id: UUID) = settingsStates.value[id]

    @Test
    fun loadsTheSettingsWithTheToken() = runTest {
        val env = TestEnv(this)
        env.settings.current = ClusterSettings(NodeGrace(12, 45), version = 4, editable = true, persisted = true)
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        runCurrent()
        assertEquals(SettingsState.Ready(env.settings.current), model.settings(id))
        assertEquals(listOf("access-1"), env.settings.tokens)
    }

    @Test
    fun withoutAnAgentSourceThereIsNothingToLoad() = runTest {
        val env = TestEnv(this, withSettings = false)
        val (model, id) = opened(env)
        assertNull(model.loadSettings(id))
        assertNull(model.settings(id))
    }

    /** Agent ohne die Aufrufe (`UNIMPLEMENTED`): der Abschnitt entfällt. */
    @Test
    fun oldAgentHidesTheSection() = runTest {
        val env = TestEnv(this)
        env.settings.failure = SettingsException.Unsupported()
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        runCurrent()
        assertEquals(SettingsState.Unsupported, model.settings(id))
        assertNull(model.problem.value)
    }

    @Test
    fun loadFailureIsShownNotHidden() = runTest {
        val env = TestEnv(this)
        env.settings.failure = PulseSourceException.Other(RuntimeException("net"))
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        runCurrent()
        assertEquals(SettingsState.Failed(Problem.AGENT), model.settings(id))
    }

    @Test
    fun savingSendsTheBaseVersionAndShowsTheNewStand() = runTest {
        val env = TestEnv(this)
        env.settings.current = ClusterSettings(NodeGrace(10, 30), version = 4, editable = true, persisted = true)
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        model.saveSettings(id, NodeGrace(15, 60))!!.join()
        runCurrent()
        assertEquals(listOf(Triple(NodeGrace(15, 60), 4L, "access-1")), env.settings.sets)
        val ready = model.settings(id) as SettingsState.Ready
        assertEquals(ClusterSettings(NodeGrace(15, 60), version = 5, editable = true, persisted = true), ready.settings)
        assertFalse(ready.saving)
        assertFalse(ready.changedMeanwhile)
        assertNull(model.problem.value)
    }

    /** Ohne Push beim Agenten: gilt nur bis zum Neustart; die App zeigt, was der Agent sagt. */
    @Test
    fun notPersistedIsPassedOn() = runTest {
        val env = TestEnv(this)
        env.settings.current = ClusterSettings(NodeGrace(10, 30), version = 0, editable = true, persisted = false)
        env.settings.persistedAfterSet = false
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        model.saveSettings(id, NodeGrace(20, 30))!!.join()
        runCurrent()
        assertFalse((model.settings(id) as SettingsState.Ready).settings.persisted)
    }

    /** Zwei Geräte ändern gleichzeitig: `ABORTED` → neu laden, den gültigen Stand zeigen und es sagen. */
    @Test
    fun abortedReloadsAndTellsTheUser() = runTest {
        val env = TestEnv(this)
        env.settings.current = ClusterSettings(NodeGrace(10, 30), version = 4, editable = true, persisted = true)
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        // Ein anderes Gerät war schneller.
        env.settings.current = ClusterSettings(NodeGrace(20, 90), version = 5, editable = true, persisted = true)
        model.saveSettings(id, NodeGrace(15, 60))!!.join()
        runCurrent()
        val ready = model.settings(id) as SettingsState.Ready
        assertEquals(NodeGrace(20, 90), ready.settings.grace)
        assertEquals(5L, ready.settings.version)
        assertTrue("Hinweis „Inzwischen geändert“", ready.changedMeanwhile)
        assertEquals("kein Fehlerdialog", null, model.problem.value)
        assertEquals("der zweite Versuch hat nicht stattgefunden", 1, env.settings.sets.size)
    }

    @Test
    fun deniedReloadsAndShowsThemReadOnly() = runTest {
        val env = TestEnv(this)
        env.settings.current = ClusterSettings(NodeGrace(10, 30), version = 4, editable = true, persisted = true)
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        // Der Agent hat das Gerät inzwischen als eingeladen erkannt.
        env.settings.current = env.settings.current.copy(editable = false)
        env.settings.setFailure = SettingsException.Denied()
        model.saveSettings(id, NodeGrace(15, 60))!!.join()
        runCurrent()
        val ready = model.settings(id) as SettingsState.Ready
        assertFalse(ready.settings.editable)
        assertEquals(NodeGrace(10, 30), ready.settings.grace)
        assertNull(model.problem.value)
    }

    @Test
    fun readOnlyDevicesAndInvalidValuesNeverCallTheAgent() = runTest {
        val env = TestEnv(this)
        env.settings.current = ClusterSettings(NodeGrace(10, 30), version = 1, editable = false, persisted = true)
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        assertNull(model.saveSettings(id, NodeGrace(15, 60)))
        env.settings.current = env.settings.current.copy(editable = true)
        model.loadSettings(id)!!.join()
        assertNull(model.saveSettings(id, NodeGrace(1, 60)))
        assertNull(model.saveSettings(id, NodeGrace(10, 241)))
        assertTrue(env.settings.sets.isEmpty())
    }

    @Test
    fun saveFailureKeepsTheStandAndReportsAProblem() = runTest {
        val env = TestEnv(this)
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        env.settings.setFailure = PulseSourceException.Other(RuntimeException("net"))
        model.saveSettings(id, NodeGrace(15, 60))!!.join()
        runCurrent()
        assertEquals(NodeGrace.DEFAULT, (model.settings(id) as SettingsState.Ready).settings.grace)
        assertEquals(Problem.AGENT, model.problem.value)
        assertFalse((model.settings(id) as SettingsState.Ready).saving)
    }

    /** Demo: nur im Speicher, nie ein Aufruf beim Agenten. */
    @Test
    fun demoKeepsSettingsLocal() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        model.startDemo()
        runCurrent()
        val id = model.clusters.value.first().id
        model.loadSettings(id)!!.join()
        val ready = model.settings(id) as SettingsState.Ready
        assertTrue(ready.settings.editable)
        assertTrue(ready.settings.persisted)
        model.saveSettings(id, NodeGrace(20, 90))!!.join()
        assertEquals(NodeGrace(20, 90), (model.settings(id) as SettingsState.Ready).settings.grace)
        assertTrue(env.settings.gets == 0 && env.settings.sets.isEmpty())
    }

    // ---- Fehlerrunde: Nachladen nach ABORTED/DENIED, Ladefehler, Speicherfehler ----

    /** `ABORTED`, dann scheitert das Nachladen: nicht für immer „speichert“, der Fehler steht da, der Hinweis bleibt. */
    @Test
    fun abortedThenFailedReloadStopsSavingAndShowsTheError() = runTest {
        val env = TestEnv(this)
        env.settings.current = ClusterSettings(NodeGrace(10, 30), version = 4, editable = true, persisted = true)
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        env.settings.current = env.settings.current.copy(grace = NodeGrace(20, 90), version = 5)
        env.settings.getFailure = PulseSourceException.Other(RuntimeException("net"))
        model.saveSettings(id, NodeGrace(15, 60))!!.join()
        runCurrent()
        val ready = model.settings(id) as SettingsState.Ready
        assertFalse("saving darf nicht hängen bleiben", ready.saving)
        assertEquals(Problem.AGENT, ready.loadError)
        assertTrue(ready.changedMeanwhile)
        assertEquals(NodeGrace(10, 30), ready.settings.grace)
    }

    @Test
    fun deniedThenFailedReloadStopsSavingAndShowsTheError() = runTest {
        val env = TestEnv(this)
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        env.settings.setFailure = SettingsException.Denied()
        env.settings.getFailure = PulseSourceException.Other(RuntimeException("net"))
        model.saveSettings(id, NodeGrace(15, 60))!!.join()
        runCurrent()
        val ready = model.settings(id) as SettingsState.Ready
        assertFalse(ready.saving)
        assertEquals(Problem.AGENT, ready.loadError)
    }

    /** Ein Ladefehler nach einem gelesenen Stand: der Stand bleibt, der Fehler steht dabei; ein gutes Laden räumt ihn ab. */
    @Test
    fun loadErrorKeepsTheLoadedStateAndIsShown() = runTest {
        val env = TestEnv(this)
        env.settings.current = ClusterSettings(NodeGrace(12, 45), version = 4, editable = true, persisted = true)
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        env.settings.getFailure = PulseSourceException.Other(RuntimeException("net"))
        model.loadSettings(id)!!.join()
        runCurrent()
        val failed = model.settings(id) as SettingsState.Ready
        assertEquals(NodeGrace(12, 45), failed.settings.grace)
        assertEquals(Problem.AGENT, failed.loadError)
        env.settings.getFailure = null
        model.loadSettings(id)!!.join()
        runCurrent()
        assertNull((model.settings(id) as SettingsState.Ready).loadError)
    }

    @Test
    fun loadErrorsAreMappedLikeSaveErrors() = runTest {
        val env = TestEnv(this)
        env.settings.getFailure = SettingsException.Exhausted()
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        runCurrent()
        assertEquals(SettingsState.Failed(Problem.SETTINGS_TOO_MANY), model.settings(id))
    }

    @Test
    fun tooManyChangesIsMappedAndKeepsTheValues() = runTest {
        val env = TestEnv(this)
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        env.settings.setFailure = SettingsException.Exhausted()
        model.saveSettings(id, NodeGrace(15, 60))!!.join()
        runCurrent()
        assertEquals(Problem.SETTINGS_TOO_MANY, model.problem.value)
        val ready = model.settings(id) as SettingsState.Ready
        assertFalse(ready.saving)
        assertEquals(NodeGrace.DEFAULT, ready.settings.grace)
    }

    @Test
    fun outOfRangeIsMappedAndKeepsTheValues() = runTest {
        val env = TestEnv(this)
        val (model, id) = opened(env)
        model.loadSettings(id)!!.join()
        env.settings.setFailure = SettingsException.Invalid()
        model.saveSettings(id, NodeGrace(15, 60))!!.join()
        runCurrent()
        assertEquals(Problem.SETTINGS_RANGE, model.problem.value)
        assertFalse((model.settings(id) as SettingsState.Ready).saving)
    }

    /** Demo wie iOS: gilt dauerhaft (`persisted`), Speichern erhöht die Version. */
    @Test
    fun demoSettingsArePersistedAndSavingBumpsTheVersion() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        model.startDemo()
        runCurrent()
        val id = model.clusters.value.first().id
        model.loadSettings(id)!!.join()
        val before = (model.settings(id) as SettingsState.Ready).settings
        assertTrue(before.persisted)
        model.saveSettings(id, NodeGrace(20, 90))!!.join()
        val after = (model.settings(id) as SettingsState.Ready).settings
        assertEquals(before.version + 1, after.version)
        assertTrue(after.persisted)
    }
}
