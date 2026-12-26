package io.github.marcobockelbrink.kubepulse.core.demo

import io.github.marcobockelbrink.kubepulse.core.CertCheck
import io.github.marcobockelbrink.kubepulse.core.CertEntry
import io.github.marcobockelbrink.kubepulse.core.CertTone
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.KubeletCerts
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.NodeNotice
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind
import io.github.marcobockelbrink.kubepulse.core.Share
import io.github.marcobockelbrink.kubepulse.core.StuckPod
import io.github.marcobockelbrink.kubepulse.core.StuckRollout
import io.github.marcobockelbrink.kubepulse.core.RolloutReason
import io.github.marcobockelbrink.kubepulse.core.cpuShare
import io.github.marcobockelbrink.kubepulse.core.light
import io.github.marcobockelbrink.kubepulse.core.memoryShare
import io.github.marcobockelbrink.kubepulse.core.podShare
import io.github.marcobockelbrink.kubepulse.core.watch.virtualClock
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNull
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
        // Genau drei, alle mit Daten (wie in Prüfhinweisen, Store-Texten und Website).
        assertEquals(listOf("Production", "Staging", "docker-lab"), clusters.map { it.config.name })
        assertTrue(clusters.all { it.state is ClusterState.Live })
        assertEquals(
            mapOf("Production" to Light.RED, "Staging" to Light.YELLOW, "docker-lab" to Light.GREEN),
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
        assertEquals(
            "IDs do not depend on the language of the name",
            DemoScenario.initial(now, "Production").map { it.config.id },
            DemoScenario.initial(now, "Produktion").map { it.config.id },
        )
        assertEquals(3, clusters.map { it.config.id }.toSet().size)
    }

    @Test
    fun scenarioStartStates() {
        val (prod, staging, lab) = DemoScenario.initial(now).take(3).map(::live)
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
        // Angaben zum Absturz: der erste Pod wurde wegen Speicher beendet, die übrigen mit Exit 1.
        assertEquals(listOf("OOMKilled", 137, "api"), listOf(pods[0].reason, pods[0].exitCode, pods[0].container))
        assertEquals("registry.example.org/payments/api:3.8.2", pods[0].image)
        for (n in 1 until 20) {
            assertEquals(listOf("Error", 1, "exporter"), listOf(pods[n].reason, pods[n].exitCode, pods[n].container))
            assertEquals("registry.example.org/monitoring/metrics-exporter:1.9.0", pods[n].image)
        }
        // Hängende Pods, der am längsten hängende zuerst; die Zahl passt zur Liste.
        assertEquals(
            listOf(
                // Wie iOS (DemoScenario.swift stuckPods): erst das Image, dann der unplanbare Pod.
                StuckPod(
                    "payments", "worker-6c8d5f7b9-hq4zt", "ImagePullBackOff", "worker",
                    "registry.example.org/payments/worker:2.9.0", now.minusSeconds(60L * 34),
                ),
                StuckPod("monitoring", "loki-0", "Unschedulable", "", "", now.minusSeconds(60L * 18)),
            ),
            staging.pulse.stuckPods,
        )
        assertEquals(2, staging.pulse.podsStuck)
        // Ein Hinweis an einem Node, der bereit ist (ändert die Ampel nicht).
        assertEquals(listOf(NodeNotice("worker-2", memoryPressure = true)), staging.pulse.nodeNotices)
        assertEquals(1, staging.pulse.nodesNoticed)
        for (p in listOf(prod.pulse, lab.pulse)) {
            assertEquals(emptyList<StuckPod>(), p.stuckPods)
            assertEquals(0, p.podsStuck)
            assertEquals(emptyList<NodeNotice>(), p.nodeNotices)
        }

        assertEquals(PulseStatus.GREEN, lab.pulse.status)
        assertEquals("docker-lab: worker-5 tritt bei", 4 to 5, lab.pulse.nodesReady to lab.pulse.nodesTotal)
        assertEquals(listOf("worker-5"), lab.pulse.notReadyNodes.map { it.name })
        assertEquals(1, lab.pulse.nodesJoining)
        assertEquals(96, lab.pulse.podsRunning)
        assertEquals(now.minusSeconds(8), lab.receivedAt)
    }

    /** Staging zeigt einen hängenden Rollout (wie iOS): Deployment `web`, neue Pods werden nicht bereit (1 von 3). */
    @Test
    fun stagingShowsAStuckRollout() {
        val (prod, staging, lab) = DemoScenario.initial(now).take(3).map { live(it).pulse }
        assertEquals(
            listOf(StuckRollout("shop", "web", "Deployment", RolloutReason.NOT_READY, ready = 1, updated = 3, desired = 3, restarts = 0, since = now.minusSeconds(60L * 15))),
            staging.stuckRollouts,
        )
        assertEquals(1, staging.rolloutsStuck)
        for (p in listOf(prod, lab, DemoScenario.stagingGreen(now))) {
            assertEquals(emptyList<StuckRollout>(), p.stuckRollouts)
            assertEquals(0, p.rolloutsStuck)
        }
    }

    /**
     * Zertifikate in der Demo (wie iOS): Staging mit kubelet node-3 in 5 Tagen, apiserver 10.0.0.10:6443 in 24 Tagen
     * und cluster-ca in 9 Jahren (jeweils eine Stunde Spielraum, damit abgerundet 5/24/9 dasteht); Kubelet-Zustand OK.
     * Alle anderen: geprüft, ohne Zertifikat in der Liste.
     */
    @Test
    fun stagingShowsCertificates() {
        val (prod, staging, lab) = DemoScenario.initial(now).take(3).map { live(it).pulse }
        val certs = staging.certs!!
        assertEquals(now.minusSeconds(120), certs.checkedTime)
        assertEquals(KubeletCerts.Ok, certs.kubelet)
        assertEquals(3, certs.total)
        assertEquals(
            listOf("kubelet" to "node-3", "apiserver" to "10.0.0.10:6443", "cluster-ca" to "cluster-ca"),
            certs.certificates.map { it.kind to it.name },
        )
        assertEquals(listOf(5L, 24L, 9L * 365), certs.certificates.map { Duration.between(now, it.notAfter).toDays() })
        assertEquals(listOf(CertTone.CRITICAL, CertTone.WARNING, CertTone.NEUTRAL), certs.certificates.map { it.tone(now) })
        assertEquals(CertCheck.Badge(2, CertTone.CRITICAL), certs.badge(now))
        assertTrue(certs.certificates.none { certs.isLastReadStale(it) })
        for (p in listOf(prod, lab, DemoScenario.productionGreen(now), DemoScenario.labGreen(now))) {
            val c = p.certs!!
            assertEquals(now.minusSeconds(120), c.checkedTime)
            assertEquals(emptyList<CertEntry>(), c.certificates)
            assertEquals(0, c.total)
            assertNull(c.badge(now))
        }
        assertEquals(certs.certificates.map { it.name }, DemoScenario.stagingGreen(now).certs!!.certificates.map { it.name })
    }

    /** Nach „Staging → grün“ ist nichts mehr übrig: keine hängenden Pods, kein Hinweis. */
    @Test
    fun stagingGreenHasNoProblems() {
        val p = DemoScenario.stagingGreen(now)
        assertEquals(0 to 0, p.podsCrashing to p.podsStuck)
        assertTrue(p.crashingPods.isEmpty() && p.stuckPods.isEmpty() && p.nodeNotices.isEmpty())
    }

    /** Die drei Tachos eines Pulses: CPU, RAM, Pods. */
    private fun shares(p: PulseSnapshot): List<Share> = p.resources!!.let { listOf(it.cpuShare(), it.memoryShare(), it.podShare()) }

    /**
     * Auslastung in der Demo: jeder Cluster hat Zahlen für jeden Node, die Summe der Nodes ist der Cluster,
     * und sie bleiben, wenn ein Cluster die Farbe wechselt.
     */
    @Test
    fun everyDemoClusterHasResources() {
        val (prod, staging, lab) = DemoScenario.initial(now).take(3).map { live(it).pulse }
        for (p in listOf(prod, staging, lab, DemoScenario.productionGreen(now), DemoScenario.stagingGreen(now), DemoScenario.labGreen(now))) {
            val r = p.resources
            assertTrue("Auslastung fehlt", r != null)
            r!!
            val nodes = p.nodeResources
            assertEquals(p.nodesTotal, nodes.size)
            assertEquals(nodes.size, nodes.map { it.name }.toSet().size)
            assertEquals(r.cpuCapacityMilli, nodes.sumOf { it.resources.cpuCapacityMilli })
            assertEquals(r.cpuRequestedMilli, nodes.sumOf { it.resources.cpuRequestedMilli })
            assertEquals(r.memoryCapacityBytes, nodes.sumOf { it.resources.memoryCapacityBytes })
            assertEquals(r.memoryRequestedBytes, nodes.sumOf { it.resources.memoryRequestedBytes })
            assertEquals(r.pods, nodes.sumOf { it.resources.pods })
            assertEquals(r.podsCapacity, nodes.sumOf { it.resources.podsCapacity })
            assertEquals(p.podsRunning, r.pods)
            // Der am stärksten ausgelastete Node zuerst (höchster Anteil aus Verbrauch und Reservierung).
            val loads = nodes.map { n -> listOf(n.resources.cpuShare(), n.resources.memoryShare()).maxOf { maxOf(it.percent!!, it.requestedPercent!!) } }
            assertEquals(loads.sortedDescending(), loads)
        }
    }

    /** Staging misst den Verbrauch; worker-2 (Hinweis „Speicher knapp“) steht vorn und ist beim Speicher über 90 %. */
    @Test
    fun stagingShowsUsageWithOneLoadedNode() {
        val staging = DemoScenario.stagingYellow(now)
        assertEquals(listOf(Share(47, true, 65), Share(72, true, 73), Share(64, true)), shares(staging))
        val first = staging.nodeResources.first()
        assertEquals("worker-2", first.name)
        assertEquals(Share(65, true, 80), first.resources.cpuShare())
        assertEquals(Share(91, true, 85), first.resources.memoryShare())
        assertEquals(Light.RED, first.resources.memoryShare().light)
        assertEquals(staging.resources to staging.nodeResources, DemoScenario.stagingGreen(now).let { it.resources to it.nodeResources })
    }

    /** Produktion: solange worker-4 nicht bereit ist, gibt es von ihm keine Messwerte; danach wieder von allen. */
    @Test
    fun productionMeasuresAllNodesButTheOneNotReady() {
        val red = DemoScenario.productionRed(now)
        val green = DemoScenario.productionGreen(now)
        assertEquals(listOf(Share(43, true, 62), Share(52, true, 67), Share(74, true)), shares(red))
        assertEquals(listOf(Share(49, true, 62), Share(60, true, 67), Share(74, true)), shares(green))
        val unmeasured = red.nodeResources.filter { !it.resources.cpuShare().measured || !it.resources.memoryShare().measured }
        assertEquals(listOf("worker-4"), unmeasured.map { it.name })
        assertTrue(green.nodeResources.all { it.resources.cpuShare().measured && it.resources.memoryShare().measured })
    }

    /** docker-lab hat keinen Metrics-Server: die Tachos zeigen die Reservierung. */
    @Test
    fun labHasNoMetrics() {
        val lab = DemoScenario.labGreen(now)
        assertEquals(listOf(Share(40, false, 40), Share(38, false, 38), Share(17, true)), shares(lab))
        assertTrue(lab.nodeResources.none { it.resources.cpuShare().measured || it.resources.memoryShare().measured })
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
            assertEquals("Schritt ${n + 1}", e, Triple(l["Production"], l["Staging"], l["docker-lab"]))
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
        for (name in listOf("Production", "Staging", "docker-lab")) {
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
        for (c in d.clusters.value.take(3)) assertEquals(c.config.name, clock.instant(), live(c).receivedAt)
    }

    @Test
    fun stepsEvery75SecondsAndRefreshesEvery5() = runTest {
        val clock = virtualClock(now)
        val d = driver(clock)
        val start = lights(d.clusters.value, now)
        d.start()
        assertTrue(d.isRunning)
        runCurrent()
        assertTrue("Start frischt auf", d.clusters.value.take(3).all { live(it).receivedAt == now })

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
        assertEquals(Light.RED, l["Production"])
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

    /** Ein Beispiel-Fund in Produktion (wie iOS): CVE-2025-1767, hoch, kubelet 1.31.2 auf 6 Nodes, behoben in 1.31.6. */
    @Test
    fun productionShowsOneVulnerabilityWithoutChangingTheLight() {
        val clusters = DemoScenario.initial(now)
        val prod = live(clusters[0]).pulse.cve
        assertEquals(io.github.marcobockelbrink.kubepulse.core.CveState.OK, prod.state)
        assertEquals(now.minus(Duration.ofHours(2)), prod.listTime)
        assertEquals(1, prod.total)
        val v = prod.vulnerabilities.single()
        assertEquals("CVE-2025-1767", v.id)
        assertEquals("kubelet", v.component)
        assertEquals(io.github.marcobockelbrink.kubepulse.core.CveLevel.HIGH, v.level)
        assertEquals(listOf(io.github.marcobockelbrink.kubepulse.core.VersionCount("1.31.2", 6)), v.current)
        assertEquals(listOf("1.31.6"), v.fixed)
        assertEquals("https://www.cve.org/CVERecord?id=CVE-2025-1767", v.url)
        assertFalse(v.managed)
        // Die anderen: Prüfung läuft, nichts offen; die Ampel bleibt, wie sie war.
        for (c in clusters.subList(1, 3)) {
            val cve = live(c).pulse.cve
            assertEquals(io.github.marcobockelbrink.kubepulse.core.CveState.OK, cve.state)
            assertEquals(0, cve.total)
        }
        assertEquals(Light.RED, lights(clusters, now)["Production"])
        assertEquals(1, DemoScenario.productionGreen(now).cve.total)
        assertEquals(Light.GREEN, light(ClusterState.Live(DemoScenario.productionGreen(now), now), now))
    }

    // Der erfundene Verlauf (wie iOS `DemoScenario.events`): drei Cluster, Knoten-Ereignisse eingeschlossen.

    private val demoNow: Instant = Instant.parse("2026-12-12T12:00:00Z")
    private val demoIds = List(3) { java.util.UUID.randomUUID() }

    @Test
    fun demoHasNodeEvents() {
        val events = DemoScenario.events(demoIds, demoNow)
        val (prod, staging, lab) = demoIds
        assertEquals(16, events.size)
        assertEquals("neueste zuerst", events.sortedByDescending { it.time }.map { it.time }, events.map { it.time })
        fun of(kind: LogKind) = events.filter { it.kind == kind }
        assertEquals(listOf(lab to "worker-5"), of(LogKind.NODE_JOINED).map { it.clusterId to it.reasons.single() })
        assertEquals(listOf(prod to "worker-7"), of(LogKind.NODE_REMOVED_AUTOSCALER).map { it.clusterId to it.reasons.single() })
        assertEquals(listOf(staging to "worker-3"), of(LogKind.NODE_LOST).map { it.clusterId to it.reasons.single() })
        assertEquals(demoIds.toSet(), events.map { it.clusterId }.toSet())
        assertEquals(2, of(LogKind.AGENT_HISTORY_START).size)
        assertEquals(events.size, events.map { it.clusterId to it.id }.toSet().size)
    }

    @Test
    fun demoColorChangesAndAppEventsMatchIos() {
        val events = DemoScenario.events(demoIds, demoNow).associateBy { it.id + "@" + demoIds.indexOf(it.clusterId) }
        val d1 = events.getValue("d1@0")
        assertEquals(demoNow.minusSeconds(180), d1.time)
        assertEquals(Light.GREEN to Light.RED, d1.from to d1.to)
        assertEquals(listOf("worker-4"), d1.reasons)
        // Staging gelb: die zwei schlimmsten crashenden Pods, der am längsten hängende, der Rest als Zähler.
        val d2 = events.getValue("d2@1")
        assertEquals(Light.GREEN to Light.YELLOW, d2.from to d2.to)
        assertEquals(
            listOf("payments/api-7f9c4d8b6-x2kqp (14×)", "monitoring/metrics-exporter-5b7d9-1 (13×)", "payments/worker-6c8d5f7b9-hq4zt [ImagePullBackOff]", "+24"),
            d2.reasons,
        )
        assertEquals(demoNow.minusSeconds(22 * 60), d2.time)
        assertEquals(Light.RED to Light.GREEN, events.getValue("d3@0").let { it.from to it.to })
        assertEquals(LogKind.HISTORY_GAP, events.getValue("g1@0").kind)
        assertEquals(demoNow.minusSeconds(3 * 86_400 + 1), events.getValue("a5@0").time)
        assertEquals(demoNow.minusSeconds(2 * 86_400), events.getValue("agent-history-start@0").time)
        assertEquals(demoNow.minusSeconds(60 * 3600), events.getValue("agent-history-start@1").time)
        assertEquals(emptyList<io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry>(), DemoScenario.events(demoIds.take(2), demoNow))
    }

    /** Der Beispiel-Fund in „Produktion“ betrifft die Version, die der Abschnitt „Cluster“ nennt (wie iOS). */
    @Test
    fun findingMatchesTheVersion() {
        val p = DemoScenario.productionGreen(Instant.parse("2026-12-23T12:00:00Z"))
        val affected = p.cve.vulnerabilities.first().current.first()
        assertEquals(listOf("v${affected.version}" to p.nodesTotal), p.clusterInfo!!.kubelets.map { it.version to it.nodes })
    }
}
