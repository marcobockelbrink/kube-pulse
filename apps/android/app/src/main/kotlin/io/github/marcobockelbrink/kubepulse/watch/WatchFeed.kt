package io.github.marcobockelbrink.kubepulse.watch

import android.content.SharedPreferences
import android.content.res.Resources
import androidx.core.content.edit
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.push.DetailCipher
import io.github.marcobockelbrink.kubepulse.core.push.PushNotice
import io.github.marcobockelbrink.kubepulse.core.push.PushStatus
import io.github.marcobockelbrink.kubepulse.core.push.stateReadKey
import io.github.marcobockelbrink.kubepulse.core.watch.WatchCluster
import io.github.marcobockelbrink.kubepulse.core.watch.WatchFault
import io.github.marcobockelbrink.kubepulse.core.watch.WatchRelayAccess
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.ui.summary
import io.github.marcobockelbrink.kubepulse.widget.WidgetData
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.conflate
import kotlinx.coroutines.launch
import java.time.Instant
import java.time.temporal.ChronoUnit
import java.util.UUID

/** Uhren mit unserer Uhr-App. */
interface WatchDevices {
    /** Kennungen aller bekannten Uhren mit der Uhr-App, auch der gerade nicht verbundenen. Wirft ohne Wear-Anbindung. */
    suspend fun watches(): Set<String>

    /** Bestätigungen, die gerade in der Übertragung liegen (je Uhr die letzte). */
    suspend fun acks(): List<WatchMessage.Ack>
}

/** Was Mitteilungen, Widgets und [WatchLink] von der Application brauchen. */
interface WatchHost {
    fun watchFeed(): WatchFeed
}

/** Arten von Mitteilungen, die sich für die Uhr einzeln wählen lassen. */
enum class WatchNotice { STATUS, CVE, CERT, NODE, SUPPORT }

/**
 * @property watches Uhren mit unserer Uhr-App.
 * @property deselected Gespeichert werden die **abgewählten** Cluster, damit später hinzugefügte von selbst dabei sind.
 * @property muted Abgewählte Arten: Sie bleiben auf dem Handy.
 */
data class WatchSettings(val watches: Set<String>, val deselected: Set<UUID>, val muted: Set<WatchNotice>) {
    /** Nur dann gibt es die Seite „Uhr“, und nur dann geht etwas hinaus. */
    val installed: Boolean get() = watches.isNotEmpty()

    override fun toString(): String = "WatchSettings(installed=$installed)"
}

/**
 * Verbindet App, Mitteilungen und Uhr (wie iOS `WatchFeed`). Ohne eine Uhr mit unserer Uhr-App bleibt alles still, und
 * nichts wird abgelegt. Der Prozess kann kalt sein, wenn sich die Uhr meldet oder eine Mitteilung kommt: Alles
 * Nötige steht in den Ablagen, das Modell ([attach]) liefert nur die laufenden Ablesungen.
 *
 * Jeder Anlass läuft auf [io], einer nach dem anderen. Der zurückgegebene [Job] endet, wenn er erledigt ist.
 */
