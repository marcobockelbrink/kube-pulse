package io.github.marcobockelbrink.kubepulse.core.watch

import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.oidc.TestClock
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushException
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetCluster
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetRelayReading
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.async
import kotlinx.coroutines.cancelAndJoin
import kotlinx.coroutines.launch
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import kotlinx.coroutines.withTimeoutOrNull
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.IOException
import java.security.ProviderException
import java.time.Instant
import java.util.Base64
import java.util.UUID
import java.util.concurrent.CopyOnWriteArrayList

internal const val PROD_RELAY = "00112233445566778899aabbccddeeff"
internal const val LAB_RELAY = "ffeeddccbbaa99887766554433221100"

internal fun watchAccess(relayId: String, key: Byte = 1) =
    WatchRelayAccess("https://relay.example.org", relayId, "0123456789abcdef0123456789abcdef", ByteArray(32) { key })

internal fun WatchCluster.shown(relay: WidgetRelayReading?) =
    WidgetCluster(id, name, reading, relay)

/** Ablage der Uhr; dieselben Fälle wie `WatchStoreTests.swift`, soweit es dort nicht um zwei Prozesse geht. */
class WatchStoreTest {
    private class MemoryStorage : WatchStorage {
        @Volatile var data: ByteArray? = null
        @Volatile var locked = false
        @Volatile var readOnly = false
        /** Fehler, die nicht zum Vertrag gehören, etwa ein beschäftigter Keystore. */
        @Volatile var broken: RuntimeException? = null
        val text get() = data?.decodeToString().orEmpty()

        override fun read(): ByteArray? = broken?.let { throw it } ?: if (locked) throw IOException("locked") else data
        override fun write(data: ByteArray) {
            broken?.let { throw it }
            if (locked || readOnly) throw IOException("locked")
            this.data = data
        }
    }

    /** Relay-Attrappe: merkt sich die gefragten Kennungen. */
    private class FakeRelay(@Volatile var answer: suspend (WatchRelayAccess) -> Result<ClusterRelayState>) {
        val asked = CopyOnWriteArrayList<String>()
        fun count(id: String) = asked.count { it == id }
        suspend fun state(a: WatchRelayAccess): Result<ClusterRelayState> {
            asked += a.clusterId
            return answer(a)
        }
    }

    private val clock = TestClock(Instant.ofEpochSecond(1_766_500_000))
    private val storage = MemoryStorage()
    private val epoch = UUID.randomUUID()
    private val prod = UUID.randomUUID()
    private val lab = UUID.randomUUID()
    private val faults = listOf(WatchFault("api", "stürzt ab"))

    private fun test(block: suspend CoroutineScope.() -> Unit) = runBlocking { withTimeout(20_000, block) }

    private fun make(relay: FakeRelay) = WatchStore(storage, relay::state, clock)

    private fun state(light: Light?, at: Instant = clock.now, updating: Boolean = false) =
        Result.success(ClusterRelayState(sleep = null, lastReport = at, signedOff = null, status = light, updating = updating))

    private fun failing(e: PushError) = FakeRelay { Result.failure(PushException(e)) }

    /** Relay, der jetzt diese Farbe meldet. */
    private fun reporting(light: Light) = FakeRelay { state(light) }

    private fun cluster(
        id: UUID = prod, name: String = "prod-1", light: WidgetLight = WidgetLight.YELLOW, at: Instant = clock.now,
        faults: List<WatchFault> = emptyList(), more: Int = 0, relay: WatchRelayAccess? = null,
    ) = WatchCluster(id, name, WidgetReading(light, at), faults, more, at, null, relay)

    private fun packed(seq: Long, vararg clusters: WatchCluster, epoch: UUID = this.epoch, demo: Boolean = false) =
        WatchPayload(epoch, seq, demo, clusters.toList()).toJson()

    private suspend fun WatchStore.load() = content(fetching = true).clusters

    private fun List<Pair<WatchCluster, WidgetCluster>>.ids() = map { it.first.id }
    private fun List<Pair<WatchCluster, WidgetCluster>>.light(id: UUID) = firstOrNull { it.first.id == id }?.second?.status(clock.now)?.light

