package io.github.marcobockelbrink.kubepulse.core.watch

import io.github.marcobockelbrink.kubepulse.core.CLOCK_SKEW_TOLERANCE_SECONDS
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushException
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetCluster
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetRelayReading
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.joinAll
import kotlinx.coroutines.launch
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.put
import java.io.IOException
import java.security.MessageDigest
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.util.UUID

/**
 * Eine Datei im geschützten Speicher der Uhr. [WatchStore] ruft sie nie gleichzeitig auf, immer auf einem
 * Hintergrundthread. Was gerade nicht geht, ist eine [IOException]; wirft der Keystore stattdessen eine
 * [RuntimeException] (etwa `ProviderException`), behandelt [WatchStore] sie genauso.
 */
interface WatchStorage {
    /**
     * `null`: nichts da oder dauerhaft unlesbar.
     * @throws IOException gerade nicht lesbar (Uhr seit dem Neustart noch nicht entsperrt).
     */
    fun read(): ByteArray?

    /**
     * Ersetzt alles in einem Schritt: Danach steht der alte oder der neue Inhalt da, nie ein halber.
     * @throws IOException nicht geschrieben.
     */
    fun write(data: ByteArray)
}

/** Das jetzt gespeicherte Paket, für die Bestätigung ans Handy. [isNew]: Es wurde gerade übernommen. */
data class Accepted(val epoch: UUID, val seq: Long, val isNew: Boolean)

/** Was die Uhr zeigt, samt Herkunft. */
data class WatchContent(val source: Source, val clusters: List<Pair<WatchCluster, WidgetCluster>>) {
    enum class Source {
        /** Ablage gerade nicht lesbar. */
        UNREADABLE,

        /** Noch nie ein Paket bekommen. */
        NOTHING,
        PHONE,

        /** Beispiele vom Handy; nie auf dem Zifferblatt zeigen. */
        DEMO,
    }
}

/**
 * Ablage der Uhr: letztes Paket vom Handy und die Antworten des Relays in einer Datei. App und Zifferblatt laufen im
 * selben Prozess und müssen sich eine Instanz teilen. Jeder Schritt liest, rechnet und schreibt unter [mutex]; das Netz
 * wird nie darunter gefragt.
 *
 * Eine Abfrage läuft zu Ende, auch wenn der Aufrufer abbricht (das Zifferblatt wartet nur kurz): Die Antwort steht dann
 * beim nächsten Laden bereit.
 */
