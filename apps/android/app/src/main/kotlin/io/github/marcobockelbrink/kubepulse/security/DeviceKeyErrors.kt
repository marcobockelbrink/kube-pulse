package io.github.marcobockelbrink.kubepulse.security

import android.security.keystore.KeyPermanentlyInvalidatedException
import io.github.marcobockelbrink.kubepulse.core.watch.DeviceKeyLost
import java.io.ByteArrayInputStream
import java.security.UnrecoverableKeyException
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.security.interfaces.ECPublicKey

/**
 * Ist [e] (oder eine Ursache) ein verlorener bzw. dauerhaft unbrauchbarer Geräteschlüssel? Dann hilft
 * nur eine neue Registrierung; ein neuer Login bindet keinen neuen Schlüssel an Kette und Tokens.
 */
fun isDeviceKeyGone(e: Throwable): Boolean {
    var c: Throwable? = e
    var depth = 0
    while (c != null && depth < 8) {
        if (c is DeviceKeyMissing || c is KeyPermanentlyInvalidatedException || c is UnrecoverableKeyException) {
            return true
        }
        c = c.cause
        depth++
    }
    return false
}

/**
 * Führt [block] aus und macht aus einem verlorenen Geräteschlüssel [DeviceKeyLost] (→ „Gerät neu
 * anmelden“). Alle anderen Fehler (Netz, Anmeldedienst) laufen unverändert durch.
 */
inline fun <T> mapDeviceKeyErrors(block: () -> T): T = try {
    block()
} catch (e: Exception) {
    if (e !is DeviceKeyLost && isDeviceKeyGone(e)) throw DeviceKeyLost(e)
    throw e
}

/**
 * Trägt das Blattzertifikat [leafDer] genau den öffentlichen Schlüssel [key] (P-256)? `false` auch, wenn es
 * sich nicht lesen lässt. Passt es nicht, gehört die Kette zu einem früheren Geräteschlüssel.
 */
fun leafMatchesKey(leafDer: ByteArray, key: ECPublicKey): Boolean {
    val leaf = try {
        CertificateFactory.getInstance("X.509").generateCertificate(ByteArrayInputStream(leafDer)) as X509Certificate
    } catch (_: Exception) {
        return false
    }
    val leafKey = leaf.publicKey as? ECPublicKey ?: return false
    return leafKey.w == key.w && leafKey.params.curve == key.params.curve
}
