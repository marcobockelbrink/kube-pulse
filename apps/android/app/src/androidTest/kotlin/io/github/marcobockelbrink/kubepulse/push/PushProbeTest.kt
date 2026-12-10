package io.github.marcobockelbrink.kubepulse.push

import android.Manifest
import android.app.NotificationManager
import android.os.SystemClock
import androidx.core.app.NotificationCompat
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import io.github.marcobockelbrink.kubepulse.BuildConfig
import io.github.marcobockelbrink.kubepulse.KubePulsApplication
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushNotice
import io.github.marcobockelbrink.kubepulse.core.push.PushStatus
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.PushText
import io.github.marcobockelbrink.kubepulse.core.push.PushDetails
import io.github.marcobockelbrink.kubepulse.core.push.RelayClient
import io.github.marcobockelbrink.kubepulse.core.push.RelaySignature
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.StoreStatus
import io.github.marcobockelbrink.kubepulse.store.StoredChain
import kotlinx.coroutines.runBlocking
import okhttp3.MediaType.Companion.toMediaType
import okhttp3.OkHttpClient
import okhttp3.Request
import okhttp3.RequestBody.Companion.toRequestBody
import okhttp3.tls.HandshakeCertificates
import okhttp3.tls.decodeCertificatePem
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeTrue
import org.junit.Test
import org.junit.runner.RunWith
import java.net.URI
import java.security.MessageDigest
import java.security.SecureRandom
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.Base64
import java.util.UUID
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

/**
 * Ende-zu-Ende-Probe (nur von Hand, nur Emulator): echter Relay auf dem Mac (über einen TLS-Vorschalter auf
 * `10.0.2.2`), echte FCM-Zustellung, echter `KpMessagingService`. Läuft nur mit den Argumenten
 * `kp.relay` (https-URL) und `kp.relayCa` (Base64 der CA im PEM-Format, öffentlich); sonst übersprungen.
 *
 * Alle Schlüssel entstehen hier zufällig und verlassen das Gerät nur als Unterschrift bzw. beim
 * Erstkontakt an den lokalen Relay; nichts davon und kein Token wird ausgegeben.
 */
@RunWith(AndroidJUnit4::class)
class PushProbeTest {
    private val args = InstrumentationRegistry.getArguments()
    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private val app get() = instrumentation.targetContext.applicationContext as KubePulsApplication

    private fun random(n: Int) = ByteArray(n).also { SecureRandom().nextBytes(it) }
    private fun hex(b: ByteArray) = b.joinToString("") { "%02x".format(it) }
    private val b64 = Base64.getEncoder()

