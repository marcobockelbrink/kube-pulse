package io.github.marcobockelbrink.kubepulse.push

import io.github.marcobockelbrink.kubepulse.ui.appLocale
import android.Manifest
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import android.os.Build
import androidx.core.app.NotificationCompat
import androidx.core.app.NotificationManagerCompat
import androidx.core.content.ContextCompat
import io.github.marcobockelbrink.kubepulse.MainActivity
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold
import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.push.DetailCipher
import io.github.marcobockelbrink.kubepulse.core.push.NoticeCipher
import io.github.marcobockelbrink.kubepulse.core.push.PushNotice
import io.github.marcobockelbrink.kubepulse.core.push.PushStatus
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.PushText
import io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.watch.WatchNotice
import java.time.Instant
import java.util.Locale
import java.util.UUID
import io.github.marcobockelbrink.kubepulse.shared.R as SharedR

/**
 * Benachrichtigungen „<Name> ist rot“ im Kanal „Cluster-Status“ (hohe Wichtigkeit), eine je Cluster
 * (Tag = `cid`, eine neue ersetzt die alte).
 *
 * - Den Text baut das Telefon: Name nur aus der Ablage, Details nur entschlüsselt (AES-GCM, AAD = `cid`) und
 *   nur, wenn der Details-Schalter an ist. Allgemeiner Text nur, wenn sich der Cluster nicht bestimmen lässt
 *   (Ablage unlesbar, cid unbekannt) oder der Status unbekannt ist. Verworfen wird eine Meldung, deren
 *   Schalter aus ist, und eine für einen vom Nutzer entfernten Cluster (Abmeldung noch offen). Fremde Zeichen
 *   säubert und kürzt [PushText].
 * - Auf dem Sperrbildschirm erscheint nur die allgemeine Fassung (ohne Namen).
 * - Tippen öffnet die App beim Cluster-Detail ([EXTRA_CLUSTER]); App-Sperre und Abdeckung gelten wie immer.
 * - Hinweise (`notice_new`, `notice_resolved`, Art in `k`) haben eine eigene Benachrichtigung je Cluster und Art
 *   (Tag `<cid>-<kind>`), damit sie keine Statusmeldung ersetzen. Name nur bei bekanntem Cluster mit Schwelle,
 *   Kurztext nur mit Details-Schalter und gültigem Blob (AAD `cid/kind`), sonst die Anzahl; fremde Art oder
 *   unbekannter Cluster: allgemeiner Text. Schwelle aus: verworfen.
 */
object PushNotifications {
    const val CHANNEL = "cluster_status"

    /** Lokale ID (UUID) des Clusters, dessen Detail die App beim Tippen öffnet. */
    const val EXTRA_CLUSTER = "io.github.marcobockelbrink.kubepulse.CLUSTER"

    private const val ID = 1

    /**
     * Inhalt einer Benachrichtigung. [tag] = cluster_id (eine je Cluster) bzw. `<cid>-<kind>` bei Hinweisen,
     * [cluster] = lokale ID oder `null`, [notice]: Hinweis (allgemeiner Text auf dem Sperrbildschirm passend dazu),
     * [localOnly]: bleibt auf dem Handy, geht nicht an eine Uhr.
     */
    data class Content(val tag: String, val title: String, val text: String, val cluster: UUID?, val notice: Boolean = false, val localOnly: Boolean = false) {
        override fun toString(): String = "Content(tag=$tag)" // nie Namen ins Log
    }

    /**
     * Inhalt aus den FCM-Daten (`cid`, `st`, `d`). `null`, wenn es keine Nachricht unseres Relays ist (keine
     * cluster_id). [repo] `null`: Ablage nicht verfügbar (allgemeiner Text). [muted]: Arten, die nicht auf die Uhr sollen. Blockiert; nicht auf Main aufrufen.
     */
    fun content(data: Map<String, String>, repo: ClusterRepository?, locale: Locale, now: Instant = Instant.now(), muted: Set<WatchNotice> = emptySet()): Content? {
        val notice = PushNotice.from(data) ?: return null
        return content(notice, repo, locale, now)?.copy(localOnly = kind(notice) in muted)
    }