    @Test
    fun acceptReplacesAndDeletes() = test {
        val store = make(reporting(Light.RED))
        assertEquals(WatchContent.Source.NOTHING, store.content(fetching = true).source)
        val labor = cluster(lab, "labor", WidgetLight.GREEN, relay = watchAccess(LAB_RELAY))
        val ack = store.accept(packed(1, cluster(faults = faults, relay = watchAccess(PROD_RELAY, key = 7)), labor))
        assertEquals(Accepted(epoch, 1, isNew = true), ack)
        val both = store.load()
        assertEquals(listOf(prod, lab), both.ids())
        assertEquals(WidgetLight.RED, both.light(lab))

        store.accept(packed(2, labor))
        assertEquals(listOf(lab), store.load().ids())
        assertTrue(storage.text.contains("labor"))
        val key = Base64.getEncoder().encodeToString(ByteArray(32) { 7 })
        for (gone in listOf(prod.toString(), "prod-1", "stürzt ab", PROD_RELAY, key)) assertFalse(gone, storage.text.contains(gone))

        // Leere Liste: alles weg, auch die Ablesungen; die Bestätigung nennt das neue Paket.
        assertEquals(Accepted(epoch, 3, isNew = true), store.accept(packed(3)))
        assertFalse(storage.text.contains(lab.toString()))
        assertEquals(WatchContent(WatchContent.Source.PHONE, emptyList()), store.content(fetching = false))
    }

    @Test
    fun olderSeqIsIgnored() = test {
        val store = make(failing(PushError.OFFLINE))
        store.accept(packed(5, cluster(prod)))
        for (seq in listOf(4L, 5L)) {
            assertEquals(Accepted(epoch, 5, isNew = false), store.accept(packed(seq, cluster(lab))))
            assertEquals(listOf(prod), store.load().ids())
        }
    }

    @Test
    fun newEpochReplacesEverything() = test {
        val relay = reporting(Light.RED)
        val store = make(relay)
        val new = UUID.randomUUID()
        val kept = cluster(lab, "labor", WidgetLight.GREEN, relay = watchAccess(LAB_RELAY))
        store.accept(packed(9, cluster(prod), kept))
        assertEquals(WidgetLight.RED, store.load().light(lab))
        relay.answer = { Result.failure(PushException(PushError.OFFLINE)) }
        assertEquals(Accepted(new, 1, isNew = true), store.accept(packed(1, kept, epoch = new)))
        val rows = store.load()
        assertEquals(listOf(lab), rows.ids())
        assertEquals("auch die Ablesungen der alten Installation sind weg", WidgetLight.GREEN, rows.light(lab))
    }

    /** Während der Abfrage kommt ein Paket ohne den Cluster: Es wartet nicht auf das Netz, und die Antwort zählt nicht mehr. */
    @Test
    fun fetchDuringAcceptIsDropped() = test {
        val started = CompletableDeferred<Unit>()
        val go = CompletableDeferred<Unit>()
        val store = make(FakeRelay {
            started.complete(Unit)
            go.await()
            state(Light.RED)
        })
        val stays = cluster(lab, "labor", WidgetLight.GREEN)
        store.accept(packed(1, cluster(relay = watchAccess(PROD_RELAY)), stays))
        val loading = async { store.load() }
        started.await()
        store.accept(packed(2, stays))
        go.complete(Unit)
        assertEquals(listOf(lab), loading.await().ids())
        assertTrue(storage.text.contains(lab.toString()))
        assertFalse(storage.text.contains(prod.toString()))
    }

    /** Neuer Schlüssel während der Abfrage: Die Antwort gehört zum alten Zugang. */
    @Test
    fun answerForAnOldKeyIsDropped() = test {
        val started = CompletableDeferred<Unit>()
        val go = CompletableDeferred<Unit>()
        val old = watchAccess(PROD_RELAY, key = 1)
        val relay = FakeRelay {
            if (it == old) {
                started.complete(Unit)
                go.await()
                Result.failure(PushException(PushError.UNAUTHORIZED))
            } else {
                state(Light.RED)
            }
        }
        val store = make(relay)
        store.accept(packed(1, cluster(relay = old)))
        val loading = async { store.load() }
        started.await()
        store.accept(packed(2, cluster(relay = watchAccess(PROD_RELAY, key = 2))))
        go.complete(Unit)
        loading.await()
        assertEquals("das 401 zum alten Schlüssel sperrt den neuen nicht", WidgetLight.RED, store.load().light(prod))
    }

