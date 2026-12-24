package io.github.marcobockelbrink.kubepulse.ui

import android.app.Application
import androidx.test.core.app.ApplicationProvider
import io.github.marcobockelbrink.kubepulse.core.ClusterInfo
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.PlatformUpdate
import androidx.compose.ui.graphics.toArgb
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import io.github.marcobockelbrink.kubepulse.core.CrashingPod
import io.github.marcobockelbrink.kubepulse.core.KubeletCerts
import io.github.marcobockelbrink.kubepulse.core.NodeNotice
import io.github.marcobockelbrink.kubepulse.core.NodeResourceUse
import io.github.marcobockelbrink.kubepulse.core.ProblemPod
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.ResourceUse
import io.github.marcobockelbrink.kubepulse.core.StuckPod
import io.github.marcobockelbrink.kubepulse.core.StuckRollout
import io.github.marcobockelbrink.kubepulse.core.RolloutReason
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.VersionCount
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind
import java.util.UUID
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Assert.assertNull
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import java.time.Instant
import java.time.ZoneId
import java.time.ZoneOffset
import java.util.Locale

@RunWith(RobolectricTestRunner::class)
class TextsTest {
    private val res get() = ApplicationProvider.getApplicationContext<Application>().resources
    private val now = Instant.parse("2026-12-10T12:00:00Z")

    /** Frischer Puls: nicht „vor 0 s“, sondern „gerade eben“; ab 5 s die Sekunden. */
    @Test
    fun freshPulseReadsJustNow() {
        assertEquals("just now", age(res, now, now))
        assertEquals("just now", age(res, now.minusSeconds(4), now))
        assertEquals("5 s ago", age(res, now.minusSeconds(5), now))
    }

    private val stuckReasons = listOf(
        "Unschedulable", "ImagePullBackOff", "ErrImagePull", "ErrImageNeverPull", "InvalidImageName",
        "CreateContainerConfigError", "CreateContainerError", "RunContainerError", "ContainerCreating",
    )

    /** Gründe hängender Pods in Alltagssprache; was die App nicht kennt, zeigt sie, wie es kommt. */
    @Test
    fun stuckReasonsAreLocalised() {
        assertEquals(
            listOf(
                "fits on no node", "image cannot be pulled", "image cannot be pulled", "image cannot be pulled", "image cannot be pulled",
                "configuration error", "container does not start", "container does not start",
                "container is not being created (e.g. missing volume)",
            ),
            stuckReasons.map { stuckReason(res, it) },
        )
        assertEquals("PodInitializing", stuckReason(res, "PodInitializing"))
        assertEquals("", stuckReason(res, ""))
    }

    @Test
    @Config(qualifiers = "de")
    fun stuckReasonsInGerman() {
        assertEquals(
            listOf(
                "passt auf keinen Node", "Image nicht ladbar", "Image nicht ladbar", "Image nicht ladbar", "Image nicht ladbar",
                "Konfiguration fehlerhaft", "Container startet nicht", "Container startet nicht",
                "Container wird nicht erstellt (z. B. Volume fehlt)",
            ),
            stuckReasons.map { stuckReason(res, it) },
        )
        assertEquals("PodInitializing", stuckReason(res, "PodInitializing"))
    }

    @Test
    fun nodeNoticesAreNamed() {
        val all = NodeNotice("worker-1", memoryPressure = true, diskPressure = true, pidPressure = true, unschedulable = true)
        assertEquals(listOf("memory pressure", "disk pressure", "PID pressure", "cordoned"), noticeTexts(res, all))
        assertEquals(listOf("cordoned"), noticeTexts(res, NodeNotice("worker-2", unschedulable = true)))
        assertEquals(emptyList<String>(), noticeTexts(res, NodeNotice("worker-3")))
    }

    @Test
    @Config(qualifiers = "de")
    fun nodeNoticesInGerman() {
        val all = NodeNotice("worker-1", memoryPressure = true, diskPressure = true, pidPressure = true, unschedulable = true)
        assertEquals(listOf("Speicher knapp", "Platte knapp", "Prozesse knapp", "gesperrt"), noticeTexts(res, all))
    }

    private fun yellowReason(crashing: Int, stuck: Int): String {
        val pulse = PulseSnapshot(status = PulseStatus.YELLOW, intervalSeconds = 15, podsCrashing = crashing, podsStuck = stuck)
        return ClusterSummary(ClusterState.Live(pulse, now), now).reason(res)
    }

    /** Gelb nur wegen hängender Pods hat einen Grund; ohne hängende Pods (älterer Agent) bleibt der Text wie bisher. */
    @Test
    fun yellowReasonCountsStuckPods() {
        assertEquals("3 pods crashing", yellowReason(crashing = 3, stuck = 0))
        assertEquals("1 pod stuck", yellowReason(crashing = 0, stuck = 1))
        assertEquals("2 pods stuck", yellowReason(crashing = 0, stuck = 2))
        // Beides: erst die crashenden, dann die hängenden (wie iOS).
        assertEquals("3 pods crashing, 1 pod stuck", yellowReason(crashing = 3, stuck = 1))
        assertEquals("25 pods crashing, 2 pods stuck", yellowReason(crashing = 25, stuck = 2))
    }

    @Test
    @Config(qualifiers = "de")
    fun yellowReasonInGerman() {
        assertEquals("3 Pods crashen", yellowReason(crashing = 3, stuck = 0))
        assertEquals("1 Pod hängt", yellowReason(crashing = 0, stuck = 1))
        assertEquals("2 Pods hängen", yellowReason(crashing = 0, stuck = 2))
        assertEquals("3 Pods crashen, 1 Pod hängt", yellowReason(crashing = 3, stuck = 1))
        assertEquals("25 Pods crashen, 2 Pods hängen", yellowReason(crashing = 25, stuck = 2))
    }

    private val stuckPod = StuckPod("a", "b", "Unschedulable", "", "", null)
    private val crashingPod = CrashingPod("a", "c", 3, null)

    /** Zahl kleiner als die Liste (widersprüchliche Daten vom Agenten): es zählt die größere von beiden. */
    @Test
    fun countsAreNeverSmallerThanTheLists() {
        fun reason(pulse: PulseSnapshot) = ClusterSummary(ClusterState.Live(pulse, now), now).reason(res)
        val yellow = PulseSnapshot(status = PulseStatus.YELLOW, intervalSeconds = 15)
        // Nie „0 pods crashing“, solange eine Liste gezeigt wird.
        assertEquals("2 pods stuck", reason(yellow.copy(stuckPods = listOf(stuckPod, stuckPod.copy(name = "d")))))
        assertEquals("1 pod crashing", reason(yellow.copy(crashingPods = listOf(crashingPod))))
        assertEquals(
            "1 pod crashing, 1 pod stuck",
            reason(yellow.copy(crashingPods = listOf(crashingPod), podsCrashing = -4, stuckPods = listOf(stuckPod))),
        )
        // Die größere Zahl des Agenten bleibt.
        assertEquals("7 pods stuck", reason(yellow.copy(stuckPods = listOf(stuckPod), podsStuck = 7)))
    }

    private val berlin = ZoneId.of("Europe/Berlin")

    /** 12:31 Uhr in Berlin am 12.12.2026. */
    private val at = Instant.parse("2026-12-12T11:31:00Z")

    /** Schmale und geschützte Leerzeichen der Zeitformate (vor „PM“) als normale Leerzeichen. */
    private fun plain(text: String) = text.replace('\u202F', ' ').replace('\u00A0', ' ')

    private fun since(at: Instant, now: Instant, locale: Locale, use24Hour: Boolean, zone: ZoneId = berlin) =
        plain(sinceText(res, at, now, TimeStyle(locale, zone, use24Hour))!!)

    /** „seit“ nennt die Uhrzeit, nicht die Dauer; an einem anderen Tag als heute mit Datum. */
    @Test
    fun sinceShowsTheClockTime() {
        val sameDay = Instant.parse("2026-12-12T13:00:00Z")
        val nextDay = Instant.parse("2026-12-13T08:00:00Z")
        assertEquals("since 12:31 PM", since(at, sameDay, Locale.US, use24Hour = false))
        assertEquals("since Dec 12, 12:31 PM", since(at, nextDay, Locale.US, use24Hour = false))
        // 24-Stunden-Einstellung des Geräts gilt auch im Englischen.
        assertEquals("since 12:31", since(at, sameDay, Locale.US, use24Hour = true))
        assertEquals("since Dec 12, 12:31", since(at, nextDay, Locale.US, use24Hour = true))
    }

    /** „Heute“ richtet sich nach der Zeitzone: 23:30 Uhr in Berlin ist in New York noch derselbe Tag wie 12:31 Uhr. */
    @Test
    fun sinceUsesTheGivenZone() {
        val lateBerlin = Instant.parse("2026-12-12T23:30:00Z") // Berlin: 13.12., 00:30
        assertEquals("since Dec 12, 12:31", since(at, lateBerlin, Locale.US, use24Hour = true))
        assertEquals("since 06:31", since(at, lateBerlin, Locale.US, use24Hour = true, zone = ZoneId.of("America/New_York")))
        assertEquals("since 11:31", since(at, lateBerlin, Locale.US, use24Hour = true, zone = ZoneOffset.UTC))
    }

    @Test
    @Config(qualifiers = "de")
    fun sinceInGerman() {
        val sameDay = Instant.parse("2026-12-12T13:00:00Z")
        val nextDay = Instant.parse("2026-12-13T08:00:00Z")
        assertEquals("seit 12:31", since(at, sameDay, Locale.GERMANY, use24Hour = true))
        assertEquals("seit 12. Dez., 12:31", since(at, nextDay, Locale.GERMANY, use24Hour = true))
    }

