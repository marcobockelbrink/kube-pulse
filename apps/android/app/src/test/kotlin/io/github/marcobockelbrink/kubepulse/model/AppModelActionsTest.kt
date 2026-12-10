package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.store.StoreStatus
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import kotlin.time.Duration.Companion.seconds

/** Ziehen zum Aktualisieren und Zurücksetzen der Ablage (Oberflächen-Aktionen aus Task 10). */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AppModelActionsTest {
    @Test
    fun refreshReconnectsClustersWithoutPulseAtOnce() = runTest {
        val env = TestEnv(this)
        env.seed(testConfig("Produktion"))
        val model = env.model()
        runCurrent()
        model.onForeground()
        runCurrent()
        assertEquals(1, env.sourceOpens)

        val job = model.refresh()
        runCurrent()
        assertEquals("sofort neu verbunden, ohne Backoff", 2, env.sourceOpens)

        advanceTimeBy(5.seconds + 1.seconds)
        assertTrue("wartet höchstens 5 s auf einen Puls", job.isCompleted)
    }

    @Test
    fun refreshInDemoOpensNothing() = runTest {
        val env = TestEnv(this)
        env.seed(testConfig("Produktion"))
        val model = env.model()
        runCurrent()
        model.startDemo()
        model.onForeground()
        runCurrent()
        model.refresh().join()
        assertEquals(0, env.sourceOpens)
    }

    @Test
    fun resetOnlyWhenStoreUnavailable() = runTest {
        val env = TestEnv(this)
        env.seed(testConfig("Produktion"))
        val model = env.model()
        runCurrent()
        assertEquals(StoreStatus.OPEN, model.storeStatus.value)
        val wipes = env.wipes
        assertNull(model.resetStore())
        runCurrent()
        assertEquals(wipes, env.wipes)
        assertEquals(1, model.clusters.value.size)
    }
}
