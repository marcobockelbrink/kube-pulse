package io.github.marcobockelbrink.kubepulse.widget

import android.app.AlarmManager
import android.app.Application
import android.appwidget.AppWidgetManager
import android.content.Context
import android.graphics.Bitmap
import android.graphics.Canvas
import android.view.View
import android.view.ViewGroup
import android.widget.FrameLayout
import android.widget.RemoteViews
import android.widget.TextView
import androidx.test.core.app.ApplicationProvider
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushNotice
import io.github.marcobockelbrink.kubepulse.core.push.PushStatus
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.RelaySupport
import io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetBoard
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetCluster
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.SoftSealer
import io.github.marcobockelbrink.kubepulse.model.testConfig
import io.github.marcobockelbrink.kubepulse.push.RelayApi
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.store.StoredChain
import io.github.marcobockelbrink.kubepulse.watch.FakeWatchDevices
import io.github.marcobockelbrink.kubepulse.watch.WatchFeed
import io.github.marcobockelbrink.kubepulse.watch.WatchHost
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File
import java.nio.file.Files
import java.time.Clock
import java.time.Instant
import java.time.ZoneId
import java.time.ZoneOffset
import java.util.UUID

/** Application mit Uhr: [WatchFeed] liest die bekannten Uhren aus den echten Einstellungen; mehr braucht der Weg einer Mitteilung nicht. */
class WatchTestApp : Application(), WatchHost {
    private val feed by lazy {
        WatchFeed(
            CoroutineScope(Dispatchers.Unconfined), Dispatchers.Unconfined, { error("unused") }, FakeWatchDevices(), { error("unused") }, { error("unused") },
            { resources }, { getSharedPreferences("kp.settings", Context.MODE_PRIVATE) },
        )
    }

    override fun watchFeed(): WatchFeed = feed
}

