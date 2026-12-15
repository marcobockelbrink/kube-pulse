package io.github.marcobockelbrink.kubepulse.core.push

enum class PushStatus(val wire: String) {
    RED("red"), YELLOW("yellow"), GREEN("green"),

    /** Der Cluster meldet sich nicht (20 Minuten), ist nach der Schlafzeit nicht aufgewacht, meldet wieder. */
    UNREACHABLE("unreachable"), NOT_AWAKE("not_awake"), REACHABLE("reachable"),
    UNKNOWN("");

    /** Eine der drei Mitteilungen, die am Schalter „Nicht erreichbar“ hängen (ohne Details). */
    val isSilence: Boolean get() = this == UNREACHABLE || this == NOT_AWAKE || this == REACHABLE

    companion object {
        fun parse(s: String?): PushStatus = entries.firstOrNull { it != UNKNOWN && it.wire == s } ?: UNKNOWN
    }
}

/**
 * Inhalt einer FCM-Datennachricht: `cid` (cluster_id), `st` (Status), `d` (verschlüsselte Details,
 * optional). Der Clustername steht nie darin; er kommt nur aus dem lokalen Speicher.
 */
data class PushNotice(val clusterId: String, val status: PushStatus, val details: String?) {
    companion object {
        private val CLUSTER_ID = Regex("[0-9a-f]{32}")

        /** Längster angenommener Detail-Blob (Zeichen), wie `pushproto.MaxDetails`. */
        const val MAX_DETAILS = 2048

        /** `null`, wenn `cid` keine cluster_id ist. Unbekannter `st` → [PushStatus.UNKNOWN] (allgemeiner Text). */
        fun from(data: Map<String, String>): PushNotice? {
            val cid = data["cid"]?.takeIf { CLUSTER_ID.matches(it) } ?: return null
            val st = PushStatus.parse(data["st"])
            return PushNotice(cid, st, data["d"]?.takeIf { it.isNotEmpty() && it.length <= MAX_DETAILS })
        }
    }
}
