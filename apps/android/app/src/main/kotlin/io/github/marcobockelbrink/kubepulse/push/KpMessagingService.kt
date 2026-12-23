package io.github.marcobockelbrink.kubepulse.push

import com.google.firebase.messaging.FirebaseMessagingService
import com.google.firebase.messaging.RemoteMessage
import io.github.marcobockelbrink.kubepulse.core.push.PushNotice
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.widget.WidgetHost
import io.github.marcobockelbrink.kubepulse.widget.Widgets

/** Was der FCM-Dienst von der Application braucht. */
interface PushHost {
    /** Die eine Ablage des Prozesses (baut sie bei Bedarf; blockierend, nie auf Main aufrufen). */
    fun pushRepository(): ClusterRepository

    /** Neues FCM-Token: alle Cluster mit Push neu anmelden (kehrt sofort zurück). */
    fun onNewFcmToken(token: String)
}

/**
 * Empfängt die Datennachrichten des Relays (`cid`, `st`, `d`; bei Hinweisen dazu `k`, `n`, `lvl`) und zeigt sie
 * als Benachrichtigung; den Text baut [PushNotifications] aus der Ablage. Hinweise bekommen eine eigene
 * Benachrichtigung je Cluster und Art (Tag `<cid>-<kind>`), damit sie keine Statusmeldung ersetzen. Läuft auf
 * einem Hintergrund-Thread von Firebase (nie Main). Nichts wird protokolliert, weder Token noch Inhalt.
 */
class KpMessagingService : FirebaseMessagingService() {
    override fun onMessageReceived(message: RemoteMessage) {
        val host = application as? PushHost
        // Ablage nicht zu öffnen (z. B. Keystore nicht bereit): allgemeiner Text statt keiner Meldung.
        val repo = try {
            host?.pushRepository()
        } catch (_: Exception) {
            null
        }
        // Erst die Mitteilung, dann die Widgets (die fragen den Relay, nebenher: Firebase stellt Mitteilungen nacheinander zu).
        PushNotifications.content(message.data, repo, PushNotifications.locale(this))?.let { PushNotifications.show(this, it) }
        updateWidgets(message.data)
    }

    /** Die Widgets den Stand frisch holen lassen; scheitert das, holt ihn der nächste Lauf. */
    private fun updateWidgets(data: Map<String, String>) {
        try {
            val widgets = (application as? WidgetHost)?.widgetData() ?: return
            val notice = PushNotice.from(data) ?: return
            Widgets.afterPush(applicationContext, widgets, notice)
        } catch (_: Exception) {
            // Ablage nicht bereit: Das Widget holt den Stand beim nächsten Lauf.
        }
    }

    override fun onNewToken(token: String) {
        (application as? PushHost)?.onNewFcmToken(token)
    }
}
