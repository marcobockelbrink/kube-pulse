package io.github.marcobockelbrink.kubepulse.core.push

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.intOrNull
import java.security.GeneralSecurityException
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

/** Entschlüsselte Kurzfassung einer Statusmeldung. [podsStuck] und [rolloutsStuck] fehlen bei älteren Agenten (dann 0). */
data class PushDetails(
    val nodesNotReady: Int,
    val podsCrashing: Int,
    val names: List<String>,
    val podsStuck: Int = 0,
    val rolloutsStuck: Int = 0,
)

/**
 * Öffnet das Detailfeld wie `pushproto.OpenDetails` (Go): Base64(Nonce(12) ‖ Ciphertext ‖ Tag),
 * AES-256-GCM, AAD = cluster_id.
 */
object DetailCipher {
    class DetailException(message: String) : Exception(message)

    private const val NONCE = 12
    private const val TAG_BITS = 128
    private const val MAX_NAMES = 3

    fun open(key: ByteArray, clusterId: String, blob: String): PushDetails {
        if (key.size != 32) throw DetailException("details: bad key")
        val raw = try {
            Base64.getDecoder().decode(blob)
        } catch (_: IllegalArgumentException) {
            throw DetailException("details: not base64")
        }
        if (raw.size < NONCE + TAG_BITS / 8) throw DetailException("details: too short")
        val plain = try {
            val c = Cipher.getInstance("AES/GCM/NoPadding")
            c.init(Cipher.DECRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(TAG_BITS, raw, 0, NONCE))
            c.updateAAD(clusterId.toByteArray(Charsets.UTF_8))
            c.doFinal(raw, NONCE, raw.size - NONCE)
        } catch (_: GeneralSecurityException) {
            throw DetailException("details: do not authenticate")
        }
        return parse(plain)
    }

    /** Wie [open], aber `null` bei fehlendem oder unbrauchbarem Blob (dann bleibt es beim Text ohne Details). */
    fun openOrNull(key: ByteArray, clusterId: String, blob: String?): PushDetails? {
        if (blob.isNullOrEmpty()) return null
        return try {
            open(key, clusterId, blob)
        } catch (_: DetailException) {
            null
        }
    }

    private fun parse(plain: ByteArray): PushDetails {
        val o = try {
            Json.parseToJsonElement(String(plain, Charsets.UTF_8)) as? JsonObject
        } catch (_: IllegalArgumentException) {
            null
        } ?: throw DetailException("details: not json")
        fun count(name: String) = ((o[name] as? JsonPrimitive)?.takeIf { !it.isString }?.intOrNull ?: 0).coerceAtLeast(0)
        val names = (o["names"] as? JsonArray).orEmpty()
            .mapNotNull { (it as? JsonPrimitive)?.takeIf { p -> p.isString }?.content }
            .take(MAX_NAMES)
        return PushDetails(count("nodes_not_ready"), count("pods_crashing"), names, count("pods_stuck"), count("rollouts_stuck"))
    }
}
