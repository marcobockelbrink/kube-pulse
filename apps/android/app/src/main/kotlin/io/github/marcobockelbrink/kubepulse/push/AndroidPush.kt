package io.github.marcobockelbrink.kubepulse.push

import android.content.Context
import android.os.Build
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.edit
import com.google.android.gms.tasks.Task
import com.google.firebase.messaging.FirebaseMessaging
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.RelayClient
import io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.coroutines.resume
import kotlin.time.Duration.Companion.seconds

/** [RelayClient] (Core) als [RelayApi]. */
class RelayClientApi(private val client: RelayClient) : RelayApi {
    override suspend fun subscribe(cfg: PushClusterConfig, deviceId: String, fcmToken: String, switches: PushSwitches) =
        client.subscribe(cfg, deviceId, fcmToken, switches)

    override suspend fun unsubscribe(cfg: PushClusterConfig, deviceId: String) = client.unsubscribe(cfg, deviceId)

    override suspend fun putSleep(cfg: PushClusterConfig, deviceId: String, schedule: SleepSchedule) =
        client.putSleep(cfg, deviceId, schedule)

    override suspend fun deleteSleep(cfg: PushClusterConfig, deviceId: String) = client.deleteSleep(cfg, deviceId)

    override suspend fun state(cfg: PushClusterConfig, deviceId: String) = client.state(cfg, deviceId)
}

/**
 * FCM-Token von Firebase. Das automatische Anlegen ist im Manifest aus, damit die App Google erst kontaktiert,
 * wenn Push gebraucht wird; beim ersten Abruf wird es eingeschaltet (sonst meldet Firebase neue Tokens nicht).
 *
 * @param enabled Build mit `google-services.json`; ohne ist Firebase nicht eingerichtet → `null`.
 */
class FirebaseTokens(private val enabled: Boolean) : FcmTokens {
    override suspend fun current(): String? {
        if (!enabled) return null
        return try {
            val messaging = FirebaseMessaging.getInstance()
            if (!messaging.isAutoInitEnabled) messaging.isAutoInitEnabled = true
            // Nur Tokens in der Form, die der Relay annimmt (sonst würde RelayClient werfen).
            withTimeoutOrNull(TIMEOUT) { messaging.token.awaitOrNull() }?.takeIf { TOKEN.matches(it) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            null // keine Play-Dienste, Firebase nicht eingerichtet, kein Netz
        }
    }

    private companion object {
        val TIMEOUT = 20.seconds
        val TOKEN = Regex("[A-Za-z0-9_:-]{100,1024}")
    }
}

/** Ergebnis eines Play-Dienste-[Task] (`null` bei Fehler oder Abbruch); Rückruf direkt, nicht auf Main. */
private suspend fun <T> Task<T>.awaitOrNull(): T? = suspendCancellableCoroutine { cont ->
    addOnCompleteListener({ it.run() }) { t -> cont.resume(if (t.isSuccessful) t.result else null) }
}

/** Erlaubnis aus dem System; „schon gefragt“ in den Einstellungen der App (kein Geheimnis, keine Sicherung). */
class AndroidNotificationAccess(private val context: Context) : NotificationAccess {
    private val prefs get() = context.getSharedPreferences("kp.settings", Context.MODE_PRIVATE)

    override fun allowed(): Boolean = NotificationManagerCompat.from(context).areNotificationsEnabled()

    override fun canAsk(): Boolean = Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU && !prefs.getBoolean(KEY, false)

    override fun markAsked() {
        prefs.edit(commit = true) { putBoolean(KEY, true) }
    }

    override fun cancel(tag: String) = PushNotifications.cancel(context, tag)

    private companion object {
        const val KEY = "notificationsAsked"
    }
}
