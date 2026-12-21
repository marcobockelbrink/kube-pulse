package io.github.marcobockelbrink.kubepulse.core.push

enum class PushStatus(val wire: String) {
    RED("red"), YELLOW("yellow"), GREEN("green"),

    /** Der Cluster meldet sich nicht (20 Minuten), ist nach der Schlafzeit nicht aufgewacht, meldet wieder. */
    UNREACHABLE("unreachable"), NOT_AWAKE("not_awake"), REACHABLE("reachable"),

    /** Hinweise (Art in `k`, z. B. `cve`): neue offene Funde bzw. behobene. */
    NOTICE_NEW("notice_new"), NOTICE_RESOLVED("notice_resolved"),
    UNKNOWN("");

    /** Ein Hinweis statt einer Statusmeldung (eigener Text, eigene Benachrichtigung je Art). */
    val isNotice: Boolean get() = this == NOTICE_NEW || this == NOTICE_RESOLVED

    /** Eine der drei Mitteilungen, die am Schalter „Nicht erreichbar“ hängen (ohne Details). */
    val isSilence: Boolean get() = this == UNREACHABLE || this == NOT_AWAKE || this == REACHABLE

    companion object {
        fun parse(s: String?): PushStatus = entries.firstOrNull { it != UNKNOWN && it.wire == s } ?: UNKNOWN
    }
}

/**
 * Inhalt einer FCM-Datennachricht: `cid` (cluster_id), `st` (Status), `d` (verschlüsselte Details,
 * optional); bei Hinweisen dazu `k` (Art), `n` (Anzahl als Text) und `lvl` (höchste Stufe). Der Clustername
 * steht nie darin; er kommt nur aus dem lokalen Speicher.
 *
 * @property kind Art des Hinweises; `null` bei Statusmeldungen oder ungültigem Wert.
 * @property count Anzahl der Funde; 0, wenn sie fehlt oder ungültig ist, höchstens [MAX_COUNT].
 * @property level höchste Stufe (z. B. `critical`); `null`, wenn sie fehlt oder ungültig ist.
 */
data class PushNotice(
    val clusterId: String,
    val status: PushStatus,
    val details: String?,
    val kind: String? = null,
    val count: Int = 0,
    val level: String? = null,
) {
    companion object {
        private val CLUSTER_ID = Regex("[0-9a-f]{32}")

        /** Längster angenommener Detail-Blob (Zeichen), wie `pushproto.MaxDetails`. */
        const val MAX_DETAILS = 2048

        /** Größte angezeigte Anzahl (`n`). */
        const val MAX_COUNT = 9999

        /** Art und Stufe: Kleinbuchstaben, Ziffern und `_`, 1 bis 32 Zeichen (Stufen wie `d30`). */
        private val WORD = Regex("[a-z0-9_]{1,32}")

        /** `null`, wenn `cid` keine cluster_id ist. Unbekannter `st` → [PushStatus.UNKNOWN] (allgemeiner Text). */
        fun from(data: Map<String, String>): PushNotice? {
            val cid = data["cid"]?.takeIf { CLUSTER_ID.matches(it) } ?: return null
            val st = PushStatus.parse(data["st"])
            return PushNotice(
                cid, st, data["d"]?.takeIf { it.isNotEmpty() && it.length <= MAX_DETAILS },
                kind = data["k"]?.takeIf { WORD.matches(it) },
                count = count(data["n"]),
                level = data["lvl"]?.takeIf { WORD.matches(it) },
            )
        }

        /** `n` als Text; ungültig oder negativ → 0, gekappt auf [MAX_COUNT]. */
        private fun count(s: String?): Int {
            if (s == null || s.length > 12) return 0
            return (s.toLongOrNull() ?: 0L).coerceIn(0L, MAX_COUNT.toLong()).toInt()
        }
    }
}
