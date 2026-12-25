package io.github.marcobockelbrink.kubepulse.wear

import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushException
import io.github.marcobockelbrink.kubepulse.core.watch.WatchContent
import io.github.marcobockelbrink.kubepulse.core.watch.WatchRelayAccess
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStore
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.wear.face.FaceMemory
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Runnable
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.UUID
import java.util.concurrent.CopyOnWriteArrayList
import java.util.concurrent.LinkedBlockingQueue
import java.util.concurrent.TimeUnit
import kotlin.coroutines.CoroutineContext

/** Dieselben Fälle wie `WatchModelTests` auf iOS, soweit es dort nicht um die Keychain geht. */
class WearModelTest {
    private class FakePhone : PhoneLink {
        val sent = CopyOnWriteArrayList<String>()
        @Volatile var latest: String? = null
        @Volatile var result = OpenResult.SHOWN
        @Volatile var onAck: () -> Unit = {}
        @Volatile var ackGate: CompletableDeferred<Unit>? = null
        val opened = CopyOnWriteArrayList<UUID>()

        override suspend fun ack(epoch: UUID, seq: Long) {
            onAck()
            ackGate?.await()
            sent += "ack $epoch $seq"
        }
        override suspend fun need() { sent += "need" }
        /** Eigene Antwort auf das Nachsehen, sonst [latest]. */
        @Volatile var lookup: (suspend () -> Result<String?>)? = null
        @Volatile var lookups = 0
        override suspend fun latest(): Result<String?> {
            lookups++
            return lookup?.invoke() ?: Result.success(latest)
        }
        override suspend fun open(id: UUID): OpenResult = result.also { opened += id }
        @Volatile var missing = false
        override suspend fun appMissing() = missing
    }

    private val clock = TestClock()
    private val storage = MemoryStorage()
    private val phone = FakePhone()
    private val epoch = UUID.randomUUID()
    private val prod = UUID.randomUUID()
    @Volatile private var faceReloads = 0
    @Volatile private var relay: suspend (WatchRelayAccess) -> Result<ClusterRelayState> = { Result.failure(PushException(PushError.OFFLINE)) }

    private fun make(store: WatchStore = WatchStore(storage, { relay(it) }, clock)): WearModel {
        val memory = FaceMemory()
        return WearModel(store, phone, { faceReloads++; faceLoads(store, memory, clock) }, clock, memory)
    }

    private fun test(block: suspend CoroutineScope.() -> Unit) = runBlocking { withTimeout(20_000, block) }

    private fun WearModel.light() = content.value?.clusters?.firstOrNull()?.second?.status(clock.now)?.light

    @Test
    fun savesBeforeAcknowledging() = test {
        val model = make()
        var savedAtAck = false
        phone.onAck = { savedAtAck = storage.text.contains(epoch.toString()) }
        model.received(payload(epoch, 4, cluster(prod)))
        assertEquals(listOf("ack $epoch 4"), phone.sent)
        assertTrue("erst speichern", savedAtAck)
        assertEquals(listOf(prod), model.content.value?.clusters?.map { it.first.id })
        // Dasselbe noch einmal: Das Handy hat die Bestätigung nicht gesehen.
        model.received(payload(epoch, 4, cluster(prod)))
        assertEquals(List(2) { "ack $epoch 4" }, phone.sent)
    }

    @Test
    fun unknownVersionIsNotAcknowledged() = test {
        val model = make()
        model.received(payload(epoch, 1, cluster(prod)))
        phone.sent.clear()
        model.received(payload(UUID.randomUUID(), 1).replace("\"version\":1", "\"version\":2"))
        model.received("quatsch")
        assertEquals(emptyList<String>(), phone.sent)
        assertEquals(listOf(prod), model.content.value?.clusters?.map { it.first.id })
    }

    @Test
    fun lockedStoreNeitherAsksNorAcknowledges() = test {
        val model = make()
        storage.locked = true
        model.opened()
        model.refresh()
        model.received(payload(epoch, 1))
        assertEquals(emptyList<String>(), phone.sent)
        assertEquals(WatchContent.Source.UNREADABLE, model.content.value?.source)
        assertEquals("das Zifferblatt könnte auch nichts lesen", 0, faceReloads)
    }

