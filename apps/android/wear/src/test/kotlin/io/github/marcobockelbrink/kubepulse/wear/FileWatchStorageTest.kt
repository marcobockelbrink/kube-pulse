package io.github.marcobockelbrink.kubepulse.wear

import io.github.marcobockelbrink.kubepulse.store.Sealer
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.store.UnreadableStoreException
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.io.IOException
import java.nio.file.Files
import java.security.GeneralSecurityException
import java.security.InvalidKeyException
import java.security.ProviderException
import javax.crypto.AEADBadTagException

class FileWatchStorageTest {
    private class FakeSealer : Sealer {
        var openFails: Exception? = null
        var sealFails: Exception? = null
        override fun seal(plain: ByteArray): ByteArray = sealFails?.let { throw it } ?: plain.reversedArray()
        override fun open(sealed: ByteArray): ByteArray = openFails?.let { throw it } ?: sealed.reversedArray()
    }

    private val dir = Files.createTempDirectory("kp-wear").toFile()
    private val sealer = FakeSealer()
    private val storage = FileWatchStorage(SecureFile(File(dir, "watch.bin"), sealer))

    @Test
    fun missingFileIsNothing() {
        assertNull(storage.read())
        storage.write(byteArrayOf(1, 2))
        assertArrayEquals(byteArrayOf(1, 2), storage.read())
        assertEquals(listOf("watch.bin"), dir.list()?.toList())
    }

    /** Schlüssel weg oder Inhalt beschädigt: Das ändert sich nicht mehr, das Handy schickt alles neu. */
    @Test
    fun permanentlyUnreadableIsNothing() {
        storage.write(byteArrayOf(1))
        for (e in listOf(UnreadableStoreException("key missing"), AEADBadTagException())) {
            sealer.openFails = e
            assertNull(e.javaClass.simpleName, storage.read())
        }
        sealer.openFails = null
        storage.write(byteArrayOf(3))
        assertArrayEquals(byteArrayOf(3), storage.read())
    }

    /** Alles andere kann vorübergehen und darf nie wie „nichts da“ aussehen. */
    @Test
    fun otherFailuresAreIoExceptions() {
        storage.write(byteArrayOf(1))
        for (e in listOf(InvalidKeyException("locked"), GeneralSecurityException(), ProviderException("busy"), IllegalStateException())) {
            sealer.openFails = e
            assertThrows(e.javaClass.simpleName, IOException::class.java) { storage.read() }
        }
        val gone = FileWatchStorage(SecureFile(File(dir, "gibt/es/nicht/watch.bin"), sealer))
        assertThrows("Verzeichnis nicht zu sehen", IOException::class.java) { gone.read() }
    }

    @Test
    fun failedWriteThrowsAndKeepsTheOldContent() {
        storage.write(byteArrayOf(1))
        for (e in listOf(InvalidKeyException("locked"), ProviderException("busy"))) {
            sealer.sealFails = e
            assertThrows(e.javaClass.simpleName, IOException::class.java) { storage.write(byteArrayOf(2)) }
        }
        assertArrayEquals(byteArrayOf(1), storage.read())
        assertTrue(dir.list()?.size == 1)
    }
}