    /** In einem anderen Jahr als heute steht das Jahr dabei; sonst wäre „12. Dez.“ vom Vorjahr nicht zu erkennen. */
    @Test
    fun sinceNamesTheYearWhenItDiffers() {
        val lastYear = Instant.parse("2025-12-12T11:31:00Z")
        val now = Instant.parse("2026-12-12T13:00:00Z")
        assertEquals("since Dec 12, 2025, 12:31 PM", since(lastYear, now, Locale.US, use24Hour = false))
        assertEquals("since Dec 12, 2025, 12:31", since(lastYear, now, Locale.US, use24Hour = true))
        // Silvester: gestern, aber im alten Jahr.
        val newYear = Instant.parse("2027-01-01T08:00:00Z")
        assertEquals("since Dec 12, 2026, 12:31", since(at, newYear, Locale.US, use24Hour = true))
    }

    @Test
    @Config(qualifiers = "de")
    fun sinceNamesTheYearInGerman() {
        val lastYear = Instant.parse("2025-12-12T11:31:00Z")
        assertEquals("seit 12. Dez. 2025, 12:31", since(lastYear, Instant.parse("2026-12-12T13:00:00Z"), Locale.GERMANY, use24Hour = true))
    }

    /** Uhr des Agenten geht vor: eine Zeit in der Zukunft steht da wie jede andere, nichts stürzt ab. */
    @Test
    fun sinceInTheFutureIsShownLikeAnyOtherTime() {
        val now = Instant.parse("2026-12-12T09:00:00Z")
        assertEquals("since 12:31", since(at, now, Locale.US, use24Hour = true))
        assertEquals("since Dec 13, 12:31", since(at.plusSeconds(86_400), now, Locale.US, use24Hour = true))
        assertEquals("since Dec 12, 2027, 12:31", since(Instant.parse("2027-12-12T11:31:00Z"), now, Locale.US, use24Hour = true))
        assertEquals("since Dec 31, 9999, 23:59", since(Instant.parse("9999-12-31T23:59:59Z"), now, Locale.US, use24Hour = true, zone = ZoneOffset.UTC))
    }

    /** Zeiten, die kein Kalender zeigen kann, ergeben keinen Text – und nie einen Absturz. */
    @Test
    fun sinceNeverThrows() {
        val anyStyle = TimeStyle(Locale.US, berlin, use24Hour = true)
        for (zone in listOf(berlin, ZoneOffset.UTC, ZoneOffset.MAX, ZoneOffset.MIN)) {
            val zoned = anyStyle.copy(zone = zone)
            for (odd in listOf(Instant.MAX, Instant.MIN, Instant.ofEpochSecond(10_000_000_000_000_000L), Instant.ofEpochSecond(-10_000_000_000_000_000L), Instant.EPOCH)) {
                assertNull("$odd in $zone", sinceText(res, odd, now, zoned))
            }
            // Auch ein unsinniges „jetzt“ wirft nicht; die Zeit steht dann mit vollem Datum da.
            for (oddNow in listOf(Instant.MAX, Instant.MIN)) {
                val text = sinceText(res, at, oddNow, zoned)!!
                assertEquals(text, true, text.startsWith("since Dec 1") && text.contains(", 2026, "))
            }
        }
        val pod = ProblemPod.Stuck(stuckPod.copy(since = Instant.MAX))
        assertEquals("fits on no node", problemTexts(res, pod, now, anyStyle).line)
    }

    /**
     * Zeitzonen, die nur ein Abstand sind („UTC+02:00“): Uhrzeit und „heute“ rechnen mit demselben Abstand.
     * 23:31 Uhr UTC ist dort schon 01:31 Uhr am nächsten Tag.
     */
    @Test
    fun sinceUsesOffsetStyleZones() {
        val plusTwo = ZoneId.of("UTC+02:00")
        val late = Instant.parse("2026-12-12T23:31:00Z")
        assertEquals("since 13:31", since(at, Instant.parse("2026-12-12T13:00:00Z"), Locale.US, use24Hour = true, zone = plusTwo))
        assertEquals("since 01:31", since(late, late.plusSeconds(600), Locale.US, use24Hour = true, zone = plusTwo))
        assertEquals("since Dec 13, 01:31", since(late, Instant.parse("2026-12-14T08:00:00Z"), Locale.US, use24Hour = true, zone = plusTwo))
        for (id in listOf("GMT-03:30", "UT+01:00", "+05:45")) {
            val zone = ZoneId.of(id)
            val expected = java.time.format.DateTimeFormatter.ofPattern("HH:mm").format(at.atZone(zone))
            assertEquals(id, "since $expected", since(at, at.plusSeconds(60), Locale.US, use24Hour = true, zone = zone))
        }
    }

    /** Leere Namen (nach dem Säubern bleibt nichts übrig) stehen als „–“ da, auch in der Ansage. */
    @Test
    fun emptyNamesAreShownAsDash() {
        assertEquals("–", shownName(""))
        assertEquals("web", shownName("web"))
        assertEquals("–: CPU no data, RAM no data", nodeLoadSpoken(res, NodeResourceUse("", ResourceUse())))
    }

    /** Die Zahl im Tacho wächst mit der Schriftgröße des Geräts, aber nie über das hinaus, was in den Bogen passt. */
    @Test
    fun gaugeValueFitsTheArc() {
        // Normale Schrift: 18 dp wie bisher, auf schmalen wie auf breiten Tachos.
        assertEquals(18f, gaugeValueSizeDp(widthDp = 90f, fontScale = 1f), 0.01f)
        assertEquals(18f, gaugeValueSizeDp(widthDp = 132f, fontScale = 1f), 0.01f)
        // Große Schrift: so groß, wie der Bogen erlaubt (ein Fünftel der Breite), nicht 36 dp.
        assertEquals(18f, gaugeValueSizeDp(widthDp = 90f, fontScale = 2f), 0.01f)
        assertEquals(26.4f, gaugeValueSizeDp(widthDp = 132f, fontScale = 2f), 0.01f)
        assertEquals(23.4f, gaugeValueSizeDp(widthDp = 132f, fontScale = 1.3f), 0.01f)
        // Sehr schmal: lieber kleiner als abgeschnitten.
        assertEquals(15f, gaugeValueSizeDp(widthDp = 75f, fontScale = 1f), 0.01f)
    }

    private val style = TimeStyle(Locale.US, berlin, use24Hour = true)

    /** Hängender Pod ohne Grund: nur „stuck“, keine zweite Zeile; mit Zeit nur die Zeit, ohne Trenner davor. */
    @Test
    fun stuckPodWithoutReasonHasNoDanglingSeparator() {
        val bare = problemTexts(res, ProblemPod.Stuck(stuckPod.copy(reason = "")), now, style)
        assertEquals("stuck" to "", bare.kind to bare.line)
        assertEquals(emptyList<String>(), bare.more)
        val timed = problemTexts(res, ProblemPod.Stuck(stuckPod.copy(reason = "", since = at)), at.plusSeconds(600), style)
        assertEquals("since 12:31", timed.line)
        val full = problemTexts(res, ProblemPod.Stuck(stuckPod.copy(since = at)), at.plusSeconds(600), style)
        assertEquals("fits on no node · since 12:31", full.line)
    }

    /** Abstürzender Pod: die Zeit des letzten Absturzes steht nach dem Antippen beim Container. */
    @Test
    fun crashTimeIsAClockTime() {
        val pod = ProblemPod.Crashing(crashingPod.copy(since = at, container = "web"))
        assertEquals(listOf("Container: web · since 12:31"), problemTexts(res, pod, at.plusSeconds(600), style).more)
    }

    /** Listen sind begrenzt: was der Agent nur gezählt hat, steht als „+N weitere“ da. */
    @Test
    fun hiddenCountsCoverStuckPodsAndNotices() {
        val pulse = PulseSnapshot(
            status = PulseStatus.YELLOW,
            intervalSeconds = 15,
            podsCrashing = 5,
            podsStuck = 4,
            stuckPods = listOf(stuckPod),
            nodeNotices = listOf(NodeNotice("worker-1", diskPressure = true)),
            nodesNoticed = 3,
        )
        val s = ClusterSummary(ClusterState.Live(pulse, now), now)
        assertEquals(5 + 3, s.hiddenProblemPods)
        assertEquals(2, s.hiddenNodeNotices)
        // Zahl kleiner als die Liste (kaputter Agent): nie negativ.
        val odd = ClusterSummary(ClusterState.Live(pulse.copy(podsStuck = 0, podsCrashing = 0, nodesNoticed = 0), now), now)
        assertEquals(0 to 0, odd.hiddenProblemPods to odd.hiddenNodeNotices)
    }

    private fun rollout(reason: RolloutReason, ready: Int = 1, desired: Int = 3, restarts: Int = 0) =
        StuckRollout("shop", "web", "Deployment", reason, ready = ready, updated = 3, desired = desired, restarts = restarts, since = null)

    /** Warum ein Rollout hängt, je Grund (Texte wortgleich zu iOS). */
    @Test
    fun rolloutTextsPerReason() {
        assertEquals("Rollout of web is stuck: new pods do not become ready (1 of 3)", rolloutText(res, rollout(RolloutReason.NOT_READY)))
        assertEquals("Rollout of web is stuck: new pods crash (1 restart)", rolloutText(res, rollout(RolloutReason.CRASHING, restarts = 1)))
        assertEquals("Rollout of web is stuck: new pods crash (5 restarts)", rolloutText(res, rollout(RolloutReason.CRASHING, restarts = 5)))
        assertEquals("Rollout of web is stuck: progress deadline exceeded", rolloutText(res, rollout(RolloutReason.DEADLINE)))
        assertEquals("Rollout of web is stuck", rolloutText(res, rollout(RolloutReason.UNKNOWN)))
        // Leerer Name (nur unsichtbare Zeichen vom Agenten): „–“.
        assertEquals("Rollout of – is stuck", rolloutText(res, rollout(RolloutReason.UNKNOWN).copy(name = "")))
    }

