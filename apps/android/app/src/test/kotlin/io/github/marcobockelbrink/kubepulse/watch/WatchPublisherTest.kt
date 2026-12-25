package io.github.marcobockelbrink.kubepulse.watch

import io.github.marcobockelbrink.kubepulse.core.watch.WatchCluster
import io.github.marcobockelbrink.kubepulse.core.watch.WatchFault
import io.github.marcobockelbrink.kubepulse.core.watch.WatchPayload
import io.github.marcobockelbrink.kubepulse.core.watch.WatchRelayAccess
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.model.SoftSealer
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.ui.BrokenSealer
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.io.IOException
import java.nio.file.Files
import java.time.Instant
import java.util.UUID

/** Was zuletzt in der Übertragung lag; [payloads] und [clears] zählen mit. */
class FakeWatchChannel : WatchChannel {
    val raw = mutableListOf<String>()
    val payloads get() = raw.map { checkNotNull(WatchPayload.parse(it)) }
    var clears = 0

    /** Liegt noch ein Paket zur Übertragung bereit? */
    var pending = false
    var failure: Exception? = null

    override suspend fun push(json: String) {
        failure?.let { throw it }
        raw += json
        pending = true
    }

    override suspend fun clear() {
        failure?.let { throw it }
        clears++
        pending = false
    }
}

class WatchPublisherTest {
    private val now = Instant.ofEpochSecond(1_766_500_000)
    private val channel = FakeWatchChannel()
    private val file = File(Files.createTempDirectory("kp-watch").toFile(), "watch_link.bin")
    private val sealer = BrokenSealer(SoftSealer()).apply { broken = false }

    /** Neue Instanz auf derselben Datei: wie ein Neustart der App. */
    private fun make(clock: Instant = now.plusSeconds(3600)) = WatchPublisher(channel, SecureFile(file, sealer)) { clock }

    private fun stored() = String(sealer.open(file.readBytes()))

    private fun cluster(
        name: String = "prod-1",
        id: UUID = UUID.randomUUID(),
        light: WidgetLight? = WidgetLight.GREEN,
        at: Instant = now,
        faults: List<WatchFault> = emptyList(),
        relay: WatchRelayAccess? = null,
    ) = WatchCluster(id, name, light?.let { WidgetReading(it, at) }, faults, 0, at.takeIf { light != null }, null, relay)

    private fun access() = WatchRelayAccess("https://relay.example.test", "a".repeat(32), "b".repeat(32), ByteArray(32) { 7 })

    @Test
    fun sendsChangesButNotEveryPulse() = runBlocking<Unit> {
        val p = make()
        val c = cluster()
        val fault = WatchFault("api", "stürzt ab")
        p.update(listOf(c), demo = false)
        p.update(listOf(c.copy(reading = WidgetReading(WidgetLight.GREEN, now.plusSeconds(15)))), demo = false)
        assertEquals("gleicher Stand, neuer Puls", 1, channel.raw.size)
        val yellow = cluster(id = c.id, light = WidgetLight.YELLOW, faults = listOf(fault))
        p.update(listOf(yellow), demo = false)
        p.update(listOf(yellow.copy(faults = listOf(fault, fault))), demo = false)
        p.update(listOf(yellow.copy(name = "neu")), demo = false)
        p.update(listOf(yellow.copy(name = "neu", relay = access())), demo = false)
        assertEquals("Farbe, Fehler, Name, Relay", 5, channel.raw.size)
        fun aged(s: Long) = listOf(yellow.copy(name = "neu", relay = access(), reading = WidgetReading(WidgetLight.YELLOW, now.plusSeconds(s)), faultsAt = now.plusSeconds(s)))
        p.update(aged(299), demo = false)
        assertEquals(5, channel.raw.size)
        p.update(aged(300), demo = false)
        assertEquals("nach 5 Minuten", 6, channel.raw.size)
        p.update(aged(301), demo = false, force = true)
        p.update(aged(301), demo = false, force = true)
        assertEquals("Hintergrund: nur mit neuem Stand", 7, channel.raw.size)
        assertEquals((1L..7L).toList(), channel.payloads.map { it.seq })
    }

