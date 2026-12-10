package io.github.marcobockelbrink.kubepulse.core.demo

import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.light
import io.github.marcobockelbrink.kubepulse.core.watch.virtualClock
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import java.net.URI
import java.time.Clock
import java.time.Duration
import java.time.Instant
import kotlin.time.Duration.Companion.milliseconds
import kotlin.time.Duration.Companion.seconds

@OptIn(ExperimentalCoroutinesApi::class)
class DemoTest {
    private val now = Instant.ofEpochSecond(1_800_000_000)

    private fun lights(clusters: List<DemoCluster>, at: Instant): Map<String, Light> =
        clusters.associate { it.config.name to light(it.state, at) }

    private fun live(c: DemoCluster) = c.state as ClusterState.Live

    // MARK: Szenario

    @Test
    fun scenarioHasThreeLiveClusters() {
        val clusters = DemoScenario.initial(now)
        assertEquals(listOf("Produktion", "Staging", "docker-lab"), clusters.map { it.config.name })
        assertTrue(clusters.all { it.state is ClusterState.Live })
        assertEquals(
            mapOf("Produktion" to Light.RED, "Staging" to Light.YELLOW, "docker-lab" to Light.GREEN),
            lights(clusters, now),
        )
    }

    @Test
    fun scenarioConfigsAreMadeUp() {
        val clusters = DemoScenario.initial(now)
        for ((c, days) in clusters.zip(listOf(3L, 4L, 8L))) {
            val host = c.config.name.lowercase()
            assertEquals("$host.example.org:9090", c.config.addr)
            assertEquals("$host.example.org:9443", c.config.enrollAddr)
            assertEquals(URI("https://login.example.org/realms/kube-pulse"), c.config.issuer)
            assertEquals("kube-pulse", c.config.clientId)
            assertEquals("alice", c.signedInAs)
            assertEquals(now.minus(Duration.ofDays(days)), c.enrolledAt)
            assertEquals(c.enrolledAt.plus(Duration.ofDays(30)), c.deviceNotAfter)
        }
        assertEquals("feste IDs je Cluster", clusters.map { it.config.id }, DemoScenario.initial(now.plusSeconds(99)).map { it.config.id })
        assertEquals(3, clusters.map { it.config.id }.toSet().size)
    }

    @Test
    fun scenarioStartStates() {
        val (prod, staging, lab) = DemoScenario.initial(now).map(::live)
        for (p in listOf(prod, staging, lab).map { it.pulse }) {
            assertEquals(15, p.intervalSeconds)
            assertEquals("0.4.0", p.agentVersion)
            assertEquals(p.podsRunning, p.podsTotal)
        }

        assertEquals(PulseStatus.RED, prod.pulse.status)
        assertEquals(5 to 6, prod.pulse.nodesReady to prod.pulse.nodesTotal)
        assertEquals(487, prod.pulse.podsRunning)
        val node = prod.pulse.notReadyNodes.single()
        assertEquals("worker-4", node.name)
        assertEquals("KubeletNotReady", node.reason)
        assertEquals(now.minusSeconds(180), node.since)
        assertEquals(now.minusSeconds(6), prod.receivedAt)

        assertEquals(PulseStatus.YELLOW, staging.pulse.status)
        assertEquals(3 to 3, staging.pulse.nodesReady to staging.pulse.nodesTotal)
        assertEquals(212, staging.pulse.podsRunning)
        assertEquals(25, staging.pulse.podsCrashing)
        val pods = staging.pulse.crashingPods
        assertEquals(20, pods.size)
        assertEquals("payments" to "api-7f9c4d8b6-x2kqp", pods[0].namespace to pods[0].name)
        assertEquals(14, pods[0].restarts)
        for (n in 1 until 20) {
            assertEquals("monitoring" to "metrics-exporter-5b7d9-$n", pods[n].namespace to pods[n].name)
            assertEquals(maxOf(1, 14 - n), pods[n].restarts)
        }
        for (n in 0 until 20) assertEquals(now.minusSeconds(60L * (22 - n)), pods[n].since)
        assertEquals(now.minusSeconds(4), staging.receivedAt)

        assertEquals(PulseStatus.GREEN, lab.pulse.status)
        assertEquals(4 to 4, lab.pulse.nodesReady to lab.pulse.nodesTotal)
        assertEquals(96, lab.pulse.podsRunning)
        assertEquals(now.minusSeconds(8), lab.receivedAt)
    }

    // MARK: Treiber

    private fun TestScope.driver(clock: Clock = virtualClock(now)) = DemoDriver(backgroundScope, clock)

    @Test
    fun startsWithScenario() = runTest {
        val d = driver()
        assertEquals(DemoScenario.initial(now), d.clusters.value)
        assertFalse(d.isRunning)
    }

    @Test
    fun stepChangesOneCluster() = runTest {
        val d = driver()
        val start = lights(d.clusters.value, now)
        d.step()
        assertEquals(start + ("Staging" to Light.GREEN), lights(d.clusters.value, now))
    }

