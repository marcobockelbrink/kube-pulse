package io.github.marcobockelbrink.kubepulse.watch

import io.github.marcobockelbrink.kubepulse.core.saturatedSum
import io.github.marcobockelbrink.kubepulse.core.watch.WatchCluster
import io.github.marcobockelbrink.kubepulse.core.watch.WatchPayload
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.store.EventLogFile
import io.github.marcobockelbrink.kubepulse.store.Presence
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import kotlinx.serialization.json.put
import java.io.IOException
import java.time.Duration
import java.time.Instant
import java.util.UUID

/** Weg zur Uhr (in der App [DataLayer]). Eine Ausnahme heißt: nicht geschehen. */
interface WatchChannel {
    /** Legt das Paket (`WatchPayload` als JSON) für alle Uhren bereit; es ersetzt das vorige. */
    suspend fun push(json: String)

    /** Nach der Bestätigung: Die Übertragung soll keine Kopie behalten. Heißt **nicht** „alle Cluster entfernt“. */
    suspend fun clear()
}

/**
 * Schickt der Uhr den Stand der gewählten Cluster (wie iOS `WatchPublisher`): bei jedem Wechsel (Farbe, Fehler, Name,
 * Cluster dazu oder weg, Relay an oder aus, Demo), sonst höchstens alle [REFRESH_AFTER].
 *
 * `epoch`, `seq` und das zuletzt Gesendete liegen verschlüsselt in [file] und überstehen einen Neustart. Nach einer
 * Neuinstallation entsteht eine neue `epoch`, und die Uhr verwirft das Alte. Alle Aufrufe laufen nacheinander und
 * blockieren (Datei, Keystore): nie auf Main.
 */
class WatchPublisher(private val channel: WatchChannel, private val file: SecureFile, private val now: () -> Instant = Instant::now) {
    /**
     * @property sent Das letzte Paket ging hinaus; sonst schickt der nächste Anlass es auf jeden Fall.
     * @property acks Uhren, die genau dieses Paket bestätigt haben.
     * @property cleared In der Übertragung liegt nichts mehr.
     * @property real Zuletzt gesendete eigene Cluster; `null`: keine. Bleiben während der Demo stehen.
     * @property demo Beispiele, solange zuletzt die Demo gesendet wurde.
     */
    private data class Link(
        val epoch: UUID = UUID.randomUUID(),
        val seq: Long = 0,
        val sent: Boolean = false,
        val acks: Set<String> = emptySet(),
        val cleared: Boolean = true,
        val real: List<WatchCluster>? = null,
        val demo: List<WatchCluster>? = null,
    ) {
        val payload get() = WatchPayload(epoch, seq, demo != null, demo ?: real.orEmpty())
        val hasContent get() = real != null || demo != null
        override fun toString(): String = "Link(seq=$seq)"
    }

    private val mutex = Mutex()
    private var link: Link? = null

    /** Stehen noch aus, weil die Ablage nicht les- oder schreibbar war. */
    private var forgetPending = false
    private var requestPending = false

    /**
     * [clusters]: alle für die Uhr gewählten. Ohne `reading` oder mit einer älteren gilt die letzte Ablesung samt ihren Fehlern
     * weiter, etwa die aus einer Mitteilung. [force] schickt auch eine nur jüngere Ablesung.
     */
    suspend fun update(clusters: List<WatchCluster>, demo: Boolean, force: Boolean = false) = mutex.withLock {
        if (!finishForget()) return@withLock
        val s = load() ?: return@withLock
        val known = (if (demo) s.demo else s.real).orEmpty().associateBy { it.id }
        val next = clusters.map { c ->
            val k = known[c.id]?.takeIf { newer(it.reading, c.reading) }
            val merged = if (k == null) {
                c
            } else {
                // Fehler gehören zu ihrer Ablesung und gehen nur mit ihr zusammen.
                c.copy(reading = k.reading, faults = k.faults, moreFaults = k.moreFaults, faultsAt = k.faultsAt, updateText = k.updateText)
            }
            if (demo) merged.copy(relay = null) else merged
        }
        val old = if (demo) s.demo else s.real.takeIf { s.demo == null }
        if (s.sent && !requestPending && old != null && (old == next || !(force || matters(old, next)))) return@withLock
        send(if (demo) s.copy(demo = next) else s.copy(real = next, demo = null))
    }

