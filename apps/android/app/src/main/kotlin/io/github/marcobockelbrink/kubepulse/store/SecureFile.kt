package io.github.marcobockelbrink.kubepulse.store

import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.security.GeneralSecurityException
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/** Ver- und Entschlüsselt den Inhalt der Ablage (in Tests ersetzbar). */
interface Sealer {
    fun seal(plain: ByteArray): ByteArray

    /** @throws GeneralSecurityException bei falschem Schlüssel oder veränderten Daten. */
    fun open(sealed: ByteArray): ByteArray
}

/**
 * AES-256-GCM mit einem Schlüssel im Android Keystore (Alias [alias], nie exportierbar). Format:
 * `0x01 | IV (12 Byte) | Chiffrat mit Tag (128 Bit)`; die Versionsangabe ist als AAD mit geschützt.
 * Den IV wählt der Keystore (zufällig, `randomizedEncryptionRequired`).
 */
class KeystoreSealer(private val alias: String = ALIAS) : Sealer {
    private val keyStore: KeyStore by lazy { KeyStore.getInstance(PROVIDER).apply { load(null) } }

    override fun seal(plain: ByteArray): ByteArray {
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.ENCRYPT_MODE, key(create = true))
        cipher.updateAAD(AAD)
        val iv = cipher.iv
        check(iv.size == IV_SIZE) { "unexpected IV size" }
        return byteArrayOf(VERSION) + iv + cipher.doFinal(plain)
    }

    override fun open(sealed: ByteArray): ByteArray {
        if (sealed.size < 1 + IV_SIZE + TAG_BITS / 8 || sealed[0] != VERSION) {
            throw GeneralSecurityException("unknown store format")
        }
        val cipher = Cipher.getInstance(TRANSFORMATION)
        cipher.init(Cipher.DECRYPT_MODE, key(create = false), GCMParameterSpec(TAG_BITS, sealed, 1, IV_SIZE))
        cipher.updateAAD(AAD)
        return cipher.doFinal(sealed, 1 + IV_SIZE, sealed.size - 1 - IV_SIZE)
    }

    private fun key(create: Boolean): SecretKey = synchronized(LOCK) {
        (keyStore.getKey(alias, null) as? SecretKey)?.let { return it }
        if (!create) throw GeneralSecurityException("store key missing")
        val spec = KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT)
            .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
            .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
            .setKeySize(256)
            .build()
        KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, PROVIDER).run {
            init(spec)
            generateKey()
        }
    }

    companion object {
        /** Beginnt wie alle App-Einträge mit `kp.` (siehe `DeviceKeys.wipeAppEntries`). */
        const val ALIAS = "kp.store"
        private const val PROVIDER = "AndroidKeyStore"
        private const val TRANSFORMATION = "AES/GCM/NoPadding"
        private const val VERSION: Byte = 1
        private const val IV_SIZE = 12
        private const val TAG_BITS = 128
        private val AAD = "kube-puls store v1".toByteArray(Charsets.UTF_8)
        private val LOCK = Any()
    }
}

/**
 * Eine verschlüsselte Datei ([sealer]). Schreiben ist atomar (temporäre Datei, `fsync`, Umbenennen):
 * nach einem Absturz liegt der alte oder der neue Inhalt vor, nie ein halber.
 */
class SecureFile(val file: File, private val sealer: Sealer) {
    fun exists(): Boolean = file.isFile

    /**
     * Entschlüsselter Inhalt, `null` wenn die Datei fehlt.
     * @throws IOException wenn sie sich nicht lesen oder entschlüsseln lässt.
     */
    fun read(): ByteArray? {
        if (!file.isFile) return null
        val sealed = file.readBytes()
        return try {
            sealer.open(sealed)
        } catch (e: GeneralSecurityException) {
            throw IOException("store unreadable", e)
        }
    }

    /** @throws IOException wenn Verschlüsseln oder Schreiben scheitert (die alte Datei bleibt). */
    fun write(plain: ByteArray) {
        val sealed = try {
            sealer.seal(plain)
        } catch (e: GeneralSecurityException) {
            throw IOException("store key unavailable", e)
        }
        file.parentFile?.mkdirs()
        val tmp = File(file.parentFile, file.name + ".tmp")
        try {
            FileOutputStream(tmp).use { out ->
                out.write(sealed)
                out.fd.sync()
            }
            if (!tmp.renameTo(file)) throw IOException("rename failed")
        } catch (e: IOException) {
            tmp.delete()
            throw e
        }
    }
}