    @Test
    fun realFcmMessageShowsNotification() {
        val relay = args.getString("kp.relay")
        val ca = args.getString("kp.relayCa")
        assumeTrue("nur mit -e kp.relay und kp.relayCa", relay != null && ca != null)
        // Setzt notfalls die echte Ablage zurück: nie auf einem echten Telefon.
        assumeTrue("nur im Emulator", android.os.Build.FINGERPRINT.contains("generic") || android.os.Build.HARDWARE.contains("ranchu"))
        assertTrue("Build ohne google-services.json", BuildConfig.PUSH_ENABLED)
        instrumentation.uiAutomation.grantRuntimePermission(app.packageName, Manifest.permission.POST_NOTIFICATIONS)

        val caCert = String(Base64.getDecoder().decode(ca)).decodeCertificatePem()
        val tls = HandshakeCertificates.Builder().addTrustedCertificate(caCert).build()
        val http = OkHttpClient.Builder().sslSocketFactory(tls.sslSocketFactory(), tls.trustManager).build()

        // Schlüssel wie vom Agenten (selbstprüfende cluster_id)
        val reportKey = random(32)
        val subscribeKey = random(32)
        val detailKey = random(32)
        val cid = hex(MessageDigest.getInstance("SHA-256").digest(reportKey + subscribeKey).copyOf(16))
        val cfg = PushClusterConfig(relay!!, cid, subscribeKey, detailKey)
        val replica = hex(random(8))

        fun report(status: String, details: String?, firstContact: Boolean) {
            val body = buildString {
                append("{\"replica\":\"").append(replica).append("\",\"status\":\"").append(status)
                append("\",\"time\":\"").append(Instant.now().truncatedTo(ChronoUnit.SECONDS)).append('"')
                details?.let { append(",\"details\":\"").append(it).append('"') }
                if (firstContact) {
                    append(",\"keys\":{\"report\":\"").append(b64.encodeToString(reportKey))
                    append("\",\"subscribe\":\"").append(b64.encodeToString(subscribeKey)).append("\"}")
                }
                append('}')
            }.toByteArray()
            val url = URI(relay).resolve("/v1/clusters/$cid/status").toString()
            val path = "/v1/clusters/$cid/status"
            val ts = Instant.now().epochSecond
            val req = Request.Builder().url(url)
                .header(RelaySignature.HEADER_TIMESTAMP, ts.toString())
                .header(RelaySignature.HEADER_SIGNATURE, RelaySignature.sign(reportKey, "POST", path, ts, body))
                .post(body.toRequestBody("application/json".toMediaType()))
                .build()
            http.newCall(req).execute().use { assertEquals("Statusmeldung $status", 200, it.code) }
        }

        // 1. Erstkontakt (grün): der Relay lernt den Cluster kennen.
        report("green", null, firstContact = true)

        // 2. Cluster in der echten Ablage der App, Push Rot + Details.
        val repo = app.pushRepository()
        if (!repo.open() && repo.status == StoreStatus.UNAVAILABLE) {
            repo.reset() // Emulator: Schlüssel von früheren Instrumenten-Tests gelöscht
            assertTrue(repo.open())
        }
        val now = Instant.now()
        val switches = PushSwitches(red = true, yellow = false, green = false, details = true)
        val id = UUID.randomUUID()
        val config = ClusterConfig(id, "Probe-Cluster", "probe.invalid:9090", "probe.invalid:9443", URI("https://idp.invalid/realms/x"), "kube-pulse", byteArrayOf(1))
        repo.putCluster(ClusterRecord(config, now, now.plusSeconds(3600), null, null), StoredChain(listOf(byteArrayOf(1)), now.plusSeconds(3600)))
        repo.savePushConfig(id, cfg)

        val nm = app.getSystemService(NotificationManager::class.java)
        try {
            // 3. Anmelden mit dem echten FCM-Token (über die App-Bausteine).
            val registrar = PushRegistrar(repo, RelayClientApi(RelayClient(http)), FirebaseTokens(true), java.time.Clock.systemUTC())
            val subscribed = runBlocking { registrar.apply(id, cfg, switches) }
            assertTrue("Anmeldung beim Relay: ${subscribed.exceptionOrNull()}", subscribed.isSuccess)

            // 4. Rot mit verschlüsselten Details → FCM → KpMessagingService → Benachrichtigung.
            val plain = """{"nodes_not_ready":1,"pods_crashing":2,"names":["node-a","web-7d9f"]}""".toByteArray()
            val nonce = random(12)
            val c = Cipher.getInstance("AES/GCM/NoPadding")
            c.init(Cipher.ENCRYPT_MODE, SecretKeySpec(detailKey, "AES"), GCMParameterSpec(128, nonce))
            c.updateAAD(cid.toByteArray())
            report("red", b64.encodeToString(nonce + c.doFinal(plain)), firstContact = false)

            val deadline = SystemClock.elapsedRealtime() + 120_000
            var shown = nm.activeNotifications.firstOrNull { it.tag == cid }
            while (shown == null && SystemClock.elapsedRealtime() < deadline) {
                SystemClock.sleep(500)
                shown = nm.activeNotifications.firstOrNull { it.tag == cid }
            }
            assertNotNull("keine Benachrichtigung innerhalb von 120 s", shown)
            val locale = PushNotifications.locale(app)
            val (title, text) = PushText.render(PushNotice(cid, PushStatus.RED, null), "Probe-Cluster", PushDetails(1, 2, listOf("node-a", "web-7d9f")), locale)
            val extras = shown!!.notification.extras
            assertEquals(title, extras.getString(NotificationCompat.EXTRA_TITLE))
            assertEquals(text, extras.getCharSequence(NotificationCompat.EXTRA_TEXT)?.toString())
            assertEquals(PushNotifications.CHANNEL, shown.notification.channelId)
        } finally {
            runBlocking { RelayClient(http).unsubscribe(cfg, repo.deviceId()) }
            repo.removeCluster(id)
            repo.pendingUnsubscribes().filter { it.config.clusterId == cid }.forEach { repo.dropPendingUnsubscribe(it) }
            nm.cancel(cid, 1)
        }
    }
}
