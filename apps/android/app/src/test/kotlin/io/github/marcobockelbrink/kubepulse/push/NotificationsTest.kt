package io.github.marcobockelbrink.kubepulse.push

import android.Manifest
import android.app.Application
import android.app.NotificationManager
import android.app.PendingIntent
import androidx.core.app.NotificationCompat
import androidx.test.core.app.ApplicationProvider
import io.github.marcobockelbrink.kubepulse.MainActivity
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.model.SoftSealer
import io.github.marcobockelbrink.kubepulse.model.testConfig
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.store.StoredChain
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import java.io.File
import java.nio.file.Files
import java.security.SecureRandom
import java.time.Instant
import java.util.Base64
import java.util.Locale
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

/** Text und Anzeige einer FCM-Datennachricht (`cid`, `st`, `d`); der Name kommt nur aus der Ablage. */
@RunWith(RobolectricTestRunner::class)
class NotificationsTest {
    private val app: Application = ApplicationProvider.getApplicationContext()
    private val cid = "0123456789abcdef0123456789abcdef"
    private val cfg = PushClusterConfig("https://relay.example.org", cid, ByteArray(32) { 1 }, ByteArray(32) { 7 })

    private fun repo(): ClusterRepository {
        val dir: File = Files.createTempDirectory("kp-push").toFile()
        return ClusterRepository(SecureFile(File(dir, "store.bin"), SoftSealer())) {}.also { check(it.open()) }
    }

    private fun seed(repo: ClusterRepository, name: String, switches: PushSwitches): ClusterRecord {
        val now = Instant.ofEpochSecond(1_800_000_000)
        val record = ClusterRecord(testConfig(name), now, now.plusSeconds(86_400), null, switches)
        repo.putCluster(record, StoredChain(listOf(byteArrayOf(9)), now.plusSeconds(86_400)))
        repo.savePushConfig(record.id, cfg)
        return record
    }

