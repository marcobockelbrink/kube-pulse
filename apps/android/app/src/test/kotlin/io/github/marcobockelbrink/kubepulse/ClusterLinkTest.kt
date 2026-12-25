package io.github.marcobockelbrink.kubepulse

import android.content.Intent
import android.net.Uri
import androidx.compose.ui.test.junit4.createEmptyComposeRule
import androidx.compose.ui.test.onNodeWithText
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.testConfig
import io.github.marcobockelbrink.kubepulse.ui.UiEnv
import org.junit.After
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.android.controller.ActivityController
import org.robolectric.annotation.Config
import java.util.UUID

/** Link der Uhr (oder einer fremden App) `kubepulse://cluster/<uuid>` bis zur Seite des Clusters. */
@RunWith(RobolectricTestRunner::class)
@Config(application = GraphTestApp::class)
class ClusterLinkTest {
    @get:Rule
    val compose = createEmptyComposeRule()

    private val ui = UiEnv()
    private lateinit var graph: FakeGraph

    // Nicht mit `ActivityScenario`: Es erkennt die Activity am Intent, den ein Link gerade austauscht, und wartet dann beim Schließen.
    private lateinit var activity: ActivityController<MainActivity>
    private lateinit var model: AppModel

    @Before
    fun setUp() {
        ui.seed(testConfig("Echt"))
        graph = FakeGraph(ui)
        FakeGraph.current = graph
        model = graph.model.value!!
        activity = Robolectric.buildActivity(MainActivity::class.java).setup()
        compose.waitForIdle()
    }

    @After
    fun tearDown() {
        activity.pause().stop().destroy()
        ui.close()
    }

    private fun open(id: Any) {
        activity.newIntent(Intent(Intent.ACTION_VIEW, Uri.parse("kubepulse://cluster/$id")))
        compose.waitForIdle()
    }

    private fun text(id: Int) = compose.onNodeWithText(activity.get().getString(id), substring = true)

    @Test
    fun unknownClusterDoesNothing() {
        model.startDemo()
        compose.waitForIdle()
        for (id in listOf(UUID.randomUUID(), "quatsch")) {
            open(id)
            assertTrue("Demo läuft weiter", model.isDemo.value)
            assertNull(model.problem.value)
            assertNull(model.pending.value)
        }
    }

    @Test
    fun knownClusterOpensBehindTheLock() {
        model.startDemo()
        compose.waitForIdle()
        open(testConfig("Echt").id)
        assertFalse("die Demo verdeckt ihn nicht", model.isDemo.value)
        text(R.string.lock_locked).assertExists()
        text(R.string.detail_signed_in_as).assertDoesNotExist()
        assertNull("Neuaufbau öffnet nicht noch einmal", activity.get().intent.data)

        graph.deliver(true)
        compose.waitForIdle()
        text(R.string.detail_signed_in_as).assertExists()
    }
}
