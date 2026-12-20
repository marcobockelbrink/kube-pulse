package io.github.marcobockelbrink.kubepulse.model

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Test
import java.util.concurrent.CountDownLatch
import java.util.concurrent.Executors
import java.util.concurrent.TimeUnit

/** Das Modell (Ablage-Pfad, OkHttp/TLS, Keystore-Hüllen) entsteht nie auf dem aufrufenden (Main-)Thread. */
@OptIn(ExperimentalCoroutinesApi::class)
class ModelHostTest {
    @Test
    fun buildsOffTheCallerAndQueuesActionsInOrder() = runTest {
        val pool = Executors.newSingleThreadExecutor { Thread(it, "io-test") }
        val io = pool.asCoroutineDispatcher()
        val caller = Thread.currentThread()
        val gate = CountDownLatch(1)
        var builtOn: Thread? = null
        // Name beim Bauen festhalten: Im Debug-Modus von kotlinx.coroutines (Tests mit -ea) hängt der Thread
        // vorübergehend " @coroutine#N" an; später gelesen, wackelte der Vergleich unter Last.
        var builtOnName: String? = null
        val host = ModelHost(backgroundScope, io) {
            check(gate.await(5, TimeUnit.SECONDS)) { "nie freigegeben" }
            builtOn = Thread.currentThread()
            builtOnName = Thread.currentThread().name.substringBefore(" @")
            "model"
        }
        assertNull("noch nicht gebaut", host.value.value)

        val calls = mutableListOf<String>()
        host.whenReady { calls += "foreground:$it" }
        host.whenReady { calls += "background:$it" }
        assertEquals(emptyList<String>(), calls)

        gate.countDown()
        host.value.filterNotNull().first()
        testScheduler.advanceUntilIdle()
        assertNotEquals(caller, builtOn)
        assertEquals("io-test", builtOnName)
        assertEquals(listOf("foreground:model", "background:model"), calls)

        host.whenReady { calls += "now:$it" } // fertig: sofort
        assertEquals("now:model", calls.last())
        pool.shutdown()
    }
}