    @Test
    fun scriptFollowsSixSteps() = runTest {
        val d = driver()
        val expected = listOf(
            Triple(Light.RED, Light.GREEN, Light.GREEN), // Staging → grün
            Triple(Light.GREEN, Light.GREEN, Light.GREEN), // Produktion → grün
            Triple(Light.GREEN, Light.GREEN, Light.GREY), // docker-lab weg
            Triple(Light.GREEN, Light.GREEN, Light.GREEN), // docker-lab zurück
            Triple(Light.GREEN, Light.YELLOW, Light.GREEN), // Staging → gelb
            Triple(Light.RED, Light.YELLOW, Light.GREEN), // Produktion → rot
        )
        for ((n, e) in expected.withIndex()) {
            d.step()
            val l = lights(d.clusters.value, now)
            assertEquals("Schritt ${n + 1}", e, Triple(l["Produktion"], l["Staging"], l["docker-lab"]))
            // Verbindung weg = kein Puls (wie im echten Modell).
            if (n == 2) assertEquals(ClusterState.NoConnection, d.clusters.value[2].state)
        }
    }

    @Test
    fun scriptCyclesBackToStart() = runTest {
        val d = driver()
        val start = lights(d.clusters.value, now)
        val seen = (0 until 6).map { d.step(); lights(d.clusters.value, now) }
        assertEquals(start, seen.last())
        // Unterwegs war jeder Cluster einmal anders (das Drehbuch bewegt alle drei).
        for (name in listOf("Produktion", "Staging", "docker-lab")) {
            assertTrue(name, seen.any { it[name] != start[name] })
        }
        d.step()
        assertEquals("zweite Runde beginnt wieder mit Staging", start + ("Staging" to Light.GREEN), lights(d.clusters.value, now))
    }

    @Test
    fun driverKeepsDataFresh() = runTest {
        val clock = virtualClock(now)
        val d = driver(clock)
        advanceTimeBy(600.seconds)
        d.refreshTimestamps()
        for (c in d.clusters.value) assertEquals(c.config.name, clock.instant(), live(c).receivedAt)
    }

    @Test
    fun stepsEvery75SecondsAndRefreshesEvery5() = runTest {
        val clock = virtualClock(now)
        val d = driver(clock)
        val start = lights(d.clusters.value, now)
        d.start()
        assertTrue(d.isRunning)
        runCurrent()
        assertTrue("Start frischt auf", d.clusters.value.all { live(it).receivedAt == now })

        advanceTimeBy(74_999.milliseconds)
        runCurrent()
        assertEquals(start, lights(d.clusters.value, clock.instant()))
        assertEquals(now.plusSeconds(70), live(d.clusters.value[0]).receivedAt)

        advanceTimeBy(1.milliseconds)
        runCurrent()
        assertEquals(start + ("Staging" to Light.GREEN), lights(d.clusters.value, clock.instant()))

        // Nach 6 Schritten (450 s) wieder am Anfang und nie veraltet.
        advanceTimeBy(375.seconds)
        runCurrent()
        assertEquals(start, lights(d.clusters.value, clock.instant()))
        d.stop()
    }

    @Test
    fun stopHaltsDriver() = runTest {
        val d = driver()
        d.start(stepEvery = 20.milliseconds, freshEvery = 20.milliseconds)
        advanceTimeBy(30.milliseconds)
        runCurrent()
        d.stop()
        assertFalse(d.isRunning)
        val snapshot = d.clusters.value
        advanceTimeBy(10.seconds)
        runCurrent()
        assertEquals(snapshot, d.clusters.value)
    }

    @Test
    fun concurrentStartsLeaveNoTickerAfterStop() {
        // start() von mehreren Threads gleichzeitig: nach stop() darf kein Takt übrig bleiben.
        val parent = kotlinx.coroutines.SupervisorJob()
        val d = DemoDriver(kotlinx.coroutines.CoroutineScope(parent + kotlinx.coroutines.Dispatchers.Default), Clock.systemUTC())
        val threads = (0 until 4).map {
            Thread { repeat(2_000) { d.start(stepEvery = 1.seconds, freshEvery = 1.seconds) } }
        }
        threads.forEach { it.start() }
        threads.forEach { it.join() }
        d.stop()
        val running = parent.children.count { it.isActive }
        parent.cancel()
        assertEquals("übrig gebliebene Takte", 0, running)
    }

    @Test
    fun secondStartReplacesTicker() = runTest {
        val d = driver()
        d.start()
        d.start()
        advanceTimeBy(75.seconds)
        runCurrent()
        // Ein Takt: genau ein Schritt (Staging grün), nicht zwei (dann wäre Produktion auch grün).
        val l = lights(d.clusters.value, virtualClock(now).instant())
        assertEquals(Light.GREEN, l["Staging"])
        assertEquals(Light.RED, l["Produktion"])
        d.stop()
    }

    @Test
    fun crashingPodTimesFollowStepTime() = runTest {
        val clock = virtualClock(now)
        val d = driver(clock)
        repeat(4) { d.step() }
        advanceTimeBy(100.seconds)
        d.step() // Staging → gelb, Zeiten relativ zu jetzt
        val staging = live(d.clusters.value[1])
        assertEquals(clock.instant(), staging.receivedAt)
        assertEquals(clock.instant().minusSeconds(60L * 22), staging.pulse.crashingPods[0].since)
        assertNotEquals(now, staging.receivedAt)
    }
}
