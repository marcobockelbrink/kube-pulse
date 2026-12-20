package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.agent.EnrolledChain
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.eventlog.AgentEvent
import io.github.marcobockelbrink.kubepulse.core.eventlog.AgentHistory
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSourceException
import io.github.marcobockelbrink.kubepulse.store.StoreStatus
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.time.Duration
import java.time.Instant
import java.util.UUID
import kotlin.time.Duration.Companion.seconds

/** Verlauf im `AppModel`: Abruf des Agent-Verlaufs (Takt, ganz oder teilweise, still bei Fehlern) und App-Ereignisse. */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AppModelEventLogTest {
    private fun change(id: String, at: Instant) = AgentEvent(id, at, Light.GREEN, Light.RED, listOf("node-1"), null)

    private fun history(vararg events: AgentEvent) = AgentHistory(events.toList(), null, null, null)

    /** Modell mit einem OIDC-Cluster im Vordergrund und ohne Puls. */
    private suspend fun TestScope.rig(env: TestEnv, config: io.github.marcobockelbrink.kubepulse.core.ClusterConfig = testConfig("Produktion")): Pair<AppModel, UUID> {
        env.seed(config)
        val model = env.model()
        runCurrent()
        model.onForeground()
        runCurrent()
        return model to config.id
    }

    /** Ein Puls, bei dem der Strom lebt, und das Abarbeiten des Verlaufs. */
    private suspend fun TestScope.pulse(env: TestEnv, model: AppModel, id: UUID) {
        env.pulse(id)
        runCurrent()
        model.flushEventLog()
    }

    /** Zeit vergehen lassen, ohne dass die Verbindung als abgerissen gilt (Puls alle 30 s). */
    private suspend fun TestScope.passMinute(env: TestEnv, model: AppModel, id: UUID) {
        advanceTimeBy(30.seconds)
        env.pulse(id)
        runCurrent()
        advanceTimeBy(31.seconds)
        pulse(env, model, id)
    }

    private fun AppModel.kinds(id: UUID? = null) = events.value.filter { id == null || it.clusterId == id }.map { it.kind }

    @Test
    fun firstFetchPerForegroundIsFull() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        pulse(env, model, id)
        assertEquals(1, env.events.calls.size)
        assertNull("ganzer Verlauf", env.events.calls[0].since)

        // Neue Vordergrund-Sitzung: wieder ein ganzer Abruf.
        model.onBackground()
        runCurrent()
        advanceTimeBy(61.seconds)
        model.onForeground()
        runCurrent()
        pulse(env, model, id)
        assertEquals(2, env.events.calls.size)
        assertNull(env.events.calls[1].since)
        model.onBackground()
    }

    @Test
    fun sinceIsNewestMinus2Min() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        val t = env.clock.instant().minusSeconds(600)
        env.events.history = history(change("aa01", t))
        pulse(env, model, id)
        assertNull(env.events.calls[0].since)

        passMinute(env, model, id)
        assertEquals(2, env.events.calls.size)
        assertEquals(t.minusSeconds(120), env.events.calls[1].since)
        model.onBackground()
    }

    @Test
    fun atMostOncePerMinute() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        pulse(env, model, id)
        advanceTimeBy(30.seconds)
        pulse(env, model, id)
        assertEquals("nach 30 s noch nicht wieder", 1, env.events.calls.size)

        advanceTimeBy(31.seconds)
        pulse(env, model, id)
        assertEquals(2, env.events.calls.size)
        model.onBackground()
    }

    @Test
    fun pullToRefreshFetchesFullNeverParallel() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        env.events.history = history(change("aa01", env.clock.instant().minusSeconds(600)))
        pulse(env, model, id)
        assertEquals(1, env.events.calls.size)

        // Ein Teil-Abruf hängt, dann wird gezogen: kein zweiter Abruf zugleich, danach ein ganzer.
        val gate = CompletableDeferred<Unit>()
        env.events.gate = gate
        advanceTimeBy(30.seconds)
        env.pulse(id)
        runCurrent()
        advanceTimeBy(31.seconds)
        env.pulse(id)
        runCurrent()
        assertEquals(2, env.events.calls.size)
        assertNotNull("Teil-Abruf", env.events.calls[1].since)

        val pull = model.refresh()
        runCurrent()
        assertEquals("nie parallel", 2, env.events.calls.size)
        gate.complete(Unit)
        pull.join()
        model.flushEventLog()
        assertEquals(3, env.events.calls.size)
        assertNull("ziehen holt alles", env.events.calls[2].since)
        assertEquals(1, env.events.maxActive)
        model.onBackground()
    }

    @Test
    fun failedFetchSilentAndNotMarkedFull() = runTest {
        val env = TestEnv(this)
        val config = testConfig("Produktion")
        // Schon ein Agent-Wechsel gespeichert: ein Teil-Abruf hätte ein `since`, ein ganzer nicht.
        val known = env.clock.instant().minusSeconds(3600)
        env.eventLog.merge(config.id, history(change("aa00", known)))
        val (model, id) = rig(env, config)
        env.events.failure = PulseSourceException.Other()
        pulse(env, model, id)
        assertEquals(1, env.events.calls.size)
        assertNull("erster Abruf der Sitzung: alles", env.events.calls[0].since)
        assertNull("kein Hinweis", model.problem.value)
        assertTrue(model.events.value.none { it.kind == LogKind.COLOR_CHANGE && it.time != known })

        env.events.failure = null
        val recent = env.clock.instant().minusSeconds(600)
        env.events.history = history(change("aa01", recent))
        passMinute(env, model, id)
        assertEquals(2, env.events.calls.size)
        assertNull("der gescheiterte Abruf zählte nicht als ganzer", env.events.calls[1].since)

        passMinute(env, model, id)
        assertEquals("jetzt teilweise", recent.minusSeconds(120), env.events.calls[2].since)
        model.onBackground()
    }

    @Test
    fun oldAgentUnimplementedStaysSilent() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        env.events.failure = PulseSourceException.Other(io.grpc.StatusException(io.grpc.Status.UNIMPLEMENTED))
        pulse(env, model, id)
        assertNull(model.problem.value)
        assertTrue(model.events.value.isEmpty())
        assertTrue("Verbindung bleibt", model.clusters.value.single().state is ClusterState.Live)

        // Ein älterer Agent kennt die Knoten-Ereignisse nicht, liefert aber Farbwechsel.
        env.events.failure = null
        env.events.history = history(change("aa01", env.clock.instant().minusSeconds(600)))
        passMinute(env, model, id)
        assertEquals(listOf(LogKind.COLOR_CHANGE), model.kinds(id))
        model.onBackground()
    }

    @Test
    fun inviteDeviceSendsNoToken() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        val id = addInvited(env, model)
        model.onForeground()
        runCurrent()
        model.flushEventLog()
        assertEquals(1, env.events.calls.size)
        assertNull("kein Token", env.events.calls[0].token)
        assertEquals("der Token-Manager wurde nicht gefragt", 0, env.dnsCalls)
        assertEquals(id, env.events.calls[0].cluster)
        model.onBackground()
    }

    @Test
    fun oidcFetchSendsTheAccessToken() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        pulse(env, model, id)
        assertEquals("access-1", env.events.calls.single().token)
        model.onBackground()
    }

    private suspend fun TestScope.addInvited(env: TestEnv, model: AppModel, name: String = "Prod Cluster"): UUID {
        env.caFetch = { _, _ -> linkCaDer() }
        model.add(inviteLink(name = name))
        model.confirmAdd()!!.join()
        assertEquals(AddProgress.Done, model.addProgress.value)
        runCurrent()
        return model.clusters.value.first { it.name == name }.id
    }

    @Test
    fun addClusterRecordsAddedAndEnrolled() = runTest {
        val env = TestEnv(this)
        env.login = { _, _ -> env.tokens(access = "fresh", idToken = idToken("alice", "s1")) }
        env.enroll = { _, key ->
            key.signer.signDer(byteArrayOf(1))
            EnrolledChain(DeviceChains.chainFor(key.publicKey), env.clock.instant().plus(Duration.ofDays(30)))
        }
        val model = env.model()
        runCurrent()
        model.add(validLink())
        val id = model.pending.value!!.id
        model.confirmAdd()!!.join()
        model.flushEventLog()
        assertEquals(setOf(LogKind.CLUSTER_ADDED, LogKind.DEVICE_ENROLLED), model.kinds(id).toSet())
        assertEquals(2, model.kinds(id).size)
    }

    @Test
    fun addInvitedClusterRecordsAddedAndEnrolled() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        val id = addInvited(env, model)
        model.flushEventLog()
        assertEquals(setOf(LogKind.CLUSTER_ADDED, LogKind.DEVICE_ENROLLED), model.kinds(id).toSet())
    }

    @Test
    fun renewRecordsRenewed() = runTest {
        val env = TestEnv(this)
        val config = testConfig("Produktion")
        env.seed(config)
        env.login = { _, _ -> env.tokens(access = "fresh", idToken = idToken("alice", "s1")) }
        env.enroll = { _, key ->
            key.signer.signDer(byteArrayOf(1))
            EnrolledChain(DeviceChains.chainFor(key.publicKey), env.clock.instant().plus(Duration.ofDays(30)))
        }
        val model = env.model()
        runCurrent()
        model.signIn(config.id)!!.join()
        model.flushEventLog()
        assertEquals(listOf(LogKind.DEVICE_RENEWED), model.kinds(config.id))
    }

    @Test
    fun connectionLostOnlyAfterLive() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        // Verbindung reißt ab, bevor sie je lebte: kein Ereignis.
        env.breakStream(id)
        runCurrent()
        advanceTimeBy(5.seconds)
        runCurrent()
        model.flushEventLog()
        assertTrue(model.events.value.isEmpty())

        pulse(env, model, id)
        env.breakStream(id)
        runCurrent()
        model.flushEventLog()
        assertEquals(listOf(LogKind.CONNECTION_LOST), model.kinds(id))

        advanceTimeBy(5.seconds)
        runCurrent()
        pulse(env, model, id)
        assertEquals(listOf(LogKind.CONNECTION_RESTORED, LogKind.CONNECTION_LOST), model.kinds(id))
        model.onBackground()
    }

    @Test
    fun restoredIsRecordedAfterBackgroundAndForeground() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        pulse(env, model, id)
        env.breakStream(id)
        runCurrent()
        model.flushEventLog()
        assertEquals(listOf(LogKind.CONNECTION_LOST), model.kinds(id))

        // Hintergrund löscht den Merker; der erste Puls danach ist trotzdem die Wiederherstellung.
        model.onBackground()
        runCurrent()
        // Echte Uhren laufen weiter; bei gleicher Zeit entschiede die zufällige ID die Reihenfolge.
        env.clockOffset = env.clockOffset.plusSeconds(5)
        model.onForeground()
        runCurrent()
        pulse(env, model, id)
        assertEquals(listOf(LogKind.CONNECTION_RESTORED, LogKind.CONNECTION_LOST), model.kinds(id))

        // Weitere Pulse erzeugen keine zweite Meldung.
        pulse(env, model, id)
        assertEquals(listOf(LogKind.CONNECTION_RESTORED, LogKind.CONNECTION_LOST), model.kinds(id))
        model.onBackground()
    }

    @Test
    fun goingToBackgroundIsNotAConnectionLoss() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        pulse(env, model, id)
        model.onBackground()
        runCurrent()
        model.flushEventLog()
        assertTrue(model.events.value.isEmpty())
    }

    @Test
    fun retryDoesNotRepeatLoginRequired() = runTest {
        val env = TestEnv(this)
        val config = testConfig("Produktion")
        env.seed(config, tokens = null)
        val model = env.model()
        runCurrent()
        model.onForeground()
        runCurrent()
        model.flushEventLog()
        assertEquals(ClusterState.LoginRequired, model.clusters.value.single().state)
        assertEquals(listOf(LogKind.LOGIN_REQUIRED), model.kinds(config.id))

        model.refresh().join()
        runCurrent()
        model.flushEventLog()
        assertEquals(listOf(LogKind.LOGIN_REQUIRED), model.kinds(config.id))
        model.onBackground()
    }

    @Test
    fun removeDuringFetchLeavesOnlyClusterRemoved() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        env.events.history = history(change("aa01", env.clock.instant().minusSeconds(600)))
        val gate = CompletableDeferred<Unit>()
        env.events.gate = gate
        env.pulse(id)
        runCurrent()
        assertEquals("Abruf läuft", 1, env.events.calls.size)

        model.remove(id)!!.join()
        gate.complete(Unit)
        runCurrent()
        model.flushEventLog()

        assertEquals(listOf(LogKind.CLUSTER_REMOVED), model.kinds())
        assertEquals(listOf(LogKind.CLUSTER_REMOVED), env.eventLog.entries(null).map { it.kind })
    }

    @Test
    fun removeRightAfterFetchLeavesOnlyClusterRemoved() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        env.events.history = history(change("aa01", env.clock.instant().minusSeconds(600)))
        pulse(env, model, id)
        assertEquals(listOf(LogKind.COLOR_CHANGE), model.kinds(id).filter { it == LogKind.COLOR_CHANGE })

        model.remove(id)!!.join()
        runCurrent()
        model.flushEventLog()
        assertEquals(listOf(LogKind.CLUSTER_REMOVED), env.eventLog.entries(null).map { it.kind })
        assertEquals(listOf(LogKind.CLUSTER_REMOVED), model.kinds())
    }

    @Test
    fun eventsShowOnlyKnownClustersAndRemoved() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        val stranger = UUID.randomUUID()
        env.eventLog.record(LogKind.CLUSTER_ADDED, stranger)
        env.events.history = history(change("aa01", env.clock.instant().minusSeconds(600)))
        pulse(env, model, id)
        assertTrue(model.events.value.none { it.clusterId == stranger })
        assertEquals(listOf(LogKind.COLOR_CHANGE), model.kinds())
        model.onBackground()
    }

    // sweepRemovedClusters (wie iOS): Einträge, deren Löschen beim Entfernen scheiterte, werden später nachgeholt.

    @Test
    fun leftoversOfRemovedClusterAreSweptAtStart() = runTest {
        val env = TestEnv(this)
        val stranger = UUID.randomUUID()
        env.eventLog.record(LogKind.CLUSTER_ADDED, stranger)
        env.eventLog.record(LogKind.CONNECTION_LOST, stranger)
        val (model, id) = rig(env)
        model.flushEventLog()
        val left = env.eventLog.entries(null)
        assertEquals(listOf(LogKind.CLUSTER_REMOVED), left.filter { it.clusterId == stranger }.map { it.kind })
        assertTrue(model.events.value.none { it.clusterId == stranger && it.kind != LogKind.CLUSTER_REMOVED })
        model.onBackground()
    }

    @Test
    fun sweepKeepsKnownClustersAndExistingRemovedMarkers() = runTest {
        val env = TestEnv(this)
        val config = testConfig("Produktion")
        env.eventLog.record(LogKind.CLUSTER_ADDED, config.id)
        val gone = UUID.randomUUID()
        env.eventLog.record(LogKind.CLUSTER_REMOVED, gone)
        val (model, _) = rig(env, config)
        model.flushEventLog()
        val all = env.eventLog.entries(null)
        assertEquals(1, all.count { it.clusterId == config.id && it.kind == LogKind.CLUSTER_ADDED })
        assertEquals("kein zweiter Marker", 1, all.count { it.clusterId == gone })
        model.onBackground()
    }

    @Test
    fun sweepIsRetriedWhenLogWasUnreadableAtStart() = runTest {
        val store = object : io.github.marcobockelbrink.kubepulse.core.eventlog.EventLogStore {
            val inner = MemoryEventLogStore()
            var broken = true

            override fun load() = if (broken) throw java.io.IOException("gesperrt") else inner.load()

            override fun save(entries: List<io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry>) = inner.save(entries)
        }
        val stranger = UUID.randomUUID()
        store.inner.save(listOf(io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry("a1", stranger, Instant.ofEpochSecond(1_800_000_000), LogKind.CLUSTER_ADDED)))
        val env = TestEnv(this, eventStore = store)
        val (model, _) = rig(env)
        model.flushEventLog()
        assertEquals("nicht lesbar: nichts gelöscht", 1, store.inner.load().size)

        store.broken = false
        model.onBackground()
        model.onForeground()
        runCurrent()
        model.flushEventLog()
        assertEquals(listOf(LogKind.CLUSTER_REMOVED), store.inner.load().filter { it.clusterId == stranger }.map { it.kind })
        model.onBackground()
    }

    /** Ein Lesen des echten Verlaufs, das schon läuft, wenn die Demo startet, darf die Demo-Anzeige nicht überschreiben. */
    @Test
    fun demoStartedWhileTheRealLogIsBeingReadKeepsItsOwnHistory() = runTest {
        val inner = MemoryEventLogStore()
        val seen = io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry("a1", UUID.randomUUID(), Instant.ofEpochSecond(1_800_000_000), LogKind.CLUSTER_REMOVED)
        inner.save(listOf(seen))
        var demoStart: (() -> Unit)? = null
        var loads = 0
        val store = object : io.github.marcobockelbrink.kubepulse.core.eventlog.EventLogStore {
            // Das erste Lesen scheitert (der Start-Abgleich lässt den Verlauf ungelesen); im zweiten, dem von refreshEvents,
            // „hängt“ die Ablage, und mitten darin startet die Demo (der Test-Dispatcher ist ein Thread).
            override fun load(): List<io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry> {
                if (++loads == 1) throw java.io.IOException("gesperrt")
                demoStart?.also { demoStart = null }?.invoke()
                return inner.load()
            }

            override fun save(entries: List<io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry>) = inner.save(entries)
        }
        val env = TestEnv(this, eventStore = store)
        env.seed(testConfig("Produktion"))
        val model = env.model()
        demoStart = { model.startDemo() }
        runCurrent()
        model.flushEventLog()
        runCurrent()

        assertTrue("Demo läuft", model.isDemo.value)
        assertTrue("Demo-Verlauf bleibt", model.events.value.any { it.kind == LogKind.NODE_JOINED })
        assertTrue("kein echter Eintrag", model.events.value.none { it.clusterId == seen.clusterId })
        model.endDemo()
        model.onBackground()
    }

    /** „Ablage zurücksetzen“ ist wie eine frische Installation: der Verlauf ist leer, nichts wird zu „Cluster entfernt“. */
    @Test
    fun resetStoreWipesTheEventLogWithoutRemovedMarkers() = runTest {
        val env = TestEnv(this)
        val a = UUID.randomUUID()
        env.eventLog.record(LogKind.CLUSTER_ADDED, a)
        env.eventLog.record(LogKind.CONNECTION_LOST, a)
        env.file.writeBytes(byteArrayOf(1, 2, 3)) // Ablage nicht lesbar
        val model = env.model()
        runCurrent()
        assertEquals(StoreStatus.UNAVAILABLE, model.storeStatus.value)

        model.resetStore()!!.join()
        runCurrent()
        model.flushEventLog()
        runCurrent()

        assertEquals(StoreStatus.OPEN, model.storeStatus.value)
        assertTrue("Verlauf leer", env.eventLog.entries(null).isEmpty())
        assertTrue(model.events.value.isEmpty())
        assertTrue(model.events.value.none { it.kind == LogKind.CLUSTER_REMOVED })
        model.onBackground()
    }

    @Test
    fun demoShowsItsOwnHistoryAndNeverTouchesTheRealOne() = runTest {
        val env = TestEnv(this)
        val (model, id) = rig(env)
        env.events.history = history(change("aa01", env.clock.instant().minusSeconds(600)))
        pulse(env, model, id)
        val real = model.events.value
        assertEquals(1, real.size)

        model.startDemo()
        runCurrent()
        val demo = model.events.value
        assertTrue(demo.any { it.kind == LogKind.NODE_JOINED })
        assertTrue("nur Demo-Cluster", demo.none { it.clusterId == id })

        // Ein Vorgang am echten Verlauf überschreibt die Demo-Anzeige nicht.
        env.eventLog.record(LogKind.DEVICE_RENEWED, id)
        model.refresh(null)
        runCurrent()
        model.flushEventLog()
        assertEquals(demo, model.events.value)
        assertEquals(1, env.eventLog.entries(null).count { it.kind == LogKind.DEVICE_RENEWED })

        model.endDemo()
        runCurrent()
        model.flushEventLog()
        assertTrue(model.events.value.none { it.kind == LogKind.NODE_JOINED })
        assertTrue(model.events.value.any { it.clusterId == id })
        model.onBackground()
    }
}
