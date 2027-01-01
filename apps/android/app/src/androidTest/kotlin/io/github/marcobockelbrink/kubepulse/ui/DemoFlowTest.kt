package io.github.marcobockelbrink.kubepulse.ui

import android.app.LocaleManager
import android.app.UiAutomation
import android.content.Context
import android.content.Intent
import android.content.res.Configuration
import android.os.LocaleList
import android.os.ParcelFileDescriptor
import androidx.annotation.StringRes
import androidx.compose.ui.test.ExperimentalTestApi
import androidx.compose.ui.test.SemanticsMatcher
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.hasClickAction
import androidx.compose.ui.test.hasContentDescription
import androidx.compose.ui.test.hasScrollToNodeAction
import androidx.compose.ui.test.hasSetTextAction
import androidx.compose.ui.test.hasText
import androidx.compose.ui.test.isDialog
import androidx.compose.ui.test.hasAnyAncestor
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.onFirst
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performScrollToNode
import androidx.compose.ui.test.performTextReplacement
import androidx.test.core.app.ActivityScenario
import androidx.test.filters.SdkSuppress
import androidx.test.platform.app.InstrumentationRegistry
import io.github.marcobockelbrink.kubepulse.AppGraph
import io.github.marcobockelbrink.kubepulse.MainActivity
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.push.PushHost
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.StoredChain
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.runBlocking
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import java.net.URI
import java.time.Duration
import java.time.Instant
import java.util.UUID

/**
 * UI flows on a device: operates the real app with invented data, without an account. The same flows as `SmokeTests`
 * on iOS; the list is `testdata/uiflows/flows.txt`. Run with `make -C apps/android ui-test`.
 */
@OptIn(ExperimentalTestApi::class)
@SdkSuppress(minSdkVersion = 33) // app language per app
class DemoFlowTest {
    @get:Rule
    val compose = createEmptyComposeRule()

    private val instrumentation = InstrumentationRegistry.getInstrumentation()
    private val automation: UiAutomation = instrumentation.uiAutomation
    private val context: Context = instrumentation.targetContext.applicationContext
    private val locales = context.getSystemService(LocaleManager::class.java)
    private var scenario: ActivityScenario<MainActivity>? = null

    @Before
    fun setUp() = setLanguage("de")

    @After
    fun tearDown() {
        scenario?.close()
        instrumentation.runOnMainSync { model().endDemo() }
        automation.setRotation(UiAutomation.ROTATION_FREEZE_0)
        automation.setRotation(UiAutomation.ROTATION_UNFREEZE)
        shell("settings delete system font_scale")
        locales.applicationLocales = LocaleList.getEmptyLocaleList()
    }

    @Test
    fun overviewShowsDemoClusters() {
        launchDemo()
        for (name in listOf("Produktion", "Staging", "docker-lab")) waitFor(hasText(name))
    }

    /** Overview → cluster page → history → app settings → cluster settings. */
    @Test
    fun tourThroughScreens() {
        launchDemo()
        // Produktion is red, because worker-4 is not ready.
        openProduction()
        back()

        tap(hasText(text(R.string.history_title)) and hasClickAction())
        waitFor(hasContentDescription("worker-7", substring = true))
        back()

        openClusterSettings("Produktion")
        waitFor(hasText(text(R.string.cluster_agent_version)))
    }

    /** The demo does not allow renaming: a stored cluster, so that saving is tested as well. */
    @Test
    fun renameAndRestoreOriginalName() {
        val id = UUID.randomUUID()
        try {
            store(id, "Produktion")
            launch()
            openClusterSettings("Produktion")
            tap(hasText(text(R.string.cluster_name)) and hasClickAction())
            waitFor(hasSetTextAction()).performTextReplacement("Live")
            tap(hasText(text(R.string.cluster_rename_save)) and hasAnyAncestor(isDialog()))
            val restore = hasText(text(R.string.cluster_restore_original_name))
            waitFor(restore)
            waitFor(hasText("Live") and hasClickAction())

            back()
            back()
            waitFor(hasText("Live"))
            compose.onNode(hasText("Produktion")).assertDoesNotExist()
            assertEquals("stored name", "Live", repository().records().single { it.id == id }.config.name)

            openClusterSettings("Live")
            tap(restore)
            compose.waitUntilDoesNotExist(restore, TIMEOUT)
            waitFor(hasText("Produktion") and hasClickAction())
            assertEquals("restored name", "Produktion", repository().records().single { it.id == id }.config.name)
        } finally {
            repository().removeCluster(id)
            runBlocking { model().reloadStore().join() }
        }
    }

    @Test
    fun rotationKeepsThePage() {
        launchDemo()
        openProduction()
        for ((rotation, orientation) in listOf(
            UiAutomation.ROTATION_FREEZE_90 to Configuration.ORIENTATION_LANDSCAPE,
            UiAutomation.ROTATION_FREEZE_0 to Configuration.ORIENTATION_PORTRAIT,
        )) {
            assertTrue(automation.setRotation(rotation))
            compose.waitUntil("orientation $orientation", TIMEOUT) { orientation() == orientation }
            assertProductionIsOpen()
        }
    }

