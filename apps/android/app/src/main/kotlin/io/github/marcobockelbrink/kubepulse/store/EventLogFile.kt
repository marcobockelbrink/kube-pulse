package io.github.marcobockelbrink.kubepulse.store

import android.content.Context
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.eventlog.CorruptEventLogException
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLog
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLogStore
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind
import kotlinx.serialization.SerializationException
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.put
import java.io.File
import java.io.IOException
import android.security.keystore.KeyPermanentlyInvalidatedException
import javax.crypto.AEADBadTagException
import java.time.Instant
import java.time.format.DateTimeParseException
import java.util.UUID

/**
 * Der Verlauf als verschlüsselte Datei ([SecureFile]). Format: `{"v":1,"entries":[{id, cluster, time,
 * kind, from?, to?, reasons?, merged_at?}]}`, Zeiten ISO-8601, `kind` ist [LogKind.wireName], Farben
 * kleingeschrieben. Enthält nie Tokens, Zertifikate oder Gerätedaten; nichts wird protokolliert.
 *
 * Lesen ([load]):
 * - Datei fehlt nachweislich: leerer Verlauf.
 * - Inhalt nicht entschlüsselbar (falscher Tag, anderer oder dauerhaft ungültiger Schlüssel, z. B. nach Neuinstallation) oder keine Form, die diese
 *   Version kennt: [CorruptEventLogException]. [EventLog] startet dann leer und überschreibt die Datei erst
 *   bei der ersten echten Änderung; der Verlauf baut sich aus dem Agent-Verlauf wieder auf.
 * - Datei oder Schlüssel vorübergehend nicht lesbar (EACCES, EIO, Gerät gesperrt, Keystore nicht bereit, Fehlen nicht
 *   prüfbar): [IOException] als Lesefehler; [EventLog] speichert
 *   dann nichts.
 * - Ein einzelner Eintrag mit unbekannter Art (neuere App-Version) wird übersprungen.
 *
 * Schreiben ([save]): atomar über [SecureFile.write]; Fehler gehen als [IOException] an [EventLog].
 * Blockierend (Datei-E/A, Keystore).
 */
class EventLogFile(private val file: SecureFile) : EventLogStore {
    override fun load(): List<LogEntry> {
        when (file.presence()) {
            Presence.ABSENT -> return emptyList()
            Presence.UNKNOWN -> throw IOException("event log not checkable")
            Presence.PRESENT -> Unit
        }
        val plain = try {
            file.read()
        } catch (e: IOException) {
            if (isPermanent(e.cause)) throw CorruptEventLogException("event log undecryptable")
            throw e // vorübergehend (gesperrt, Keystore nicht bereit, E/A): Lesefehler, nie überschreiben
        } catch (e: RuntimeException) {
            // Keystore-Fehler wie `ProviderException` kommen ungeprüft; für den Verlauf sind sie Lesefehler.
            throw IOException("event log not readable", e)
        }
        return decode(plain)
    }

    override fun save(entries: List<LogEntry>) {
        try {
            file.write(encode(entries).toByteArray(Charsets.UTF_8))
        } catch (e: IOException) {
            throw e
        } catch (e: RuntimeException) {
            throw IOException("event log not writable", e)
        }
    }

    internal companion object {
        private const val VERSION = 1

        /**
         * Nur diese Ursachen gelten als dauerhaft: falscher Tag (andere Daten oder anderer Schlüssel), ein dauerhaft
         * ungültig gewordener Schlüssel, unbekanntes Format oder fehlender Schlüssel. Alles andere (Gerät gesperrt,
         * `UserNotAuthenticatedException`, `ProviderException`, `KeyStoreException` …) kann beim nächsten Mal gehen.
         */
        internal fun isPermanent(cause: Throwable?): Boolean =
            cause is AEADBadTagException || cause is KeyPermanentlyInvalidatedException || cause is UnreadableStoreException

        fun encode(entries: List<LogEntry>): String = buildJsonObject {
            put("v", VERSION)
            put(
                "entries",
                buildJsonArray {
                    for (e in entries) {
                        add(
                            buildJsonObject {
                                put("id", e.id)
                                put("cluster", e.clusterId.toString())
                                put("time", e.time.toString())
                                put("kind", e.kind.wireName)
                                e.from?.let { put("from", it.wire()) }
                                e.to?.let { put("to", it.wire()) }
                                if (e.reasons.isNotEmpty()) put("reasons", JsonArray(e.reasons.map(::JsonPrimitive)))
                                e.mergedAt?.let { put("merged_at", it.toString()) }
                            },
                        )
                    }
                },
            )
        }.toString()

        fun decode(plain: ByteArray): List<LogEntry> = try {
            val root = Json.parseToJsonElement(String(plain, Charsets.UTF_8)).jsonObject
            if (root["v"]?.jsonPrimitive?.contentOrNull != VERSION.toString()) throw CorruptEventLogException("unknown version")
            root.getValue("entries").jsonArray.mapNotNull { entry(it.jsonObject) }
        } catch (e: CorruptEventLogException) {
            throw e
        } catch (e: SerializationException) {
            throw CorruptEventLogException("event log malformed", e)
        } catch (e: IllegalArgumentException) { // JsonObject/-Array erwartet, UUID oder Zeit ungültig
            throw CorruptEventLogException("event log malformed", e)
        } catch (e: NoSuchElementException) { // Pflichtfeld fehlt
            throw CorruptEventLogException("event log malformed", e)
        } catch (e: IllegalStateException) { // Typ stimmt nicht (jsonPrimitive auf Objekt usw.)
            throw CorruptEventLogException("event log malformed", e)
        } catch (e: DateTimeParseException) {
            throw CorruptEventLogException("event log malformed", e)
        }

        private fun entry(o: JsonObject): LogEntry? {
            val kind = LogKind.fromWire(o.getValue("kind").jsonPrimitive.content) ?: return null
            return LogEntry(
                id = o.getValue("id").jsonPrimitive.content,
                clusterId = UUID.fromString(o.getValue("cluster").jsonPrimitive.content),
                time = Instant.parse(o.getValue("time").jsonPrimitive.content),
                kind = kind,
                from = o["from"]?.let { light(it.jsonPrimitive.content) },
                to = o["to"]?.let { light(it.jsonPrimitive.content) },
                reasons = o["reasons"]?.jsonArray?.map { it.jsonPrimitive.content } ?: emptyList(),
                mergedAt = o["merged_at"]?.let { Instant.parse(it.jsonPrimitive.content) },
            )
        }

        private fun Light.wire(): String = name.lowercase()

        private fun light(s: String): Light = Light.entries.firstOrNull { it.wire() == s }
            ?: throw CorruptEventLogException("unknown color")
    }
}

/** Ort des Verlaufs: `filesDir` (Domain `file`, aus Cloud-Backup und Gerätewechsel ausgenommen). */
fun eventLogPath(context: Context): File = File(context.filesDir, "event_log.bin")

/** Der eine [EventLog] je Prozess und Datei (Keystore-Hülle über [KeystoreSealer]). */
object EventLogs {
    private val instances = HashMap<String, EventLog>()

    @Synchronized
    fun of(context: Context): EventLog {
        val file = eventLogPath(context)
        return instances.getOrPut(file.absolutePath) { EventLog(EventLogFile(SecureFile(file, KeystoreSealer()))) }
    }
}
