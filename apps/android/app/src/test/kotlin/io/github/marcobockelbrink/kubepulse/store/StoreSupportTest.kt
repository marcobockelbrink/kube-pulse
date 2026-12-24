package io.github.marcobockelbrink.kubepulse.store

import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

/** Ablage: Schalter „Support-Ende“, stille Umstellung des Bestands, Relay ohne `support` (wie iOS `PushRecord`). */
class StoreSupportTest {
    private val now = java.time.Instant.parse("2026-12-24T10:00:00Z")
    private val config = io.github.marcobockelbrink.kubepulse.model.testConfig("Produktion")
    private val other = io.github.marcobockelbrink.kubepulse.model.testConfig("Staging")
    private val due = SupportThreshold.DUE
    private val off = SupportThreshold.OFF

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

    /** Ablage der vorigen App-Version: ohne `support` in den Schaltern und ohne den Vermerk `push_support`. */
    private fun asPreviousVersion(bytes: ByteArray): ByteArray {
        val root = json(bytes)
        fun strip(e: JsonElement?) = (e as? JsonObject)?.let { JsonObject(it - "support") }
        val clusters = (root.getValue("clusters") as JsonArray).map { c ->
            val o = c as JsonObject
            strip(o["push"])?.let { JsonObject(o + ("push" to it)) } ?: o
        }
        var out = root - "push_support" + ("clusters" to JsonArray(clusters))
        strip(root["push_defaults"])?.let { out = out + ("push_defaults" to it) }
        return JsonObject(out).toString().toByteArray(Charsets.UTF_8)
    }

    @Test
    fun thresholdAndDeferralRoundTrip() {
        val d = data(PushSwitches(true, false, false, false, cveMin = CveThreshold.HIGH, certMin = CertThreshold.D7, supportMin = due))
            .copy(noSupportNotices = mapOf(config.id to DeferredSupport(now, due), other.id to DeferredSupport(now, null)), quiet = setOf(config.id))
        val back = StoreCodec.decode(StoreCodec.encode(d))
        assertEquals(d.records, back.records)
        assertEquals(d.noSupportNotices, back.noSupportNotices)
        assertEquals(setOf(config.id), back.quiet)
        assertEquals("cve und cert bleiben unberührt", CveThreshold.HIGH to CertThreshold.D7, back.records[0].push!!.let { it.cveMin to it.certMin })
    }

    /** Bestand: Jeder Cluster mit einem Schalter an bekommt einmal „Support-Ende: an“, still nachgeholt; aus bleibt aus. */
    @Test
    fun previousVersionGetsSupportQuietly() {
        val d = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(PushSwitches(true, false, false, false, unreachable = true, cveMin = CveThreshold.HIGH)))))
        assertEquals(PushSwitches(true, false, false, false, unreachable = true, cveMin = CveThreshold.HIGH, supportMin = due), d.records[0].push)
        assertEquals("ausgeschaltet bleibt aus", PushSwitches(false, false, false, false), d.records[1].push)
        assertEquals(setOf(config.id), d.quiet)
        assertEquals("Anmeldung bleibt", mapOf(config.id to "tag"), d.synced)
        assertEquals(due, StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(null, defaults = PushSwitches(true, true, false, false))))).pushDefaults!!.supportMin)
        assertEquals(off, StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(null, defaults = PushSwitches(false, false, false, false))))).pushDefaults!!.supportMin)
    }

    /** Nach der Umstellung gilt „Aus“ als eigene Wahl und überlebt den Neustart; ohne `support` gelesen ist es aus. */
    @Test
    fun explicitOffAfterMigrationSurvivesRestart() {
        val migrated = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(PushSwitches(true, false, false, false)))))
        val chosen = migrated.copy(records = migrated.records.map { if (it.id == config.id) it.copy(push = it.push!!.copy(supportMin = off)) else it }, quiet = emptySet())
        val again = StoreCodec.decode(StoreCodec.encode(chosen))
        assertEquals(off, again.records[0].push!!.supportMin)
        assertTrue(again.quiet.isEmpty())
        val bytes = String(StoreCodec.encode(data(PushSwitches(true, false, false, false, supportMin = due)))).replace("\"support\":\"due\"", "\"support\":\"all\"")
        assertEquals("unbekannter Wert: aus", off, StoreCodec.decode(bytes.toByteArray()).records[0].push!!.supportMin)
    }
}
