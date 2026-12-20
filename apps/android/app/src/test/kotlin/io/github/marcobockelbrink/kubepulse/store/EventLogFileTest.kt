package io.github.marcobockelbrink.kubepulse.store

import androidx.test.core.app.ApplicationProvider
import android.content.Context
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.eventlog.CorruptEventLogException
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLog
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind
import io.github.marcobockelbrink.kubepulse.model.SoftSealer
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.security.KeyStoreException
import java.security.ProviderException
import javax.crypto.AEADBadTagException
import android.security.keystore.KeyPermanentlyInvalidatedException
import android.security.keystore.UserNotAuthenticatedException
import java.io.File
import java.io.IOException
import java.nio.file.Files
import java.time.Instant
import java.util.UUID

@RunWith(RobolectricTestRunner::class)
class EventLogFileTest {
    private val dir = Files.createTempDirectory("kp-eventlog-3c1").toFile()
    private val path = File(dir, "event_log.bin")
    private val sealer = SoftSealer()
    private fun store() = EventLogFile(SecureFile(path, sealer))
    private val cluster = UUID.fromString("0b6c8c5e-4a8f-4a39-9c39-2b8f0b8d1e11")
    private val t0 = Instant.parse("2026-12-20T10:00:00Z")

    private val sample = listOf(
        LogEntry("A1", cluster, t0, LogKind.COLOR_CHANGE, Light.GREEN, Light.RED, listOf("node-1 not ready", "ns/pod (3×)")),
        LogEntry("A2", cluster, t0.minusSeconds(60), LogKind.NODE_JOINED, reasons = listOf("worker-2")),
        LogEntry("A3", cluster, t0.minusSeconds(120), LogKind.CLUSTER_ADDED),
        LogEntry("A4", cluster, t0.minusSeconds(180), LogKind.AGENT_HISTORY_START, mergedAt = t0.minusSeconds(30)),
    )

    @Test
    fun roundTrip() {
        store().save(sample)
        assertEquals(sample, store().load())
    }

    @Test
    fun missingFileLoadsEmpty() {
        assertEquals(emptyList<LogEntry>(), store().load())
    }

    @Test
    fun corruptFileLoadsEmptyAndIsNotOverwrittenUntilChange() = runTest {
        val garbage = byteArrayOf(1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30)
        path.writeBytes(garbage)
        val log = EventLog(store(), now = { t0 })

        assertEquals(emptyList<LogEntry>(), log.entries(null))
        assertArrayEquals("nur Lesen ändert die Datei nicht", garbage, path.readBytes())

        log.record(LogKind.CLUSTER_ADDED, cluster)
        assertEquals(listOf(LogKind.CLUSTER_ADDED), log.entries(null).map { it.kind })
        assertEquals(listOf(LogKind.CLUSTER_ADDED), store().load().map { it.kind })
    }

    @Test
    fun undecryptableLoadsEmpty() = runTest {
        store().save(sample)
        val other = EventLogFile(SecureFile(path, SoftSealer())) // anderer Schlüssel (z. B. nach Neuinstallation)
        try {
            other.load()
            fail("erwartet CorruptEventLogException")
        } catch (_: CorruptEventLogException) {
        }
        val before = path.readBytes()
        val log = EventLog(other, now = { t0 })
        assertEquals(emptyList<LogEntry>(), log.entries(null))
        assertArrayEquals(before, path.readBytes())
    }

    @Test
    fun unreadableFileIsAReadErrorAndNeverOverwritten() = runTest {
        path.mkdirs() // ein Verzeichnis statt der Datei: Lesen scheitert mit IOException, nicht „leer“
        val log = EventLog(store(), now = { t0 })
        assertEquals(emptyList<LogEntry>(), log.entries(null))
        try {
            log.record(LogKind.CLUSTER_ADDED, cluster)
            fail("erwartet IOException")
        } catch (_: IOException) {
        }
        assertTrue(path.isDirectory)
    }

    @Test
    fun unknownVersionAndShapeAreCorrupt() {
        for (json in listOf("""{"v":2,"entries":[]}""", """{"v":1}""", "[]", """{"v":1,"entries":[{"id":"x"}]}""")) {
            SecureFile(path, sealer).write(json.toByteArray())
            try {
                store().load()
                fail("erwartet CorruptEventLogException für $json")
            } catch (_: CorruptEventLogException) {
            }
        }
    }