    /** Neue Installation oder Demo während der Abfrage: Die Antwort gehört zum vorigen Paket. */
    @Test
    fun answerForAnOldPayloadIsDropped() = test {
        for (demo in listOf(false, true)) {
            val started = CompletableDeferred<Unit>()
            val go = CompletableDeferred<Unit>()
            val store = make(FakeRelay {
                started.complete(Unit)
                go.await()
                state(Light.RED)
            })
            val old = UUID.randomUUID()
            val same = cluster(light = WidgetLight.GREEN, relay = watchAccess(PROD_RELAY))
            store.accept(packed(1, same, epoch = old))
            val loading = async { store.load() }
            started.await()
            store.accept(packed(2, same, epoch = if (demo) old else UUID.randomUUID(), demo = demo))
            go.complete(Unit)
            assertEquals(WidgetLight.GREEN, loading.await().light(prod))
            assertFalse("$demo", storage.text.contains("\"asked\""))
        }
    }

    /** Das Zifferblatt wartet nur kurz auf den Relay: Bricht es ab, kommt die Antwort trotzdem in die Ablage. */
    @Test
    fun cancelledLoadKeepsTheAnswer() = test {
        val started = CompletableDeferred<Unit>()
        val go = CompletableDeferred<Unit>()
        val relay = FakeRelay {
            started.complete(Unit)
            go.await()
            state(Light.RED)
        }
        val store = make(relay)
        store.accept(packed(1, cluster(light = WidgetLight.GREEN, relay = watchAccess(PROD_RELAY))))
        val face = launch { store.load() }
        started.await()
        face.cancelAndJoin()
        val app = async { store.load() }
        assertNull("wartet auf die laufende Abfrage", withTimeoutOrNull(200) { app.join() })
        go.complete(Unit)
        assertEquals(WidgetLight.RED, app.await().light(prod))
        assertEquals(1, relay.asked.size)
    }

    @Test
    fun greenDeletesFaults() = test {
        for ((healthy, updating) in listOf(Light.GREEN to false, Light.YELLOW to true)) {
            val relay = failing(PushError.OFFLINE)
            val store = make(relay)
            val epoch = UUID.randomUUID()
            val sent = cluster(faults = faults, more = 2, relay = watchAccess(PROD_RELAY))
            store.accept(packed(1, sent, epoch = epoch))
            assertEquals(faults, store.load().single().first.faults)

            clock.advance(61)
            relay.answer = { state(healthy, updating = updating) }
            val ok = store.load().single().first
            assertEquals(emptyList<WatchFault>(), ok.faults)
            assertEquals(0, ok.moreFaults)
            assertFalse(storage.text.contains("stürzt ab"))

            clock.advance(61)
            relay.answer = { state(Light.YELLOW) }
            val again = store.load()
            assertEquals(WidgetLight.YELLOW, again.light(prod))
            assertEquals(emptyList<WatchFault>(), again.single().first.faults)

            // Dasselbe Paket noch einmal: Die Texte gehören weiter zum alten Gelb.
            store.accept(packed(2, sent, epoch = epoch))
            assertFalse(storage.text.contains("stürzt ab"))
            assertEquals(emptyList<WatchFault>(), store.load().single().first.faults)
            // Neue Fehler nach dem Grün gelten.
            store.accept(packed(3, cluster(faults = faults, relay = watchAccess(PROD_RELAY)), epoch = epoch))
            assertEquals(faults, store.load().single().first.faults)
        }
    }

    /** Ein Grün, das der Cluster vor den Fehlern meldete, löscht sie nicht. */
    @Test
    fun olderGreenKeepsFaults() = test {
        val before = clock.now.minusSeconds(300)
        val store = make(FakeRelay { state(Light.GREEN, before) })
        store.accept(packed(1, cluster(faults = faults, relay = watchAccess(PROD_RELAY))))
        clock.advance(1)
        val rows = store.load()
        assertEquals(WidgetLight.YELLOW, rows.light(prod))
        assertEquals(faults, rows.single().first.faults)
    }

    @Test
    fun unknownVersionKeepsOldData() = test {
        val store = make(failing(PushError.OFFLINE))
        store.accept(packed(1, cluster()))
        val other = packed(1, epoch = UUID.randomUUID()).replace("\"version\":1", "\"version\":2")
        for (bad in listOf(other, "quatsch")) assertNull(store.accept(bad))
        assertEquals(listOf(prod), store.load().ids())
    }

