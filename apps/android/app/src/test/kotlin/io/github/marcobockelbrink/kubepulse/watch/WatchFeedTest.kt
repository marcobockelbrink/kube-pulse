package io.github.marcobockelbrink.kubepulse.watch

import android.app.Application
import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.net.Uri
import androidx.test.core.app.ApplicationProvider
import com.google.android.gms.common.ConnectionResult
import com.google.android.gms.common.api.ApiException
import com.google.android.gms.common.api.Status
import com.google.android.gms.wearable.DataMap
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.CrashingPod
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.PlatformUpdate
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushNotice
import io.github.marcobockelbrink.kubepulse.core.push.PushStatus
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.stateReadKey
import io.github.marcobockelbrink.kubepulse.core.watch.WatchCluster
import io.github.marcobockelbrink.kubepulse.core.watch.WatchFault
import io.github.marcobockelbrink.kubepulse.core.watch.WatchRelayAccess
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.ModelHost
import io.github.marcobockelbrink.kubepulse.model.SoftSealer
import io.github.marcobockelbrink.kubepulse.model.TestEnv
import io.github.marcobockelbrink.kubepulse.model.testConfig
import io.github.marcobockelbrink.kubepulse.onBackground
import io.github.marcobockelbrink.kubepulse.onForeground
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.widget.WidgetData
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.io.File
import java.util.Base64
import java.util.UUID
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

/** Uhren mit unserer Uhr-App; [failure]: keine Play-Dienste oder keine Wearable-API. */
class FakeWatchDevices(var nodes: Set<String> = setOf("w1")) : WatchDevices {
    var calls = 0
    var failure: Exception? = null
    override suspend fun watches(): Set<String> {
        calls++
        failure?.let { throw it }
        return nodes
    }

    var acks = emptyList<WatchMessage.Ack>()
    var ackCalls = 0
    override suspend fun acks(): List<WatchMessage.Ack> {
        ackCalls++
        failure?.let { throw it }
        return acks
    }
}

/** Vom Modell und der Ablage bis zum Paket für die Uhr. */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
@Config(qualifiers = "de")
class WatchFeedTest {
    private val app: Application = ApplicationProvider.getApplicationContext()
    private val prefs = app.getSharedPreferences("kp.settings", Context.MODE_PRIVATE)
    private val cid = "0123456789abcdef0123456789abcdef"
    private val cfg = PushClusterConfig("https://relay.example.org", cid, ByteArray(32) { (it + 10).toByte() }, ByteArray(32) { (it + 60).toByte() })

    private inner class Rig(val test: TestScope, nodes: Set<String> = setOf("w1")) {
        val env = TestEnv(test)
        val channel = FakeWatchChannel()
        val devices = FakeWatchDevices(nodes)
        val file = File(env.dir, "watch_link.bin")
        val sealer = SoftSealer()
        val widgets = WidgetData(env.repo, env.relay, app.getSharedPreferences("w", Context.MODE_PRIVATE), env.clock)
        val clusters: List<WatchCluster> get() = channel.payloads.last().clusters

        /** Neue Instanz auf denselben Dateien: wie ein Neustart des Prozesses, zunächst ohne Oberfläche und Modell. */
        fun cold() = WatchFeed(
            test.backgroundScope, env.io, { WatchPublisher(channel, SecureFile(file, sealer)) { env.clock.instant() } }, devices,
            { widgets }, { env.repo }, { app.resources }, { prefs }, { env.clock.instant() },
        )

        /** App vorne: Modell verbunden, Uhr abgefragt. */
        fun open(): Pair<AppModel, WatchFeed> {
            val model = env.model()
            val feed = cold()
            feed.attach(model)
            test.runCurrent()
            model.onForeground()
            feed.onForeground()
            settle()
            return model to feed
        }

        fun settle() = repeat(3) {
            test.advanceTimeBy(1_100)
            test.runCurrent()
        }

        fun seed(name: String, push: PushSwitches? = null, id: UUID = UUID.nameUUIDFromBytes(name.toByteArray())): UUID {
            env.seed(testConfig(name, id = id), push = cfg.takeIf { push != null })
            if (push != null) {
                env.repo.setPush(id, push)
                env.repo.markPushSynced(id, "x")
            }
            return id
        }

        fun pulse(id: UUID, p: PulseSnapshot) {
            env.pulse(id, p)
            settle()
        }
    }

    private fun rig(nodes: Set<String> = setOf("w1"), body: suspend Rig.() -> Unit) = runTest { Rig(this, nodes).body() }

