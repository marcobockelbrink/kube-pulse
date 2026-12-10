package io.github.marcobockelbrink.kubepulse.security

import android.security.keystore.KeyPermanentlyInvalidatedException
import io.github.marcobockelbrink.kubepulse.core.watch.DeviceKeyLost
import java.security.UnrecoverableKeyException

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
