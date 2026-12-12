package io.github.marcobockelbrink.kubepulse.security

import android.os.Build
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyInfo
import android.security.keystore.KeyProperties
import android.security.keystore.StrongBoxUnavailableException
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.crypto.P256Signer
import java.security.GeneralSecurityException
import java.security.InvalidAlgorithmParameterException
import java.security.KeyFactory
import java.security.KeyPairGenerator
import java.security.KeyStore
import java.security.KeyStoreException
import java.security.MessageDigest
import java.security.PrivateKey
import java.security.ProviderException
import java.security.Signature
import java.security.interfaces.ECPublicKey
import java.security.spec.ECGenParameterSpec
import java.util.UUID

/** Für den Issuer liegt kein Geräteschlüssel im Keystore (gelöscht, nach Neuinstallation geleert). */
class DeviceKeyMissing : GeneralSecurityException("no device key for issuer")

/**
 * Geräteschlüssel je Issuer (in Tests ersetzbar). Nur [forIssuer] legt an; alles andere nutzt nur einen
 * vorhandenen Schlüssel, denn ein neuer passte weder zur Kette noch zu gebundenen Tokens.
 */
interface IssuerKeys {
    /** Schlüssel für [issuer]; legt ihn beim ersten Mal an (vor der Anmeldung eines neuen Clusters). */
    fun forIssuer(issuer: String): DeviceKeyMaterial

    /** Vorhandener Schlüssel; @throws DeviceKeyMissing wenn es keinen gibt. */
    fun existing(issuer: String): DeviceKeyMaterial

    /** Privater Teil des vorhandenen Schlüssels (mTLS); @throws DeviceKeyMissing wenn es keinen gibt. */
    fun privateKey(issuer: String): PrivateKey

    fun has(issuer: String): Boolean

    fun delete(issuer: String)
}

/**
 * Geräteschlüssel eingeladener Cluster (in Tests ersetzbar): je Cluster höchstens zwei Aliasse
 * ([DeviceKeys.inviteAlias], Fächer `a`/`b`), weil der Android Keystore einen Alias nicht umbenennen kann. Welcher
 * Alias zu welchem Zertifikat gehört, steht im gespeicherten Ketten-Datensatz (siehe `InviteIdentities`).
 */
interface InviteKeys {
    /** Neuer Schlüssel unter [alias] (ein vorhandener Eintrag unter diesem Alias wird vorher gelöscht). */
    fun createInviteKey(alias: String): DeviceKeyMaterial

    /** Vorhandener Schlüssel; @throws DeviceKeyMissing wenn es keinen gibt. */
    fun inviteKey(alias: String): DeviceKeyMaterial

    /** Privater Teil (mTLS); @throws DeviceKeyMissing wenn es keinen gibt. */
    fun invitePrivateKey(alias: String): PrivateKey

    /** Alle Aliasse des Clusters [clusterId] (Präfix [DeviceKeys.invitePrefix]). */
    fun inviteAliases(clusterId: UUID): List<String>

    /** Löscht den Schlüssel unter [alias]; fehlt er, ist das kein Fehler. */
    fun deleteInviteKey(alias: String)
}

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
 * @param generateKey legt den Schlüssel an (`strongBox` = mit StrongBox); nur Tests ersetzen das.
 */
