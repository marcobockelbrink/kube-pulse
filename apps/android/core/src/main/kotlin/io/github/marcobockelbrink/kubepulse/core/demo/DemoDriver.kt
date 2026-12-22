package io.github.marcobockelbrink.kubepulse.core.demo

import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import java.time.Clock
import java.time.Instant
import kotlin.time.Duration
import kotlin.time.Duration.Companion.seconds

/**
 * Spielt das Demo-Drehbuch ab (wie `DemoDriver.swift`): alle `stepEvery` ein Wechsel (genau ein
 * Cluster), alle `freshEvery` frische Empfangszeiten, damit nichts als veraltet gilt. Startet mit
 * [DemoScenario.initial]; berührt nur den eigenen Zustand.
 */
class DemoDriver(
    private val scope: CoroutineScope,
    private val clock: Clock,
    /** Start-Cluster; ohne Angabe das Drehbuch. */
    initial: List<DemoCluster> = DemoScenario.initial(clock.instant()),
    /** `false` (Vorschau für Bildschirmfotos): nur frische Empfangszeiten, keine Wechsel des Drehbuchs. */
    private val scripted: Boolean = true,
) {
    /** Schritte ab dem Startzustand (danach von vorn). */
    enum class Step { STAGING_GREEN, PRODUCTION_GREEN, LAB_LOST, LAB_BACK, STAGING_YELLOW, PRODUCTION_RED }

    private val mutableClusters = MutableStateFlow(initial)

    /** Produktion, Staging, docker-lab (in dieser Reihenfolge). */
    val clusters: StateFlow<List<DemoCluster>> = mutableClusters.asStateFlow()

    private val lock = Any()
    private var next = 0
    private var jobs: List<Job> = emptyList()

    /** Erhöht bei jedem start()/stop(): ein Takt eines alten Laufs wendet nichts mehr an. */
    private var generation = 0

    val isRunning: Boolean get() = synchronized(lock) { jobs.isNotEmpty() }

    /** Nächster Schritt des Drehbuchs. */
    fun step() {
        val step = synchronized(lock) {
            Step.entries[next].also { next = (next + 1) % Step.entries.size }
        }
        val t = clock.instant()
        when (step) {
            Step.STAGING_GREEN -> set(STAGING, live(DemoScenario.stagingGreen(t), t))
            Step.PRODUCTION_GREEN -> set(PRODUCTION, live(DemoScenario.productionGreen(t), t))
            // Wie im echten Modell: Verbindung weg = kein Puls, grau.
            Step.LAB_LOST -> set(LAB, ClusterState.NoConnection)
            Step.LAB_BACK -> set(LAB, live(DemoScenario.labGreen(t), t))
            Step.STAGING_YELLOW -> set(STAGING, live(DemoScenario.stagingYellow(t), t))
            Step.PRODUCTION_RED -> set(PRODUCTION, live(DemoScenario.productionRed(t), t))
        }
    }

    /** Setzt die Empfangszeit aller Cluster mit Puls auf jetzt. */
    fun refreshTimestamps() {
        val t = clock.instant()
        mutableClusters.update { list ->
            list.map { c -> (c.state as? ClusterState.Live)?.let { c.copy(state = it.copy(receivedAt = t)) } ?: c }
        }
    }

    /** Startet den Takt (ein zweiter Start ersetzt den ersten, nie zwei Takte). */
    fun start(stepEvery: Duration = 75.seconds, freshEvery: Duration = 5.seconds) {
        // Abbrechen und Zuweisen in einem Schritt: gleichzeitige Starts hinterlassen nie zwei Takte.
        synchronized(lock) {
            cancelLocked()
            val gen = generation
            refreshTimestamps()
            jobs = listOfNotNull(
                if (scripted) repeating(stepEvery, gen) { step() } else null,
                repeating(freshEvery, gen) { refreshTimestamps() },
            )
        }
    }

    fun stop() {
        synchronized(lock) { cancelLocked() }
    }

    private fun cancelLocked() {
        jobs.forEach { it.cancel() }
        jobs = emptyList()
        generation++
    }

    private fun repeating(every: Duration, gen: Int, action: () -> Unit): Job = scope.launch {
        while (isActive) {
            delay(every)
            // Nur der aktuelle Lauf: nach stop() oder neuem start() kein Schritt mehr.
            synchronized(lock) {
                if (gen != generation) return@launch
                action()
            }
        }
    }

    private fun live(pulse: PulseSnapshot, at: Instant) = ClusterState.Live(pulse, at)

    private fun set(index: Int, state: ClusterState) {
        mutableClusters.update { list -> list.mapIndexed { i, c -> if (i == index) c.copy(state = state) else c } }
    }

    private companion object {
        const val PRODUCTION = 0
        const val STAGING = 1
        const val LAB = 2
    }
}
