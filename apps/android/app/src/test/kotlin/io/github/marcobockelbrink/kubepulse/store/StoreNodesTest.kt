package io.github.marcobockelbrink.kubepulse.store

import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** Ablage: Schalter „Verschwundene Nodes“, stille Umstellung des Bestands, Relay ohne `node` (wie iOS `PushRecord`). */
class StoreNodesTest {
    private val now = java.time.Instant.parse("2026-12-20T10:00:00Z")
    private val config = io.github.marcobockelbrink.kubepulse.model.testConfig("Produktion")
    private val other = io.github.marcobockelbrink.kubepulse.model.testConfig("Staging")
    private val lost = NodeThreshold.LOST
    private val off = NodeThreshold.OFF

    private fun data(push: PushSwitches?, defaults: PushSwitches? = null) = StoreData(
        records = listOf(
            ClusterRecord(config, now, now.plusSeconds(86_400), "alice", push),
            ClusterRecord(other, now, now.plusSeconds(86_400), "alice", PushSwitches(false, false, false, false)),
        ),
        chains = emptyMap(), tokens = emptyMap(), unbound = emptySet(), push = emptyMap(),
        synced = mapOf(config.id to "tag"),
        pushDefaults = defaults,
    )

    private fun json(bytes: ByteArray) = Json.parseToJsonElement(bytes.toString(Charsets.UTF_8)) as JsonObject

    /** Ablage der vorigen App-Version: ohne `node` in den Schaltern und ohne den Vermerk `push_nodes`. */
    private fun asPreviousVersion(bytes: ByteArray): ByteArray {
        val root = json(bytes)
        fun strip(e: JsonElement?) = (e as? JsonObject)?.let { JsonObject(it - "node") }
        val clusters = (root.getValue("clusters") as JsonArray).map { c ->
            val o = c as JsonObject
            strip(o["push"])?.let { JsonObject(o + ("push" to it)) } ?: o
        }
        var out = root - "push_nodes" + ("clusters" to JsonArray(clusters))
        strip(root["push_defaults"])?.let { out = out + ("push_defaults" to it) }
        return JsonObject(out).toString().toByteArray(Charsets.UTF_8)
    }

    @Test
    fun thresholdAndDeferralRoundTrip() {
        val d = data(PushSwitches(true, false, false, false, cveMin = CveThreshold.HIGH, certMin = CertThreshold.D7, nodeMin = lost))
            .copy(noNodeNotices = mapOf(config.id to DeferredNodes(now, lost), other.id to DeferredNodes(now, null)), quiet = setOf(config.id))
        val back = StoreCodec.decode(StoreCodec.encode(d))
        assertEquals(d.records, back.records)
        assertEquals(d.noNodeNotices, back.noNodeNotices)
        assertEquals(setOf(config.id), back.quiet)
        assertEquals("cve und cert bleiben unberührt", CveThreshold.HIGH to CertThreshold.D7, back.records[0].push!!.let { it.cveMin to it.certMin })
    }

    /** Bestand: Jeder Cluster mit einem Schalter an bekommt einmal „Verschwundene Nodes: an“, still nachgeholt; aus bleibt aus. */
    @Test
    fun previousVersionGetsLostNodesQuietly() {
        val d = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(PushSwitches(true, false, false, false, unreachable = true, cveMin = CveThreshold.HIGH)))))
        assertEquals(PushSwitches(true, false, false, false, unreachable = true, cveMin = CveThreshold.HIGH, nodeMin = lost), d.records[0].push)
        assertEquals("ausgeschaltet bleibt aus", PushSwitches(false, false, false, false), d.records[1].push)
        assertEquals(setOf(config.id), d.quiet)
        assertEquals("Anmeldung bleibt", mapOf(config.id to "tag"), d.synced)
        assertEquals(lost, StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(null, defaults = PushSwitches(true, true, false, false))))).pushDefaults!!.nodeMin)
        assertEquals(off, StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(null, defaults = PushSwitches(false, false, false, false))))).pushDefaults!!.nodeMin)
    }

    /** Nach der Umstellung gilt „Aus“ als eigene Wahl und überlebt den Neustart; ohne `node` gelesen ist es aus. */
    @Test
    fun explicitOffAfterMigrationSurvivesRestart() {
        val migrated = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(PushSwitches(true, false, false, false)))))
        val chosen = migrated.copy(records = migrated.records.map { if (it.id == config.id) it.copy(push = it.push!!.copy(nodeMin = off)) else it }, quiet = emptySet())
        val again = StoreCodec.decode(StoreCodec.encode(chosen))
        assertEquals(off, again.records[0].push!!.nodeMin)
        assertTrue(again.quiet.isEmpty())
        val bytes = String(StoreCodec.encode(data(PushSwitches(true, false, false, false, nodeMin = lost)))).replace("\"node\":\"lost\"", "\"node\":\"all\"")
        assertEquals("unbekannter Wert: aus", off, StoreCodec.decode(bytes.toByteArray()).records[0].push!!.nodeMin)
    }

    /** Mehrere Updates auf einmal: jede Schwelle bekommt ihre Umstellung, eine stille Anmeldung. */
    @Test
    fun versionBeforeAllThresholdsGetsAll() {
        val bytes = asPreviousVersion(StoreCodec.encode(data(PushSwitches(true, false, false, false, unreachable = true))))
        val root = json(bytes)
        fun strip(e: JsonElement?) = (e as? JsonObject)?.let { JsonObject(it - "cve" - "cert" - "support") }
        val clusters = (root.getValue("clusters") as JsonArray).map { c ->
            val o = c as JsonObject
            strip(o["push"])?.let { JsonObject(o + ("push" to it)) } ?: o
        }
        val old = JsonObject(root - "push_notices" - "push_certs" - "push_support" + ("clusters" to JsonArray(clusters)))
        val d = StoreCodec.decode(old.toString().toByteArray())
        assertEquals(
            PushSwitches(true, false, false, false, unreachable = true, cveMin = CveThreshold.HIGH, certMin = CertThreshold.D30, nodeMin = lost, supportMin = SupportThreshold.DUE),
            d.records[0].push,
        )
        assertEquals(setOf(config.id), d.quiet)
    }
}
