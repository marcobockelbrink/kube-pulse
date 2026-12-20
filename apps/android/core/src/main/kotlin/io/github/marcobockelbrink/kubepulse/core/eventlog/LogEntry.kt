package io.github.marcobockelbrink.kubepulse.core.eventlog

import io.github.marcobockelbrink.kubepulse.core.Light
import java.time.Instant
import java.util.UUID

/**
 * Art eines Eintrags im Verlauf (18 Arten wie `LogEntry.Kind` auf iOS). [wireName] ist der
 * iOS-Rohwert (camelCase) und steht in den gemeinsamen Vektoren und in der Ablage.
 */
enum class LogKind(val wireName: String) {
    COLOR_CHANGE("colorChange"),
    CLUSTER_ADDED("clusterAdded"),
    CLUSTER_REMOVED("clusterRemoved"),
    DEVICE_ENROLLED("deviceEnrolled"),
    DEVICE_RENEWED("deviceRenewed"),
    LOGIN_REQUIRED("loginRequired"),
    NOT_AUTHORIZED("notAuthorized"),
    CONNECTION_LOST("connectionLost"),
    CONNECTION_RESTORED("connectionRestored"),

    /** Ab hier ist der Agent-Verlauf dieses Clusters vollständig (`recording_since`). */
    AGENT_HISTORY_START("agentHistoryStart"),

    /** Lücke im Agent-Verlauf (alle Replikas neu gestartet), erzeugt die App beim Zusammenführen. */
    HISTORY_GAP("historyGap"),

    /** Der Agent hat ältere Einträge verworfen, erzeugt die App beim Zusammenführen. */
    HISTORY_TRUNCATED("historyTruncated"),

    NODE_LOST("nodeLost"),
    NODE_REMOVED_AUTOSCALER("nodeRemovedAutoscaler"),
    NODE_REMOVED_MAINTENANCE("nodeRemovedMaintenance"),
    NODE_REMOVED("nodeRemoved"),
    NODE_JOINED("nodeJoined"),
    NODE_CHANGED("nodeChanged"),
    ;

    /** Eintrag zu einer Änderung der Node-Liste. */
    val isNode: Boolean
        get() = when (this) {
            NODE_LOST, NODE_REMOVED_AUTOSCALER, NODE_REMOVED_MAINTENANCE, NODE_REMOVED, NODE_JOINED, NODE_CHANGED -> true
            else -> false
        }

    /** Vom Agenten stammende Arten; alle anderen erzeugt die App. */
    val isAgent: Boolean get() = this == COLOR_CHANGE || this == AGENT_HISTORY_START || isNode

    companion object {
        fun fromWire(name: String): LogKind? = entries.firstOrNull { it.wireName == name }
    }
}

/**
 * Ein Eintrag im Verlauf: Farbwechsel vom Agenten oder Ereignis der App. Bedeutung der Felder wie
 * `LogEntry` auf iOS. `from`/`to` nur bei [LogKind.COLOR_CHANGE]; bei Knoten-Einträgen steht der
 * Name in [reasons]; [mergedAt] nur bei [LogKind.AGENT_HISTORY_START]. Enthält nie Tokens,
 * Zertifikate oder Gerätedaten.
 */
data class LogEntry(
    val id: String,
    val clusterId: UUID,
    val time: Instant,
    val kind: LogKind,
    val from: Light? = null,
    val to: Light? = null,
    val reasons: List<String> = emptyList(),
    val mergedAt: Instant? = null,
)