    private val details = PushSwitches.DEFAULT_NEW.copy(yellow = true, green = true, details = true)
    private val green = PulseSnapshot(PulseStatus.GREEN, 15, nodesTotal = 1, nodesReady = 1)
    private fun broken(name: String = "api") = PulseSnapshot(
        PulseStatus.YELLOW, 15, nodesTotal = 1, nodesReady = 1, crashingPods = listOf(CrashingPod("shop", name, 3, null)), podsCrashing = 1,
    )

    @Test
    fun payloadHasNoForbiddenKeys() = rig {
        val id = seed("Produktion", details)
        open()
        pulse(id, broken())
        val sent = clusters.single()
        assertEquals("Produktion", sent.name)
        assertEquals(WidgetLight.YELLOW, sent.reading?.light)
        assertEquals(listOf(WatchFault("api", "stürzt ab")), sent.faults)
        val device = env.repo.deviceId()
        assertEquals(WatchRelayAccess(cfg.relayUrl, cid, device, stateReadKey(cfg.subscribeKey, device)), sent.relay)

        val stored = String(sealer.open(file.readBytes()))
        assertTrue(stored.contains("Produktion"))
        assertFalse("verschlüsselt", String(file.readBytes(), Charsets.ISO_8859_1).contains("Produktion"))
        for (text in channel.raw + stored) {
            for (key in listOf(cfg.subscribeKey, cfg.detailKey)) {
                val base64 = Base64.getEncoder().encodeToString(key)
                for (form in listOf(base64, base64.trimEnd('='), Base64.getUrlEncoder().withoutPadding().encodeToString(key))) assertFalse(text.contains(form))
                assertFalse(text.lowercase().contains(key.joinToString("") { "%02x".format(it) }))
            }
            for (word in listOf("subscribe", "detail_key", "detailkey", "access-1", "refresh-1", "alice")) assertFalse(word, text.lowercase().contains(word))
        }
    }

    @Test
    fun deselectedAndRemovedClustersAreGone() = rig {
        val a = seed("A")
        val b = seed("B")
        val (model, feed) = open()
        assertEquals(setOf(a, b), clusters.map { it.id }.toSet())
        feed.select(a, false).join()
        assertEquals(listOf(b), clusters.map { it.id })
        model.remove(b)
        settle()
        assertEquals(emptyList<WatchCluster>(), clusters)
        for (id in listOf(a, b)) assertFalse(String(sealer.open(file.readBytes())).contains(id.toString()))
    }

    @Test
    fun newClusterIsSelected() = rig {
        val a = seed("A")
        open().second.select(a, false).join()
        // Neustart der App: Die Auswahl bleibt, der neue Cluster ist dabei.
        val b = seed("B")
        val (_, feed) = open()
        assertEquals(listOf(b), clusters.map { it.id })
        feed.select(a, true).join()
        assertEquals(setOf(a, b), clusters.map { it.id }.toSet())
        assertEquals(emptySet<UUID>(), feed.settings.value?.deselected)
    }

    @Test
    fun deselectionForgetsRemovedClusters() = rig {
        val a = seed("A")
        val b = seed("B")
        val (_, feed) = open()
        feed.select(a, false).join()
        env.repo.removeCluster(a)
        feed.select(b, false).join()
        assertEquals(setOf(b.toString()), prefs.getStringSet(WatchFeed.DESELECTED, null))
    }

    @Test
    fun clusterWithoutPushHasNoRelayAccess() = rig {
        val id = seed("Produktion")
        val (_, feed) = open()
        assertNull(clusters.single().relay)
        env.repo.savePushConfig(id, cfg)
        env.repo.setPush(id, PushSwitches.DEFAULT_NEW)
        feed.needed("w1").join()
        assertNull("noch nicht angemeldet", clusters.single().relay)
        env.repo.markPushSynced(id, "x")
        feed.needed("w1").join()
        assertNotNull(clusters.single().relay)
        env.repo.setPush(id, ClusterRow.PUSH_OFF)
        feed.needed("w1").join()
        assertNull("alle Schalter aus", clusters.single().relay)
    }

    @Test
    fun demoIsMarkedAndEnds() = rig {
        val id = seed("Echt", details)
        val (model, _) = open()
        model.startDemo()
        settle()
        val demo = channel.payloads.last()
        assertTrue(demo.demo)
        assertEquals(setOf("Produktion", "Staging", "docker-lab"), demo.clusters.map { it.name }.toSet())
        assertTrue(demo.clusters.none { it.id == id || it.relay != null })
        model.endDemo()
        settle()
        assertFalse(channel.payloads.last().demo)
        assertEquals(listOf(id), clusters.map { it.id })
        assertTrue("nie eigene Cluster als Demo oder umgekehrt", channel.payloads.all { p -> p.clusters.all { (it.id == id) != p.demo } })
    }

