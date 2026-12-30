package io.github.marcobockelbrink.kubepulse.ui

import androidx.compose.foundation.layout.requiredWidth
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.unit.dp
import io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule
import androidx.compose.ui.test.assertIsSelected
import android.app.Application
import android.content.Intent
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsOff
import androidx.compose.ui.test.assertIsOn
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.assertHasClickAction
import androidx.compose.ui.test.assertHasNoClickAction
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performTextReplacement
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertIsEnabled
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performScrollToNode
import androidx.test.core.app.ApplicationProvider
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.CrashingPod
import io.github.marcobockelbrink.kubepulse.core.NodeNotice
import io.github.marcobockelbrink.kubepulse.core.NodeResourceUse
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.ResourceUse
import io.github.marcobockelbrink.kubepulse.core.StuckPod
import io.github.marcobockelbrink.kubepulse.core.StuckRollout
import io.github.marcobockelbrink.kubepulse.core.RolloutReason
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.NotReadyNode
import io.github.marcobockelbrink.kubepulse.model.AppLock
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.LockReason
import io.github.marcobockelbrink.kubepulse.model.LockSettings
import io.github.marcobockelbrink.kubepulse.model.ScreenLock
import io.github.marcobockelbrink.kubepulse.model.testConfig
import io.github.marcobockelbrink.kubepulse.model.PushState
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.model.FakeNotifications
import io.github.marcobockelbrink.kubepulse.model.FakeRelay
import io.github.marcobockelbrink.kubepulse.push.PushServices
import io.github.marcobockelbrink.kubepulse.agent.PushAvailability
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.Dispatchers
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import java.time.Duration
import java.time.Instant
import java.util.UUID
import androidx.compose.ui.test.hasContentDescription
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind

@RunWith(RobolectricTestRunner::class)
class ScreensTest {
    @get:Rule
    val compose = createComposeRule()

    private val app: Application = ApplicationProvider.getApplicationContext()
    private fun s(id: Int) = app.getString(id)
    private val ui = UiEnv()

    @After
    fun tearDown() = ui.close()

