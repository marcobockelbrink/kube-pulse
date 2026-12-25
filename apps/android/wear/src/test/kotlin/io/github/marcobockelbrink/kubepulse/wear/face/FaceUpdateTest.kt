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
import io.github.marcobockelbrink.kubepulse.wear.faceLoads
import io.github.marcobockelbrink.kubepulse.wear.payload
import io.github.marcobockelbrink.kubepulse.wear.reports
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.awaitAll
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
import java.util.concurrent.atomic.AtomicInteger
import java.time.Instant

/** Wann das Zifferblatt neu geladen wird und was es dann bekommt. */
@OptIn(ExperimentalCoroutinesApi::class)
class FaceUpdateTest {
    private object NoPhone : PhoneLink {
        override suspend fun ack(epoch: UUID, seq: Long) = Unit
        override suspend fun need() = Unit
        override suspend fun latest(): Result<String?> = Result.success(null)
        override suspend fun open(id: UUID) = OpenResult.FAILED
        override suspend fun appMissing() = false
    }

    private val clock = TestClock()
    private val storage = MemoryStorage()
    private val epoch = UUID.randomUUID()
    private val prod = UUID.randomUUID()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)
    @Volatile private var reloads = 0
    @Volatile private var saved: String? = null
    @Volatile private var relay: suspend () -> Result<ClusterRelayState> = { reports(Light.GREEN, clock.now) }

    private fun memory() = FaceMemory({ saved }) { saved = it }
    private fun store() = WatchStore(storage, { relay() }, clock)
    private fun model(store: WatchStore = store(), memory: FaceMemory = memory()) =
        WearModel(store, NoPhone, { reloads++; faceLoads(store, memory, clock) }, clock, memory)
    private fun loader(
        store: WatchStore, memory: FaceMemory = memory(), reload: () -> Unit = {}, recheck: suspend () -> Unit = {}, nothing: suspend () -> Unit = {},
    ) = FaceLoader(store, clock, memory, scope, reload, recheck, nothing)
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
        assertEquals(FaceContent(WidgetLight.RED, 1), loader(store, memory).load(fetching = true).first().second)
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
            val loading = async { loader(store).load(fetching = true) }
            // Die Ablage arbeitet in echter Zeit: erst wenn der Relay gefragt ist, die gedachte Uhr weiterlaufen lassen.
            runBlocking { withTimeout(10_000) { while (!asked.isCompleted) { runCurrent(); delay(5) } } }
            assertEquals(FaceContent(WidgetLight.GREEN, 0), loading.await().first().second)
            assertEquals(7_000, currentTime)
        }
        go.complete(Unit)
        runBlocking {
            withTimeout(10_000) {
                while (loader(store).load(fetching = false).first().second != FaceContent(WidgetLight.RED, 1)) delay(5)
            }
        }
    }

    /** Ab Android 16 holt unser eigener Prozess die Daten: Der Empfänger bleibt so lange, sonst fröre das System ihn ein. */
    @Test
    fun listenerStaysUntilTheFaceIsDone() = runTest {
        var asked = 0
        val face = FaceUpdates(direct = true) { asked++ }
        val model = WearModel(store(), NoPhone, face::reload, clock, memory())
        val work = async { deliver(listOf(json(1, WidgetLight.RED)), model, face) {} }
        runBlocking { withTimeout(10_000) { while (asked == 0) { runCurrent(); delay(5) } } }
        runCurrent()
        assertFalse("noch nicht fertig", work.isCompleted)
        val service = face.opened()
        val slow = CompletableDeferred<Unit>()
        val slots = listOf(async { face.loading {} }, async { face.loading { slow.await() } })
        face.closed(service)
        runCurrent()
        assertFalse("der zweite Platz lädt noch", work.isCompleted)
        slow.complete(Unit)
        slots.awaitAll()
        work.await()
        assertEquals(1, asked)
    }

    /** Der Dienst lief schon für das System und endet jetzt: Das gilt nicht der Bitte, die danach kam. */
    @Test
    fun earlierServiceDoesNotEndTheWait() = runTest {
        val face = FaceUpdates(direct = true) {}
        val early = face.opened()
        face.reload()
        val wait = async { face.settle() }
        runCurrent()
        face.closed(early)
        runCurrent()
        assertFalse(wait.isCompleted)
        face.closed(face.opened())
        wait.await()
        assertEquals(0, currentTime)
    }

    /** Drei Wechsel binnen Sekunden verbrauchen nicht die Neuversuche des letzten Stands. */
    @Test
    fun quickChangesDoNotUseUpTheRetriesOfTheLastState() {
        val memory = memory()
        val at = Instant.parse("2026-12-25T12:00:00Z")
        fun ask(light: WidgetLight, problems: Int, second: Long) =
            memory.request(listOf(at to FaceContent(light, problems)), at.plusSeconds(second))
        assertTrue(ask(WidgetLight.RED, 1, 0))
        assertTrue(ask(WidgetLight.YELLOW, 1, 2))
        assertTrue(ask(WidgetLight.RED, 2, 4))
        // Der letzte Stand hat noch seine eigenen Neuversuche, danach ist Schluss.
        assertTrue(ask(WidgetLight.RED, 2, 40))
        assertTrue(ask(WidgetLight.RED, 2, 80))
        assertFalse(ask(WidgetLight.RED, 2, 120))
    }

    /** Bestellt ist nicht gezeigt: Lädt das Zifferblatt nicht, bittet die App nach 30 s noch einmal, aber nicht endlos. */
    @Test
    fun unansweredRequestIsRepeated() = runBlocking {
        val store = store()
        val memory = memory()
        val model = WearModel(store, NoPhone, { reloads++ }, clock, memory)
        model.received(json(1, WidgetLight.GREEN))
        assertNull("nur bestellt", saved)
        model.checkFace()
        clock.advance(29)
        model.checkFace()
        assertEquals(1, reloads)
        clock.advance(1)
        model.checkFace()
        assertEquals(2, reloads)
        // Kein Zifferblatt zeigt uns: Nach drei Bitten ohne Antwort zählt nur noch Neues.
        repeat(10) {
            clock.advance(61)
            model.checkFace()
        }
        assertEquals(3, reloads)
        model.received(json(2, WidgetLight.RED))
        assertEquals("Neues sofort", 4, reloads)
        repeat(5) {
            clock.advance(61)
            model.checkFace()
        }
        assertEquals(4, reloads)
        // Jemand legt uns auf das Zifferblatt: Das System lädt, danach wird wieder nachgefasst.
        assertFalse(loader(store, memory).load(fetching = false).isEmpty())
        model.received(json(3, WidgetLight.GREEN))
        clock.advance(30)
        model.checkFace()
        assertEquals(6, reloads)
        faceLoads(store, memory, clock)
        clock.advance(60)
        model.checkFace()
        assertEquals("bestätigt", 6, reloads)
    }

    /** Ein bestelltes Neuladen, das genau das Bestellte lädt, bestellt nicht noch einmal. */
    @Test
    fun requestedLoadDoesNotRequestAgain() = runBlocking {
        val store = store()
        val memory = memory()
        relay = { Result.failure(java.io.IOException()) }
        var fromLoader = 0
        val loader = loader(store, memory, { fromLoader++ })
        val model = WearModel(store, NoPhone, { reloads++ }, clock, memory)
        model.received(json(1, WidgetLight.GREEN))
        loader.load(fetching = false)
        model.received(json(2, WidgetLight.RED))
        repeat(2) { loader.load(fetching = false) }
        assertEquals(2, reloads)
        assertEquals(0, fromLoader)
    }

    /** Ohne Paket fragt das Zifferblatt das Handy, wartet aber nicht darauf. */
    @Test
    fun emptyFaceAsksThePhoneWithoutWaiting() = runBlocking {
        val asked = CompletableDeferred<Unit>()
        val loader = loader(store(), nothing = { asked.complete(Unit); CompletableDeferred<Unit>().await() })
        assertEquals(FaceContent(null, 0), withTimeout(5_000) { loader.load(fetching = true) }.single().second)
        withTimeout(5_000) { asked.await() }
        val store = store()
        store.accept(json(1, WidgetLight.GREEN))
        var again = 0
        loader(store, nothing = { again++ }).load(fetching = true)
        delay(50)
        assertEquals(0, again)
    }

    /** Ein Paket heißt „sieh nach“: Auch bei gleichem Inhalt fragt die Uhr den Relay und zeigt, was er sagt. */
    @Test
    fun payloadMakesTheWatchAskTheRelay() = runBlocking {
        relay = { reports(Light.GREEN, clock.now) }
        val store = store()
        val memory = memory()
        val model = model(store, memory)
        val face = FaceUpdates(direct = false) {}
        val loader = loader(store, memory, recheck = model::checkFace)
        val asked = AtomicInteger()
        relay = { asked.incrementAndGet(); reports(Light.GREEN, clock.now) }
        model.received(json(1, WidgetLight.RED))
        clock.advance(5)
        deliver(listOf(payload(epoch, 2, cluster(prod, "geheim", WidgetLight.RED, clock.now.minusSeconds(5), relay = ACCESS))), model, face, loader::refresh)
        assertEquals(1, asked.get())
        assertEquals(FaceContent(WidgetLight.GREEN, 0), memory.schedule?.first()?.second)
        deliver(emptyList(), model, face, loader::refresh)
        assertEquals(1, asked.get())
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

    /** Vor dem ersten Abschnitt zeigt das System den Standardwert, also schon Grau: Das frische Grün muss wieder hin. */
    @Test
    fun clockSetBackBeforeTheFirstSectionReloads() = runBlocking {
        val memory = memory()
        val store = store()
        val model = model(store, memory)
        model.received(json(1, WidgetLight.GREEN))
        clock.advance(1800)
        loader(store, memory).load(fetching = false)
        val before = reloads
        clock.advance(-1200)
        model.checkFace()
        assertEquals(before + 1, reloads)
        model.checkFace()
        assertEquals("nur einmal", before + 1, reloads)
    }

    /**
     * Das System lud nur einen Platz: Der andere zeigt noch das Alte, also einmal alle neu. Dabei laden beide dasselbe, und
     * damit ist Schluss. Auch wenn der Relay bei jeder Frage anders antwortete: Gefragt wird er höchstens einmal je Minute.
     */
    @Test
    fun oneSlotWithNewContentReloadsAllSlotsOnce() = runBlocking {
        val store = store()
        val memory = memory()
        store.accept(json(1, WidgetLight.GREEN))
        val asked = AtomicInteger()
        relay = { reports(if (asked.incrementAndGet() % 2 == 1) Light.RED else Light.GREEN, clock.now) }
        val requests = AtomicInteger()
        val loader = loader(store, memory, reload = { requests.incrementAndGet() })
        loader.load(fetching = false)
        assertEquals("vorher nichts bekannt: Es gibt keinen anderen Platz", 0, requests.get())
        for (round in 1..3) {
            clock.advance(61)
            requests.set(0)
            loader.load(fetching = true)
            assertEquals("Runde $round", 1, requests.get())
            var done = 0
            while (done < requests.get()) {
                check(done++ < 5) { "Schleife" }
                List(2) { async(Dispatchers.IO) { loader.load(fetching = true) } }.awaitAll()
            }
            assertEquals("Runde $round", 1, requests.get())
            assertEquals(round, asked.get())
        }
        clock.advance(61)
        requests.set(0)
        relay = { reports(Light.RED, clock.now) }
        List(2) { async(Dispatchers.IO) { loader.load(fetching = true) } }.awaitAll()
        assertEquals("gleicher Stand, nur länger gültig", 0, requests.get())
    }

    /** Kommt die Antwort nach den 7 s, erscheint sie trotzdem: einmal neu laden, ohne den Relay noch einmal zu fragen. */
    @Test
    fun lateAnswerReloadsTheFaceOnce() {
        for (late in listOf(Light.RED, Light.GREEN)) {
            storage.data = null
            saved = null
            reloads = 0
            val go = CompletableDeferred<Unit>()
            val asked = AtomicInteger()
            relay = { asked.incrementAndGet(); go.await(); reports(late, clock.now) }
            val store = store()
            val memory = memory()
            val model = model(store, memory)
            runBlocking { model.received(json(1, WidgetLight.GREEN)) }
            val checked = CompletableDeferred<Unit>()
            val checks = AtomicInteger()
            val loader = loader(store, memory, { reloads++ }, recheck = { model.checkFace(); checks.incrementAndGet(); checked.complete(Unit) })
            val before = reloads
            runTest {
                val loading = List(2) { async { loader.load(fetching = true) } }
                runBlocking { withTimeout(10_000) { while (asked.get() == 0) { runCurrent(); delay(5) } } }
                for (l in loading) assertEquals(FaceContent(WidgetLight.GREEN, 0), l.await().first().second)
                assertEquals(7_000, currentTime)
            }
            assertEquals(before, reloads)
            clock.advance(23)
            go.complete(Unit)
            runBlocking {
                withTimeout(10_000) { checked.await(); while (checks.get() < 2) delay(5) }
                val changed = late == Light.RED
                assertEquals("$late", before + if (changed) 1 else 0, reloads)
                // Das Neuladen selbst: dasselbe, keine neue Frage, kein weiteres Neuladen.
                assertEquals(if (changed) WidgetLight.RED else WidgetLight.GREEN, loader.load(fetching = true).first().second.light)
                assertEquals(before + if (changed) 1 else 0, reloads)
                assertEquals(1, asked.get())
            }
        }
    }

    /** Ablage gerade nicht lesbar: Das Bekannte bleibt stehen und wird weiter von selbst grau. */
    @Test
    fun unreadableStoreKeepsTheRememberedSchedule() = runBlocking {
        val store = store()
        store.accept(json(1, WidgetLight.RED))
        val known = loader(store).load(fetching = false)
        storage.locked = true
        clock.advance(60)
        val again = memory() // auch nach einem Neustart
        assertEquals(known, loader(store, again, { reloads++ }).load(fetching = true))
        assertEquals(WidgetLight.STALE, known.last().second.light)
        assertEquals(0, reloads)
        assertFalse(known.toString().contains("geheim"))
        saved = null
        assertEquals("nie etwas gezeigt", listOf(clock.now to FaceContent(null, 0)), loader(store).load(fetching = true))
    }

    /** Fehlen dem System Klassen für das Zifferblatt, ist das Paket trotzdem gespeichert und bestätigt. */
    @Test
    fun failingRequestStillAcknowledges() = runTest {
        for (error in listOf(NoClassDefFoundError("wear-sdk"), SecurityException("nein"))) {
            var acks = 0
            val phone = object : PhoneLink by NoPhone {
                override suspend fun ack(epoch: UUID, seq: Long) { acks++ }
            }
            val face = FaceUpdates(direct = true) { throw error }
            runBlocking { deliver(listOf(payload(UUID.randomUUID(), 1, cluster(prod, light = WidgetLight.RED))), WearModel(store(), phone, face::reload, clock), face) {} }
            assertEquals("$error", 1, acks)
            face.settle()
            assertEquals("wartet auf nichts", 0, currentTime)
        }
        val cancelled = FaceUpdates(direct = true) { throw CancellationException("Ende") }
        assertTrue(runCatching { cancelled.reload() }.exceptionOrNull() is CancellationException)
    }
}
