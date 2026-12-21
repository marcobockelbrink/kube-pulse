package io.github.marcobockelbrink.kubepulse.core.eventlog

import io.github.marcobockelbrink.kubepulse.core.Light
import kotlinx.coroutines.asCoroutineDispatcher
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.io.IOException
import java.time.Duration
import java.time.Instant
import java.util.UUID
import java.util.concurrent.Executors

class EventLogTest {
    private val t0 = Instant.ofEpochSecond(1_800_000_000)
    private val a = UUID.fromString("00000000-0000-0000-0000-00000000000a")
    private val b = UUID.fromString("00000000-0000-0000-0000-00000000000b")

    private class MemoryStore(var stored: List<LogEntry> = emptyList(), var failLoad: Throwable? = null) : EventLogStore {
        var saves = 0
        var loads = 0
        override fun load(): List<LogEntry> {
            loads++
            failLoad?.let { throw it }
            return stored
        }

        override fun save(entries: List<LogEntry>) {
            saves++
            stored = entries
        }
    }

    private fun color(id: String, cluster: UUID, time: Instant) =
        LogEntry(id, cluster, time, LogKind.COLOR_CHANGE, Light.GREEN, Light.RED)

    private fun history(vararg ids: Pair<String, Instant>, node: Boolean = false) = AgentHistory(
        // Farben wechseln je Ereignis, damit nichts als Replika-Dublette zusammenfällt
        events = ids.mapIndexed { i, (id, t) ->
            if (node) AgentEvent(id, t, null, null, emptyList(), AgentNodeChange("lost", "n-$id", ""))
            else if (i % 2 == 0) AgentEvent(id, t, Light.GREEN, Light.RED, emptyList(), null)
            else AgentEvent(id, t, Light.RED, Light.GREEN, emptyList(), null)
        },
        recordingSince = null, coveredSince = null, truncatedBefore = null,
    )

    @Test
    fun recordKeepsNewestFirst() = runBlocking {
        var now = t0
        val log = EventLog(MemoryStore(), now = { now })
        log.record(LogKind.CLUSTER_ADDED, a)
        now = now.plusSeconds(10)
        log.record(LogKind.DEVICE_ENROLLED, a)
        now = now.plusSeconds(10)
        log.record(LogKind.CONNECTION_LOST, a)
        assertEquals(
            listOf(LogKind.CONNECTION_LOST, LogKind.DEVICE_ENROLLED, LogKind.CLUSTER_ADDED),
            log.entries(a).map { it.kind },
        )
        assertEquals(3, log.entries(null).size)
        assertTrue(log.entries(b).isEmpty())
    }

    @Test
    fun recordTwiceInARowIsOneEntryAndAgentKindsAreIgnored() = runBlocking {
        val store = MemoryStore()
        val log = EventLog(store, now = { t0 })
        log.record(LogKind.CONNECTION_LOST, a)
        log.record(LogKind.CONNECTION_LOST, a)
        log.record(LogKind.COLOR_CHANGE, a)
        log.record(LogKind.NODE_LOST, a)
        log.record(LogKind.HISTORY_GAP, a)
        log.record(LogKind.AGENT_HISTORY_START, a)
        assertEquals(listOf(LogKind.CONNECTION_LOST), log.entries(a).map { it.kind })
        assertEquals(1, store.saves)
    }

    @Test
    fun appEntriesCappedAt100PerCluster() = runBlocking {
        var now = t0
        val log = EventLog(MemoryStore(), now = { now })
        repeat(130) {
            now = now.plusSeconds(1)
            log.record(if (it % 2 == 0) LogKind.CONNECTION_LOST else LogKind.CONNECTION_RESTORED, a)
        }
        log.record(LogKind.CLUSTER_ADDED, b)
        assertEquals(100, log.entries(a).size)
        assertEquals(1, log.entries(b).size)
        // die neuesten bleiben
        assertEquals(now.minusSeconds(0), log.entries(a).first().time)
    }

    @Test
    fun colorChangesCappedAt200() = runBlocking {
        val log = EventLog(MemoryStore(), now = { t0 })
        val events = (0 until 150).map { "%04x".format(it) to t0.minusSeconds(40_000L - it * 100) }
        log.merge(a, history(*events.toTypedArray()))
        // zweite Antwort: weitere 150, alternierende Farben vermeiden Zusammenführen nicht nötig (andere Zeit > 120 s)
        val more = (150 until 300).map { "%04x".format(it) to t0.minusSeconds(40_000L - it * 100) }
        log.merge(a, history(*more.toTypedArray()))
        val entries = log.entries(a).filter { it.kind == LogKind.COLOR_CHANGE }
        assertEquals(200, entries.size)
        assertEquals("%04x".format(299), entries.first().id)
    }

