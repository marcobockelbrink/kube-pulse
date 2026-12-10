package io.github.marcobockelbrink.kubepulse.agent

import com.google.protobuf.Timestamp
import io.github.marcobockelbrink.kubepulse.core.CrashingPod
import io.github.marcobockelbrink.kubepulse.core.NotReadyNode
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import kubepulse.v1.PulseOuterClass
import java.time.Instant

/**
 * `kubepulse.v1.Pulse` → [PulseSnapshot]. Der Zeitstempel des Agenten wird nicht übernommen (Frische
 * zählt ab der lokalen Empfangszeit). Unbekannte Status-Werte (neuerer Agent) werden UNSPECIFIED, also
 * Grau, nie Grün. Fehlende Protokollstufen bleiben 0 (= Stufe 1).
 */
object PulseMapper {
    fun toSnapshot(p: PulseOuterClass.Pulse): PulseSnapshot = PulseSnapshot(
        status = status(p.status),
        intervalSeconds = p.intervalSeconds,
        podsTotal = p.podsTotal,
        podsRunning = p.podsRunning,
        podsPending = p.podsPending,
        podsFailed = p.podsFailed,
        podsSucceeded = p.podsSucceeded,
        podsUnknown = p.podsUnknown,
        nodesTotal = p.nodesTotal,
        nodesReady = p.nodesReady,
        notReadyNodes = p.notReadyNodesList.map {
            NotReadyNode(it.name, if (it.hasSince()) instant(it.since) else null, it.reason)
        },
        crashingPods = p.crashingPodsList.map {
            CrashingPod(it.namespace, it.name, it.restarts, if (it.hasSince()) instant(it.since) else null)
        },
        podsCrashing = p.podsCrashing,
        agentVersion = p.agentVersion,
        protocolLevel = p.protocolLevel,
        minAppLevel = p.minAppLevel,
    )

    private fun status(s: PulseOuterClass.Status?): PulseStatus = when (s) {
        PulseOuterClass.Status.STATUS_GREEN -> PulseStatus.GREEN
        PulseOuterClass.Status.STATUS_YELLOW -> PulseStatus.YELLOW
        PulseOuterClass.Status.STATUS_RED -> PulseStatus.RED
        else -> PulseStatus.UNSPECIFIED // STATUS_UNSPECIFIED, UNRECOGNIZED
    }

    /** Zeitstempel außerhalb des Instant-Bereichs (kaputter Agent) gelten als unbekannt. */
    internal fun instant(t: Timestamp): Instant? = try {
        Instant.ofEpochSecond(t.seconds, t.nanos.toLong())
    } catch (_: Exception) {
        null
    }
}
