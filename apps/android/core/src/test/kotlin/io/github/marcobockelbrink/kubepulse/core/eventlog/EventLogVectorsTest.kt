package io.github.marcobockelbrink.kubepulse.core.eventlog

import io.github.marcobockelbrink.kubepulse.core.Light
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.intOrNull
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.longOrNull
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.time.Instant
import java.util.UUID

/**
 * Gemeinsame Vektoren mit iOS (`testdata/eventlog/merge.json`, iOS: EventLogVectorTests.swift).
 * Eine erwartete ID `*` steht für eine zufällige UUID (Lücke, Abschneiden).
 */
class EventLogVectorsTest {
    private val root: JsonObject by lazy {
        val dir = System.getProperty("kp.testdata") ?: error("system property kp.testdata is not set")
        Json.parseToJsonElement(File(dir, "eventlog/merge.json").readText()).jsonObject
    }
    private val cluster: UUID get() = UUID.fromString(root.getValue("cluster").jsonPrimitive.content)

    private class MemoryStore(var stored: List<LogEntry>) : EventLogStore {
        var saves = 0
        override fun load(): List<LogEntry> = stored
        override fun save(entries: List<LogEntry>) {
            stored = entries
            saves++
        }
    }

    private fun JsonElement.str(): String? = if (this is JsonNull) null else jsonPrimitive.contentOrNull
    private fun JsonObject.opt(key: String): JsonElement? = this[key]?.takeIf { it !is JsonNull }
    private fun instant(seconds: JsonElement?): Instant? = seconds?.let { Instant.ofEpochSecond(it.jsonPrimitive.longOrNull!!) }

    private fun light(s: String?): Light? = when (s) {
        "green" -> Light.GREEN
        "grey" -> Light.GREY
        "yellow" -> Light.YELLOW
        "red" -> Light.RED
        else -> null // "unspecified"
    }

    private fun entry(o: JsonObject) = LogEntry(
        id = o.getValue("id").jsonPrimitive.content,
        clusterId = cluster,
        time = instant(o.getValue("time"))!!,
        kind = requireNotNull(LogKind.fromWire(o.getValue("kind").jsonPrimitive.content)) { "unbekannte Art in ${o}" },
        from = light(o["from"]?.str()),
        to = light(o["to"]?.str()),
        reasons = o.getValue("reasons").jsonArray.map { it.jsonPrimitive.content },
        mergedAt = instant(o.opt("merged_at")),
    )

    private fun JsonObject.strings(key: String): List<String> = opt(key)?.jsonArray?.map { it.jsonPrimitive.content } ?: emptyList()
    private fun JsonObject.objects(key: String): List<JsonObject> = opt(key)?.jsonArray?.map { it.jsonObject } ?: emptyList()

    private fun agentEvent(o: JsonObject): AgentEvent {
        val id = o.getValue("id").jsonPrimitive.content
        val time = instant(o.getValue("time"))!!
        val node = o.opt("node_event")?.jsonObject
        if (node != null) {
            return AgentEvent(
                id, time, null, null, emptyList(),
                AgentNodeChange(
                    node.getValue("kind").jsonPrimitive.content,
                    node.getValue("name").jsonPrimitive.content,
                    node.getValue("reason").jsonPrimitive.content,
                ),
            )
        }
        val reasons = EventLog.reasons(
            notReadyNodes = o.strings("not_ready_nodes"),
            crashingPods = o.objects("crashing_pods").map {
                CrashingPod(
                    it.getValue("namespace").jsonPrimitive.content,
                    it.getValue("name").jsonPrimitive.content,
                    it.getValue("restarts").jsonPrimitive.intOrNull!!,
                )
            },
            stuckPods = o.objects("stuck_pods").map {
                StuckPod(
                    it.getValue("namespace").jsonPrimitive.content,
                    it.getValue("name").jsonPrimitive.content,
                    it.getValue("reason").jsonPrimitive.content,
                )
            },
            podsCrashing = o.getValue("pods_crashing").jsonPrimitive.intOrNull!!,
            podsStuck = o.getValue("pods_stuck").jsonPrimitive.intOrNull!!,
        )
        // "unspecified" = unbekannt: from -> Start-Eintrag (verworfen), to -> grau
        return AgentEvent(id, time, light(o["from"]?.str()), light(o["to"]?.str()), reasons, null)
    }

    private fun describe(e: LogEntry) = "${e.id}@${e.time.epochSecond} ${e.kind} ${e.from}->${e.to} ${e.reasons} merged=${e.mergedAt?.epochSecond}"

    @Test
    fun vectorsAreComplete() {
        val cases = root.getValue("cases").jsonArray
        assertTrue("zu wenige Fälle: ${cases.size}", cases.size >= 30)
        assertEquals(cases.size, cases.map { it.jsonObject.getValue("name").jsonPrimitive.content }.toSet().size)
    }

    @Test
    fun kotlinMatchesEverySharedVector() = runBlocking {
        val failures = mutableListOf<String>()
        for (c in (root.getValue("cases") as JsonArray).map { it.jsonObject }) {
            val now = instant(c.getValue("now"))!!
            val store = MemoryStore(c.getValue("before").jsonArray.map { entry(it.jsonObject) })
            val log = EventLog(store, now = { now })
            for (h in c.getValue("histories").jsonArray.map { it.jsonObject }) {
                log.merge(
                    cluster,
                    AgentHistory(
                        events = h.getValue("events").jsonArray.map { agentEvent(it.jsonObject) },
                        recordingSince = instant(h.opt("recording_since")),
                        coveredSince = instant(h.opt("covered_since")),
                        truncatedBefore = instant(h.opt("truncated_before")),
                    ),
                )
            }
            val got = log.entries(cluster)
            val want = c.getValue("after").jsonArray.map { entry(it.jsonObject) }
            val problems = mutableListOf<String>()
            if (got.size != want.size) {
                problems += "Zahl der Einträge ${got.size} statt ${want.size}: ${got.map(::describe)}"
            } else {
                for ((g, w) in got.zip(want)) {
                    val same = (w.id == "*" || g.id == w.id) && g.copy(id = "") == w.copy(id = "")
                    if (!same) problems += "Eintrag ${describe(g)} statt ${describe(w)}"
                }
            }
            val wantSaves = c.getValue("saves").jsonPrimitive.intOrNull!!
            if (store.saves != wantSaves) problems += "Speichervorgänge ${store.saves} statt $wantSaves"
            if (problems.isNotEmpty()) failures += "${c.getValue("name").jsonPrimitive.content}: ${problems.joinToString("; ")}"
        }
        assertTrue(failures.joinToString("\n"), failures.isEmpty())
    }
}