    @Test
    fun endingTheDemoOnAClusterPageShowsTheStart() {
        launchDemo()
        openProduction()
        tap(hasText(text(R.string.demo_end)))
        waitFor(hasText(text(R.string.demo_start)))
        compose.onNode(hasText(text(R.string.demo_banner))).assertDoesNotExist()
    }

    /** With large text the title of worker-7 needs two lines: its row must be taller than one with a short title. */
    @Test
    fun longHistoryTitlesWrap() {
        shell("settings put system font_scale 1.5")
        launchDemo()
        openProduction()
        scrollTo(hasText(text(R.string.history_show_all))).performClick()
        waitFor(hasText(text(R.string.history_title_cluster, "Produktion")))
        val long = rowHeight("Autoscaler")
        val short = rowHeight(text(R.string.event_device_enrolled))
        assertTrue("long title $long px, short title $short px", long > short * 1.2f)
    }

    @Test
    fun textsFollowTheLanguage() {
        for ((language, texts) in listOf(
            "de" to listOf("Demo · erfundene Daten", "Produktion", "Verlauf"),
            "en" to listOf("Demo · made-up data", "Production", "History"),
        )) {
            setLanguage(language)
            launchDemo()
            texts.forEach { waitFor(hasText(it)) }
            scenario?.close()
            instrumentation.runOnMainSync { model().endDemo() }
        }
    }

    // Steps

    private fun launch() {
        scenario = ActivityScenario.launch(Intent(context, MainActivity::class.java))
    }

    private fun launchDemo() {
        launch()
        tap(hasText(text(R.string.demo_start)))
        waitFor(hasText(text(R.string.demo_banner)))
    }

    private fun openProduction() {
        tap(hasText("Produktion") and hasClickAction())
        assertProductionIsOpen()
    }

    /** The cluster page is open: the back button exists only there, and the not ready node is listed. */
    private fun assertProductionIsOpen() {
        waitFor(hasContentDescription(text(R.string.nav_back)))
        waitFor(hasText("worker-4", substring = true))
        compose.onNode(hasContentDescription(text(R.string.settings_title))).assertDoesNotExist()
    }

    private fun openClusterSettings(name: String) {
        tap(hasContentDescription(text(R.string.settings_title)))
        waitFor(hasText(text(R.string.settings_privacy)))
        tap(hasText(name) and hasClickAction())
        waitFor(hasText(text(R.string.cluster_name)))
    }

    private fun back() = tap(hasContentDescription(text(R.string.nav_back)))

    private fun tap(matcher: SemanticsMatcher) {
        val node = waitFor(matcher)
        runCatching { node.performScrollTo() } // not inside a scrollable: already visible
        node.assertIsDisplayed()
        node.performClick()
    }

    private fun waitFor(matcher: SemanticsMatcher) = run {
        compose.waitUntil("found: ${matcher.description}", TIMEOUT) { compose.onAllNodes(matcher).fetchSemanticsNodes().isNotEmpty() }
        compose.onAllNodes(matcher).onFirst()
    }

    private fun scrollTo(matcher: SemanticsMatcher) = waitFor(matcher).performScrollTo()

    private fun rowHeight(title: String): Int {
        val row = hasContentDescription(title, substring = true)
        waitFor(hasScrollToNodeAction()).performScrollToNode(row)
        return compose.onAllNodes(row).onFirst().fetchSemanticsNode().size.height
    }

    // Device and app

    private fun text(@StringRes id: Int, vararg args: Any): String = context.getString(id, *args)

    private fun orientation(): Int? {
        var value: Int? = null
        scenario?.onActivity { value = it.resources.configuration.orientation }
        return value
    }

    private fun setLanguage(tag: String) {
        locales.applicationLocales = LocaleList.forLanguageTags(tag)
        // The system passes the language on to the running process a little later.
        compose.waitUntil("language $tag", TIMEOUT) { text(R.string.app_language) == tag }
    }

    private fun shell(command: String) {
        ParcelFileDescriptor.AutoCloseInputStream(automation.executeShellCommand(command)).use { it.readBytes() }
    }

    private fun model(): AppModel = runBlocking { (context as AppGraph).model.filterNotNull().first() }

    private fun repository() = (context as PushHost).pushRepository()

    /** Puts a cluster into the app's own encrypted store; without a device key the app does not connect. */
    private fun store(id: UUID, name: String) {
        model() // has opened the store
        val now = Instant.now()
        val end = now + Duration.ofDays(30)
        val config = ClusterConfig(
            id = id, name = name, addr = "pulse.example.org:9090", enrollAddr = "pulse.example.org:9443",
            issuer = URI("https://login.example.org/realms/kube-pulse"), clientId = "kube-pulse", serverCaDer = byteArrayOf(1, 2, 3),
        )
        assertTrue(repository().open())
        repository().putCluster(ClusterRecord(config, now, end, "alice", null), StoredChain(listOf(byteArrayOf(9)), end))
        runBlocking { model().reloadStore().join() }
    }

    private companion object {
        const val TIMEOUT = 15_000L
    }
}