class WatchFeed(
    private val scope: CoroutineScope,
    private val io: CoroutineDispatcher,
    publisher: () -> WatchPublisher,
    private val devices: WatchDevices,
    private val widgets: () -> WidgetData,
    private val repository: () -> ClusterRepository,
    private val resources: () -> Resources,
    prefs: () -> SharedPreferences,
    private val now: () -> Instant = Instant::now,
) {
    private val publisher by lazy(publisher)
    private val prefs by lazy(prefs)
    private val mutableSettings = MutableStateFlow<WatchSettings?>(null)

    /** `null`, bis sie gelesen sind. */
    val settings: StateFlow<WatchSettings?> = mutableSettings.asStateFlow()

    @Volatile private var model: AppModel? = null

    /** Im Hintergrund zählen nur die eigenen Cluster, auch wenn die Demo noch offen ist, und keine alten Ablesungen des Modells. */
    @Volatile private var background = true

    // Nur in der Warteschlange benutzt:

    /** Dieses Gerät hat keine Wear-Anbindung: In diesem Prozess nicht weiter danach fragen. */
    private var unavailable = false

    /** Eine Uhr braucht alles noch einmal; bleibt stehen, bis die Ablage lesbar ist. */
    private var needPending = false

    private var last: Job? = null

    @Synchronized
    private fun enqueue(work: suspend () -> Unit): Job {
        val before = last
        return scope.launch(io) {
            before?.join()
            try {
                work()
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                // Ablage oder Keystore gerade nicht bereit: Der nächste Anlass versucht es neu. Nie die App beenden.
            }
        }.also { last = it }
    }

    // App

    /** Ab hier geht jeder Wechsel hinaus; was binnen einer Sekunde zusammenkommt, auf einmal. */
    fun attach(model: AppModel) {
        this.model = model
        scope.launch(io) {
            combine(model.clusters, model.isDemo) { _, _ -> }.conflate().collect {
                delay(COLLECT_MS)
                enqueue { publish() }.join()
            }
        }
    }

    fun onForeground(): Job {
        background = false
        return enqueue {
            val watches = if (state().installed || !unavailable) refresh() else null
            if (!watches.isNullOrEmpty()) readMissedAcks(watches)
            publish()
        }
    }

    /**
     * [rows]: die eigenen Cluster, bevor das Modell sie trennt. Sie gehen auch vor Ablauf der Frist hinaus, denn danach kommt
     * so bald nichts Neues; läuft die Demo, verdeckten ihre Beispiele sonst ein echtes Rot.
     */
    fun onBackground(rows: List<ClusterRow>): Job {
        background = true
        return enqueue { publish(rows, force = true) }
    }

    // Seite „Uhr“

    fun select(id: UUID, on: Boolean): Job {
        change { s ->
            val ids = if (on) s.deselected - id else s.deselected + id
            // Entfernte Cluster vergessen, aber nie anhand einer noch nicht gelesenen Liste: Sonst wären alle wieder gewählt.
            val repo = repository()
            s.copy(deselected = if (repo.isOpen) ids intersect repo.records().map { it.id }.toSet() else ids)
        }
        return enqueue { publish() }
    }

    fun setNotice(notice: WatchNotice, on: Boolean) = change { it.copy(muted = if (on) it.muted - notice else it.muted + notice) }

    // Uhr

    /** [node] hat das Paket [seq] gespeichert. */
    fun acknowledged(node: String, epoch: UUID, seq: Long): Job = enqueue {
        val watches = refresh().orEmpty() // nicht zu erfahren: nichts löschen
        publisher.acknowledged(node, epoch, seq, watches)
    }

    /** [node] hat nichts und will alles: der aktuelle Stand geht hinaus, auch unverändert. */
    fun needed(node: String): Job = enqueue {
        needPending = true
        // Die Bitte kommt von unserer Uhr-App; ist die Liste gerade nicht zu erfahren, genügt das.
        if (node !in state().watches && refresh() == null) change { it.copy(watches = it.watches + node) }
        publish()
    }

    /** Uhr-App dazugekommen oder weg. */
    fun watchesChanged(): Job = enqueue { refresh() }

    // Mitteilungen

    /** Arten, die nicht auf die Uhr sollen; leer ohne Uhr-App, dann bleibt alles, wie es war. Blockiert. */
    fun mutedNotices(): Set<WatchNotice> = state().let { if (it.installed) it.muted else emptySet() }

    /** Soll die Uhr nach dieser Mitteilung nachsehen? Jede Statusmitteilung, kein Hinweis. Blockiert. */
    fun wantsPush(notice: PushNotice): Boolean = !notice.status.isNotice && notice.status != PushStatus.UNKNOWN && state().installed

    /**
     * Zu einer Statusmitteilung, nachdem der Relay gefragt wurde (`WidgetData.refreshAfterPush`): Genau ein Paket geht hinaus,
     * auch unverändert, damit die Uhr selbst nachsieht. Farbe und Fehler ändern sich nur nach [fromPush]. Nichts für
     * abgewählte Cluster und nichts, solange vorn die Demo läuft.
     */
    fun afterPush(notice: PushNotice, since: Instant): Job = enqueue {
        val repo = repository()
        if (!wantsPush(notice) || !repo.open()) return@enqueue
        val model = model.takeIf { !background }
        if (model?.isDemo?.value == true) return@enqueue
        val record = repo.records().firstOrNull { repo.pushConfig(it.id)?.clusterId == notice.clusterId } ?: return@enqueue
        if (record.id in state().deselected) return@enqueue
        val rows = model?.ownRows()
        val clusters = ownClusters(repo, rows)
        val news = fromPush(repo, record, notice, since, rows)
        publisher.requested()
        publisher.update(clusters.map { c -> news?.takeIf { c.id == record.id }?.invoke(c) ?: c }, demo = false, force = true)
    }

    /**
     * Farbe und Fehler nach einer Mitteilung; `null`: Es bleibt beim Bekannten. Die Mitteilung nennt ihre Zeit nicht und kann
     * verspätet sein: Nur wenn der Relay seit [since] dieselbe Farbe nannte, gilt sie, und zwar ab der letzten Meldung des
     * Clusters. Die Uhr braucht sie im Paket, denn sie selbst fragt den Relay höchstens einmal je Minute.
     */
    private suspend fun fromPush(
        repo: ClusterRepository, record: ClusterRecord, notice: PushNotice, since: Instant, rows: List<ClusterRow>?,
    ): ((WatchCluster) -> WatchCluster)? {
        val colour = colour(notice.status) ?: return null
        if (liveReading(rows?.firstOrNull { it.id == record.id }) != null) return null // die App sieht den Cluster gerade selbst
        val known = widgets().clusters()?.firstOrNull { it.id == record.id }
        // Abgelegt ist die Antwort auf Millisekunden gerundet.
        val relay = known?.relay?.takeIf { it.at >= since.truncatedTo(ChronoUnit.MILLIS) } ?: return null
        if (relay.state.status != colour) return null
        // Was die App danach selbst sah, gilt.
        val sent = publisher.reading(record.id)
        val seen = listOfNotNull(sent?.at, known.app?.at).filter { it <= now() }.maxOrNull()
        if (seen != null && seen > relay.state.lastReport) return null
        // Grün und Gelb während eines Updates sind am Handy blau.
        val light = if (relay.state.updating && colour != Light.RED) WidgetLight.UPDATING else WidgetLight.of(colour)
        val reading = WidgetReading(light, relay.state.lastReport)
        val faults = if (light == WidgetLight.RED || light == WidgetLight.YELLOW) faults(repo, record, notice) else null
        if (faults == null && reading == sent) return null // dieselbe Meldung: Ihre bekannten Fehler bleiben
        return {
            it.copy(reading = reading, faults = faults?.first.orEmpty(), moreFaults = faults?.second ?: 0, faultsAt = faults?.let { reading.at }, updateText = null)
        }
    }

    /** Fehler aus der Mitteilung; `null` ohne „Details mitsenden“ oder ohne lesbare Details. */
    private fun faults(repo: ClusterRepository, record: ClusterRecord, notice: PushNotice): Pair<List<WatchFault>, Int>? {
        if (record.push?.details != true) return null
        return repo.pushConfig(record.id)?.let { DetailCipher.openOrNull(it.detailKey, notice.clusterId, notice.details) }?.let { watchFaults(resources(), it) }
    }

    private fun colour(s: PushStatus): Light? = when (s) {
        PushStatus.RED -> Light.RED
        PushStatus.YELLOW -> Light.YELLOW
        PushStatus.GREEN -> Light.GREEN
        else -> null
    }

    // intern, nur in der Warteschlange

    /** Fragt, welche Uhren es gibt; `null`: nicht zu erfahren, dann bleibt es beim Bekannten. */
    private suspend fun refresh(): Set<String>? {
        val old = state().watches
        val found = try {
            devices.watches()
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            unavailable = old.isEmpty() && wearMissing(e)
            return null
        }
        unavailable = false
        if (found != old) change { it.copy(watches = found) }
        if (found.isEmpty()) {
            publisher.forget()
        } else {
            if (!old.containsAll(found)) {
                needPending = true // die neue Uhr hat noch nichts
                publish(force = true)
            }
            publisher.known(found)
        }
        return found
    }

    /** Bestätigt, als die Ablage nicht lesbar war: Das Paket läge sonst bis zum nächsten in der Übertragung. */
    private suspend fun readMissedAcks(watches: Set<String>) {
        if (!publisher.awaitsAck()) return
        val acks = try {
            devices.acks()
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            return
        }
        acks.forEach { publisher.acknowledged(it.node, it.epoch, it.seq, watches) }
    }

    private suspend fun publish(rows: List<ClusterRow>? = null, force: Boolean = false) {
        if (!state().installed) return
        val repo = repository()
        if (!repo.open()) return
        if (needPending) {
            needPending = false
            publisher.requested()
        }
        val model = model.takeIf { !background }
        val demo = model?.demoRows()
        if (demo != null) {
            publisher.update(demo.map { cluster(it.id, it.name, it, relay = null) }, demo = true, force = force)
        } else {
            publisher.update(ownClusters(repo, rows ?: model?.ownRows()), demo = false, force = force)
        }
    }

    /**
     * Gewählte eigene Cluster in fester Reihenfolge. Ohne laufende Ablesung in [rows] gilt, was die Uhr schon weiß
     * (`WatchPublisher.update`), und wo sie noch nichts weiß, die letzte Ablesung für die Widgets, ohne Fehler.
     */
    private suspend fun ownClusters(repo: ClusterRepository, rows: List<ClusterRow>?): List<WatchCluster> {
        val byId = rows.orEmpty().associateBy { it.id }
        val deselected = state().deselected
        val clusters = repo.records().filter { it.id !in deselected }.map { r -> cluster(r.id, r.config.name, byId[r.id], access(repo, r.id)) }
        val unknown = clusters.filter { it.reading == null && publisher.reading(it.id) == null }.map { it.id }.toSet()
        if (unknown.isEmpty()) return clusters
        val last = widgets().clusters().orEmpty().associate { it.id to it.app }
        return clusters.map { if (it.id in unknown) it.copy(reading = last[it.id]) else it }
    }

    /** `null`: Die App sieht den Cluster gerade nicht. */
    private fun liveReading(row: ClusterRow?): WidgetReading? {
        val at = (row?.state as? ClusterState.Live)?.receivedAt ?: return null
        return WidgetLight.of(row.display)?.let { WidgetReading(it, at) }
    }

    /** Farbe und Fehler stammen aus derselben Ablesung. */
    private fun cluster(id: UUID, name: String, row: ClusterRow?, relay: WatchRelayAccess?): WatchCluster {
        val reading = liveReading(row)
        if (row == null || reading == null) return WatchCluster(id, name, null, emptyList(), 0, null, null, relay)
        val (shown, more) = watchFaults(resources(), row.summary(now()))
        val update = row.update?.takeIf { row.display == DisplayLight.UPDATING && it.total > 0 }
        return WatchCluster(
            id, name, reading, shown, more, reading.at,
            update?.let { resources().getString(R.string.watch_update_nodes, it.done, it.total) }, relay,
        )
    }

    /** Lesezugang für die Uhr, nur wo auch die Widgets den Relay fragen. Vom Push-Zugang geht nur der abgeleitete Schlüssel hinaus. */
    private fun access(repo: ClusterRepository, id: UUID): WatchRelayAccess? {
        if (!widgets().asksRelay(id)) return null
        val cfg = repo.pushConfig(id) ?: return null
        val device = repo.deviceId()
        return WatchRelayAccess(cfg.relayUrl, cfg.clusterId, device, stateReadKey(cfg.subscribeKey, device))
    }

    // Einstellungen

    @Synchronized
    private fun state(): WatchSettings = mutableSettings.value ?: WatchSettings(
        watches = strings(WATCHES).orEmpty(),
        deselected = strings(DESELECTED).orEmpty().mapNotNull(::uuidOrNull).toSet(),
        muted = strings(MUTED)?.let { names -> WatchNotice.entries.filter { it.name in names }.toSet() } ?: DEFAULT_MUTED,
    ).also { mutableSettings.value = it }

    private fun strings(key: String): Set<String>? = prefs.getStringSet(key, null)?.toSet()

    /** Wirkt sofort und geht nie verloren, auch wenn gerade ein anderer Anlass läuft. */
    @Synchronized
    private fun change(edit: (WatchSettings) -> WatchSettings) {
        val old = state()
        val new = edit(old)
        mutableSettings.value = new
        prefs.edit {
            if (new.watches != old.watches) putStringSet(WATCHES, new.watches)
            if (new.deselected != old.deselected) putStringSet(DESELECTED, new.deselected.map(UUID::toString).toSet())
            if (new.muted != old.muted) putStringSet(MUTED, new.muted.map { it.name }.toSet())
        }
    }

    companion object {
        const val DESELECTED = "watch.deselected"
        private const val MUTED = "watch.muted"
        private const val WATCHES = "watch.nodes"
        private const val COLLECT_MS = 1_000L

        /** Voreingestellt kommt nur der Status auf die Uhr. */
        private val DEFAULT_MUTED = WatchNotice.entries.toSet() - WatchNotice.STATUS
    }
}
