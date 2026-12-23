package io.github.marcobockelbrink.kubepulse.core

import java.time.Duration
import java.time.Instant

/** Der neueste Patch der laufenden Kubernetes-Version. */
sealed interface PatchState {
    data object Current : PatchState
    data class Newer(val version: String) : PatchState
}

/**
 * Was im Cluster läuft (`Pulse.cluster_info`, wie iOS `ClusterInfo`), gesäubert und gekappt (siehe `PulseMapper`): Version
 * des API-Servers, Versionen und Betriebssysteme der Nodes, dazu neuerer Patch und Ende des Supports, soweit der Agent
 * sie kennt. Ändert die Ampel nie.
 *
 * @property apiServer `null`, wenn der Agent die Version nicht lesen konnte.
 * @property kubelets höchstens [MAX_SHOWN], häufigste zuerst; [hiddenKubelets] stehen nicht in der Liste (ebenso [systems]).
 * @property supportEnds letzter Tag mit Support (Mitternacht UTC).
 * @property managed Version eines Anbieters (GKE, EKS, k3s …) mit eigenen Patches und Fristen.
 * @property listTime Stand der Liste, aus der Patch und Support stammen.
 */
data class ClusterInfo(
    val apiServer: String?,
    val kubelets: List<VersionCount> = emptyList(),
    val hiddenKubelets: Int = 0,
    val systems: List<VersionCount> = emptyList(),
    val hiddenSystems: Int = 0,
    val newerPatch: String? = null,
    val supportEnds: Instant? = null,
    val managed: Boolean = false,
    val listTime: Instant? = null,
) {
    /**
     * `null`, wenn der Agent nichts dazu sagen kann (keine Liste, Anbieter-Version) oder die Liste zu alt ist, um
     * „aktuell“ zu versprechen.
     */
    fun patch(now: Instant): PatchState? = when {
        apiServer == null || supportEnds == null || managed -> null
        newerPatch != null -> PatchState.Newer(newerPatch)
        listTime == null || Duration.between(listTime, now) > MAX_LIST_AGE || Duration.between(now, listTime) > MAX_LIST_FUTURE -> null
        else -> PatchState.Current
    }

    /** Der letzte Tag zählt noch ganz als unterstützt. */
    fun supportEnded(now: Instant): Boolean = supportEnds != null && !now.isBefore(supportEnds.plus(DAY))

    /** Gelb ab 60 Tagen vor dem Ende, danach rot. Bei Anbieter-Versionen neutral: Dort gelten eigene Fristen. */
    fun supportTone(now: Instant): CertTone = when {
        supportEnds == null || managed -> CertTone.NEUTRAL
        supportEnded(now) -> CertTone.CRITICAL
        Duration.between(now, supportEnds) <= WARN_BEFORE -> CertTone.WARNING
        else -> CertTone.NEUTRAL
    }

    companion object {
        /** So viele Versionen je Zeile zeigt die App, der Rest steht als „+N weitere“ da. */
        const val MAX_SHOWN = 5
        private val DAY: Duration = Duration.ofDays(1)
        private val WARN_BEFORE: Duration = Duration.ofDays(60)

        /** Patches erscheinen etwa jeden Monat. */
        private val MAX_LIST_AGE: Duration = Duration.ofDays(14)

        /** So weit darf die Uhr des Relays vorgehen. */
        private val MAX_LIST_FUTURE: Duration = Duration.ofHours(1)
    }
}