    @Test
    fun entryWithUnknownKindIsSkipped() {
        val json = """{"v":1,"entries":[
            {"id":"A","cluster":"$cluster","time":"2026-12-20T10:00:00Z","kind":"somethingNew"},
            {"id":"B","cluster":"$cluster","time":"2026-12-20T10:00:00Z","kind":"clusterAdded"}]}"""
        SecureFile(path, sealer).write(json.toByteArray())
        assertEquals(listOf("B"), store().load().map { it.id })
    }

    @Test
    fun fileContentIsEncryptedAndWrittenAtomically() {
        store().save(sample)
        val raw = path.readBytes()
        assertFalse(String(raw, Charsets.ISO_8859_1).contains("worker-2"))
        assertFalse(File(dir, "event_log.bin.tmp").exists())
    }

    @Test
    fun fileLivesInExcludedBackupDomain() {
        val context = ApplicationProvider.getApplicationContext<Context>()
        val file = eventLogPath(context)
        assertEquals("event_log.bin", file.name)
        assertEquals(context.filesDir.canonicalFile, file.parentFile!!.canonicalFile)

        // Domain „file“ ist der Ort von filesDir; beide Regelwerke müssen sie ausschließen.
        val rules = File("src/main/res/xml/data_extraction_rules.xml").readText()
        val cloud = rules.substringAfter("<cloud-backup>").substringBefore("</cloud-backup>")
        val transfer = rules.substringAfter("<device-transfer>").substringBefore("</device-transfer>")
        assertTrue(cloud.contains("""<exclude domain="file" />"""))
        assertTrue(transfer.contains("""<exclude domain="file" />"""))
        assertTrue(File("src/main/res/xml/backup_rules.xml").readText().contains("""<exclude domain="file" path="." />"""))
        assertTrue(File("src/main/AndroidManifest.xml").readText().contains("""android:allowBackup="false""""))
    }

    @Test
    fun oneInstancePerProcessAndFile() {
        val context = ApplicationProvider.getApplicationContext<Context>()
        assertSame(EventLogs.of(context), EventLogs.of(context))
    }

    /** Ein Sealer, dessen `open` mit [failure] scheitert (Keystore-Zustände). */
    private fun failingOpen(failure: Throwable): EventLogFile {
        store().save(sample)
        val sealer = object : Sealer {
            override fun seal(plain: ByteArray): ByteArray = this@EventLogFileTest.sealer.seal(plain)
            override fun open(sealed: ByteArray): ByteArray = throw failure
        }
        return EventLogFile(SecureFile(path, sealer))
    }

    @Test
    fun transientKeystoreErrorsAreReadErrorsAndNeverOverwrite() = runTest {
        val transient = listOf(
            UserNotAuthenticatedException(),
            KeyStoreException("keystore not ready"),
            ProviderException("keystore busy"),
            java.security.GeneralSecurityException("device locked", java.security.UnrecoverableKeyException("locked")),
        )
        for (failure in transient) {
            val file = failingOpen(failure)
            val before = path.readBytes()
            try {
                file.load()
                fail("erwartet IOException für $failure")
            } catch (_: CorruptEventLogException) {
                fail("vorübergehender Fehler darf nicht als kaputt gelten: $failure")
            } catch (_: IOException) {
            }
            val log = EventLog(file, now = { t0 })
            try {
                log.record(LogKind.CLUSTER_ADDED, cluster)
                fail("erwartet IOException für $failure")
            } catch (_: IOException) {
            }
            assertArrayEquals("Datei bleibt unberührt: $failure", before, path.readBytes())
        }
    }

    @Test
    fun permanentKeyLossAndBadTagAreCorrupt() {
        for (failure in listOf(AEADBadTagException("tag"), KeyPermanentlyInvalidatedException(), UnreadableStoreException("unknown store format"), UnreadableStoreException("store key missing"))) {
            try {
                failingOpen(failure).load()
                fail("erwartet CorruptEventLogException für $failure")
            } catch (_: CorruptEventLogException) {
            }
        }
    }
}
