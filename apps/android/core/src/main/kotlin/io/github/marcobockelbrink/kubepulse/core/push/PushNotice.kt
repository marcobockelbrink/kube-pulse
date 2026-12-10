package io.github.marcobockelbrink.kubepulse.core.push

enum class PushStatus(val wire: String) {
    RED("red"), YELLOW("yellow"), GREEN("green");

    companion object {
        fun parse(s: String?): PushStatus? = entries.firstOrNull { it.wire == s }
    }
}

/**
 * Inhalt einer FCM-Datennachricht: `cid` (cluster_id), `st` (Status), `d` (verschlüsselte Details,
 * optional). Der Clustername steht nie darin; er kommt nur aus dem lokalen Speicher.
 */
data class PushNotice(val clusterId: String, val status: PushStatus, val details: String?) {
    companion object {
        private val CLUSTER_ID = Regex("[0-9a-f]{32}")

        /** `null`, wenn `cid` keine cluster_id oder `st` kein bekannter Status ist. */
        fun from(data: Map<String, String>): PushNotice? {
            val cid = data["cid"]?.takeIf { CLUSTER_ID.matches(it) } ?: return null
            val st = PushStatus.parse(data["st"]) ?: return null
            return PushNotice(cid, st, data["d"]?.takeIf { it.isNotEmpty() })
        }
    }
}
