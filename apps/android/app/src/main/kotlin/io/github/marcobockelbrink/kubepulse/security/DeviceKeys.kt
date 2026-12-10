package io.github.marcobockelbrink.kubepulse.security

import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyInfo
import android.security.keystore.KeyProperties
import android.security.keystore.StrongBoxUnavailableException
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.crypto.P256Signer
import java.security.KeyFactory
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.MessageDigest
import java.security.PrivateKey
import java.security.Signature
import java.security.interfaces.ECPublicKey
import java.security.spec.ECGenParameterSpec

/** Das Gerät kann keinen P-256-Schlüssel in StrongBox oder TEE halten; einen Software-Schlüssel gibt es nicht. */
class NoSecureHardware : Exception("no StrongBox or TEE for EC P-256")

/**
 * Ein P-256-Geräteschlüssel je Anmeldedienst im Android Keystore (Alias [alias]): derselbe Schlüssel für
 * `dpop_jkt`/DPoP, die CSR und das mTLS-Client-Zertifikat. StrongBox, wenn vorhanden, sonst TEE; nie
 * exportierbar.
 *
 * Digests: `SHA-256` für DPoP und CSR, dazu `NONE`, weil Conscrypt die TLS-1.3-Signatur über
 * `NONEwithECDSA` auf dem fertigen SHA-256-Hash erzeugt (Spike `TlsSpikeTest`).
 *
 * @param requireSecureHardware `true` (Produktion): ein Schlüssel außerhalb von StrongBox/TEE wird nie
 * benutzt, sondern gelöscht, und es kommt [NoSecureHardware]. `false` nur für Tests auf dem Emulator,
 * dessen Keystore reine Software sein kann.
 */
class DeviceKeys(private val requireSecureHardware: Boolean = true) {
    private val keyStore: KeyStore by lazy { KeyStore.getInstance(PROVIDER).apply { load(null) } }

    /**
     * Schlüssel für [issuer]; legt ihn beim ersten Mal an.
     *
     * @throws NoSecureHardware wenn [requireSecureHardware] gilt und der Schlüssel nicht in Hardware liegt.
     */
    fun forIssuer(issuer: String): DeviceKeyMaterial = synchronized(LOCK) {
        val alias = alias(issuer)
        if (!keyStore.containsAlias(alias)) generate(alias)
        val private = keyStore.getKey(alias, null) as? PrivateKey
            ?: throw IllegalStateException("keystore entry is not a private key")
        if (requireSecureHardware && !isSecureHardware(private)) {
            keyStore.deleteEntry(alias)
            throw NoSecureHardware()
        }
        val public = keyStore.getCertificate(alias).publicKey as ECPublicKey
        DeviceKeyMaterial(public, KeystoreSigner(private))
    }

    /** Privater Schlüssel für das mTLS-Client-Zertifikat (bleibt im Keystore, nur eine Referenz). */
    fun privateKey(issuer: String): PrivateKey = synchronized(LOCK) {
        keyStore.getKey(alias(issuer), null) as? PrivateKey ?: throw IllegalStateException("no device key for issuer")
    }

    /** Löscht den Schlüssel für [issuer] (z. B. bei Neuinstallation oder ungültigem Schlüssel). */
    fun delete(issuer: String) = synchronized(LOCK) { keyStore.deleteEntry(alias(issuer)) }

    private fun generate(alias: String) {
        try {
            generate(alias, strongBox = true)
        } catch (_: StrongBoxUnavailableException) {
            generate(alias, strongBox = false)
        }
    }

    private fun generate(alias: String, strongBox: Boolean) {
        val spec = KeyGenParameterSpec.Builder(alias, KeyProperties.PURPOSE_SIGN)
            .setAlgorithmParameterSpec(ECGenParameterSpec("secp256r1"))
            .setDigests(KeyProperties.DIGEST_SHA256, KeyProperties.DIGEST_NONE)
            .setIsStrongBoxBacked(strongBox)
            .build()
        KeyPairGenerator.getInstance(KeyProperties.KEY_ALGORITHM_EC, PROVIDER).run {
            initialize(spec)
            generateKeyPair()
        }
    }

    private fun isSecureHardware(key: PrivateKey): Boolean {
        val info = KeyFactory.getInstance(key.algorithm, PROVIDER).getKeySpec(key, KeyInfo::class.java)
        return if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            info.securityLevel == KeyProperties.SECURITY_LEVEL_TRUSTED_ENVIRONMENT ||
                info.securityLevel == KeyProperties.SECURITY_LEVEL_STRONGBOX
        } else {
            @Suppress("DEPRECATION")
            info.isInsideSecureHardware
        }
    }

    /** `SHA256withECDSA` im Keystore; Ergebnis DER. */
    private class KeystoreSigner(private val key: PrivateKey) : P256Signer {
        override fun signDer(data: ByteArray): ByteArray = Signature.getInstance("SHA256withECDSA").run {
            initSign(key)
            update(data)
            sign()
        }
    }

    companion object {
        private const val PROVIDER = "AndroidKeyStore"

        /** Prozessweit: zwei Instanzen dürfen nie gleichzeitig denselben Alias anlegen (sonst überschreibt der zweite Schlüssel den ersten). */
        private val LOCK = Any()

        /** `kp.key.<32 hex>` = erste 16 Byte von SHA-256(issuer, UTF-8). */
        fun alias(issuer: String): String {
            val hash = MessageDigest.getInstance("SHA-256").digest(issuer.toByteArray(Charsets.UTF_8))
            return "kp.key." + hash.copyOf(16).joinToString("") { "%02x".format(it) }
        }
    }
}