    @Test
    @Config(qualifiers = "de")
    fun rolloutTextsInGerman() {
        assertEquals("Rollout von web hängt: neue Pods werden nicht bereit (1 von 3)", rolloutText(res, rollout(RolloutReason.NOT_READY)))
        assertEquals("Rollout von web hängt: neue Pods crashen (1 Neustart)", rolloutText(res, rollout(RolloutReason.CRASHING, restarts = 1)))
        assertEquals("Rollout von web hängt: neue Pods crashen (5 Neustarts)", rolloutText(res, rollout(RolloutReason.CRASHING, restarts = 5)))
        assertEquals("Rollout von web hängt: Frist überschritten", rolloutText(res, rollout(RolloutReason.DEADLINE)))
        assertEquals("Rollout von web hängt", rolloutText(res, rollout(RolloutReason.UNKNOWN)))
        val pod = ProblemPod.Crashing(crashingPod.copy(rollout = "web"))
        assertEquals("3 Neustarts · gehört zu Rollout web", problemTexts(res, pod, now, style).line)
    }

    /** Ein crashender Pod eines hängenden Rollouts nennt ihn; ohne Rollout bleibt die Zeile wie bisher. */
    @Test
    fun crashingPodNamesItsRollout() {
        val pod = ProblemPod.Crashing(crashingPod.copy(reason = "Error", exitCode = 1, rollout = "web"))
        assertEquals("Error · Exit 1 · 3 restarts · part of rollout web", problemTexts(res, pod, now, style).line)
        assertEquals("3 restarts", problemTexts(res, ProblemPod.Crashing(crashingPod), now, style).line)
    }

    /** „+N weitere“ für Rollouts, die der Agent nur gezählt hat; nie negativ; ohne Rollouts kein Abschnitt. */
    @Test
    fun hiddenRolloutsAreCounted() {
        val pulse = PulseSnapshot(status = PulseStatus.YELLOW, intervalSeconds = 15, stuckRollouts = listOf(rollout(RolloutReason.DEADLINE)), rolloutsStuck = 4)
        val s = ClusterSummary(ClusterState.Live(pulse, now), now)
        assertEquals(3, s.hiddenRollouts)
        assertTrue(s.showsRollouts)
        val odd = ClusterSummary(ClusterState.Live(pulse.copy(rolloutsStuck = 0), now), now)
        assertEquals(0, odd.hiddenRollouts)
        val onlyCounted = ClusterSummary(ClusterState.Live(pulse.copy(stuckRollouts = emptyList(), rolloutsStuck = 2), now), now)
        assertEquals(2, onlyCounted.hiddenRollouts)
        assertTrue(onlyCounted.showsRollouts)
        val none = ClusterSummary(ClusterState.Live(PulseSnapshot(status = PulseStatus.GREEN, intervalSeconds = 15), now), now)
        assertFalse(none.showsRollouts)
    }

    /** Riesige Zahlen (kaputter Agent): „+N weitere“ bleibt stehen, statt durch einen Überlauf zu verschwinden. */
    @Test
    fun hiddenCountsNeverOverflow() {
        val pulse = PulseSnapshot(
            status = PulseStatus.YELLOW,
            intervalSeconds = 15,
            podsCrashing = Int.MAX_VALUE,
            podsStuck = Int.MAX_VALUE,
            stuckPods = listOf(stuckPod),
            crashingPods = listOf(crashingPod),
            nodesNoticed = Int.MAX_VALUE,
        )
        val s = ClusterSummary(ClusterState.Live(pulse, now), now)
        assertEquals(Int.MAX_VALUE, s.hiddenProblemPods)
        assertEquals(Int.MAX_VALUE, s.hiddenNodeNotices)
        assertEquals("2147483647 pods crashing, 2147483647 pods stuck", s.reason(res))
    }

    private val gib = 1024L * 1024 * 1024

    /** Mit Messwerten: 42 % genutzt, 63 % reserviert. */
    private val measured = ResourceUse(
        cpuCapacityMilli = 8_000, cpuRequestedMilli = 5_040, cpuUsedMilli = 3_360,
        memoryCapacityBytes = 32 * gib, memoryRequestedBytes = 26 * gib, memoryUsedBytes = 29 * gib,
        pods = 212, podsCapacity = 550,
    )

    /** Ohne Messwerte (kein Metrics-Server). */
    private val unmeasured = measured.copy(cpuRequestedMilli = 6_800, cpuUsedMilli = null, memoryUsedBytes = null)

    @Test
    fun percentAndAmounts() {
        assertEquals(listOf("42%", "0%", "130%", "–"), listOf(42, 0, 130, null).map { percentText(res, it) })
        assertEquals("4.2 of 8 cores", coresText(res, 4_200, 8_000))
        assertEquals("0.5 of 1 core", coresText(res, 500, 1_000))
        assertEquals("11.3 of 23.6 cores", coresText(res, 11_250, 23_640))
        assertEquals("12.4 of 32 GiB", memoryText(res, (12.4 * gib).toLong(), 32 * gib))
        assertEquals("256 of 512 MiB", memoryText(res, gib / 4, gib / 2))
        // Schiefe Daten: Negatives zählt als 0.
        assertEquals("0 of 8 cores", coresText(res, -5, 8_000))
        assertEquals("0 of 32 GiB", memoryText(res, -5, 32 * gib))
    }

    @Test
    @Config(qualifiers = "de")
    fun percentAndAmountsInGerman() {
        assertEquals(listOf("42\u00A0%", "–"), listOf(42, null).map { percentText(res, it) })
        assertEquals("4,2 von 8 Kernen", coresText(res, 4_200, 8_000))
        assertEquals("0,5 von 1 Kern", coresText(res, 500, 1_000))
        assertEquals("12,4 von 32 GiB", memoryText(res, (12.4 * gib).toLong(), 32 * gib))
    }

    /** Tacho mit Messwerten: die große Zahl ist der Verbrauch, klein darunter die Reservierung. */
    @Test
    fun gaugesShowUsageAndRequests() {
        assertEquals(
            GaugeTexts("CPU", "42%", "used", "requested 63%", "CPU: 42 percent used, 63 percent requested, 3.4 of 8 cores"),
            cpuGauge(res, measured),
        )
        assertEquals(
            GaugeTexts("RAM", "91%", "used", "requested 81%", "RAM: 91 percent used, 81 percent requested, 29 of 32 GiB"),
            memoryGauge(res, measured),
        )
        assertEquals(GaugeTexts("Pods", "39%", "used", "212 / 550", "Pods: 39 percent used, 212 of 550"), podsGauge(res, measured))
    }

    /** Ohne Messwerte zeigt der Tacho die Reservierung und sagt, dass Messwerte fehlen. */
    @Test
    fun gaugesWithoutMetricsShowRequests() {
        assertEquals(
            GaugeTexts("CPU", "85%", "requested", "no metrics", "CPU: 85 percent requested, 6.8 of 8 cores, no metrics"),
            cpuGauge(res, unmeasured),
        )
        assertEquals(
            GaugeTexts("RAM", "81%", "requested", "no metrics", "RAM: 81 percent requested, 26 of 32 GiB, no metrics"),
            memoryGauge(res, unmeasured),
        )
    }

    /** Ohne Kapazität: „–“ statt einer Zahl. */
    @Test
    fun gaugesWithoutCapacityShowDash() {
        val empty = ResourceUse(cpuUsedMilli = 500, pods = 7)
        assertEquals(GaugeTexts("CPU", "–", "", "no data", "CPU: no data"), cpuGauge(res, empty))
        assertEquals(GaugeTexts("RAM", "–", "", "no data", "RAM: no data"), memoryGauge(res, empty))
        assertEquals(GaugeTexts("Pods", "–", "", "no data", "Pods: no data"), podsGauge(res, empty))
    }

    @Test
    @Config(qualifiers = "de")
    fun gaugesInGerman() {
        assertEquals(
            GaugeTexts("CPU", "42\u00A0%", "genutzt", "reserviert 63\u00A0%", "CPU: 42 Prozent genutzt, 63 Prozent reserviert, 3,4 von 8 Kernen"),
            cpuGauge(res, measured),
        )
        assertEquals(
            GaugeTexts("CPU", "85\u00A0%", "reserviert", "keine Messwerte", "CPU: 85 Prozent reserviert, 6,8 von 8 Kernen, keine Messwerte"),
            cpuGauge(res, unmeasured),
        )
        assertEquals(GaugeTexts("Pods", "39\u00A0%", "belegt", "212 / 550", "Pods: 39 Prozent belegt, 212 von 550"), podsGauge(res, measured))
        assertEquals(GaugeTexts("RAM", "–", "", "keine Angabe", "RAM: keine Angabe"), memoryGauge(res, ResourceUse()))
    }

    /** Eine Node-Zeile ist für TalkBack eine Ansage; sie sagt, ob Verbrauch oder Reservierung gemeint ist. */
    @Test
    fun nodeRowsAreSpoken() {
        assertEquals("worker-2: CPU 42 percent used, RAM 91 percent used", nodeLoadSpoken(res, NodeResourceUse("worker-2", measured)))
        assertEquals("worker-1: CPU 85 percent requested, RAM 81 percent requested", nodeLoadSpoken(res, NodeResourceUse("worker-1", unmeasured)))
        assertEquals("worker-3: CPU no data, RAM no data", nodeLoadSpoken(res, NodeResourceUse("worker-3", ResourceUse())))
    }