    /** Wie `pushproto.SealDetails` (Go): Base64(Nonce ‖ Ciphertext ‖ Tag), AAD = cluster_id. */
    private fun seal(key: ByteArray, aad: String, json: String): String {
        val nonce = ByteArray(12).also { SecureRandom().nextBytes(it) }
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.ENCRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(128, nonce))
        c.updateAAD(aad.toByteArray())
        return Base64.getEncoder().encodeToString(nonce + c.doFinal(json.toByteArray()))
    }

    @Test
    fun messageForUnknownClusterShowsGenericText() {
        val repo = repo()
        seed(repo, "Produktion", PushSwitches.DEFAULT_NEW)
        val other = "fedcba9876543210fedcba9876543210"
        val data = mapOf("cid" to other, "st" to "red", "d" to seal(cfg.detailKey, other, """{"nodes_not_ready":1}"""))

        val de = PushNotifications.content(data, repo, Locale.GERMAN)!!
        assertEquals("Ein Cluster hat seinen Status geändert", de.title)
        assertEquals("", de.text)
        assertEquals(other, de.tag)
        assertNull("öffnet nur die App", de.cluster)
        assertEquals("A cluster changed its status", PushNotifications.content(data, repo, Locale.ENGLISH)!!.title)

        // Ablage nicht lesbar (z. B. Schlüssel weg): ebenfalls der allgemeine Text, kein Absturz.
        val closed = ClusterRepository(SecureFile(File(Files.createTempDirectory("kp-x").toFile(), "s.bin"), SoftSealer()), userUnlocked = { false }) {}
        assertEquals("Ein Cluster hat seinen Status geändert", PushNotifications.content(mapOf("cid" to cid, "st" to "red"), closed, Locale.GERMAN)!!.title)

        // Keine cluster_id: keine Nachricht von unserem Relay, nichts anzeigen.
        assertNull(PushNotifications.content(mapOf("cid" to "x", "st" to "red"), repo, Locale.GERMAN))
    }

    @Test
    fun messageShowsNameAndDetails() {
        val repo = repo()
        val record = seed(repo, "Produktion", PushSwitches(red = true, yellow = false, green = false, details = true))
        val d = seal(cfg.detailKey, cid, """{"nodes_not_ready":1,"pods_crashing":2,"names":["node-a","web-7d9f"]}""")
        val data = mapOf("cid" to cid, "st" to "red", "d" to d)

        val content = PushNotifications.content(data, repo, Locale.GERMAN)!!
        assertEquals("Produktion ist rot", content.title)
        assertEquals("1 Node nicht bereit, 2 Pods im Crash-Loop: node-a, web-7d9f", content.text)
        assertEquals(cid, content.tag)
        assertEquals(record.id, content.cluster)

        // Hängende Pods (neuerer Agent) stehen mit im Text.
        val stuck = seal(cfg.detailKey, cid, """{"nodes_not_ready":1,"pods_crashing":0,"pods_stuck":2,"names":["loki-0"]}""")
        assertEquals("1 Node nicht bereit, 2 Pods hängen: loki-0", PushNotifications.content(mapOf("cid" to cid, "st" to "red", "d" to stuck), repo, Locale.GERMAN)!!.text)

        val forged = mapOf("cid" to cid, "st" to "red", "d" to seal(ByteArray(32) { 3 }, cid, """{"nodes_not_ready":9}"""))
        PushNotifications.content(forged, repo, Locale.GERMAN)!!.let {
            assertEquals("Produktion ist rot", it.title)
            assertEquals("", it.text)
        }

        // Anzeige: Kanal „Cluster-Status“ (hohe Wichtigkeit), eine Meldung je Cluster (Tag = cid), Tipp öffnet das Detail.
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        PushNotifications.show(app, content)
        PushNotifications.show(app, content.copy(title = "Produktion ist wieder grün"))
        val nm = app.getSystemService(NotificationManager::class.java)
        val channel = nm.getNotificationChannel(PushNotifications.CHANNEL)
        assertEquals(NotificationManager.IMPORTANCE_HIGH, channel.importance)
        assertEquals(app.getString(R.string.push_channel), channel.name.toString())
        val shown = shadowOf(nm).activeNotifications
        assertEquals("ersetzt statt gestapelt", 1, shown.size)
        assertEquals(cid, shown.single().tag)
        val n = shown.single().notification
        assertEquals(PushNotifications.CHANNEL, n.channelId)
        assertEquals("Produktion ist wieder grün", n.extras.getString(NotificationCompat.EXTRA_TITLE))
        val intent = shadowOf(n.contentIntent as PendingIntent).savedIntent
        assertEquals(MainActivity::class.java.name, intent.component?.className)
        assertEquals(record.id.toString(), intent.getStringExtra(PushNotifications.EXTRA_CLUSTER))
        // Sperrbildschirm: öffentliche Fassung ohne Namen (Robolectric läuft auf Englisch).
        assertEquals("A cluster changed its status", n.publicVersion.extras.getString(NotificationCompat.EXTRA_TITLE))
    }

    @Test
    fun noticeForSwitchedOffClusterIsDropped() {
        val repo = repo()
        seed(repo, "Produktion", PushSwitches(red = true, yellow = false, green = false, details = false))

        // Gelb ist aus: der Relay hätte sie nicht schicken sollen (alte Anmeldung) – nicht anzeigen.
        assertNull(PushNotifications.content(mapOf("cid" to cid, "st" to "yellow"), repo, Locale.GERMAN))
        assertNull(PushNotifications.content(mapOf("cid" to cid, "st" to "green"), repo, Locale.GERMAN))
        // Rot ist an: angezeigt.
        assertEquals("Produktion ist rot", PushNotifications.content(mapOf("cid" to cid, "st" to "red"), repo, Locale.GERMAN)!!.title)
    }

    @Test
    fun noticeForRemovedClusterIsDropped() {
        val repo = repo()
        val record = seed(repo, "Produktion", PushSwitches.DEFAULT_NEW)
        repo.removeCluster(record.id) // Abmeldung beim Relay vorgemerkt (z. B. offline)

        assertNull(PushNotifications.content(mapOf("cid" to cid, "st" to "red"), repo, Locale.GERMAN))
        // Völlig unbekannte cluster_id: weiter der allgemeine Text.
        val other = "fedcba9876543210fedcba9876543210"
        assertEquals("Ein Cluster hat seinen Status geändert", PushNotifications.content(mapOf("cid" to other, "st" to "red"), repo, Locale.GERMAN)!!.title)
    }
}
