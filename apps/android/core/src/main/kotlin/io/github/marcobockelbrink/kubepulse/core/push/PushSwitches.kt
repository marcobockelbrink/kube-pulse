package io.github.marcobockelbrink.kubepulse.core.push

/**
 * Schwelle je Cluster für Mitteilungen zu Sicherheitslücken (`notice_min.cve` beim Relay). [OFF]: keine
 * Mitteilungen (das Feld fehlt in der Anmeldung).
 */
enum class CveThreshold(val wire: String) {
    OFF(""), MEDIUM("medium"), HIGH("high"), CRITICAL("critical");

    companion object {
        /** Gespeicherter Wert; unbekannt oder fehlend gilt als aus. */
        fun parse(s: String?): CveThreshold = entries.firstOrNull { it != OFF && it.wire == s } ?: OFF
    }
}

/**
 * Schwelle je Cluster für Mitteilungen zu ablaufenden Zertifikaten (`notice_min.cert` beim Relay). [OFF]: keine
 * Mitteilungen (das Feld fehlt in der Anmeldung). [D30]: alle Stufen (30, 7, 1 Tag, abgelaufen), [D7]: erst ab 7 Tagen.
 */
enum class CertThreshold(val wire: String) {
    OFF(""), D30("d30"), D7("d7");

    companion object {
        /** Gespeicherter Wert; unbekannt oder fehlend gilt als aus. */
        fun parse(s: String?): CertThreshold = entries.firstOrNull { it != OFF && it.wire == s } ?: OFF
    }
}

/**
 * Schalter je Cluster für Mitteilungen zu verschwundenen Nodes (`notice_min.node` beim Relay): an ([LOST]) oder aus.
 * [OFF]: das Feld fehlt in der Anmeldung.
 */
enum class NodeThreshold(val wire: String) {
    OFF(""), LOST("lost");

    companion object {
        /** Gespeicherter Wert; unbekannt oder fehlend gilt als aus. */
        fun parse(s: String?): NodeThreshold = entries.firstOrNull { it != OFF && it.wire == s } ?: OFF
    }
}

/**
 * Schalter je Cluster für Mitteilungen zum Support-Ende der Kubernetes-Version (`notice_min.support` beim Relay): an
 * ([DUE]) oder aus. [OFF]: das Feld fehlt in der Anmeldung.
 */
enum class SupportThreshold(val wire: String) {
    OFF(""), DUE("due");

    companion object {
        /** Gespeicherter Wert; unbekannt oder fehlend gilt als aus. */
        fun parse(s: String?): SupportThreshold = entries.firstOrNull { it != OFF && it.wire == s } ?: OFF
    }
}

/**
 * Die Schalter je Cluster (Rot, Gelb, Wieder grün, Details mitsenden, Nicht erreichbar) und die Schwellen für
 * Sicherheitslücken und Zertifikate. [unreachable] meldet einen Cluster, der sich 20 Minuten nicht meldet oder nach der
 * Schlafzeit nicht aufwacht; [cveMin] meldet neue und behobene CVEs ab dieser Stufe.
 */
data class PushSwitches(
    val red: Boolean,
    val yellow: Boolean,
    val green: Boolean,
    val details: Boolean,
    val unreachable: Boolean = false,
    val cveMin: CveThreshold = CveThreshold.OFF,
    val certMin: CertThreshold = CertThreshold.OFF,
    val nodeMin: NodeThreshold = NodeThreshold.OFF,
    val supportMin: SupportThreshold = SupportThreshold.OFF,
) {
    /** Mindestens ein Schalter an, der einen Push auslöst (Details allein tun nichts). */
    val anyOn: Boolean get() = unreachable || hasDetails

    /** Ein Schalter an, zu dem es Details gibt (alle außer „Nicht erreichbar“). */
    val hasDetails: Boolean
        get() = red || yellow || green || cveMin != CveThreshold.OFF || certMin != CertThreshold.OFF ||
            nodeMin != NodeThreshold.OFF || supportMin != SupportThreshold.OFF

    companion object {
        /** Voreinstellung für neu hinzugefügte Cluster: Rot, „Nicht erreichbar“, Sicherheitslücken ab hoch, Zertifikate ab 30 Tagen, verschwundene Nodes und Support-Ende. */
        val DEFAULT_NEW = PushSwitches(
            red = true, yellow = false, green = false, details = false, unreachable = true,
            cveMin = CveThreshold.HIGH, certMin = CertThreshold.D30, nodeMin = NodeThreshold.LOST,
            supportMin = SupportThreshold.DUE,
        )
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