    /** Demo offen und App im Hintergrund: Die Uhr bekommt die eigenen Cluster, sonst bliebe ein echtes Rot verdeckt. */
    @Test
    fun backgroundDuringTheDemoSendsTheRealClusters() = rig {
        val id = seed("Echt")
        val (model, feed) = open()
        model.startDemo()
        settle()
        assertTrue(channel.payloads.last().demo)
        feed.onBackground(model.ownRows())
        model.onBackground()
        settle()
        assertFalse(channel.payloads.last().demo)
        assertEquals(listOf(id), clusters.map { it.id })
        model.onForeground()
        feed.onForeground()
        settle()
        assertTrue("wieder vorne", channel.payloads.last().demo)
    }

    /** Auch vor Ablauf der 5 Minuten, und mit dem Stand von vor dem Trennen. */
    @Test
    fun backgroundSendsTheLatestReading() = rig {
        val id = seed("Echt")
        val (model, feed) = open()
        pulse(id, green)
        val first = clusters.single().reading!!.at
        pulse(id, green)
        assertEquals("reine Zeit wartet", first, clusters.single().reading!!.at)
        feed.onBackground(model.ownRows())
        model.onBackground()
        settle()
        assertTrue(clusters.single().reading!!.at > first)
        assertEquals(WidgetLight.GREEN, clusters.single().reading!!.light)
    }

    @Test
    fun updateProgressIsText() = rig {
        val id = seed("Echt")
        open()
        pulse(id, broken().copy(platformUpdate = PlatformUpdate(null, 3, 14)))
        val c = clusters.single()
        assertEquals(WidgetLight.UPDATING, c.reading?.light)
        assertEquals("3 von 14 Nodes", c.updateText)
        assertEquals(emptyList<WatchFault>(), c.faults)
    }

    // Uhr meldet sich, auch bei kaltem Prozess

    @Test
    fun ackAndNeedWorkWithoutTheUi() = rig {
        val id = seed("Echt", details)
        open()
        val sent = channel.payloads.last()
        cold().acknowledged("w1", sent.epoch, sent.seq).join()
        assertFalse(channel.pending)
        cold().needed("w1").join()
        assertTrue(channel.pending)
        assertEquals(sent.seq + 1, channel.payloads.last().seq)
        assertEquals(listOf(id), clusters.map { it.id })
    }

    /** Die zweite Uhr ist dem Handy bekannt, aber gerade nicht verbunden: Die Daten bleiben für sie liegen. */
    @Test
    fun secondWatchKeepsTheData() = rig(setOf("w1", "w2")) {
        seed("Echt")
        val (_, feed) = open()
        val sent = channel.payloads.last()
        feed.acknowledged("w1", sent.epoch, sent.seq).join()
        assertTrue(channel.pending)
        devices.failure = unavailable
        feed.acknowledged("w2", sent.epoch, sent.seq).join()
        assertTrue("welche Uhren es gibt, ist unklar", channel.pending)
        devices.failure = null
        feed.onForeground().join()
        assertFalse(channel.pending)
    }

    /** Nach einer Bitte hat der aktuelle Stand das letzte Wort, auch wenn seine Übertragung zuvor scheiterte. */
    @Test
    fun needEndsWithTheCurrentSelection() = rig {
        val a = seed("A")
        val b = seed("B")
        val (_, feed) = open()
        channel.failure = unavailable
        feed.select(a, false).join()
        channel.failure = null
        feed.needed("w1").join()
        assertEquals(listOf(b), clusters.map { it.id })
    }

    @Test
    fun watchAppInstalledLater() = rig(emptySet()) {
        seed("Echt")
        val (_, feed) = open()
        assertEquals(0, channel.raw.size)
        assertFalse(feed.settings.value!!.installed)
        assertFalse("nichts angelegt", file.exists())
        devices.nodes = setOf("w1")
        feed.watchesChanged().join()
        assertEquals(1, channel.raw.size)
        assertTrue(feed.settings.value!!.installed)
    }

    @Test
    fun forgetWhenWatchAppIsGone() = rig {
        seed("Geheim", details)
        val (model, feed) = open()
        assertTrue(String(sealer.open(file.readBytes())).contains("Geheim"))
        devices.nodes = emptySet()
        feed.watchesChanged().join()
        assertFalse(feed.settings.value!!.installed)
        assertFalse(String(sealer.open(file.readBytes())).contains("Geheim"))
        assertFalse(channel.pending)
        val count = channel.raw.size
        feed.onBackground(model.ownRows()).join()
        settle()
        assertEquals(count, channel.raw.size)
    }

    // Kein Wear OS

    private val unavailable = ApiException(Status(ConnectionResult.API_UNAVAILABLE))

