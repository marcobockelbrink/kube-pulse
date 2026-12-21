package io.github.marcobockelbrink.kubepulse.store

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.time.Instant
import java.util.UUID

/**
 * Verlauf mit echtem Keystore (Emulator/Gerät): Was die App speichert, liest sie nach einem Neustart (neue Instanzen von
 * Ablage und Keystore-Hülle) wieder, und die Datei enthält keinen Klartext. Die Robolectric-Tests nutzen nur eine
 * Software-Verschlüsselung (`SoftSealer`).
 */
@RunWith(AndroidJUnit4::class)
class EventLogKeystoreTest {
    private val context: Context = ApplicationProvider.getApplicationContext()
    private lateinit var dir: File

    @Before
    fun setUp() {
        dir = File(context.cacheDir, "eventlog-test-" + UUID.randomUUID()).apply { mkdirs() }
    }

    @After
    fun tearDown() {
        dir.deleteRecursively()
        java.security.KeyStore.getInstance("AndroidKeyStore").apply { load(null) }.run { if (containsAlias(alias)) deleteEntry(alias) }
    }

    // Eigener Schlüssel ohne `kp.`-Präfix: Die App im selben Prozess löscht beim ersten Öffnen ihrer (hier fehlenden)
    // Ablage alle `kp.*`-Schlüssel wie nach einer Neuinstallation; mit `kp.store` liefe der Test um die Wette.
    private val alias = "test.eventlog." + UUID.randomUUID()

    private fun store(file: File) = EventLogFile(SecureFile(file, KeystoreSealer(alias)))

    private val cluster = UUID.randomUUID()
    private val t0 = Instant.parse("2026-12-20T10:00:00Z")
    private val sample = listOf(
        LogEntry("A1", cluster, t0, LogKind.COLOR_CHANGE, Light.GREEN, Light.RED, listOf("worker-4 not ready", "payments/api (14×)")),
        LogEntry("A2", cluster, t0.minusSeconds(60), LogKind.NODE_JOINED, reasons = listOf("worker-5")),
        LogEntry("A3", cluster, t0.minusSeconds(120), LogKind.CLUSTER_ADDED),
        LogEntry("A4", cluster, t0.minusSeconds(180), LogKind.AGENT_HISTORY_START, mergedAt = t0.minusSeconds(30)),
    )

    @Test
    fun entriesSurviveRestart() {
        val file = File(dir, "event_log.bin")
        store(file).save(sample)
        // „Neustart“: neue Ablage, neue Keystore-Hülle, gleicher Schlüssel im Keystore.
        assertEquals(sample, store(file).load())
    }

    @Test
    fun fileIsEncryptedAtRest() {
        val file = File(dir, "event_log.bin")
        store(file).save(sample)
        val bytes = file.readBytes()
        for (plain in listOf("worker-4 not ready", "payments/api", "worker-5", cluster.toString())) {
            assertFalse("Klartext in der Datei: $plain", String(bytes, Charsets.ISO_8859_1).contains(plain))
        }
    }
}
