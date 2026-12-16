package io.github.marcobockelbrink.kubepulse.core

import java.util.UUID

/** Fehler beim Umbenennen eines Clusters. [Duplicate] trägt den kollidierenden Cluster, damit der Hinweis Adresse/ID nennen kann. */
sealed class ClusterRenameException : Exception() {
    /** Leer oder nur Leerzeichen. */
    data object Empty : ClusterRenameException()

    /** Ein anderer Cluster heißt bereits so. */
    data class Duplicate(val cluster: ClusterConfig) : ClusterRenameException()
}

/**
 * Validierung für das Umbenennen eines Clusters (Name gilt pro Gerät; in Push erscheint er automatisch,
 * weil die App die Meldung lokal mit ihrem Namen rendert).
 */
object ClusterRename {
    /**
     * Liefert den getrimmten Namen oder wirft. [id] ist der eigene Cluster (sein aktueller Name ist erlaubt);
     * Duplikate gegen [clusters] werden abgelehnt.
     */
    @JvmStatic
    fun validate(newName: String, clusters: List<ClusterConfig>, id: UUID): String {
        val trimmed = newName.trim()
        if (trimmed.isEmpty()) throw ClusterRenameException.Empty
        clusters.firstOrNull { it.id != id && it.name == trimmed }?.let { throw ClusterRenameException.Duplicate(it) }
        return trimmed
    }
}