    /** Der Agent listet höchstens 20 Nodes; hat der Cluster mehr, steht das da. */
    @Test
    fun moreNodesThanListedIsSaid() {
        assertEquals("The 20 most loaded of 37 nodes", nodesListedNote(res, listed = 20, total = 37))
        assertNull(nodesListedNote(res, listed = 3, total = 3))
        assertNull(nodesListedNote(res, listed = 3, total = 0))
    }

    @Test
    @Config(qualifiers = "de")
    fun moreNodesThanListedInGerman() {
        assertEquals("Die 20 am stärksten ausgelasteten von 37 Nodes", nodesListedNote(res, listed = 20, total = 37))
        assertEquals("worker-2: CPU 42 Prozent genutzt, RAM 91 Prozent genutzt", nodeLoadSpoken(res, NodeResourceUse("worker-2", measured)))
    }

    private val utc = java.time.ZoneId.of("UTC")
    private fun at(s: String) = Instant.parse(s)
    private val wed = at("2026-12-09T12:00:00Z")

    @Test
    @Config(qualifiers = "de")
    fun silenceLinesGerman() {
        fun line(i: io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo) = silenceLine(res, i, wed, utc)
        assertEquals("schläft bis 19:00", line(io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.Sleeping(at("2026-12-09T19:00:00Z"))))
        assertEquals("schläft bis Mo 07:00", line(io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.Sleeping(at("2026-12-14T07:00:00Z"))))
        assertEquals("abgemeldet seit 11:32", line(io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.SignedOff(at("2026-12-09T11:32:00Z"))))
        assertEquals("nicht erreichbar seit 11:32", line(io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.Unreachable(at("2026-12-09T11:32:00Z"))))
        assertEquals("sollte seit 07:00 wach sein", line(io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.Overslept(at("2026-12-09T07:00:00Z"))))
        // Die Uhrzeit steht in der Zeitzone des Telefons.
        assertEquals(
            "schläft bis Do 07:00",
            silenceLine(res, io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.Sleeping(at("2026-12-10T06:00:00Z")), wed, java.time.ZoneId.of("Europe/Berlin")),
        )
    }

    @Test
    fun silenceLinesEnglish() {
        fun line(i: io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo) = silenceLine(res, i, wed, utc)
        assertEquals("sleeps until Mon 07:00", line(io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.Sleeping(at("2026-12-14T07:00:00Z"))))
        assertEquals("signed off since Tue 14:32", line(io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.SignedOff(at("2026-12-08T14:32:00Z"))))
        assertEquals("unreachable since 11:32", line(io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.Unreachable(at("2026-12-09T11:32:00Z"))))
        assertEquals("should be awake since 07:00", line(io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.Overslept(at("2026-12-09T07:00:00Z"))))
        // Älter als sechs Tage: mit Datum, sonst wäre „Mon“ mehrdeutig.
        assertEquals("unreachable since 16 Nov 14:32", line(io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.Unreachable(at("2026-11-16T14:32:00Z"))))
    }

    @Test
    @Config(qualifiers = "de")
    fun silenceLineWithDateGerman() {
        assertEquals(
            "nicht erreichbar seit 16.11. 14:32",
            silenceLine(res, io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.Unreachable(at("2026-11-16T14:32:00Z")), wed, utc),
        )
    }

    /** Wer eine bestehende Schlafzeit bearbeitet, verschiebt sie nicht stillschweigend in die eigene Zeitzone. */
    @Test
    fun editingKeepsTheZoneOfTheSchedule() {
        val berlin = io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule.custom("20:00", "07:00", allWeekend = false, tz = "Europe/Berlin")
        val custom = io.github.marcobockelbrink.kubepulse.core.push.SleepTemplate.Custom("21:00", "07:00", false)
        assertEquals("Europe/Berlin", sleepScheduleFor(custom, berlin, "America/New_York")?.tz)
        assertEquals("America/New_York", sleepScheduleFor(io.github.marcobockelbrink.kubepulse.core.push.SleepTemplate.WeekendsOnly, null, "America/New_York")?.tz)
        assertEquals(null, sleepScheduleFor(io.github.marcobockelbrink.kubepulse.core.push.SleepTemplate.Never, berlin, "America/New_York"))
    }

    /** Die Zeile ersetzt nur „Keine Verbindung“; jeder andere Grund bleibt stehen. */
    @Test
    @Config(qualifiers = "de")
    fun silenceOnlyReplacesNoConnection() {
        val sleeping = io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo.Sleeping(at("2026-12-09T19:00:00Z"))
        val s = ClusterSummary(ClusterState.NoConnection, wed, silence = sleeping)
        assertTrue(s.isSleeping)
        assertTrue(s.reason(res).startsWith("schläft bis "))
        val login = ClusterSummary(ClusterState.LoginRequired, wed, silence = sleeping)
        assertFalse(login.isSleeping)
        assertEquals(res.getString(io.github.marcobockelbrink.kubepulse.R.string.state_login_required), login.reason(res))
        assertEquals("Keine Verbindung", ClusterSummary(ClusterState.NoConnection, wed).reason(res))
    }

    private fun vuln(current: List<io.github.marcobockelbrink.kubepulse.core.VersionCount>, fixed: List<String>) =
        io.github.marcobockelbrink.kubepulse.core.Vulnerability("CVE-1", "kubelet", io.github.marcobockelbrink.kubepulse.core.CveLevel.HIGH, current, fixed, null, false)

    /** Versionen und Fix wie iOS `CVEText.versions`: Nodes je Version, API-Server ohne Zahl. */
    @Test
    fun cveVersionsText() {
        fun v(version: String, nodes: Int) = io.github.marcobockelbrink.kubepulse.core.VersionCount(version, nodes)
        assertEquals("1.31.2 (3 nodes), 1.31.4 (1 node) → fixed in 1.31.6, 1.32.2", cveVersions(res, vuln(listOf(v("1.31.2", 3), v("1.31.4", 1)), listOf("1.31.6", "1.32.2"))))
        assertEquals("1.31.2 → no fix yet", cveVersions(res, vuln(listOf(v("1.31.2", 0)), emptyList())))
        assertEquals("fixed in 1.31.6", cveVersions(res, vuln(emptyList(), listOf("1.31.6"))))
    }

