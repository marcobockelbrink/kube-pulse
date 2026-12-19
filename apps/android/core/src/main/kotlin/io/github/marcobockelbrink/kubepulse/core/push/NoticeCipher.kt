package io.github.marcobockelbrink.kubepulse.core.push

import io.github.marcobockelbrink.kubepulse.core.CveLevel
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import java.security.GeneralSecurityException
import java.util.Base64
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

/**
 * Öffnet den Kurztext eines Hinweises wie `pushproto.OpenNotice` (Go): Base64(Nonce(12) ‖ Ciphertext ‖ Tag),
 * AES-256-GCM mit `detail_key`, AAD = cluster_id "/" kind. Der Klartext wird nie protokolliert.
 */
object NoticeCipher {
    class NoticeException(message: String) : Exception(message)

    /** Längster angenommener Blob (Zeichen), wie `pushproto.MaxNoticeBlob`. */
    const val MAX_BLOB = 256

    private const val NONCE = 12
    private const val TAG_BITS = 128

    fun open(key: ByteArray, clusterId: String, kind: String, blob: String): ByteArray {
        if (key.size != 32) throw NoticeException("notice: bad key")
        if (blob.length > MAX_BLOB) throw NoticeException("notice: too long")
        val raw = try {
            Base64.getDecoder().decode(blob)
        } catch (_: IllegalArgumentException) {
            throw NoticeException("notice: not base64")
        }
        if (raw.size < NONCE + TAG_BITS / 8) throw NoticeException("notice: too short")
        return try {
            val c = Cipher.getInstance("AES/GCM/NoPadding")
            c.init(Cipher.DECRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(TAG_BITS, raw, 0, NONCE))
            c.updateAAD("$clusterId/$kind".toByteArray(Charsets.UTF_8))
            c.doFinal(raw, NONCE, raw.size - NONCE)
        } catch (_: GeneralSecurityException) {
            throw NoticeException("notice: do not authenticate")
        }
    }

    /** Kurztext eines `cve`-Hinweises; `null` bei fehlendem oder unbrauchbarem Blob (dann gilt der Anzahl-Text). */
    fun openDetailsOrNull(key: ByteArray, clusterId: String, kind: String, blob: String?): CveDetails? {
        if (blob.isNullOrEmpty()) return null
        return try {
            CveDetails.parse(open(key, clusterId, kind, blob))
        } catch (_: NoticeException) {
            null
        }
    }
}

/**
 * Klartext eines Hinweises der Art `cve` (`pushproto.CVEDetails`): `id`, `c` (Komponente), `s` (Stufe),
 * `v` (aktuelle Versionen, z. B. "1.31.2×3,1.31.4×1"), `f` (behoben in, kommagetrennt). Gesäubert.
 *
 * @property level `null` bei unbekannter Stufe.
 */
data class CveDetails(val id: String, val component: String, val level: CveLevel?, val current: String, val fixed: String) {
    companion object {
        private const val MAX_FIELD = 128

        /** Wirft, wenn es kein JSON-Objekt ist oder die CVE-Nummer fehlt. */
        fun parse(json: ByteArray): CveDetails {
            val o = try {
                Json.parseToJsonElement(String(json, Charsets.UTF_8)) as? JsonObject
            } catch (_: IllegalArgumentException) {
                null
            } ?: throw NoticeCipher.NoticeException("notice: not json")
            fun raw(k: String) = (o[k] as? JsonPrimitive)?.takeIf { it.isString }?.content
            fun text(k: String) = PushText.sanitise(raw(k) ?: "", MAX_FIELD)
            val id = text("id").ifEmpty { throw NoticeCipher.NoticeException("notice: no id") }
            return CveDetails(id, text("c"), CveLevel.parse(raw("s")), text("v"), text("f"))
        }
    }
}
