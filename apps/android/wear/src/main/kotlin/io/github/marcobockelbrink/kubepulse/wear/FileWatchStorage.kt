package io.github.marcobockelbrink.kubepulse.wear

import io.github.marcobockelbrink.kubepulse.core.watch.WatchStorage
import io.github.marcobockelbrink.kubepulse.store.Presence
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.store.UnreadableStoreException
import java.io.IOException
import javax.crypto.AEADBadTagException

/** Ablage der Uhr in einer verschlüsselten Datei. */
class FileWatchStorage(private val file: SecureFile) : WatchStorage {
    override fun read(): ByteArray? = when (file.presence()) {
        Presence.ABSENT -> null
        Presence.UNKNOWN -> throw IOException("store not accessible")
        Presence.PRESENT -> try {
            io { file.read() }
        } catch (e: IOException) {
            // Schlüssel weg oder Inhalt beschädigt: Das bleibt so, das Handy schickt alles neu.
            if (e.cause is UnreadableStoreException || e.cause is AEADBadTagException) null else throw e
        }
    }

    override fun write(data: ByteArray) = io { file.write(data) }

    /** Der Keystore meldet manches als [RuntimeException], etwa `ProviderException`. */
    private inline fun <T> io(call: () -> T): T = try {
        call()
    } catch (e: RuntimeException) {
        throw IOException("keystore failed", e)
    }
}
