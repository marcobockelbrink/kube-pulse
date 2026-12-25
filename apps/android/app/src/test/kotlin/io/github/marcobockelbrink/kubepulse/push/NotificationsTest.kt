package io.github.marcobockelbrink.kubepulse.push

import io.github.marcobockelbrink.kubepulse.watch.WatchNotice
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

    /** Hinweise zu Sicherheitslücken: Name und Kurztext wie iOS, eigene Meldung je Art (Tag `<cid>-cve`). */
    @Test
    fun cveNoticeHasItsOwnNotification() {
        val repo = repo()
        val record = seed(repo, "Produktion", PushSwitches.DEFAULT_NEW.copy(details = true))
        val blob = seal(cfg.detailKey, "$cid/cve", """{"id":"CVE-2025-1767","c":"kubelet","s":"high","v":"1.31.2×6","f":"1.31.6"}""")
        val data = mapOf("cid" to cid, "st" to "notice_new", "k" to "cve", "n" to "1", "lvl" to "high", "d" to blob)

        val content = PushNotifications.content(data, repo, Locale.GERMAN)!!
        assertEquals("Cluster Produktion", content.title)
        assertEquals("CVE-2025-1767 (hoch) in kubelet 1.31.2×6, behoben in 1.31.6", content.text)
        assertEquals("$cid-cve", content.tag)
        assertEquals(record.id, content.cluster)

        // Status und Hinweis ersetzen sich nicht gegenseitig.
        val status = PushNotifications.content(mapOf("cid" to cid, "st" to "red"), repo, Locale.GERMAN)!!
        assertEquals(cid, status.tag)
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        PushNotifications.show(app, status)
        PushNotifications.show(app, content)
        val nm = app.getSystemService(NotificationManager::class.java)
        assertEquals(setOf(cid, "$cid-cve"), shadowOf(nm).activeNotifications.map { it.tag }.toSet())
        // Sperrbildschirm: allgemeiner Text des Hinweises (Robolectric läuft auf Englisch).
        val shown = shadowOf(nm).activeNotifications.first { it.tag == "$cid-cve" }.notification
        assertEquals("New notice about a cluster", shown.publicVersion.extras.getString(NotificationCompat.EXTRA_TITLE))
        // Entfernen des Clusters nimmt beide weg.
        PushNotifications.cancel(app, cid)
        assertEquals(0, shadowOf(nm).activeNotifications.size)
    }

    @Test
    fun cveNoticeFallsBackToTheCount() {
        val repo = repo()
        seed(repo, "Produktion", PushSwitches.DEFAULT_NEW.copy(details = true))
        val count = mapOf("cid" to cid, "st" to "notice_new", "k" to "cve", "n" to "4", "lvl" to "critical")
        // Kaputter Blob, fremder Schlüssel, falsche Art im AAD: Anzahl-Text, nie Unsinn.
        for (d in listOf("kaputt", seal(ByteArray(32) { 3 }, "$cid/cve", """{"id":"X"}"""), seal(cfg.detailKey, cid, """{"id":"X"}"""))) {
            val c = PushNotifications.content(count + ("d" to d), repo, Locale.GERMAN)!!
            assertEquals("Cluster Produktion", c.title)
            assertEquals("4 neue Sicherheitslücken, höchste: kritisch", c.text)
        }
        // Ohne Details-Schalter: kein Kurztext, auch wenn der Blob stimmt.
        val repo2 = repo()
        seed(repo2, "Produktion", PushSwitches.DEFAULT_NEW)
        val blob = seal(cfg.detailKey, "$cid/cve", """{"id":"CVE-2025-1767","s":"high"}""")
        assertEquals("1 new vulnerability, highest: high", PushNotifications.content(
            mapOf("cid" to cid, "st" to "notice_new", "k" to "cve", "n" to "1", "lvl" to "high", "d" to blob), repo2, Locale.ENGLISH,
        )!!.text)
        assertEquals("CVE-2025-1767 behoben", PushNotifications.content(
            mapOf("cid" to cid, "st" to "notice_resolved", "k" to "cve", "n" to "1", "d" to blob), repo, Locale.GERMAN,
        )!!.text)
        // Unbekannte Art: allgemeiner Text, eigener Tag.
        val other = PushNotifications.content(mapOf("cid" to cid, "st" to "notice_new", "k" to "secrets", "n" to "2"), repo, Locale.GERMAN)!!
        assertEquals("Neuer Hinweis zu einem Cluster", other.title)
        assertEquals("", other.text)
        assertEquals("$cid-secrets", other.tag)
        // Unbekannter Cluster: allgemeiner Text.
        val unknown = "fedcba9876543210fedcba9876543210"
        assertEquals("Neuer Hinweis zu einem Cluster", PushNotifications.content(count + ("cid" to unknown), repo, Locale.GERMAN)!!.title)
    }

    @Test
    fun cveNoticeWithThresholdOffIsDropped() {
        val repo = repo()
        seed(repo, "Produktion", PushSwitches(red = true, yellow = false, green = false, details = true))
        assertNull(PushNotifications.content(mapOf("cid" to cid, "st" to "notice_new", "k" to "cve", "n" to "1"), repo, Locale.GERMAN))
    }

    /** Hinweise zu Zertifikaten: Name und Kurztext wie iOS, eigene Meldung je Art (Tag `<cid>-cert`), Tage abgerundet. */
    @Test
    fun certNoticeHasItsOwnNotification() {
        val repo = repo()
        val record = seed(repo, "Produktion", PushSwitches.DEFAULT_NEW.copy(details = true))
        val blob = seal(cfg.detailKey, "$cid/cert", """{"k":"kubelet","n":"node-3","cn":"node-3","na":"2027-01-04"}""")
        val data = mapOf("cid" to cid, "st" to "notice_new", "k" to "cert", "n" to "1", "lvl" to "d7", "d" to blob)
        val now = Instant.parse("2026-12-30T12:00:00Z") // 4,5 Tage vor dem Ablauf

        val content = PushNotifications.content(data, repo, Locale.GERMAN, now)!!
        assertEquals("Cluster Produktion", content.title)
        assertEquals("Zertifikat läuft in 4 Tagen ab: kubelet node-3", content.text)
        assertEquals("$cid-cert", content.tag)
        assertEquals(record.id, content.cluster)
        assertEquals(true, content.notice)
        assertEquals("Certificate expires in 4 days: kubelet node-3", PushNotifications.content(data, repo, Locale.ENGLISH, now)!!.text)

        // Status, Sicherheitslücken und Zertifikate ersetzen sich nicht gegenseitig.
        val status = PushNotifications.content(mapOf("cid" to cid, "st" to "red"), repo, Locale.GERMAN)!!
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        PushNotifications.show(app, status)
        PushNotifications.show(app, content)
        val nm = app.getSystemService(NotificationManager::class.java)
        assertEquals(setOf(cid, "$cid-cert"), shadowOf(nm).activeNotifications.map { it.tag }.toSet())
        val shown = shadowOf(nm).activeNotifications.first { it.tag == "$cid-cert" }.notification
        assertEquals("New notice about a cluster", shown.publicVersion.extras.getString(NotificationCompat.EXTRA_TITLE))
        PushNotifications.cancel(app, cid)
        assertEquals(0, shadowOf(nm).activeNotifications.size)
    }

    @Test
    fun certNoticeTextsByStageAndFallbacks() {
        val repo = repo()
        seed(repo, "Produktion", PushSwitches.DEFAULT_NEW.copy(details = true))
        val now = Instant.parse("2026-12-30T12:00:00Z")
        val blob = seal(cfg.detailKey, "$cid/cert", """{"k":"kubelet","n":"node-3","na":"2027-01-04"}""")
        fun text(extra: Map<String, String>, locale: Locale = Locale.GERMAN) =
            PushNotifications.content(mapOf("cid" to cid, "k" to "cert") + extra, repo, locale, now)!!.text
        assertEquals("Zertifikat abgelaufen: kubelet node-3", text(mapOf("st" to "notice_new", "n" to "1", "lvl" to "expired", "d" to blob)))
        assertEquals("Certificate expired: kubelet node-3", text(mapOf("st" to "notice_new", "n" to "1", "lvl" to "expired", "d" to blob), Locale.ENGLISH))
        assertEquals("Zertifikat erneuert: kubelet node-3", text(mapOf("st" to "notice_resolved", "n" to "1", "d" to blob)))
        assertEquals("Zertifikat erneuert", text(mapOf("st" to "notice_resolved", "n" to "1")))
        assertEquals("3 Zertifikate erneuert", text(mapOf("st" to "notice_resolved", "n" to "3")))
        assertEquals("3 Zertifikate laufen bald ab", text(mapOf("st" to "notice_new", "n" to "3", "lvl" to "d30", "d" to blob)))
        // Kaputter Blob, fremder Schlüssel, falsche Art im AAD: allgemeiner Satz, nie Unsinn.
        for (d in listOf("kaputt", seal(ByteArray(32) { 3 }, "$cid/cert", """{"k":"x"}"""), seal(cfg.detailKey, "$cid/cve", """{"k":"x"}"""))) {
            assertEquals("Ein Zertifikat läuft bald ab", text(mapOf("st" to "notice_new", "n" to "1", "lvl" to "d7", "d" to d)))
        }
        // Ohne Details-Schalter: kein Kurztext, auch wenn der Blob stimmt.
        val repo2 = repo()
        seed(repo2, "Produktion", PushSwitches.DEFAULT_NEW)
        assertEquals(
            "A certificate expires soon",
            PushNotifications.content(mapOf("cid" to cid, "k" to "cert", "st" to "notice_new", "n" to "1", "lvl" to "d7", "d" to blob), repo2, Locale.ENGLISH, now)!!.text,
        )
    }

    /** Schwelle aus: verworfen; die für Sicherheitslücken bleibt davon unberührt. */
    @Test
    fun certNoticeWithThresholdOffIsDropped() {
        val repo = repo()
        seed(repo, "Produktion", PushSwitches.DEFAULT_NEW.copy(certMin = io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.OFF))
        assertNull(PushNotifications.content(mapOf("cid" to cid, "st" to "notice_new", "k" to "cert", "n" to "1", "lvl" to "d7"), repo, Locale.GERMAN))
        assertEquals("1 neue Sicherheitslücke, höchste: hoch", PushNotifications.content(
            mapOf("cid" to cid, "st" to "notice_new", "k" to "cve", "n" to "1", "lvl" to "high"), repo, Locale.GERMAN,
        )!!.text)
    }

    /** Hinweise zu verschwundenen Nodes: eigene Meldung je Art (Tag `<cid>-node`), Name nur mit „Details mitsenden“. */
    @Test
    fun nodeNoticeHasItsOwnNotification() {
        val repo = repo()
        val record = seed(repo, "Produktion", PushSwitches.DEFAULT_NEW.copy(details = true))
        val blob = seal(cfg.detailKey, "$cid/node", """{"n":"node-3","t":"2026-12-20T10:30:00Z","s":"notready","m":12,"u":true}""")
        val data = mapOf("cid" to cid, "st" to "notice_new", "k" to "node", "n" to "1", "lvl" to "lost", "d" to blob)

        val content = PushNotifications.content(data, repo, Locale.GERMAN)!!
        assertEquals("Cluster Produktion", content.title)
        assertEquals("Node node-3 ist verschwunden (nicht vom Autoscaler entfernt)", content.text)
        assertEquals("$cid-node", content.tag)
        assertEquals(record.id, content.cluster)
        assertEquals(true, content.notice)
        assertEquals("Node node-3 disappeared (not removed by an autoscaler)", PushNotifications.content(data, repo, Locale.ENGLISH)!!.text)
        assertEquals("4 Nodes verschwunden", PushNotifications.content(data + ("n" to "4"), repo, Locale.GERMAN)!!.text)
        // Kaputter oder falsch gebundener Blob: allgemeiner Satz, nie Unsinn.
        for (d in listOf("kaputt", seal(ByteArray(32) { 3 }, "$cid/node", """{"n":"x"}"""), seal(cfg.detailKey, "$cid/cert", """{"n":"x"}"""))) {
            assertEquals("Ein Node ist verschwunden", PushNotifications.content(data + ("d" to d), repo, Locale.GERMAN)!!.text)
        }
        // Ohne Details-Schalter: kein Name, auch wenn der Blob stimmt.
        val repo2 = repo()
        seed(repo2, "Produktion", PushSwitches.DEFAULT_NEW)
        assertEquals("A node disappeared", PushNotifications.content(data, repo2, Locale.ENGLISH)!!.text)
        // „Behoben“ gibt es für diese Art nie.
        assertEquals("Neuer Hinweis zu einem Cluster", PushNotifications.content(data + ("st" to "notice_resolved"), repo, Locale.GERMAN)!!.title)
    }

    /** Schalter aus: verworfen; die anderen Arten bleiben davon unberührt. */
    @Test
    fun nodeNoticeWithSwitchOffIsDropped() {
        val repo = repo()
        seed(repo, "Produktion", PushSwitches.DEFAULT_NEW.copy(nodeMin = io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.OFF))
        assertNull(PushNotifications.content(mapOf("cid" to cid, "st" to "notice_new", "k" to "node", "n" to "1", "lvl" to "lost"), repo, Locale.GERMAN))
        assertEquals("1 neue Sicherheitslücke, höchste: hoch", PushNotifications.content(
            mapOf("cid" to cid, "st" to "notice_new", "k" to "cve", "n" to "1", "lvl" to "high"), repo, Locale.GERMAN,
        )!!.text)
    }

    /** Hinweis zum Support-Ende: eigene Meldung, Version und Tage nur mit „Details mitsenden“ und passendem Kurztext. */
    @Test
    fun supportNoticeNamesVersionOnlyWithDetails() {
        val now = Instant.parse("2027-02-15T12:00:00Z")
        val json = """{"v":"1.35","e":"2027-02-28"}"""
        val data = mapOf("cid" to cid, "st" to "notice_new", "k" to "support", "n" to "1", "lvl" to "due", "d" to seal(cfg.detailKey, "$cid/support", json))
        val general = "Support-Ende der Kubernetes-Version: Näheres in der App"
        val on = repo()
        seed(on, "Produktion", PushSwitches.DEFAULT_NEW.copy(details = true))
        val c = PushNotifications.content(data, on, Locale.GERMAN, now)!!
        assertEquals("Kubernetes 1.35: Support endet in 13 Tagen (28.02.2027)", c.text)
        assertEquals("$cid-support", c.tag)
        for (d in listOf("kaputt", seal(cfg.detailKey, "$cid/node", json))) {
            assertEquals(general, PushNotifications.content(data + ("d" to d), on, Locale.GERMAN, now)!!.text)
        }
        val off = repo()
        seed(off, "Produktion", PushSwitches.DEFAULT_NEW)
        assertEquals(general, PushNotifications.content(data, off, Locale.GERMAN, now)!!.text)
    }

    /** Hinweis zum Support-Ende: Name nur mit Schalter; Schalter aus verwirft ihn. */
    @Test
    fun supportNoticeFollowsItsSwitch() {
        val data = mapOf("cid" to cid, "st" to "notice_new", "k" to "support", "n" to "1", "lvl" to "due")
        val on = repo()
        seed(on, "Produktion", PushSwitches.DEFAULT_NEW)
        val c = PushNotifications.content(data, on, Locale.GERMAN)!!
        assertEquals("Cluster Produktion" to "Support-Ende der Kubernetes-Version: Näheres in der App", c.title to c.text)
        val off = repo()
        seed(off, "Produktion", PushSwitches.DEFAULT_NEW.copy(supportMin = io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold.OFF))
        assertNull(PushNotifications.content(data, off, Locale.GERMAN))
    }

    private fun isLocalOnly(content: PushNotifications.Content): Boolean {
        shadowOf(app).grantPermissions(Manifest.permission.POST_NOTIFICATIONS)
        PushNotifications.show(app, content)
        val n = shadowOf(app.getSystemService(NotificationManager::class.java)).activeNotifications.single { it.tag == content.tag }.notification
        assertEquals("nur diese Kennzeichnung kommt dazu", "A cluster changed its status".takeIf { !content.notice }, n.publicVersion.extras.getString(NotificationCompat.EXTRA_TITLE).takeIf { !content.notice })
        return n.flags and android.app.Notification.FLAG_LOCAL_ONLY != 0
    }

    private val noticeKinds = mapOf("cve" to WatchNotice.CVE, "cert" to WatchNotice.CERT, "node" to WatchNotice.NODE, "support" to WatchNotice.SUPPORT)

    @Test
    fun deselectedKindIsLocalOnly() {
        val repo = repo()
        seed(repo, "Produktion", PushSwitches.DEFAULT_NEW)
        for ((kind, notice) in noticeKinds) {
            val data = mapOf("cid" to cid, "st" to "notice_new", "k" to kind, "n" to "1")
            assertEquals(kind, true, isLocalOnly(PushNotifications.content(data, repo, Locale.GERMAN, muted = setOf(notice))!!))
            assertEquals(kind, false, isLocalOnly(PushNotifications.content(data, repo, Locale.GERMAN, muted = noticeKinds.values.toSet() - notice)!!))
        }
        for (st in listOf("red", "unreachable", "not_awake", "reachable")) {
            val data = mapOf("cid" to cid, "st" to st)
            assertEquals(st, true, isLocalOnly(PushNotifications.content(data, repo, Locale.GERMAN, muted = setOf(WatchNotice.STATUS))!!))
            assertEquals(st, false, isLocalOnly(PushNotifications.content(data, repo, Locale.GERMAN, muted = noticeKinds.values.toSet())!!))
        }
    }

    @Test
    fun withoutWatchAppNothingIsLocalOnly() {
        val repo = repo()
        seed(repo, "Produktion", PushSwitches.DEFAULT_NEW)
        for (kind in noticeKinds.keys) {
            assertEquals(false, isLocalOnly(PushNotifications.content(mapOf("cid" to cid, "st" to "notice_new", "k" to kind), repo, Locale.GERMAN)!!))
        }
        assertEquals(false, isLocalOnly(PushNotifications.content(mapOf("cid" to cid, "st" to "red"), repo, Locale.GERMAN)!!))
    }

    @Test
    fun unknownKindIsBridged() {
        val repo = repo()
        seed(repo, "Produktion", PushSwitches.DEFAULT_NEW)
        val all = WatchNotice.entries.toSet()
        for (data in listOf(mapOf("st" to "notice_new", "k" to "neu"), mapOf("st" to "notice_new"), mapOf("st" to "lila"))) {
            assertEquals("$data", false, isLocalOnly(PushNotifications.content(data + ("cid" to cid), repo, Locale.GERMAN, muted = all)!!))
        }
    }
}
