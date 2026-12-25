package io.github.marcobockelbrink.kubepulse.core.watch

import io.github.marcobockelbrink.kubepulse.core.push.plausibleInstant
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetCluster
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetReading
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetStatus
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonObjectBuilder
import kotlinx.serialization.json.add
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.int
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import kotlinx.serialization.json.long
import kotlinx.serialization.json.put
import kotlinx.serialization.json.putJsonArray
import java.time.Instant
import java.util.Base64
import java.util.UUID

// Was das Handy der Uhr gibt. Nie dabei: `subscribe_key`, `detail_key`, Zertifikate und Anmelde-Tokens.
// iOS macht es gleich (`KubePulseCore/WatchModel.swift`); das JSON selbst ist auf jeder Plattform ein eigenes.

/** Ein Fehler in Kurzform, z. B. „api“ und „startet ständig neu“. */
data class WatchFault(val subject: String, val text: String) {
    override fun toString(): String = "WatchFault(<redacted>)"
}

/**
 * Lesezugang der Uhr zum Stand eines Clusters beim Relay (`RelayClient.state`).
 *
 * @property readKey Nur der abgeleitete Leseschlüssel (`stateReadKey`), nie der `subscribe_key`.
 */
class WatchRelayAccess(val url: String, val clusterId: String, val deviceId: String, val readKey: ByteArray) {
    override fun equals(other: Any?): Boolean = other is WatchRelayAccess && url == other.url && clusterId == other.clusterId &&
        deviceId == other.deviceId && readKey.contentEquals(other.readKey)

    override fun hashCode(): Int = 31 * (31 * (31 * url.hashCode() + clusterId.hashCode()) + deviceId.hashCode()) + readKey.contentHashCode()
    override fun toString(): String = "WatchRelayAccess(<redacted>)"
}

/**
 * Ein gewählter Cluster auf der Uhr.
 *
 * @property reading Letzte Ablesung des Handys; ihre Farbe ist auch die, zu der [faults] gehören.
 * @property faults Höchstens 5, der Rest in [moreFaults] („+N weitere“).
 * @property updateText Fortschritt eines Plattform-Updates, z. B. „3 von 14 Nodes“.
 * @property relay `null` ohne Push: Dann zählt nur die Ablesung des Handys.
 */