    /** Der Agent nennt dieselben Fehler mal in anderer Reihenfolge. */
    @Test
    fun reorderedFaultsAreNoChange() = runBlocking<Unit> {
        val a = WatchFault("a", "hängt")
        val b = WatchFault("b", "hängt")
        val c = cluster(light = WidgetLight.YELLOW, faults = listOf(a, a, b))
        val p = make()
        p.update(listOf(c), demo = false)
        p.update(listOf(c.copy(faults = listOf(b, a, a))), demo = false)
        assertEquals(1, channel.raw.size)
        p.update(listOf(c.copy(faults = listOf(b, b, a))), demo = false)
        assertEquals("andere Fehler", 2, channel.raw.size)
        p.update(listOf(c.copy(faults = listOf(b, a))), demo = false)
        assertEquals("einer weniger", 3, channel.raw.size)
    }

    /** Ohne Verbindung (auch gleich nach dem Start) behält die Uhr die letzte Ablesung samt ihren Fehlern. */
    @Test
    fun keepsLastReadingAndItsFaultsWithoutConnection() = runBlocking<Unit> {
        val c = cluster(light = WidgetLight.YELLOW, faults = listOf(WatchFault("api", "hängt")))
        make().update(listOf(c), demo = false)
        val restarted = make()
        val silent = cluster(id = c.id, light = null)
        restarted.update(listOf(silent), demo = false)
        assertEquals(1, channel.raw.size)
        restarted.update(listOf(silent.copy(name = "neu")), demo = false)
        assertEquals(c.copy(name = "neu"), channel.payloads.last().clusters.single())
    }

    @Test
    fun seqGrowsAcrossRestarts() = runBlocking<Unit> {
        val c = cluster()
        make().update(listOf(c), demo = false)
        make().update(listOf(c.copy(name = "neu")), demo = false)
        assertEquals(listOf(1L, 2L), channel.payloads.map { it.seq })
        assertEquals(1, channel.payloads.map { it.epoch }.toSet().size)
    }

    /** Schlüssel dauerhaft weg (z. B. Ablage zurückgesetzt): neue `epoch`, sonst hielte die Uhr die kleinere `seq` für alt. */
    @Test
    fun lostKeyStartsANewEpoch() = runBlocking<Unit> {
        make().update(listOf(cluster()), demo = false)
        WatchPublisher(channel, SecureFile(file, SoftSealer())).update(listOf(cluster()), demo = false)
        assertEquals(listOf(1L, 1L), channel.payloads.map { it.seq })
        assertEquals(2, channel.payloads.map { it.epoch }.toSet().size)
    }

    /** Nur gerade nicht lesbar: nichts senden und nichts überschreiben, sonst entstünde eine zweite `epoch`. */
    @Test
    fun unreadableStoreSendsNothingAndKeepsTheRequest() = runBlocking<Unit> {
        val c = cluster()
        make().update(listOf(c), demo = false)
        val before = file.readBytes()
        sealer.broken = true
        val p = make()
        p.requested()
        p.update(listOf(c.copy(name = "neu")), demo = false)
        p.acknowledged("w1", channel.payloads.last().epoch, 1, setOf("w1"))
        p.forget()
        assertEquals(1, channel.raw.size)
        assertTrue(before.contentEquals(file.readBytes()))

        sealer.broken = false
        val q = make()
        sealer.broken = true
        q.requested()
        sealer.broken = false
        q.update(listOf(c), demo = false)
        assertEquals("unverändert, aber angefragt", listOf(1L, 2L), channel.payloads.map { it.seq })
        q.update(listOf(c), demo = false)
        assertEquals(2, channel.raw.size)
    }

    @Test
    fun failedPushIsSentWithTheNextUpdate() = runBlocking<Unit> {
        val c = cluster()
        channel.failure = IOException("weg")
        make().update(listOf(c), demo = false)
        channel.failure = null
        val p = make()
        p.update(listOf(c), demo = false)
        p.update(listOf(c), demo = false)
        assertEquals(listOf(2L), channel.payloads.map { it.seq })
    }

