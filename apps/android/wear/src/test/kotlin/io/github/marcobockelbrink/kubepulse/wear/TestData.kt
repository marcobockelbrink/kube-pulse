package io.github.marcobockelbrink.kubepulse.wear

import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.watch.WatchCluster
import io.github.marcobockelbrink.kubepulse.core.watch.WatchFault
import io.github.marcobockelbrink.kubepulse.core.watch.WatchPayload
import io.github.marcobockelbrink.kubepulse.core.watch.WatchRelayAccess
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStorage
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStore
import io.github.marcobockelbrink.kubepulse.core.watch.faceSchedule
import io.github.marcobockelbrink.kubepulse.wear.face.FaceMemory
import kotlinx.coroutines.runBlocking
import java.io.IOException
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.time.ZoneId
import java.time.ZoneOffset
import java.util.UUID
import kotlin.concurrent.thread

/** 23.12.2025, 14:26:40 UTC. */
val START: Instant = Instant.ofEpochSecond(1_766_500_000)

class TestClock(@Volatile var now: Instant = START) : Clock() {
    override fun instant(): Instant = now
    override fun getZone(): ZoneId = ZoneOffset.UTC
    override fun withZone(zone: ZoneId): Clock = this
    fun advance(seconds: Long) {
        now += Duration.ofSeconds(seconds)
    }
}

class MemoryStorage : WatchStorage {
    @Volatile var data: ByteArray? = null
    @Volatile var locked = false
    val text get() = data?.decodeToString().orEmpty()

    override fun read(): ByteArray? = if (locked) throw IOException("locked") else data
    override fun write(data: ByteArray) {
        if (locked) throw IOException("locked")
        this.data = data
    }
}

val ACCESS = WatchRelayAccess("https://relay.example.org", "00112233445566778899aabbccddeeff", "0123456789abcdef0123456789abcdef", ByteArray(32) { 1 })

fun cluster(
    id: UUID = UUID.randomUUID(), name: String = "prod-1", light: WidgetLight = WidgetLight.YELLOW, at: Instant = START,
    faults: List<WatchFault> = emptyList(), more: Int = 0, faultsAt: Instant? = at, update: String? = null, relay: WatchRelayAccess? = null,
) = WatchCluster(id, name, WidgetReading(light, at), faults, more, faultsAt, update, relay)

fun payload(epoch: UUID, seq: Long, vararg clusters: WatchCluster, demo: Boolean = false): String =
    WatchPayload(epoch, seq, demo, clusters.toList()).toJson()

/**
 * Wie das Zifferblatt nach einer Bitte: Es lädt das Gespeicherte und bestätigt damit, was es zeigt. In einem eigenen Thread:
 * `runBlocking` auf einem Thread von `Dispatchers.IO` kann auf sich selbst warten.
 */
fun faceLoads(store: WatchStore, memory: FaceMemory, clock: Clock) = thread {
    val now = clock.instant()
    memory.loaded(faceSchedule(runBlocking { store.content(fetching = false) }, now), now)
}.join()

fun reports(light: Light, at: Instant) = Result.success(ClusterRelayState(sleep = null, lastReport = at, signedOff = null, status = light))