    @Test
    fun welcomeShowsAddAndDemo() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.overview_no_clusters)).assertExists()
        compose.onNodeWithText(s(R.string.overview_add_first)).assertExists()
        compose.onNodeWithText(s(R.string.demo_start)).assertExists()
    }

    @Test
    fun demoShowsBannerAndThreeClusters() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.demo_banner)).assertIsDisplayed()
        compose.onNodeWithText(s(R.string.demo_add_own)).assertExists()
        compose.onNodeWithText(s(R.string.demo_end)).assertExists()
        for (name in listOf("Production", "Staging", "docker-lab")) {
            compose.onNodeWithText(name, substring = false).assertExists()
        }

        compose.onNodeWithText(s(R.string.demo_end)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_banner)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.overview_no_clusters)).assertExists()
    }

    @Test
    fun settingsOffersDemoWhileClustersExist() {
        ui.seed(testConfig("Echt"))
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText("Echt").assertExists()

        compose.onNodeWithContentDescription(s(R.string.settings_title)).performClick()
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_banner)).assertExists()
        assertTrue(model.isDemo.value)
    }

    @Test
    fun detailShowsNotReadyNodesAndCrashingPods() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()

        // Produktion ist rot: worker-4 nicht bereit
        compose.onNodeWithText("Production").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.detail_nodes)).assertExists()
        compose.onNodeWithText("worker-4").assertExists()
        compose.onNodeWithText("KubeletNotReady").assertExists()
        compose.onNodeWithContentDescription(s(R.string.nav_back)).performClick()
        compose.waitForIdle()

        // Staging ist gelb: crashende Pods mit Namespace
        compose.onNodeWithText("Staging").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.detail_problem_pods)).assertExists()
        compose.onNodeWithText("api-7f9c4d8b6-x2kqp").assertExists()
        // … mit Angaben zum Absturz, hängenden Pods und einem Hinweis am Node
        compose.onNodeWithText("OOMKilled · Exit 137 · 14 restarts").assertExists()
        compose.onNodeWithText("loki-0").assertExists()
        // Uhrzeit statt Dauer (die Demo-Uhr läuft mit der echten Zeit, deshalb nur der Anfang)
        compose.onNodeWithText("fits on no node · since ", substring = true).assertExists()
        compose.onNodeWithText("worker-6c8d5f7b9-hq4zt").assertExists()
        compose.onNodeWithText("worker-2").assertExists()
        compose.onNodeWithText("memory pressure").assertExists()
        // 25 + 2 Pods mit Problemen, davon 20 + 2 gelistet
        compose.onNodeWithText("+5 more").assertExists()
    }

    private val problemNow: Instant = Instant.now()

    /** Wie im Entwurf: owncloud mit drei Pods (zwei stürzen ab, einer hängt), monitoring mit einem hängenden. */
    private fun problemPulse() = PulseSnapshot(
        status = PulseStatus.YELLOW,
        intervalSeconds = 15,
        podsTotal = 40,
        podsRunning = 36,
        nodesTotal = 6,
        nodesReady = 6,
        crashingPods = listOf(
            CrashingPod(
                "owncloud", "appregistry-7d65-vghjm", 4, problemNow.minusSeconds(180),
                reason = "OOMKilled", exitCode = 137, container = "registry", image = "registry.example.org/appregistry:1.4",
            ),
            CrashingPod("owncloud", "authmachine-84ff-qcpqs", 1, null, reason = "Completed", exitCode = 0),
        ),
        podsCrashing = 2,
        stuckPods = listOf(
            StuckPod("monitoring", "loki-0", "Unschedulable", "", "", problemNow.minusSeconds(60 * 20)),
            StuckPod("owncloud", "collaboration-6fd4-mb7x", "ImagePullBackOff", "collab", "registry.example.org/collab:9", problemNow.minusSeconds(60 * 7)),
        ),
        podsStuck = 2,
    )

    /** „since 12:31 PM“ für einen Zeitpunkt [secondsAgo] vor [problemNow], so wie das Gerät Zeiten schreibt. */
    private fun since(secondsAgo: Long) = sinceText(app.resources, problemNow.minusSeconds(secondsAgo), problemNow, TimeStyle.of(app))!!

    /** [time] legt Sprache, Zeitzone und 12-/24-Stunden-Format fest; ohne gilt, was das Gerät sagt. */
    private fun showDetail(pulse: PulseSnapshot, now: Instant = problemNow, time: TimeStyle? = null) {
        val r = row(ClusterState.Live(pulse, now))
        compose.setContent {
            KubePulsTheme { ClusterDetail(r, now, isDemo = false, busy = false, onBack = {}, onRenew = {}, onRemove = {}, timeStyle = time) }
        }
        compose.waitForIdle()
    }

    /** Samstag, 12.12.2026, 13:00 Uhr in Berlin. */
    private val fixedNow: Instant = Instant.parse("2026-12-12T12:00:00Z")
    private val berlin24 = TimeStyle(java.util.Locale.US, java.time.ZoneId.of("Europe/Berlin"), use24Hour = true)

    /** Zeiten stehen so da, wie sie hier stehen: heute nur die Uhrzeit, sonst mit Datum, in einem anderen Jahr mit Jahr. */
    @Test
    fun detailShowsSinceAsClockTime() {
        val pulse = problemPulse().copy(
            crashingPods = listOf(
                CrashingPod("owncloud", "appregistry-7d65-vghjm", 4, Instant.parse("2026-12-11T22:05:00Z"), container = "registry"),
            ),
            stuckPods = listOf(
                StuckPod("monitoring", "loki-0", "Unschedulable", "", "", Instant.parse("2026-12-12T11:31:00Z")),
                StuckPod("owncloud", "collaboration-6fd4-mb7x", "ImagePullBackOff", "", "", Instant.parse("2025-12-12T11:31:00Z")),
                // Uhr des Agenten geht vor: steht da wie jede andere Zeit.
                StuckPod("owncloud", "future-1", "ContainerCreating", "", "", Instant.parse("2026-12-12T17:45:00Z")),
                // Unsinnige Zeit: keine Zeit, kein Absturz.
                StuckPod("owncloud", "broken-1", "CreateContainerError", "", "", Instant.MAX),
            ),
        )
        showDetail(pulse, now = fixedNow, time = berlin24)

        compose.onNodeWithText("fits on no node · since 12:31").assertExists()
        compose.onNodeWithText("image cannot be pulled · since Dec 12, 2025, 12:31").assertExists()
        compose.onNodeWithText("container is not being created (e.g. missing volume) · since 18:45").assertExists()
        compose.onNodeWithText("container does not start").assertExists()
        compose.onNodeWithText("appregistry-7d65-vghjm").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText("Container: registry · since Dec 11, 23:05").assertExists()
    }

    /** Die Liste bleibt stehen, während die Zeit läuft; wechselt der Tag, bekommen die Zeiten ihr Datum. */
    @Test
    fun detailAddsTheDateWhenTheDayChanges() {
        val pulse = problemPulse().copy(
            crashingPods = emptyList(),
            stuckPods = listOf(StuckPod("monitoring", "loki-0", "Unschedulable", "", "", Instant.parse("2026-12-12T11:31:00Z"))),
        )
        var now by mutableStateOf(fixedNow)
        val r = row(ClusterState.Live(pulse, fixedNow))
        compose.setContent {
            KubePulsTheme { ClusterDetail(r, now, isDemo = false, busy = false, onBack = {}, onRenew = {}, onRemove = {}, timeStyle = berlin24) }
        }
        compose.waitForIdle()
        compose.onNodeWithText("fits on no node · since 12:31").assertExists()

        now = fixedNow.plusSeconds(1)
        compose.waitForIdle()
        compose.onNodeWithText("fits on no node · since 12:31").assertExists()

        now = Instant.parse("2026-12-12T23:00:01Z") // Berlin: 13.12., 00:00:01
        compose.waitForIdle()
        compose.onNodeWithText("fits on no node · since Dec 12, 12:31").assertExists()

        now = Instant.parse("2027-01-01T08:00:00Z")
        compose.waitForIdle()
        compose.onNodeWithText("fits on no node · since Dec 12, 2026, 12:31").assertExists()
    }

    /** Riesige Zahlen (kaputter Agent): Kachel, Grund und „+N weitere“ zeigen große Zahlen, nie negative oder nichts. */
    @Test
    fun detailSurvivesHugeCounts() {
        showDetail(problemPulse().copy(podsCrashing = Int.MAX_VALUE, podsStuck = Int.MAX_VALUE))
        compose.onNodeWithText("2147483647").assertExists()
        compose.onNodeWithText("-2").assertDoesNotExist()
        compose.onNodeWithText("+2147483647 more").assertExists()
        compose.onNodeWithText("Yellow · 2147483647 pods crashing, 2147483647 pods stuck").assertExists()
    }

    /** Übersicht über mehrere Cluster mit riesigen Zahlen: die Summe läuft nicht über, es bleibt bei Problemen. */
    @Test
    fun overviewSurvivesHugeCounts() {
        val huge = row(ClusterState.Live(problemPulse().copy(podsCrashing = Int.MAX_VALUE, podsStuck = Int.MAX_VALUE, nodesReady = Int.MAX_VALUE), problemNow))
        compose.setContent {
            KubePulsTheme {
                OverviewScreen(
                    listOf(huge, huge), io.github.marcobockelbrink.kubepulse.core.DisplayLight.YELLOW, problemNow,
                    refreshing = false, onRefresh = {}, onOpen = {}, onSettings = {}, onAdd = {}, onStartDemo = {},
                )
            }
        }
        compose.waitForIdle()
        compose.onNodeWithText("2 clusters · 2147483647 nodes ready · 2147483647 pods crashing, 2147483647 pods stuck · 2 not green").assertExists()
        compose.onNodeWithText(s(R.string.overview_no_crashes), substring = true).assertDoesNotExist()
    }

    /** Zwei bald ablaufende Zertifikate (Schlüssel mit Anzahl in der Übersicht), oder [total] weitere. */
    private fun soonExpiringCerts(total: Int = 2) = certCheck(
        listOf(certEntry("apiserver", "10.0.0.10:6443", Duration.ofDays(5)), certEntry("webhook", "cert-manager", Duration.ofDays(20))),
        total = total,
    )

    /** Übersicht mit genau dieser Zeile; gibt eine Breite in dp für einen Knoten zurück (für die Layout-Tests). */
    private fun showOverviewLine(name: String, pulse: PulseSnapshot): (androidx.compose.ui.semantics.SemanticsNode) -> androidx.compose.ui.unit.Dp {
        val now = Instant.now()
        val record = ClusterRecord(testConfig(name), now, now.plus(Duration.ofDays(30)), "alice", null)
        val state = ClusterState.Live(pulse, problemNow)
        val r = ClusterRow(record, state, io.github.marcobockelbrink.kubepulse.core.light(state, now))
        compose.setContent {
            KubePulsTheme {
                OverviewScreen(
                    listOf(r), io.github.marcobockelbrink.kubepulse.core.DisplayLight.YELLOW, problemNow,
                    refreshing = false, onRefresh = {}, onOpen = {}, onSettings = {}, onAdd = {}, onStartDemo = {},
                )
            }
        }
        compose.waitForIdle()
        val density = compose.onNodeWithText(name, useUnmergedTree = true).fetchSemanticsNode().layoutInfo.density
        return { node -> with(density) { node.boundsInRoot.width.toDp() } }
    }

    private fun nameNode(name: String) = compose.onNodeWithText(name, useUnmergedTree = true).fetchSemanticsNode()

    /**
     * Ein langer Status rechts verdrängt den Cluster-Namen nicht: Der Name bleibt sichtbar (im Emulator zeigte die
     * Zeile von „Staging“ nur Punkt, Schlüssel und Status, der Name hatte die Breite 0).
     */
    @Test
    @org.robolectric.annotation.Config(qualifiers = "w411dp-h914dp")
    @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE) // echte Textbreiten
    fun overviewKeepsNameVisibleNextToLongStatus() {
        // Riesige Zahlen: Der Status ist länger als die Zeile, egal wie breit die Schrift gemessen wird.
        val width = showOverviewLine(
            "Produktion",
            problemPulse().copy(podsCrashing = Int.MAX_VALUE, podsStuck = Int.MAX_VALUE, stuckRollouts = listOf(webRollout), certs = soonExpiringCerts()),
        )
        val name = width(nameNode("Produktion"))
        assertTrue("Name ist $name breit, erwartet mindestens 48 dp", name >= 48.dp)
    }

    /**
     * Ein langer Name verdrängt weder die Symbole (Zertifikate mit Anzahl, Agent-Update) noch den Pfeil, auch auf einem
     * schmalen Gerät; gekürzt wird der Name (Review des Fixes für den verdrängten Namen).
     */
    @Test
    @org.robolectric.annotation.Config(qualifiers = "w360dp-h780dp")
    @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE) // echte Textbreiten
    fun overviewLongNameKeepsBadgesVisible() {
        val long = "production-eu-central-1-gke-cluster"
        val width = showOverviewLine(long, problemPulse().copy(certs = soonExpiringCerts(), agentVersion = "0.0.1"))
        val cert = width(compose.onNodeWithContentDescription(certBadge(app.resources, 2), useUnmergedTree = true).fetchSemanticsNode())
        assertTrue("Zertifikats-Symbol samt Anzahl: $cert", cert >= 20.dp)
        val update = width(compose.onNodeWithContentDescription(s(R.string.overview_agent_update), useUnmergedTree = true).fetchSemanticsNode())
        assertTrue("Agent-Update-Symbol: $update", update >= 18.dp)
        val name = width(nameNode(long))
        assertTrue("Name bleibt sichtbar: $name", name >= 48.dp)
        val arrow = width(compose.onNodeWithTag("kp.overview.arrow", useUnmergedTree = true).fetchSemanticsNode())
        assertTrue("Pfeil: $arrow", arrow >= 20.dp)
    }

    /**
     * Doppelte Schriftgröße, alle drei Symbole mit dreistelligen Zahlen auf einem schmalen Gerät: Der Name behält eine
     * Mindestbreite und der Pfeil bleibt (Codacy-Hinweis auf PR #155).
     */
    @Test
    @org.robolectric.annotation.Config(qualifiers = "w380dp-h780dp", fontScale = 2.0f) // 380 dp: hier quetschte die erste Fassung das Zertifikats-Symbol auf 5 dp
    @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE) // echte Textbreiten
    fun overviewLargeFontKeepsNameVisible() {
        val vuln = io.github.marcobockelbrink.kubepulse.core.Vulnerability(
            "CVE-2025-1767", "kubelet", io.github.marcobockelbrink.kubepulse.core.CveLevel.HIGH, emptyList(), emptyList(), null, managed = false,
        )
        val cve = io.github.marcobockelbrink.kubepulse.core.CveCheck(
            io.github.marcobockelbrink.kubepulse.core.CveState.OK, problemNow, listOf(vuln), 999,
        )
        val width = showOverviewLine("Staging", problemPulse().copy(certs = soonExpiringCerts(total = 999), cve = cve, agentVersion = "0.0.1"))
        val name = width(nameNode("Staging"))
        assertTrue("Name bei großer Schrift: $name", name >= 48.dp)
        val arrow = width(compose.onNodeWithTag("kp.overview.arrow", useUnmergedTree = true).fetchSemanticsNode())
        assertTrue("Pfeil bei großer Schrift: $arrow", arrow >= 20.dp)
        // Jedes Symbol ist ganz zu sehen oder fehlt ganz, keines gequetscht; die Zeile wird dadurch nicht höher.
        val nameNode = nameNode("Staging")
        for (badge in listOf("certificate", s(R.string.overview_agent_update))) {
            val node = compose.onNodeWithContentDescription(badge, substring = true, useUnmergedTree = true).fetchSemanticsNode()
            val w = width(node)
            assertTrue("$badge: ganz oder gar nicht, ist $w", w == 0.dp || w >= 18.dp)
            assertTrue("$badge: nicht höher als der Name", node.boundsInRoot.height <= nameNode.boundsInRoot.height)
        }
    }

    /** Namen, von denen nach dem Säubern nichts übrig ist: „–“ statt einer leeren Zeile, auch in der Ansage. */
    @Test
    fun detailShowsDashForEmptyNames() {
        showDetail(
            problemPulse().copy(
                nodesTotal = 6,
                nodesReady = 5,
                notReadyNodes = listOf(NotReadyNode("", null, "KubeletNotReady")),
                crashingPods = listOf(CrashingPod("", "", 2, null)),
                stuckPods = emptyList(),
                nodeNotices = listOf(NodeNotice("", diskPressure = true)),
                nodesNoticed = 1,
                resources = ResourceUse(pods = 7),
                nodeResources = listOf(NodeResourceUse("", ResourceUse())),
            ),
        )
        compose.onNodeWithContentDescription("–, 1 pod with problems").assertExists()
        // Node nicht bereit, Node mit Hinweis, Pod-Zeile.
        assertEquals(3, compose.onAllNodesWithText("–").fetchSemanticsNodes().size)
        compose.onNodeWithContentDescription("–: CPU no data, RAM no data").assertExists()
    }

    /** Aufgeklappte Zeilen bleiben aufgeklappt, wenn das Gerät gedreht wird. */
    @Test
    fun expandedRowsSurviveRotation() {
        val restoration = androidx.compose.ui.test.junit4.StateRestorationTester(compose)
        val r = row(ClusterState.Live(problemPulse(), fixedNow))
        restoration.setContent {
            KubePulsTheme { ClusterDetail(r, fixedNow, isDemo = false, busy = false, onBack = {}, onRenew = {}, onRemove = {}, timeStyle = berlin24) }
        }
        compose.onNodeWithText("appregistry-7d65-vghjm").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText("Image: registry.example.org/appregistry:1.4").assertExists()

        restoration.emulateSavedInstanceStateRestore()
        compose.waitForIdle()
        compose.onNodeWithText("Image: registry.example.org/appregistry:1.4").assertExists()
        // Die anderen Zeilen bleiben zu.
        compose.onNodeWithText("Image: registry.example.org/collab:9").assertDoesNotExist()
    }

    @Test
    fun detailGroupsProblemPodsByNamespace() {
        showDetail(problemPulse())

        compose.onNodeWithText(s(R.string.detail_problem_pods)).assertExists()
        // Gruppen mit Anzahl, auch für TalkBack als eine Ansage
        compose.onNodeWithContentDescription("owncloud, 3 pods with problems").assertExists()
        compose.onNodeWithContentDescription("monitoring, 1 pod with problems").assertExists()

        // Abstürzend: Grund · Exit-Code · Neustarts; Exit-Code 0 wird gezeigt
        compose.onNodeWithText("appregistry-7d65-vghjm").assertExists()
        compose.onNodeWithText("OOMKilled · Exit 137 · 4 restarts").assertExists()
        compose.onNodeWithText("Completed · Exit 0 · 1 restart").assertExists()
        assertEquals(2, compose.onAllNodesWithText(s(R.string.detail_pod_crashing)).fetchSemanticsNodes().size)

        // Hängend: Grund in Alltagssprache · seit
        assertEquals(2, compose.onAllNodesWithText(s(R.string.detail_pod_stuck)).fetchSemanticsNodes().size)
        compose.onNodeWithText("image cannot be pulled · ${since(60 * 7)}").assertExists()
        compose.onNodeWithText("fits on no node · ${since(60 * 20)}").assertExists()

        // Die dritte Kachel zählt alle Pods mit Problemen.
        compose.onNodeWithText("4").assertExists()
        compose.onNodeWithText(s(R.string.detail_pods_problems)).assertExists()
        compose.onNodeWithText("Yellow · 2 pods crashing, 2 pods stuck").assertExists()
    }

    /** Zahlen kleiner als die Listen (widersprüchliche Daten): Kachel und Grund zählen die gelisteten Pods. */
    @Test
    fun detailCountsListedPodsWhenTheNumbersAreMissing() {
        showDetail(problemPulse().copy(podsCrashing = 0, podsStuck = 0))
        compose.onNodeWithText(s(R.string.detail_problem_pods)).assertExists()
        compose.onNodeWithText("4").assertExists()
        compose.onNodeWithText(s(R.string.detail_pods_problems)).assertExists()
        compose.onNodeWithText("Yellow · 2 pods crashing, 2 pods stuck").assertExists()
        compose.onNodeWithText("more", substring = true).assertDoesNotExist()
    }

    @Test
    fun tappingProblemPodShowsContainerAndImage() {
        showDetail(problemPulse())

        compose.onNodeWithText("Container: registry · ${since(180)}").assertDoesNotExist()
        compose.onNodeWithText("appregistry-7d65-vghjm").performScrollTo().assertHasClickAction().performClick()
        compose.waitForIdle()
        compose.onNodeWithText("Container: registry · ${since(180)}").assertExists()
        compose.onNodeWithText("Image: registry.example.org/appregistry:1.4").assertExists()
        // Nur die angetippte Zeile klappt auf.
        compose.onNodeWithText("Container: collab").assertDoesNotExist()

        compose.onNodeWithText("collaboration-6fd4-mb7x").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText("Container: collab").assertExists()
        compose.onNodeWithText("Image: registry.example.org/collab:9").assertExists()

        // Noch einmal tippen klappt wieder zu.
        compose.onNodeWithText("appregistry-7d65-vghjm").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText("Container: registry · ${since(180)}").assertDoesNotExist()

        // Ohne Container, Image und Zeit gibt es nichts aufzuklappen.
        compose.onNodeWithText("authmachine-84ff-qcpqs").assertHasNoClickAction()
        compose.onNodeWithText("loki-0").assertHasNoClickAction()
    }

    /** Mehr Pods als gelistet: eine Zeile „+N weitere“ für abstürzende und hängende zusammen. */
    @Test
    fun detailCountsProblemPodsBeyondTheLists() {
        showDetail(problemPulse().copy(podsCrashing = 5, podsStuck = 30))
        compose.onNodeWithText("+31 more").assertExists()
        compose.onNodeWithText("Yellow · 5 pods crashing, 30 pods stuck").assertExists()
    }

    @Test
    fun detailShowsNodeNotices() {
        showDetail(
            problemPulse().copy(
                nodeNotices = listOf(
                    NodeNotice("worker-1", memoryPressure = true, unschedulable = true),
                    NodeNotice("worker-2", diskPressure = true, pidPressure = true),
                ),
                nodesNoticed = 5,
            ),
        )
        // Hinweise ändern nichts daran, dass alle Nodes bereit sind.
        compose.onNodeWithText(s(R.string.detail_all_nodes_ready)).assertExists()
        compose.onNodeWithText("worker-1").assertExists()
        // Mehrere Hinweise mit Komma getrennt, wie auf dem iPhone.
        compose.onNodeWithText("memory pressure, cordoned").assertExists()
        compose.onNodeWithText("disk pressure, PID pressure").assertExists()
        compose.onNodeWithText("+3 more").assertExists()
    }

    /** Älterer Agent: keine Angaben zum Absturz, keine hängenden Pods, keine Hinweise – nichts davon erscheint. */
    @Test
    fun detailForOldAgentShowsNoNewDetails() {
        val old = PulseSnapshot(
            status = PulseStatus.YELLOW,
            intervalSeconds = 15,
            podsRunning = 10,
            nodesTotal = 3,
            nodesReady = 3,
            crashingPods = listOf(CrashingPod("shop", "web-7d9f", 12, problemNow.minusSeconds(240)), CrashingPod("shop", "job-1", 1, null)),
            podsCrashing = 2,
        )
        showDetail(old)

        compose.onNodeWithText(s(R.string.detail_crashing_pods)).assertExists()
        compose.onNodeWithText(s(R.string.detail_problem_pods)).assertDoesNotExist()
        compose.onNodeWithText("Yellow · 2 pods crashing").assertExists()
        // „crashing“ steht in der Kachel und in beiden Pod-Zeilen (im Englischen dasselbe Wort).
        assertEquals(3, compose.onAllNodesWithText(s(R.string.detail_pods_crashing)).fetchSemanticsNodes().size)
        compose.onNodeWithText(s(R.string.detail_pods_problems)).assertDoesNotExist()
        compose.onNodeWithText("12 restarts").assertExists()
        compose.onNodeWithText("1 restart").assertExists()
        compose.onNodeWithText("Exit", substring = true).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.detail_pod_stuck)).assertDoesNotExist()
        compose.onNodeWithText("Container", substring = true).assertDoesNotExist()
        // Die Zeit des letzten Absturzes steht weiter da, nach dem Antippen.
        compose.onNodeWithText("web-7d9f").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(since(240)).assertExists()
        compose.onNodeWithText("Image", substring = true).assertDoesNotExist()
    }

    private val webRollout = StuckRollout(
        "owncloud", "web", "Deployment", RolloutReason.NOT_READY, ready = 1, updated = 3, desired = 3, restarts = 0, since = problemNow.minusSeconds(60 * 15),
    )

    /** Hängende Rollouts stehen in einem eigenen Abschnitt: Name, Art, Grund, darunter Namespace und seit wann. */
    @Test
    fun detailShowsStuckRollouts() {
        showDetail(
            problemPulse().copy(
                stuckRollouts = listOf(webRollout),
                rolloutsStuck = 3,
                crashingPods = problemPulse().crashingPods.mapIndexed { i, p -> if (i == 0) p.copy(rollout = "web") else p },
            ),
        )
        compose.onNodeWithText(s(R.string.detail_rollouts)).assertExists()
        compose.onNodeWithText("web").assertExists()
        compose.onNodeWithText("Deployment").assertExists()
        compose.onNodeWithText("Rollout of web is stuck: new pods do not become ready (1 of 3)").assertExists()
        compose.onNodeWithText("owncloud · ${since(60 * 15)}").assertExists()
        compose.onNodeWithText("+2 more").assertExists()
        // Der crashende Pod verweist auf seinen Rollout.
        compose.onNodeWithText("OOMKilled · Exit 137 · 4 restarts · part of rollout web").assertExists()
        // Der Grund nennt alle hängenden Rollouts (gelistete und weitere); die Pod-Kachel zählt sie nicht.
        compose.onNodeWithText("Yellow · 2 pods crashing, 2 pods stuck, 3 rollouts stuck").assertExists()
    }

    /** Ohne hängende Rollouts (auch ältere Agenten) gibt es den Abschnitt nicht. */
    @Test
    fun detailWithoutRolloutsHasNoRolloutSection() {
        showDetail(problemPulse())
        compose.onNodeWithText(s(R.string.detail_rollouts)).assertDoesNotExist()
    }

    /** Grüner Cluster: wie bisher „No crashing pods“. */
    @Test
    fun detailWithoutProblemsStaysAsBefore() {
        showDetail(PulseSnapshot(status = PulseStatus.GREEN, intervalSeconds = 15, podsRunning = 10, nodesTotal = 3, nodesReady = 3))
        compose.onNodeWithText(s(R.string.detail_crashing_pods)).assertExists()
        compose.onNodeWithText(s(R.string.detail_no_crashing_pods)).assertExists()
        compose.onNodeWithText(s(R.string.detail_all_nodes_ready)).assertExists()
    }

    private val gib = 1024L * 1024 * 1024

    private fun nodeUse(cpuUsed: Long?, memoryUsed: Long?) = ResourceUse(
        cpuCapacityMilli = 8_000, cpuRequestedMilli = 6_400, cpuUsedMilli = cpuUsed,
        memoryCapacityBytes = 32 * gib, memoryRequestedBytes = 24 * gib, memoryUsedBytes = memoryUsed,
        pods = 84, podsCapacity = 110,
    )

    /** Sechs Nodes, der Agent listet hier nur zwei: einer misst den Verbrauch, einer nicht. */
    private fun loadPulse() = problemPulse().copy(
        resources = ResourceUse(
            cpuCapacityMilli = 48_000, cpuRequestedMilli = 30_240, cpuUsedMilli = 20_160,
            memoryCapacityBytes = 192 * gib, memoryRequestedBytes = 156 * gib, memoryUsedBytes = 174 * gib,
            pods = 212, podsCapacity = 550,
        ),
        nodeResources = listOf(
            NodeResourceUse("node-1", nodeUse(cpuUsed = 3_840, memoryUsed = 28 * gib)),
            NodeResourceUse("node-2", nodeUse(cpuUsed = null, memoryUsed = null)),
        ),
    )

    /** Drei Tachos für den Cluster und je Node eine Zeile; jeder Tacho und jede Zeile ist eine Ansage. */
    @Test
    fun detailShowsGaugesAndNodeLoad() {
        showDetail(loadPulse())

        compose.onNodeWithText(s(R.string.resources_title)).assertExists()
        compose.onNodeWithContentDescription("CPU: 42 percent used, 63 percent requested, 20.2 of 48 cores").assertExists()
        compose.onNodeWithContentDescription("RAM: 91 percent used, 81 percent requested, 174 of 192 GiB").assertExists()
        compose.onNodeWithContentDescription("Pods: 39 percent used, 212 of 550").assertExists()

        compose.onNodeWithText(s(R.string.resources_per_node)).assertExists()
        compose.onNodeWithContentDescription("node-1: CPU 48 percent used, RAM 88 percent used").assertExists()
        compose.onNodeWithContentDescription("node-2: CPU 80 percent requested, RAM 75 percent requested").assertExists()
        compose.onNodeWithText("The 2 most loaded of 6 nodes").assertExists()
        // Die Tachos stehen über den Problemlisten, die Node-Liste (bis zu 20 Zeilen) darunter: Probleme bleiben oben.
        fun top(text: String) = compose.onNodeWithText(text).fetchSemanticsNode().positionInRoot.y
        val tops = listOf(R.string.resources_title, R.string.detail_nodes, R.string.detail_problem_pods, R.string.resources_per_node).map { top(s(it)) }
        assertEquals(tops.sorted(), tops)
    }

    /** Ohne Metrics-Server zeigen die Tachos die Reservierung und sagen es. */
    @Test
    fun detailWithoutMetricsShowsRequests() {
        val pulse = loadPulse()
        showDetail(pulse.copy(resources = pulse.resources!!.copy(cpuUsedMilli = null, memoryUsedBytes = null), nodeResources = emptyList()))

        compose.onNodeWithContentDescription("CPU: 63 percent requested, 30.2 of 48 cores, no metrics").assertExists()
        compose.onNodeWithContentDescription("RAM: 81 percent requested, 156 of 192 GiB, no metrics").assertExists()
        // Ohne Angaben je Node gibt es keine Node-Liste.
        compose.onNodeWithText(s(R.string.resources_per_node)).assertDoesNotExist()
    }

    /** Alle Nodes gelistet: kein Hinweis auf weitere. Ohne Kapazität steht „no data“ statt einer Zahl. */
    @Test
    fun detailWithAllNodesListedAndUnknownCapacity() {
        val pulse = loadPulse()
        showDetail(pulse.copy(nodesTotal = 2, nodesReady = 2, resources = ResourceUse(pods = 7)))

        compose.onNodeWithContentDescription("CPU: no data").assertExists()
        compose.onNodeWithContentDescription("Pods: no data").assertExists()
        compose.onNodeWithText("most loaded", substring = true).assertDoesNotExist()
    }

    /** Älterer Agent: keine Auslastung, also kein Abschnitt und keine Tachos. */
    @Test
    fun detailForOldAgentShowsNoGauges() {
        showDetail(problemPulse())

        compose.onNodeWithText(s(R.string.resources_title)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.resources_per_node)).assertDoesNotExist()
        assertEquals(0, compose.onAllNodes(hasContentDescription("CPU", substring = true)).fetchSemanticsNodes().size)
        assertEquals(0, compose.onAllNodes(hasContentDescription("RAM", substring = true)).fetchSemanticsNodes().size)
    }

    /** Demo: Staging misst den Verbrauch, worker-2 ist beim Speicher voll; docker-lab hat keine Messwerte. */
    @Test
    fun demoShowsLoad() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()

        compose.onNodeWithText("Staging").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithContentDescription("CPU: 47 percent used, 65 percent requested, 11.2 of 24 cores").assertExists()
        compose.onNodeWithContentDescription("worker-2: CPU 65 percent used, RAM 91 percent used").assertExists()
        compose.onNodeWithContentDescription(s(R.string.nav_back)).performClick()
        compose.waitForIdle()

        compose.onNodeWithText("docker-lab").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithContentDescription("CPU: 40 percent requested, 8 of 20 cores, no metrics").assertExists()
    }

    /** Demo: Staging zeigt den hängenden Rollout `web` (1 von 3 bereit). */
    @Test
    fun demoShowsStuckRollout() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()

        compose.onNodeWithText("Staging").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.detail_rollouts)).performScrollTo().assertExists()
        compose.onNodeWithText("Rollout of web is stuck: new pods do not become ready (1 of 3)").assertExists()
    }

    /** Demo: Produktion zeigt einen Fund (Schild in der Übersicht, Abschnitt im Detail, Link nur https). */
    @Test
    fun demoShowsVulnerabilities() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithContentDescription("1 vulnerability, highest: high", substring = true, useUnmergedTree = true).assertExists()

        compose.onNodeWithText("Production").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.cve_title)).performScrollTo().assertExists()
        compose.onNodeWithText("CVE-2025-1767").performScrollTo().assertExists()
        compose.onNodeWithText("1.31.2 (6 nodes) → fixed in 1.31.6").assertExists()
        compose.onNodeWithContentDescription("As of 2 h ago", useUnmergedTree = true).assertExists()
        compose.onNodeWithText(s(R.string.cve_details)).performScrollTo().performClick()
        val started: Intent = shadowOf(app).nextStartedActivity
        assertEquals(Intent.ACTION_VIEW, started.action)
        assertEquals("https://www.cve.org/CVERecord?id=CVE-2025-1767", started.dataString)
    }

    /** Schwelle: veraltete Liste gelb, Auswahl gesperrt bei Relay ohne Hinweise (mit Fußtext). */
    @Test
    fun staleListAndThresholdPicker() {
        val now = Instant.now()
        val cve = io.github.marcobockelbrink.kubepulse.core.CveCheck(
            io.github.marcobockelbrink.kubepulse.core.CveState.OK, now.minus(Duration.ofHours(30)), emptyList(), 0,
        )
        val r = row(ClusterState.Live(problemPulse().copy(cve = cve), now))
        compose.setContent {
            KubePulsTheme { ClusterDetail(r, now, isDemo = false, busy = false, onBack = {}, onRenew = {}, onRemove = {}) }
        }
        compose.onNodeWithText(s(R.string.cve_none)).performScrollTo().assertExists()
        compose.onNodeWithContentDescription("As of 1 day ago, " + s(R.string.cve_stale_hint), useUnmergedTree = true).assertExists()
    }

    @Test
    fun thresholdPickerChangesAndLocksForOldRelay() {
        val base = row(ClusterState.NoConnection)
        var r by mutableStateOf(base.copy(record = base.record.copy(push = PushSwitches.DEFAULT_NEW)))
        val changes = mutableListOf<PushSwitches>()
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(r, isDemo = false, busy = false, push = PushState.Ready, onPushChange = { changes += it }, onBack = {}, onRemove = {})
            }
        }
        compose.onNodeWithText(s(R.string.push_cve_footer), substring = true).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.push_cve_high)).performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_cve_critical)).performClick()
        compose.waitForIdle()
        assertEquals(listOf(PushSwitches.DEFAULT_NEW.copy(cveMin = io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.CRITICAL)), changes)

        // Relay ohne Hinweise: gesperrt, Grund im Fußtext.
        r = r.copy(noticesSupported = false, record = r.record.copy(push = PushSwitches.DEFAULT_NEW.copy(cveMin = io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.OFF)))
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_cve_unsupported), substring = true).performScrollTo().assertExists()
        compose.onNodeWithTag(CVE_THRESHOLD_TAG).performScrollTo()
        compose.onNodeWithText(s(R.string.push_cve_off)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_cve_critical)).assertDoesNotExist()
        assertEquals(1, changes.size)
    }

    private fun certEntry(kind: String, name: String, remaining: Duration, more: Int = 0, lastRead: Instant? = problemNow.minusSeconds(120)) =
        io.github.marcobockelbrink.kubepulse.core.CertEntry(kind, name, more, problemNow.plus(remaining), lastRead)

    private fun certCheck(
        list: List<io.github.marcobockelbrink.kubepulse.core.CertEntry>, total: Int = list.size,
        checked: Instant? = problemNow.minusSeconds(120),
        kubelet: io.github.marcobockelbrink.kubepulse.core.KubeletCerts? = io.github.marcobockelbrink.kubepulse.core.KubeletCerts.Ok,
    ) = io.github.marcobockelbrink.kubepulse.core.CertCheck(checked, list, total, kubelet)

    /** Abschnitt „Zertifikate“: Kopfzeile, je Eintrag Art, Name und Restlaufzeit, weitere Fundorte, Kubelet-Zeile, „+N weitere“. */
    @Test
    fun detailShowsCertificates() {
        val list = listOf(
            certEntry("kubelet", "node-3", Duration.ofDays(5).plusHours(1), more = 2, lastRead = problemNow.minusSeconds(3600)),
            certEntry("apiserver", "10.0.0.10:6443", Duration.ofDays(24).plusHours(1)),
            certEntry("cluster-ca", "cluster-ca", Duration.ofDays(9 * 365L).plusHours(1)),
        )
        showDetail(problemPulse().copy(certs = certCheck(list, total = 6, kubelet = io.github.marcobockelbrink.kubepulse.core.KubeletCerts.Partial(1))))

        compose.onNodeWithText(s(R.string.cert_title)).performScrollTo().assertExists()
        compose.onNodeWithText("checked 2 min ago").assertExists()
        // Art und Name stehen getrennt (Name über die volle Breite in der zweiten Zeile).
        compose.onNodeWithText("kubelet").performScrollTo().assertExists()
        compose.onNodeWithText("node-3").assertExists()
        compose.onNodeWithText("expires in 5 days").assertExists()
        compose.onNodeWithText("10.0.0.10:6443").assertExists()
        compose.onNodeWithText("expires in 24 days").assertExists()
        compose.onNodeWithText("expires in 9 years").assertExists()
        compose.onNodeWithText("+2 more locations · last read 1 h ago").assertExists()
        compose.onNodeWithText("1 kubelet not reachable").performScrollTo().assertExists()
        compose.onNodeWithText("+3 more").assertExists()
    }

    /** Ein Agent ohne die Prüfung (kein Feld): kein Abschnitt. */
    @Test
    fun detailHidesCertificatesForAnOldAgent() {
        showDetail(problemPulse())
        compose.onNodeWithText(s(R.string.cert_title)).assertDoesNotExist()
    }

    /** Vor der ersten Prüfung (kein `checked_time`): kein Abschnitt. */
    @Test
    fun detailHidesCertificatesBeforeTheFirstCheck() {
        showDetail(problemPulse().copy(certs = certCheck(emptyList(), checked = null, kubelet = null)))
        compose.onNodeWithText(s(R.string.cert_title)).assertDoesNotExist()
    }

    /** Geprüft, aber nichts zu zeigen: nur die Kopfzeile und die Kubelet-Zeile. */
    @Test
    fun detailWithCheckedEmptyListShowsOnlyTheHeader() {
        showDetail(problemPulse().copy(certs = certCheck(emptyList(), kubelet = io.github.marcobockelbrink.kubepulse.core.KubeletCerts.NoAccess)))
        compose.onNodeWithText(s(R.string.cert_title)).performScrollTo().assertExists()
        compose.onNodeWithText("Kubelet certificates not reachable – set networkPolicy.nodeCIDRs").performScrollTo().assertExists()
        compose.onNodeWithText("expires", substring = true).assertDoesNotExist()
    }

    private fun showOverview(rows: List<ClusterRow>) {
        compose.setContent {
            KubePulsTheme {
                OverviewScreen(
                    rows, io.github.marcobockelbrink.kubepulse.core.DisplayLight.YELLOW, problemNow,
                    refreshing = false, onRefresh = {}, onOpen = {}, onSettings = {}, onAdd = {}, onStartDemo = {},
                )
            }
        }
        compose.waitForIdle()
    }

    /** Kachel: Symbol mit der Anzahl der Zertifikate ab 30 Tagen; ohne solche kein Symbol. */
    @Test
    fun overviewCountsCertificatesAtThirtyDays() {
        val due = certCheck(listOf(
            certEntry("kubelet", "node-3", Duration.ofDays(5)),
            certEntry("apiserver", "a", Duration.ofDays(24)),
            certEntry("cluster-ca", "c", Duration.ofDays(900)),
        ))
        showOverview(listOf(row(ClusterState.Live(problemPulse().copy(certs = due), problemNow))))
        compose.onNodeWithContentDescription("2 certificates expire within 30 days", useUnmergedTree = true).assertExists()
    }

    @Test
    fun overviewShowsNoCertSymbolWithoutDueCertificates() {
        val far = certCheck(listOf(certEntry("cluster-ca", "c", Duration.ofDays(900))))
        showOverview(listOf(row(ClusterState.Live(problemPulse().copy(certs = far), problemNow))))
        assertEquals(0, compose.onAllNodes(hasContentDescription("expire within 30 days", substring = true), useUnmergedTree = true).fetchSemanticsNodes().size)
        assertEquals(0, compose.onAllNodes(hasContentDescription("expires within 30 days", substring = true), useUnmergedTree = true).fetchSemanticsNodes().size)
    }

    /** Demo: Staging zeigt 5 Tage (rot), 24 Tage (gelb), 9 Jahre; Produktion nichts. */
    @Test
    fun demoShowsCertificates() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithContentDescription("2 certificates expire within 30 days", useUnmergedTree = true).assertExists()

        compose.onNodeWithText("Staging").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.cert_title)).performScrollTo().assertExists()
        compose.onNodeWithText("node-3").performScrollTo().assertExists()
        compose.onNodeWithText("expires in 5 days").assertExists()
        compose.onNodeWithText("10.0.0.10:6443").assertExists()
        compose.onNodeWithText("expires in 24 days").assertExists()
        compose.onNodeWithText("expires in 9 years").assertExists()
        compose.onNodeWithText("Kubelet: only the serving certificate is visible").assertExists()
    }

    @Test
    fun certThresholdPickerChangesAndLocksForACveOnlyRelay() {
        val base = row(ClusterState.NoConnection)
        var r by mutableStateOf(base.copy(record = base.record.copy(push = PushSwitches.DEFAULT_NEW)))
        val changes = mutableListOf<PushSwitches>()
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(r, isDemo = false, busy = false, push = PushState.Ready, onPushChange = { changes += it }, onBack = {}, onRemove = {})
            }
        }
        compose.onNodeWithText(s(R.string.push_cert_d30)).performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_cert_d7)).performClick()
        compose.waitForIdle()
        assertEquals(listOf(PushSwitches.DEFAULT_NEW.copy(certMin = io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.D7)), changes)
        assertEquals("Sicherheitslücken bleiben", io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.HIGH, changes.single().cveMin)

        // Relay, der nur cve kennt: gesperrt, Grund im Fußtext; die Auswahl für Sicherheitslücken bleibt frei.
        r = r.copy(certNoticesSupported = false, record = r.record.copy(push = PushSwitches.DEFAULT_NEW.copy(certMin = io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.OFF)))
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_cert_unsupported), substring = true).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.push_cve_unsupported), substring = true).assertDoesNotExist()
        compose.onNodeWithTag(CERT_THRESHOLD_TAG).performScrollTo()
        compose.onNodeWithText(s(R.string.push_cert_off)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_cert_d7)).assertDoesNotExist()
        assertEquals(1, changes.size)
        compose.onNodeWithText(s(R.string.push_cve_high)).performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_cve_critical)).assertExists()
    }

    /** Übersicht: gelb nur wegen hängender Pods zeigt nie „no crashes“. */
    @Test
    fun overviewCountsStuckPods() {
        val stuckOnly = row(ClusterState.Live(problemPulse().copy(crashingPods = emptyList(), podsCrashing = 0), problemNow))
        compose.setContent {
            KubePulsTheme {
                OverviewScreen(
                    listOf(stuckOnly), io.github.marcobockelbrink.kubepulse.core.DisplayLight.YELLOW, problemNow,
                    refreshing = false, onRefresh = {}, onOpen = {}, onSettings = {}, onAdd = {}, onStartDemo = {},
                )
            }
        }
        compose.waitForIdle()
        compose.onNodeWithText("Produktion: 2 pods stuck").assertExists()
        compose.onNodeWithText("1 cluster · 6 nodes ready · 2 pods stuck").assertExists()
        compose.onNodeWithText(s(R.string.overview_no_crashes), substring = true).assertDoesNotExist()
    }

    /** Übersicht mit beiden Arten: „N pods crashing, M pods stuck“, auch wenn der Agent nur Listen ohne Zahl sendet. */
    @Test
    fun overviewNamesCrashingAndStuckPods() {
        val both = row(ClusterState.Live(problemPulse().copy(podsStuck = 0), problemNow))
        compose.setContent {
            KubePulsTheme {
                OverviewScreen(
                    listOf(both), io.github.marcobockelbrink.kubepulse.core.DisplayLight.YELLOW, problemNow,
                    refreshing = false, onRefresh = {}, onOpen = {}, onSettings = {}, onAdd = {}, onStartDemo = {},
                )
            }
        }
        compose.waitForIdle()
        compose.onNodeWithText("Produktion: 2 pods crashing, 2 pods stuck").assertExists()
        compose.onNodeWithText("1 cluster · 6 nodes ready · 2 pods crashing, 2 pods stuck").assertExists()
    }

    /** Gelb nur wegen eines hängenden Rollouts: Kopfzeile und Übersicht nennen ihn, die Pod-Kachel zählt ihn nicht. */
    @Test
    fun yellowOnlyBecauseOfRolloutNamesIt() {
        val onlyRollout = PulseSnapshot(
            status = PulseStatus.YELLOW, intervalSeconds = 15, podsTotal = 10, podsRunning = 10, nodesTotal = 6, nodesReady = 6,
            stuckRollouts = listOf(StuckRollout("shop", "web", "Deployment", RolloutReason.NOT_READY, ready = 1, updated = 3, desired = 3, restarts = 0, since = null)),
            rolloutsStuck = 1,
        )
        val r = row(ClusterState.Live(onlyRollout, problemNow))
        compose.setContent {
            KubePulsTheme {
                OverviewScreen(
                    listOf(r), io.github.marcobockelbrink.kubepulse.core.DisplayLight.YELLOW, problemNow,
                    refreshing = false, onRefresh = {}, onOpen = {}, onSettings = {}, onAdd = {}, onStartDemo = {},
                )
            }
        }
        compose.waitForIdle()
        compose.onNodeWithText("Produktion: 1 rollout stuck").assertExists()
        compose.onNodeWithText("1 cluster · 6 nodes ready · 1 rollout stuck").assertExists()
        compose.onNodeWithText(s(R.string.overview_no_crashes), substring = true).assertDoesNotExist()
    }

    @Test
    fun detailHeaderNamesStuckRollout() {
        showDetail(
            PulseSnapshot(
                status = PulseStatus.YELLOW, intervalSeconds = 15, podsTotal = 10, podsRunning = 10, nodesTotal = 6, nodesReady = 6,
                podsCrashing = 2,
                stuckRollouts = listOf(StuckRollout("shop", "web", "Deployment", RolloutReason.NOT_READY, ready = 1, updated = 3, desired = 3, restarts = 0, since = null)),
                rolloutsStuck = 1,
            ),
        )
        compose.onNodeWithText("Yellow · 2 pods crashing, 1 rollout stuck").assertExists()
    }

    private fun row(state: ClusterState): ClusterRow {
        val now = Instant.now()
        val record = ClusterRecord(testConfig("Produktion"), now, now.plus(Duration.ofDays(30)), "alice", null)
        return ClusterRow(record, state, io.github.marcobockelbrink.kubepulse.core.light(state, now), update = io.github.marcobockelbrink.kubepulse.core.shownUpdate(state, now))
    }

    @Test
    fun updateRequiredExplainsAndOpensPlayStore() {
        val r = row(ClusterState.UpdateRequired(minAppLevel = 2))
        assertEquals(Light.GREY, r.light)
        compose.setContent {
            KubePulsTheme { ClusterDetail(r, Instant.now(), isDemo = false, busy = false, onBack = {}, onRenew = {}, onRemove = {}) }
        }
        compose.onNodeWithText(s(R.string.light_grey), substring = true).assertExists()
        compose.onNodeWithText(s(R.string.state_update_required), substring = true).assertExists()
        compose.onNodeWithText(s(R.string.note_update_required)).assertExists()

        compose.onNodeWithText(s(R.string.update_open_store)).performScrollTo().performClick()
        val started: Intent = shadowOf(app).nextStartedActivity
        assertEquals(Intent.ACTION_VIEW, started.action)
        assertEquals("market://details?id=io.github.marcobockelbrink.kubepulse", started.dataString)
    }

    @Test
    fun pushDefaultsPageChangesStoredDefaults() {
        val relay = FakeRelay()
        val push = PushServices(true, relay, { null }, { _, _, _ -> PushAvailability.Disabled }, FakeNotifications(allowed = true))
        val env = UiEnv(push = push)
        try {
            env.seed(testConfig("Echt"))
            val model = env.model()
            compose.setContent { KubePulsRoot(model) }
            compose.waitForIdle()
            compose.onNodeWithContentDescription(s(R.string.settings_title)).performClick()
            compose.waitForIdle()

            compose.onNodeWithText(s(R.string.settings_notifications)).performScrollTo().assertExists()
            compose.onNodeWithText(s(R.string.settings_push_defaults)).performScrollTo().performClick()
            compose.waitForIdle()
            compose.onNodeWithText(s(R.string.push_defaults_footer)).assertExists()
            compose.onNodeWithText(s(R.string.push_yellow)).performScrollTo().performClick()
            compose.waitForIdle()

            val expected = PushSwitches(red = true, yellow = true, green = false, details = false, unreachable = true, cveMin = io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.HIGH, certMin = io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.D30, nodeMin = io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.LOST, supportMin = io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold.DUE)
            assertEquals(expected, model.pushDefaults.value)
            val reread = ClusterRepository(SecureFile(env.file, env.sealer)) {}
            assertTrue(reread.open())
            assertEquals(expected, reread.pushDefaults())
            assertTrue("kein Relay-Aufruf", relay.calls.isEmpty())
        } finally {
            env.close()
        }
    }

    /** Bestätigung zeigt den Push-Schalter, vorbelegt aus der Voreinstellung; ohne Push im Build nicht. */
    @Test
    fun addScreenShowsPushSwitchWithDefault() {
        val push = PushServices(true, FakeRelay(), { null }, { _, _, _ -> PushAvailability.Disabled }, FakeNotifications(allowed = true))
        val env = UiEnv(push = push)
        try {
            val model = env.model()
            compose.waitForIdle()
            model.add(io.github.marcobockelbrink.kubepulse.model.validLink())
            compose.setContent { KubePulsTheme { AddClusterScreen(model, onClose = {}, onScanQr = null, scanFailed = false) } }
            compose.waitForIdle()

            compose.onNodeWithText(s(R.string.add_push_switch)).performScrollTo().assertIsOn()
            compose.onNodeWithText(s(R.string.add_push_defaults_note)).assertExists()
            compose.onNodeWithText(s(R.string.add_push_switch)).performClick()
            compose.waitForIdle()
            compose.onNodeWithText(s(R.string.add_push_switch)).assertIsOff()
            assertFalse(model.addPush.value)
        } finally {
            env.close()
        }
    }

    @Test
    fun addScreenHidesPushSwitchWithoutPushInBuild() {
        val push = PushServices(false, FakeRelay(), { null }, { _, _, _ -> PushAvailability.Disabled }, FakeNotifications(allowed = true))
        val env = UiEnv(push = push)
        try {
            val model = env.model()
            compose.waitForIdle()
            model.add(io.github.marcobockelbrink.kubepulse.model.validLink())
            compose.setContent { KubePulsTheme { AddClusterScreen(model, onClose = {}, onScanQr = null, scanFailed = false) } }
            compose.waitForIdle()
            compose.onNodeWithText(s(R.string.add_continue)).assertExists()
            compose.onNodeWithText(s(R.string.add_push_switch)).assertDoesNotExist()
        } finally {
            env.close()
        }
    }

    /** „Schlafzeiten“ gibt es nur, wenn die App für den Cluster mit dem Relay spricht. */
    @Test
    fun sleepSectionOnlyWhenTheRelayIsUsed() {
        var r by mutableStateOf(row(ClusterState.NoConnection))
        compose.setContent {
            KubePulsTheme { ClusterSettingsScreen(r, isDemo = false, busy = false, push = PushState.Ready, onBack = {}, onRemove = {}) }
        }
        compose.onNodeWithText(s(R.string.sleep_title)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.push_unreachable)).assertExists()

        r = r.copy(sleepAvailable = true)
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.sleep_title)).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.sleep_never)).performScrollTo().assertIsSelected()

        // Älterer Relay: weder der Schalter noch die Schlafzeiten.
        r = r.copy(sleepAvailable = false, silenceSupported = false)
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.sleep_title)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.push_unreachable)).assertDoesNotExist()
    }

    @Test
    fun pickingATemplateSavesItWithThePhonesTimeZone() {
        val changes = mutableListOf<SleepSchedule?>()
        var r by mutableStateOf(row(ClusterState.NoConnection).copy(sleepAvailable = true))
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(r, isDemo = false, busy = false, push = PushState.Ready, onSleepChange = { changes += it }, onBack = {}, onRemove = {})
            }
        }
        compose.onNodeWithText(s(R.string.sleep_weekends)).performScrollTo().performClick()
        compose.waitForIdle()
        val zone = java.time.ZoneId.systemDefault().id
        assertEquals(listOf<SleepSchedule?>(SleepSchedule.weekendsOnly(zone)), changes)

        // Gespeichert: die Vorlage ist gewählt, die Zeitzone steht da; „Nie“ löscht die Schlafzeit.
        r = r.copy(sleep = SleepSchedule.weekendsOnly("Europe/Berlin"))
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.sleep_weekends)).performScrollTo().assertIsSelected()
        compose.onNodeWithText(app.getString(R.string.sleep_zone, "Europe/Berlin")).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.sleep_never)).performScrollTo().performClick()
        compose.waitForIdle()
        assertEquals(null, changes.last())

        // Eigene Zeiten: Einschlaf- und Weckzeit und der Wochenend-Schalter erscheinen.
        r = r.copy(sleep = SleepSchedule.custom("22:30", "06:15", allWeekend = false, tz = "Europe/Berlin"))
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.sleep_sleep_at)).performScrollTo().assertExists()
        compose.onNodeWithText("22:30").assertExists()
        compose.onNodeWithText(s(R.string.sleep_all_weekend)).performScrollTo().performClick()
        compose.waitForIdle()
        // Eine bestehende Schlafzeit behält beim Bearbeiten ihre Zeitzone.
        assertEquals(SleepSchedule.custom("22:30", "06:15", allWeekend = true, tz = "Europe/Berlin"), changes.last())
    }

    /** Eine auf einem anderen Gerät gesetzte Schlafzeit wird nie stillschweigend überschrieben. */
    @Test
    fun foreignScheduleIsOnlyReplacedAfterConfirmation() {
        val changes = mutableListOf<SleepSchedule?>()
        val foreign = SleepSchedule(
            "UTC",
            listOf(
                io.github.marcobockelbrink.kubepulse.core.push.SleepWindow(io.github.marcobockelbrink.kubepulse.core.push.WeekTime(1, "20:00"), io.github.marcobockelbrink.kubepulse.core.push.WeekTime(2, "07:00")),
                io.github.marcobockelbrink.kubepulse.core.push.SleepWindow(io.github.marcobockelbrink.kubepulse.core.push.WeekTime(3, "21:00"), io.github.marcobockelbrink.kubepulse.core.push.WeekTime(4, "05:00")),
            ),
        )
        val r = row(ClusterState.NoConnection).copy(sleepAvailable = true, sleep = foreign)
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(r, isDemo = false, busy = false, push = PushState.Ready, onSleepChange = { changes += it }, onBack = {}, onRemove = {})
            }
        }
        compose.onNodeWithText(s(R.string.sleep_foreign)).performScrollTo().assertIsSelected()
        compose.onNodeWithText(s(R.string.sleep_never)).performScrollTo().performClick()
        compose.waitForIdle()
        assertTrue("erst nach der Rückfrage", changes.isEmpty())
        compose.onNodeWithText(s(R.string.sleep_replace_title)).assertExists()
        compose.onNodeWithText(s(R.string.sleep_replace_cancel)).performClick()
        compose.waitForIdle()
        assertTrue(changes.isEmpty())

        compose.onNodeWithText(s(R.string.sleep_never)).performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.sleep_replace_confirm)).performClick()
        compose.waitForIdle()
        assertEquals(listOf<SleepSchedule?>(null), changes)
    }

    @Test
    fun disabledAndTooOldShowHint() {
        val r = row(ClusterState.NoConnection)
        var push by mutableStateOf<PushState>(PushState.Disabled)
        val changes = mutableListOf<PushSwitches>()
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(r, isDemo = false, busy = false, push = push, onPushChange = { changes += it }, onBack = {}, onRemove = {})
            }
        }
        compose.onNodeWithText(s(R.string.push_title)).assertExists()
        compose.onNodeWithText(s(R.string.push_disabled_hint), substring = true).assertExists()
        compose.onNodeWithText(s(R.string.push_red)).assertDoesNotExist()

        push = PushState.AgentTooOld
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_agent_too_old_hint)).assertExists()
        compose.onNodeWithText(s(R.string.push_disabled_hint), substring = true).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.push_red)).assertDoesNotExist()

        // Push verfügbar: die vier Schalter statt des Hinweises.
        push = PushState.Ready
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_agent_too_old_hint)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.push_details)).assertExists()
        compose.onNodeWithText(s(R.string.push_red)).performScrollTo().performClick()
        assertEquals(listOf(PushSwitches(red = true, yellow = false, green = false, details = false)), changes)
    }

    @Test
    fun notificationTapOpensDetailAfterUnlock() {
        val record = ui.seed(testConfig("Echt"))
        val model = ui.model()
        val lock = AppLock(
            settings = object : LockSettings {
                override fun load() = true
                override fun save(enabled: Boolean) {}
            },
            screenLock = { ScreenLock.AVAILABLE },
            elapsedMillis = { 0L },
            scope = ui.scope,
            io = Dispatchers.Unconfined,
        )
        lock.onForeground()
        var open by mutableStateOf<java.util.UUID?>(record.id)
        compose.setContent {
            KubePulsRoot(model, lock = lock, authenticate = { true }, openCluster = open, onClusterOpened = { open = null })
        }
        compose.waitForIdle()
        // Gesperrt: erst die Sperre, kein Cluster-Inhalt.
        compose.onNodeWithText(s(R.string.lock_locked)).assertExists()
        compose.onNodeWithText(s(R.string.detail_signed_in_as), substring = true).assertDoesNotExist()

        compose.onNodeWithText(s(R.string.lock_unlock)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.lock_locked)).assertDoesNotExist()
        // Detail des Clusters (nur dort steht „Angemeldet als“), nicht die Übersicht.
        compose.onNodeWithText(s(R.string.detail_signed_in_as), substring = true).assertExists()
        compose.onNodeWithContentDescription(s(R.string.nav_back)).assertExists()
        assertEquals("Wunsch verbraucht", null, open)
    }

    @Test
    fun agentTooOldAsksForAgentUpdate() {
        val r = row(ClusterState.AgentTooOld)
        assertEquals(Light.GREY, r.light)
        compose.setContent {
            KubePulsTheme { ClusterDetail(r, Instant.now(), isDemo = false, busy = false, onBack = {}, onRenew = {}, onRemove = {}) }
        }
        compose.onNodeWithText(s(R.string.state_agent_too_old), substring = true).assertExists()
        compose.onNodeWithText(s(R.string.note_agent_too_old)).assertExists()
        // Die App ist aktuell genug: kein Store-Knopf
        compose.onNodeWithText(s(R.string.update_open_store)).assertDoesNotExist()
    }

    @Test
    fun storeUnavailableRetryReadsAgain() {
        val broken = UiEnv(BrokenSealer())
        broken.writeUnreadableStore(testConfig("Echt"))
        val model = broken.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.store_unavailable_title)).assertExists()
        compose.onNodeWithText("Echt").assertDoesNotExist()

        (broken.sealer as BrokenSealer).broken = false // z. B. Gerät inzwischen entsperrt
        compose.onNodeWithText(s(R.string.store_retry)).performClick()
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.store_unavailable_title)).assertDoesNotExist()
        compose.onNodeWithText("Echt").assertExists()
        assertEquals("nie gelöscht", 0, broken.wipes)
        broken.close()
    }

    @Test
    fun storeResetNeedsConfirmationAndWipes() {
        val broken = UiEnv(BrokenSealer())
        broken.writeUnreadableStore(testConfig("Echt"))
        val before = broken.file.readBytes()
        val model = broken.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()

        // Abbrechen löscht nichts
        compose.onNodeWithText(s(R.string.store_reset)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.store_reset_confirm_text)).assertExists()
        compose.onNodeWithText(s(R.string.store_reset_cancel)).performClick()
        compose.waitForIdle()
        assertTrue(before.contentEquals(broken.file.readBytes()))
        assertEquals(0, broken.wipes)

        // Bestätigen: Datei und kp.*-Schlüssel weg, leere Ablage, Begrüßung
        compose.onNodeWithText(s(R.string.store_reset)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.store_reset_confirm)).performClick()
        compose.waitForIdle()

        assertTrue("Schlüssel gelöscht", broken.wipes >= 1)
        assertFalse("alter Inhalt weg", before.contentEquals(broken.file.readBytes()))
        assertTrue(model.clusters.value.isEmpty())
        compose.onNodeWithText(s(R.string.store_unavailable_title)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.overview_no_clusters)).assertExists()
        broken.close()
    }

    @Test
    fun lockCoversContentUntilUnlocked() {
        ui.seed(testConfig("Echt"))
        val model = ui.model()
        var asked = 0
        val lock = AppLock(
            settings = object : LockSettings {
                override fun load() = true
                override fun save(enabled: Boolean) {}
            },
            screenLock = { ScreenLock.AVAILABLE },
            elapsedMillis = { 0L },
            scope = ui.scope,
            io = Dispatchers.Unconfined,
        )
        compose.setContent {
            KubePulsRoot(model, lock = lock, authenticate = { reason ->
                asked++
                assertEquals(LockReason.UNLOCK, reason)
                true
            })
        }
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.lock_locked)).assertExists()
        compose.onNodeWithText("Echt").assertDoesNotExist()

        compose.onNodeWithText(s(R.string.lock_unlock)).performClick()
        compose.waitForIdle()
        assertTrue(asked >= 1)
        compose.onNodeWithText(s(R.string.lock_locked)).assertDoesNotExist()
        compose.onNodeWithText("Echt").assertExists()
    }

    /** Wie iOS `LockCover` (`phase != .active`): außerhalb des Vordergrunds nichts vom Inhalt, auch ohne Sperre. */
    @Test
    fun coverHidesContentOutsideForeground() {
        ui.seed(testConfig("Echt"))
        val model = ui.model()
        var foreground by mutableStateOf(false)
        compose.setContent { KubePulsRoot(model, foreground = foreground) }
        compose.waitForIdle()
        compose.onNodeWithText("Echt").assertDoesNotExist()
        compose.onNodeWithText("Kube Pulse").assertExists()

        foreground = true
        compose.waitForIdle()
        compose.onNodeWithText("Echt").assertExists()
        compose.onNodeWithText("Kube Pulse").assertDoesNotExist()
    }

    /** Einladung: Bestätigung mit Person, ohne Anmeldedienst; Knopf „Einladung einlösen“. */
    @Test
    fun inviteConfirmationShowsPersonAndRedeemButton() {
        val model = ui.model()
        compose.waitForIdle()
        model.add(io.github.marcobockelbrink.kubepulse.model.validLinkV3())
        compose.setContent { KubePulsTheme { AddClusterScreen(model, onClose = {}, onScanQr = null, scanFailed = false) } }
        compose.waitForIdle()
        compose.onNodeWithText(app.getString(R.string.invite_access_as, "anna")).assertExists()
        compose.onNodeWithText(s(R.string.add_invite_continue)).assertExists()
        compose.onNodeWithText(s(R.string.add_invite_continue_hint)).assertExists()
        compose.onNodeWithText(s(R.string.add_signs_in_at)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.add_continue)).assertDoesNotExist()
    }

    /** Cluster-Einstellungen eines eingeladenen Clusters: Zugang, Geräte-Kennung (8 Zeichen), Ablauf; keine Seriennummer. */
    @Test
    fun inviteSettingsShowAccessDeviceAndExpiry() {
        val cfg = io.github.marcobockelbrink.kubepulse.core.ClusterConfig(
            java.util.UUID.randomUUID(), "Eingeladen", "kp.example.com:9090", "kp.example.com:9443",
            io.github.marcobockelbrink.kubepulse.core.Access.Invite("anna", "0123456789abcdef0123456789abcdef"), byteArrayOf(1),
        )
        val now = Instant.now()
        val r = ClusterRow(ClusterRecord(cfg, now, now.plus(Duration.ofDays(30)), null, null), ClusterState.NoConnection, Light.GREY)
        val info = io.github.marcobockelbrink.kubepulse.model.ClusterSettingsInfo("anna", null, "01234567", now.plus(Duration.ofDays(30)), null)
        compose.setContent { KubePulsTheme { ClusterSettingsScreen(r, isDemo = false, busy = false, info = info, onBack = {}, onRemove = {}) } }
        compose.onNodeWithText(app.getString(R.string.cluster_via_invite, "anna")).assertExists()
        compose.onNodeWithText("01234567").assertExists()
        compose.onNodeWithText(s(R.string.cluster_certificate_expiry)).assertExists()
        compose.onNodeWithText(s(R.string.cluster_serial)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.cluster_issuer)).assertDoesNotExist()
    }

    /** Umbenennen (PR #112): Nach erfolgreichem „Sichern“ schließt der Dialog. */
    @Test
    fun renameDialogClosesAfterSuccessfulSave() {
        val saved = mutableListOf<String>()
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(
                    row(ClusterState.NoConnection), isDemo = false, busy = false,
                    onRename = { saved += it; true }, onBack = {}, onRemove = {},
                )
            }
        }
        compose.onNodeWithText(s(R.string.cluster_name)).performClick()
        compose.onNodeWithText(s(R.string.cluster_rename_title)).assertIsDisplayed()
        compose.onNodeWithText(s(R.string.cluster_rename_save)).performClick()
        compose.waitForIdle()
        assertEquals(listOf("Produktion"), saved)
        compose.onNodeWithText(s(R.string.cluster_rename_title)).assertDoesNotExist()
    }

    /** Wie iOS: Der Hinweis „heißt bereits so“ erscheint schon beim Tippen, „Sichern“ ist dann aus. */
    @Test
    fun renameDialogChecksWhileTyping() {
        val other = testConfig("Staging")
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(
                    row(ClusterState.NoConnection), isDemo = false, busy = false,
                    validateName = { n ->
                        if (n.trim() == other.name) io.github.marcobockelbrink.kubepulse.core.ClusterRenameException.Duplicate(other) else null
                    },
                    onBack = {}, onRemove = {},
                )
            }
        }
        compose.onNodeWithText(s(R.string.cluster_name)).performClick()
        compose.onNode(androidx.compose.ui.test.hasSetTextAction()).performTextReplacement("Staging")
        compose.waitForIdle()
        compose.onNodeWithText(app.getString(R.string.cluster_rename_duplicate, other.addr)).assertIsDisplayed()
        compose.onNodeWithText(s(R.string.cluster_rename_save)).assertIsNotEnabled()
    }

    @Test
    fun nameRowShowsPencilSoRenamingIsVisible() {
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(row(ClusterState.NoConnection), isDemo = false, busy = false, onBack = {}, onRemove = {})
            }
        }
        compose.onNodeWithTag(RENAME_PENCIL_TAG, useUnmergedTree = true).assertIsDisplayed()
        // TalkBack: Zeile ist eine Schaltfläche mit „Umbenennen“ als Aktion, der Stift selbst bleibt stumm.
        compose.onNode(
            androidx.compose.ui.test.SemanticsMatcher("rename action") {
                it.config.getOrNull(androidx.compose.ui.semantics.SemanticsActions.OnClick)?.label == s(R.string.cluster_rename_action)
            },
        ).assertIsDisplayed()
        compose.onAllNodes(hasContentDescription(s(R.string.cluster_rename_action)), useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun demoShowsNoPencilAtName() {
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(row(ClusterState.NoConnection), isDemo = true, busy = false, onBack = {}, onRemove = {})
            }
        }
        compose.onNodeWithTag(RENAME_PENCIL_TAG, useUnmergedTree = true).assertDoesNotExist()
    }

    // ---- Nodes kommen und gehen ----

    /** docker-lab in der Demo: ein Node tritt bei (grau, nicht rot), Kopf und Liste sagen es. */
    @Test
    fun detailShowsAJoiningNode() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText("docker-lab").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText("worker-5").assertExists()
        compose.onNodeWithText("joining · ", substring = true).assertExists()
        compose.onNodeWithText(s(R.string.detail_not_ready_for).substringBefore("%"), substring = true).assertDoesNotExist()
        compose.onNodeWithText("4/5 nodes · 1 joining", substring = true).assertExists()
    }

    private fun nodeRow(base: ClusterRow = row(ClusterState.NoConnection), nodeNotices: Boolean = true) =
        base.copy(record = base.record.copy(push = PushSwitches.DEFAULT_NEW), nodeNoticesSupported = nodeNotices)

    /** Schalter „Verschwundene Nodes“: an/aus, gesperrt bei einem Relay ohne `node`, Hilfe zum Fall mit einer Replika. */
    @Test
    fun lostNodesSwitchChangesAndLocksForAnOlderRelay() {
        var r by mutableStateOf(nodeRow())
        val changes = mutableListOf<PushSwitches>()
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(r, isDemo = false, busy = false, push = PushState.Ready, onPushChange = { changes += it }, onBack = {}, onRemove = {})
            }
        }
        compose.onNodeWithText(s(R.string.push_node)).performScrollTo().assertIsOn()
        compose.onNodeWithText(s(R.string.push_node_footer), substring = true).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.push_node)).performClick()
        compose.waitForIdle()
        assertEquals(listOf(PushSwitches.DEFAULT_NEW.copy(nodeMin = io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.OFF)), changes)

        r = nodeRow(r, nodeNotices = false).let { it.copy(record = it.record.copy(push = PushSwitches.DEFAULT_NEW.copy(nodeMin = io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold.OFF))) }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_node_unsupported), substring = true).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.push_node)).performScrollTo().assertIsNotEnabled()
        // Die anderen Arten bleiben frei.
        compose.onNodeWithText(s(R.string.push_cve_unsupported), substring = true).assertDoesNotExist()
    }

    /** Schalter „Support-Ende“: an/aus, gesperrt bei einem Relay ohne `support`. */
    @Test
    fun supportSwitchChangesAndLocksForAnOlderRelay() {
        val off = PushSwitches.DEFAULT_NEW.copy(supportMin = io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold.OFF)
        var r by mutableStateOf(nodeRow())
        val changes = mutableListOf<PushSwitches>()
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(r, isDemo = false, busy = false, push = PushState.Ready, onPushChange = { changes += it }, onBack = {}, onRemove = {})
            }
        }
        compose.onNodeWithText(s(R.string.push_support_footer), substring = true).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.push_support)).performScrollTo().assertIsOn().performClick()
        compose.waitForIdle()
        assertEquals(listOf(off), changes)

        r = r.copy(record = r.record.copy(push = off), supportNoticesSupported = false)
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_support_unsupported), substring = true).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.push_support)).performScrollTo().assertIsNotEnabled()
        compose.onNodeWithText(s(R.string.push_node_unsupported), substring = true).assertDoesNotExist()
    }

    private fun settings(
        editable: Boolean = true, persisted: Boolean = true, join: Int = 10, maint: Int = 30, changed: Boolean = false, saving: Boolean = false,
        version: Long = 3, loadError: io.github.marcobockelbrink.kubepulse.model.Problem? = null,
    ) =
        io.github.marcobockelbrink.kubepulse.model.SettingsState.Ready(
            io.github.marcobockelbrink.kubepulse.core.ClusterSettings(io.github.marcobockelbrink.kubepulse.core.NodeGrace(join, maint), version, editable, persisted),
            saving = saving, changedMeanwhile = changed, loadError = loadError,
        )

    private fun setSettings(state: io.github.marcobockelbrink.kubepulse.model.SettingsState?, saved: MutableList<io.github.marcobockelbrink.kubepulse.core.NodeGrace> = mutableListOf()) {
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(
                    row(ClusterState.NoConnection), isDemo = false, busy = false, push = PushState.Ready,
                    nodeSettings = state, onSaveNodeSettings = { saved += it }, onBack = {}, onRemove = {},
                )
            }
        }
    }

    @Test
    fun nodeSettingsAreEditableAndSaveBothValues() {
        val saved = mutableListOf<io.github.marcobockelbrink.kubepulse.core.NodeGrace>()
        setSettings(settings(), saved)
        compose.onNodeWithText(s(R.string.nodes_title)).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.nodes_join_grace)).assertExists()
        compose.onNodeWithText(s(R.string.nodes_maintenance_grace)).assertExists()
        compose.onNodeWithText(app.getString(R.string.nodes_minutes, 10)).assertExists()
        compose.onNodeWithText(app.getString(R.string.nodes_minutes, 30)).assertExists()
        // Ohne Änderung nichts zu speichern.
        compose.onNodeWithText(s(R.string.nodes_save)).performScrollTo().assertIsNotEnabled()
        compose.onNodeWithTag(JOIN_PLUS_TAG).performScrollTo().performClick()
        compose.onNodeWithTag(MAINT_PLUS_TAG).performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(app.getString(R.string.nodes_minutes, 11)).assertExists()
        compose.onNodeWithText(app.getString(R.string.nodes_minutes, 35)).assertExists()
        compose.onNodeWithText(s(R.string.nodes_save)).performScrollTo().performClick()
        compose.waitForIdle()
        assertEquals(listOf(io.github.marcobockelbrink.kubepulse.core.NodeGrace(11, 35)), saved)
    }

    @Test
    fun nodeSettingsStayInsideTheRanges() {
        setSettings(settings(join = 60, maint = 5))
        compose.onNodeWithTag(JOIN_PLUS_TAG).performScrollTo().assertIsNotEnabled()
        compose.onNodeWithTag(MAINT_MINUS_TAG).performScrollTo().assertIsNotEnabled()
        compose.onNodeWithTag(JOIN_MINUS_TAG).assertIsEnabled()
        compose.onNodeWithTag(MAINT_PLUS_TAG).assertIsEnabled()
    }

    /** Gerät aus einer Einladung: gesperrt, mit Hinweis, ohne „Speichern“. */
    @Test
    fun nodeSettingsAreReadOnlyForInvitedDevices() {
        setSettings(settings(editable = false))
        compose.onNodeWithText(s(R.string.nodes_readonly_hint), substring = true).performScrollTo().assertExists()
        compose.onNodeWithTag(JOIN_PLUS_TAG).assertIsNotEnabled()
        compose.onNodeWithTag(MAINT_MINUS_TAG).assertIsNotEnabled()
        compose.onNodeWithText(s(R.string.nodes_save)).assertDoesNotExist()
        compose.onNodeWithText(app.getString(R.string.nodes_minutes, 10)).assertExists()
    }

    @Test
    fun nodeSettingsExplainNotPersistedAndChangedMeanwhile() {
        setSettings(settings(persisted = false, changed = true))
        compose.onNodeWithText(s(R.string.nodes_not_persisted_hint), substring = true).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.nodes_changed_hint), substring = true).performScrollTo().assertExists()
    }

    /** Version 0: noch nie gespeichert, also gibt es nichts, was „nur bis zum Neustart“ gälte. */
    @Test
    fun nodeSettingsNoNotPersistedHintBeforeTheFirstSave() {
        setSettings(settings(persisted = false, version = 0))
        compose.onNodeWithText(s(R.string.nodes_title)).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.nodes_not_persisted_hint), substring = true).assertDoesNotExist()
    }

    @Test
    fun nodeSettingsShowALoadErrorNextToTheLoadedValues() {
        setSettings(settings(loadError = io.github.marcobockelbrink.kubepulse.model.Problem.AGENT))
        compose.onNodeWithText(app.getString(R.string.nodes_minutes, 10)).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.problem_agent), substring = true).performScrollTo().assertExists()
    }

    @Test
    fun nodeSettingsHiddenForOldAgentsAndWhileLoading() {
        setSettings(io.github.marcobockelbrink.kubepulse.model.SettingsState.Unsupported)
        compose.onNodeWithText(s(R.string.nodes_title)).assertDoesNotExist()
    }

    // Verlauf (iOS `EventLogView`, `HistoryButton`, `ClusterHistorySection`)

    private val logNow: Instant = Instant.parse("2026-12-12T12:00:00Z")
    private val logCluster = UUID.randomUUID()

    private fun logEntry(n: Int, kind: LogKind = LogKind.COLOR_CHANGE, reason: String = "worker-4", cluster: UUID = logCluster) = LogEntry(
        id = "e$n", clusterId = cluster, time = logNow.minusSeconds(60L * n), kind = kind,
        from = if (kind == LogKind.COLOR_CHANGE) Light.GREEN else null, to = if (kind == LogKind.COLOR_CHANGE) Light.RED else null,
        reasons = if (kind == LogKind.COLOR_CHANGE || kind.isNode) listOf(reason) else emptyList(),
    )

    private fun hasRow(text: String) = hasContentDescription(text, substring = true)

    @Test
    fun historyButtonOpensAllClusters() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.history_title)).performScrollTo().performClick()
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.history_today)).assertExists()
        // Ein Knoten-Ereignis von docker-lab, mit dem Namen des Clusters in der Ansage.
        compose.onNode(hasRow("docker-lab, worker-5 joined")).assertExists()
        compose.onNode(hasRow("Production, from Green to Red, worker-4 not ready")).assertExists()
    }

    @Test
    fun historyButtonIsHiddenWithoutClustersAndEvents() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.history_title)).assertDoesNotExist()
    }

    private fun showClusterDetail(events: List<LogEntry>, onShowAll: () -> Unit = {}) {
        val r = row(ClusterState.NoConnection)
        compose.setContent {
            KubePulsTheme {
                ClusterDetail(
                    r, logNow, isDemo = false, busy = false, onBack = {}, onRenew = {}, onRemove = {},
                    timeStyle = berlin24, events = events, onShowAllEvents = onShowAll,
                )
            }
        }
        compose.waitForIdle()
    }

    @Test
    fun detailShowsLast5AndShowAll() {
        var opened = 0
        showClusterDetail((1..7).map { logEntry(it) }.reversed(), onShowAll = { opened++ })

        compose.onAllNodes(hasRow("from Green to Red")).assertCountEquals(5)
        compose.onNodeWithText(s(R.string.history_title)).performScrollTo().assertExists()
        compose.onNodeWithText(s(R.string.history_show_all)).performScrollTo().performClick()
        assertEquals(1, opened)
    }

    @Test
    fun detailWithFiveEntriesHasNoShowAllAndWithNoneTheEmptyText() {
        showClusterDetail((1..5).map { logEntry(it) })
        compose.onAllNodes(hasRow("from Green to Red")).assertCountEquals(5)
        compose.onNodeWithText(s(R.string.history_show_all)).assertDoesNotExist()
    }

    @Test
    fun detailWithoutEntriesShowsTheEmptyText() {
        showClusterDetail(emptyList())
        compose.onNodeWithText("No events yet.").performScrollTo().assertExists()
    }

    @Test
    fun detailShowsTheAgentMarkerBelowTheRowsNotAsRow() {
        val marker = logEntry(9, LogKind.AGENT_HISTORY_START)
        showClusterDetail(listOf(logEntry(1), marker))
        compose.onAllNodes(hasRow("from Green to Red")).assertCountEquals(1)
        compose.onNode(hasText("Agent history since", substring = true)).performScrollTo().assertExists()
        compose.onAllNodes(hasRow("Agent history starts")).assertCountEquals(0)
    }

    private fun showLog(entries: List<LogEntry>, names: Map<UUID, String>, only: UUID? = null) {
        compose.setContent {
            KubePulsTheme { EventLogScreen(entries, names, only, logNow, berlin24, onBack = {}) }
        }
        compose.waitForIdle()
    }

    @Test
    fun rowIsOneAccessibilityNode() {
        showLog(listOf(logEntry(1)), mapOf(logCluster to "Produktion"))
        // Zeit, Cluster, Ereignis und Gründe in einem Eintrag; die Einzeltexte sind nicht noch einmal einzeln erreichbar.
        compose.onAllNodes(hasContentDescription("Produktion, from Green to Red, worker-4 not ready, 12:59", substring = false)).assertCountEquals(1)
        compose.onNodeWithText("worker-4 not ready").assertDoesNotExist()
        compose.onNodeWithText("Green → Red").assertDoesNotExist()
    }

    @Test
    fun logGroupsByDayAndTitlesTheOneClusterView() {
        val older = LogEntry("x1", logCluster, logNow.minusSeconds(86_400 * 3), LogKind.CLUSTER_ADDED)
        val yesterday = LogEntry("x2", logCluster, logNow.minusSeconds(86_400), LogKind.CONNECTION_LOST)
        showLog(listOf(logEntry(1), yesterday, older), mapOf(logCluster to "Produktion"), only = logCluster)
        compose.onNodeWithText("History · Produktion").assertExists()
        compose.onNodeWithText(s(R.string.history_today)).assertExists()
        compose.onNodeWithText(s(R.string.history_yesterday)).assertExists()
        compose.onNodeWithText("Wednesday, December 9", substring = true).assertExists()
        // Im Verlauf eines Clusters steht oben das Ereignis, nicht der Name.
        compose.onNode(hasRow("Connection lost, 13:00")).assertExists()
    }

    @Test
    fun longLogComposesOnlyWhatIsVisibleAndStaysScrollable() {
        // 400 Einträge über mehrere Tage: nur die sichtbaren Zeilen werden gebaut, die letzte bleibt erreichbar.
        val many = (1..400).map { i ->
            LogEntry("m$i", logCluster, logNow.minusSeconds(i * 600L), if (i == 400) LogKind.CLUSTER_ADDED else LogKind.CONNECTION_LOST)
        }
        showLog(many, mapOf(logCluster to "Produktion"), only = logCluster)
        val built = compose.onAllNodes(hasRow("Connection lost")).fetchSemanticsNodes().size
        assertTrue("nur sichtbare Zeilen: $built", built in 1..60)
        compose.onNodeWithTag("eventLog").performScrollToNode(hasRow("Cluster added"))
        compose.onNode(hasRow("Cluster added")).assertExists()
    }

    @Test
    fun logShowsEmptyTextAndNamesRemovedClusters() {
        showLog(emptyList(), emptyMap())
        compose.onNodeWithText("No events yet.").assertExists()
    }

    @Test
    fun logNamesAnUnknownClusterAsRemoved() {
        val gone = UUID.randomUUID()
        showLog(listOf(LogEntry("r1", gone, logNow.minusSeconds(60), LogKind.CLUSTER_REMOVED)), emptyMap())
        compose.onNode(hasRow("Removed cluster, Cluster removed")).assertExists()
    }

    @Test
    fun logShowsMarkersPerClusterAtTheEndAndInfoForGaps() {
        val gap = LogEntry("g1", logCluster, logNow.minusSeconds(120), LogKind.HISTORY_GAP)
        val marker = logEntry(9, LogKind.AGENT_HISTORY_START)
        showLog(listOf(gap, marker), mapOf(logCluster to "Produktion"))
        compose.onNode(hasText("Produktion: Agent history since", substring = true)).assertExists()
        compose.onNodeWithContentDescription(s(R.string.history_explanation)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText("For this time no kube-pulse agent", substring = true).assertExists()
    }

    @Test
    fun historyRoutesSurviveRestore() {
        val id = UUID.randomUUID()
        assertEquals(Route.History(null), Route.decode(Route.encode(Route.History(null))))
        assertEquals(Route.History(id), Route.decode(Route.encode(Route.History(id))))
    }

    // Plattform-Update (Entwurf `2026-12-22-platform-update-design.md`, Abschnitt „Apps“): Karte im Detail, Satz in der Übersicht.

    private fun updatingPulse(status: PulseStatus, update: io.github.marcobockelbrink.kubepulse.core.PlatformUpdate? = io.github.marcobockelbrink.kubepulse.core.PlatformUpdate(problemNow.minusSeconds(600), 3, 14)) =
        PulseSnapshot(status, 15, podsTotal = 40, podsRunning = 40, nodesTotal = 14, nodesReady = 14, platformUpdate = update)

    private fun cardSince() = sinceText(app.resources, problemNow.minusSeconds(600), problemNow, TimeStyle.of(app))!!.replace('\u202F', ' ').replace('\u00A0', ' ')

    /** Blau: Titel, Stand und Beginn der Karte, im Kopf der Satz zum Update statt „Green · …“. */
    @Test
    fun detailShowsTheUpdateCardWhenBlue() {
        showDetail(updatingPulse(PulseStatus.GREEN))
        compose.onNodeWithText("Platform update", useUnmergedTree = true).assertExists()
        compose.onNodeWithText(unbreakable("3 of 14 done"), useUnmergedTree = true).assertExists()
        compose.onNodeWithText(cardSince(), useUnmergedTree = true).assertExists()
        compose.onNodeWithText(unbreakable("Platform update in progress · 3 of 14 nodes done"), useUnmergedTree = true).assertExists()
        compose.onNodeWithTag("platformUpdate.bar", useUnmergedTree = true).assertExists()
    }

    /** Gelb mit Update ist ebenfalls Blau. */
    @Test
    fun detailShowsTheUpdateCardWhenYellowWithUpdate() {
        showDetail(updatingPulse(PulseStatus.YELLOW))
        compose.onNodeWithText("Platform update", useUnmergedTree = true).assertExists()
        compose.onNodeWithText(unbreakable("Platform update in progress · 3 of 14 nodes done"), useUnmergedTree = true).assertExists()
    }

    /** Rot: die Karte steht trotzdem da, der Kopf bleibt rot. */
    @Test
    fun detailShowsTheUpdateCardWhenRedButStaysRed() {
        showDetail(updatingPulse(PulseStatus.RED))
        compose.onNodeWithText("Platform update", useUnmergedTree = true).assertExists()
        compose.onNodeWithText(unbreakable("3 of 14 done"), useUnmergedTree = true).assertExists()
        compose.onNodeWithText(unbreakable("Platform update in progress · 3 of 14 nodes done"), useUnmergedTree = true).assertDoesNotExist()
        compose.onNodeWithText("Red", substring = true).assertExists()
    }

    /** Ohne das Feld keine Karte und der Kopf wie bisher. */
    @Test
    fun detailShowsNoCardWithoutTheField() {
        showDetail(updatingPulse(PulseStatus.GREEN, update = null))
        compose.onNodeWithText("Platform update", useUnmergedTree = true).assertDoesNotExist()
        compose.onNodeWithTag("platformUpdate.card").assertDoesNotExist()
        compose.onNodeWithText("Green", substring = true).assertExists()
    }

    /** Veraltete Daten: grau, ohne Karte. */
    @Test
    fun detailShowsNoCardWhenStale() {
        val r = row(ClusterState.Live(updatingPulse(PulseStatus.GREEN), problemNow.minusSeconds(3600)))
        compose.setContent {
            KubePulsTheme { ClusterDetail(r, problemNow, isDemo = false, busy = false, onBack = {}, onRenew = {}, onRemove = {}) }
        }
        compose.waitForIdle()
        compose.onNodeWithText("Platform update", useUnmergedTree = true).assertDoesNotExist()
    }

    /** Ohne brauchbare Gesamtzahl: keine Zahlen, kein Balken, der Stand der Karte ist leer. */
    @Test
    fun detailWithoutTotalShowsNoNumbersAndNoBar() {
        showDetail(updatingPulse(PulseStatus.GREEN, io.github.marcobockelbrink.kubepulse.core.PlatformUpdate(problemNow.minusSeconds(600), 0, 0)))
        compose.onNodeWithText("Platform update", useUnmergedTree = true).assertExists()
        compose.onNodeWithText("Platform update in progress", useUnmergedTree = true).assertExists()
        compose.onNodeWithTag("platformUpdate.bar", useUnmergedTree = true).assertDoesNotExist()
        compose.onNodeWithText(" of ", substring = true, useUnmergedTree = true).assertDoesNotExist()
    }

    /** TalkBack liest Kopf und Karte mit Komma statt Mittelpunkt, die Karte als ein Element. */
    @Test
    fun detailIsReadAloudWithCommas() {
        showDetail(updatingPulse(PulseStatus.GREEN))
        compose.onNodeWithContentDescription("Produktion, Platform update in progress, 3 of 14 nodes done").assertExists()
        compose.onNodeWithContentDescription("Platform update, 3 of 14 done, ${cardSince()}").assertExists()
    }

    /** Bei normaler Schrift stehen die drei Kacheln nebeneinander, bei sehr großer Schrift untereinander. */
    private fun tileTops(): Triple<Float, Float, Float> {
        fun top(label: String) = compose.onNodeWithText(label, useUnmergedTree = true).fetchSemanticsNode().boundsInRoot.top
        return Triple(top("Nodes ready"), top("Pods running"), top("with problems"))
    }

    @Test
    fun tilesSitSideBySideAtNormalFontScale() {
        showDetail(updatingPulse(PulseStatus.GREEN).copy(stuckPods = listOf(StuckPod("a", "b", "Unschedulable", "", "", problemNow)), podsStuck = 1))
        val (nodes, pods, problems) = tileTops()
        assertEquals(nodes, pods, 0.5f)
        assertEquals(nodes, problems, 0.5f)
    }

    @Test
    fun tilesAreStackedAtLargeFontScale() {
        org.robolectric.RuntimeEnvironment.setFontScale(2.0f)
        showDetail(updatingPulse(PulseStatus.GREEN).copy(stuckPods = listOf(StuckPod("a", "b", "Unschedulable", "", "", problemNow)), podsStuck = 1))
        val (nodes, pods, problems) = tileTops()
        assertTrue("Pods unter Nodes", pods > nodes + 1f)
        assertTrue("Probleme unter Pods", problems > pods + 1f)
    }

    private fun showOverview(rows: List<ClusterRow>, overall: io.github.marcobockelbrink.kubepulse.core.DisplayLight) {
        compose.setContent {
            KubePulsTheme {
                OverviewScreen(
                    rows, overall, problemNow,
                    refreshing = false, onRefresh = {}, onOpen = {}, onSettings = {}, onAdd = {}, onStartDemo = {},
                )
            }
        }
        compose.waitForIdle()
    }

    /** Ist Blau das Schlimmste, steht „Name: Plattform-Update läuft · 3 von 14 Knoten fertig“, die Zeile „Updating · 3 of 14“. */
    @Test
    fun overviewReadsThePlatformUpdate() {
        val r = row(ClusterState.Live(updatingPulse(PulseStatus.GREEN), problemNow))
        showOverview(listOf(r), r.display)
        assertEquals(io.github.marcobockelbrink.kubepulse.core.DisplayLight.UPDATING, r.display)
        compose.onNodeWithText(unbreakable("Produktion: Platform update in progress · 3 of 14 nodes done")).assertExists()
        compose.onNodeWithText(unbreakable("Updating · 3 of 14"), substring = true).assertExists()
        // Das große Licht liest „Plattform-Update läuft“ vor (kein Farbname).
        compose.onNodeWithContentDescription("Platform update in progress").assertExists()
    }

    /** Ohne Gesamtzahl nur „Plattform-Update läuft“ bzw. „Updating“. */
    @Test
    fun overviewWithoutTotal() {
        val r = row(ClusterState.Live(updatingPulse(PulseStatus.GREEN, io.github.marcobockelbrink.kubepulse.core.PlatformUpdate(null, 0, 0)), problemNow))
        showOverview(listOf(r), r.display)
        compose.onNodeWithText("Produktion: Platform update in progress").assertExists()
        compose.onNodeWithText("Updating", substring = true).assertExists()
    }

    /** „N nicht grün“ zählt blaue Cluster nicht mit. */
    @Test
    fun notGreenDoesNotCountBlueClusters() {
        val blue = row(ClusterState.Live(updatingPulse(PulseStatus.YELLOW), problemNow))
        val red = row(ClusterState.Live(updatingPulse(PulseStatus.RED, null), problemNow))
        val grey = row(ClusterState.NoConnection)
        showOverview(listOf(red, grey, blue, blue), red.display)
        compose.onNodeWithText("2 not green", substring = true).assertExists()
    }

    /** Abschnitt „Cluster“: Version, neuer Patch, Support, Versionen der Nodes (vorgelesen mit „Nodes“ statt „×“). */
    @Test
    fun detailShowsVersions() {
        val info = io.github.marcobockelbrink.kubepulse.core.ClusterInfo(
            "v1.35.6",
            kubelets = listOf(io.github.marcobockelbrink.kubepulse.core.VersionCount("v1.35.6", 2)),
            newerPatch = "1.35.12", supportEnds = problemNow.minus(Duration.ofDays(3)),
        )
        showDetail(problemPulse().copy(clusterInfo = info))
        compose.onNodeWithText("New patch: v1.35.12", substring = true).performScrollTo().assertExists()
        compose.onNodeWithText("Support ended on", substring = true).assertExists()
        compose.onNodeWithContentDescription("Nodes, 2 nodes: v1.35.6").assertExists()
        compose.onNodeWithTag("kp.versions.warning", useUnmergedTree = true).assertExists()
    }

    /** Anbieter-Versionen haben eigene Fristen: Das Ende beim Projekt steht da, aber ohne Warnsymbol. */
    @Test
    fun detailManagedVersionHasNoWarning() {
        val info = io.github.marcobockelbrink.kubepulse.core.ClusterInfo("v1.35.6-gke.100", supportEnds = problemNow.minus(Duration.ofDays(3)), managed = true)
        showDetail(problemPulse().copy(clusterInfo = info))
        compose.onNodeWithText("Kubernetes project support ended on", substring = true).performScrollTo().assertExists()
        compose.onNodeWithTag("kp.versions.warning", useUnmergedTree = true).assertDoesNotExist()
    }

    /** Beschriftung und Wert der Zeile „Kubernetes“. */
    private fun versionRow(): Pair<androidx.compose.ui.semantics.SemanticsNode, androidx.compose.ui.semantics.SemanticsNode> {
        showDetail(problemPulse().copy(clusterInfo = io.github.marcobockelbrink.kubepulse.core.ClusterInfo("v1.35.6")))
        compose.onNodeWithText(s(R.string.versions_kubernetes), useUnmergedTree = true).performScrollTo()
        return compose.onNodeWithText(s(R.string.versions_kubernetes), useUnmergedTree = true).fetchSemanticsNode() to
            compose.onNodeWithText("v1.35.6", useUnmergedTree = true).fetchSemanticsNode()
    }

    /** Sehr große Schrift: Werte unter der Beschriftung, linksbündig; sonst daneben. */
    @Test
    @org.robolectric.annotation.Config(qualifiers = "w360dp-h780dp", fontScale = 2.0f)
    fun versionsStackWithLargeFont() {
        val (label, value) = versionRow()
        // Nicht boundsInRoot: Das schneidet am Bildschirmrand ab.
        assertTrue(value.positionInRoot.y >= label.positionInRoot.y + label.size.height)
        assertEquals(label.positionInRoot.x, value.positionInRoot.x)
    }

    @Test
    fun versionsSideBySideWithNormalFont() {
        val (label, value) = versionRow()
        assertEquals(label.positionInRoot.y, value.positionInRoot.y)
        assertTrue(value.positionInRoot.x >= label.positionInRoot.x + label.size.width)
    }

    /** Ältere Agenten: Der Abschnitt fehlt. */
    @Test
    fun detailWithoutVersions() {
        showDetail(problemPulse())
        compose.onNodeWithText(s(R.string.versions_kubernetes)).assertDoesNotExist()
    }

    private fun watchFeed(devices: io.github.marcobockelbrink.kubepulse.watch.FakeWatchDevices, model: io.github.marcobockelbrink.kubepulse.model.AppModel) =
        io.github.marcobockelbrink.kubepulse.watch.WatchFeed(
            ui.scope, Dispatchers.Main,
            { io.github.marcobockelbrink.kubepulse.watch.WatchPublisher(io.github.marcobockelbrink.kubepulse.watch.FakeWatchChannel(), SecureFile(java.io.File(ui.dir, "w.bin"), ui.sealer)) },
            devices, { io.github.marcobockelbrink.kubepulse.widget.WidgetData(ui.repo, null, app.getSharedPreferences("w", 0)) },
            { ui.repo }, { app.resources }, { app.getSharedPreferences("kp.settings", 0) }, { Instant.now() },
        ).also { it.attach(model) }

    @Test
    fun watchPageOnlyWithOurWatchApp() {
        val record = ui.seed(testConfig("Echt"))
        val model = ui.model()
        val devices = io.github.marcobockelbrink.kubepulse.watch.FakeWatchDevices(emptySet())
        val feed = watchFeed(devices, model)
        compose.setContent { KubePulsRoot(model, watch = feed) }
        compose.runOnIdle { feed.onForeground() }
        compose.waitForIdle()
        compose.onNodeWithContentDescription(s(R.string.settings_title)).performClick()
        compose.onNodeWithText(s(R.string.watch_title)).assertDoesNotExist()

        devices.nodes = setOf("w1")
        compose.runOnIdle { feed.watchesChanged() }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.watch_title)).performScrollTo().performClick()
        compose.waitForIdle()
        for (t in listOf(R.string.watch_clusters_footer, R.string.watch_phone_only, R.string.watch_notifications_footer, R.string.watch_face_text)) {
            compose.onNodeWithText(s(t)).assertExists()
        }
        compose.onNodeWithText("Echt").assertIsOn().performClick()
        compose.waitForIdle()
        compose.onNodeWithText("Echt").assertIsOff()
        assertEquals(setOf(record.id), feed.settings.value?.deselected)
        compose.onNodeWithText(s(R.string.watch_notice_status)).assertIsOn()
        for (t in listOf(R.string.push_cert, R.string.push_node, R.string.push_support)) compose.onNodeWithText(s(t)).assertIsOff()
        compose.onNodeWithText(s(R.string.push_cve)).assertIsOff().performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_cve)).assertIsOn()
        assertEquals("ändert keine Schalter des Clusters", null, ui.repo.record(record.id)?.push)

        // Uhr-App weg: Die Seite schließt sich.
        devices.nodes = emptySet()
        compose.runOnIdle { feed.watchesChanged() }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.watch_face_text)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.settings_title)).assertExists()
        compose.onNodeWithText(s(R.string.watch_title)).assertDoesNotExist()
    }

    @Test
    fun watchPageIsHiddenInTheDemo() {
        val model = ui.model()
        val feed = watchFeed(io.github.marcobockelbrink.kubepulse.watch.FakeWatchDevices(), model)
        compose.setContent { KubePulsRoot(model, watch = feed) }
        compose.runOnIdle {
            feed.onForeground()
            model.startDemo()
        }
        compose.waitForIdle()
        compose.onNodeWithContentDescription(s(R.string.settings_title)).performClick()
        compose.waitForIdle()
        assertTrue(feed.settings.value!!.installed)
        compose.onNodeWithText(s(R.string.watch_title)).assertDoesNotExist()
        assertEquals(Route.Watch, Route.decode(Route.encode(Route.Watch)))
    }

    /** Drehen baut die Ansicht neu auf: Die offene Cluster-Seite bleibt offen, in der Demo wie bei echten Clustern. */
    @Test
    fun clusterPageSurvivesRotationInTheDemo() {
        val model = ui.model()
        val restoration = androidx.compose.ui.test.junit4.StateRestorationTester(compose)
        restoration.setContent { KubePulsRoot(model) }
        compose.runOnIdle { model.startDemo() }
        compose.waitForIdle()
        compose.onNodeWithText("Production").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText("KubeletNotReady").assertExists()

        restoration.emulateSavedInstanceStateRestore()
        compose.waitForIdle()
        compose.onNodeWithText("KubeletNotReady").assertExists()

        // Demo beenden führt weiterhin zur Übersicht.
        compose.onNodeWithText(s(R.string.demo_end)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.overview_no_clusters)).assertExists()
    }

    /** Demo beenden auf einer Cluster-Seite: zurück zur Übersicht, ohne Absturz. */
    @Test
    fun endingTheDemoOnAClusterPageShowsTheOverview() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.runOnIdle { model.startDemo() }
        compose.waitForIdle()
        compose.onNodeWithText("Production").performScrollTo().performClick()
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.demo_end)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.overview_no_clusters)).assertExists()
    }

    /** Tipp auf eine Mitteilung, während eine Demo-Cluster-Seite offen ist: Es öffnet sich der echte Cluster. */
    @Test
    fun notificationOnADemoClusterPageOpensTheRealCluster() {
        val record = ui.seed(testConfig("Echt"))
        val model = ui.model()
        var open by mutableStateOf<UUID?>(null)
        compose.setContent { KubePulsRoot(model, openCluster = open, onClusterOpened = { open = null }) }
        compose.runOnIdle { model.startDemo() }
        compose.waitForIdle()
        compose.onNodeWithText("Production").performScrollTo().performClick()
        compose.waitForIdle()

        compose.runOnIdle { open = record.id }
        compose.waitForIdle()
        assertFalse(model.isDemo.value)
        compose.onNodeWithContentDescription(s(R.string.nav_back)).assertExists()
        compose.onNodeWithText("Echt").assertExists()
    }

    @Test
    fun clusterPageSurvivesRotationWithRealClusters() {
        ui.seed(testConfig("Echt"))
        val model = ui.model()
        val restoration = androidx.compose.ui.test.junit4.StateRestorationTester(compose)
        restoration.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText("Echt").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithContentDescription(s(R.string.nav_back)).assertExists()
        compose.onNodeWithText("Echt").assertExists()

        restoration.emulateSavedInstanceStateRestore()
        compose.waitForIdle()
        compose.onNodeWithContentDescription(s(R.string.nav_back)).assertExists()
        compose.onNodeWithText("Echt").assertExists()
    }

    /** Android hat die App im Hintergrund beendet: Die Demo ist danach aus, also zurück zur Übersicht. */
    @Test
    fun restoreAfterTheDemoIsGoneStartsAtTheOverview() {
        var model = ui.model()
        val restoration = androidx.compose.ui.test.junit4.StateRestorationTester(compose)
        restoration.setContent { KubePulsRoot(model) }
        compose.runOnIdle { model.startDemo() }
        compose.waitForIdle()
        compose.onNodeWithContentDescription(s(R.string.settings_title)).performClick()
        compose.waitForIdle()
        compose.onNodeWithContentDescription(s(R.string.nav_back)).assertExists()

        model = ui.model()
        restoration.emulateSavedInstanceStateRestore()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.overview_no_clusters)).assertExists()
    }

    /** Ein langes Ereignis bricht auf schmalen Handys um, statt mit „…“ zu enden; ein langer Cluster-Name bleibt einzeilig. */
    @Test
    @org.robolectric.annotation.GraphicsMode(org.robolectric.annotation.GraphicsMode.Mode.NATIVE)
    fun longEventTitleWrapsInNarrowHistoryRow() {
        val gap = LogEntry("gap", UUID.randomUUID(), fixedNow, LogKind.HISTORY_GAP)
        val lost = LogEntry("lost", UUID.randomUUID(), fixedNow, LogKind.CONNECTION_LOST)
        val longName = "a-very-long-cluster-name-that-never-fits-on-a-phone"
        compose.setContent {
            KubePulsTheme {
                androidx.compose.foundation.layout.Column {
                    for ((tag, width) in listOf("narrow" to 300.dp, "wide" to 1000.dp)) {
                        // requiredWidth: unabhängig von der Breite des Testgeräts
                        val m = androidx.compose.ui.Modifier.requiredWidth(width)
                        androidx.compose.foundation.layout.Box(m.testTag("title-$tag")) { EventRow(gap, null, berlin24) }
                        androidx.compose.foundation.layout.Box(m.testTag("name-$tag")) { EventRow(lost, null, berlin24, clusterName = longName) }
                    }
                }
            }
        }
        fun height(tag: String) = compose.onNodeWithTag(tag).fetchSemanticsNode().size.height
        assertTrue("Ereignis bricht um", height("title-narrow") > height("title-wide"))
        assertEquals("Name bleibt einzeilig", height("name-wide"), height("name-narrow"))
    }
}
