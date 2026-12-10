package io.github.marcobockelbrink.kubepulse.core

import java.time.Instant

/** Spiegel von `kubepulse.v1.Status` (proto: UNSPECIFIED=0, GREEN=1, YELLOW=2, RED=3). */
enum class PulseStatus { UNSPECIFIED, GREEN, YELLOW, RED }

data class NotReadyNode(val name: String, val since: Instant?, val reason: String)

data class CrashingPod(val namespace: String, val name: String, val restarts: Int, val since: Instant?)

/** Ein Puls des Agenten (Feldnamen wie `kubepulse.v1.Pulse`, ohne Agenten-Zeitstempel). */
data class PulseSnapshot(
    val status: PulseStatus,
    val intervalSeconds: Int,
    val podsTotal: Int = 0,
    val podsRunning: Int = 0,
    val podsPending: Int = 0,
    val podsFailed: Int = 0,
    val podsSucceeded: Int = 0,
    val podsUnknown: Int = 0,
    val nodesTotal: Int = 0,
    val nodesReady: Int = 0,
    val notReadyNodes: List<NotReadyNode> = emptyList(),
    val crashingPods: List<CrashingPod> = emptyList(),
    val podsCrashing: Int = 0,
    val agentVersion: String = "",
)

sealed interface ClusterState {
    /** Letzter Puls; [receivedAt] ist die lokale Empfangszeit. */
    data class Live(val pulse: PulseSnapshot, val receivedAt: Instant) : ClusterState
    data object NoConnection : ClusterState
    data object LoginRequired : ClusterState
    data object DeviceExpired : ClusterState
    /** Der Agent lehnt den Zugriff ab (RBAC). */
    data object NotAuthorized : ClusterState
}
