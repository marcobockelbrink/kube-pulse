package io.github.marcobockelbrink.kubepulse.core.eventlog

import java.time.Instant
import io.github.marcobockelbrink.kubepulse.core.Light

/** Änderung der Node-Liste aus einem Agent-Ereignis (`node_event`); Werte noch nicht gesäubert. */
data class AgentNodeChange(val kind: String, val name: String, val reason: String)

/**
 * Ein Ereignis aus `ListEvents`, ohne Protobuf (`core` kennt es nicht). Die App bildet das Proto darauf ab
 * und baut [reasons] mit [EventLog.reasons]. [from] `null` = unbekannt (Start-Eintrag des Agenten, wird
 * verworfen), [to] `null` = grau. Mit [node] ist es ein Knoten-Ereignis und die Farben zählen nicht.
 */
data class AgentEvent(
    val id: String,
    val time: Instant,
    val from: Light?,
    val to: Light?,
    val reasons: List<String>,
    val node: AgentNodeChange?,
)

/** Eine Antwort von `ListEvents` einer Replika samt Aufzeichnungszeiten (alle optional). */
data class AgentHistory(
    val events: List<AgentEvent>,
    val recordingSince: Instant?,
    val coveredSince: Instant?,
    val truncatedBefore: Instant?,
)

/** Abgestürzter Pod (`crashing_pods`). */
data class CrashingPod(val namespace: String, val name: String, val restarts: Int)

/** Pod, der nicht startet (`stuck_pods`). */
data class StuckPod(val namespace: String, val name: String, val reason: String)
