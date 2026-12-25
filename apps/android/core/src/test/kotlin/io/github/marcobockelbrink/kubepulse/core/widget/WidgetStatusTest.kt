package io.github.marcobockelbrink.kubepulse.core.widget

import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule
import io.github.marcobockelbrink.kubepulse.core.push.SleepWindow
import io.github.marcobockelbrink.kubepulse.core.push.WeekTime
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant
import java.util.UUID

/** Was ein Widget zeigt (abgesprochen am 23.12.2026); dieselben Fälle wie iOS `WidgetStatusTests`. */
class WidgetStatusTest {
    private val now = Instant.ofEpochSecond(1_766_500_000)
    private fun ago(min: Long) = now.minusSeconds(min * 60)

    private fun cluster(name: String, app: Pair<WidgetLight, Instant>? = null, relay: Pair<ClusterRelayState, Instant>? = null) =
        WidgetCluster(UUID.randomUUID(), name, app?.let { WidgetReading(it.first, it.second) }, relay?.let { WidgetRelayReading(it.first, it.second) })

    private fun relay(s: Light?, report: Long, off: Instant? = null, sleep: SleepSchedule? = null, updating: Boolean = false) =
        ClusterRelayState(sleep, ago(report), off, s, updating)

    private val always = SleepSchedule("UTC", listOf(SleepWindow(WeekTime(1, "00:00"), WeekTime(7, "23:59"))))

    @Test fun `die jüngere Ablesung gilt`() {
        val c = cluster("a", WidgetLight.GREEN to ago(10), relay(Light.RED, 2) to ago(1))
        assertEquals(WidgetStatus(WidgetLight.RED, ago(1)), c.status(now))
        val d = cluster("a", WidgetLight.YELLOW to ago(1), relay(Light.GREEN, 12) to ago(10))
        assertEquals(WidgetStatus(WidgetLight.YELLOW, ago(1)), d.status(now))
    }

    @Test fun `alter Stand wird grau und bleibt nie grün`() {
        val c = cluster("a", WidgetLight.GREEN to ago(59))
        assertEquals(WidgetLight.GREEN, c.status(now).light)
        assertEquals(WidgetStatus(WidgetLight.STALE, ago(59)), c.status(now.plusSeconds(61)))
        assertEquals(WidgetStatus(WidgetLight.STALE, null), cluster("a").status(now))
        assertEquals(WidgetLight.STALE, cluster("a", WidgetLight.GREEN to now.plusSeconds(60)).status(now).light)
    }

    @Test fun `Relay ohne Farbe lässt die Ablesung der App stehen`() {
        val c = cluster("a", WidgetLight.YELLOW to ago(10), relay(null, 3) to ago(1))
        assertEquals(WidgetStatus(WidgetLight.YELLOW, ago(10)), c.status(now))
    }

    @Test fun `stiller oder abgemeldeter Cluster ist nicht erreichbar`() {
        assertEquals(WidgetLight.UNREACHABLE, cluster("a", WidgetLight.GREEN to ago(30), relay(null, 31) to ago(1)).status(now).light)
        assertEquals(WidgetLight.UNREACHABLE, cluster("a", WidgetLight.GREEN to ago(30), relay(null, 31, ago(5)) to ago(1)).status(now).light)
    }

    @Test fun `nur altes Widget behauptet nie nicht erreichbar`() {
        assertEquals(WidgetLight.STALE, cluster("a", relay = relay(Light.GREEN, 95) to ago(90)).status(now).light)
    }

    @Test fun `geplanter Schlaf ist ruhig und zählt nicht in die große Ampel`() {
        val s = cluster("s", WidgetLight.GREEN to ago(300), relay(null, 200, ago(200), always) to ago(90))
        assertEquals(WidgetLight.SLEEPING, s.status(now).light)
        assertEquals(WidgetLight.GREEN, WidgetBoard.of(listOf(s, cluster("g", WidgetLight.GREEN to now)), null, now).worst)
        assertEquals(WidgetLight.SLEEPING, WidgetBoard.of(listOf(s), null, now).worst)
    }

    @Test fun `schlimmster zuerst, dann nach Name`() {
        val all = listOf(
            cluster("grün", WidgetLight.GREEN to now), cluster("b-rot", WidgetLight.RED to now), cluster("gelb", WidgetLight.YELLOW to now),
            cluster("a-rot", WidgetLight.RED to now), cluster("alt"), cluster("blau", WidgetLight.UPDATING to now),
        )
        val b = WidgetBoard.of(all, null, now)
        assertEquals(listOf("a-rot", "b-rot", "gelb", "alt", "blau", "grün"), b.rows.map { it.name })
        assertEquals(WidgetLight.RED to 2, b.counts().first())
    }

