package io.github.marcobockelbrink.kubepulse.wear.ui

import android.graphics.Bitmap
import android.graphics.Canvas
import android.text.format.DateFormat
import androidx.activity.ComponentActivity
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.SemanticsActions
import androidx.compose.ui.semantics.SemanticsNode
import androidx.compose.ui.semantics.SemanticsProperties
import androidx.compose.ui.semantics.getOrNull
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotEnabled
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasScrollToIndexAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isRoot
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.onRoot
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performRotaryScrollInput
import androidx.compose.ui.test.performScrollToIndex
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.swipeRight
import androidx.compose.ui.text.TextLayoutResult
import androidx.compose.ui.unit.Density
import androidx.wear.compose.foundation.AmbientMode
import androidx.wear.compose.foundation.AmbientModeManager
import androidx.wear.compose.foundation.LocalAmbientModeManager
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushException
import io.github.marcobockelbrink.kubepulse.core.watch.WatchCluster
import io.github.marcobockelbrink.kubepulse.core.watch.WatchContent
import io.github.marcobockelbrink.kubepulse.core.watch.WatchFault
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStore
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetCluster
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetRelayReading
import io.github.marcobockelbrink.kubepulse.wear.ACCESS
import io.github.marcobockelbrink.kubepulse.wear.MemoryStorage
import io.github.marcobockelbrink.kubepulse.wear.OpenResult
import io.github.marcobockelbrink.kubepulse.wear.PhoneLink
import io.github.marcobockelbrink.kubepulse.wear.START
import io.github.marcobockelbrink.kubepulse.wear.TestClock
import io.github.marcobockelbrink.kubepulse.wear.WearModel
import io.github.marcobockelbrink.kubepulse.wear.cluster
import io.github.marcobockelbrink.kubepulse.wear.payload
import io.github.marcobockelbrink.kubepulse.wear.reports
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.suspendCancellableCoroutine
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.io.File
import java.time.Instant
import java.util.Locale
import java.util.TimeZone
import java.util.UUID
import kotlin.coroutines.resume

/**
 * Oberfläche auf einer kleinen runden Uhr. Jeder Fall läuft deutsch und englisch. Mit `KP_WEAR_SHOTS=<Verzeichnis>` landen
 * Bilder für die Sichtprobe dort.
 */
