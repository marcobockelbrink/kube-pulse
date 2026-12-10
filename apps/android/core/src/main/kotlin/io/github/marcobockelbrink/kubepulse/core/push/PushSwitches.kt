package io.github.marcobockelbrink.kubepulse.core.push

/** Die vier Schalter je Cluster (Rot, Gelb, Zurück auf Grün, Details mitsenden). */
data class PushSwitches(val red: Boolean, val yellow: Boolean, val green: Boolean, val details: Boolean) {
    /** Mindestens ein Statuswechsel löst einen Push aus (Details allein tun nichts). */
    val anyOn: Boolean get() = red || yellow || green

    companion object {
        /** Voreinstellung für neu hinzugefügte Cluster: nur Rot an. */
        val DEFAULT_NEW = PushSwitches(red = true, yellow = false, green = false, details = false)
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