class WatchStore(
    private val storage: WatchStorage,
    private val fetch: suspend (WatchRelayAccess) -> Result<ClusterRelayState>,
    private val clock: Clock,
) {
    /**
     * Letzte Abfrage eines Clusters. Ohne Namen, Texte und Schlüssel.
     *
     * @property tag Zugang, zu dem sie gehört (Hash): Mit neuem Schlüssel oder neuem Relay zählt nur noch [healthyAt].
     * @property healthyAt Jüngste Meldung mit Grün oder Blau: Fehlertexte von davor sind erledigt, auch wenn es danach
     *   wieder gelb wird.
     */
    private data class Note(
        val tag: String,
        val asked: Instant? = null,
        val reading: WidgetRelayReading? = null,
        val healthyAt: Instant? = null,
        val deniedAt: Instant? = null,
        val limitedAt: Instant? = null,
    )

    private data class State(val payload: WatchPayload, val notes: Map<UUID, Note>)

    private val mutex = Mutex()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.IO)

    /** Letzter Versuch und laufende Abfrage je Zugang, nur unter [mutex]: Gleichzeitiges Laden fragt nur einmal. */
    private val attempts = mutableMapOf<String, Instant>()
    private val running = mutableMapOf<String, Job>()

    /**
     * Übernimmt ein Paket des Handys, wenn es neuer ist, und nennt das jetzt gespeicherte. `null` bei Unlesbarem und
     * unbekannter Version; dann bleibt alles, wie es war.
     *
     * Ein abgebrochener Aufruf kann schon geschrieben haben. Kommt das Paket dann noch einmal, ist [Accepted.isNew]
     * `false`: Ob das Zifferblatt neu lädt, darf deshalb nicht allein daran hängen, sondern am Vergleich mit dem zuletzt
     * Gezeigten ([faceReloadNeeded]).
     * @throws IOException wenn die Ablage gerade nicht geht: nichts übernommen, also auch nichts bestätigen.
     */
    suspend fun accept(json: String): Accepted? {
        val next = WatchPayload.parse(json) ?: return null
        return locked {
            val old = read()
            if (old != null && old.payload.epoch == next.epoch && old.payload.seq >= next.seq) {
                return@locked Accepted(next.epoch, old.payload.seq, isNew = false)
            }
            // Eine neue Installation fängt von vorn an.
            write(settled(State(next, if (old?.payload?.epoch == next.epoch) old.notes else emptyMap())))
            Accepted(next.epoch, next.seq, isNew = true)
        }
    }

    /**
     * Was jetzt zu zeigen ist; mit [fetching] wird vorher der Relay gefragt, wo es nötig ist. Fehler einzelner Cluster
     * bleiben still: Dann gilt der letzte bekannte Stand, der von selbst veraltet.
     */
    suspend fun content(fetching: Boolean): WatchContent = try {
        if (fetching) locked(::startFetches).joinAll()
        // Immer frisch aus der Ablage: Inzwischen kann ein neues Paket gekommen sein.
        locked(::current)
    } catch (_: IOException) {
        WatchContent(WatchContent.Source.UNREADABLE, emptyList())
    }

    // Relay

    /** Startet die fälligen Abfragen und nennt sie samt den schon laufenden. */
    private fun startFetches(): List<Job> {
        val state = read()?.takeIf { !it.payload.demo } ?: return emptyList()
        val now = clock.instant()
        attempts.values.removeAll { !within(it, REUSE, now) }
        return state.payload.clusters.mapNotNull { c ->
            val access = c.relay ?: return@mapNotNull null
            val tag = tag(access)
            running[tag]?.let { return@mapNotNull it }
            val note = state.notes[c.id]
            val rests = tag in attempts || within(note?.asked, REUSE, now) || within(note?.deniedAt, DENIED_FOR, now) ||
                within(note?.limitedAt, LIMITED_FOR, now)
            if (rests) return@mapNotNull null
            attempts[tag] = now
            scope.launch { ask(state.payload.epoch, access, tag, now) }.also { running[tag] = it }
        }
    }

    private suspend fun ask(epoch: UUID, access: WatchRelayAccess, tag: String, asked: Instant) {
        // Auch ein Abbruch innerhalb von `fetch` (Zeitgrenze) ist nur eine gescheiterte Abfrage; `scope` selbst endet nie.
        val answer = try {
            fetch(access)
        } catch (e: Exception) {
            Result.failure(e)
        }
        try {
            locked {
                running.remove(tag)
                note(answer, epoch, tag, asked)
            }
        } catch (_: IOException) {
            // Nicht abgelegt: Es gilt weiter das Bekannte, `attempts` hält die Pause ein.
        }
    }

    /** Legt das Ergebnis ab, aber nur bei Clustern, die noch mit demselben Zugang im aktuellen Paket stehen. */
    private fun note(answer: Result<ClusterRelayState>, epoch: UUID, tag: String, asked: Instant) {
        val state = read()?.takeIf { it.payload.epoch == epoch && !it.payload.demo } ?: return
        val ids = state.payload.clusters.filter { c -> c.relay?.let(::tag) == tag }.map { it.id }
        if (ids.isEmpty()) return
        write(settled(state.copy(notes = state.notes + ids.associateWith { noted(state.notes[it] ?: Note(tag), answer, asked) })))
    }

    private fun noted(old: Note, answer: Result<ClusterRelayState>, asked: Instant): Note {
        val n = old.copy(asked = asked, limitedAt = null)
        val state = answer.getOrNull() ?: return when ((answer.exceptionOrNull() as? PushException)?.error) {
            // Älterer Relay oder neuer Schlüssel des Agenten: Es zählt der Stand vom Handy.
            PushError.UNAUTHORIZED -> n.copy(reading = null, deniedAt = asked)
            PushError.RATE_LIMITED -> n.copy(limitedAt = asked)
            else -> n
        }
        val r = WidgetRelayReading(state, asked).keepingColor(old.reading)
        val healthy = r.state.lastReport.takeIf { r.light == WidgetLight.GREEN || r.light == WidgetLight.UPDATING }
        return n.copy(reading = r, deniedAt = null, healthyAt = listOfNotNull(old.healthyAt, healthy).maxOrNull())
    }

    // Ablage

    private suspend fun <T> locked(step: () -> T): T = withContext(Dispatchers.IO) { mutex.withLock { step() } }

    private fun current(): WatchContent {
        val stored = read() ?: return WatchContent(WatchContent.Source.NOTHING, emptyList())
        val state = settled(stored)
        if (state != stored) {
            try {
                write(state)
            } catch (_: IOException) {
                // Gezeigt werden die Texte trotzdem nicht; gelöscht werden sie beim nächsten Laden.
            }
        }
        val demo = state.payload.demo
        return WatchContent(
            if (demo) WatchContent.Source.DEMO else WatchContent.Source.PHONE,
            state.payload.clusters.map { c ->
                c to WidgetCluster(c.id, c.name, c.reading, if (demo) null else state.notes[c.id]?.reading)
            },
        )
    }

    /** Unlesbar Gewordenes zählt wie nichts: Dann schickt das Handy es neu. */
    private fun read(): State? {
        val data = io { storage.read() } ?: return null
        val (o, payload) = runCatching {
            val o = Json.parseToJsonElement(data.decodeToString()).jsonObject
            o to WatchPayload.from(o.getValue("payload").jsonObject)
        }.getOrNull() ?: return null
        // Beschädigte Antworten des Relays kosten nur eine neue Abfrage, nicht das Paket.
        val notes = runCatching {
            o.getValue("notes").jsonObject.entries.associate { (id, n) -> UUID.fromString(id) to noteFrom(n.jsonObject) }
        }.getOrDefault(emptyMap())
        val state = State(payload, notes)
        return state.copy(notes = fitting(state))
    }

    private fun write(state: State) {
        val json = buildJsonObject {
            put("payload", state.payload.json())
            put("notes", JsonObject(state.notes.entries.associate { (id, n) -> id.toString() to json(n) }))
        }
        val data = json.toString().encodeToByteArray()
        io { storage.write(data) }
    }

    /** Nur um Aufrufe von [storage]: Fehler im eigenen Code sollen weiter auffallen. */
    private inline fun <T> io(call: () -> T): T = try {
        call()
    } catch (e: CancellationException) {
        throw e
    } catch (e: RuntimeException) {
        throw IOException("storage failed", e)
    }

    /**
     * Nur, was zu den Clustern des Pakets gehört, und nie Zeiten aus der Zukunft (Uhr zurückgestellt): Sie würden jüngere
     * verdrängen. Passt der Zugang nicht mehr, bleibt allein das letzte Grün. Die Demo ist nur dazwischen: Letztes Grün
     * und Pausen gelten danach weiter.
     */
    private fun fitting(state: State): Map<UUID, Note> {
        if (state.payload.demo) return state.notes
        val limit = clock.instant().plusSeconds(CLOCK_SKEW_TOLERANCE_SECONDS.toLong())
        return state.payload.clusters.mapNotNull { c ->
            val n = state.notes[c.id] ?: return@mapNotNull null
            val tag = c.relay?.let(::tag).orEmpty()
            val same = if (n.tag == tag) n else Note(tag, healthyAt = n.healthyAt)
            c.id to same.copy(reading = same.reading?.takeIf { it.at <= limit }, healthyAt = same.healthyAt?.takeIf { it <= limit })
        }.toMap()
    }

    /** Passende Antworten, und Texte weg, sobald der Cluster nach ihnen Grün oder Blau meldete. */
    private fun settled(state: State): State {
        val notes = fitting(state)
        if (state.payload.demo) return state.copy(notes = notes)
        val clusters = state.payload.clusters.map { c ->
            val ok = notes[c.id]?.healthyAt
            if (ok != null && ok > (c.faultsAt ?: Instant.MIN)) c.copy(faults = emptyList(), moreFaults = 0) else c
        }
        return State(state.payload.copy(clusters = clusters), notes)
    }

    private fun json(n: Note) = buildJsonObject {
        put("tag", n.tag)
        putInstant("asked", n.asked)
        n.reading?.let {
            put("state", it.state.toJson())
            putInstant("at", it.at)
        }
        putInstant("healthyAt", n.healthyAt)
        putInstant("deniedAt", n.deniedAt)
        putInstant("limitedAt", n.limitedAt)
    }

    private fun noteFrom(o: JsonObject) = Note(
        tag = o.text("tag"),
        asked = o.instant("asked"),
        reading = o.textOrNull("state")?.let(ClusterRelayState::parse)?.let { s -> o.instant("at")?.let { WidgetRelayReading(s, it) } },
        healthyAt = o.instant("healthyAt"),
        deniedAt = o.instant("deniedAt"),
        limitedAt = o.instant("limitedAt"),
    )

    private companion object {
        /** So lange reicht eine Abfrage, auch eine gescheiterte. */
        val REUSE: Duration = Duration.ofSeconds(60)

        /** So lange fragt die Uhr nach einem 401 nicht mehr. */
        val DENIED_FOR: Duration = Duration.ofHours(1)

        /** Pause nach einem 429; wie lange der Relay warten lassen will, meldet `RelayClient` nicht. */
        val LIMITED_FOR: Duration = Duration.ofMinutes(10)

        /** Ein Zeitpunkt in der Zukunft (Uhr zurückgestellt) zählt nicht. */
        fun within(t: Instant?, span: Duration, now: Instant): Boolean =
            t != null && Duration.between(t, now).let { !it.isNegative && it < span }

        fun tag(a: WatchRelayAccess): String {
            fun sha(b: ByteArray) = MessageDigest.getInstance("SHA-256").digest(b)
            // Jeden Teil für sich, damit die Grenzen zwischen ihnen eindeutig sind.
            val parts = listOf(a.url.encodeToByteArray(), a.clusterId.encodeToByteArray(), a.deviceId.encodeToByteArray(), a.readKey)
            return sha(parts.map(::sha).reduce(ByteArray::plus)).joinToString("") { "%02x".format(java.util.Locale.ROOT, it) }
        }
    }
}