    @Test
    fun unauthorizedFallsBackToPhone() = test {
        val relay = reporting(Light.RED)
        val store = make(relay)
        suspend fun send(seq: Long, key: Byte) = store.accept(
            packed(seq, cluster(relay = watchAccess(PROD_RELAY, key)), cluster(lab, "labor", relay = watchAccess(LAB_RELAY))),
        )
        send(1, key = 1)
        assertEquals(WidgetLight.RED, store.load().light(prod))
        clock.advance(61)
        relay.answer = { if (it.clusterId == PROD_RELAY) Result.failure(PushException(PushError.UNAUTHORIZED)) else state(Light.GREEN) }
        val rows = store.load()
        assertEquals("der Stand vom Handy, nicht das alte Rot des Relays", WidgetLight.YELLOW, rows.light(prod))
        assertEquals("der andere Cluster wird trotzdem gelesen", WidgetLight.GREEN, rows.light(lab))
        assertEquals(2, relay.count(PROD_RELAY))

        // Ein neues Paket mit demselben Schlüssel oder ein Neustart ändert nichts.
        clock.advance(1800)
        send(2, key = 1)
        store.load()
        clock.advance(1799)
        store.load()
        make(relay).load()
        assertEquals(2, relay.count(PROD_RELAY))
        clock.advance(1)
        store.load()
        assertEquals("nach einer Stunde wieder", 3, relay.count(PROD_RELAY))
        send(3, key = 2)
        store.load()
        assertEquals("neuer Schlüssel sofort", 4, relay.count(PROD_RELAY))
    }

    @Test
    fun rateLimitPauses() = test {
        val relay = FakeRelay { if (it.clusterId == PROD_RELAY) Result.failure(PushException(PushError.RATE_LIMITED)) else state(Light.GREEN) }
        val store = make(relay)
        store.accept(packed(1, cluster(relay = watchAccess(PROD_RELAY)), cluster(lab, relay = watchAccess(LAB_RELAY))))
        store.load()
        clock.advance(599)
        assertEquals("der letzte Stand bleibt", WidgetLight.YELLOW, store.load().light(prod))
        make(relay).load() // auch nach einem Neustart
        assertEquals(1, relay.count(PROD_RELAY))
        assertEquals("der andere Cluster macht keine Pause", 2, relay.count(LAB_RELAY))
        clock.advance(1)
        store.load()
        assertEquals(2, relay.count(PROD_RELAY))
    }

    /** Uhr zurückgestellt: Keine Pause dauert deshalb länger. */
    @Test
    fun pausesEndWhenTheClockIsSetBack() = test {
        for (e in listOf(PushError.RATE_LIMITED, PushError.UNAUTHORIZED, PushError.OFFLINE)) {
            val relay = failing(e)
            val store = make(relay)
            store.accept(packed(1, cluster(relay = watchAccess(PROD_RELAY)), epoch = UUID.randomUUID()))
            store.load()
            clock.advance(-7200)
            store.load()
            assertEquals(e.name, 2, relay.asked.size)
        }
    }

    @Test
    fun offlineBecomesGrey() = test {
        val store = make(failing(PushError.OFFLINE))
        store.accept(packed(1, cluster(light = WidgetLight.GREEN, relay = watchAccess(PROD_RELAY))))
        clock.advance(3600)
        assertEquals(WidgetLight.GREEN, store.load().light(prod))
        clock.advance(1)
        assertEquals(WidgetLight.STALE, store.load().light(prod))
    }

