package io.github.marcobockelbrink.kubepulse.core.push

import java.security.MessageDigest
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec

/**
 * Leseschlüssel für den Stand eines Clusters (Uhr) wie in Go und iOS: HMAC-SHA256(subscribe_key,
 * "kube-pulse/state-read/v1|" + device_id). Er gilt beim Relay nur für diese Abfrage und dieses Gerät.
 */
fun stateReadKey(subscribeKey: ByteArray, deviceId: String): ByteArray {
    val mac = Mac.getInstance("HmacSHA256")
    mac.init(SecretKeySpec(subscribeKey, "HmacSHA256"))
    return mac.doFinal("kube-pulse/state-read/v1|$deviceId".toByteArray(Charsets.UTF_8))
}

/**
 * Unterschrift der Relay-Anfragen wie `pushproto.Sign` (Go): Hex(HMAC-SHA256(key,
 * METHOD \n PATH \n TIMESTAMP \n Hex(SHA-256(body)))). Kopfzeilen `KP-Timestamp` und `KP-Signature`.
 */
object RelaySignature {
    const val HEADER_TIMESTAMP = "KP-Timestamp"
    const val HEADER_SIGNATURE = "KP-Signature"

    fun sign(key: ByteArray, method: String, path: String, ts: Long, body: ByteArray): String {
        val bodyHash = MessageDigest.getInstance("SHA-256").digest(body).toHex()
        val mac = Mac.getInstance("HmacSHA256")
        mac.init(SecretKeySpec(key, "HmacSHA256"))
        return mac.doFinal("$method\n$path\n$ts\n$bodyHash".toByteArray(Charsets.UTF_8)).toHex()
    }

    private fun ByteArray.toHex(): String {
        val sb = StringBuilder(size * 2)
        for (b in this) {
            val v = b.toInt() and 0xff
            sb.append(HEX[v shr 4]).append(HEX[v and 0x0f])
        }
        return sb.toString()
    }

    private const val HEX = "0123456789abcdef"
}
