package io.github.marcobockelbrink.kubepulse.core.push

/**
 * Die Schalter je Cluster (Rot, Gelb, Wieder grün, Details mitsenden, Nicht erreichbar). [unreachable] meldet
 * einen Cluster, der sich 20 Minuten nicht meldet oder nach der Schlafzeit nicht aufwacht.
 */
data class PushSwitches(
    val red: Boolean,
    val yellow: Boolean,
    val green: Boolean,
    val details: Boolean,
    val unreachable: Boolean = false,
) {
    /** Mindestens ein Schalter an, der einen Push auslöst (Details allein tun nichts). */
    val anyOn: Boolean get() = red || yellow || green || unreachable

    companion object {
        /** Voreinstellung für neu hinzugefügte Cluster: Rot und „Nicht erreichbar“ an. */
        val DEFAULT_NEW = PushSwitches(red = true, yellow = false, green = false, details = false, unreachable = true)
    }
}

/**
 * Push-Zugang eines Clusters aus dem Einrichtungslink. [subscribeKey] unterschreibt Anmeldungen,
 * [detailKey] entschlüsselt Details. Schlüssel erscheinen nie in [toString].
 */
data class PushClusterConfig(
    val relayUrl: String,
    val clusterId: String,
    val subscribeKey: ByteArray,
    val detailKey: ByteArray,
) {
    override fun toString(): String = "PushClusterConfig(relayUrl=$relayUrl, clusterId=$clusterId, keys=<redacted>)"
    override fun equals(other: Any?): Boolean = other is PushClusterConfig && relayUrl == other.relayUrl &&
        clusterId == other.clusterId && subscribeKey.contentEquals(other.subscribeKey) &&
        detailKey.contentEquals(other.detailKey)
    override fun hashCode(): Int = 31 * (31 * relayUrl.hashCode() + clusterId.hashCode()) + subscribeKey.contentHashCode()
}