    @Test
    fun emptyStoreAsksPhoneOncePerOpening() = test {
        val model = make()
        model.opened()
        model.refresh()
        assertEquals(listOf("need"), phone.sent)
        assertEquals(WatchContent.Source.NOTHING, model.content.value?.source)
        // Keine Schleife: weder beim Neuladen jede Minute noch bei schnellem Auf und Zu.
        clock.advance(300)
        model.refresh()
        model.opened()
        model.refresh()
        model.opened()
        model.refresh()
        assertEquals(listOf("need", "need"), phone.sent)
        // „Alles abgewählt“ ist eine Antwort, kein leerer Speicher.
        model.received(payload(epoch, 1))
        clock.advance(300)
        model.opened()
        model.refresh()
        assertEquals(listOf("need", "need", "ack $epoch 1"), phone.sent)
        assertEquals(WatchContent.Source.PHONE, model.content.value?.source)
    }

    /** Vor dem ersten Entsperren kam ein Paket: Es liegt noch in der Data Layer und wird beim Öffnen nachgeholt. */
    @Test
    fun rereadsItemMissedBeforeUnlock() = test {
        val model = make()
        val json = payload(epoch, 4, cluster(prod))
        phone.latest = json
        storage.locked = true
        model.received(json)
        model.opened()
        model.refresh()
        assertEquals(emptyList<String>(), phone.sent)
        storage.locked = false
        // Auch ohne erneutes Öffnen, sobald die Ablage lesbar ist.
        model.refresh()
        assertEquals(listOf("ack $epoch 4"), phone.sent)
        assertEquals(listOf(prod), model.content.value?.clusters?.map { it.first.id })
        model.refresh()
        assertEquals("nur einmal je Öffnen", 1, phone.sent.size)
    }

    /** „Nichts da“ genügt einmal je Öffnen; nur was nicht zu erfahren war, wird noch einmal gefragt. */
    @Test
    fun looksAgainOnlyAfterAFailedLookup() = test {
        val model = make()
        phone.lookup = { Result.failure(java.io.IOException("timeout")) }
        model.opened()
        model.refresh()
        model.refresh()
        assertEquals(2, phone.lookups)
        phone.lookup = null
        model.refresh()
        model.refresh()
        assertEquals(3, phone.lookups)
        model.opened()
        model.refresh()
        assertEquals(4, phone.lookups)
    }

    /** Die App ist offen, das Nachsehen fand nichts, und erst das nächste Paket ließ sich nicht ablegen: Auch das wird nachgeholt. */
    @Test
    fun rereadsAPayloadThatCouldNotBeSavedWhileOpen() = test {
        val model = make()
        model.opened()
        model.refresh()
        phone.sent.clear()
        val json = payload(epoch, 4, cluster(prod))
        phone.latest = json
        storage.locked = true
        model.received(json)
        assertEquals(emptyList<String>(), phone.sent)
        storage.locked = false
        model.refresh()
        model.refresh()
        assertEquals(listOf("ack $epoch 4"), phone.sent)
        assertEquals(listOf(prod), model.content.value?.clusters?.map { it.first.id })
    }

    /** Ein Paket ging nicht, ein anderes danach schon: Das erste liegt noch in der Data Layer und wird trotzdem nachgeholt. */
    @Test
    fun anotherSavedPayloadDoesNotForgetTheFailedOne() = test {
        val model = make()
        val missed = payload(epoch, 5, cluster(prod))
        phone.latest = missed
        storage.locked = true
        model.received(missed)
        storage.locked = false
        model.received(payload(epoch, 4))
        model.refresh()
        assertEquals(listOf("ack $epoch 4", "ack $epoch 5"), phone.sent)
        assertEquals(listOf(prod), model.content.value?.clusters?.map { it.first.id })
        model.refresh()
        assertEquals("höchstens einmal nachsehen", 1, phone.lookups)
    }

    /** Das Neuladen kann den Prozess beenden (Bibliothek ab Android 16): Bis dahin muss die Bestätigung schon hinaus sein. */
    @Test
    fun acknowledgesBeforeAskingForTheFace() = test {
        val order = CopyOnWriteArrayList<String>()
        phone.onAck = { order += "ack" }
        val model = WearModel(WatchStore(storage, { relay(it) }, clock), phone, { order += "face" }, clock)
        model.received(payload(epoch, 1, cluster(prod)))
        assertEquals(listOf("ack", "face"), order)
    }