    @Test
    fun nodeEntriesCappedAt100AndDoNotEvictColorChanges() = runBlocking {
        val log = EventLog(MemoryStore(), now = { t0 })
        log.merge(a, history("aaaa" to t0.minusSeconds(5000), "bbbb" to t0.minusSeconds(4000)))
        val nodes = (0 until 130).map { "%04x".format(0x1000 + it) to t0.minusSeconds(3000L - it * 10) }
        log.merge(a, history(*nodes.take(100).toTypedArray(), node = true))
        log.merge(a, history(*nodes.drop(100).toTypedArray(), node = true))
        val all = log.entries(a)
        assertEquals(100, all.count { it.kind.isNode })
        assertEquals(2, all.count { it.kind == LogKind.COLOR_CHANGE })
        // die ältesten Knoten-Einträge fallen heraus
        assertFalse(all.any { it.id == "1000" })
    }

    @Test
    fun olderThan7DaysDropped() = runBlocking {
        val cutoff = t0.minus(Duration.ofDays(7))
        val store = MemoryStore(
            listOf(color("keep", a, cutoff), color("drop", a, cutoff.minusSeconds(1))),
        )
        val log = EventLog(store, now = { t0 })
        assertEquals(listOf("keep"), log.entries(a).map { it.id })
        log.record(LogKind.CLUSTER_ADDED, a)
        assertEquals(setOf("keep"), store.stored.filter { it.kind == LogKind.COLOR_CHANGE }.map { it.id }.toSet())
    }

    @Test
    fun removeClusterKeepsOnlyClusterRemoved() = runBlocking {
        val store = MemoryStore()
        val log = EventLog(store, now = { t0 })
        log.record(LogKind.CLUSTER_ADDED, a)
        log.record(LogKind.CLUSTER_ADDED, b)
        log.merge(a, history("aaaa" to t0.minusSeconds(100)))
        log.removeCluster(a)
        log.record(LogKind.CLUSTER_REMOVED, a)
        assertEquals(listOf(LogKind.CLUSTER_REMOVED), log.entries(a).map { it.kind })
        assertEquals(listOf(LogKind.CLUSTER_ADDED), log.entries(b).map { it.kind })
    }

    @Test
    fun wipeEmptiesStore() = runBlocking {
        val store = MemoryStore()
        val log = EventLog(store, now = { t0 })
        log.record(LogKind.CLUSTER_ADDED, a)
        log.wipe()
        assertTrue(store.stored.isEmpty())
        assertTrue(log.entries(null).isEmpty())
    }

    @Test
    fun wipeWritesEvenWhenTheStoreWasUnreadable() = runBlocking {
        val store = MemoryStore(failLoad = IOException("locked"))
        val log = EventLog(store, now = { t0 })
        log.wipe()
        assertEquals(1, store.saves)
        store.failLoad = null
        assertTrue(log.entries(null).isEmpty())
    }

    @Test
    fun neverSavesBeforeLoad() = runBlocking {
        val store = MemoryStore(stored = listOf(color("old", a, t0.minusSeconds(60))), failLoad = IOException("locked"))
        val log = EventLog(store, now = { t0 })
        assertTrue(log.entries(a).isEmpty())
        try {
            log.record(LogKind.CLUSTER_ADDED, a)
            fail("sollte den Lesefehler weitergeben")
        } catch (_: IOException) {
        }
        try {
            log.merge(a, history("aaaa" to t0.minusSeconds(10)))
            fail("sollte den Lesefehler weitergeben")
        } catch (_: IOException) {
        }
        assertEquals(0, store.saves)
        // später lesbar: der alte Bestand ist noch da, nichts wurde überschrieben
        store.failLoad = null
        log.record(LogKind.CLUSTER_ADDED, a)
        assertEquals(setOf("old"), store.stored.filter { it.kind == LogKind.COLOR_CHANGE }.map { it.id }.toSet())
    }

    @Test
    fun corruptStoreStartsEmpty() = runBlocking {
        val store = MemoryStore(failLoad = CorruptEventLogException("kaputt"))
        val log = EventLog(store, now = { t0 })
        assertTrue(log.entries(null).isEmpty())
        log.record(LogKind.CLUSTER_ADDED, a)
        assertEquals(1, store.saves)
    }

    @Test
    fun saveFailureIsRetriedOnNextCall() = runBlocking {
        var fail = true
        val saved = mutableListOf<List<LogEntry>>()
        val store = object : EventLogStore {
            override fun load() = emptyList<LogEntry>()
            override fun save(entries: List<LogEntry>) {
                if (fail) throw IOException("voll")
                saved += entries
            }
        }
        val log = EventLog(store, now = { t0 })
        try {
            log.record(LogKind.CLUSTER_ADDED, a)
            fail("sollte den Speicherfehler weitergeben")
        } catch (_: IOException) {
        }
        fail = false
        // gleiche Antwort ohne Änderung: schreibt trotzdem, weil das letzte Speichern fehlschlug
        log.merge(a, history())
        assertEquals(1, saved.size)
        assertEquals(LogKind.CLUSTER_ADDED, saved.single().single().kind)
    }