    @Config(qualifiers = "de")
    @Test
    fun cveTextsGerman() {
        fun v(version: String, nodes: Int) = io.github.marcobockelbrink.kubepulse.core.VersionCount(version, nodes)
        assertEquals("1.31.2 (6 Nodes) → behoben in 1.31.6", cveVersions(res, vuln(listOf(v("1.31.2", 6)), listOf("1.31.6"))))
        assertEquals("1.31.2 (1 Node) → noch kein Fix", cveVersions(res, vuln(listOf(v("1.31.2", 1)), emptyList())))
        assertEquals("1 Sicherheitslücke, höchste: hoch", cveBadge(res, io.github.marcobockelbrink.kubepulse.core.CveCheck.Badge(1, io.github.marcobockelbrink.kubepulse.core.CveLevel.HIGH)))
        assertEquals("2 Sicherheitslücken, höchste: kritisch", cveBadge(res, io.github.marcobockelbrink.kubepulse.core.CveCheck.Badge(2, io.github.marcobockelbrink.kubepulse.core.CveLevel.CRITICAL)))
        assertEquals("Stand: vor 2 h", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cve_as_of, age(res, now.minusSeconds(7200), now)))
        assertEquals("+3 weitere", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cve_more, 3))
        assertEquals(listOf("Aus", "ab mittel", "ab hoch", "ab kritisch"), io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.entries.map { cveThreshold(res, it) })
    }

    @Test
    fun cveBadgeEnglish() {
        assertEquals("1 vulnerability, highest: high", cveBadge(res, io.github.marcobockelbrink.kubepulse.core.CveCheck.Badge(1, io.github.marcobockelbrink.kubepulse.core.CveLevel.HIGH)))
        assertEquals("2 vulnerabilities, highest: critical", cveBadge(res, io.github.marcobockelbrink.kubepulse.core.CveCheck.Badge(2, io.github.marcobockelbrink.kubepulse.core.CveLevel.CRITICAL)))
        assertEquals(listOf("Off", "Medium and up", "High and up", "Critical only"), io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.entries.map { cveThreshold(res, it) })
    }

    /** Stufennamen der App gleich denen der Mitteilung (beide Sprachen). */
    @Test
    fun cveLevelNamesMatchThePushTexts() {
        for (l in io.github.marcobockelbrink.kubepulse.core.CveLevel.entries) {
            assertEquals(io.github.marcobockelbrink.kubepulse.core.push.PushText.levelName(l, false), cveLevel(res, l))
        }
    }

    @Config(qualifiers = "de")
    @Test
    fun cveLevelNamesMatchThePushTextsGerman() {
        for (l in io.github.marcobockelbrink.kubepulse.core.CveLevel.entries) {
            assertEquals(io.github.marcobockelbrink.kubepulse.core.push.PushText.levelName(l, true), cveLevel(res, l))
        }
    }

    /** Kopfzeile im Detail: Farbe und Grund, so wie die Detailansicht sie zusammensetzt. */
    private fun header(pulse: PulseSnapshot): String {
        val s = ClusterSummary(ClusterState.Live(pulse, now), now)
        return "${lightName(res, s.light)} · ${s.reason(res)}"
    }

    /** Gelb nur wegen hängender Rollouts nennt sie (wortgleich zum Push-Text), gezählt wird alles, auch Ungelistetes. */
    @Test
    @Config(qualifiers = "de")
    fun yellowNamesStuckRollouts() {
        val yellow = PulseSnapshot(status = PulseStatus.YELLOW, intervalSeconds = 15)
        assertEquals("Gelb · 1 Rollout hängt", header(yellow.copy(stuckRollouts = listOf(rollout(RolloutReason.NOT_READY)), rolloutsStuck = 1)))
        assertEquals("Gelb · 3 Rollouts hängen", header(yellow.copy(stuckRollouts = listOf(rollout(RolloutReason.NOT_READY)), rolloutsStuck = 3)))
        assertEquals(
            "Gelb · 2 Pods crashen, 1 Rollout hängt",
            header(yellow.copy(podsCrashing = 2, stuckRollouts = listOf(rollout(RolloutReason.NOT_READY)), rolloutsStuck = 1)),
        )
        assertEquals("1 Rollout hängt", podProblems(res, 0, 0, 1))
        assertEquals("2 Pods crashen, 1 Pod hängt, 2 Rollouts hängen", podProblems(res, 2, 1, 2))
    }

    @Test
    fun yellowNamesStuckRolloutsInEnglish() {
        val yellow = PulseSnapshot(status = PulseStatus.YELLOW, intervalSeconds = 15)
        assertEquals("Yellow · 1 rollout stuck", header(yellow.copy(stuckRollouts = listOf(rollout(RolloutReason.NOT_READY)), rolloutsStuck = 1)))
        assertEquals("2 rollouts stuck", podProblems(res, 0, 0, 2))
    }

    /** Gelb ohne jeden bekannten Grund (z. B. künftige Ursache): nur die Farbe, nie „0 Pods crashen“ (wie iOS). */
    @Test
    @Config(qualifiers = "de")
    fun yellowWithoutKnownReasonShowsOnlyTheColour() {
        val s = ClusterSummary(ClusterState.Live(PulseSnapshot(status = PulseStatus.YELLOW, intervalSeconds = 15), now), now)
        assertEquals("Gelb", s.reason(res))
    }

    private val certNow = Instant.parse("2026-12-20T12:00:00Z")
    private fun left(d: java.time.Duration) = certNow.plus(d)
    private fun remaining(d: java.time.Duration) = certRemaining(res, left(d), certNow)

    /** Restlaufzeit: Tage abgerundet mit Einzahl, ab 2 Jahren Jahre, unter 24 Stunden „heute“, sonst „abgelaufen“. */
    @Test
    fun certRemainingEnglish() {
        assertEquals("expires in 5 days", remaining(java.time.Duration.ofDays(5).plusHours(23)))
        assertEquals("expires in 1 day", remaining(java.time.Duration.ofHours(24)))
        assertEquals("expires in 30 days", remaining(java.time.Duration.ofDays(30)))
        assertEquals("expires in 729 days", remaining(java.time.Duration.ofDays(729).plusHours(20)))
        assertEquals("expires in 2 years", remaining(java.time.Duration.ofDays(730)))
        assertEquals("expires in 9 years", remaining(java.time.Duration.ofDays(9 * 365L).plusHours(1)))
        assertEquals("expires today", remaining(java.time.Duration.ofHours(23).plusMinutes(59)))
        assertEquals("expires today", remaining(java.time.Duration.ofSeconds(1)))
        assertEquals("expired", remaining(java.time.Duration.ZERO))
        assertEquals("expired", remaining(java.time.Duration.ofDays(-3)))
    }

    @Config(qualifiers = "de")
    @Test
    fun certRemainingGerman() {
        assertEquals("läuft ab in 5 Tagen", remaining(java.time.Duration.ofDays(5).plusHours(23)))
        assertEquals("läuft ab in 1 Tag", remaining(java.time.Duration.ofHours(24)))
        assertEquals("läuft ab in 24 Tagen", remaining(java.time.Duration.ofDays(24).plusHours(1)))
        assertEquals("läuft ab in 9 Jahren", remaining(java.time.Duration.ofDays(9 * 365L).plusHours(1)))
        assertEquals("läuft heute ab", remaining(java.time.Duration.ofHours(5)))
        assertEquals("abgelaufen", remaining(java.time.Duration.ZERO))
    }

    private fun certs(kubelet: io.github.marcobockelbrink.kubepulse.core.KubeletCerts?) =
        io.github.marcobockelbrink.kubepulse.core.CertCheck(certNow, emptyList(), 0, kubelet)

    @Test
    fun certKubeletLinesEnglish() {
        assertEquals("Kubelet: only the serving certificate is visible", certKubelet(res, certs(KubeletCerts.Ok)))
        assertEquals("Kubelet certificates not reachable – set networkPolicy.nodeCIDRs", certKubelet(res, certs(KubeletCerts.NoAccess)))
        assertEquals("1 kubelet not reachable", certKubelet(res, certs(KubeletCerts.Partial(1))))
        assertEquals("3 kubelets not reachable", certKubelet(res, certs(KubeletCerts.Partial(3))))
        assertEquals("Kubelet check switched off in the chart", certKubelet(res, certs(KubeletCerts.Off)))
        assertNull("ältere Agenten: keine Zeile", certKubelet(res, certs(null)))
    }

    @Config(qualifiers = "de")
    @Test
    fun certKubeletLinesGerman() {
        assertEquals("Kubelet: nur Serving-Zertifikat sichtbar", certKubelet(res, certs(KubeletCerts.Ok)))
        assertEquals("Kubelet-Zertifikate nicht erreichbar – networkPolicy.nodeCIDRs setzen", certKubelet(res, certs(KubeletCerts.NoAccess)))
        assertEquals("1 Kubelet nicht erreichbar", certKubelet(res, certs(KubeletCerts.Partial(1))))
        assertEquals("2 Kubelets nicht erreichbar", certKubelet(res, certs(KubeletCerts.Partial(2))))
        assertEquals("Kubelet-Prüfung im Chart ausgeschaltet", certKubelet(res, certs(KubeletCerts.Off)))
    }

    @Config(qualifiers = "de")
    @Test
    fun certKubeletLinesPartialAlsoShowsServingNoteGerman() {
        assertEquals(
            listOf("2 Kubelets nicht erreichbar", "Kubelet: nur Serving-Zertifikat sichtbar"),
            certKubeletLines(res, certs(KubeletCerts.Partial(2))),
        )
        assertEquals(listOf("Kubelet: nur Serving-Zertifikat sichtbar"), certKubeletLines(res, certs(KubeletCerts.Ok)))
        assertEquals(emptyList<String>(), certKubeletLines(res, certs(null)))
    }

    @Test
    fun certKubeletLinesPartialAlsoShowsServingNoteEnglish() {
        assertEquals(
            listOf("1 kubelet not reachable", "Kubelet: only the serving certificate is visible"),
            certKubeletLines(res, certs(KubeletCerts.Partial(1))),
        )
        assertEquals(listOf("Kubelet check switched off in the chart"), certKubeletLines(res, certs(KubeletCerts.Off)))
        assertEquals(listOf("Kubelet certificates not reachable – set networkPolicy.nodeCIDRs"), certKubeletLines(res, certs(KubeletCerts.NoAccess)))
    }

    @Test
    fun certLabelsEnglish() {
        assertEquals("Certificates", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cert_title))
        assertEquals("checked 2 min ago", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cert_checked, age(res, certNow.minusSeconds(120), certNow)))
        assertEquals("last read 3 h ago", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cert_last_read, age(res, certNow.minusSeconds(3 * 3600), certNow)))
        assertEquals("+2 more locations", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cert_more_locations, 2))
        assertEquals("+3 more", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cert_more, 3))
        assertEquals("1 certificate expires within 30 days", certBadge(res, 1))
        assertEquals("2 certificates expire within 30 days", certBadge(res, 2))
        assertEquals(listOf("Off", "All stages (30 days and less)", "Only 7 days and less"), io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.entries.map { certThreshold(res, it) })
        assertEquals("Your relay does not support certificate notices yet", res.getString(io.github.marcobockelbrink.kubepulse.R.string.push_cert_unsupported))
        assertEquals("Certificates", res.getString(io.github.marcobockelbrink.kubepulse.R.string.push_cert))
    }

    @Config(qualifiers = "de")
    @Test
    fun certLabelsGerman() {
        assertEquals("Zertifikate", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cert_title))
        assertEquals("geprüft vor 2 min", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cert_checked, age(res, certNow.minusSeconds(120), certNow)))
        assertEquals("zuletzt gelesen vor 3 h", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cert_last_read, age(res, certNow.minusSeconds(3 * 3600), certNow)))
        assertEquals("+2 weitere Fundorte", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cert_more_locations, 2))
        assertEquals("+3 weitere", res.getString(io.github.marcobockelbrink.kubepulse.R.string.cert_more, 3))
        assertEquals("1 Zertifikat läuft in 30 Tagen oder früher ab", certBadge(res, 1))
        assertEquals("2 Zertifikate laufen in 30 Tagen oder früher ab", certBadge(res, 2))
        assertEquals(listOf("Aus", "Alle Stufen (ab 30 Tagen)", "Nur 7 Tage und kürzer"), io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.entries.map { certThreshold(res, it) })
        assertEquals("Dein Relay kennt Zertifikats-Hinweise noch nicht", res.getString(io.github.marcobockelbrink.kubepulse.R.string.push_cert_unsupported))
        assertEquals("Zertifikate", res.getString(io.github.marcobockelbrink.kubepulse.R.string.push_cert))
    }

    /** Den Abschnitt „Zertifikate“ gibt es erst, wenn der Agent die Prüfung liefert und die erste durch ist. */
    @Test
    fun certSummaryShowsOnlyAfterTheFirstCheck() {
        val pulse = PulseSnapshot(PulseStatus.GREEN, 15)
        fun summary(c: io.github.marcobockelbrink.kubepulse.core.CertCheck?) = ClusterSummary(ClusterState.Live(pulse.copy(certs = c), now), now)
        assertFalse("ohne Feld (älterer Agent)", summary(null).showsCerts)
        assertFalse("erste Prüfung steht aus", summary(io.github.marcobockelbrink.kubepulse.core.CertCheck(null, emptyList(), 0, null)).showsCerts)
        assertTrue(summary(certs(io.github.marcobockelbrink.kubepulse.core.KubeletCerts.Ok)).showsCerts)
        assertFalse(ClusterSummary(ClusterState.NoConnection, now).showsCerts)
    }

    private fun summary(p: PulseSnapshot) = ClusterSummary(ClusterState.Live(p, now), now)

    private val nodeBase = PulseSnapshot(PulseStatus.GREEN, 15, nodesTotal = 5, nodesReady = 4)

    /** Beitretende und gesperrte Nodes stehen in der Grünzeile; rot zählt nur, was wirklich nicht bereit ist. */
    @Test
    fun reasonNamesJoiningAndMaintenanceNodes() {
        assertEquals("5/5 nodes", summary(nodeBase.copy(nodesReady = 5)).reason(res))
        assertEquals("4/5 nodes · 1 joining", summary(nodeBase.copy(nodesJoining = 1)).reason(res))
        assertEquals("4/5 nodes · 1 in maintenance", summary(nodeBase.copy(nodesMaintenance = 1)).reason(res))
        assertEquals("3/5 nodes · 1 joining · 1 in maintenance", summary(nodeBase.copy(nodesReady = 3, nodesJoining = 1, nodesMaintenance = 1)).reason(res))
        // Rot: nur die wirklich nicht bereiten Nodes.
        val red = nodeBase.copy(status = PulseStatus.RED, nodesReady = 3, nodesJoining = 1)
        assertEquals("1 node not ready", summary(red).reason(res))
        assertEquals("2 nodes not ready", summary(red.copy(nodesJoining = 0)).reason(res))
    }

    /** Die Zählungen des Agenten werden auf die nicht bereiten Nodes begrenzt (wie iOS `NodeCounts`). */
    @Test
    fun reasonClampsJoiningAndMaintenanceToTheNotReadyNodes() {
        assertEquals("5/5 nodes", summary(nodeBase.copy(nodesReady = 5, nodesJoining = 1)).reason(res))
        assertEquals("5/5 nodes", summary(nodeBase.copy(nodesReady = 5, nodesMaintenance = 2)).reason(res))
        assertEquals("4/5 nodes · 1 joining", summary(nodeBase.copy(nodesJoining = 3, nodesMaintenance = 3)).reason(res))
        assertEquals("3/5 nodes · 1 joining · 1 in maintenance", summary(nodeBase.copy(nodesReady = 3, nodesJoining = 1, nodesMaintenance = 9)).reason(res))
    }

    @Test
    @Config(qualifiers = "de")
    fun reasonNamesJoiningAndMaintenanceNodesInGerman() {
        assertEquals("4/5 Nodes · 1 tritt bei", summary(nodeBase.copy(nodesJoining = 1)).reason(res))
        assertEquals("4/5 Nodes · 1 in Wartung", summary(nodeBase.copy(nodesMaintenance = 1)).reason(res))
        assertEquals("1 Node nicht bereit", summary(nodeBase.copy(status = PulseStatus.RED, nodesReady = 3, nodesJoining = 1)).reason(res))
    }

    /** Die Liste des Agenten enthält alle nicht bereiten Nodes, auch beitretende und gesperrte; „+N weitere“ zählt den Rest. */
    @Test
    fun hiddenNotReadyNodesCountsWhatTheListLacks() {
        val states = io.github.marcobockelbrink.kubepulse.core.NodeState.entries
        val listed = states.mapIndexed { i, st -> io.github.marcobockelbrink.kubepulse.core.NotReadyNode("n$i", null, "", st) }
        val p = nodeBase.copy(nodesReady = 2, nodesJoining = 1, nodesMaintenance = 1, notReadyNodes = listed)
        assertEquals(0, summary(p).hiddenNotReadyNodes)
        assertEquals(1, summary(p.copy(nodesReady = 1)).hiddenNotReadyNodes)
    }

    private fun nodeLine(state: io.github.marcobockelbrink.kubepulse.core.NodeState, since: Instant? = now.minusSeconds(180)) =
        nodeStateText(res, io.github.marcobockelbrink.kubepulse.core.NotReadyNode("n", since, "KubeletNotReady", state), now)

    @Test
    fun nodeStateTexts() {
        assertEquals("not ready · 3 min", nodeLine(io.github.marcobockelbrink.kubepulse.core.NodeState.NOT_READY))
        assertEquals("joining · 3 min", nodeLine(io.github.marcobockelbrink.kubepulse.core.NodeState.JOINING))
        assertEquals("in maintenance · 3 min", nodeLine(io.github.marcobockelbrink.kubepulse.core.NodeState.MAINTENANCE))
        assertEquals("not ready", nodeLine(io.github.marcobockelbrink.kubepulse.core.NodeState.NOT_READY, since = null))
        assertEquals("joining", nodeLine(io.github.marcobockelbrink.kubepulse.core.NodeState.JOINING, since = null))
    }

    @Test
    @Config(qualifiers = "de")
    fun nodeStateTextsInGerman() {
        assertEquals("nicht bereit · 3 min", nodeLine(io.github.marcobockelbrink.kubepulse.core.NodeState.NOT_READY))
        assertEquals("tritt bei · 3 min", nodeLine(io.github.marcobockelbrink.kubepulse.core.NodeState.JOINING))
        assertEquals("in Wartung · 3 min", nodeLine(io.github.marcobockelbrink.kubepulse.core.NodeState.MAINTENANCE))
    }

    // Verlauf: Texte wortgleich zu apps/ios/KubePulse/Localizable.xcstrings (Schlüssel je Zeile genannt).

    private fun entry(kind: LogKind, from: Light? = null, to: Light? = null, vararg reasons: String) =
        LogEntry("id", UUID.randomUUID(), now, kind, from, to, reasons.toList())

    /** (Art, Schlüssel der iOS-Texte, EN, DE); Node-Arten mit dem Namen „worker-4“ als `%@`. */
    private val eventTexts = listOf(
        listOf(LogKind.CLUSTER_ADDED, "event.clusterAdded", "Cluster added", "Cluster hinzugefügt"),
        listOf(LogKind.CLUSTER_REMOVED, "event.clusterRemoved", "Cluster removed", "Cluster entfernt"),
        listOf(LogKind.DEVICE_ENROLLED, "event.deviceEnrolled", "Device enrolled", "Gerät registriert"),
        listOf(LogKind.DEVICE_RENEWED, "event.deviceRenewed", "Device renewed", "Gerät erneuert"),
        listOf(LogKind.LOGIN_REQUIRED, "state.loginRequired", "Sign-in required", "Anmeldung nötig"),
        listOf(LogKind.NOT_AUTHORIZED, "state.notAuthorized", "Not authorized", "Keine Berechtigung"),
        listOf(LogKind.CONNECTION_LOST, "event.connectionLost", "Connection lost", "Verbindung verloren"),
        listOf(LogKind.CONNECTION_RESTORED, "event.connectionRestored", "Connection restored", "Verbindung wiederhergestellt"),
        listOf(LogKind.AGENT_HISTORY_START, "event.agentHistoryStart", "Agent history starts", "Agent-Verlauf beginnt"),
        listOf(LogKind.HISTORY_GAP, "event.historyGap", "Gap in agent history (agent restarted)", "Lücke im Agent-Verlauf (Agent neu gestartet)"),
        listOf(LogKind.HISTORY_TRUNCATED, "event.historyTruncated", "Older entries no longer available", "Ältere Einträge nicht mehr verfügbar"),
        listOf(LogKind.NODE_LOST, "event.nodeLost %@", "worker-4 disappeared (not removed by an autoscaler)", "worker-4 verschwunden (nicht vom Autoscaler entfernt)"),
        listOf(LogKind.NODE_REMOVED_AUTOSCALER, "event.nodeRemovedAutoscaler %@", "worker-4 removed (autoscaler)", "worker-4 entfernt (Autoscaler)"),
        listOf(LogKind.NODE_REMOVED_MAINTENANCE, "event.nodeRemovedMaintenance %@", "worker-4 removed (maintenance)", "worker-4 entfernt (Wartung)"),
        listOf(LogKind.NODE_REMOVED, "event.nodeRemoved %@", "worker-4 removed", "worker-4 entfernt"),
        listOf(LogKind.NODE_JOINED, "event.nodeJoined %@", "worker-4 joined", "worker-4 beigetreten"),
        listOf(LogKind.NODE_CHANGED, "event.nodeChanged %@", "worker-4 changed", "worker-4 geändert"),
    )

    private fun titles() = eventTexts.map { (k, _, _, _) ->
        val kind = k as LogKind
        eventTitle(res, entry(kind, reasons = if (kind.isNode) arrayOf("worker-4") else emptyArray()))
    }

    @Test
    fun everyKindHasDeAndEnText() {
        assertEquals(LogKind.entries.size - 1, eventTexts.size) // alle Arten außer dem Farbwechsel
        assertEquals(LogKind.entries.toSet() - LogKind.COLOR_CHANGE, eventTexts.map { it[0] as LogKind }.toSet())
        assertEquals(eventTexts.map { it[2] }, titles())
        assertEquals("Green → Red", eventTitle(res, entry(LogKind.COLOR_CHANGE, Light.GREEN, Light.RED)))
        assertEquals("No data → Yellow", eventTitle(res, entry(LogKind.COLOR_CHANGE, null, Light.YELLOW)))
        assertEquals("from Green to Red", eventSpokenTitle(res, entry(LogKind.COLOR_CHANGE, Light.GREEN, Light.RED)))
        assertEquals("Cluster added", eventSpokenTitle(res, entry(LogKind.CLUSTER_ADDED)))
    }

    @Test
    @Config(qualifiers = "de")
    fun everyKindHasDeAndEnTextGerman() {
        assertEquals(eventTexts.map { it[3] }, titles())
        assertEquals("Grün → Rot", eventTitle(res, entry(LogKind.COLOR_CHANGE, Light.GREEN, Light.RED)))
        assertEquals("von Grün zu Rot", eventSpokenTitle(res, entry(LogKind.COLOR_CHANGE, Light.GREEN, Light.RED)))
    }

    @Test
    fun nodeTitleUsesDashForAnEmptyName() {
        assertEquals("– joined", eventTitle(res, entry(LogKind.NODE_JOINED)))
    }

    @Test
    fun gapAndTruncationHaveHelpTexts() {
        assertEquals(
            "For this time no kube-pulse agent in the cluster could show a continuous recording – usually because all replicas restarted. " +
                "Color changes before it that the app had not fetched yet were not recorded. The history may be incomplete here.",
            eventHelp(res, entry(LogKind.HISTORY_GAP)),
        )
        assertEquals(
            "The agent keeps at most 200 entries and 7 days. Older entries dropped out before the app could fetch them. The history before this may be incomplete.",
            eventHelp(res, entry(LogKind.HISTORY_TRUNCATED)),
        )
        assertNull(eventHelp(res, entry(LogKind.CLUSTER_ADDED)))
        assertNull(eventHelp(res, entry(LogKind.COLOR_CHANGE, Light.GREEN, Light.RED)))
    }

    @Test
    @Config(qualifiers = "de")
    fun gapAndTruncationHelpGerman() {
        assertEquals(
            "Für diese Zeit konnte kein kube-pulse-Agent im Cluster eine durchgehende Aufzeichnung nachweisen – meist, weil alle Replikas neu gestartet wurden. " +
                "Farbwechsel davor, die die App noch nicht abgeholt hatte, sind nicht erfasst. Der Verlauf kann hier unvollständig sein.",
            eventHelp(res, entry(LogKind.HISTORY_GAP)),
        )
        assertEquals(
            "Der Agent behält höchstens 200 Einträge und 7 Tage. Ältere Einträge sind herausgefallen, bevor die App sie abholen konnte. Der Verlauf davor kann unvollständig sein.",
            eventHelp(res, entry(LogKind.HISTORY_TRUNCATED)),
        )
    }

    /** Gründe wie iOS `EventText.reason`: `+N`, `ns/pod (N×)`, `ns/pod [Grund]`, Node. */
    @Test
    fun reasonsReadLikeOnIos() {
        assertEquals("+3 more", eventReason(res, "+3"))
        assertEquals("payments/api (14×)", eventReason(res, "payments/api (14×)"))
        assertEquals("shop/web (image cannot be pulled)", eventReason(res, "shop/web [ImagePullBackOff]"))
        assertEquals("shop/web (stuck)", eventReason(res, "shop/web []"))
        assertEquals("shop/web (Odd)", eventReason(res, "shop/web [Odd]"))
        assertEquals("worker-4 not ready", eventReason(res, "worker-4"))
        assertEquals(
            "worker-4 not ready, +2 more",
            eventReasons(res, entry(LogKind.COLOR_CHANGE, Light.GREEN, Light.RED, "worker-4", "+2")),
        )
        assertEquals("", eventReasons(res, entry(LogKind.NODE_LOST, reasons = arrayOf("worker-4"))))
    }

    @Test
    @Config(qualifiers = "de")
    fun reasonsReadLikeOnIosGerman() {
        assertEquals("+3 weitere", eventReason(res, "+3"))
        assertEquals("shop/web (Image nicht ladbar)", eventReason(res, "shop/web [ImagePullBackOff]"))
        assertEquals("shop/web (hängt)", eventReason(res, "shop/web []"))
        assertEquals("worker-4 nicht bereit", eventReason(res, "worker-4"))
    }

    @Test
    fun agentSinceNamesTheDay() {
        val berlin24 = TimeStyle(Locale.US, ZoneId.of("Europe/Berlin"), use24Hour = true)
        val text = agentSinceText(res, entry(LogKind.AGENT_HISTORY_START).copy(time = Instant.parse("2026-12-09T12:00:00Z")), berlin24)
        assertTrue(text, text.startsWith("Agent history since ") && "Dec 9" in text && "2026" in text && "13:00" in text)
    }

    /**
     * Gerät auf Französisch: Die App hat keine französischen Texte und zeigt Englisch. Datumsangaben müssen dann
     * ebenfalls Englisch sein, sonst steht „samedi 19 décembre“ zwischen englischen Texten (gefunden im Emulator).
     */
    @Test
    @Config(qualifiers = "fr-rFR")
    fun datesFollowTheTextLanguageNotTheDevice() {
        val context = ApplicationProvider.getApplicationContext<Application>()
        val style = TimeStyle.of(context, java.time.ZoneId.of("Europe/Paris"))
        assertEquals("Sprache der Datumsangaben = Sprache der Texte", "en", style.locale.language)
        val day = java.time.LocalDate.of(2026, 12, 19)
        val title = eventDayTitle(res, day, java.time.LocalDate.of(2026, 12, 25), style)
        assertTrue("englisch: $title", title.contains("Saturday") && title.contains("December"))
    }


    /** Passt die Gerätesprache zu den Texten, bleibt die Gerätesprache samt Region (Österreich: eigene Formate). */
    @Test
    @Config(qualifiers = "de-rAT")
    fun matchingLanguageKeepsTheDeviceRegion() {
        val context = ApplicationProvider.getApplicationContext<Application>()
        assertEquals(Locale.forLanguageTag("de-AT"), TimeStyle.of(context, java.time.ZoneId.of("Europe/Vienna")).locale)
    }


    // Plattform-Update: Texte, Anzeigezustand und Farben (Entwurf `2026-12-22-platform-update-design.md`, Abschnitt „Apps“).

    private val sinceUtc = Instant.parse("2026-12-22T17:21:00Z")
    private val updateNow = sinceUtc.plusSeconds(3600)
    private fun update(done: Int = 3, total: Int = 14, since: Instant? = sinceUtc) = PlatformUpdate(since, done, total)

    private fun summaryOf(status: PulseStatus, update: PlatformUpdate? = update(), receivedAt: Instant = updateNow) =
        ClusterSummary(ClusterState.Live(PulseSnapshot(status, 15, nodesTotal = 14, nodesReady = 14, platformUpdate = update), receivedAt), updateNow)

    @Test
    fun greenWithUpdateIsBlue() {
        val s = summaryOf(PulseStatus.GREEN)
        assertEquals(DisplayLight.UPDATING, s.display)
        assertTrue(s.isUpdating)
        assertEquals(update(), s.update)
    }

    @Test
    fun yellowWithUpdateIsBlue() {
        val s = summaryOf(PulseStatus.YELLOW)
        assertEquals(DisplayLight.UPDATING, s.display)
        assertTrue(s.isUpdating)
    }

    /** Rot bleibt rot; das Update ist trotzdem da (die Karte steht auch bei Rot im Detail). */
    @Test
    fun redWithUpdateStaysRedButKeepsTheUpdate() {
        val s = summaryOf(PulseStatus.RED)
        assertEquals(DisplayLight.RED, s.display)
        assertFalse(s.isUpdating)
        assertEquals(3, s.update?.done)
    }

    /** Veraltete Daten bleiben grau, ein altes Update wird nicht mehr gezeigt. */
    @Test
    fun staleWithUpdateIsGreyWithoutUpdate() {
        val s = summaryOf(PulseStatus.GREEN, receivedAt = updateNow.minusSeconds(3600))
        assertTrue(s.isStale)
        assertEquals(DisplayLight.GREY, s.display)
        assertNull(s.update)
        assertFalse(s.isUpdating)
    }

    /** Ohne das Feld wie heute: die Ampelfarbe, kein Update. */
    @Test
    fun withoutUpdateEverythingIsAsToday() {
        for ((status, expected) in listOf(PulseStatus.GREEN to DisplayLight.GREEN, PulseStatus.YELLOW to DisplayLight.YELLOW, PulseStatus.RED to DisplayLight.RED)) {
            val s = summaryOf(status, update = null)
            assertEquals(expected, s.display)
            assertNull(s.update)
            assertFalse(s.isUpdating)
        }
    }

    @Test
    fun noConnectionIsGreyNeverBlue() {
        val s = ClusterSummary(ClusterState.NoConnection, updateNow)
        assertEquals(DisplayLight.GREY, s.display)
        assertNull(s.update)
        assertFalse(s.isUpdating)
    }

    /** Ein Puls ohne bekannte Ampel (grau) mit Update bleibt grau. */
    @Test
    fun unknownStatusWithUpdateIsGrey() {
        val s = summaryOf(PulseStatus.UNSPECIFIED)
        assertEquals(DisplayLight.GREY, s.display)
        assertFalse(s.isUpdating)
    }

    /** Die Ampel selbst bleibt, was sie war: Blau ändert `light` nie (der Verlauf speichert nur diese Werte). */
    @Test
    fun lightItselfIsUnchangedByTheUpdate() {
        assertEquals(Light.GREEN, summaryOf(PulseStatus.GREEN).light)
        assertEquals(Light.YELLOW, summaryOf(PulseStatus.YELLOW).light)
    }

    @Test
    fun headlineEnglishAndGerman() {
        assertEquals("Platform update in progress · 3 of 14 nodes done", platformUpdateHeadline(res, update()))
        assertEquals("Platform update in progress", platformUpdateHeadline(res, update(0, 0)))
    }

    @Test
    @Config(qualifiers = "de")
    fun headlineGerman() {
        assertEquals("Plattform-Update läuft · 3 von 14 Knoten fertig", platformUpdateHeadline(res, update()))
        assertEquals("Plattform-Update läuft", platformUpdateHeadline(res, update(0, 0)))
    }

    /** Vorlesen (TalkBack): mit Komma statt Mittelpunkt. */
    @Test
    fun spokenEnglishAndGerman() {
        assertEquals("Platform update in progress, 3 of 14 nodes done", platformUpdateSpoken(res, update()))
        assertEquals("Platform update in progress", platformUpdateSpoken(res, update(0, 0)))
    }

    @Test
    @Config(qualifiers = "de")
    fun spokenGerman() {
        assertEquals("Plattform-Update läuft, 3 von 14 Knoten fertig", platformUpdateSpoken(res, update()))
        assertEquals("Plattform-Update läuft", platformUpdateSpoken(res, update(0, 0)))
    }

    @Test
    fun rowEnglish() {
        assertEquals("Updating · 3 of 14", platformUpdateRow(res, update()))
        assertEquals("Updating", platformUpdateRow(res, update(0, 0)))
    }

    @Test
    @Config(qualifiers = "de")
    fun rowGerman() {
        assertEquals("Update läuft · 3 von 14", platformUpdateRow(res, update()))
        assertEquals("Update läuft", platformUpdateRow(res, update(0, 0)))
    }

    /** Keine Mehrzahlregel: „1 of 1 nodes done“. */
    @Test
    fun noPluralRule() {
        assertEquals("Platform update in progress · 1 of 1 nodes done", platformUpdateHeadline(res, update(1, 1)))
        assertEquals("1 of 1 done", platformUpdateCardProgress(res, update(1, 1)))
    }

    @Test
    fun cardTitleAndProgress() {
        assertEquals("Platform update", platformUpdateCardTitle(res))
        assertEquals("3 of 14 done", platformUpdateCardProgress(res, update()))
        assertEquals("", platformUpdateCardProgress(res, update(0, 0)))
    }

    @Test
    @Config(qualifiers = "de")
    fun cardTitleAndProgressGerman() {
        assertEquals("Plattform-Update", platformUpdateCardTitle(res))
        assertEquals("3 von 14 fertig", platformUpdateCardProgress(res, update()))
        assertEquals("", platformUpdateCardProgress(res, update(0, 0)))
    }

    /** Beginn wie an den Pods („since 5:21 PM“, deutsch „seit 17:21“); ohne Beginn leer. */
    @Test
    fun cardSince() {
        val en = TimeStyle(Locale.US, ZoneOffset.UTC, use24Hour = false)
        assertEquals("since 5:21 PM", platformUpdateCardSince(res, update(), updateNow, en))
        assertEquals("", platformUpdateCardSince(res, update(since = null), updateNow, en))
    }

    @Test
    @Config(qualifiers = "de")
    fun cardSinceGerman() {
        val de = TimeStyle(Locale.GERMANY, ZoneOffset.UTC, use24Hour = true)
        assertEquals("seit 17:21", platformUpdateCardSince(res, update(), updateNow, de))
        assertEquals("", platformUpdateCardSince(res, update(since = null), updateNow, de))
    }

    /** TalkBack am großen Licht: Blau heißt „Plattform-Update läuft“, die anderen wie bisher. */
    @Test
    fun displayNames() {
        assertEquals("Platform update in progress", displayName(res, DisplayLight.UPDATING))
        assertEquals(lightName(res, Light.RED), displayName(res, DisplayLight.RED))
        assertEquals(lightName(res, Light.GREEN), displayName(res, DisplayLight.GREEN))
    }

    private fun argb(c: androidx.compose.ui.graphics.Color) = c.toArgb().toLong() and 0xFFFFFFFFL
    private fun hex(rgb: Long) = 0xFF000000L or rgb

    /** Startwerte aus dem Entwurf, hell und dunkel (iOS: dieselben): Himmelblau, nicht das Blauviolett von „schläft“. */
    @Test
    fun skyBlueValuesFromTheDesign() {
        for (dark in listOf(false, true)) {
            val st = LightStyle.updating(dark)
            assertEquals("Kern", hex(0x0EA5E9), argb(st.core))
            assertEquals("Symbolfarbe", hex(0x082F49), argb(st.symbolColor))
            assertEquals("Kopf", hex(if (dark) 0x082F49 else 0xE0F2FE), argb(st.headerBackground))
            assertEquals("Kopfschrift", hex(if (dark) 0xE0F2FE else 0x0F172A), argb(st.headerText))
            assertEquals("Zweitschrift", hex(if (dark) 0x7DD3FC else 0x0369A1), argb(st.headerSecondary))
            assertEquals("Kachel", hex(if (dark) 0x0C4A6E else 0xFFFFFF), argb(st.tileBackground))
            assertEquals("Punkt", hex(if (dark) 0x38BDF8 else 0x0284C7), argb(st.dot))
            assertNotEquals(argb(LightStyle.sleeping(dark).core), argb(st.core))
            assertNotEquals(argb(LightStyle.sleeping(dark).dot), argb(st.dot))
        }
    }

    /** Zwei kreisende Pfeile als eigenes Symbol, die Farbe ist nie das einzige Zeichen. */
    @Test
    fun updatingStyleHasACirclingArrowsSymbol() {
        assertNotNull(LightStyle.updating(false).symbol)
        assertEquals("PlatformUpdate", LightStyle.updating(false).symbol?.name)
    }

    /** Blau gilt als Darstellung nur für den Anzeigezustand; Rot mit Update bleibt rot. */
    @Test
    fun styleFollowsTheDisplay() {
        assertEquals(LightStyle.updating(false), LightStyle.of(DisplayLight.UPDATING, false))
        assertEquals(LightStyle.of(Light.RED, true), LightStyle.of(DisplayLight.RED, true))
        assertEquals(LightStyle.of(Light.GREY, false), LightStyle.of(DisplayLight.GREY, false))
    }

    /** In der Anzeige bleibt „3 von 14“ zusammen (geschützte Leerzeichen); sonst ändert sich nichts (wie iOS). */
    @Test
    fun unbreakableKeepsTheNumberGroupTogether() {
        val nb = "\u00A0"
        assertEquals("Update läuft · 3${nb}von${nb}14", unbreakable("Update läuft · 3 von 14"))
        assertEquals("Updating · 3${nb}of${nb}14", unbreakable("Updating · 3 of 14"))
        assertEquals("Plattform-Update läuft", unbreakable("Plattform-Update läuft"))
    }

    private val eol = Instant.parse("2027-02-28T00:00:00Z")
    private val versions = ClusterInfo("v1.35.6", supportEnds = eol, listTime = eol)
    private val versionCounts = listOf(VersionCount("v1.35.6", 12), VersionCount("v1.35.4", 1))

    @Test
    fun versionTextsEnglish() {
        assertEquals("New patch: v1.35.12", versionPatch(res, versions.copy(newerPatch = "1.35.12"), eol))
        assertEquals("Latest patch", versionPatch(res, versions, eol))
        assertEquals("Supported until Feb 28, 2027", versionSupport(res, versions, eol))
        assertEquals("Support ended on Feb 28, 2027", versionSupport(res, versions, eol.plusSeconds(86_400)))
        assertEquals("12 nodes: v1.35.6, 1 node: v1.35.4", versionLinesSpoken(res, versionCounts, 0))
    }

    /** Der letzte Tag ist als UTC-Tag gemeint: Westlich davon steht nicht der Vortag da. */
    @Test
    fun supportDayWestOfUtc() {
        val before = java.util.TimeZone.getDefault()
        try {
            java.util.TimeZone.setDefault(java.util.TimeZone.getTimeZone("America/Los_Angeles"))
            assertEquals("Supported until Feb 28, 2027", versionSupport(res, versions, eol))
        } finally {
            java.util.TimeZone.setDefault(before)
        }
    }

    @Config(qualifiers = "de")
    @Test
    fun versionTextsGerman() {
        assertEquals("Neuer Patch: v1.35.12", versionPatch(res, versions.copy(newerPatch = "1.35.12"), eol))
        assertEquals("Support bis 28.02.2027", versionSupport(res, versions, eol))
        val gke = versions.copy(managed = true)
        assertNull(versionPatch(res, gke, eol))
        assertEquals("Support des Kubernetes-Projekts bis 28.02.2027", versionSupport(res, gke, eol))
        assertEquals("Support des Kubernetes-Projekts endete am 28.02.2027", versionSupport(res, gke, eol.plusSeconds(86_400)))
        assertNull("ohne Liste", versionSupport(res, versions.copy(supportEnds = null), eol))
        assertEquals(listOf("12 × v1.35.6", "1 × v1.35.4", "+2 weitere"), versionLines(res, versionCounts, 2))
    }
}
