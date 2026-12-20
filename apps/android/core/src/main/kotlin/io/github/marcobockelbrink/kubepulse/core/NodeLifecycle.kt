package io.github.marcobockelbrink.kubepulse.core

/**
 * Zustand eines Nodes, der nicht bereit ist (`kubepulse.v1.NodeState`). Nur [NOT_READY] färbt die Ampel rot;
 * [JOINING] („tritt bei“, neuer Node innerhalb der Anlaufzeit) und [MAINTENANCE] („in Wartung“, gesperrt innerhalb der
 * Wartungsfrist) nicht. Ein Agent ohne das Feld (Wert 0) oder ein unbekannter Wert gilt als [NOT_READY].
 */
enum class NodeState { NOT_READY, JOINING, MAINTENANCE }

/**
 * Anlaufzeit neuer Nodes und Wartungsfrist gesperrter Nodes eines Clusters in ganzen Minuten. Der Agent nimmt
 * Anlaufzeit 2 bis 60 und Wartungsfrist 5 bis 240 an (sonst `INVALID_ARGUMENT`); Standard 10 und 30.
 */
data class NodeGrace(val joinMinutes: Int, val maintenanceMinutes: Int) {
    val isValid: Boolean get() = joinMinutes in JOIN_RANGE && maintenanceMinutes in MAINTENANCE_RANGE

    companion object {
        val JOIN_RANGE = 2..60
        val MAINTENANCE_RANGE = 5..240
        val DEFAULT = NodeGrace(10, 30)
    }
}

/**
 * Einstellungen eines Clusters beim Agenten (`kubepulse.v1.ClusterSettings`).
 *
 * @property version Fortlaufende Version; 0 = Standard, nie gespeichert. Beim Speichern als Basis mitgeschickt.
 * @property editable Das anfragende Gerät darf ändern (nur wer per Anmeldung eingerichtet wurde, nicht per Einladung).
 * @property persisted Beim Relay abgelegt; `false`: gilt nur in dieser Replika bis zum Neustart des Agents (Push aus).
 */
data class ClusterSettings(
    val grace: NodeGrace,
    val version: Long,
    val editable: Boolean,
    val persisted: Boolean,
)
