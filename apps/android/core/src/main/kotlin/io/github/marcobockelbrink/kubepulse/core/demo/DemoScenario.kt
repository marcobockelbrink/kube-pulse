package io.github.marcobockelbrink.kubepulse.core.demo

import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.CrashingPod
import io.github.marcobockelbrink.kubepulse.core.NotReadyNode
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import java.net.URI
import java.time.Duration
import java.time.Instant
import java.util.UUID

/** Ein erfundener Cluster des Demo-Modus mit seinem Zustand. */
data class DemoCluster(
    val config: ClusterConfig,
    val enrolledAt: Instant,
    val deviceNotAfter: Instant,
    val signedInAs: String,
    val state: ClusterState,
)

/**
 * Erfundene Cluster für den Demo-Modus (wie `DemoScenario.swift`, Protokoll-Notizen §6). Nur Daten:
 * kein Netz, kein Keystore, keine Geräteschlüssel.
 */
object DemoScenario {
    /**
     * Drei Cluster im Startzustand des Drehbuchs: Produktion rot (worker-4), Staging gelb (crashende
     * Pods), docker-lab grün.
     */
    fun initial(now: Instant): List<DemoCluster> {
        val states = listOf(
            ClusterState.Live(productionRed(now), now.minusSeconds(6)),
            ClusterState.Live(stagingYellow(now), now.minusSeconds(4)),
            ClusterState.Live(labGreen(), now.minusSeconds(8)),
        )
        return listOf("Produktion" to 3L, "Staging" to 4L, "docker-lab" to 8L).zip(states) { (name, days), state ->
            val enrolled = now.minus(Duration.ofDays(days))
            DemoCluster(
                config = config(name),
                enrolledAt = enrolled,
                deviceNotAfter = enrolled.plus(Duration.ofDays(30)),
                signedInAs = "alice",
                state = state,
            )
        }
    }

    private fun config(name: String): ClusterConfig {
        val host = name.lowercase()
        return ClusterConfig(
            id = UUID.nameUUIDFromBytes("kube-pulse-demo:$name".toByteArray()),
            name = name,
            addr = "$host.example.org:9090",
            enrollAddr = "$host.example.org:9443",
            issuer = URI("https://login.example.org/realms/kube-pulse"),
            clientId = "kube-pulse",
            serverCaDer = ByteArray(0),
        )
    }

    // Bausteine (auch für DemoDriver)

    internal fun pulse(status: PulseStatus, ready: Int, total: Int, running: Int) = PulseSnapshot(
        status = status,
        intervalSeconds = 15,
        podsTotal = running,
        podsRunning = running,
        nodesTotal = total,
        nodesReady = ready,
        agentVersion = "0.4.0",
    )

    /** Nicht bereiter Node `worker-4` (Produktion rot). */
    internal fun worker4(since: Instant) = NotReadyNode(name = "worker-4", since = since, reason = "KubeletNotReady")

    /** Crashende Pods in Staging (payments/api zuerst, die meisten Neustarts). */
    internal fun crashingPods(now: Instant): List<CrashingPod> = (0 until 20).map { n ->
        CrashingPod(
            namespace = if (n == 0) "payments" else "monitoring",
            name = if (n == 0) "api-7f9c4d8b6-x2kqp" else "metrics-exporter-5b7d9-$n",
            restarts = maxOf(1, 14 - n),
            since = now.minusSeconds(60L * (22 - n)),
        )
    }

    /** Gesamtzahl crashender Pods in Staging (über die 20 gelisteten hinaus). */
    internal const val STAGING_CRASHING = 25

    internal fun productionRed(now: Instant) =
        pulse(PulseStatus.RED, ready = 5, total = 6, running = 487).copy(notReadyNodes = listOf(worker4(now.minusSeconds(180))))

    internal fun productionGreen() = pulse(PulseStatus.GREEN, ready = 6, total = 6, running = 487)

    internal fun stagingYellow(now: Instant) = pulse(PulseStatus.YELLOW, ready = 3, total = 3, running = 212)
        .copy(podsCrashing = STAGING_CRASHING, crashingPods = crashingPods(now))

    internal fun stagingGreen() = pulse(PulseStatus.GREEN, ready = 3, total = 3, running = 212)

    internal fun labGreen() = pulse(PulseStatus.GREEN, ready = 4, total = 4, running = 96)
}