    /** In der Pause nach einer Abfrage bringt das Handy die neue Farbe mit: Sie gilt sofort, ohne den Relay zu fragen. */
    @Test
    fun payloadColourCountsDuringThePause() = test {
        for ((old, new, shown) in listOf(Triple(Light.GREEN, Light.RED, WidgetLight.RED), Triple(Light.RED, Light.GREEN, WidgetLight.GREEN))) {
            storage.data = null
            val before = clock.now.minusSeconds(120)
            val relay = FakeRelay { state(old, before) }
            val store = make(relay)
            fun packet(seq: Long, light: WidgetLight, at: Instant) = packed(
                seq, WatchCluster(prod, "prod", WidgetReading(light, at), emptyList(), 0, null, null, watchAccess(PROD_RELAY)),
            )
            store.accept(packet(1, WidgetLight.of(old), before))
            assertEquals(WidgetLight.of(old), store.load().light(prod))
            clock.now = clock.now.plusSeconds(30)
            val reported = clock.now.minusSeconds(2)
            store.accept(packet(2, shown, reported))
            val content = store.content(fetching = true)
            assertEquals("$new", shown, content.clusters.light(prod))
            val face = faceSchedule(content, clock.now)
            assertEquals(FaceContent(shown, if (shown == WidgetLight.RED) 1 else 0), face.first().second)
            assertEquals("wird von selbst grau", reported.plusSeconds(3601) to FaceContent(WidgetLight.STALE, 0), face.last())
            assertEquals("keine zweite Abfrage", 1, relay.count(PROD_RELAY))
            clock.now = clock.now.plusSeconds(300)
        }
    }

    @Test
    fun reuseWithin60s() = test {
        val relay = reporting(Light.GREEN)
        val store = make(relay)
        store.accept(packed(1, cluster(relay = watchAccess(PROD_RELAY))))
        listOf(async { store.load() }, async { store.load() }).forEach { it.await() }
        clock.advance(59)
        assertEquals("auch nach einem Neustart", WidgetLight.GREEN, make(relay).load().light(prod))
        assertEquals(1, relay.asked.size)
        clock.advance(1)
        store.load()
        assertEquals(2, relay.asked.size)
    }

    /** Lässt sich nichts ablegen, fragt die Uhr trotzdem höchstens einmal je Minute und zeigt das Bekannte. */
    @Test
    fun failedWriteDoesNotHammerTheRelay() = test {
        val relay = reporting(Light.RED)
        val store = make(relay)
        store.accept(packed(1, cluster(relay = watchAccess(PROD_RELAY))))
        storage.readOnly = true
        repeat(3) { assertEquals(WidgetLight.YELLOW, store.load().light(prod)) }
        assertEquals(1, relay.asked.size)
        storage.readOnly = false
        clock.advance(60)
        assertEquals(WidgetLight.RED, store.load().light(prod))
    }

    /** Eine Abfrage, die wirft statt ein Ergebnis zu liefern, zählt als gescheitert und blockiert die nächste nicht. */
    @Test
    fun throwingFetchCountsAsFailed() = test {
        for (e in listOf(IllegalArgumentException("x"), CancellationException("x"))) {
            val relay = FakeRelay { throw e }
            val store = make(relay)
            store.accept(packed(1, cluster(relay = watchAccess(PROD_RELAY)), epoch = UUID.randomUUID()))
            assertEquals(WidgetLight.YELLOW, store.load().light(prod))
            clock.advance(60)
            relay.answer = { state(Light.RED) }
            assertEquals(WidgetLight.RED, store.load().light(prod))
        }
    }

    /** Uhr zurückgestellt: Eine Antwort aus der Zukunft verdeckt den Stand vom Handy nicht und wird neu geholt. */
    @Test
    fun answerFromTheFutureIsIgnored() = test {
        val relay = reporting(Light.RED)
        val store = make(relay)
        store.accept(packed(1, cluster(light = WidgetLight.GREEN, at = clock.now.minusSeconds(7200), relay = watchAccess(PROD_RELAY))))
        store.load()
        clock.advance(-7200)
        relay.answer = { Result.failure(PushException(PushError.OFFLINE)) }
        assertEquals(WidgetLight.GREEN, store.load().light(prod))
        assertEquals(2, relay.asked.size)
    }

    /** Die Uhr ging vor, als der Cluster grün war: Diese Zeit löscht keine späteren Fehler und verdrängt kein späteres Grün. */
    @Test
    fun greenFromTheFutureDoesNotBlockLaterGreen() = test {
        val relay = reporting(Light.GREEN)
        val store = make(relay)
        suspend fun send(seq: Long) = store.accept(packed(seq, cluster(faults = faults, relay = watchAccess(PROD_RELAY))))
        send(1)
        clock.advance(7200)
        store.load()
        clock.advance(-7100)
        send(2)
        assertEquals(faults, store.content(fetching = false).clusters.single().first.faults)
        clock.advance(61)
        assertEquals(emptyList<WatchFault>(), store.load().single().first.faults)
        assertFalse(storage.text.contains("stürzt ab"))
    }

