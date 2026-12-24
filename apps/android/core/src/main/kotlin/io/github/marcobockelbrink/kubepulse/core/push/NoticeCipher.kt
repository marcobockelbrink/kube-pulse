package io.github.marcobockelbrink.kubepulse.core.push

import io.github.marcobockelbrink.kubepulse.core.CveLevel
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.longOrNull
import java.security.GeneralSecurityException
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneOffset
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

    /** Kurztext eines `cert`-Hinweises (AAD mit der Art `cert`); `null` bei fehlendem oder unbrauchbarem Blob. */
    fun openCertDetailsOrNull(key: ByteArray, clusterId: String, blob: String?): CertDetails? {
        if (blob.isNullOrEmpty()) return null
        return try {
            CertDetails.parse(open(key, clusterId, "cert", blob))
        } catch (_: NoticeException) {
            null
        }
    }

    /** Kurztext eines `node`-Hinweises (AAD mit der Art `node`); `null` bei fehlendem oder unbrauchbarem Blob. */
    fun openNodeDetailsOrNull(key: ByteArray, clusterId: String, blob: String?): NodeDetails? {
        if (blob.isNullOrEmpty()) return null
        return try {
            NodeDetails.parse(open(key, clusterId, "node", blob))
        } catch (_: NoticeException) {
            null
        }
    }

    /** Kurztext eines `support`-Hinweises (AAD mit der Art `support`); `null` bei fehlendem oder unbrauchbarem Blob. */
    fun openSupportDetailsOrNull(key: ByteArray, clusterId: String, blob: String?): SupportDetails? {
        if (blob.isNullOrEmpty()) return null
        return try {
            SupportDetails.parse(open(key, clusterId, "support", blob))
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

/**
 * Klartext eines Hinweises der Art `cert` (`pushproto.CertDetails`): `k` (Art des Zertifikats, z. B. "kubelet"),
 * `n` (Fundort), `cn` (Common Name, wird nicht angezeigt), `na` (Ablaufdatum `2006-01-02`, UTC). Gesäubert.
 *
 * @property notAfter Mitternacht UTC des Ablauftags; `null` ohne gültiges Datum.
 */
data class CertDetails(val kind: String, val name: String, val notAfter: Instant?) {
    companion object {
        private const val MAX_FIELD = 128
        private val DATE = Regex("[0-9]{4}-[0-9]{2}-[0-9]{2}")

        /** Wirft, wenn es kein JSON-Objekt ist oder die Art fehlt. */
        fun parse(json: ByteArray): CertDetails {
            val o = try {
                Json.parseToJsonElement(String(json, Charsets.UTF_8)) as? JsonObject
            } catch (_: IllegalArgumentException) {
                null
            } ?: throw NoticeCipher.NoticeException("notice: not json")
            fun text(k: String) = PushText.sanitise((o[k] as? JsonPrimitive)?.takeIf { it.isString }?.content ?: "", MAX_FIELD)
            val kind = text("k").ifEmpty { throw NoticeCipher.NoticeException("notice: no kind") }
            return CertDetails(kind, text("n"), date(text("na")))
        }

        /** `2006-01-02` als Mitternacht UTC; sonst `null` (auch für Tage, die es nicht gibt). */
        internal fun date(s: String): Instant? {
            if (!DATE.matches(s)) return null
            return try {
                LocalDate.parse(s).atStartOfDay(ZoneOffset.UTC).toInstant()
            } catch (_: java.time.format.DateTimeParseException) {
                null
            }
        }
    }
}

/**
 * Klartext eines Hinweises der Art `node` (`pushproto.NodeDetails`): `n` (Name), `t` (Zeit des Verschwindens, RFC 3339),
 * `s` (`ready` oder `notready`), `m` (Minuten nicht bereit, 0 wenn bereit), `u` (ohne vorheriges Sperren; immer wahr).
 * Gesäubert.
 *
 * @property at `null` ohne gültige Zeit.
 * @property ready Der Node war bereit, als er verschwand; alles andere als `ready` gilt als nicht bereit.
 */
data class NodeDetails(val name: String, val at: Instant?, val ready: Boolean, val notReadyMinutes: Int) {
    companion object {
        private const val MAX_FIELD = 128
        private const val MAX_MINUTES = 1_000_000L

        /** Wirft, wenn es kein JSON-Objekt ist oder der Name fehlt. */
        fun parse(json: ByteArray): NodeDetails {
            val o = try {
                Json.parseToJsonElement(String(json, Charsets.UTF_8)) as? JsonObject
            } catch (_: IllegalArgumentException) {
                null
            } ?: throw NoticeCipher.NoticeException("notice: not json")
            fun text(k: String) = PushText.sanitise((o[k] as? JsonPrimitive)?.takeIf { it.isString }?.content ?: "", MAX_FIELD)
            val name = text("n").ifEmpty { throw NoticeCipher.NoticeException("notice: no name") }
            val at = try {
                Instant.parse(text("t"))
            } catch (_: java.time.format.DateTimeParseException) {
                null
            }
            val minutes = ((o["m"] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull ?: 0L).coerceIn(0L, MAX_MINUTES).toInt()
            return NodeDetails(name, at, ready = text("s") == "ready", notReadyMinutes = minutes)
        }
    }
}

/**
 * Klartext eines Hinweises der Art `support` (`pushproto.SupportDetails`): `v` (Nebenversion, „1.35“), `e` (letzter Tag
 * mit Support, `2006-01-02`, UTC). Gesäubert.
 */
data class SupportDetails(val version: String, val ends: LocalDate) {
    companion object {
        private const val MAX_VERSION = 32

        /** Wirft, wenn es kein JSON-Objekt ist oder Version oder Datum fehlen. */
        fun parse(json: ByteArray): SupportDetails {
            val o = try {
                Json.parseToJsonElement(String(json, Charsets.UTF_8)) as? JsonObject
            } catch (_: IllegalArgumentException) {
                null
            } ?: throw NoticeCipher.NoticeException("notice: not json")
            fun raw(k: String) = (o[k] as? JsonPrimitive)?.takeIf { it.isString }?.content ?: ""
            val version = PushText.sanitise(raw("v"), MAX_VERSION).ifEmpty { throw NoticeCipher.NoticeException("notice: no version") }
            val ends = CertDetails.date(raw("e")) ?: throw NoticeCipher.NoticeException("notice: no date")
            return SupportDetails(version, ends.atZone(ZoneOffset.UTC).toLocalDate())
        }
    }
}