@RunWith(RobolectricTestRunner::class)
@Config(qualifiers = "de-w227dp-h227dp-round-watch-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class WearScreensTest : WearScreens(german = true)

@RunWith(RobolectricTestRunner::class)
@Config(qualifiers = "en-rUS-w227dp-h227dp-round-watch-xhdpi")
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class WearScreensEnglishTest : WearScreens(german = false)

abstract class WearScreens(private val german: Boolean) {
    @get:Rule val compose = createAndroidComposeRule<ComponentActivity>()

    private val zone = TimeZone.getDefault()
    private val now = START
    private var opened: UUID? = null

    @Before fun utc() = TimeZone.setDefault(TimeZone.getTimeZone("UTC"))
    @After fun zoneBack() = TimeZone.setDefault(zone)

    private fun t(de: String, en: String) = if (german) de else en
    private val stand get() = t("Stand 14:26", "As of " + pm("2:26"))

    /** Vor „PM“ steht je nach ICU-Version ein gewöhnliches oder ein schmales Leerzeichen. */
    private fun pm(time: String) = time + DateFormat.getBestDateTimePattern(Locale.US, "hma").substringAfter("mm").dropLast(1) + "PM"
    private val list = hasScrollToIndexAction()

    private fun shown(c: WatchCluster, relay: WidgetRelayReading? = null) = c to WidgetCluster(c.id, c.name, c.reading, relay)
    private fun content(vararg c: WatchCluster, source: WatchContent.Source = WatchContent.Source.PHONE) = WatchContent(source, c.map { shown(it) })
    private fun faults(n: Int) = (1..n).map { WatchFault("pod-$it", t("hängt", "stuck")) }
    private fun relay(l: Light, at: Instant = now) = WidgetRelayReading(ClusterRelayState(sleep = null, lastReport = at, signedOff = null, status = l), at)

    private fun show(fontScale: Float = 1f, ui: @Composable () -> Unit) = compose.setContent {
        CompositionLocalProvider(LocalDensity provides Density(LocalDensity.current.density, fontScale)) {
            WearTheme { Box(Modifier.background(Color.Black)) { ui() } }
        }
    }

    private fun showList(c: WatchContent, fontScale: Float = 1f, outdated: Boolean = false) =
        show(fontScale) { ClusterListScreen(c, now, onOpen = { opened = it }, phoneOutdated = outdated) }

    private fun showCluster(c: WatchCluster, relay: WidgetRelayReading? = null, demo: Boolean = false, fontScale: Float = 1f, open: suspend () -> OpenResult = { OpenResult.SHOWN }) =
        show(fontScale) { ClusterScreen(c, shown(c, relay).second, demo, now, open) }

    private fun see(m: SemanticsMatcher) {
        compose.onNode(list).performScrollToNode(m)
        compose.onNode(m).assertIsDisplayed()
    }
    private fun see(text: String) = see(hasText(text))
    private fun missing(text: String) = compose.onAllNodesWithText(text, substring = true).assertCountEquals(0)

    private fun shot(name: String) {
        val dir = System.getenv("KP_WEAR_SHOTS") ?: return
        compose.waitForIdle()
        File(dir).mkdirs()
        val view = compose.activity.window.decorView
        val image = Bitmap.createBitmap(view.width, view.height, Bitmap.Config.ARGB_8888)
        compose.runOnUiThread { view.draw(Canvas(image)) }
        File(dir, "${t("de", "en")}-$name.png").outputStream().use { image.compress(Bitmap.CompressFormat.PNG, 100, it) }
    }

    @Test
    fun worstClusterFirstWithNumberAndStand() {
        val red = cluster(name = "prod-2", light = WidgetLight.RED, faults = faults(2), more = 1)
        showList(content(cluster(name = "alpha", light = WidgetLight.GREEN), cluster(name = "beta", light = WidgetLight.YELLOW), red))
        shot("liste")
        val rows = compose.onAllNodes(hasClickAction()).fetchSemanticsNodes().sortedBy { it.boundsInRoot.top }
        assertEquals("prod-2", rows.first().config[SemanticsProperties.Text].first().text)
        see(hasText("prod-2") and hasText("3"))
        // Jede Zeile sagt den Zustand als Wort, nicht nur als Farbe.
        see(hasContentDescription(t("prod-2, Rot, 3 Fehler", "prod-2, Red, 3 problems")))
        see(hasContentDescription(t("beta, Gelb", "beta, Yellow")) and hasText(t("Gelb", "Yellow")))
        see(hasContentDescription(t("alpha, Grün", "alpha, Green")) and hasText("ok"))
        see(stand)
        see(hasContentDescription(t("prod-2, Rot, 3 Fehler", "prod-2, Red, 3 problems")))
        compose.onNode(hasText("prod-2") and hasClickAction()).performClick()
        assertEquals(red.id, opened)
    }

    @Test
    fun everyStateHasAWordAndItsOwnSymbol() {
        val words = WidgetLight.entries.associateWith { l ->
            compose.activity.getString(LightLook.of(l).word)
        }
        assertEquals(WidgetLight.entries.size, words.values.toSet().size)
        assertEquals(WidgetLight.entries.size, WidgetLight.entries.map { LightLook.of(it).icon }.toSet().size)
        // Auf Schwarz zählen immer die hellen Farben, auch wenn die Uhr „hell“ meldet.
        assertEquals(0xFFEF4444.toInt(), LightLook.of(WidgetLight.RED).color(compose.activity))
        showList(content(*WidgetLight.entries.map { cluster(name = it.name, light = it) }.toTypedArray()))
        for ((l, word) in words) see(hasContentDescription("${l.name}, $word"))
    }

    @Test
    fun sevenFaultsShowFiveAndMore() {
        showCluster(cluster(faults = faults(5), more = 2))
        shot("cluster")
        see(t("7 Fehler · Stand 14:26", "7 problems · As of " + pm("2:26")))
        for (i in 1..5) see("pod-$i")
        see(t("+2 weitere", "+2 more"))
        missing(t("Details am Handy", "Details on your phone"))
    }

    /** Farbe vom Relay, Fehler vom Handy: Sind sie über 60 s älter, tragen sie ihre eigene Zeit, und nirgends steht ihre Zahl daneben. */
    @Test
    fun olderFaultsNameTheirOwnTime() {
        val old = cluster(at = now.minusSeconds(120), faults = faults(1), more = 7)
        showCluster(old, relay(Light.YELLOW))
        see(stand)
        see(t("8 Fehler, gesehen um 14:24", "8 problems, seen at " + pm("2:24")))
        val facts = ClusterFacts(old, shown(old, relay(Light.YELLOW)).second, now)
        assertEquals(0, facts.listed)
        assertEquals(t("prod-1, Gelb", "prod-1, Yellow"), facts.spoken(compose.activity, "prod-1"))
    }

    @Test
    fun faultsWithinAMinuteCountAsCurrent() {
        val c = cluster(at = now.minusSeconds(60), faults = faults(1), more = 7)
        val facts = ClusterFacts(c, shown(c, relay(Light.YELLOW)).second, now)
        assertEquals(8, facts.listed)
        assertEquals(null, facts.seen(compose.activity))
    }

    @Test
    fun redWithoutTextsPointsToThePhone() {
        showCluster(cluster(light = WidgetLight.RED, more = 4))
        see(t("Rot. Details am Handy", "Red. Details on your phone"))
        see(stand)
        missing(t("weitere", "more"))
    }

    /** Eine Stunde alt: grau und ohne Texte. */
    @Test
    fun oldReadingIsGreyWithoutTexts() {
        showCluster(cluster(light = WidgetLight.RED, at = now.minusSeconds(3601), faults = faults(2)))
        see(t("Stand veraltet", "Out of date"))
        missing("pod-")
    }

    @Test
    fun blueShowsProgress() {
        showCluster(cluster(light = WidgetLight.UPDATING, update = "3/14 Nodes"))
        see(t("Update läuft", "Updating"))
        see("3/14 Nodes")
    }

    @Test
    fun neverAnythingYetPointsToThePhone() {
        showList(WatchContent(WatchContent.Source.NOTHING, emptyList()))
        shot("leer")
        see(t("Öffne Kube Pulse auf dem Handy", "Open Kube Pulse on your phone"))
    }

    /** Der Relay sagte vor 30 s noch etwas anderes, das Paket vom Handy ist jünger: Liste und Seite zeigen seine Farbe. */
    @Test
    fun newColourFromThePhoneBeatsAnOlderRelayAnswer() {
        val c = cluster(light = WidgetLight.RED, at = now.minusSeconds(2), faultsAt = null)
        val old = WidgetRelayReading(ClusterRelayState(null, now.minusSeconds(120), null, Light.GREEN), now.minusSeconds(30))
        showList(WatchContent(WatchContent.Source.PHONE, listOf(shown(c, old))))
        see(t("Rot", "Red"))
    }

    @Test
    fun newColourOnThePageBeatsAnOlderRelayAnswer() {
        val c = cluster(light = WidgetLight.RED, at = now.minusSeconds(2), faultsAt = null)
        val old = WidgetRelayReading(ClusterRelayState(null, now.minusSeconds(120), null, Light.GREEN), now.minusSeconds(30))
        showCluster(c, old)
        see(t("Rot. Details am Handy", "Red. Details on your phone"))
    }

    @Test
    fun greenFromThePhoneBeatsAnOlderRed() {
        val c = cluster(light = WidgetLight.GREEN, at = now.minusSeconds(2), faultsAt = null)
        val old = WidgetRelayReading(ClusterRelayState(null, now.minusSeconds(120), null, Light.RED), now.minusSeconds(30))
        showList(WatchContent(WatchContent.Source.PHONE, listOf(shown(c, old))))
        see("ok")
        missing(t("Rot", "Red"))
    }

    @Test
    fun oldPhoneAppMustBeUpdated() {
        showList(WatchContent(WatchContent.Source.NOTHING, emptyList()), outdated = true)
        shot("handy-alt")
        see(t("Aktualisiere Kube Pulse auf dem Handy", "Update Kube Pulse on your phone"))
    }

    @Test
    fun nothingSelectedPointsToTheSettings() {
        showList(content())
        shot("nichts-gewaehlt")
        see(t("Keine Cluster für die Uhr gewählt. Auswahl am Handy unter Einstellungen → Uhr.", "No clusters selected for the watch. Choose them on your phone in Settings → Watch."))
    }

    @Test
    fun lockedStoreSaysSo() {
        showList(WatchContent(WatchContent.Source.UNREADABLE, emptyList()))
        see(t("Uhr zuerst entsperren", "Unlock your watch first"))
    }

    @Test
    fun demoIsMarkedInTheList() {
        showList(content(cluster(), source = WatchContent.Source.DEMO))
        shot("demo")
        see("Demo")
    }

    @Test
    fun demoIsMarkedOnTheClusterPage() {
        showCluster(cluster(), demo = true)
        see("Demo")
    }

    @Test
    fun showOnPhoneSaysWhatHappened() {
        var answer = CompletableDeferred<OpenResult>()
        showCluster(cluster(), open = { answer.await() })
        val button = hasText(t("Auf dem Handy zeigen", "Show on phone")) and hasClickAction()
        for ((result, text) in listOf(
            OpenResult.SHOWN to t("Am Handy geöffnet", "Opened on your phone"),
            OpenResult.FAILED to t("Nicht geklappt. Öffne Kube Pulse auf dem Handy", "That didn’t work. Open Kube Pulse on your phone"),
            OpenResult.UNREACHABLE to t("Handy nicht erreichbar", "Phone not reachable"),
        )) {
            see(button)
            compose.onNode(button).performClick()
            compose.onNode(button).assertIsNotEnabled()
            compose.onNodeWithText(t("Einen Moment…", "One moment…")).assertIsDisplayed()
            answer.complete(result)
            compose.waitForIdle()
            missing(t("Einen Moment", "One moment"))
            compose.onNodeWithText(text).assertIsDisplayed() // ohne selbst zu scrollen
            answer = CompletableDeferred()
        }
        shot("handy")
    }

    /** Große Schrift und lange Namen: Alles bricht um, nichts wird abgeschnitten, auch nicht vom runden Rand. */
    @Test
    fun nothingIsCutOffWithLargeFontInTheList() {
        val long = "produktion-europa-west-frankfurt-01"
        showList(content(cluster(name = long, light = WidgetLight.RED, faults = faults(5), more = 120), cluster(name = "b", light = WidgetLight.UNREACHABLE), source = WatchContent.Source.DEMO), 1.3f)
        shot("liste-gross")
        checkAllItems(items = 4)
    }

    @Test
    fun nothingIsCutOffWithLargeFontOnTheClusterPage() {
        val long = "produktion-europa-west-frankfurt-01"
        val f = listOf(WatchFault("kube-system/ingress-nginx-controller-7f9c6d5b8-x2v4q", t("startet ständig neu", "keeps restarting"))) + faults(4)
        showCluster(cluster(name = long, light = WidgetLight.RED, faults = f, more = 120), fontScale = 1.3f)
        shot("cluster-gross")
        checkAllItems(items = 11)
    }

    @Test
    fun nothingIsCutOffWithLargeFontInTheHints() {
        showList(content(), 1.3f)
        shot("nichts-gewaehlt-gross")
        checkAllItems(items = 2)
    }

    private fun checkAllItems(items: Int) {
        for (i in 0 until items) {
            compose.onNode(list).performScrollToIndex(i)
            compose.waitForIdle()
            val root = compose.onRoot().fetchSemanticsNode().boundsInRoot
            val texts = compose.onAllNodes(SemanticsMatcher.keyIsDefined(SemanticsActions.GetTextLayoutResult), useUnmergedTree = true).fetchSemanticsNodes()
            assertTrue(texts.isNotEmpty())
            for (n in texts) {
                val text = n.config.getOrNull(SemanticsProperties.Text)?.joinToString { it.text }
                val l = layout(n)
                assertFalse("$text", l.hasVisualOverflow)
                for (line in 0 until l.lineCount) {
                    assertFalse("$text", l.isLineEllipsized(line))
                    val left = n.positionInRoot.x + l.getLineLeft(line)
                    val right = n.positionInRoot.x + l.getLineRight(line)
                    assertTrue("$text: $left..$right", left >= 0 && right <= root.width + 0.5f)
                }
            }
        }
        // In Ruhe steht der Anfang ganz im Kreis.
        compose.onNode(list).performScrollToIndex(0)
        compose.waitForIdle()
        val r = compose.onRoot().fetchSemanticsNode().boundsInRoot.width / 2
        val first = compose.onAllNodes(SemanticsMatcher.keyIsDefined(SemanticsActions.GetTextLayoutResult), useUnmergedTree = true).fetchSemanticsNodes()
            .filter { it.boundsInRoot.top > 0 }.minBy { it.positionInRoot.y }
        val l = layout(first)
        for (line in 0 until l.lineCount) {
            val y = first.positionInRoot.y + l.getLineTop(line) - r
            if (y > 0) continue
            for (x in listOf(l.getLineLeft(line), l.getLineRight(line))) {
                val dx = first.positionInRoot.x + x - r
                assertTrue("Zeile $line ragt aus dem Kreis", dx * dx + y * y <= r * r)
            }
        }
    }

    private fun layout(n: SemanticsNode): TextLayoutResult =
        mutableListOf<TextLayoutResult>().also { n.config[SemanticsActions.GetTextLayoutResult].action!!.invoke(it) }.single()

    /** Dauerdisplay, wie es das System steuert: Nur seine Ticks kommen sicher an. */
    private class FakeAmbient : AmbientModeManager {
        override var currentAmbientMode: AmbientMode by mutableStateOf(AmbientMode.Interactive)
        private val waiting = mutableListOf<() -> Unit>()
        override suspend fun withAmbientTick(block: () -> Unit) = suspendCancellableCoroutine { c ->
            waiting += {
                block()
                c.resume(Unit)
            }
        }
        fun sleep() { currentAmbientMode = AmbientMode.Ambient(isBurnInProtectionRequired = false, isLowBitAmbientSupported = false) }
        fun wake() { currentAmbientMode = AmbientMode.Interactive }
        fun tick() = waiting.toList().also { waiting.clear() }.forEach { it() }
    }

    private val ambient = FakeAmbient()
    private val clock = TestClock()
    @Volatile private var asked = 0
    @Volatile private var relayLight: Light? = null
    private val prod = UUID.randomUUID()

    /** App mit einem roten Cluster und einem Fehler, Stand jetzt; der Relay antwortet mit [relayLight]. */
    private fun showApp(name: String = "prod-1", faults: List<WatchFault> = faults(1)) {
        val store = WatchStore(MemoryStorage(), {
            asked++
            relayLight?.let { l -> reports(l, clock.now) } ?: Result.failure(PushException(PushError.OFFLINE))
        }, clock)
        val model = WearModel(store, NoPhone, {}, clock)
        runBlocking { model.received(payload(UUID.randomUUID(), 1, cluster(prod, name, WidgetLight.RED, faults = faults, relay = ACCESS))) }
        compose.setContent { CompositionLocalProvider(LocalAmbientModeManager provides ambient) { WearApp(model, clock) } }
        compose.waitUntil(5_000) { asked == 1 }
        compose.waitForIdle()
    }

    /** Im Dauerdisplay ruht die Uhr zwischen den Ticks: Ohne neuen Inhalt wird der Stand trotzdem grau, und das ohne Netz. */
    @Test
    fun oldReadingTurnsGreyInAmbientMode() {
        showApp()
        compose.onNode(hasText("prod-1") and hasClickAction()).performClick()
        see("pod-1")
        compose.runOnIdle { ambient.sleep() }
        compose.waitForIdle()
        clock.advance(3601)
        compose.runOnIdle { ambient.tick() }
        compose.waitForIdle()
        see(t("Stand veraltet", "Out of date"))
        missing("pod-1")
        repeat(3) {
            clock.advance(61)
            compose.runOnIdle { ambient.tick() }
            compose.waitForIdle()
        }
        assertEquals("kein Netz im Dauerdisplay", 1, asked)
        compose.runOnIdle { ambient.wake() }
        compose.waitForIdle()
        missing("pod-1") // nicht nur verborgen
    }

    /** Alles, was Bedienungshilfen lesen könnten, auch in nicht zusammengefassten Knoten. */
    private fun readable() = compose.onAllNodes(SemanticsMatcher("alle") { true }, useUnmergedTree = true).fetchSemanticsNodes()
        .joinToString("\n") { n -> n.config.joinToString { (key, value) -> "${key.name}=$value" } }

    private fun top(m: SemanticsMatcher) = compose.onNode(m).fetchSemanticsNode().boundsInRoot

    /** Im Dauerdisplay liest jeder mit: keine Namen, keine Fehlertexte; Zustand, Zahl und Stand bleiben an ihrem Platz. */
    @Test
    fun ambientListHidesNames() {
        showApp()
        val row = hasText("1") and hasClickAction()
        val before = top(row) to top(hasText(stand))
        assertTrue(readable().contains("prod-1"))
        compose.runOnIdle { ambient.sleep() }
        compose.waitForIdle()
        shot("dauer-liste")
        assertFalse(readable().contains("prod-1"))
        compose.onNode(row and hasText("•••") and hasContentDescription(t("Rot, 1 Fehler", "Red, 1 problem"))).assertIsDisplayed()
        assertEquals("nichts verrutscht", before, top(row) to top(hasText(stand)))
        compose.runOnIdle { ambient.wake() }
        compose.waitForIdle()
        compose.onNode(hasContentDescription(t("prod-1, Rot, 1 Fehler", "prod-1, Red, 1 problem"))).assertIsDisplayed()
    }

    @Test
    fun ambientClusterPageHidesNamesAndFaults() {
        val long = "produktion-europa-west-frankfurt-01"
        showApp(long, listOf(WatchFault("ingress-nginx-controller-7f9c6d5b8-x2v4q", t("startet ständig neu", "keeps restarting"))))
        val secrets = listOf(long, "ingress-nginx", t("startet ständig neu", "keeps restarting"))
        compose.onNode(hasText(long) and hasClickAction()).performClick()
        compose.waitForIdle()
        val summary = hasText(t("1 Fehler · Stand 14:26", "1 problem · As of " + pm("2:26")))
        val word = hasText(t("Rot", "Red"))
        val before = top(word) to top(summary)
        for (s in secrets) assertTrue(s, readable().contains(s))
        compose.runOnIdle { ambient.sleep() }
        compose.waitForIdle()
        shot("dauer-cluster")
        for (s in secrets) assertFalse(s, readable().contains(s))
        compose.onNode(word).assertIsDisplayed()
        compose.onNode(summary).assertIsDisplayed()
        assertEquals("nichts verrutscht", before, top(word) to top(summary))
        compose.runOnIdle { ambient.wake() }
        compose.waitForIdle()
        for (s in secrets) assertTrue(s, readable().contains(s))
    }

    /** Beim Aufwachen sofort: erst nie das alte Rot, dann die neue Farbe vom Relay. */
    @Test
    fun wakingUpShowsTheTruthAndAsksTheRelay() {
        showApp()
        compose.runOnIdle { ambient.sleep() }
        compose.waitForIdle()
        clock.advance(3601) // ohne einen einzigen Tick
        compose.runOnIdle { ambient.wake() }
        compose.waitForIdle()
        compose.onNode(hasContentDescription(t("prod-1, Stand veraltet", "prod-1, Out of date"))).assertIsDisplayed()
        compose.waitUntil(5_000) { asked == 2 }
        clock.advance(61)
        relayLight = Light.GREEN
        compose.runOnIdle { ambient.sleep() }
        compose.waitForIdle()
        compose.runOnIdle { ambient.wake() }
        val green = hasContentDescription(t("prod-1, Grün", "prod-1, Green"))
        compose.waitUntil(5_000) { compose.onAllNodes(green).fetchSemanticsNodes().isNotEmpty() }
    }

    /** Neu gerechnet wird zur vollen Minute, aber nie erst nach dem Ablauf von Farbe oder Fehlertexten. */
    @Test
    fun nextLookIsNeverAfterTheReadingExpires() {
        val at = Instant.parse("2025-12-23T14:26:40Z")
        fun next(readingAge: Long, faultAge: Long = readingAge) = nextLook(
            content(cluster(at = at.minusSeconds(readingAge), faults = faults(1), faultsAt = at.minusSeconds(faultAge))), at,
        )
        assertEquals(Instant.parse("2025-12-23T14:27:00Z"), next(60))
        assertEquals("Farbe", at.plusSeconds(6), next(3595))
        assertEquals("Fehler", at.plusSeconds(4), next(60, 3597))
        assertEquals("schon abgelaufen", Instant.parse("2025-12-23T14:27:00Z"), next(3700))
        assertEquals(Instant.parse("2025-12-23T14:27:00Z"), nextLook(null, at))
    }

    /** Krone oder Lünette scrollen beide Seiten, ohne dass vorher jemand die Anzeige berührt. */
    @OptIn(ExperimentalTestApi::class)
    @Test
    fun crownScrollsBothPages() {
        val clock = TestClock()
        val model = WearModel(WatchStore(MemoryStorage(), { Result.failure(PushException(PushError.OFFLINE)) }, clock), NoPhone, {}, clock)
        val clusters = (1..9).map { cluster(name = "c$it", light = WidgetLight.RED, faults = faults(5)) }
        runBlocking { model.received(payload(UUID.randomUUID(), 1, *clusters.toTypedArray(), demo = true)) }
        compose.setContent { WearApp(model, clock) }
        compose.waitForIdle()
        shot("app-liste")
        fun turn(end: String) {
            compose.onAllNodesWithText(end).assertCountEquals(0)
            compose.onNode(isRoot()).performRotaryScrollInput { repeat(10) { rotateToScrollVertically(300f) } }
            compose.waitForIdle()
            compose.onNodeWithText(end).assertIsDisplayed()
        }
        turn("c9")
        compose.onNodeWithText("c9").performClick()
        compose.waitForIdle()
        shot("app-cluster")
        turn(t("Auf dem Handy zeigen", "Show on phone"))
    }

    private object NoPhone : PhoneLink {
        override suspend fun appMissing() = false
        override suspend fun ack(epoch: UUID, seq: Long) = Unit
        override suspend fun need() = Unit
        override suspend fun latest(): Result<String?> = Result.success(null)
        override suspend fun open(id: UUID) = OpenResult.UNREACHABLE
    }

    /** Liste, Cluster-Seite, Wischen, Zurück-Taste, und ein entfernter Cluster schließt seine Seite. */
    @Test
    fun opensAndClosesTheClusterPage() {
        val clock = TestClock()
        val epoch = UUID.randomUUID()
        val prod = cluster(name = "prod-1", faults = faults(1))
        val lab = cluster(name = "labor", light = WidgetLight.GREEN)
        val model = WearModel(WatchStore(MemoryStorage(), { Result.failure(PushException(PushError.OFFLINE)) }, clock), NoPhone, {}, clock)
        runBlocking { model.received(payload(epoch, 1, prod, lab)) }
        compose.setContent { WearApp(model, clock) }
        val row = hasText("prod-1") and hasClickAction()
        val button = t("Auf dem Handy zeigen", "Show on phone")
        fun open() {
            compose.onNode(row).performClick()
            see(button)
        }
        open()
        compose.onNode(isRoot()).performTouchInput { swipeRight() }
        compose.waitForIdle()
        missing(button)
        open()
        compose.runOnUiThread { compose.activity.onBackPressedDispatcher.onBackPressed() }
        compose.waitForIdle()
        missing(button)
        open()
        runBlocking { model.received(payload(epoch, 2, lab)) }
        compose.waitForIdle()
        missing(button)
        missing("prod-1")
        see("labor")
    }
}