@RunWith(RobolectricTestRunner::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class WidgetDataTest {
    private val app: Application = ApplicationProvider.getApplicationContext()
    private val now = Instant.ofEpochSecond(1_766_500_000)
    private val cid = "0123456789abcdef0123456789abcdef"
    private val cfg = PushClusterConfig("https://relay.example.org", cid, ByteArray(32) { 1 }, ByteArray(32) { 7 })

    private class Relay(var answer: Result<ClusterRelayState>) : RelayApi {
        var asked = 0
        override suspend fun state(cfg: PushClusterConfig, deviceId: String) = answer.also { asked++ }
        override suspend fun subscribe(cfg: PushClusterConfig, deviceId: String, fcmToken: String, switches: PushSwitches): Result<RelaySupport> = error("unused")
        override suspend fun unsubscribe(cfg: PushClusterConfig, deviceId: String): Result<Unit> = error("unused")
        override suspend fun putSleep(cfg: PushClusterConfig, deviceId: String, schedule: SleepSchedule): Result<Unit> = error("unused")
        override suspend fun deleteSleep(cfg: PushClusterConfig, deviceId: String): Result<Unit> = error("unused")
    }

    private val repo = ClusterRepository(SecureFile(File(Files.createTempDirectory("kp-widget").toFile(), "store.bin"), SoftSealer())) {}.also { check(it.open()) }

    private fun seed(name: String, synced: Boolean = true): UUID {
        val r = ClusterRecord(testConfig(name), now, now.plusSeconds(86_400), null, PushSwitches.DEFAULT_NEW)
        repo.putCluster(r, StoredChain(listOf(byteArrayOf(9)), now.plusSeconds(86_400)))
        if (synced) {
            repo.savePushConfig(r.id, cfg)
            repo.markPushSynced(r.id, "x")
        }
        return r.id
    }

    private fun data(relay: Relay?, at: Instant = now) =
        WidgetData(repo, relay, app.getSharedPreferences("t", Context.MODE_PRIVATE), Clock.fixed(at, ZoneOffset.UTC))

    private fun answer(s: Light?) = Result.success(ClusterRelayState(null, now, null, s))

    @Test fun `fragt den Relay einmal und zeigt die Farbe`() = runBlocking<Unit> {
        seed("Produktion")
        val relay = Relay(answer(Light.RED))
        val d = data(relay)
        d.refresh(null)
        d.refresh(null)
        assertEquals(1, relay.asked)
        assertEquals(WidgetLight.RED, d.clusters()!!.single().status(now).light)
    }

    @Test fun `ohne Mitteilungen kein Kontakt zum Relay`() = runBlocking<Unit> {
        seed("Produktion", synced = false)
        val relay = Relay(answer(Light.RED))
        data(relay).refresh(null)
        assertEquals(0, relay.asked)
    }

    @Test fun `nicht gewählte Cluster werden nicht gefragt`() = runBlocking<Unit> {
        seed("Produktion")
        val relay = Relay(answer(Light.RED))
        data(relay).refresh(setOf(UUID.randomUUID()))
        assertEquals(0, relay.asked)
    }

    @Test fun `Fehler des Relays lässt die Ablesung der App stehen`() = runBlocking<Unit> {
        val id = seed("Produktion")
        val d = data(Relay(Result.failure(Exception("offline"))))
        assertTrue(d.publish(mapOf(id to WidgetReading(WidgetLight.GREEN, now.minusSeconds(600)))))
        d.refresh(null)
        assertEquals(WidgetLight.GREEN, d.clusters()!!.single().status(now).light)
    }

    @Test fun `Statusmitteilung fragt sofort nach, auch bei nicht erreichbar`() = runBlocking<Unit> {
        seed("Produktion")
        val relay = Relay(answer(Light.GREEN))
        val d = data(relay)
        d.refresh(null)
        relay.answer = Result.success(ClusterRelayState(null, now.minusSeconds(1300), null, null))
        assertTrue(d.refreshAfterPush(PushNotice(cid, PushStatus.UNREACHABLE, null)))
        assertEquals(2, relay.asked)
        assertEquals(WidgetLight.UNREACHABLE, d.clusters()!!.single().status(now).light)
        assertFalse(d.refreshAfterPush(PushNotice(cid, PushStatus.NOTICE_NEW, null)))
        assertFalse(d.refreshAfterPush(PushNotice("f".repeat(32), PushStatus.RED, null)))
        assertEquals(2, relay.asked)
    }

    @Test fun `alle Schalter aus heißt kein Kontakt zum Relay`() = runBlocking<Unit> {
        val id = seed("Produktion")
        repo.setPush(id, ClusterRow.PUSH_OFF)
        val relay = Relay(answer(Light.RED))
        data(relay).refresh(null, force = true)
        assertEquals(0, relay.asked)
    }

    @Test fun `geschrieben wird bei Wechseln, nicht bei jedem Puls`() {
        val id = seed("Produktion")
        val d = data(null)
        assertTrue(d.publish(mapOf(id to WidgetReading(WidgetLight.GREEN, now))))
        assertFalse(d.publish(mapOf(id to WidgetReading(WidgetLight.GREEN, now.plusSeconds(30)))))
        assertTrue(d.publish(mapOf(id to WidgetReading(WidgetLight.RED, now.plusSeconds(31)))))
        assertTrue(d.publish(mapOf(id to WidgetReading(WidgetLight.RED, now.plusSeconds(32))), force = true))
        // Unbekannte Cluster (Demo) kommen nie hinein.
        assertFalse(d.publish(mapOf(UUID.randomUUID() to WidgetReading(WidgetLight.RED, now))))
    }

    @Test fun `entfernter Cluster hinterlässt nichts`() {
        val id = seed("Produktion")
        val d = data(null)
        d.publish(mapOf(id to WidgetReading(WidgetLight.GREEN, now)))
        repo.removeCluster(id)
        assertTrue(d.publish(emptyMap()))
        assertTrue(app.getSharedPreferences("t", Context.MODE_PRIVATE).all.keys.none { id.toString() in it })
    }

    @Test fun `Mitteilung geht an den eigenen Empfänger, nur mit Widgets und nur bei Status`() {
        fun sent() = shadowOf(app).broadcastIntents.filter { it.action == Widgets.ACTION_PUSHED }
        val red = mapOf("cid" to cid, "st" to "red", "d" to "geheim")
        Widgets.afterPush(app, red)
        assertTrue(sent().isEmpty())
        shadowOf(AppWidgetManager.getInstance(app)).createWidget(StatusWidgetProvider::class.java, R.layout.widget_status)
        Widgets.afterPush(app, mapOf("cid" to cid, "st" to "notice_new", "k" to "cve"))
        assertTrue(sent().isEmpty())
        Widgets.afterPush(app, red)
        val i = sent().single()
        assertEquals(StatusWidgetProvider::class.java.name, i.component?.className)
        assertEquals(cid, i.getStringExtra("cid"))
        assertNull(i.getStringExtra("d"))
    }

    @Test @Config(application = WatchTestApp::class)
    fun `mit Uhr-App geht die Mitteilung samt Details auch ohne Widgets an den Empfänger`() {
        app.getSharedPreferences("kp.settings", Context.MODE_PRIVATE).edit().putStringSet("watch.nodes", setOf("w1")).commit()
        fun sent() = shadowOf(app).broadcastIntents.filter { it.action == Widgets.ACTION_PUSHED }
        Widgets.afterPush(app, mapOf("cid" to cid, "st" to "notice_new", "k" to "cve"))
        assertTrue("nichts, was der Uhr hilft", sent().isEmpty())
        Widgets.afterPush(app, mapOf("cid" to cid, "st" to "green"))
        assertEquals("green", sent().single().getStringExtra("st"))
        Widgets.afterPush(app, mapOf("cid" to cid, "st" to "red", "d" to "geheim"))
        val i = sent().last()
        assertEquals("nur an uns selbst", StatusWidgetProvider::class.java.name, i.component?.className)
        assertEquals("geheim", i.getStringExtra("d"))
    }

    @Test fun `Wecker nur mit Widgets, genau einer`() {
        val id = seed("Produktion")
        val d = data(null)
        d.publish(mapOf(id to WidgetReading(WidgetLight.GREEN, now)))
        val alarms = shadowOf(app.getSystemService(AlarmManager::class.java))
        Widgets.schedule(app, d, now)
        assertEquals(0, alarms.scheduledAlarms.size)
        val widget = shadowOf(AppWidgetManager.getInstance(app)).createWidget(StatusWidgetProvider::class.java, R.layout.widget_status)
        Widgets.schedule(app, d, now)
        Widgets.schedule(app, d, now)
        assertEquals(now.plusSeconds(3601).toEpochMilli(), alarms.scheduledAlarms.single().triggerAtMs)
        assertTrue(widget > 0)
    }

    @Test fun `Auswahl je Widget, leer heißt alle`() {
        val a = seed("a")
        val d = data(null)
        d.choose(7, setOf(a))
        assertEquals(setOf(a), d.chosen(7))
        assertNull(d.chosen(8))
        d.choose(7, emptySet())
        assertNull(d.chosen(7))
    }

    private fun board(): WidgetBoard {
        fun c(n: String, l: WidgetLight, min: Long = 2) = WidgetCluster(UUID.randomUUID(), n, WidgetReading(l, now.minusSeconds(min * 60)), null)
        return WidgetBoard.of(
            listOf(c("Produktion", WidgetLight.RED), c("Staging", WidgetLight.YELLOW), c("Hetzner", WidgetLight.GREEN), c("Testlabor", WidgetLight.UPDATING), c("Alt", WidgetLight.GREEN, 90)),
            null, now,
        )
    }

    private fun texts(v: View): List<String> = when (v) {
        is TextView -> listOf(v.text.toString()).filter { v.visibility == View.VISIBLE && it.isNotEmpty() }
        is ViewGroup -> (0 until v.childCount).flatMap { texts(v.getChildAt(it)) }
        else -> emptyList()
    }

    @Test @Config(qualifiers = "de")
    fun `Ampel ohne Namen nennt keinen Cluster`() {
        val t = texts(Widgets.compact(app, board(), now).apply(app, FrameLayout(app)))
        assertEquals("1 rot · 1 gelb · 1 veraltet", t.first())
        assertTrue(t.none { s -> board().rows.any { it.name in s } })
    }

    @Test @Config(qualifiers = "de")
    fun `Liste kürzt und zählt den Rest`() {
        val t = texts(Widgets.list(app, board(), 3, now).apply(app, FrameLayout(app)))
        assertTrue(t.containsAll(listOf("Produktion", "Rot", "Staging", "+3 weitere")))
        assertFalse("Hetzner" in t)
        assertEquals("Gerät zuerst entsperren", texts(Widgets.list(app, null, 3, now).apply(app, FrameLayout(app))).first())
    }

    @Test @Config(qualifiers = "de")
    fun `Stand mit Datum an einem anderen Tag`() {
        val utc = ZoneId.of("UTC")
        assertEquals("Noch kein Stand", Widgets.stand(app, null, now, utc))
        assertTrue(Widgets.stand(app, now, now.plusSeconds(86_400), utc).contains("23.12"))
        assertFalse(Widgets.stand(app, now, now, utc).contains("23.12"))
    }

    /** Sichtprobe: mit `KP_WIDGET_SHOTS` landen die Bilder dort. */
    @Test @Config(qualifiers = "de-xhdpi")
    fun `zeichnet hell`() = shots("light")

    @Test @Config(qualifiers = "de-night-xhdpi")
    fun `zeichnet dunkel`() = shots("dark")

    private fun shots(suffix: String) {
        for ((name, h, v) in listOf(Triple("list", 170, Widgets.list(app, board(), Widgets.slots(170), now)), Triple("compact", 60, Widgets.compact(app, board(), now)))) {
            paint("KP_WIDGET_SHOTS", "$name-$suffix", 320, h, v)
        }
    }

    /** Widgets für die Store-Bilder (`apps/ios/AppStore/screenshots/widgets.sh`): echte Ansicht, erfundene Cluster, 9:41 Uhr. */
    @Test @Config(qualifiers = "de-xxxhdpi")
    fun `zeichnet Store-Bilder deutsch`() = storeShots("de", "Produktion", "Testlabor")

    @Test @Config(qualifiers = "en-xxxhdpi")
    fun `zeichnet Store-Bilder englisch`() = storeShots("en", "Production", "Test lab")

    private fun storeShots(lang: String, production: String, lab: String) {
        val at = Instant.now().atZone(ZoneId.systemDefault()).withHour(9).withMinute(41).toInstant()
        val clusters = listOf(
            production to WidgetLight.RED, "Staging" to WidgetLight.YELLOW, lab to WidgetLight.UPDATING, "Homelab" to WidgetLight.GREEN,
            "GitLab" to WidgetLight.GREEN, "Monitoring" to WidgetLight.GREEN, "Edge" to WidgetLight.GREEN,
        ).map { (n, l) -> WidgetCluster(UUID.randomUUID(), n, WidgetReading(l, at), null) }
        fun board(vararg names: String) = WidgetBoard.of(clusters.filter { names.isEmpty() || it.name in names }, null, at)
        paint("KP_STORE_SHOTS", "$lang-large", 364, 258, Widgets.list(app, board(), Widgets.slots(258), at))
        paint("KP_STORE_SHOTS", "$lang-small", 364, 142, Widgets.list(app, board("Staging", lab, "Homelab"), Widgets.slots(142), at))
        paint("KP_STORE_SHOTS", "$lang-compact", 364, 62, Widgets.compact(app, board(), at))
    }

    /** Zeichnet [v] in dp-Größe; mit gesetzter Umgebungsvariable [env] landet das Bild dort. */
    private fun paint(env: String, name: String, width: Int, height: Int, v: RemoteViews) {
        val d = app.resources.displayMetrics.density
        val view = v.apply(app, FrameLayout(app))
        val w = (width * d).toInt()
        val hp = (height * d).toInt()
        view.measure(View.MeasureSpec.makeMeasureSpec(w, View.MeasureSpec.EXACTLY), View.MeasureSpec.makeMeasureSpec(hp, View.MeasureSpec.EXACTLY))
        view.layout(0, 0, w, hp)
        val bmp = Bitmap.createBitmap(w, hp, Bitmap.Config.ARGB_8888)
        view.draw(Canvas(bmp))
        System.getenv(env)?.let { dir -> File(dir, "$name.png").outputStream().use { check(bmp.compress(Bitmap.CompressFormat.PNG, 100, it)) } }
    }
}
