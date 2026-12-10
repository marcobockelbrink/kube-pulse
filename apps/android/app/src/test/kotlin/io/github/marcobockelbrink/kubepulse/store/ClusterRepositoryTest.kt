package io.github.marcobockelbrink.kubepulse.store

import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.SoftSealer
import io.github.marcobockelbrink.kubepulse.model.TestEnv
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.io.File
import java.nio.file.Files

@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class ClusterRepositoryTest {
    /** So schrieb die Ablage Einträge, bevor es Push-Schalter gab (kein Feld `push`). */
    private val oldStore = """
        {"v":1,"clusters":[{"id":"0b6c8c5e-4a8f-4a39-9c39-2b8f0b8d1e11","name":"Alt",
        "addr":"alt.example.org:9090","enroll":"alt.example.org:9443",
        "issuer":"https://login.example.org/realms/kube-pulse","client":"kube-pulse","ca":"AQID",
        "enrolled_at_ms":1800000000000,"device_not_after_ms":1802592000000,"signed_in_as":"alice"}],
        "chains":{},"tokens":{},"unbound":[],"push":{}}
    """.trimIndent()

    @Test
    fun oldRecordsDecodeWithPushOff() = runTest {
        val env = TestEnv(this)
        env.file.writeBytes(env.sealer.seal(oldStore.toByteArray()))

        assertTrue(env.repo.open())
        val record = env.repo.records().single()
        assertEquals("Alt", record.config.name)
        assertNull("nie eingestellt", record.push)
        assertEquals(0, env.wipes)

        val model = env.model()
        runCurrent()
        assertEquals(ClusterRow.PUSH_OFF, model.clusters.value.single().push)
    }

    @Test
    fun unreadableStoreIsNeverOverwritten() {
        val dir = Files.createTempDirectory("kp-store").toFile()
        val file = File(dir, "store.bin").apply { writeBytes(byteArrayOf(1, 2, 3, 4)) }
        var wipes = 0
        val repo = ClusterRepository(SecureFile(file, SoftSealer())) { wipes++ }

        assertFalse(repo.open())
        assertTrue(runCatching { repo.saveTokens("https://x.example", TestEnvTokens.sample) }.exceptionOrNull() is StoreUnavailable)
        assertEquals(listOf<Byte>(1, 2, 3, 4), file.readBytes().toList())
        assertEquals("keine Neuinstallation", 0, wipes)
    }

    @Test
    fun missingFileWipesKeysOnceAndCreatesEmptyStore() {
        val dir = Files.createTempDirectory("kp-store").toFile()
        val file = File(dir, "store.bin")
        val sealer = SoftSealer()
        var wipes = 0
        assertTrue(ClusterRepository(SecureFile(file, sealer)) { wipes++ }.open())
        assertEquals(1, wipes)
        assertTrue(file.isFile)
        assertTrue(ClusterRepository(SecureFile(file, sealer)) { wipes++ }.open())
        assertEquals("Datei vorhanden: nichts löschen", 1, wipes)
    }
}

private object TestEnvTokens {
    val sample = io.github.marcobockelbrink.kubepulse.core.oidc.Tokens(
        "a", "r", null, java.time.Instant.EPOCH, true, "kube-pulse",
    )
}
