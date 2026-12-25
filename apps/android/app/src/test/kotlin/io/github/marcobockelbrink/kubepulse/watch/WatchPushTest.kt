package io.github.marcobockelbrink.kubepulse.watch

import android.app.Application
import android.content.Context
import androidx.test.core.app.ApplicationProvider
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.watch.WatchFault
import io.github.marcobockelbrink.kubepulse.core.watch.WatchPayload
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.model.FakeRelay
import io.github.marcobockelbrink.kubepulse.model.SoftSealer
import io.github.marcobockelbrink.kubepulse.model.testConfig
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.store.StoredChain
import io.github.marcobockelbrink.kubepulse.widget.StatusWidgetProvider
import io.github.marcobockelbrink.kubepulse.widget.WidgetData
import io.github.marcobockelbrink.kubepulse.widget.WidgetHost
import io.github.marcobockelbrink.kubepulse.widget.Widgets
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.io.File
import java.nio.file.Files
import java.time.Instant
import java.util.Base64
import java.util.Collections
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

/** Application mit einer Uhr, echten Ablagen und der echten Uhrzeit; nur Relay und Übertragung sind Attrappen. */
class WatchPushTestApp : Application(), WidgetHost, WatchHost {
    private val dir = Files.createTempDirectory("kp-watch-push").toFile()
    val repo = ClusterRepository(SecureFile(File(dir, "store.bin"), SoftSealer())) {}.also { check(it.open()) }
    val relay = FakeRelay()
    val sent: MutableList<String> = Collections.synchronizedList(mutableListOf())
    private val channel = object : WatchChannel {
        override suspend fun push(json: String) {
            sent += json
        }

        override suspend fun clear() = Unit
    }
    private val widgets by lazy { WidgetData(repo, relay, getSharedPreferences("w", Context.MODE_PRIVATE)) }
    private val feed by lazy {
        WatchFeed(
            CoroutineScope(Dispatchers.IO), Dispatchers.IO, { WatchPublisher(channel, SecureFile(File(dir, "w.bin"), SoftSealer())) }, FakeWatchDevices(),
            { widgets }, { repo }, { resources }, { getSharedPreferences("kp.settings", Context.MODE_PRIVATE) },
        )
    }

    override fun widgetData(): WidgetData = widgets
    override fun watchFeed(): WatchFeed = feed
}

/** Der ganze Weg einer Mitteilung bei schlafender App: eigener Empfänger, Relay fragen, Paket mit Fehlern an die Uhr. */
@RunWith(RobolectricTestRunner::class)
@Config(application = WatchPushTestApp::class, qualifiers = "de")
class WatchPushTest {
    private val app: WatchPushTestApp = ApplicationProvider.getApplicationContext()
    private val cid = "0123456789abcdef0123456789abcdef"
    private val cfg = PushClusterConfig("https://relay.example.org", cid, ByteArray(32) { 1 }, ByteArray(32) { 7 })

    private fun seal(json: String): String {
        val nonce = ByteArray(12) { 5 }
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.ENCRYPT_MODE, SecretKeySpec(cfg.detailKey, "AES"), GCMParameterSpec(128, nonce))
        c.updateAAD(cid.toByteArray())
        return Base64.getEncoder().encodeToString(nonce + c.doFinal(json.toByteArray()))
    }

    /** Viele Mitteilungen, weil Frage und Antwort oft in dieselbe Millisekunde fallen: Keine darf verloren gehen. */
    @Test
    fun everyPushReachesTheWatch() {
        val now = Instant.now()
        val record = ClusterRecord(testConfig("Produktion"), now, now.plusSeconds(86_400), null, PushSwitches.DEFAULT_NEW.copy(details = true))
        app.repo.putCluster(record, StoredChain(listOf(byteArrayOf(9)), now.plusSeconds(86_400)))
        app.repo.savePushConfig(record.id, cfg)
        app.repo.markPushSynced(record.id, "x")
        app.repo.deviceId()
        app.getSharedPreferences("kp.settings", Context.MODE_PRIVATE).edit().putStringSet("watch.nodes", setOf("w1")).commit()

        repeat(30) { i ->
            val reported = Instant.now()
            app.relay.state = ClusterRelayState(null, reported, null, Light.RED)
            Widgets.afterPush(app, mapOf("cid" to cid, "st" to "red", "d" to seal("""{"nodes_not_ready":2,"names":["worker-$i"]}""")))
            // Robolectric stellt an eigene Empfänger nur nach Filter zu, nicht wie Android nach Namen.
            val intent = shadowOf(app as Application).broadcastIntents.last { it.component?.className == StatusWidgetProvider::class.java.name }
            StatusWidgetProvider().onReceive(app, intent)
            val deadline = System.nanoTime() + 5_000_000_000
            while (app.sent.size <= i && System.nanoTime() < deadline) Thread.sleep(2)
            assertEquals("Mitteilung $i", i + 1, app.sent.size)
            val c = checkNotNull(WatchPayload.parse(app.sent.last())).clusters.single()
            assertEquals(listOf(WatchFault("worker-$i", "nicht bereit")) to 1, c.faults to c.moreFaults)
            // Das JSON des Relay-Stands behält die volle Genauigkeit der Meldezeit.
            assertEquals(WidgetReading(WidgetLight.RED, reported), c.reading)
        }
    }
}