    @Test
    fun missingWearableApiStaysSilent() = rig {
        val id = seed("Echt", details)
        devices.failure = unavailable
        channel.failure = unavailable
        val (model, feed) = open()
        pulse(id, broken())
        assertEquals("App läuft normal", Light.YELLOW, model.clusters.value.single().light)
        assertTrue(widgets.publish(mapOf(id to WidgetReading(WidgetLight.YELLOW, env.clock.instant()))))
        assertEquals("keine Seite „Uhr“", false, feed.settings.value?.installed)
        assertEquals(emptySet<WatchNotice>(), feed.mutedNotices())
        assertFalse(feed.wantsPush(PushNotice(cid, PushStatus.RED, "x")))
        repeat(3) {
            feed.onBackground(model.ownRows())
            feed.onForeground()
            settle()
        }
        assertEquals("keine wiederholten Versuche", 1, devices.calls)
        assertFalse(file.exists())
        assertNull(model.problem.value)
        assertTrue(prefs.all.keys.none { it.startsWith("watch.") })
    }

    private fun connection(code: Int) = ApiException(Status(ConnectionResult(code), "x"))

    /** Nur wo es wirklich keine Anbindung gibt, fragt die App nie wieder. */
    @Test
    fun missingPlayServicesAreAskedOnlyOnce() {
        val codes = listOf(ConnectionResult.API_UNAVAILABLE, ConnectionResult.SERVICE_MISSING, ConnectionResult.SERVICE_INVALID, ConnectionResult.SERVICE_DISABLED)
        for (e in codes.map(::connection) + codes.map { ApiException(Status(it)) }) {
            rig {
                devices.failure = e
                val (_, feed) = open()
                feed.onForeground().join()
                assertEquals("$e", 1, devices.calls)
            }
        }
    }

    @Test
    fun temporaryFailureIsRetriedAtTheNextForeground() {
        val codes = listOf(ConnectionResult.SERVICE_UPDATING, ConnectionResult.SERVICE_VERSION_UPDATE_REQUIRED, ConnectionResult.TIMEOUT, ConnectionResult.NETWORK_ERROR)
        for (e in codes.map(::connection) + java.io.IOException("timeout")) {
            rig {
                seed("Echt")
                devices.failure = e
                val (_, feed) = open()
                assertEquals("von selbst kein zweiter Versuch", 1, devices.calls)
                devices.failure = null
                feed.onForeground().join()
                assertTrue("$e", feed.settings.value!!.installed)
                assertEquals(1, channel.raw.size)
            }
        }
    }

    /** Langsamer Kaltstart: vor dem fertigen Modell vorne, kurz weg, wieder vorne. */
    @Test
    fun foregroundAndBackgroundKeepTheirOrderDuringAColdStart() = rig {
        seed("Echt")
        val feed = cold()
        val host = ModelHost(test.backgroundScope, env.io) { env.model() }
        host.onForeground(feed)
        host.onBackground(feed)
        host.onForeground(feed)
        settle()
        val model = host.value.value!!
        feed.attach(model)
        model.startDemo()
        settle()
        assertTrue("sichtbar: Die Demo gilt", channel.payloads.last().demo)
    }

    /** Uhr-App bei geschlossener Handy-App installiert: Farbe aus der letzten Ablesung für die Widgets, mit deren Zeit. */
    @Test
    fun coldProcessFallsBackToTheLastAppReading() = rig {
        val id = seed("Echt", details)
        val at = env.clock.instant().minusSeconds(600)
        widgets.publish(mapOf(id to WidgetReading(WidgetLight.RED, at)))
        val feed = cold()
        feed.watchesChanged().join()
        val c = clusters.single()
        assertEquals(WidgetReading(WidgetLight.RED, at), c.reading)
        assertEquals(emptyList<WatchFault>() to 0, c.faults to c.moreFaults)
        assertNull(c.faultsAt)
        // Eine Mitteilung danach bringt ihre Fehler trotzdem mit.
        val reported = env.clock.instant()
        env.relay.state = ClusterRelayState(null, reported, null, Light.RED)
        pushed(feed, red())
        assertEquals(reported, clusters.single().faultsAt)
        assertEquals(1, clusters.single().faults.size)
    }

    /** Was die Uhr schon weiß, samt Fehlern, geht der Ablesung der Widgets vor. */
    @Test
    fun fallbackDoesNotDropKnownFaults() = rig {
        val id = seed("Echt")
        open()
        pulse(id, broken())
        widgets.publish(mapOf(id to clusters.single().reading!!))
        cold().needed("w1").join()
        assertEquals(1, clusters.single().faults.size)
    }

