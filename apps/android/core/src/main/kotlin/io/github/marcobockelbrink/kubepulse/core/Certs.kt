package io.github.marcobockelbrink.kubepulse.core

import java.time.Duration
import java.time.Instant

/**
 * Stufe eines Zertifikats nach der Restlaufzeit, aufsteigend (wie die Stufen der Art `cert` beim Relay und iOS
 * `CertLevel`).
 */
enum class CertLevel(val wire: String) {
    D30("d30"), D7("d7"), D1("d1"), EXPIRED("expired");

    companion object {
        private val DAY: Duration = Duration.ofDays(1)
        private val WEEK: Duration = Duration.ofDays(7)
        private val MONTH: Duration = Duration.ofDays(30)

        /** Restlaufzeit `r`: `r <= 0` abgelaufen, `<= 24 h` d1, `<= 7 Tage` d7, `<= 30 Tage` d30; sonst `null` (nichts zu melden). */
        fun forRemaining(r: Duration): CertLevel? = when {
            r <= Duration.ZERO -> EXPIRED
            r <= DAY -> D1
            r <= WEEK -> D7
            r <= MONTH -> D30
            else -> null
        }

        /** `null` bei unbekanntem oder fehlendem Wert. */
        fun parse(s: String?): CertLevel? = entries.firstOrNull { it.wire == s }
    }
}

/** Farbe eines Zertifikats: gelb ab 30 Tagen, rot ab 7 Tagen und abgelaufen, sonst neutral (aufsteigend). */
enum class CertTone {
    NEUTRAL, WARNING, CRITICAL;

    companion object {
        fun of(level: CertLevel?): CertTone = when (level) {
            null -> NEUTRAL
            CertLevel.D30 -> WARNING
            CertLevel.D7, CertLevel.D1, CertLevel.EXPIRED -> CRITICAL
        }
    }
}

/**
 * Ein Zertifikat für die Anzeige, gesäubert: Art und Name des Hauptfundorts, Zahl weiterer Fundorte (wie iOS
 * `CertEntry`).
 */
data class CertEntry(
    val kind: String,
    val name: String,
    val moreLocations: Int,
    val notAfter: Instant,
    val lastRead: Instant?,
) {
    fun remaining(now: Instant): Duration = Duration.between(now, notAfter)

    /** `null`: mehr als 30 Tage. */
    fun level(now: Instant): CertLevel? = CertLevel.forRemaining(remaining(now))

    fun tone(now: Instant): CertTone = CertTone.of(level(now))
}

/** Was der Agent von den Kubelets lesen konnte. */
sealed interface KubeletCerts {
    data object Off : KubeletCerts
    data object NoAccess : KubeletCerts
    data object Ok : KubeletCerts
    data class Partial(val unreachable: Int) : KubeletCerts
}

/**
 * Was der Puls zu Kern-Zertifikaten sagt (`Pulse.certs`, wie iOS `CertList`), gesäubert und gekappt. Ändert die
 * Ampel nie.
 *
 * @property checkedTime `null`: die erste Prüfung steht aus.
 * @property certificates kürzeste Restlaufzeit zuerst (Reihenfolge des Agenten).
 * @property total alle Zertifikate, nie weniger als gelistet.
 * @property kubelet `null`: keine Angabe (älterer Agent).
 */
data class CertCheck(
    val checkedTime: Instant?,
    val certificates: List<CertEntry>,
    val total: Int,
    val kubelet: KubeletCerts?,
) {
    /** Symbol in der Übersicht: Anzahl der Zertifikate ab 30 Tagen und die schlimmste Farbe. */
    data class Badge(val count: Int, val tone: CertTone)

    /** Zertifikate, die nicht in der Liste stehen („+N weitere“). */
    val hidden: Int get() = maxOf(0, total - certificates.size)

    /**
     * Zuletzt gelesen vor mehr als einer Minute vor der Prüfung: Der Eintrag stammt aus einem älteren Lesen (der
     * Fundort war inzwischen nicht lesbar).
     */
    fun isLastReadStale(e: CertEntry): Boolean {
        val checked = checkedTime ?: return false
        val read = e.lastRead ?: return false
        return read.isBefore(checked.minus(LAST_READ_GRACE))
    }

    /** `null`, solange kein Zertifikat in 30 Tagen oder früher abläuft. */
    fun badge(now: Instant): Badge? {
        val due = certificates.filter { it.level(now) != null }
        val worst = due.maxOfOrNull { it.tone(now) } ?: return null
        return Badge(due.size, worst)
    }

    companion object {
        /** Gelesen vor mehr als dieser Zeit vor der Prüfung gilt als „zuletzt gelesen vor …“. */
        val LAST_READ_GRACE: Duration = Duration.ofSeconds(60)
    }
}