    @Test
    fun cleanRemovesControlFormatAndBidiAndCollapsesSpace() {
        assertEquals("badname", EventLog.clean("bad\u202ename"))
        assertEquals("ab", EventLog.clean("a\nb"))
        assertEquals("a b c", EventLog.clean("  a \u00a0 b\u2003\u3000c  "))
        assertEquals("", EventLog.clean("\u200b\u061c\ufeff\u2060"))
        assertEquals("–", EventLog.cleanName("\u200b"))
        assertEquals("xy", EventLog.clean("x\u0378\ue000\udb40\udc41y"))
        assertEquals("xy", EventLog.clean("x\ud800y")) // einzelnes Surrogat
    }

    @Test
    fun cleanCapsByCodePointsNotUtf16Units() {
        assertEquals(253, EventLog.clean("😀".repeat(300)).codePointCount(0, EventLog.clean("😀".repeat(300)).length))
        assertEquals("ab", EventLog.clean("abc", max = 2))
        assertEquals("a", EventLog.clean("a b", max = 2)) // ein Leerzeichen passt nur mit dem nächsten Zeichen hinein
    }

    @Test
    fun cleanReadsAtMostFourTimesTheLimit() {
        var read = 0
        val scalars = generateSequence { 0x200b }.onEach { read++ }
        assertEquals("", EventLog.clean(scalars = scalars, max = 10))
        assertEquals(40, read)
    }

    @Test
    fun reasonsDropPlusNamesAndCountTheRest() {
        val r = EventLog.reasons(
            notReadyNodes = listOf("n1", "+5", "\u200b"),
            crashingPods = listOf(CrashingPod("ns", "web", 3), CrashingPod("ns", "neg", -1)),
            stuckPods = listOf(StuckPod("ns", "x", "Back[Off]")),
            podsCrashing = 5,
            podsStuck = 2,
        )
        assertEquals(listOf("n1", "ns/web (3×)", "ns/neg (0×)", "ns/x [BackOff]", "+4"), r)
    }

    @Test
    fun stuckPartsSplitsOnlyPods() {
        assertEquals("ns/p" to "ImagePullBackOff", EventLog.stuckParts("ns/p [ImagePullBackOff]"))
        assertEquals(null, EventLog.stuckParts("a [b]")) // Node ohne /
        assertEquals(null, EventLog.stuckParts("ns/p (2×)"))
    }

    @Test
    fun kindsHaveTheEighteenWireNamesOfIos() {
        assertEquals(18, LogKind.entries.size)
        assertEquals(LogKind.NODE_REMOVED_AUTOSCALER, LogKind.fromWire("nodeRemovedAutoscaler"))
        assertEquals(null, LogKind.fromWire("bogus"))
        assertTrue(LogKind.AGENT_HISTORY_START.isAgent)
        assertTrue(LogKind.NODE_JOINED.isAgent && LogKind.NODE_JOINED.isNode)
        assertFalse(LogKind.HISTORY_GAP.isAgent)
        assertFalse(LogKind.CONNECTION_LOST.isAgent)
    }

    @Test
    fun newestAgentChangeIgnoresNodesAndMarker() = runBlocking {
        val log = EventLog(MemoryStore(), now = { t0 })
        assertEquals(null, log.newestAgentChange(a))
        log.merge(a, history("aaaa" to t0.minusSeconds(900), "bbbb" to t0.minusSeconds(800)))
        log.merge(a, history("1111" to t0.minusSeconds(10), node = true))
        assertEquals(t0.minusSeconds(800), log.newestAgentChange(a))
        assertEquals(null, log.newestAgentChange(b))
    }

    @Test
    fun fromGreyIsDroppedLikeUnknown() = runBlocking {
        val log = EventLog(MemoryStore(), now = { t0 })
        log.merge(
            a,
            AgentHistory(
                events = listOf(
                    AgentEvent("9a01", t0.minusSeconds(30), Light.GREY, Light.RED, emptyList(), null),
                    AgentEvent("9a02", t0.minusSeconds(20), Light.GREEN, Light.GREY, emptyList(), null),
                ),
                recordingSince = null, coveredSince = null, truncatedBefore = null,
            ),
        )
        assertEquals(listOf("9a02"), log.entries(a).map { it.id })
    }

    @Test
    fun storeIsReadAndWrittenOffTheCallerThread() {
        val io = Executors.newSingleThreadExecutor { r -> Thread(r, "event-log-io-test") }
        try {
            val threads = mutableListOf<String>()
            val store = object : EventLogStore {
                override fun load(): List<LogEntry> {
                    threads += "load:" + Thread.currentThread().name.substringBefore(" @")
                    return emptyList()
                }

                override fun save(entries: List<LogEntry>) {
                    threads += "save:" + Thread.currentThread().name.substringBefore(" @")
                }
            }
            val caller = Thread.currentThread().name
            runBlocking {
                val log = EventLog(store, now = { t0 }, ioDispatcher = io.asCoroutineDispatcher())
                log.record(LogKind.CLUSTER_ADDED, a)
            }
            assertEquals(listOf("load:event-log-io-test", "save:event-log-io-test"), threads)
            assertFalse(caller == "event-log-io-test")
        } finally {
            io.shutdown()
        }
    }
}
