package io.github.marcobockelbrink.kubepulse.core.eventlog

import io.github.marcobockelbrink.kubepulse.core.Light
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.time.Duration
import java.time.Instant
import java.util.UUID

/** Ablage des Verlaufs (in der App eine verschlüsselte Datei, in Tests im Speicher). */
interface EventLogStore {
    /** Wirft [CorruptEventLogException], wenn der Inhalt nicht lesbar ist (andere Version); jeder andere Fehler gilt als Lesefehler. */
    fun load(): List<LogEntry>

    fun save(entries: List<LogEntry>)
}

/** Beschädigter Inhalt der Ablage: der Verlauf beginnt leer und der nächste Schreibvorgang ersetzt ihn. */
class CorruptEventLogException(message: String, cause: Throwable? = null) : Exception(message, cause)

/**
 * Lokaler Verlauf aller Cluster, 1:1 wie `actor EventLog` auf iOS (`EventLog.swift`): App-Ereignisse
 * und zusammengeführte Farbwechsel und Knoten-Ereignisse der Agent-Replikas. Je Cluster höchstens
 * [maxAgentEntries] Farbwechsel, [maxAppEntries] App-Ereignisse und [MAX_NODE_ENTRIES] Knoten-Einträge
 * (plus die Marke), höchstens [maxAge] alt, neueste zuerst. Schreibt nach jeder Änderung in die Ablage,
 * nie bevor der gespeicherte Verlauf gelesen wurde. Thread-sicher per [Mutex]. Kein Logging. Lesen und Schreiben der Ablage laufen auf [ioDispatcher]
 * (Standard `Dispatchers.IO`), nie auf dem aufrufenden Thread.
 *
 * Fehler: Lesefehler der Ablage gehen an den Aufrufer (außer bei [entries], das dann leer bleibt),
 * nichts wird gemerkt, ungelesene Daten werden nie überschrieben. Ein Speicherfehler geht an den Aufrufer;
 * der Stand im Speicher gilt trotzdem und wird beim nächsten Aufruf erneut gespeichert.
 */