    /** Die Uhr [node] hat das Paket [seq] gespeichert. [watches]: alle Uhren mit unserer Uhr-App; leer: gerade nicht bekannt. */
    suspend fun acknowledged(node: String, epoch: UUID, seq: Long, watches: Set<String>) = mutex.withLock {
        // Auch ohne `sent`: Wer das Paket bestätigt, hat es bekommen (App vor dem Vermerk beendet).
        val s = load()?.takeIf { it.epoch == epoch && it.seq == seq && it.hasContent && !it.cleared } ?: return@withLock
        val next = s.copy(sent = true, acks = s.acks + node)
        if (next == s || save(next)) clearIfDone(next, watches)
    }

    /** Diese Uhren haben unsere Uhr-App. Holt ein Löschen nach, das noch ausstand oder nur an einer entfernten Uhr hing. */
    suspend fun known(watches: Set<String>) = mutex.withLock { load()?.let { clearIfDone(it, watches) } ?: Unit }

    /** Eine Uhr hat nichts (neu installiert, neue Uhr): Das nächste [update] geht auf jeden Fall hinaus, auch unverändert. */
    suspend fun requested() = mutex.withLock {
        requestPending = true
    }

    /**
     * Keine Uhr-App (mehr): Namen, Fehlertexte und Leseschlüssel nicht aufheben; `epoch` und `seq` bleiben. Gelingt es gerade
     * nicht, holt es der nächste Anlass nach, immer vor einem neuen Paket.
     */
    suspend fun forget() = mutex.withLock {
        forgetPending = true
        finishForget()
        Unit
    }

    /** Liegt in der Übertragung noch ein Paket, das nicht alle Uhren bestätigt haben? */
    suspend fun awaitsAck(): Boolean = mutex.withLock { load()?.let { it.hasContent && !it.cleared } ?: false }

    /** Letzte bekannte Ablesung eines eigenen Clusters. */
    suspend fun reading(id: UUID): WidgetReading? = mutex.withLock { load()?.real?.firstOrNull { it.id == id }?.reading }

    /** `false`: Das Vergessen steht weiter aus, bis dahin geht nichts Neues hinaus. */
    private suspend fun finishForget(): Boolean {
        if (!forgetPending) return true
        var s = load() ?: return false
        if (s.hasContent) {
            s = s.copy(sent = false, acks = emptySet(), real = null, demo = null)
            if (!save(s)) return false
        }
        forgetPending = false
        // Scheitert das, versucht es der nächste Anlass ohne Uhr-App noch einmal; ein neues Paket ersetzt es ohnehin.
        clear(s)
        return true
    }

    /** Die Übertragung erreicht jede Uhr einzeln: erst löschen, wenn alle das Paket haben. */
    private suspend fun clearIfDone(s: Link, watches: Set<String>) {
        if (s.hasContent && watches.isNotEmpty() && s.acks.containsAll(watches)) clear(s)
    }

    private suspend fun clear(s: Link) {
        if (!s.cleared && attempt { channel.clear() }) save(s.copy(cleared = true))
    }

    /**
     * Erst speichern, dann senden: Eine `seq` darf nach einem Neustart nie zweimal vorkommen. `sent` erst danach: Endet die
     * App dazwischen, geht das Paket beim nächsten Anlass noch einmal hinaus.
     */
    private suspend fun send(stored: Link) {
        val s = stored.copy(seq = stored.seq + 1, sent = false, acks = emptySet(), cleared = false)
        if (!save(s) || !attempt { channel.push(encode(s.payload)) }) return
        requestPending = false
        save(s.copy(sent = true))
    }