class DeviceKeys internal constructor(
    private val requireSecureHardware: Boolean,
    private val generateKey: (alias: String, strongBox: Boolean) -> Unit,
) : IssuerKeys, InviteKeys {
    constructor(requireSecureHardware: Boolean = true) : this(requireSecureHardware, ::generateKeystoreKey)

    private val keyStore: KeyStore by lazy { KeyStore.getInstance(PROVIDER).apply { load(null) } }

    /**
     * Schlüssel für [issuer]; legt ihn beim ersten Mal an.
     *
     * @throws NoSecureHardware wenn [requireSecureHardware] gilt und der Schlüssel nicht in Hardware liegt.
     */
    override fun forIssuer(issuer: String): DeviceKeyMaterial = synchronized(LOCK) {
        val alias = alias(issuer)
        if (!keyStore.containsAlias(alias)) generate(alias)
        material(alias)
    }

    override fun existing(issuer: String): DeviceKeyMaterial = synchronized(LOCK) {
        val alias = alias(issuer)
        if (!keyStore.containsAlias(alias)) throw DeviceKeyMissing()
        material(alias)
    }

    override fun has(issuer: String): Boolean = synchronized(LOCK) { keyStore.containsAlias(alias(issuer)) }

    private fun material(alias: String): DeviceKeyMaterial {
        val private = keyStore.getKey(alias, null) as? PrivateKey
            ?: throw IllegalStateException("keystore entry is not a private key")
        if (requireSecureHardware && !isSecureHardware(private)) {
            keyStore.deleteEntry(alias)
            throw NoSecureHardware()
        }
        val public = keyStore.getCertificate(alias).publicKey as ECPublicKey
        return DeviceKeyMaterial(public, KeystoreSigner(private))
    }

    /** Privater Schlüssel für das mTLS-Client-Zertifikat (bleibt im Keystore, nur eine Referenz). */
    override fun privateKey(issuer: String): PrivateKey = synchronized(LOCK) {
        keyStore.getKey(alias(issuer), null) as? PrivateKey ?: throw DeviceKeyMissing()
    }

    /** Löscht den Schlüssel für [issuer] (z. B. bei Neuinstallation oder ungültigem Schlüssel). */
    override fun delete(issuer: String) = synchronized(LOCK) { keyStore.deleteEntry(alias(issuer)) }

    // Einladung: gleiche Schutzstufe wie der Schlüssel je Issuer (StrongBox, sonst TEE; nie exportierbar;
    // nie ein Software-Schlüssel), nur ein eigener Alias je Cluster und Fach.

    override fun createInviteKey(alias: String): DeviceKeyMaterial = synchronized(LOCK) {
        require(alias.startsWith(INVITE_PREFIX)) { "not an invitation key alias" }
        if (keyStore.containsAlias(alias)) keyStore.deleteEntry(alias)
        generate(alias)
        material(alias)
    }

    override fun inviteKey(alias: String): DeviceKeyMaterial = synchronized(LOCK) {
        if (!keyStore.containsAlias(alias)) throw DeviceKeyMissing()
        material(alias)
    }

    override fun invitePrivateKey(alias: String): PrivateKey = synchronized(LOCK) {
        keyStore.getKey(alias, null) as? PrivateKey ?: throw DeviceKeyMissing()
    }

    override fun inviteAliases(clusterId: UUID): List<String> = synchronized(LOCK) {
        val prefix = invitePrefix(clusterId)
        keyStore.aliases().toList().filter { it.startsWith(prefix) }
    }

    override fun deleteInviteKey(alias: String) = synchronized(LOCK) {
        if (keyStore.containsAlias(alias)) keyStore.deleteEntry(alias)
    }

    /**
     * Erst StrongBox, sonst TEE. StrongBox scheitert je nach Hersteller nicht nur mit
     * [StrongBoxUnavailableException], sondern auch mit `ProviderException`, `KeyStoreException` oder
     * `InvalidAlgorithmParameterException` (Parameter nicht unterstützt). Ein halb angelegter Eintrag wird
     * vor dem zweiten Versuch entfernt. Scheitert auch TEE, kommt dieser Fehler durch.
     */
    private fun generate(alias: String) {
        try {
            generateKey(alias, true)
        } catch (e: Exception) {
            if (!isStrongBoxFailure(e)) throw e
            if (keyStore.containsAlias(alias)) keyStore.deleteEntry(alias)
            generateKey(alias, false)
        }
    }

    private fun isStrongBoxFailure(e: Exception): Boolean =
        e is StrongBoxUnavailableException || e is ProviderException || e is KeyStoreException ||
            e is InvalidAlgorithmParameterException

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

        /** Präfix aller Keystore-Einträge der App (Geräteschlüssel `kp.key.*` und `kp.invite.*`, Ablage-Schlüssel `kp.store`). */
        const val APP_ALIAS_PREFIX = "kp."

        /**
         * Löscht alle Keystore-Einträge der App. Der Keystore überlebt auf manchen Geräten eine
         * Neuinstallation, die Dateien nicht: alte Schlüssel dürfen dann nicht still weiter gelten.
         */
        fun wipeAppEntries() = synchronized(LOCK) {
            val ks = KeyStore.getInstance(PROVIDER).apply { load(null) }
            ks.aliases().toList().filter { it.startsWith(APP_ALIAS_PREFIX) }.forEach { ks.deleteEntry(it) }
        }

        /** Prozessweit: zwei Instanzen dürfen nie gleichzeitig denselben Alias anlegen (sonst überschreibt der zweite Schlüssel den ersten). */
        private val LOCK = Any()

        private const val INVITE_PREFIX = "kp.invite."

        /** `kp.invite.<clusterUUID>.` (Präfix aller Schlüssel eines eingeladenen Clusters). */
        fun invitePrefix(clusterId: UUID): String = "$INVITE_PREFIX$clusterId."

        /** `kp.invite.<clusterUUID>.<slot>`, [slot] `a` oder `b`. */
        fun inviteAlias(clusterId: UUID, slot: Char): String {
            require(slot == 'a' || slot == 'b') { "slot must be a or b" }
            return invitePrefix(clusterId) + slot
        }

        /** `kp.key.<32 hex>` = erste 16 Byte von SHA-256(issuer, UTF-8). */
        fun alias(issuer: String): String {
            val hash = MessageDigest.getInstance("SHA-256").digest(issuer.toByteArray(Charsets.UTF_8))
            return "kp.key." + hash.copyOf(16).joinToString("") { "%02x".format(it) }
        }

        /** Legt den P-256-Schlüssel unter [alias] im Keystore an, mit oder ohne StrongBox. */
        internal fun generateKeystoreKey(alias: String, strongBox: Boolean) {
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
    }
}