class EventLog(
    private val store: EventLogStore,
    private val now: () -> Instant = Instant::now,
    private val maxAgentEntries: Int = DEFAULT_MAX_AGENT_ENTRIES,
    private val maxAppEntries: Int = DEFAULT_MAX_APP_ENTRIES,
    private val maxAge: Duration = DEFAULT_MAX_AGE,
    private val ioDispatcher: CoroutineDispatcher = Dispatchers.IO,
) {
    private val mutex = Mutex()
    private var cache: List<LogEntry>? = null

    /** Stand im Speicher ist noch nicht gespeichert (letztes Speichern schlug fehl). */
    private var dirty = false

    /** Letztes erfolgreiches Zusammenführen je Cluster in dieser Sitzung (genauer als das gespeicherte `mergedAt`). */
    private val lastMerge = mutableMapOf<UUID, Instant>()

    /** Einträge, neueste zuerst; `cluster == null` = alle Cluster. Leer, solange die Ablage nicht lesbar ist. */
    suspend fun entries(cluster: UUID?): List<LogEntry> = mutex.withLock {
        val cutoff = now().minus(maxAge)
        val all = try {
            loaded()
        } catch (_: Exception) {
            emptyList()
        }
        all.filter { it.time >= cutoff && (cluster == null || it.clusterId == cluster) }
    }

    /**
     * Zeichnet ein App-Ereignis auf (lokale Zeit). Nur Zustandswechsel: Ist das letzte App-Ereignis dieses
     * Clusters von derselben Art, passiert nichts. Agent-Arten, Lücke und Abschneiden werden ignoriert.
     */
    suspend fun record(kind: LogKind, cluster: UUID) = mutex.withLock {
        if (kind.isAgent || kind == LogKind.HISTORY_GAP || kind == LogKind.HISTORY_TRUNCATED) return@withLock
        val all = loaded().toMutableList()
        val lastApp = all.firstOrNull { it.clusterId == cluster && isAppKind(it.kind) }
        if (lastApp?.kind == kind) return@withLock
        // Großbuchstaben wie `UUID().uuidString` auf iOS (gleiche Reihenfolge bei gleicher Zeit)
        all.add(LogEntry(UUID.randomUUID().toString().uppercase(), cluster, now(), kind))
        commit(all)
    }

    /**
     * Führt die Antwort einer Agent-Replika ein (höchstens 200 Ereignisse). Regeln wie `merge(agent:…)`
     * auf iOS: Doppelte (gleiche ID oder dieselbe Änderung von zwei Replikas innerhalb von 120 s ohne
     * Wechsel dazwischen) werden zusammengeführt, ungültige IDs und Zeiten über 300 s in der Zukunft
     * verworfen, die Marke „Verlauf vollständig ab“ samt Lücke ([LogKind.HISTORY_GAP]) und Abschneiden
     * ([LogKind.HISTORY_TRUNCATED]) aus `recordingSince`, `coveredSince` und `truncatedBefore` gepflegt.
     * Ändert sich nichts, wird nicht geschrieben.
     */
    suspend fun merge(cluster: UUID, history: AgentHistory) = mutex.withLock {
        val all = loaded().toMutableList()
        val latest = now().plus(MAX_FUTURE_SKEW)
        // Älteste zuerst, damit Wechsel einer Antwort schon da sind, bevor ein späterer gleicher Wechsel geprüft wird.
        val incoming = history.events.take(MAX_EVENTS)
            .mapNotNull { entry(it, cluster) }
            .filter { it.time <= latest }
            .sortedBy { it.time }
        for (entry in incoming) {
            if (all.any { it.clusterId == cluster && it.id == entry.id }) continue
            if (entry.kind.isNode) {
                val i = all.indexOfFirst { sameNodeChange(it, entry, all) }
                if (i >= 0) {
                    if (entry.time < all[i].time) all[i] = entry
                } else {
                    all.add(entry)
                }
                continue
            }
            val i = all.indexOfFirst { sameChange(it, entry, all) }
            if (i >= 0) {
                // Die frühere Meldung bleibt; Gründe, die nur die andere Replika sah, kommen dazu.
                val entryIsEarlier = entry.time < all[i].time
                val kept = if (entryIsEarlier) entry else all[i]
                val other = if (entryIsEarlier) all[i] else entry
                all[i] = kept.copy(reasons = mergedReasons(kept.reasons, other.reasons))
                continue
            }
            all.add(entry)
        }
        val mergedAt = now()
        val oldest = mergedAt.minus(maxAge)
        val marker = all.indexOfFirst { it.clusterId == cluster && it.kind == LogKind.AGENT_HISTORY_START }
        val base = (history.coveredSince ?: history.recordingSince)?.takeIf { it <= latest && it >= oldest }
        val cut = history.truncatedBefore?.takeIf { it <= latest }
        // Beginn der Abdeckung: nie vor `truncatedBefore`, das der Agent verworfen hat.
        val start = base?.let { b -> cut?.let { maxOf(b, it) } ?: b }
        if (marker >= 0) {
            val last = listOfNotNull(all[marker].mergedAt, lastMerge[cluster]).maxOrNull()
            if (last != null && base != null && base > last.plus(REPLICA_WINDOW)) {
                all.add(LogEntry(UUID.randomUUID().toString().uppercase(), cluster, base, LogKind.HISTORY_GAP))
                all[marker] = all[marker].copy(time = base)
            } else if (last != null && cut != null && cut > last.plus(REPLICA_WINDOW)) {
                all.add(LogEntry(UUID.randomUUID().toString().uppercase(), cluster, cut, LogKind.HISTORY_TRUNCATED))
                all[marker] = all[marker].copy(time = cut)
            } else if (start != null && start < all[marker].time) {
                all[marker] = all[marker].copy(time = start)
            }
        } else if (start != null) {
            all.add(LogEntry(HISTORY_START_ID, cluster, start, LogKind.AGENT_HISTORY_START, mergedAt = mergedAt))
        }
        lastMerge[cluster] = mergedAt
        // Gespeichertes `mergedAt` nachziehen, wenn ohnehin geschrieben wird oder es veraltet ist.
        val i = all.indexOfFirst { it.clusterId == cluster && it.kind == LogKind.AGENT_HISTORY_START }
        if (i >= 0) {
            val stale = all[i].mergedAt?.let { Duration.between(it, mergedAt) >= MERGED_AT_SAVE_INTERVAL } ?: true
            if (stale || bounded(all) != cache) all[i] = all[i].copy(mergedAt = mergedAt)
        }
        commit(all)
    }

    /** Zeit des jüngsten gespeicherten Agent-Farbwechsels des Clusters (für den Abruf ab); `null`, wenn keiner da oder die Ablage nicht lesbar ist. */
    suspend fun newestAgentChange(cluster: UUID): Instant? = mutex.withLock {
        val all = try {
            loaded()
        } catch (_: Exception) {
            emptyList()
        }
        all.firstOrNull { it.clusterId == cluster && it.kind == LogKind.COLOR_CHANGE }?.time
    }

    /** Löscht alle Einträge des Clusters (beim Entfernen des Clusters). */
    suspend fun removeCluster(cluster: UUID) = mutex.withLock {
        val all = loaded().filter { it.clusterId != cluster }
        lastMerge.remove(cluster)
        commit(all)
    }

    /** Löscht den ganzen Verlauf. Schreibt immer, auch wenn die Ablage nicht lesbar war. */
    suspend fun wipe() = mutex.withLock {
        cache = emptyList()
        lastMerge.clear()
        dirty = true
        withContext(ioDispatcher) { store.save(emptyList()) }
        dirty = false
    }

    // region intern

    private fun isAppKind(k: LogKind) = !k.isAgent && k != LogKind.HISTORY_GAP && k != LogKind.HISTORY_TRUNCATED

    /** Lädt beim ersten Zugriff. Beschädigter Inhalt ergibt einen leeren Verlauf, Lesefehler gehen an den Aufrufer. */
    private suspend fun loaded(): List<LogEntry> {
        cache?.let { return it }
        val entries = try {
            bounded(withContext(ioDispatcher) { store.load() })
        } catch (_: CorruptEventLogException) {
            emptyList()
        }
        cache = entries
        return entries
    }

    /** Sortiert, kappt, merkt und speichert, aber nur bei Änderung oder wenn das letzte Speichern fehlschlug. */
    private suspend fun commit(entries: List<LogEntry>) {
        val result = bounded(entries)
        if (!dirty && result == cache) return
        cache = result
        dirty = true
        withContext(ioDispatcher) { store.save(result) }
        dirty = false
    }

    private fun bounded(entries: List<LogEntry>): List<LogEntry> {
        val cutoff = now().minus(maxAge)
        val sorted = entries
            .filter { it.time >= cutoff || (it.kind == LogKind.AGENT_HISTORY_START && (it.mergedAt ?: it.time) >= cutoff) }
            .sortedWith { x, y -> if (x.time != y.time) y.time.compareTo(x.time) else y.id.compareTo(x.id) }
        // Neueste zuerst: je Cluster und Gruppe die ersten behalten.
        val agent = mutableMapOf<UUID, Int>()
        val app = mutableMapOf<UUID, Int>()
        val nodes = mutableMapOf<UUID, Int>()
        return sorted.filter { e ->
            when {
                // Höchstens eine je Cluster; bleibt, solange zuletzt innerhalb von `maxAge` zusammengeführt.
                e.kind == LogKind.AGENT_HISTORY_START -> (e.mergedAt ?: e.time) >= cutoff
                e.kind == LogKind.COLOR_CHANGE -> agent.merge(e.clusterId, 1, Int::plus)!! <= maxAgentEntries
                e.kind.isNode -> nodes.merge(e.clusterId, 1, Int::plus)!! <= MAX_NODE_ENTRIES
                else -> app.merge(e.clusterId, 1, Int::plus)!! <= maxAppEntries
            }
        }
    }

    // endregion

    companion object {
        /** Farbwechsel je Cluster (wie der Ringpuffer des Agenten). */
        const val DEFAULT_MAX_AGENT_ENTRIES = 200

        /** App-Ereignisse je Cluster. */
        const val DEFAULT_MAX_APP_ENTRIES = 100

        /** Änderungen der Node-Liste je Cluster; sie verdrängen keine Farbwechsel. */
        const val MAX_NODE_ENTRIES = 100
        val DEFAULT_MAX_AGE: Duration = Duration.ofDays(7)

        /** Feste ID der Marke „Verlauf vollständig ab“ (eine je Cluster). */
        const val HISTORY_START_ID = "agent-history-start"
        const val MAX_AGENT_ID_LENGTH = 64
        const val MAX_REASON_ITEMS = 20

        /** Eine Antwort wird nach so vielen Ereignissen abgeschnitten (`AgentConnection.maxEvents` auf iOS). */
        const val MAX_EVENTS = 200

        /** Obergrenze für Namen in einem zusammengeführten Eintrag (20 Nodes, 20 crashende, 20 hängende Pods). */
        const val MAX_MERGED_REASONS = 3 * MAX_REASON_ITEMS
        const val MAX_REMAINDER = 999_999_999
        const val MAX_FIELD_LENGTH = 253

        /** Obergrenze für Gründe (`OOMKilled`, `ImagePullBackOff` …). */
        const val MAX_REASON_LENGTH = 64

        /** `clean` liest höchstens so viele Zeichen je erlaubtem Zeichen. */
        const val CLEAN_SCAN_FACTOR = 4

        /** Anzeige für einen Namen, von dem nach dem Säubern nichts übrig ist. */
        const val EMPTY_NAME = "–"

        /** Gleicher Farbwechsel innerhalb dieses Abstands, ohne Wechsel dazwischen = derselbe Wechsel zweier Replikas. */
        val REPLICA_WINDOW: Duration = Duration.ofSeconds(120)

        /** Agent-Zeiten weiter als das in der Zukunft werden verworfen (Uhrenabweichung). */
        val MAX_FUTURE_SKEW: Duration = Duration.ofSeconds(300)

        /** `mergedAt` der Marke wird ohne andere Änderung höchstens so oft gespeichert. */
        val MERGED_AT_SAVE_INTERVAL: Duration = Duration.ofSeconds(600)

        /**
         * Derselbe Farbwechsel, von verschiedenen Replikas gemeldet: gleiche Farben, höchstens 120 s Abstand und
         * kein anderer Farbwechsel des Clusters dazwischen (sonst ist es ein Flattern). Die Gründe dürfen abweichen.
         */
        internal fun sameChange(x: LogEntry, y: LogEntry, all: List<LogEntry>): Boolean {
            if (x.kind != LogKind.COLOR_CHANGE || y.kind != LogKind.COLOR_CHANGE || x.clusterId != y.clusterId ||
                x.from != y.from || x.to != y.to || Duration.between(x.time, y.time).abs() > REPLICA_WINDOW
            ) {
                return false
            }
            val lo = minOf(x.time, y.time)
            val hi = maxOf(x.time, y.time)
            return all.none { e -> e.kind == LogKind.COLOR_CHANGE && e.clusterId == x.clusterId && e.time > lo && e.time < hi }
        }

        /** Dieselbe Änderung der Node-Liste von verschiedenen Replikas: gleiche Art, gleicher Name, höchstens 120 s, keine andere Änderung dieses Nodes dazwischen. */
        internal fun sameNodeChange(x: LogEntry, y: LogEntry, all: List<LogEntry>): Boolean {
            if (!x.kind.isNode || x.kind != y.kind || x.clusterId != y.clusterId || x.reasons != y.reasons ||
                Duration.between(x.time, y.time).abs() > REPLICA_WINDOW
            ) {
                return false
            }
            val lo = minOf(x.time, y.time)
            val hi = maxOf(x.time, y.time)
            return all.none { e ->
                e.kind.isNode && e.clusterId == x.clusterId && e.reasons == x.reasons && e.kind != x.kind && e.time > lo && e.time < hi
            }
        }

        /**
         * Gründe zweier Meldungen desselben Wechsels: erst die behaltenen, dann die, die nur die andere Replika
         * nennt (Vergleich ohne Zähler). Höchstens [MAX_MERGED_REASONS] Namen; ungenannte Pods stehen als `+N`
         * am Ende. Fixpunkt: dieselbe andere Meldung noch einmal zusammengeführt ergibt dasselbe.
         */
        internal fun mergedReasons(kept: List<String>, other: List<String>): List<String> {
            val (aNames, aMore) = split(kept)
            val (bNames, _) = split(other)
            val names = aNames.take(MAX_MERGED_REASONS).toMutableList()
            // Es gilt die Zählung des behaltenen Eintrags (plus dessen Pods über der Obergrenze).
            var more = minOf(aMore.toLong() + aNames.drop(MAX_MERGED_REASONS).count(::isPod), MAX_REMAINDER.toLong()).toInt()
            val seen = names.map(::reasonName).toMutableSet()
            var skippedPods = 0
            for (r in bNames) {
                if (!seen.add(reasonName(r))) continue
                if (names.size < MAX_MERGED_REASONS) {
                    names.add(r)
                    // Neu genannte Pods zählen zu den bisher ungenannten ("+N" schrumpft, nie unter 0).
                    if (isPod(r) && more > 0) more -= 1
                } else if (isPod(r)) {
                    skippedPods += 1
                }
            }
            more = maxOf(more, skippedPods)
            return if (more > 0) names + "+$more" else names
        }

        private fun split(reasons: List<String>): Pair<List<String>, Int> {
            val names = mutableListOf<String>()
            var more = 0L
            for (r in reasons) {
                val n = remainder(r)
                if (n != null) more = minOf(more + n, MAX_REMAINDER.toLong()) else names.add(r)
            }
            return names to more.toInt()
        }

        /** `+N` mit höchstens neun Ziffern, sonst `null`. */
        private fun remainder(r: String): Int? {
            if (!r.startsWith("+")) return null
            val digits = r.substring(1)
            if (digits.length !in 1..9 || !digits.all { it in '0'..'9' }) return null
            return digits.toInt()
        }

        /** Name aus `ns/pod (N×)`; `null` für alles andere. Pods enthalten immer `/`, Node-Namen nie. */
        private fun crashingName(r: String): String? {
            if (!r.endsWith("×)")) return null
            val open = r.lastIndexOf(" (")
            if (open < 0) return null
            val name = r.substring(0, open)
            return if (name.contains('/')) name else null
        }

        private fun isPod(r: String) = crashingName(r) != null || stuckParts(r) != null

        /** Zerlegt `ns/pod [Grund]` (Pod startet nicht); `null` für alles andere, auch für einen Node `a [b]` ohne `/`. */
        fun stuckParts(r: String): Pair<String, String>? {
            if (!r.endsWith("]") || r.endsWith("×)")) return null
            val open = r.lastIndexOf(" [")
            if (open < 0) return null
            val name = r.substring(0, open)
            if (!name.contains('/')) return null
            return name to r.substring(open + 2, r.length - 1)
        }

        /** Grund ohne Zähler und ohne Ursache: `ns/pod (N×)` und `ns/pod [Grund]` → `ns/pod`. */
        internal fun reasonName(r: String): String = crashingName(r) ?: stuckParts(r)?.first ?: r

        /** Eintrag aus einem Agent-Ereignis; `null` bei ungültiger ID oder für den Start-Eintrag (`from` unbekannt). */
        internal fun entry(e: AgentEvent, cluster: UUID): LogEntry? {
            val id = e.id
            if (id.isEmpty() || id.toByteArray(Charsets.UTF_8).size > MAX_AGENT_ID_LENGTH ||
                !id.all { it in '0'..'9' || it in 'a'..'f' }
            ) {
                return null
            }
            e.node?.let {
                // Ereignis zur Node-Liste (die Ampel bleibt, wie sie ist): nur der Name steht in `reasons`.
                return LogEntry(id, cluster, e.time, nodeKind(it.kind, it.reason), reasons = listOf(cleanName(it.name)))
            }
            // Unbekannt (iOS: Status unspecified) und Grau: Start-Eintrag des Agenten, nicht übernommen.
            val from = e.from?.takeIf { it != Light.GREY } ?: return null
            return LogEntry(id, cluster, e.time, LogKind.COLOR_CHANGE, from, e.to ?: Light.GREY, e.reasons)
        }

        internal fun nodeKind(kind: String, reason: String): LogKind = when {
            kind == "lost" -> LogKind.NODE_LOST
            kind == "removed" && reason == "autoscaler" -> LogKind.NODE_REMOVED_AUTOSCALER
            kind == "removed" && reason == "maintenance" -> LogKind.NODE_REMOVED_MAINTENANCE
            kind == "removed" -> LogKind.NODE_REMOVED
            kind == "joined" -> LogKind.NODE_JOINED
            else -> LogKind.NODE_CHANGED
        }

        /** Gründe wie in der CLI (`kubepulse events`), aber sprachneutral; gleiche Regeln wie `reasons(of:)` auf iOS. */
        fun reasons(
            notReadyNodes: List<String>,
            crashingPods: List<CrashingPod>,
            stuckPods: List<StuckPod>,
            podsCrashing: Int,
            podsStuck: Int,
        ): List<String> {
            val out = mutableListOf<String>()
            for (node in notReadyNodes.take(MAX_REASON_ITEMS)) {
                val name = clean(node)
                // "+…" ist dem Rest-Zähler vorbehalten (und kein gültiger Node-Name).
                if (name.isNotEmpty() && !name.startsWith("+")) out.add(name)
            }
            val pods = crashingPods.take(MAX_REASON_ITEMS)
            for (pod in pods) {
                out.add("${clean(pod.namespace)}/${clean(pod.name)} (${maxOf(pod.restarts, 0)}×)")
            }
            val stuck = stuckPods.take(MAX_REASON_ITEMS)
            for (pod in stuck) {
                // Ohne eckige Klammern im Grund, damit `stuckParts` den Namen sicher abtrennt.
                // Erst kappen, dann filtern: nie den ganzen (beliebig langen) Text durchlaufen.
                val reason = clean(pod.reason, MAX_REASON_LENGTH).filter { it != '[' && it != ']' }
                out.add("${clean(pod.namespace)}/${clean(pod.name)} [$reason]")
            }
            // Ein Zähler für alle ungenannten Pods, crashend wie hängend.
            val more = maxOf(podsCrashing.toLong() - pods.size, 0L) + maxOf(podsStuck.toLong() - stuck.size, 0L)
            if (more > 0) out.add("+$more")
            return out
        }

        /**
         * Säubert, was vom Agenten kommt und angezeigt wird (wie `clean` auf iOS): Steuer-, Zeilen- und
         * Absatztrenner-, Format-, Surrogat-, privat genutzte und nicht vergebene Zeichen entfallen; übriger
         * Unicode-Leerraum wird je Folge zu einem Leerzeichen (am Anfang und Ende entfällt er); höchstens [max]
         * Unicode-Skalare (nicht UTF-16-Einheiten); gelesen werden höchstens [CLEAN_SCAN_FACTOR] × [max] Skalare.
         */
        fun clean(s: String, max: Int = MAX_FIELD_LENGTH): String = clean(s.codePoints().iterator().asSequence(), max)

        /** Wie [clean] über beliebige Skalar-Folgen (Tests zählen, wie weit gelesen wird). */
        internal fun clean(scalars: Sequence<Int>, max: Int): String {
            if (max <= 0) return ""
            val out = StringBuilder()
            var count = 0
            var scanned = 0
            var pendingSpace = false
            val scanLimit = max.toLong() * CLEAN_SCAN_FACTOR
            for (cp in scalars) {
                scanned += 1
                when (Character.getType(cp).toByte()) {
                    Character.CONTROL, Character.FORMAT, Character.LINE_SEPARATOR, Character.PARAGRAPH_SEPARATOR,
                    Character.SURROGATE, Character.PRIVATE_USE, Character.UNASSIGNED,
                    -> Unit
                    Character.SPACE_SEPARATOR -> pendingSpace = count > 0
                    else -> {
                        // Leerzeichen und Zeichen passen nur zusammen hinein (nie ein Leerzeichen am Ende).
                        if (pendingSpace) {
                            if (count + 2 > max) return out.toString()
                            out.append(' ')
                            count += 1
                            pendingSpace = false
                        }
                        out.appendCodePoint(cp)
                        count += 1
                    }
                }
                if (count >= max || scanned >= scanLimit) break
            }
            return out.toString()
        }

        /** Gesäuberter Name für die Anzeige; „–“, wenn nichts übrig bleibt. */
        fun cleanName(s: String): String = clean(s).ifEmpty { EMPTY_NAME }
    }
}