    @Test fun `nur gewählte Cluster, entfernte werden nicht ersetzt`() {
        val a = cluster("a", WidgetLight.GREEN to now)
        val b = cluster("b", WidgetLight.RED to now)
        assertEquals(listOf("a"), WidgetBoard.of(listOf(a, b), setOf(a.id), now).rows.map { it.name })
        assertTrue(WidgetBoard.of(listOf(b), setOf(a.id), now).rows.isEmpty())
        assertNull(WidgetBoard.of(listOf(b), setOf(a.id), now).worst)
    }

    @Test fun `was nicht passt, wird gezählt`() {
        val b = WidgetBoard.of((1..7).map { cluster("c$it", WidgetLight.GREEN to now) }, null, now)
        assertEquals(3 to 4, b.fitting(4).let { it.rows.size to it.more })
        assertEquals(7 to 0, b.fitting(7).let { it.rows.size to it.more })
    }

    @Test fun `Stand ist der älteste gültige`() {
        val b = listOf(cluster("a", WidgetLight.GREEN to ago(3)), cluster("b", WidgetLight.GREEN to ago(40)), cluster("c", WidgetLight.GREEN to ago(90)))
        assertEquals(ago(40), WidgetBoard.of(b, null, now).stand)
    }

    @Test fun `App schlägt eine ältere Meldung, auch wenn später gelesen wurde`() {
        val c = cluster("a", WidgetLight.RED to ago(5), relay(Light.GREEN, 15) to ago(0))
        assertEquals(WidgetStatus(WidgetLight.RED, ago(5)), c.status(now))
    }

    @Test fun `schlimmere Farbe eines zweiten Agenten wird nicht verdeckt`() {
        val c = cluster("a", WidgetLight.GREEN to ago(5), relay(Light.RED, 6) to ago(0))
        assertEquals(WidgetStatus(WidgetLight.RED, ago(0)), c.status(now))
        // Läuft das Rot ab, wird es grau, nicht wieder das ältere Grün der App.
        val late = cluster("a", WidgetLight.GREEN to ago(5), relay(Light.RED, 15) to ago(4))
        assertEquals(WidgetLight.STALE, late.status(now.plusSeconds(46 * 60)).light)
        // Uhr zurückgestellt: Eine Relay-Ablesung aus der Zukunft verdeckt keine frische der App.
        val future = cluster("a", WidgetLight.GREEN to ago(1), relay(Light.RED, 6) to now.plusSeconds(600))
        assertEquals(WidgetLight.GREEN, future.status(now).light)
        // Die App sah den Cluster nach der Relay-Ablesung: inzwischen erholt.
        assertEquals(WidgetLight.GREEN, cluster("a", WidgetLight.GREEN to ago(1), relay(Light.RED, 9) to ago(8)).status(now).light)
        // Blau verdeckt Gelb (wie in der App), nie Rot.
        assertEquals(WidgetLight.UPDATING, cluster("a", WidgetLight.UPDATING to ago(5), relay(Light.YELLOW, 6) to ago(0)).status(now).light)
        assertEquals(WidgetLight.RED, cluster("a", WidgetLight.UPDATING to ago(5), relay(Light.RED, 6) to ago(0)).status(now).light)
    }

    @Test fun `Update laut Relay ist blau, außer bei Rot`() {
        fun status(s: Light) = cluster("a", relay = relay(s, 2, updating = true) to ago(1)).status(now)
        assertEquals(WidgetStatus(WidgetLight.UPDATING, ago(1)), status(Light.GREEN))
        assertEquals(WidgetStatus(WidgetLight.UPDATING, ago(1)), status(Light.YELLOW))
        assertEquals(WidgetStatus(WidgetLight.RED, ago(1)), status(Light.RED))
    }

    @Test fun `Blau vom Relay ist schlimmer als Grün, milder als Gelb und Rot`() {
        fun light(app: WidgetLight, appAt: Long, s: Light, report: Long, read: Long) =
            cluster("a", app to ago(appAt), relay(s, report, updating = true) to ago(read)).status(now).light
        // Später gelesen: Ein älteres Grün der App verdeckt das Update nicht.
        assertEquals(WidgetLight.UPDATING, light(WidgetLight.GREEN, 5, Light.GREEN, 6, 0))
        assertEquals(WidgetLight.UPDATING, light(WidgetLight.GREEN, 5, Light.YELLOW, 6, 0))
        // Was die App nach der Meldung selbst als Rot oder Gelb sah, verdeckt das Blau nicht.
        assertEquals(WidgetLight.RED, light(WidgetLight.RED, 5, Light.GREEN, 6, 0))
        assertEquals(WidgetLight.RED, light(WidgetLight.RED, 5, Light.YELLOW, 6, 0))
        assertEquals(WidgetLight.YELLOW, light(WidgetLight.YELLOW, 5, Light.GREEN, 6, 0))
        // Rot vom Relay verdeckt auch das Blau der App.
        assertEquals(WidgetLight.RED, light(WidgetLight.UPDATING, 5, Light.RED, 6, 0))
        // Die App sah nach dem Lesen Grün: Update fertig.
        assertEquals(WidgetLight.GREEN, light(WidgetLight.GREEN, 1, Light.GREEN, 9, 8))
        // Jüngere Meldung: Der Relay gilt, auch gegen Rot.
        assertEquals(WidgetLight.UPDATING, light(WidgetLight.RED, 10, Light.GREEN, 2, 1))
    }