    /** Bestätigt, als die Ablage nicht lesbar war: Der nächste Vordergrund liest die Bestätigung nach, aber nur, wenn eine fehlt. */
    @Test
    fun lostAckIsReadAtTheNextForeground() = rig {
        seed("Echt")
        val (_, feed) = open()
        val sent = channel.payloads.last()
        devices.acks = listOf(WatchMessage.Ack("w1", sent.epoch, sent.seq))
        devices.ackCalls = 0
        settle()
        assertEquals("kein Nachfragen nebenher", 0, devices.ackCalls)
        feed.onForeground().join()
        assertEquals(1, devices.ackCalls)
        assertFalse(channel.pending)
        feed.onForeground().join()
        assertEquals("erledigt", 1, devices.ackCalls)
        assertEquals(1, channel.raw.size)
    }

    /** Mit bekannter Uhr ist ein Fehler vorübergehend: Es bleibt, wie es war, und beim nächsten Mal geht es weiter. */
    @Test
    fun knownWatchSurvivesATemporaryFailure() = rig {
        seed("Echt")
        val (_, feed) = open()
        devices.failure = unavailable
        feed.watchesChanged().join()
        assertTrue(feed.settings.value!!.installed)
        devices.failure = null
        val calls = devices.calls
        feed.onForeground().join()
        assertEquals(calls + 1, devices.calls)
    }

    // Mitteilungen

    @Test
    fun mutedNotices() = rig(emptySet()) {
        seed("Echt")
        val (_, feed) = open()
        assertEquals("ohne Uhr-App bleibt alles, wie es war", emptySet<WatchNotice>(), feed.mutedNotices())
        devices.nodes = setOf("w1")
        feed.watchesChanged().join()
        assertEquals("nur Status", WatchNotice.entries.toSet() - WatchNotice.STATUS, feed.mutedNotices())
        feed.setNotice(WatchNotice.CVE, true)
        feed.setNotice(WatchNotice.STATUS, false)
        val expected = setOf(WatchNotice.STATUS, WatchNotice.CERT, WatchNotice.NODE, WatchNotice.SUPPORT)
        assertEquals(expected, feed.mutedNotices())
        assertEquals("kalter Prozess", expected, cold().mutedNotices())
    }

