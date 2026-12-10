package io.github.marcobockelbrink.kubepulse.store

import io.github.marcobockelbrink.kubepulse.model.SoftSealer
import org.junit.Assert.assertEquals
import org.junit.Test
import java.io.File
import java.nio.file.Files

class SecureFileTest {
    @Test
    fun directoryIsSyncedAfterRename() {
        val dir = Files.createTempDirectory("kp-store").toFile()
        val file = File(dir, "store.bin")
        val sealer = SoftSealer()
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
        SecureFile(File(dir, "store.bin"), SoftSealer()).write(byteArrayOf(1))
    }
}
