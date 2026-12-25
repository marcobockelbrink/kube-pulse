package io.github.marcobockelbrink.kubepulse.store

import org.junit.Assert.assertEquals
import org.junit.Test
import java.io.File
import java.nio.file.Files
import java.security.SecureRandom
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

class SecureFileTest {
    @Test
    fun directoryIsSyncedAfterRename() {
        val dir = Files.createTempDirectory("kp-store").toFile()
        val file = File(dir, "store.bin")
        val sealer = TestSealer()
        val synced = mutableListOf<String>()
        val secure = SecureFile(file, sealer) { d ->
            // Erst nach dem Umbenennen: die neue Datei ist schon da, die temporäre nicht mehr.
            synced += "${d.canonicalPath}:${String(sealer.open(file.readBytes()))}:${File(dir, "store.bin.tmp").exists()}"
        }
        secure.write("eins".toByteArray())
        secure.write("zwei".toByteArray())
        assertEquals(listOf("${dir.canonicalPath}:eins:false", "${dir.canonicalPath}:zwei:false"), synced)
    }

    @Test
    fun realDirectorySyncWorksOnThisPlatform() {
        val dir = Files.createTempDirectory("kp-store").toFile()
        SecureFile(File(dir, "store.bin"), TestSealer()).write(byteArrayOf(1))
    }
}

/** Software-AES-GCM statt Keystore (JVM-Tests haben keinen). */
private class TestSealer : Sealer {
    private val key: SecretKey = KeyGenerator.getInstance("AES").apply { init(256) }.generateKey()

    override fun seal(plain: ByteArray): ByteArray {
        val iv = ByteArray(12).also { SecureRandom().nextBytes(it) }
        val c = Cipher.getInstance("AES/GCM/NoPadding").apply { init(Cipher.ENCRYPT_MODE, key, GCMParameterSpec(128, iv)) }
        return iv + c.doFinal(plain)
    }

    override fun open(sealed: ByteArray): ByteArray {
        val c = Cipher.getInstance("AES/GCM/NoPadding")
            .apply { init(Cipher.DECRYPT_MODE, key, GCMParameterSpec(128, sealed, 0, 12)) }
        return c.doFinal(sealed, 12, sealed.size - 12)
    }
}