    private fun seal(json: String): String {
        val nonce = ByteArray(12) { 5 }
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.ENCRYPT_MODE, SecretKeySpec(cfg.detailKey, "AES"), GCMParameterSpec(128, nonce))
        c.updateAAD(cid.toByteArray())
        return Base64.getEncoder().encodeToString(nonce + c.doFinal(json.toByteArray()))
    }

    private fun red() = PushNotice(cid, PushStatus.RED, seal("""{"nodes_not_ready":2,"names":["worker-4"]}"""))

    /** Wie der Empfänger der Widgets: erst den Relay fragen, dann an die Uhr geben. */
    private suspend fun Rig.pushed(feed: WatchFeed, n: PushNotice) {
        val asked = env.clock.instant()
        widgets.refreshAfterPush(n)
        feed.afterPush(n, asked).join()
    }

    /** App schläft, Prozess kalt: Name und Fehlerart gehen mit der Zeit der Meldung hinaus. */
    @Test
    fun pushFaultsReachTheWatch() = rig {
        val id = seed("Echt", details)
        open()
        val reported = env.clock.instant().minusSeconds(3)
        env.relay.state = ClusterRelayState(null, reported, null, Light.RED)
        val feed = cold()
        assertTrue(feed.wantsPush(red()))
        pushed(feed, red())
        val c = clusters.single()
        assertEquals(id, c.id)
        assertEquals(WidgetReading(WidgetLight.RED, reported), c.reading)
        assertEquals(reported, c.faultsAt)
        assertEquals(listOf(WatchFault("worker-4", "nicht bereit")), c.faults)
        assertEquals(1, c.moreFaults)
        assertNotNull(c.relay)
    }

    /** Der Relay-Stand liegt auf Millisekunden gerundet in der Ablage, die Uhrzeit davor ist genauer. */
    @Test
    fun relayAnswerInTheSameMillisecondCounts() = rig {
        seed("Echt", details)
        open()
        val feed = cold()
        val at = env.clock.instant()
        env.relay.state = ClusterRelayState(null, at, null, Light.RED)
        widgets.refreshAfterPush(red())
        feed.afterPush(red(), at.plusMillis(1)).join()
        assertEquals("ältere Antwort", emptyList<WatchFault>(), clusters.single().faults)
        feed.afterPush(red(), at.plusNanos(999_000)).join()
        assertEquals(1, clusters.single().faults.size)
    }

    /** Eine Bitte ergibt genau ein Paket, und zwar das aktuelle. */
    @Test
    fun needSendsOnePayload() = rig {
        val a = seed("A")
        val b = seed("B")
        open()
        val count = channel.raw.size
        env.repo.removeCluster(a)
        cold().needed("w1").join()
        assertEquals(count + 1, channel.raw.size)
        assertEquals(listOf(b), clusters.map { it.id })
    }

    @Test
    fun pushWithOtherRelayColourSendsNoFaults() = rig {
        seed("Echt", details)
        open()
        val count = channel.raw.size
        val reading = clusters.single().reading
        val feed = cold()
        val at = env.clock.instant()
        for (state in listOf(
            ClusterRelayState(null, at, null, Light.GREEN),
            ClusterRelayState(null, at, null, null),
        )) {
            env.relay.state = state
            pushed(feed, red())
        }
        env.relay.state = ClusterRelayState(null, at, null, Light.RED)
        widgets.refreshAfterPush(red())
        advance(5)
        env.relay.stateFailure = PushError.OFFLINE
        pushed(feed, red()) // nur eine ältere Antwort bekannt
        assertEquals("jede Mitteilung lässt die Uhr nachsehen", count + 3, channel.raw.size)
        for (p in channel.payloads.takeLast(3)) {
            assertEquals(emptyList<WatchFault>(), p.clusters.single().faults)
            assertEquals("auch die Farbe nicht übernommen", reading, p.clusters.single().reading)
        }
    }

    /** Was die App nach der Meldung selbst sah, ersetzt eine verspätete Mitteilung nicht. */
    @Test
    fun latePushDoesNotReplaceANewerReading() = rig {
        val id = seed("Echt", details)
        val (model, feed) = open()
        val reported = env.clock.instant()
        settle()
        pulse(id, broken())
        feed.onBackground(model.ownRows())
        settle()
        val count = channel.raw.size
        val before = clusters
        env.relay.state = ClusterRelayState(null, reported, null, Light.RED)
        pushed(cold(), red())
        assertEquals(count + 1, channel.raw.size)
        assertEquals("unverändert", before, clusters)
    }

    @Test
    fun pushWithoutDetailsHasNoFaultsAndDeselectedClusterSendsNothing() = rig {
        val id = seed("Echt", details.copy(details = false))
        val (_, feed) = open()
        env.relay.state = ClusterRelayState(null, env.clock.instant(), null, Light.RED)
        val count = channel.raw.size
        pushed(feed, red())
        assertEquals(count + 1, channel.raw.size)
        assertEquals("„Details mitsenden“ aus", emptyList<WatchFault>(), clusters.single().faults)
        env.repo.setPush(id, details)
        feed.select(id, false).join()
        val deselected = channel.raw.size
        pushed(feed, red())
        assertEquals(deselected, channel.raw.size)
        assertEquals(emptyList<WatchCluster>(), clusters)
        assertFalse("Hinweis", feed.wantsPush(red().copy(status = PushStatus.NOTICE_NEW, kind = "cve")))
        assertTrue("ohne Details", feed.wantsPush(red().copy(details = null)))
    }

    /** Jede Statusmitteilung lässt die Uhr nachsehen: ein Paket, auch unverändert, ohne Fehler zu erfinden. */
    @Test
    fun everyStatusPushSendsOnePayload() = rig {
        seed("Echt", details)
        val (model, _) = open()
        val feed = cold()
        env.relay.state = ClusterRelayState(null, env.clock.instant(), null, Light.GREEN)
        val before = clusters.map { it.copy(reading = null) to it.reading }
        val known = before.map { it.first to WidgetReading(WidgetLight.GREEN, env.clock.instant()) }
        var seen = false
        for (s in listOf(PushStatus.RED, PushStatus.YELLOW, PushStatus.GREEN, PushStatus.UNREACHABLE, PushStatus.NOT_AWAKE, PushStatus.REACHABLE)) {
            val count = channel.raw.size
            seen = seen || s == PushStatus.GREEN
            assertTrue("$s", feed.wantsPush(PushNotice(cid, s, null)))
            pushed(feed, PushNotice(cid, s, null))
            assertEquals("$s", count + 1, channel.raw.size)
            assertEquals("$s: nur die Farbe, die auch der Relay nennt", if (seen) known else before, clusters.map { it.copy(reading = null) to it.reading })
        }
        val count = channel.raw.size
        for (s in listOf(PushStatus.NOTICE_NEW, PushStatus.NOTICE_RESOLVED, PushStatus.UNKNOWN)) {
            assertFalse("$s", feed.wantsPush(PushNotice(cid, s, null)))
            pushed(feed, PushNotice(cid, s, null))
        }
        pushed(feed, PushNotice("f".repeat(32), PushStatus.GREEN, null)) // unbekannter Cluster
        assertEquals(count, channel.raw.size)

        // App vorne: auch dann genau eins, mit dem, was sie selbst sieht.
        val open = cold()
        open.attach(model)
        open.onForeground()
        settle()
        val live = channel.raw.size
        pushed(open, red())
        assertEquals(live + 1, channel.raw.size)
        model.startDemo()
        settle()
        val demo = channel.raw.size
        pushed(open, PushNotice(cid, PushStatus.GREEN, null))
        assertEquals("Demo vorne", demo, channel.raw.size)
    }

    /** Die Uhr fragt den Relay höchstens einmal je Minute: Die neue Farbe muss deshalb schon im Paket stehen, auch ohne Details. */
    @Test
    fun pushWithoutDetailsCarriesTheColour() = rig {
        seed("Echt", details.copy(details = false))
        open()
        val feed = cold()
        for ((push, light, updating, shown) in listOf(
            listOf(PushStatus.RED, Light.RED, false, WidgetLight.RED), listOf(PushStatus.GREEN, Light.GREEN, false, WidgetLight.GREEN),
            listOf(PushStatus.YELLOW, Light.YELLOW, false, WidgetLight.YELLOW), listOf(PushStatus.YELLOW, Light.YELLOW, true, WidgetLight.UPDATING),
            listOf(PushStatus.RED, Light.RED, true, WidgetLight.RED), listOf(PushStatus.GREEN, Light.GREEN, true, WidgetLight.UPDATING),
        )) {
            advance(60)
            val reported = env.clock.instant().minusSeconds(3)
            env.relay.state = ClusterRelayState(null, reported, null, light as Light, updating = updating as Boolean)
            pushed(feed, PushNotice(cid, push as PushStatus, null))
            val c = clusters.single()
            assertEquals("$push $updating", WidgetReading(shown as WidgetLight, reported), c.reading)
            assertEquals("$push", emptyList<WatchFault>() to 0, c.faults to c.moreFaults)
            assertNull("$push", c.faultsAt)
        }
    }

    @Test
    fun greenPushRemovesOldFaults() = rig {
        seed("Echt", details)
        open()
        val feed = cold()
        env.relay.state = ClusterRelayState(null, env.clock.instant(), null, Light.RED)
        pushed(feed, red())
        assertEquals(1, clusters.single().faults.size)
        advance(40)
        val reported = env.clock.instant()
        env.relay.state = ClusterRelayState(null, reported, null, Light.GREEN)
        pushed(feed, PushNotice(cid, PushStatus.GREEN, null))
        val c = clusters.single()
        assertEquals(WidgetReading(WidgetLight.GREEN, reported), c.reading)
        assertEquals(emptyList<WatchFault>() to 0, c.faults to c.moreFaults)
        assertNull(c.faultsAt)
    }

    /** Dieselbe Meldung noch einmal, diesmal ohne lesbare Details: Was wir über sie schon wissen, bleibt. */
    @Test
    fun repeatedPushWithoutDetailsKeepsKnownFaults() = rig {
        seed("Echt", details)
        open()
        val feed = cold()
        env.relay.state = ClusterRelayState(null, env.clock.instant(), null, Light.RED)
        pushed(feed, red())
        val before = clusters
        pushed(feed, red().copy(details = null))
        assertEquals(1, before.single().faults.size)
        assertEquals(before, clusters)
    }

    /** Dieselbe Mitteilung zweimal: Fehler und Zeit gleich, trotzdem soll die Uhr nachsehen. */
    @Test
    fun repeatedPushWithTheSameFaultsIsSentAgain() = rig {
        seed("Echt", details)
        open()
        env.relay.state = ClusterRelayState(null, env.clock.instant(), null, Light.RED)
        val feed = cold()
        pushed(feed, red())
        val count = channel.raw.size
        val before = clusters
        pushed(feed, red())
        assertEquals(count + 1, channel.raw.size)
        assertEquals(before, clusters)
    }

    /** Dokumentiert: `*` für Elemente anderer Geräte; löschen nur das eigene, mit der Kennung dieses Handys. */
    @Test
    fun dataItemAddresses() {
        assertEquals("wear://*/kp/ack", itemsOfAnyNode("/kp/ack").toString())
        assertEquals("wear://a1b2/kp/state", itemOf("a1b2", "/kp/state").toString())
    }

    private fun Rig.advance(seconds: Long) {
        test.advanceTimeBy(seconds * 1000)
        test.runCurrent()
    }

    // Verbindung zur Uhr

    @Test
    fun messagesAreParsedStrictly() {
        val epoch = UUID.randomUUID()
        fun uri(path: String, host: String = "w1") = Uri.parse("wear://$host$path")
        fun ack(e: String? = epoch.toString(), seq: Any? = 3L) = DataMap().apply {
            e?.let { putString("epoch", it) }
            when (seq) {
                is Long -> putLong("seq", seq)
                is Int -> putInt("seq", seq)
                is String -> putString("seq", seq)
            }
        }
        fun need(id: String? = UUID.randomUUID().toString()) = DataMap().apply { id?.let { putString("id", it) } }

        assertEquals(WatchMessage.Ack("w1", epoch, 3), WatchMessage.parse(uri("/kp/ack"), ack()))
        assertEquals(WatchMessage.Need("w1"), WatchMessage.parse(uri("/kp/need"), need()))
        for ((u, m) in listOf(
            uri("/kp/state") to ack(), uri("/kp/ack/x") to ack(), uri("/kp/ack", "") to ack(), Uri.parse("http://w1/kp/ack") to ack(),
            uri("/kp/ack") to ack(e = null), uri("/kp/ack") to ack(e = "x"), uri("/kp/ack") to ack(e = "1-1-1-1-1"),
            uri("/kp/ack") to ack(seq = null), uri("/kp/ack") to ack(seq = 0L), uri("/kp/ack") to ack(seq = 3), uri("/kp/ack") to ack(seq = "3"),
            uri("/kp/ack") to ack().apply { putString("open", "x") },
            uri("/kp/need") to need(null), uri("/kp/need") to need("x"), uri("/kp/need") to ack(),
        )) assertNull("$u $m", WatchMessage.parse(u, m))
    }

    /** Der Dienst ist offen, damit die Play-Dienste ihn erreichen; geweckt wird er nur für unsere Pfade. */
    @Test
    fun listenerIsOnlyWokenForItsPaths() {
        val data = "com.google.android.gms.wearable.DATA_CHANGED"
        val capability = "com.google.android.gms.wearable.CAPABILITY_CHANGED"
        fun wakes(action: String, uri: String) = app.packageManager
            .queryIntentServices(Intent(action, Uri.parse(uri)).setPackage(app.packageName), 0)
            .any { it.serviceInfo.name == WatchLink::class.java.name }
        assertTrue(wakes(data, "wear://w1/kp/ack"))
        assertTrue(wakes(data, "wear://w1/kp/need"))
        assertTrue(wakes(capability, "wear://w1/kube_pulse_watch"))
        assertFalse(wakes(data, "wear://w1/kp/state"))
        assertFalse(wakes(data, "wear://w1/kp/ack/x"))
        assertFalse(wakes(capability, "wear://w1/kube_pulse_phone"))
        assertFalse(wakes("com.google.android.gms.wearable.MESSAGE_RECEIVED", "wear://w1/kp/ack"))
        assertTrue(app.packageManager.getServiceInfo(ComponentName(app, WatchLink::class.java), 0).exported)
        assertEquals(listOf("kube_pulse_phone"), app.resources.getStringArray(R.array.android_wear_capabilities).toList())
    }

    /** Ohne die Fähigkeit findet die Uhr das Handy nicht. Der Release-Build beachtet `keep` nur unter `res/raw`. */
    @Test
    fun capabilitySurvivesTheReleaseBuild() {
        val keep = java.io.File("src/main/res/raw/keep.xml")
        assertTrue("fehlt: $keep", keep.isFile)
        val root = javax.xml.parsers.DocumentBuilderFactory.newInstance().apply { isNamespaceAware = true }.newDocumentBuilder().parse(keep).documentElement
        assertEquals("@array/android_wear_capabilities", root.getAttributeNS("http://schemas.android.com/tools", "keep"))
    }

    /** Echte Anbindung auf einem Gerät ohne Play-Dienste (Robolectric): Ausnahme statt Absturz oder Hängen. */
    @Test
    fun realDataLayerFailsCleanlyWithoutPlayServices() = kotlinx.coroutines.runBlocking<Unit> {
        val layer = DataLayer(app)
        for (call in listOf<suspend () -> Unit>({ layer.watches() }, { layer.push("{}") }, { layer.clear() })) {
            val r = runCatching { kotlinx.coroutines.withContext(kotlinx.coroutines.Dispatchers.IO) { call() } }
            assertTrue("${r.exceptionOrNull()}", r.exceptionOrNull() is Exception)
            assertFalse(r.exceptionOrNull() is kotlinx.coroutines.CancellationException)
        }
    }

    @Test
    fun noNamesInToString() {
        assertFalse(WatchSettings(setOf("w1"), emptySet(), emptySet()).toString().contains("w1"))
    }
}