data class WatchCluster(
    val id: UUID,
    val name: String,
    val reading: WidgetReading?,
    val faults: List<WatchFault>,
    val moreFaults: Int,
    val faultsAt: Instant?,
    val updateText: String?,
    val relay: WatchRelayAccess?,
) {
    override fun toString(): String = "WatchCluster(id=$id)" // nie Namen, Texte oder Schlüssel ins Log

    /**
     * Fehler zur gezeigten Farbe, höchstens fünf: nur bei Rot oder Gelb, nur wenn das Handy sie mit genau dieser Farbe
     * schickte, und nur eine Stunde lang.
     */
    fun visibleFaults(status: WidgetStatus, now: Instant): List<WatchFault> {
        val broken = status.light == WidgetLight.RED || status.light == WidgetLight.YELLOW
        if (!broken || reading?.light != status.light || faultsAt == null || !WidgetCluster.isFresh(faultsAt, now)) return emptyList()
        return faults.take(MAX_FAULTS)
    }

    /** Fortschritt zum gezeigten Blau; auch er gilt nur, wenn das Handy das Update selbst sah, und eine Stunde lang. */
    fun visibleUpdate(status: WidgetStatus, now: Instant): String? = updateText.takeIf {
        status.light == WidgetLight.UPDATING && reading?.light == WidgetLight.UPDATING && WidgetCluster.isFresh(reading.at, now)
    }

    internal fun json(): JsonObject = buildJsonObject {
        put("id", id.toString())
        put("name", name)
        reading?.let { r ->
            put("light", r.light.name)
            put("at", r.at.toString())
        }
        putJsonArray("faults") {
            faults.forEach { f ->
                add(buildJsonObject {
                    put("subject", f.subject)
                    put("text", f.text)
                })
            }
        }
        put("moreFaults", moreFaults)
        putInstant("faultsAt", faultsAt)
        updateText?.let { put("updateText", it) }
        relay?.let { a ->
            put("relay", buildJsonObject {
                put("url", a.url)
                put("clusterId", a.clusterId)
                put("deviceId", a.deviceId)
                put("readKey", Base64.getEncoder().encodeToString(a.readKey))
            })
        }
    }

    internal companion object {
        const val MAX_FAULTS = 5

        /** Wirft bei allem, was nicht passt; nur in `runCatching` aufrufen (die Meldungen können Inhalt nennen). */
        fun from(o: JsonObject) = WatchCluster(
            id = UUID.fromString(o.text("id")),
            name = o.text("name"),
            reading = o.textOrNull("light")?.let { WidgetReading(WidgetLight.valueOf(it), plausibleInstant(o.text("at"))) },
            faults = o.getValue("faults").jsonArray.map { WatchFault(it.jsonObject.text("subject"), it.jsonObject.text("text")) }
                .also { require(it.size <= MAX_FAULTS) },
            moreFaults = o.getValue("moreFaults").jsonPrimitive.int.also { require(it >= 0) },
            faultsAt = o.instant("faultsAt"),
            updateText = o.textOrNull("updateText"),
            relay = o["relay"]?.jsonObject?.let { a ->
                WatchRelayAccess(a.text("url"), a.text("clusterId"), a.text("deviceId"), Base64.getDecoder().decode(a.text("readKey")))
            },
        )
    }
}

/**
 * Alles, was die Uhr vom Handy weiß; jedes Paket ersetzt das vorige ganz.
 *
 * @property epoch Installation der Handy-App; [seq] wächst je Paket und gilt nur darin.
 */
data class WatchPayload(val epoch: UUID, val seq: Long, val demo: Boolean, val clusters: List<WatchCluster>) {
    fun toJson(): String = json().toString()

    internal fun json(): JsonObject = buildJsonObject {
        put("version", VERSION)
        put("epoch", epoch.toString())
        put("seq", seq)
        put("demo", demo)
        putJsonArray("clusters") { clusters.forEach { add(it.json()) } }
    }

    companion object {
        private const val VERSION = 1

        /**
         * `null` bei Unlesbarem und unbekannter Version, auch bei unmöglichen Werten: Zeiten außerhalb der Jahre 2000 bis
         * 9999, mehr als fünf Fehler oder negative [WatchCluster.moreFaults], doppelte Cluster.
         */
        fun parse(json: String): WatchPayload? = runCatching { from(Json.parseToJsonElement(json).jsonObject) }.getOrNull()

        /** Wirft wie [WatchCluster.from]. */
        internal fun from(o: JsonObject): WatchPayload {
            require(o.getValue("version").jsonPrimitive.int == VERSION)
            return WatchPayload(
                epoch = UUID.fromString(o.text("epoch")),
                seq = o.getValue("seq").jsonPrimitive.long,
                demo = o.getValue("demo").jsonPrimitive.boolean,
                clusters = o.getValue("clusters").jsonArray.map { WatchCluster.from(it.jsonObject) }
                    .also { all -> require(all.distinctBy { it.id }.size == all.size) },
            )
        }
    }
}

internal fun JsonObject.textOrNull(key: String): String? = this[key]?.takeIf { it != JsonNull }?.jsonPrimitive?.also { require(it.isString) }?.content
internal fun JsonObject.text(key: String): String = requireNotNull(textOrNull(key))
internal fun JsonObject.instant(key: String): Instant? = textOrNull(key)?.let(::plausibleInstant)
internal fun JsonObjectBuilder.putInstant(key: String, at: Instant?) {
    if (at != null) put(key, at.toString())
}
