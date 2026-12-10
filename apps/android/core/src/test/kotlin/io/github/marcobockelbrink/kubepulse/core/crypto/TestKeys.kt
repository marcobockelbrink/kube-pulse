package io.github.marcobockelbrink.kubepulse.core.crypto

import java.math.BigInteger
import java.security.AlgorithmParameters
import java.security.KeyFactory
import java.security.KeyPair
import java.security.KeyPairGenerator
import java.security.Signature
import java.security.interfaces.ECPublicKey
import java.security.spec.ECGenParameterSpec
import java.security.spec.ECParameterSpec
import java.security.spec.ECPoint
import java.security.spec.ECPublicKeySpec
import java.util.Base64

/** Software-Schlüssel nur für Tests; die App nutzt einen Android-Keystore-Schlüssel. */
internal object TestKeys {
    fun ecKeyPair(curve: String = "secp256r1"): KeyPair =
        KeyPairGenerator.getInstance("EC").apply { initialize(ECGenParameterSpec(curve)) }.generateKeyPair()

    /** Wie der Keystore: SHA256withECDSA liefert DER. */
    fun material(pair: KeyPair = ecKeyPair()): DeviceKeyMaterial =
        DeviceKeyMaterial(pair.public as ECPublicKey) { data ->
            Signature.getInstance("SHA256withECDSA").run {
                initSign(pair.private)
                update(data)
                sign()
            }
        }

    fun params(curve: String = "secp256r1"): ECParameterSpec =
        AlgorithmParameters.getInstance("EC").run {
            init(ECGenParameterSpec(curve))
            getParameterSpec(ECParameterSpec::class.java)
        }

    fun publicKey(x: ByteArray, y: ByteArray): ECPublicKey =
        KeyFactory.getInstance("EC").generatePublic(
            ECPublicKeySpec(ECPoint(BigInteger(1, x), BigInteger(1, y)), params()),
        ) as ECPublicKey

    fun b64u(s: String): ByteArray = Base64.getUrlDecoder().decode(s)
}