    /** Später gelesen, aber nicht schlimmer als das, was die App nach der Meldung selbst sah: Die App gilt. */
    @Test fun `Update vom Relay ändert Gelb und Blau der App nicht`() {
        val yellow = cluster("a", WidgetLight.YELLOW to ago(5), relay(Light.YELLOW, 6, updating = true) to ago(0))
        assertEquals(WidgetStatus(WidgetLight.YELLOW, ago(5)), yellow.status(now))
        val blue = cluster("a", WidgetLight.UPDATING to ago(5), relay(Light.GREEN, 6, updating = true) to ago(0))
        assertEquals(WidgetStatus(WidgetLight.UPDATING, ago(5)), blue.status(now))
    }

    @Test fun `Blau vom Relay läuft zu Grau ab`() {
        val c = cluster("a", relay = relay(Light.GREEN, 19, updating = true) to ago(0))
        assertEquals(WidgetLight.UPDATING, c.status(now.plusSeconds(40 * 60)).light)
        assertEquals(WidgetLight.STALE, c.status(now.plusSeconds(42 * 60)).light)
        // Auch dann nicht wieder das ältere Grün der App.
        val late = cluster("a", WidgetLight.GREEN to ago(5), relay(Light.GREEN, 15, updating = true) to ago(4))
        assertEquals(WidgetLight.STALE, late.status(now.plusSeconds(46 * 60)).light)
    }

    @Test fun `Update ohne Farbe ändert nichts`() {
        val c = cluster("a", WidgetLight.YELLOW to ago(10), relay(null, 3, updating = true) to ago(1))
        assertEquals(WidgetStatus(WidgetLight.YELLOW, ago(10)), c.status(now))
        val silent = cluster("a", WidgetLight.GREEN to ago(30), relay(null, 31, updating = true) to ago(1))
        assertEquals(WidgetLight.UNREACHABLE, silent.status(now).light)
    }

    @Test fun `nach einem Neustart des Relays bleibt das Update`() {
        fun r(s: Light?, updating: Boolean, report: Long, read: Long) = WidgetRelayReading(relay(s, report, updating = updating), ago(read))
        val blue = r(Light.YELLOW, true, 5, 4)
        val kept = r(null, false, 5, 1).keepingColor(blue).state
        assertEquals(Light.YELLOW to true, kept.status to kept.updating)
        // Andere Meldung oder wieder eine Farbe: nichts übernehmen.
        assertFalse(r(null, false, 2, 1).keepingColor(blue).state.updating)
        assertFalse(r(Light.YELLOW, false, 5, 1).keepingColor(blue).state.updating)
    }