    /** Art für die Auswahl der Seite „Uhr“; `null`: unbekannt, geht immer mit. */
    private fun kind(n: PushNotice): WatchNotice? = when {
        n.status == PushStatus.UNKNOWN -> null
        !n.status.isNotice -> WatchNotice.STATUS
        n.kind == "cve" -> WatchNotice.CVE
        n.kind == "cert" -> WatchNotice.CERT
        n.kind == "node" -> WatchNotice.NODE
        n.kind == "support" -> WatchNotice.SUPPORT
        else -> null
    }

    private fun content(notice: PushNotice, repo: ClusterRepository?, locale: Locale, now: Instant): Content? {
        val readable = try {
            repo != null && repo.open()
        } catch (_: Exception) {
            false
        }
        // Ablage nicht lesbar: der Cluster lässt sich nicht bestimmen → allgemeiner Text.
        val record = if (readable) repo!!.records().firstOrNull { repo.pushConfig(it.id)?.clusterId == notice.clusterId } else null
        if (readable && record == null && repo!!.unsubscribePending(notice.clusterId)) {
            return null // vom Nutzer entfernt, Abmeldung beim Relay noch offen: nicht mehr melden
        }
        if (notice.status.isNotice) return noticeContent(notice, record, record?.let { repo?.pushConfig(it.id) }, locale, now)
        if (record != null && !wanted(record.push, notice.status)) return null // Schalter dafür ist aus
        val cfg = record?.let { repo?.pushConfig(it.id) }
        val details = if (cfg != null && record.push?.details == true && notice.status != PushStatus.UNKNOWN && !notice.status.isSilence) {
            DetailCipher.openOrNull(cfg.detailKey, notice.clusterId, notice.details)
        } else {
            null
        }
        val (title, text) = PushText.render(notice, record?.config?.name, details, locale)
        return Content(notice.clusterId, title, text, record?.id)
    }

    /**
     * Hinweis: eigener Tag je Art; Name und Kurztext wie iOS `PushRewrite.noticeContent`. Bekannt sind die Arten `cve`,
     * `cert`, `node` und `support`; eine andere bekommt den allgemeinen Text. [now] für die Tage bis zum Ablauf eines Zertifikats.
     */
    private fun noticeContent(
        notice: PushNotice,
        record: io.github.marcobockelbrink.kubepulse.store.ClusterRecord?,
        cfg: io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig?,
        locale: Locale,
        now: Instant,
    ): Content? {
        val tag = noticeTag(notice.clusterId, notice.kind)
        val push = record?.push
        val known = record != null && (notice.kind == "cve" || notice.kind == "cert" || notice.kind == "node" || notice.kind == "support")
        // Schwelle der jeweiligen Art aus: verworfen.
        if (record != null && notice.kind == "cve" && (push == null || push.cveMin == CveThreshold.OFF)) return null
        if (record != null && notice.kind == "cert" && (push == null || push.certMin == CertThreshold.OFF)) return null
        if (record != null && notice.kind == "node" && (push == null || push.nodeMin == NodeThreshold.OFF)) return null
        if (record != null && notice.kind == "support" && (push == null || push.supportMin == SupportThreshold.OFF)) return null
        val sealed = known && push?.details == true && cfg != null
        val name = record?.config?.name?.takeIf { known }
        val (title, text) = if (notice.kind == "support") {
            val details = if (sealed) NoticeCipher.openSupportDetailsOrNull(cfg!!.detailKey, notice.clusterId, notice.details) else null
            PushText.renderSupport(notice, name, details, locale, now)
        } else if (notice.kind == "node") {
            val details = if (sealed) NoticeCipher.openNodeDetailsOrNull(cfg!!.detailKey, notice.clusterId, notice.details) else null
            PushText.renderNode(notice, name, details, locale)
        } else if (notice.kind == "cert") {
            val details = if (sealed) NoticeCipher.openCertDetailsOrNull(cfg!!.detailKey, notice.clusterId, notice.details) else null
            PushText.renderCert(notice, name, details, locale, now)
        } else {
            val details = if (sealed) NoticeCipher.openDetailsOrNull(cfg!!.detailKey, notice.clusterId, "cve", notice.details) else null
            PushText.renderNotice(notice, name, details, locale)
        }
        return Content(tag, title, text, record?.id, notice = true)
    }

    /** Tag der Benachrichtigung eines Hinweises: `<cid>-<kind>` (nie gleich dem Status-Tag `<cid>`). */
    fun noticeTag(clusterId: String, kind: String?): String = "$clusterId-${kind ?: "notice"}"

