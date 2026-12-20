package io.github.marcobockelbrink.kubepulse.core.eventlog

import io.github.marcobockelbrink.kubepulse.core.Light
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant
import java.util.UUID

class EventLogMergeRoundsTest {
    private val t0 = Instant.ofEpochSecond(1_800_000_000)
    private val cluster = UUID.fromString("00000000-0000-0000-0000-00000000000a")

    private class CountingStore : EventLogStore {
        var saves = 0
        var stored: List<LogEntry> = emptyList()
        override fun load() = stored
        override fun save(entries: List<LogEntry>) {
            saves++
            stored = entries
        }
    }

    // Zwei Replikas sehen denselben Wechsel, mit eigener ID, 30 s versetzt und mit verschiedenen Gründen.
    private fun replica(id: String, offset: Long, reason: String) = AgentHistory(
        events = listOf(AgentEvent(id, t0.plusSeconds(offset), Light.GREEN, Light.RED, listOf(reason), null)),
        recordingSince = t0.minusSeconds(3600), coveredSince = null, truncatedBefore = null,
    )

    @Test
    fun alternatingReplicasTenRoundsSavesOnce() = runBlocking {
        var now = t0.plusSeconds(100)
        val store = CountingStore()
        val log = EventLog(store, now = { now })
        val a = replica("replica-a", 0, "pod x crashing")
        val b = replica("replica-b", 30, "node y not ready")

        log.merge(cluster, a)
        log.merge(cluster, b)
        val afterFirstRound = log.entries(cluster)
        val savesAfterFirstRound = store.saves
        assertTrue("erste Runde speichert höchstens zweimal: $savesAfterFirstRound", savesAfterFirstRound <= 2)

        repeat(9) {
            log.merge(cluster, a)
            log.merge(cluster, b)
        }
        assertEquals(afterFirstRound, log.entries(cluster))
        assertEquals("gleiche Antworten dürfen nicht erneut speichern", savesAfterFirstRound, store.saves)

        // Erst nach 600 s darf die Marke `mergedAt` einmal nachgezogen werden.
        now = now.plusSeconds(600)
        log.merge(cluster, a)
        log.merge(cluster, b)
        assertEquals(afterFirstRound.size, log.entries(cluster).size)
        assertTrue("höchstens ein zusätzliches Speichern: ${store.saves}", store.saves <= savesAfterFirstRound + 1)
    }
}