    @Test
    fun ackWithForeignEpochOrOldSeqChangesNothing() = runBlocking<Unit> {
        val p = make()
        val c = cluster()
        p.update(listOf(c), demo = false)
        p.update(listOf(c.copy(name = "neu")), demo = false)
        val epoch = channel.payloads.last().epoch
        p.acknowledged("w1", epoch, 1, setOf("w1"))
        p.acknowledged("w1", epoch, 3, setOf("w1"))
        p.acknowledged("w1", UUID.randomUUID(), 2, setOf("w1"))
        assertEquals(0, channel.clears)
        p.acknowledged("w1", epoch, 2, setOf("w1"))
        assertEquals(1, channel.clears)
        // Danach geht es normal weiter: nichts Neues, nichts gesendet; ein Wechsel schon.
        p.update(listOf(c.copy(name = "neu")), demo = false)
        p.acknowledged("w1", epoch, 2, setOf("w1"))
        assertEquals(2 to 1, channel.raw.size to channel.clears)
        p.update(listOf(c), demo = false)
        assertEquals(3L, channel.payloads.last().seq)
    }

    @Test
    fun clearsOnlyAfterEveryWatchAcknowledged() = runBlocking<Unit> {
        val both = setOf("w1", "w2")
        val c = cluster()
        make().update(listOf(c), demo = false)
        val epoch = channel.payloads.last().epoch
        make().acknowledged("w1", epoch, 1, both)
        make().acknowledged("w1", epoch, 1, both)
        assertEquals("die zweite fehlt noch", 0, channel.clears)
        // Welche Uhren es gibt, war gerade nicht zu erfahren: liegen lassen, die Bestätigung aber merken.
        make().acknowledged("w2", epoch, 1, emptySet())
        assertTrue(channel.pending)
        make().known(both)
        assertFalse("auch über Neustarts hinweg", channel.pending)
        assertEquals(1, channel.clears)
        make().known(both)
        assertEquals("nur einmal", 1, channel.clears)

        // Ein neues Paket müssen wieder beide bestätigen.
        make().update(listOf(c.copy(name = "neu")), demo = false)
        make().acknowledged("w2", epoch, 2, both)
        assertTrue(channel.pending)
        make().known(setOf("w2"))
        assertFalse("die andere Uhr gibt es nicht mehr", channel.pending)
    }

    @Test
    fun failedClearIsRetried() = runBlocking<Unit> {
        make().update(listOf(cluster()), demo = false)
        channel.failure = IOException("weg")
        make().acknowledged("w1", channel.payloads.last().epoch, 1, setOf("w1"))
        channel.failure = null
        assertTrue(channel.pending)
        make().known(setOf("w1"))
        assertFalse(channel.pending)
    }

    @Test
    fun needSendsAgain() = runBlocking<Unit> {
        val c = cluster(light = WidgetLight.YELLOW, faults = listOf(WatchFault("api", "hängt")), relay = access())
        val fresh = make()
        fresh.requested()
        assertEquals("noch nichts zu senden", 0, channel.raw.size)
        make().update(listOf(c), demo = false)
        make().acknowledged("w1", channel.payloads.last().epoch, 1, setOf("w1"))
        val p = make()
        p.requested()
        assertEquals("nichts Altes vorweg", 1, channel.raw.size)
        p.update(listOf(c), demo = false)
        assertEquals("unverändert, aber angefragt", listOf(1L, 2L), channel.payloads.map { it.seq })
        assertEquals(listOf(c), channel.payloads.last().clusters)
        assertTrue(channel.pending)
        p.update(listOf(c), demo = false)
        assertEquals("nur einmal", 2, channel.raw.size)
    }

    /** Ein inzwischen entfernter Cluster geht auch auf eine Bitte hin nicht noch einmal hinaus. */
    @Test
    fun requestSendsOnlyTheCurrentClusters() = runBlocking<Unit> {
        val a = cluster("a")
        val b = cluster("b")
        val p = make()
        p.update(listOf(a, b), demo = false)
        p.requested()
        p.update(listOf(b), demo = false)
        assertEquals(listOf(listOf(a, b), listOf(b)), channel.payloads.map { it.clusters })
    }

    /** Die App kommt zurück und hält noch die Ablesung von vor einer Mitteilung. */
    @Test
    fun olderReadingDoesNotReplaceANewerOne() = runBlocking<Unit> {
        val pushed = cluster(light = WidgetLight.RED, at = now.plusSeconds(20), faults = listOf(WatchFault("worker-4", "nicht bereit"))).copy(moreFaults = 1)
        val p = make()
        p.update(listOf(pushed), demo = false)
        val old = cluster("neu", id = pushed.id, light = WidgetLight.GREEN, relay = access())
        p.update(listOf(old), demo = false, force = true)
        assertEquals("Name und Zugang trotzdem", pushed.copy(name = "neu", relay = access()), channel.payloads.last().clusters.single())
        val newer = cluster("neu", id = pushed.id, light = WidgetLight.GREEN, at = now.plusSeconds(21), relay = access())
        p.update(listOf(newer), demo = false)
        assertEquals(newer, channel.payloads.last().clusters.single())
    }

