package io.github.marcobockelbrink.kubepulse.security

import android.os.Build
import android.security.keystore.KeyInfo
import android.security.keystore.KeyProperties
import android.security.keystore.StrongBoxUnavailableException
import androidx.test.ext.junit.runners.AndroidJUnit4
import io.github.marcobockelbrink.kubepulse.core.crypto.Csr
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.crypto.Jwk
import org.junit.After
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Assume.assumeFalse
import org.junit.Assume.assumeTrue
import org.junit.Test
import org.junit.runner.RunWith
import java.security.InvalidAlgorithmParameterException
import java.security.KeyFactory
import java.security.KeyStore
import java.security.MessageDigest
import java.security.PrivateKey
import java.security.ProviderException
import java.security.spec.PKCS8EncodedKeySpec
import java.util.UUID

/**
 * Geräteschlüssel im Android Keystore. Auf dem Emulator ist der Keystore womöglich nur Software:
 * Tests, die einen Schlüssel brauchen, nutzen dort `DeviceKeys(requireSecureHardware = false)`;
 * die Hardware-Prüfung selbst läuft nur, wenn das Gerät sicheren Keystore meldet.
 */
@RunWith(AndroidJUnit4::class)
class DeviceKeysTest {
    private val issuers = mutableListOf<String>()

    private fun issuer(): String = "https://idp-${UUID.randomUUID()}.example/realms/test".also { issuers += it }

    private val keyStore = KeyStore.getInstance("AndroidKeyStore").apply { load(null) }

    @After
    fun tearDown() {
        issuers.forEach { keyStore.deleteEntry(DeviceKeys.alias(it)) }
    }

    private fun keyInfo(key: PrivateKey): KeyInfo =
        KeyFactory.getInstance(key.algorithm, "AndroidKeyStore").getKeySpec(key, KeyInfo::class.java)

    private fun secure(info: KeyInfo): Boolean =
        if (Build.VERSION.SDK_INT >= 31) {
            info.securityLevel == KeyProperties.SECURITY_LEVEL_TRUSTED_ENVIRONMENT ||
                info.securityLevel == KeyProperties.SECURITY_LEVEL_STRONGBOX
        } else {
            @Suppress("DEPRECATION")
            info.isInsideSecureHardware
        }

    @Test
    fun keyIsHardwareBackedAndNonExportable() {
        val issuer = issuer()
        val keys = DeviceKeys(requireSecureHardware = false)
        keys.forIssuer(issuer)
        val private = keys.privateKey(issuer)
        // Nie exportierbar: kein Encoding, keine PKCS#8-Form.
        assertNull(private.encoded)
        assertThrows(Exception::class.java) {
            KeyFactory.getInstance(private.algorithm, "AndroidKeyStore").getKeySpec(private, PKCS8EncodedKeySpec::class.java)
        }
        val info = keyInfo(private)
        assertEquals(KeyProperties.PURPOSE_SIGN, info.purposes and KeyProperties.PURPOSE_SIGN)
        assertTrue(info.digests.contains(KeyProperties.DIGEST_SHA256))
        assertEquals(256, info.keySize)

        // Hardware nur, wenn das Gerät sie für diesen Schlüssel meldet. Der Emulator meldet zwar
        // FEATURE_HARDWARE_KEYSTORE, erzeugt aber Software-Schlüssel (securityLevel 0).
        assumeTrue("keystore keys are not in secure hardware on this device (emulator?)", secure(info))
        // Mit Hardware muss auch die Produktionseinstellung einen Hardware-Schlüssel liefern.
        val prodIssuer = issuer()
        DeviceKeys().forIssuer(prodIssuer)
        assertTrue("key must live in StrongBox or TEE", secure(keyInfo(DeviceKeys().privateKey(prodIssuer))))
    }

    @Test
    fun productionRefusesSoftwareKeys() {
        val probeIssuer = issuer()
        val probe = DeviceKeys(requireSecureHardware = false)
        probe.forIssuer(probeIssuer)
        assumeFalse("device has secure hardware", secure(keyInfo(probe.privateKey(probeIssuer))))

        val issuer = issuer()
        assertThrows(NoSecureHardware::class.java) { DeviceKeys().forIssuer(issuer) }
        assertFalse("no software key left behind", keyStore.containsAlias(DeviceKeys.alias(issuer)))
        // Auch ein bereits vorhandener Software-Schlüssel wird in Produktion nicht benutzt.
        assertThrows(NoSecureHardware::class.java) { DeviceKeys().forIssuer(probeIssuer) }
    }

    @Test
    fun keyReusedPerIssuer() {
        val a = issuer()
        val b = issuer()
        val keys = DeviceKeys(requireSecureHardware = false)
        val first = keys.forIssuer(a)
        val again = DeviceKeys(requireSecureHardware = false).forIssuer(a)
        val other = keys.forIssuer(b)
        assertArrayEquals(first.publicKey.encoded, again.publicKey.encoded)
        assertNotEquals(Jwk.thumbprint(first.publicKey), Jwk.thumbprint(other.publicKey))

        val hash = MessageDigest.getInstance("SHA-256").digest(a.toByteArray(Charsets.UTF_8))
        val hex = hash.copyOf(16).joinToString("") { "%02x".format(it) }
        assertEquals("kp.key.$hex", DeviceKeys.alias(a))
        assertTrue(keyStore.containsAlias("kp.key.$hex"))
    }

    /**
     * StrongBox scheitert je nach Hersteller nicht nur mit StrongBoxUnavailableException (Review Task 8,
     * Minor #2): jeder dieser Fehler muss auf TEE zurückfallen und einen Schlüssel liefern.
     */
    @Test
    fun strongBoxFailuresFallBackToTee() {
        val failures = listOf(
            { StrongBoxUnavailableException("no strongbox") },
            { ProviderException("strongbox rejected parameters") },
            { java.security.KeyStoreException("strongbox keystore error") },
            { InvalidAlgorithmParameterException("strongbox does not support this") },
        )
        for (failure in failures) {
            val issuer = issuer()
            val attempts = mutableListOf<Boolean>()
            val keys = DeviceKeys(requireSecureHardware = false, generateKey = { alias, strongBox ->
                attempts += strongBox
                if (strongBox) throw failure()
                DeviceKeys.generateKeystoreKey(alias, strongBox)
            })
            val key = keys.forIssuer(issuer)
            assertEquals("${failure()}", listOf(true, false), attempts)
            assertTrue(keyStore.containsAlias(DeviceKeys.alias(issuer)))
            Csr.build(key)
        }
    }

    @Test
    fun keystoreKeyPassesP256CheckAndSignsCsr() {
        val key = DeviceKeys(requireSecureHardware = false).forIssuer(issuer())
        // requireP256 (im Konstruktor) nimmt den echten Keystore-Schlüssel an.
        DeviceKeyMaterial(key.publicKey, key.signer)
        // Csr.build prüft die Keystore-Signatur selbst gegen den öffentlichen Schlüssel.
        val csr = Csr.build(key)
        assertEquals(0x30, csr[0].toInt() and 0xff)
    }
}