    /** Gilt die bekannte Ablesung weiter? Eine aus der Zukunft (Uhr zurückgestellt) verdeckt nie eine echte. */
    private fun newer(known: WidgetReading?, next: WidgetReading?): Boolean =
        next == null || (known != null && known.at > next.at && known.at <= now())

    private suspend fun attempt(call: suspend () -> Unit): Boolean = try {
        call()
        true
    } catch (e: CancellationException) {
        throw e
    } catch (_: Exception) {
        false
    }

    // Ablage

    /** `null`: gerade nicht lesbar. Dann nichts senden und nichts schreiben, sonst entstünde eine zweite `epoch`. */
    private fun load(): Link? {
        link?.let { return it }
        val read = when (file.presence()) {
            Presence.ABSENT -> Link()
            Presence.UNKNOWN -> null
            Presence.PRESENT -> try {
                decode(String(file.read(), Charsets.UTF_8)) ?: Link()
            } catch (e: IOException) {
                // Dauerhaft unlesbar (Schlüssel weg): von vorn anfangen.
                if (EventLogFile.isPermanent(e.cause)) Link() else null
            } catch (_: RuntimeException) {
                null // Keystore-Fehler wie `ProviderException`
            }
        }
        link = read
        return read
    }

    private fun save(s: Link): Boolean = try {
        file.write(encode(s).toByteArray(Charsets.UTF_8))
        link = s
        true
    } catch (_: IOException) {
        false
    } catch (_: RuntimeException) {
        false
    }

    private fun encode(s: Link): String = buildJsonObject {
        put("v", VERSION)
        put("epoch", s.epoch.toString())
        put("seq", s.seq)
        put("sent", s.sent)
        put("cleared", s.cleared)
        put("acks", JsonArray(s.acks.map(::JsonPrimitive)))
        s.real?.let { put("real", s.copy(demo = null).payload.toJson()) }
        s.demo?.let { put("demo", s.payload.toJson()) }
    }.toString()

    private fun decode(json: String): Link? = runCatching {
        val o = Json.parseToJsonElement(json).jsonObject
        require(o.getValue("v").jsonPrimitive.long == VERSION)
        fun clusters(key: String) = o[key]?.let { checkNotNull(WatchPayload.parse(it.jsonPrimitive.content)).clusters }
        Link(
            epoch = UUID.fromString(o.getValue("epoch").jsonPrimitive.content),
            seq = o.getValue("seq").jsonPrimitive.long,
            sent = o.getValue("sent").jsonPrimitive.boolean,
            acks = o.getValue("acks").jsonArray.map { it.jsonPrimitive.content }.toSet(),
            cleared = o.getValue("cleared").jsonPrimitive.boolean,
            real = clusters("real"),
            demo = clusters("demo"),
        )
    }.getOrNull()

    companion object {
        val REFRESH_AFTER: Duration = Duration.ofMinutes(5)

        /** Ein Data Item fasst rund 100 kB; darüber lieber alle Farben ohne Fehlertexte als gar nichts. */
        private const val MAX_BYTES = 60_000
        private const val VERSION = 1L

        private fun encode(p: WatchPayload): String {
            val json = p.toJson()
            if (json.toByteArray(Charsets.UTF_8).size <= MAX_BYTES) return json
            return p.copy(clusters = p.clusters.map { it.copy(faults = emptyList(), moreFaults = saturatedSum(it.moreFaults, it.faults.size)) }).toJson()
        }

        /** Alles außer der Zeit und der Reihenfolge der Fehler zählt sofort, die Zeit allein erst nach [REFRESH_AFTER]. */
        private fun matters(old: List<WatchCluster>, next: List<WatchCluster>): Boolean = old.size != next.size || old.zip(next).any { (a, b) ->
            val x = a.reading
            val y = b.reading
            (x != null && y != null && Duration.between(x.at, y.at).abs() >= REFRESH_AFTER) ||
                a.copy(reading = if (x != null && y != null) x.copy(at = y.at) else x, faults = b.faults, faultsAt = b.faultsAt) != b ||
                a.faults.groupingBy { it }.eachCount() != b.faults.groupingBy { it }.eachCount()
        }
    }
}
