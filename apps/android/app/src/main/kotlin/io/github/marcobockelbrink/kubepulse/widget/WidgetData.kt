package io.github.marcobockelbrink.kubepulse.widget

import android.content.SharedPreferences
import androidx.core.content.edit
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.PushNotice
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetCluster
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetRelayReading
import io.github.marcobockelbrink.kubepulse.push.RelayApi
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.util.UUID

/** Was die Widgets von der Application brauchen (blockierend, nie auf Main aufrufen). */
interface WidgetHost {
    fun widgetData(): WidgetData
}

/**
 * Stand und Auswahl der Widgets. Farben, Zeiten, Schlafzeiten und Cluster-IDs liegen in eigenen SharedPreferences
 * (nichts Geheimes, von Sicherungen ausgenommen); Namen und Schlüssel kommen immer aus der verschlüsselten Ablage.
 */
class WidgetData(
    private val repo: ClusterRepository,
    private val relay: RelayApi?,
    private val prefs: SharedPreferences,
    private val clock: Clock = Clock.systemUTC(),
) {
    /** Die Cluster samt Stand; `null`, wenn die Ablage nicht lesbar ist (Gerät noch nicht entsperrt). */
    fun clusters(): List<WidgetCluster>? {
        if (!repo.open()) return null
        return repo.records().map { r ->
            WidgetCluster(r.id, r.config.name, appReading(r.id), if (relayActive(r.id)) relayReading(r.id) else null)
        }
    }

    /**
     * Fragt den Relay nach dem Stand der [chosen] Cluster (`null`: alle), höchstens einmal je [REUSE]. Nur Cluster,
     * für die die App ohnehin mit dem Relay spricht; [force] übergeht die Wartezeit. Fehler bleiben still: Dann gilt der letzte Stand, der von
     * selbst veraltet.
     */
    suspend fun refresh(chosen: Set<UUID>?, force: Boolean = false) {
        val api = relay ?: return
        if (!repo.open()) return
        coroutineScope {
            repo.records().map { it.id }.filter { (chosen == null || it in chosen) && relayActive(it) }.map { id ->
                async {
                    val known = relayReading(id)
                    // Vor der Anfrage gestempelt: Was währenddessen geschrieben wird, ist jünger und gewinnt.
                    val asked = clock.instant()
                    if (!force && known != null && Duration.between(known.at, asked).let { !it.isNegative && it < REUSE }) return@async
                    val cfg = repo.pushConfig(id) ?: return@async
                    val state = api.state(cfg, repo.deviceId()).getOrNull() ?: return@async
                    if (repo.record(id) != null) putRelay(id, WidgetRelayReading(state, asked))
                }
            }.awaitAll()
        }
    }

    /**
     * Zu einem Cluster kam eine Statusmitteilung: den Relay jetzt fragen, auch wenn gerade erst gelesen wurde. Die Farbe der
     * Mitteilung selbst wird nicht übernommen, denn sie kann verspätet ankommen und nennt ihre Zeit nicht. `false`: kein
     * bekannter Cluster oder ein Hinweis (Sicherheitslücke, Zertifikat), der nichts über die Ampel sagt.
     */
    suspend fun refreshAfterPush(notice: PushNotice): Boolean {
        if (notice.status.isNotice || !repo.open()) return false
        val id = repo.records().firstOrNull { repo.pushConfig(it.id)?.clusterId == notice.clusterId }?.id ?: return false
        refresh(setOf(id), force = true)
        return true
    }

    /**
     * Was die App gerade sieht ([readings]: nur Cluster mit frischem Puls). Geschrieben wird bei jedem Wechsel, sonst
     * höchstens alle [WRITE_AFTER] oder mit [force]. `true`, wenn die Widgets neu gezeichnet werden sollen.
     */
    fun publish(readings: Map<UUID, WidgetReading>, force: Boolean = false): Boolean {
        if (!repo.isOpen) return false
        val names = repo.records().associate { it.id to it.config.name }
        val changed = readings.filterKeys { it in names }.filter { (id, r) ->
            val old = appReading(id)
            old == null || old.light != r.light || (force && old != r) || Duration.between(old.at, r.at).abs() >= WRITE_AFTER
        }
        val gone = prefs.all.keys.filter { k ->
            (k.startsWith(APP) || k.startsWith(RELAY)) && names.keys.none { k.endsWith(it.toString()) }
        }
        val list = names.entries.map { "${it.key}=${it.value.hashCode()}" }.sorted().joinToString(",")
        val listChanged = prefs.getString(LIST, null) != list
        if (changed.isEmpty() && gone.isEmpty() && !listChanged) return false
        prefs.edit {
            changed.forEach { (id, r) -> putString(APP + id, "${r.light.name}|${r.at.toEpochMilli()}") }
            gone.forEach(::remove)
            putString(LIST, list)
        }
        return true
    }

    /** Auswahl eines Widgets; `null`: alle Cluster. */
    fun chosen(widget: Int): Set<UUID>? = prefs.getString(CHOSEN + widget, null)?.split(',')
        ?.mapNotNull { runCatching { UUID.fromString(it) }.getOrNull() }?.toSet()?.ifEmpty { null }

    fun choose(widget: Int, ids: Set<UUID>?) = prefs.edit {
        if (ids.isNullOrEmpty()) remove(CHOSEN + widget) else putString(CHOSEN + widget, ids.joinToString(","))
    }

    fun forget(widget: Int) = prefs.edit { remove(CHOSEN + widget) }

    /** Fragt die App für diesen Cluster den Relay? Nur dann darf es auch die Uhr. */
    fun asksRelay(id: UUID): Boolean = relay != null && relayActive(id)

    private fun relayActive(id: UUID): Boolean =
        repo.record(id)?.push?.anyOn == true && repo.pushConfig(id) != null && repo.pushSynced(id) != null && !repo.noSilence(id)

    private fun appReading(id: UUID): WidgetReading? {
        val (light, at) = split(APP + id) ?: return null
        return WidgetLight.entries.firstOrNull { it.name == light }?.let { WidgetReading(it, at) }
    }

    private fun relayReading(id: UUID): WidgetRelayReading? {
        val (json, at) = split(RELAY + id) ?: return null
        return ClusterRelayState.parse(json)?.let { WidgetRelayReading(it, at) }
    }

    private fun split(key: String): Pair<String, Instant>? {
        val raw = prefs.getString(key, null) ?: return null
        val at = raw.substringAfterLast('|', "").toLongOrNull() ?: return null
        return raw.substringBeforeLast('|') to Instant.ofEpochMilli(at)
    }

    /** Eine Ablesung ersetzt nie eine jüngere (zwei Abfragen zugleich). */
    private fun putRelay(id: UUID, r: WidgetRelayReading) = synchronized(LOCK) {
        val old = relayReading(id)
        if (old != null && old.at > r.at && old.at <= clock.instant()) return@synchronized
        prefs.edit { putString(RELAY + id, "${r.keepingColor(old).state.toJson()}|${r.at.toEpochMilli()}") }
    }

    companion object {
        const val PREFS = "kp.widgets"
        val REUSE: Duration = Duration.ofSeconds(60)
        val WRITE_AFTER: Duration = Duration.ofMinutes(5)
        private const val APP = "app."
        private const val RELAY = "relay."
        private const val CHOSEN = "chosen."
        private const val LIST = "list"
        private val LOCK = Any()
    }
}
