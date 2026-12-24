package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold
import io.github.marcobockelbrink.kubepulse.store.DeferredSupport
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

/** Schalter „Support-Ende“ beim Relay (wie iOS `SupportNoticeTests`). */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AppModelSupportTest {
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

    @Test
    fun subscribesWithTheSwitchOnByDefault() = runTest {
        val env = TestEnv(this)
        val (model, id) = subscribed(env)
        assertEquals(SupportThreshold.DUE, env.relay.calls.last().switches!!.supportMin)
        assertEquals(PushSwitches.DEFAULT_NEW, model.row(id).push)
        assertTrue(model.row(id).supportNoticesSupported)
        assertNull(env.reopen().deferredSupport(id))
    }

    /** Relay ohne `support`: Die übrigen Schalter gelten, dieser ist gesperrt und wird am nächsten Tag still nachgeholt. */
    @Test
    fun relayWithoutSupportDefersOnlyThisSwitch() = runTest {
        val env = TestEnv(this)
        env.relay.noSupportNotices = true
        val (model, id) = subscribed(env)
        assertEquals(PushSwitches.DEFAULT_NEW.copy(supportMin = SupportThreshold.OFF), model.row(id).push)
        assertFalse(model.row(id).supportNoticesSupported)
        assertTrue(model.row(id).nodeNoticesSupported)
        assertEquals(DeferredSupport(env.clock.instant(), SupportThreshold.DUE), env.reopen().deferredSupport(id))
        assertNull(model.problem.value)

        val before = env.relay.calls.size
        retryAfter(model, env, Duration.ofHours(23))
        assertEquals("vor 24 h kein Aufruf", before, env.relay.calls.size)
        env.relay.noSupportNotices = false
        retryAfter(model, env, Duration.ofHours(24).plusSeconds(1))
        assertEquals(before + 1, env.relay.calls.size)
        assertEquals(PushSwitches.DEFAULT_NEW, env.relay.calls.last().switches)
        assertTrue(model.row(id).supportNoticesSupported)
        assertNull(env.reopen().deferredSupport(id))
    }

    /** Eine eigene Wahl ersetzt das Nachholen. */
    @Test
    fun ownChoiceReplacesTheDeferral() = runTest {
        val env = TestEnv(this)
        env.relay.noSupportNotices = true
        val (model, id) = subscribed(env)
        env.relay.noSupportNotices = false
        model.setPush(id, PushSwitches.DEFAULT_NEW)!!.join()
        runCurrent()
        assertEquals(PushSwitches.DEFAULT_NEW, model.row(id).push)
        assertNull(env.reopen().deferredSupport(id))
        retryAfter(model, env, Duration.ofHours(25))
        assertEquals("nichts mehr nachzuholen", 2, env.relay.calls.size)
    }

    @Test
    fun turningItOnAsksForNotifications() = runTest {
        val env = TestEnv(this)
        val cfg = testConfig("Produktion")
        env.seed(cfg, push = relayConfig(1))
        env.notifications.asks = 1
        val model = env.model()
        runCurrent()
        model.setPush(cfg.id, PushSwitches(false, false, false, false, supportMin = SupportThreshold.DUE))!!.join()
        runCurrent()
        assertEquals(Problem.NOTIFICATIONS_OFF, model.problem.value)
        assertTrue(env.relay.calls.isEmpty())
    }
}
