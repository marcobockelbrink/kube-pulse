package io.github.marcobockelbrink.kubepulse.store

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.model.storeFile
import io.github.marcobockelbrink.kubepulse.security.DeviceKeys
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File
import java.net.URI
import java.security.KeyStore
import java.time.Instant
import java.util.UUID
import javax.crypto.KeyGenerator

/** Verschlüsselte Ablage mit echtem Keystore (Emulator). */
@RunWith(AndroidJUnit4::class)
class SecureStoreTest {
    private val context: Context = ApplicationProvider.getApplicationContext()
    private lateinit var dir: File
    private val foreignAlias = "other.lib.key"

    @Before
    fun setUp() {
        dir = File(context.cacheDir, "store-test-" + UUID.randomUUID()).apply { mkdirs() }
    }

    @After
    fun tearDown() {
        dir.deleteRecursively()
        keyStore().run { if (containsAlias(foreignAlias)) deleteEntry(foreignAlias) }
    }

    private fun keyStore() = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }

    private fun repository(file: File) =
        ClusterRepository(SecureFile(file, KeystoreSealer()), wipeKeys = DeviceKeys::wipeAppEntries)

    @Test
    fun fileIsEncryptedAtRest() {
        val file = File(dir, "store.bin")
        val repo = repository(file)
        assertTrue(repo.open())
        val secret = "access-token-SECRET-0123456789"
        val config = ClusterConfig(
            UUID.randomUUID(), "Produktionscluster", "prod.example.org:9090", "prod.example.org:9443",
            URI("https://login.example.org/realms/kube-pulse"), "kube-pulse", byteArrayOf(1, 2, 3),
        )
        val now = Instant.now()
        repo.putCluster(ClusterRecord(config, now, now.plusSeconds(86_400), "alice@example.org", null), StoredChain(listOf(byteArrayOf(7)), now))
        repo.saveTokens(config.issuer.toString(), Tokens(secret, "refresh-SECRET", null, now, true, "kube-pulse"))
        repo.savePushConfig(config.id, PushClusterConfig("https://relay.example.org", "c-1", ByteArray(32) { 0x41 }, ByteArray(32) { 0x42 }))

        val raw = String(file.readBytes(), Charsets.ISO_8859_1)
        for (plain in listOf(secret, "refresh-SECRET", "Produktionscluster", "alice@example.org", "login.example.org", "relay.example.org", "access_token")) {
            assertFalse("plaintext on disk: $plain", raw.contains(plain))
        }
        // Mit dem Keystore-Schlüssel wieder lesbar (wie nach einem Neustart).
        val reopened = repository(file)
        assertTrue(reopened.open())
        assertEquals(secret, reopened.tokens(config.issuer.toString())?.accessToken)
        assertEquals("Produktionscluster", reopened.records().single().config.name)
        // Der Schlüssel liegt im Keystore, nicht in der Datei, und die Ablage der App liegt im No-Backup-Verzeichnis.
        assertTrue(keyStore().containsAlias(KeystoreSealer.ALIAS))
        assertEquals(context.noBackupFilesDir, storeFile(context).parentFile)
    }

    @Test
    fun freshInstallWipesKeys() {
        // Überbleibsel einer früheren Installation: Geräteschlüssel und Ablage-Schlüssel im Keystore,
        // aber keine Datei. Ein fremder Eintrag (nicht `kp.`) bleibt unberührt.
        val issuer = "https://old.example.org/realms/x"
        DeviceKeys(requireSecureHardware = false).forIssuer(issuer)
        KeystoreSealer().seal(byteArrayOf(1))
        KeyGenerator.getInstance("AES", "AndroidKeyStore").run {
            init(android.security.keystore.KeyGenParameterSpec.Builder(foreignAlias, android.security.keystore.KeyProperties.PURPOSE_ENCRYPT)
                .setBlockModes(android.security.keystore.KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(android.security.keystore.KeyProperties.ENCRYPTION_PADDING_NONE).build())
            generateKey()
        }
        assertTrue(keyStore().containsAlias(DeviceKeys.alias(issuer)))

        val file = File(dir, "store.bin")
        assertTrue(repository(file).open())

        val ks = keyStore()
        assertFalse("old device key survived", ks.containsAlias(DeviceKeys.alias(issuer)))
        assertTrue("foreign entry must stay", ks.containsAlias(foreignAlias))
        assertTrue(file.isFile)
        // Die neue (leere) Ablage ist mit einem neuen Schlüssel lesbar; ein zweiter Start löscht nichts mehr.
        val key2 = DeviceKeys(requireSecureHardware = false).forIssuer(issuer)
        assertTrue(repository(file).open())
        assertTrue(keyStore().containsAlias(DeviceKeys.alias(issuer)))
        DeviceKeys(requireSecureHardware = false).delete(issuer)
        check(key2.publicKey.encoded.isNotEmpty())
    }
}
