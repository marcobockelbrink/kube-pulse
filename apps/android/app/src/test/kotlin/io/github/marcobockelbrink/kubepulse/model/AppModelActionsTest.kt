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

    /** Lässt sich ein neuer Name nicht speichern (z. B. Speicher voll), gibt es einen Hinweis, und der alte Name bleibt. */
    @Test
    fun renameThatCannotBeSavedIsReported() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        env.seed(a)
        val model = env.model()
        runCurrent()
        model.rename(a.id, "Prod")?.join()
        env.sealer.failSeal = true
        model.rename(a.id, "Live")?.join()
        runCurrent()
        assertEquals("Umbenennen: nicht still", Problem.STORE_WRITE, model.problem.value)
        assertEquals("alter Name bleibt", "Prod", model.clusters.value.single().record.config.name)
        model.clearProblem()
        model.restoreOriginalName(a.id)?.join()
        runCurrent()
        assertEquals("Wiederherstellen: nicht still", Problem.STORE_WRITE, model.problem.value)
        assertEquals("alter Name bleibt", "Prod", model.clusters.value.single().record.config.name)
        env.sealer.failSeal = false
        assertEquals("auch nach dem Neustart", "Prod", env.reopen().records().single().config.name)
    }

    /** „Originalname wiederherstellen“ darf keinen doppelten Namen erzeugen (PR #112). */
    @Test
    fun restoreOriginalNameRefusesNameOfAnotherCluster() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        val b = testConfig("Staging")
        env.seed(a)
        env.seed(b)
        val model = env.model()
        runCurrent()
        model.rename(a.id, "Prod")?.join()
        model.rename(b.id, "Produktion")?.join()
        var error: io.github.marcobockelbrink.kubepulse.core.ClusterRenameException? = null
        model.restoreOriginalName(a.id) { error = it }?.join()
        runCurrent()
        val dup = error as? io.github.marcobockelbrink.kubepulse.core.ClusterRenameException.Duplicate
        assertEquals("Hinweis nennt den anderen Cluster", b.id, dup?.cluster?.id)
        val names = model.clusters.value.associate { it.record.config.id to it.record.config.name }
        assertEquals("Name bleibt unverändert", "Prod", names[a.id])
        assertEquals("Produktion", names[b.id])
    }
}
