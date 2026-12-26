package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo
import io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule
import io.github.marcobockelbrink.kubepulse.core.push.SleepWindow
import io.github.marcobockelbrink.kubepulse.core.push.WeekTime
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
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

/** Schlafzeit, Abmeldung und Stille in der App (Entwurf `2026-12-15-sleep-and-silence-design.md`), wie iOS. */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AppModelSleepTest {
    private fun relayConfig(n: Int) = PushClusterConfig("https://relay.example.org", "%032x".format(n), ByteArray(32) { n.toByte() }, ByteArray(32) { (n + 100).toByte() })

    /** Schläft immer: zwei Fenster, die zusammen die ganze Woche abdecken. */
    private val always = SleepSchedule(
        "UTC",
        listOf(SleepWindow(WeekTime(1, "00:00"), WeekTime(4, "00:00")), SleepWindow(WeekTime(4, "00:00"), WeekTime(1, "00:00"))),
    )

    /** Ein Cluster mit Push an, angemeldet beim Relay (ohne Verbindung zum Agenten: „Keine Verbindung“). */
    private suspend fun TestScope.subscribed(env: TestEnv, name: String = "Produktion", n: Int = 1): Pair<AppModel, UUID> {
        val cfg = testConfig(name)
        env.seed(cfg, push = relayConfig(n))
        env.notifications.allowed = true
        val model = env.model()
        runCurrent()
        model.setPush(cfg.id, PushSwitches.DEFAULT_NEW)!!.join()
        runCurrent()
        return model to cfg.id
    }

    private fun AppModel.row(id: UUID) = clusters.value.first { it.id == id }

    @Test
    fun relayStateDecidesWhatASilentClusterShows() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        assertTrue(model.row(id).sleepAvailable)
        assertNull("noch kein Stand gelesen", model.row(id).silence)

        env.relay.state = ClusterRelayState(always, env.clock.instant().minusSeconds(1800), null)
        model.refreshRelayState(id, force = true)!!.join()
        runCurrent()
        assertEquals(listOf("GET state ${relayConfig(1).clusterId}"), env.relay.sleepCalls)
        assertTrue(model.row(id).silence is SilenceInfo.Sleeping)
        assertTrue(model.row(id).isSleeping)
        assertEquals(always, model.row(id).sleep)
    }

    @Test
    fun unreachableAndSignedOffWithoutASchedule() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        val last = env.clock.instant().minus(Duration.ofMinutes(25))
        env.relay.state = ClusterRelayState(null, last, null)
        model.refreshRelayState(id, force = true)!!.join()
        runCurrent()
        assertEquals(SilenceInfo.Unreachable(last), model.row(id).silence)
        assertFalse(model.row(id).isSleeping)

        advanceTimeBy(2_000)
        val off = env.clock.instant().minusSeconds(30)
        env.relay.state = ClusterRelayState(null, last, off)
        model.refreshRelayState(id, force = true)!!.join()
        runCurrent()
        assertEquals(SilenceInfo.SignedOff(off), model.row(id).silence)
    }

    @Test
    fun relayStateIsKeptForWhenTheRelayIsOffline() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        env.relay.state = ClusterRelayState(always, env.clock.instant().minusSeconds(1800), null)
        model.refreshRelayState(id, force = true)!!.join()
        runCurrent()

        env.relay.stateFailure = PushError.OFFLINE
        val restarted = env.model()
        runCurrent()
        restarted.refreshRelayState(id, force = true)?.join()
        runCurrent()
        assertTrue(restarted.row(id).isSleeping)
    }

    /** Ohne Schalter hält die App keinen Stand und fragt den Relay nicht: Es bleibt bei „Keine Verbindung“. */
    @Test
    fun noRelayReadWithoutASwitch() = runTest {
        val env = TestEnv(this)
        val cfg = testConfig("Produktion")
        env.seed(cfg, push = relayConfig(1))
        val model = env.model()
        runCurrent()
        assertNull(model.refreshRelayState(cfg.id, force = true))
        assertNull(model.setSleep(cfg.id, always))
        assertTrue(env.relay.sleepCalls.isEmpty())
        assertFalse(model.row(cfg.id).sleepAvailable)
        assertNull(model.row(cfg.id).silence)
    }

    /** Ein älterer Relay kennt den Schalter nicht: Die App blendet ihn und die Schlafzeiten aus. */
    @Test
    fun olderRelayHidesSilenceAndSleep() = runTest {
        val env = TestEnv(this)
        env.relay.oldRelay = true
        val (model, id) = subscribed(env)
        val row = model.row(id)
        assertEquals(PushSwitches.DEFAULT_NEW.copy(
            unreachable = false, cveMin = io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.OFF,
            certMin = io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.OFF,
            nodeMin = io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.OFF, supportMin = io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold.OFF,
        ), row.record.push)
        assertFalse(row.silenceSupported)
        assertFalse(row.sleepAvailable)
        assertNull(model.refreshRelayState(id, force = true))
        assertTrue(env.relay.sleepCalls.isEmpty())
        assertTrue(env.reopen().noSilence(id))
    }

    /** Höchstens eine Abfrage je Cluster und Sekunde, ohne Anlass höchstens eine je Minute. */
    @Test
    fun relayStateReadsAreSpaced() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        model.refreshRelayState(id, force = true)!!.join()
        assertNull("zweite Abfrage in derselben Sekunde entfällt", model.refreshRelayState(id, force = true))
        advanceTimeBy(30_000)
        assertNull("ohne Anlass nicht vor Ablauf einer Minute", model.refreshRelayState(id))
        advanceTimeBy(31_000)
        model.refreshRelayState(id)!!.join()
        assertEquals(2, env.relay.sleepCalls.size)
    }

    @Test
    fun savingASleepScheduleStoresItAtTheRelay() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        val weekend = SleepSchedule.weekendsOnly("Europe/Berlin")
        model.setSleep(id, weekend)!!.join()
        runCurrent()
        assertEquals("PUT sleep ${relayConfig(1).clusterId}", env.relay.sleepCalls.first())
        assertEquals(weekend, model.row(id).sleep)
        assertEquals(weekend, env.reopen().relayStates()[id]?.sleep)

        model.setSleep(id, null)!!.join()
        runCurrent()
        assertEquals("DELETE sleep ${relayConfig(1).clusterId}", env.relay.sleepCalls.last())
        assertNull(model.row(id).sleep)
    }

    /** Ohne bekannten Stand liest die App ihn nach dem Speichern, statt eine letzte Meldung zu erfinden. */
    @Test
    fun savingWithoutAKnownStateReadsItFromTheRelay() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        val last = env.clock.instant().minus(Duration.ofHours(3))
        env.relay.state = ClusterRelayState(null, last, null)
        model.setSleep(id, SleepSchedule.weekendsOnly("Europe/Berlin"))!!.join()
        runCurrent()
        assertEquals(last, env.reopen().relayStates()[id]?.lastReport)
        assertEquals(SleepSchedule.weekendsOnly("Europe/Berlin"), model.row(id).sleep)
    }

    @Test
    fun failedSleepChangeKeepsThePreviousSchedule() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        val weekend = SleepSchedule.weekendsOnly("Europe/Berlin")
        model.setSleep(id, weekend)!!.join()
        env.relay.failure = PushError.UNAVAILABLE
        model.setSleep(id, SleepSchedule.eveningsAndWeekends("Europe/Berlin"))!!.join()
        runCurrent()
        assertEquals(weekend, model.row(id).sleep)
        assertEquals(Problem.PUSH_UNAVAILABLE, model.problem.value)
    }

    /** Wer planmäßig schläft, ist kein Problem: Er zählt nicht in die große Ampel und steht hinten. */
    @Test
    fun sleepingClusterIsNotCountedInTheOverallLight() = runTest {
        val env = TestEnv(this)
        val (model, asleep) = subscribed(env)
        val other = testConfig("Alpha")
        env.seed(other)
        env.relay.state = ClusterRelayState(always, env.clock.instant().minusSeconds(1800), null)
        model.refreshRelayState(asleep, force = true)!!.join()
        runCurrent()
        // Der einzige Cluster schläft: Es gibt nichts Grünes zu zeigen.
        assertEquals(DisplayLight.GREY, model.overall.value)
        assertTrue(model.row(asleep).isSleeping)
    }

    @Test
    fun removingAClusterForgetsItsRelayState() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        model.refreshRelayState(id, force = true)!!.join()
        runCurrent()
        assertTrue(env.reopen().relayStates().containsKey(id))
        model.remove(id)?.join()
        runCurrent()
        assertFalse(env.reopen().relayStates().containsKey(id))
    }

    /** Die Demo zeigt nur die drei Cluster aus den Texten, keiner schläft. */
    @Test
    fun demoHasNoSleepingCluster() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        model.startDemo()
        runCurrent()
        val rows = model.clusters.value
        assertEquals(setOf("Production", "Staging", "docker-lab"), rows.map { it.name }.toSet())
        assertEquals(3, rows.size)
        assertFalse(rows.any { it.isSleeping })
        assertEquals("die Demo beginnt mit Produktion rot", DisplayLight.RED, model.overall.value)
    }
}