    /** Hängen die Play-Dienste, ist die Bestätigung unterwegs, und das Zifferblatt kommt trotzdem gleich. */
    @Test
    fun slowAcknowledgementDoesNotDelayTheFace() = test {
        val model = make()
        val gate = CompletableDeferred<Unit>()
        phone.ackGate = gate
        val receiving = launch { model.received(payload(epoch, 1, cluster(prod))) }
        withTimeout(5_000) { while (faceReloads == 0) delay(10) }
        assertTrue("wartet noch auf die Bestätigung", receiving.isActive)
        gate.complete(Unit)
        receiving.join()
        assertEquals(listOf("ack $epoch 1"), phone.sent)
    }

    /** Das Zifferblatt fand nichts: verpasstes Paket holen, sonst einmal bitten; höchstens einmal je Stunde. */
    @Test
    fun emptyFaceAsksThePhoneOncePerHour() = test {
        val model = make()
        repeat(3) { model.faceFoundNothing() }
        assertEquals(listOf("need"), phone.sent)
        assertEquals(1, phone.lookups)
        clock.advance(3599)
        model.faceFoundNothing()
        assertEquals(1, phone.lookups)
        clock.advance(1)
        phone.latest = payload(epoch, 3, cluster(prod))
        model.faceFoundNothing()
        assertEquals("gefunden: keine Bitte", listOf("need", "ack $epoch 3"), phone.sent)
        assertEquals(1, faceReloads)
    }

    @Test
    fun saysWhenThePhoneAppIsTooOld() = test {
        val model = make()
        phone.missing = true
        model.opened()
        model.refresh()
        assertTrue(model.phoneOutdated.value)
        model.received(payload(epoch, 1))
        model.refresh()
        assertEquals("es kam etwas an", false, model.phoneOutdated.value)
    }

    /** Hängen die Play-Dienste, kommen Farbe und neue Pakete trotzdem sofort beim Relay an. */
    @Test
    fun hangingDataLayerDoesNotDelayTheRelay() = test {
        relay = { reports(Light.RED, clock.now) }
        phone.lookup = { CompletableDeferred<Result<String?>>().await() }
        make().received(payload(epoch, 1, cluster(prod, light = WidgetLight.GREEN, relay = ACCESS)))
        val model = make()
        model.opened()
        val running = launch { model.keepFresh() }
        withTimeout(5_000) { model.content.first { model.light() == WidgetLight.RED } }
        val other = WatchRelayAccess(ACCESS.url, "ffeeddccbbaa99887766554433221100", ACCESS.deviceId, ACCESS.readKey)
        model.received(payload(epoch, 2, cluster(prod, light = WidgetLight.GREEN, relay = other)))
        withTimeout(5_000) { model.content.first { model.light() == WidgetLight.RED } }
        running.cancelAndJoin()
    }

    /** Führt aus, was der Test freigibt: So bleibt ein Laden genau zwischen Ablage und Anzeige stehen. */
    private class HeldDispatcher : CoroutineDispatcher() {
        private val waiting = LinkedBlockingQueue<Runnable>()
        override fun dispatch(context: CoroutineContext, block: Runnable) { waiting += block }
        fun step() = checkNotNull(waiting.poll(10, TimeUnit.SECONDS)) { "nichts zu tun" }.run()
    }

    /** An jeder Stelle, an der das Laden warten kann, kommt das neue Paket einmal dazwischen. */
    @Test
    fun loadStartedBeforeAPayloadNeverOverwritesIt() = test {
        val model = make()
        for (pause in 0..6) {
            model.received(payload(epoch, 2L * pause + 1, cluster(prod, light = WidgetLight.GREEN)))
            val held = HeldDispatcher()
            val loading = CoroutineScope(held).launch { model.refresh() } // kein Kind des Tests: ein Fehler ließe ihn sonst hängen
            repeat(pause) { if (loading.isActive) held.step() }
            val receiving = launch(Dispatchers.Default) { model.received(payload(epoch, 2L * pause + 2, cluster(prod, light = WidgetLight.RED))) }
            while (!storage.text.contains("RED")) delay(1)
            while (loading.isActive) held.step()
            receiving.join()
            assertEquals("Pause $pause", WidgetLight.RED, model.light())
        }
    }