    /** Demo an und aus, danach dasselbe Paket mit den alten Texten: Das Grün davor gilt weiter. */
    @Test
    fun demoKeepsSettledFaultsSettled() = test {
        val relay = reporting(Light.GREEN)
        val store = make(relay)
        val sent = cluster(faults = faults, relay = watchAccess(PROD_RELAY))
        store.accept(packed(1, sent))
        clock.advance(61)
        store.load()
        val example = UUID.randomUUID()
        store.accept(packed(2, cluster(example, faults = faults), demo = true))
        val shown = store.load()
        assertEquals(listOf(example), shown.ids())
        assertEquals(faults, shown.single().first.faults)
        clock.advance(61)
        relay.answer = { state(Light.YELLOW) }
        store.accept(packed(3, sent))
        val back = store.load()
        assertEquals(WidgetLight.YELLOW, back.light(prod))
        assertEquals(emptyList<WatchFault>(), back.single().first.faults)
    }

    @Test
    fun demoKeepsThePauseAfter401() = test {
        val relay = failing(PushError.UNAUTHORIZED)
        val store = make(relay)
        val sent = cluster(relay = watchAccess(PROD_RELAY))
        store.accept(packed(1, sent))
        store.load()
        store.accept(packed(2, demo = true))
        store.load()
        store.accept(packed(3, sent))
        clock.advance(3599)
        store.load()
        assertEquals(1, relay.asked.size)
    }

    @Test
    fun demoNeverAsksRelay() = test {
        val relay = reporting(Light.RED)
        val store = make(relay)
        store.accept(packed(1, cluster(light = WidgetLight.GREEN, relay = watchAccess(PROD_RELAY)), demo = true))
        val content = store.content(fetching = true)
        assertEquals(WatchContent.Source.DEMO, content.source)
        assertEquals(WidgetLight.GREEN, content.clusters.light(prod))
        assertEquals(emptyList<String>(), relay.asked)
    }

    @Test
    fun newKeyKeepsSettledFaultsSettled() = test {
        val relay = reporting(Light.GREEN)
        val store = make(relay)
        val start = clock.now
        suspend fun send(seq: Long, key: Byte) =
            store.accept(packed(seq, cluster(at = start, faults = faults, relay = watchAccess(PROD_RELAY, key))))
        send(1, key = 1)
        clock.advance(61)
        store.load()
        relay.answer = { state(Light.YELLOW) }
        send(2, key = 2)
        assertEquals("die Antwort zum alten Schlüssel gilt nicht mehr", WidgetLight.YELLOW, store.content(fetching = false).clusters.light(prod))
        val rows = store.load()
        assertEquals("neuer Schlüssel fragt sofort", 2, relay.asked.size)
        assertEquals(WidgetLight.YELLOW, rows.light(prod))
        assertEquals(emptyList<WatchFault>(), rows.single().first.faults)
    }

    /** Der Relay kennt die Farbe nach einem Neustart erst wieder mit der nächsten Meldung. */
    @Test
    fun relayWithoutColourKeepsRed() = test {
        val relay = reporting(Light.RED)
        val store = make(relay)
        val start = clock.now
        store.accept(packed(1, cluster(light = WidgetLight.GREEN, relay = watchAccess(PROD_RELAY))))
        store.load()
        clock.advance(61)
        relay.answer = { state(null, start) }
        assertEquals(WidgetLight.RED, store.load().light(prod))
    }

    @Test
    fun ioErrorIsUnreadableNotNothing() = test {
        val relay = reporting(Light.RED)
        val store = make(relay)
        store.accept(packed(1, cluster(relay = watchAccess(PROD_RELAY))))
        storage.locked = true
        assertEquals(WatchContent(WatchContent.Source.UNREADABLE, emptyList()), store.content(fetching = true))
        assertEquals(emptyList<String>(), relay.asked)
        // Nicht gespeichert heißt nicht bestätigt; `null` stünde für ein unbrauchbares Paket.
        try {
            store.accept(packed(2))
            fail("muss werfen")
        } catch (_: IOException) {
        }
        storage.locked = false
        assertEquals(listOf(prod), store.load().ids())
        // Dauerhaft Unlesbares zählt wie nichts: Dann schickt das Handy es neu.
        storage.data = "quatsch".toByteArray()
        assertEquals(WatchContent.Source.NOTHING, store.content(fetching = true).source)
        assertEquals(Accepted(epoch, 1, isNew = true), store.accept(packed(1, cluster())))
    }

