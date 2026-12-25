package io.github.marcobockelbrink.kubepulse.wear.face

import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.watch.FaceContent
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStore
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.wear.ACCESS
import io.github.marcobockelbrink.kubepulse.wear.MemoryStorage
import io.github.marcobockelbrink.kubepulse.wear.OpenResult
import io.github.marcobockelbrink.kubepulse.wear.PhoneLink
import io.github.marcobockelbrink.kubepulse.wear.TestClock
import io.github.marcobockelbrink.kubepulse.wear.WearModel
import io.github.marcobockelbrink.kubepulse.wear.cluster
import io.github.marcobockelbrink.kubepulse.wear.deliver
import io.github.marcobockelbrink.kubepulse.wear.payload
import io.github.marcobockelbrink.kubepulse.wear.reports
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.delay
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.test.currentTime
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.withTimeout
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.UUID

/** Wann das Zifferblatt neu geladen wird und was es dann bekommt. */
@OptIn(ExperimentalCoroutinesApi::class)
class FaceUpdateTest {
    private object NoPhone : PhoneLink {
        override suspend fun ack(epoch: UUID, seq: Long) = Unit
        override suspend fun need() = Unit
        override suspend fun latest(): Result<String?> = Result.success(null)
        override suspend fun open(id: UUID) = OpenResult.FAILED
    }

    private val clock = TestClock()
    private val storage = MemoryStorage()
    private val epoch = UUID.randomUUID()
    private val prod = UUID.randomUUID()
    private var reloads = 0
    @Volatile private var saved: String? = null
    @Volatile private var relay: suspend () -> Result<ClusterRelayState> = { reports(Light.GREEN, clock.now) }

    private fun memory() = FaceMemory({ saved }) { saved = it }
    private fun store() = WatchStore(storage, { relay() }, clock)
    private fun model(store: WatchStore = store(), memory: FaceMemory = memory()) = WearModel(store, NoPhone, { reloads++ }, clock, memory)
    private fun json(seq: Long, light: WidgetLight) = payload(epoch, seq, cluster(prod, "geheim", light, clock.now, relay = ACCESS))

    /** Nach einem Neustart weiß die App noch, was das Zifferblatt zeigt und bis wann. */
    @Test
    fun coldStartDoesNotReloadTheSameFace() = runBlocking {
        model().received(json(1, WidgetLight.GREEN))
        assertEquals(1, reloads)
        model().refresh()
        assertEquals("nichts Neues zu sehen", 1, reloads)
        clock.advance(20 * 60)
        model().refresh()
        assertEquals("gilt jetzt 20 min länger", 2, reloads)
        relay = { reports(Light.RED, clock.now) }
        clock.advance(61)
        model().refresh()
        assertEquals("andere Farbe", 3, reloads)
    }

    /** Das Zifferblatt ist von selbst grau geworden: Ein neues Grün muss dort hin, auch nach einem Neustart. */
    @Test
    fun coldStartKnowsThatTheFaceTurnedGrey() = runBlocking {
        model().received(json(1, WidgetLight.GREEN))
        clock.advance(2 * 3600)
        model().received(json(2, WidgetLight.GREEN))
        assertEquals(2, reloads)
    }

    @Test
    fun damagedMemoryOnlyCostsOneReload() = runBlocking {
        for (bad in listOf("", "quatsch", "2025-12-23T14:26:40Z GREEN", "x GREEN 0", "2025-12-23T14:26:40Z LILA 0")) {
            saved = bad
            assertNull(bad, memory().schedule)
        }
        model().received(json(1, WidgetLight.GREEN))
        assertEquals(1, reloads)
    }

    @Test
    fun memoryHoldsNoNames() = runBlocking {
        model().received(json(1, WidgetLight.RED))
        val text = checkNotNull(saved)
        assertFalse(text, text.contains("geheim") || text.contains(prod.toString()) || text.contains("relay"))
        assertEquals(FaceContent(WidgetLight.RED, 1), memory().schedule?.first()?.second)
    }

    /** Lud das System das Zifferblatt selbst neu, steht dort schon Rot; wird es danach grün, muss die App neu laden. */
    @Test
    fun appKnowsWhatTheFaceLoadedItself() = runBlocking {
        val store = store()
        val memory = memory()
        val model = model(store, memory)
        relay = { Result.failure(java.io.IOException()) }
        model.received(json(1, WidgetLight.GREEN))
        clock.advance(61)
        relay = { reports(Light.RED, clock.now) }
        assertEquals(FaceContent(WidgetLight.RED, 1), loadFace(store, clock, memory, fetching = true).first().second)
        relay = { reports(Light.GREEN, clock.now) }
        clock.advance(61)
        model.refresh()
        assertEquals(2, reloads)
    }

    /** Höchstens 7 s: Dann steht das Bekannte da. Die Antwort kommt trotzdem in die Ablage und ist beim nächsten Laden da. */
    @Test
    fun faceWaitsSevenSecondsAndTheLateAnswerIsKept() {
        val go = CompletableDeferred<Unit>()
        val asked = CompletableDeferred<Unit>()
        relay = { asked.complete(Unit); go.await(); reports(Light.RED, clock.now) }
        val store = store()
        runBlocking { store.accept(json(1, WidgetLight.GREEN)) }
        runTest {
            val loading = async { loadFace(store, clock, memory(), fetching = true) }
            // Die Ablage arbeitet in echter Zeit: erst wenn der Relay gefragt ist, die gedachte Uhr weiterlaufen lassen.
            runBlocking { withTimeout(10_000) { while (!asked.isCompleted) { runCurrent(); delay(5) } } }
            assertEquals(FaceContent(WidgetLight.GREEN, 0), loading.await().first().second)
            assertEquals(7_000, currentTime)
        }
        go.complete(Unit)
        runBlocking {
            withTimeout(10_000) {
                while (loadFace(store, clock, memory(), fetching = false).first().second != FaceContent(WidgetLight.RED, 1)) delay(5)
            }
        }
    }

    /** Ab Android 16 holt unser eigener Prozess die Daten: Der Empfänger bleibt so lange, sonst fröre das System ihn ein. */
    @Test
    fun listenerStaysUntilTheFaceIsDone() = runTest {
        var asked = 0
        val face = FaceUpdates(direct = true) { asked++ }
        val model = WearModel(store(), NoPhone, face::reload, clock, memory())
        val work = async { deliver(listOf(json(1, WidgetLight.RED)), model, face) }
        runBlocking { withTimeout(10_000) { while (asked == 0) { runCurrent(); delay(5) } } }
        runCurrent()
        assertFalse("noch nicht fertig", work.isCompleted)
        face.finished()
        work.await()
        assertEquals(1, asked)
    }

    @Test
    fun waitingForTheFaceEnds() = runTest {
        val face = FaceUpdates(direct = true) {}
        face.settle()
        assertEquals("nichts bestellt", 0, currentTime)
        face.reload()
        face.settle()
        assertTrue("$currentTime", currentTime in 7_001..15_000)
        // Vor Android 16 holt das System die Daten und hält den Prozess selbst.
        val before = currentTime
        val old = FaceUpdates(direct = false) {}
        old.reload()
        old.settle()
        assertEquals(before, currentTime)
    }
}