    @Test
    fun phoneDataShowsBeforeTheRelayAnswers() = test {
        val go = CompletableDeferred<Unit>()
        relay = { go.await(); reports(Light.RED, clock.now) }
        val model = make()
        model.received(payload(epoch, 1, cluster(prod, light = WidgetLight.GREEN, relay = ACCESS)))
        assertEquals(WidgetLight.GREEN, model.light())
        val again = make()
        val loading = launch { again.refresh() }
        again.content.first { it != null }
        assertEquals("auch nach einem Neustart sofort", WidgetLight.GREEN, again.light())
        go.complete(Unit)
        loading.join()
        assertEquals(WidgetLight.RED, again.light())
    }

    /** Solange die App offen ist, fragt sie nach einem neuen Paket gleich den Relay und nicht erst nach einer Minute. */
    @Test
    fun openAppAsksTheRelayRightAfterANewPayload() = test {
        relay = { reports(Light.RED, clock.now) }
        val model = make()
        model.opened()
        val running = launch { model.keepFresh() }
        model.content.first { it != null }
        model.received(payload(epoch, 1, cluster(prod, light = WidgetLight.GREEN, relay = ACCESS)))
        model.content.first { it?.clusters?.firstOrNull()?.second?.status(clock.now)?.light == WidgetLight.RED }
        running.cancelAndJoin()
    }

    /** Neu geladen wird, wenn sich zeigt, was auf dem Zifferblatt steht, oder es viel länger gilt; nie im Minutentakt. */
    @Test
    fun faceReloadsOnlyWhenNeeded() = test {
        val model = make()
        suspend fun send(seq: Long, light: WidgetLight, name: String = "prod-1", demo: Boolean = false) =
            model.received(payload(epoch, seq, cluster(prod, name, light, clock.now, relay = ACCESS), demo = demo))
        send(1, WidgetLight.GREEN)
        assertEquals("neues Paket", 1, faceReloads)
        send(2, WidgetLight.GREEN, "umbenannt")
        for (seq in 3L..6L) {
            clock.advance(280)
            send(seq, WidgetLight.GREEN)
        }
        assertEquals("Name und Zeit stehen nicht darauf", 1, faceReloads)
        clock.advance(80)
        send(7, WidgetLight.GREEN)
        assertEquals("20 min länger gültig", 2, faceReloads)
        relay = { reports(Light.RED, clock.now) }
        clock.advance(61)
        model.refresh()
        assertEquals("neue Farbe vom Relay", 3, faceReloads)
        clock.advance(61)
        model.refresh()
        assertEquals(3, faceReloads)
        send(8, WidgetLight.RED, demo = true)
        assertEquals("die Demo räumt das Zifferblatt", 4, faceReloads)
    }

    /** Abgebrochen, als schon gespeichert war: Beim zweiten Mal ist das Paket nicht mehr neu, das Zifferblatt aber noch alt. */
    @Test
    fun cancelledPayloadStillReloadsTheFace() = test {
        val store = WatchStore(storage, { relay(it) }, clock)
        val model = make(store)
        model.received(payload(epoch, 1, cluster(prod, light = WidgetLight.RED)))
        val before = faceReloads
        val empty = payload(epoch, 2)
        store.accept(empty) // wie ein Abbruch gleich nach dem Schreiben
        model.received(empty)
        assertEquals(before + 1, faceReloads)
        assertEquals("ack $epoch 2", phone.sent.last())
        // Auch wenn der Prozess danach neu beginnt und das Neue nie von selbst abläuft.
        val again = make()
        again.refresh()
        assertEquals(before + 2, faceReloads)
        again.refresh()
        assertEquals(before + 2, faceReloads)
    }

    @Test
    fun opensThroughThePhone() = test {
        val model = make()
        for (r in OpenResult.entries) {
            phone.result = r
            assertEquals(r, model.open(prod))
        }
        assertEquals(List(3) { prod }, phone.opened)
        assertNull(model.content.value)
    }
}