    /** Der Keystore wirft auch `RuntimeException`: Das ist „gerade nicht lesbar“, kein Absturz. */
    @Test
    fun runtimeErrorOfTheStorageIsAnIOError() = test {
        val relay = reporting(Light.RED)
        val store = make(relay)
        store.accept(packed(1, cluster(relay = watchAccess(PROD_RELAY))))
        storage.broken = ProviderException("busy")
        assertEquals(WatchContent.Source.UNREADABLE, store.content(fetching = true).source)
        try {
            store.accept(packed(2))
            fail("muss werfen")
        } catch (_: IOException) {
        }
        storage.broken = null
        assertEquals(WidgetLight.RED, store.load().light(prod))
    }

    /** Dasselbe, während eine Abfrage läuft: Ein Fehler dort beendete sonst den ganzen Prozess. */
    @Test
    fun runtimeErrorDuringAFetchDoesNotCrash() = test {
        val uncaught = CopyOnWriteArrayList<Throwable>()
        val before = Thread.getDefaultUncaughtExceptionHandler()
        Thread.setDefaultUncaughtExceptionHandler { _, e -> uncaught += e }
        try {
            val relay = FakeRelay {
                storage.broken = ProviderException("busy")
                state(Light.RED)
            }
            val store = make(relay)
            store.accept(packed(1, cluster(relay = watchAccess(PROD_RELAY))))
            assertEquals(WatchContent.Source.UNREADABLE, store.content(fetching = true).source)
            assertEquals(emptyList<Throwable>(), uncaught)
            storage.broken = null
            clock.advance(60)
            relay.answer = { state(Light.RED) }
            assertEquals("die nächste Abfrage läuft wieder", WidgetLight.RED, store.load().light(prod))
        } finally {
            Thread.setDefaultUncaughtExceptionHandler(before)
        }
    }

    /** Beschädigte Antworten des Relays kosten nur eine neue Abfrage, nie das Paket vom Handy. */
    @Test
    fun damagedNotesKeepThePayload() = test {
        val relay = reporting(Light.RED)
        make(relay).run {
            accept(packed(1, cluster(relay = watchAccess(PROD_RELAY))))
            load()
        }
        val stored = storage.text
        val asked = "\"asked\":\"${clock.now}\""
        assertTrue(stored.contains(asked))
        for (damaged in listOf(
            stored.replace(asked, "\"asked\":\"+1000000000-12-31T23:59:59Z\""),
            stored.replace(asked, "\"asked\":7"),
            stored.replace("\"notes\":{", "\"notes\":[],\"alt\":{"),
            stored.replace("\"notes\":{", "\"alt\":{"),
        )) {
            storage.data = damaged.toByteArray()
            val content = make(relay).content(fetching = false)
            assertEquals(damaged, WatchContent.Source.PHONE, content.source)
            assertEquals(damaged, WidgetLight.YELLOW, content.clusters.light(prod))
            faceSchedule(content, clock.now)
            assertEquals(WidgetLight.RED, make(relay).load().light(prod))
        }
    }

    /** Unmögliche Zeiten, die schon in der Datei stehen: Das Zifferblatt rechnet nie mit ihnen. */
    @Test
    fun implausibleStoredTimesAreNeverUsed() = test {
        val relay = reporting(Light.RED)
        val start = clock.now
        val store = make(relay)
        store.accept(packed(1, cluster(at = start.minusSeconds(9), relay = watchAccess(PROD_RELAY))))
        store.load()
        val stored = storage.text
        val extreme = "+1000000000-12-31T23:59:59Z"
        storage.data = stored.replace("$start", extreme).toByteArray()
        val content = make(relay).content(fetching = false)
        assertEquals(WidgetLight.YELLOW, content.clusters.light(prod))
        assertEquals(WidgetLight.YELLOW, faceSchedule(content, start).first().second.light)
        storage.data = stored.replace("${start.minusSeconds(9)}", extreme).toByteArray()
        assertEquals("das Handy schickt es neu", WatchContent.Source.NOTHING, make(relay).content(fetching = false).source)
    }
}