    /** Gilt der Schalter für diesen Status? Unbekannter Status: allgemeiner Text (lässt sich keinem Schalter zuordnen). */
    private fun wanted(switches: PushSwitches?, status: PushStatus): Boolean {
        val s = switches ?: return false
        return when (status) {
            PushStatus.RED -> s.red
            PushStatus.YELLOW -> s.yellow
            PushStatus.GREEN -> s.green
            PushStatus.UNREACHABLE, PushStatus.NOT_AWAKE, PushStatus.REACHABLE -> s.unreachable
            PushStatus.NOTICE_NEW, PushStatus.NOTICE_RESOLVED, PushStatus.UNKNOWN -> s.anyOn
        }
    }

    /** Kanal anlegen (idempotent); Name und Beschreibung in der Gerätesprache. */
    fun ensureChannel(context: Context) {
        val channel = NotificationChannel(CHANNEL, context.getString(R.string.push_channel), NotificationManager.IMPORTANCE_HIGH).apply {
            description = context.getString(R.string.push_channel_description)
            lockscreenVisibility = android.app.Notification.VISIBILITY_PRIVATE
        }
        context.getSystemService(NotificationManager::class.java)?.createNotificationChannel(channel)
    }

    /** Zeigt [content] (ersetzt eine frühere Meldung desselben Clusters); ohne Erlaubnis nichts. */
    fun show(context: Context, content: Content) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU &&
            ContextCompat.checkSelfPermission(context, Manifest.permission.POST_NOTIFICATIONS) != PackageManager.PERMISSION_GRANTED
        ) {
            return
        }
        ensureChannel(context)
        val open = Intent(context, MainActivity::class.java)
            .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_SINGLE_TOP)
            .setIdentifier(content.tag) // eine PendingIntent je Cluster
        content.cluster?.let { open.putExtra(EXTRA_CLUSTER, it.toString()) }
        val tap = PendingIntent.getActivity(context, 0, open, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT)
        val generic = if (content.notice) {
            PushText.genericNotice(locale(context))
        } else {
            PushText.render(PushNotice(content.tag, PushStatus.UNKNOWN, null), null, null, locale(context)).first
        }
        val public = NotificationCompat.Builder(context, CHANNEL)
            .setSmallIcon(SharedR.drawable.ic_notification)
            .setContentTitle(generic)
            .build()
        val n = NotificationCompat.Builder(context, CHANNEL)
            .setSmallIcon(SharedR.drawable.ic_notification)
            .setColor(ContextCompat.getColor(context, R.color.kp_notification))
            .setContentTitle(content.title)
            .apply { if (content.text.isNotEmpty()) setContentText(content.text).setStyle(NotificationCompat.BigTextStyle().bigText(content.text)) }
            .setCategory(NotificationCompat.CATEGORY_STATUS)
            .setPriority(NotificationCompat.PRIORITY_HIGH)
            .setVisibility(NotificationCompat.VISIBILITY_PRIVATE)
            .setPublicVersion(public)
            .setAutoCancel(true)
            .setLocalOnly(content.localOnly)
            .setContentIntent(tap)
            .build()
        try {
            NotificationManagerCompat.from(context).notify(content.tag, ID, n)
        } catch (_: SecurityException) {
            // Erlaubnis gerade entzogen: nichts anzeigen.
        }
    }

    /**
     * Nimmt die Benachrichtigungen des Clusters [tag] (`cluster_id`) weg (z. B. nach dem Entfernen): die Statusmeldung
     * und alle Hinweise (`<cid>-<kind>`).
     */
    fun cancel(context: Context, tag: String) {
        val nm = NotificationManagerCompat.from(context)
        nm.cancel(tag, ID)
        val notices = try {
            context.getSystemService(NotificationManager::class.java)?.activeNotifications.orEmpty()
        } catch (_: RuntimeException) {
            emptyArray()
        }
        notices.filter { it.id == ID && it.tag?.startsWith("$tag-") == true }.forEach { nm.cancel(it.tag, ID) }
    }

    /** Sprache der App-Texte (wie Android sie gewählt hat, siehe [appLocale]), für [PushText]. */
    fun locale(context: Context): Locale = appLocale(context.resources)
}