    /** Auch die Ablage einer älteren App-Version (ohne das Feld) bleibt lesbar. */
    @Test fun `Update aus der Antwort und der Ablage`() {
        fun u(field: String) = ClusterRelayState.parse("""{"last_report":"2026-12-09T10:00:00Z","status":"green"$field}""")!!
        assertTrue(u(""","updating":true""").updating)
        for (f in listOf("", ""","updating":false""", ""","updating":"true"""", ""","updating":1""")) assertFalse(f, u(f).updating)
        val s = u(""","updating":true""")
        assertEquals(s, ClusterRelayState.parse(s.toJson()))
        assertTrue(s.inPhoneTime(now.minusSeconds(60), now).updating)
        // Ohne Update steht in der Ablage genau das Bisherige.
        assertEquals("""{"last_report":"2026-12-09T10:00:00Z","status":"green"}""", u("").toJson())
    }

    @Test fun `nur Rot und Gelb sind Probleme`() {
        val all = WidgetLight.entries.map { cluster(it.name, it to now) } + cluster("alt")
        assertEquals(2, WidgetBoard.of(all, null, now).problems)
        assertEquals(0, WidgetBoard.of(emptyList(), null, now).problems)
    }

    @Test fun `Farbe gilt eine Stunde ab der Meldung, nicht ab dem Lesen`() {
        val c = cluster("a", relay = relay(Light.GREEN, 19) to ago(0))
        assertEquals(WidgetLight.GREEN, c.status(now.plusSeconds(40 * 60)).light)
        assertEquals(WidgetLight.STALE, c.status(now.plusSeconds(42 * 60)).light)
    }

    @Test fun `Ablesung aus der Zukunft verdeckt kein frisches Rot`() {
        val c = cluster("a", WidgetLight.GREEN to now.plusSeconds(7200), relay(Light.RED, 1) to ago(0))
        assertEquals(WidgetLight.RED, c.status(now).light)
    }

    /** [now] ist Dienstag, 14:26:40 UTC. */
    @Test fun `nach dem Wecken 20 min Schonzeit, dann veraltet statt nicht erreichbar`() {
        fun until(t: String) = SleepSchedule("UTC", listOf(SleepWindow(WeekTime(1, "20:00"), WeekTime(2, t))))
        val before = cluster("a", relay = relay(null, 600, ago(600), until("14:30")) to now)
        assertEquals(WidgetLight.SLEEPING, before.status(now.plusSeconds(20 * 60)).light)
        assertEquals(WidgetLight.STALE, before.status(now.plusSeconds(25 * 60)).light)
        val after = cluster("a", relay = relay(null, 600, ago(600), until("14:20")) to now)
        assertEquals(WidgetLight.SLEEPING, after.status(now).light)
        assertEquals(WidgetLight.STALE, after.status(now.plusSeconds(15 * 60)).light)
    }

    @Test fun `wacher Cluster schläft nach der Weckzeit nicht`() {
        val woke = SleepSchedule("UTC", listOf(SleepWindow(WeekTime(1, "20:00"), WeekTime(2, "14:20"))))
        val c = cluster("a", WidgetLight.RED to ago(3), relay(null, 12, sleep = woke) to now)
        assertEquals(WidgetLight.RED, c.status(now).light)
    }

    @Test fun `Zeiten des Relays zählen in Telefonzeit`() {
        // Telefon geht 10 s nach.
        val raw = ClusterRelayState(null, now.plusSeconds(8), null, Light.RED)
        assertEquals(WidgetLight.RED, cluster("a", relay = raw.inPhoneTime(now.plusSeconds(10), now) to now).status(now).light)
        // Telefon geht 2 min vor: Die App sah vor der Meldung Grün.
        val real = now.minusSeconds(120)
        val red = ClusterRelayState(null, real.minusSeconds(10), null, Light.RED).inPhoneTime(real, now)
        assertEquals(WidgetLight.RED, cluster("a", WidgetLight.GREEN to now.minusSeconds(70), red to now).status(now).light)
        assertEquals(raw, raw.inPhoneTime(null, now))
        assertEquals(raw, raw.inPhoneTime(now.plusSeconds(1), now))
    }

    @Test fun `nach einem Neustart des Relays bleibt Rot`() {
        fun r(l: Light?, report: Long, read: Long) =
            WidgetRelayReading(ClusterRelayState(null, now.plusSeconds(report), null, l), now.plusSeconds(read))
        val red = r(Light.RED, 0, 10)
        assertEquals(Light.RED, r(null, 0, 300).keepingColor(red).state.status)
        assertNull(r(null, 0, 1300).keepingColor(red).state.status) // still geworden
        assertNull(r(null, 100, 300).keepingColor(red).state.status) // andere Meldung
        assertEquals(Light.GREEN, r(Light.GREEN, 100, 300).keepingColor(red).state.status)
    }

    @Test fun `nächster Wechsel ist der Moment, in dem ein Stand veraltet`() {
        val a = cluster("a", WidgetLight.GREEN to ago(40))
        val at = WidgetBoard.nextChange(listOf(a, cluster("b", WidgetLight.GREEN to ago(10))), now)!!
        assertEquals(WidgetLight.STALE, a.status(at).light)
        assertEquals(WidgetLight.GREEN, a.status(at.minusSeconds(1)).light)
        assertNull(WidgetBoard.nextChange(listOf(cluster("c")), now))
    }

    @Test fun `unmögliche Zeiten des Relays zählen wie unlesbare`() {
        for (bad in listOf("+1000000000-12-31T23:59:59Z", "+10000-01-01T00:00:00Z", "1999-12-31T23:59:59Z")) {
            assertNull(bad, ClusterRelayState.parse("""{"last_report":"$bad","status":"red"}"""))
            val s = ClusterRelayState.parse("""{"last_report":"2026-12-09T10:00:00Z","signed_off":"$bad","status":"red"}""")!!
            assertNull(bad, s.signedOff)
            assertEquals(Light.RED, s.status)
        }
    }

    @Test fun `Farbe aus der Antwort des Relays`() {
        fun s(v: String) = ClusterRelayState.parse("""{"last_report":"2026-12-09T10:00:00Z","status":$v}""")!!
        assertEquals(Light.RED, s("\"red\"").status)
        assertEquals(s("\"red\""), ClusterRelayState.parse(s("\"red\"").toJson()))
        assertNull(s("\"purple\"").status)
        assertNull(s("3").status)
    }
}