    /** Uhr zurückgestellt: Eine Ablesung aus der Zukunft darf keine echte verdecken. */
    @Test
    fun knownReadingFromTheFutureIsReplaced() = runBlocking<Unit> {
        val future = cluster(at = now.plusSeconds(600))
        make().update(listOf(future), demo = false)
        val red = cluster(id = future.id, light = WidgetLight.RED)
        make(clock = now).update(listOf(red), demo = false)
        assertEquals(red, channel.payloads.last().clusters.single())
    }

    @Test
    fun over60kBytesDropsFaultTexts() = runBlocking<Unit> {
        val text = "💥".repeat(80)
        val many = (0 until 40).map { cluster("c$it", light = WidgetLight.RED, faults = List(5) { WatchFault(text, text) }).copy(moreFaults = Int.MAX_VALUE - it) }
        make().update(many, demo = false)
        assertTrue(channel.raw.single().toByteArray().size <= 60_000)
        val sent = channel.payloads.single().clusters
        assertEquals(40, sent.size)
        assertTrue(sent.all { it.faults.isEmpty() && it.reading?.light == WidgetLight.RED })
        assertEquals(Int.MAX_VALUE, sent.first().moreFaults)
        make().update(many, demo = false)
        assertEquals("unverändert", 1, channel.raw.size)
    }

    @Test
    fun forgetRemovesContentButKeepsSeq() = runBlocking<Unit> {
        val p = make()
        p.forget()
        assertFalse("nie etwas gesendet: keine Datei", file.exists())
        assertEquals(0, channel.clears)
        val c = cluster("geheim", relay = access())
        p.update(listOf(c), demo = false)
        assertTrue(stored().contains("geheim"))
        // Auch wenn die Übertragung das Löschen ohne Uhr-App ablehnt, ist der Inhalt am Handy weg.
        channel.failure = IOException("weg")
        p.forget()
        channel.failure = null
        for (secret in listOf("geheim", c.id.toString(), "relay.example.test")) assertFalse(stored().contains(secret))
        p.update(listOf(c), demo = false)
        assertEquals(listOf(1L, 2L), channel.payloads.map { it.seq })
        p.forget()
        assertFalse(channel.pending)
        p.forget()
        assertEquals(1, channel.clears)
    }

    /** Das Vergessen scheiterte an der Ablage: Es läuft vor dem nächsten Paket und trifft dieses nie. */
    @Test
    fun lateForgetNeverTouchesNewContent() = runBlocking<Unit> {
        val c = cluster()
        make().update(listOf(c), demo = false)
        val p = make()
        sealer.broken = true
        p.forget()
        sealer.broken = false
        p.update(listOf(c.copy(name = "neu")), demo = false)
        assertEquals("neu", channel.payloads.last().clusters.single().name)
        assertTrue(channel.pending)
        assertTrue(stored().contains("neu"))
    }

    @Test
    fun demoHasNoRelayAccessAndKeepsRealReadings() = runBlocking<Unit> {
        val p = make()
        val real = cluster("echt", light = WidgetLight.RED, relay = access())
        p.update(listOf(real), demo = false)
        p.update(listOf(cluster("Beispiel", relay = access())), demo = true)
        assertTrue(channel.payloads.last().demo)
        assertNull(channel.payloads.last().clusters.single().relay)
        p.update(listOf(real.copy(reading = null, faultsAt = null)), demo = false)
        assertFalse(channel.payloads.last().demo)
        assertEquals(listOf(real), channel.payloads.last().clusters)
        assertFalse(stored().contains("Beispiel"))
    }

    @Test
    fun differentInstallationsHaveDifferentEpochs() = runBlocking<Unit> {
        make().update(emptyList(), demo = false)
        file.delete()
        make().update(emptyList(), demo = false)
        assertNotEquals(channel.payloads[0].epoch, channel.payloads[1].epoch)
    }
}
