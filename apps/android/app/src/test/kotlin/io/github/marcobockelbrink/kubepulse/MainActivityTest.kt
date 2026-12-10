package io.github.marcobockelbrink.kubepulse

import android.os.Looper
import android.view.WindowManager
import androidx.test.core.app.ActivityScenario
import io.github.marcobockelbrink.kubepulse.model.testConfig
import io.github.marcobockelbrink.kubepulse.ui.UiEnv
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config

@RunWith(RobolectricTestRunner::class)
@Config(application = GraphTestApp::class)
class MainActivityTest {
    private val ui = UiEnv()
    private lateinit var graph: FakeGraph

    @Before
    fun setUp() {
        ui.seed(testConfig("Echt"))
        graph = FakeGraph(ui)
        FakeGraph.current = graph
    }

    @After
    fun tearDown() = ui.close()

    private fun idle() = shadowOf(Looper.getMainLooper()).idle()

    private fun secure(s: ActivityScenario<MainActivity>): Boolean {
        var on = false
        s.onActivity { on = it.window.attributes.flags and WindowManager.LayoutParams.FLAG_SECURE != 0 }
        return on
    }

    /** Drehen/Dunkelmodus während der Abfrage: Ergebnis kommt an, und später fragt die Sperre wieder. */
    @Test
    fun recreatedDuringPromptStillUnlocksAndAsksAgain() {
        ActivityScenario.launch(MainActivity::class.java).use { s ->
            idle()
            assertTrue(graph.lock.isLocked.value)
            assertEquals("von selbst gefragt", 1, graph.shows.size)

            s.recreate()
            idle()
            graph.deliver(true) // androidx liefert an den Callback der neuen Activity
            idle()
            assertFalse("Ergebnis nach dem Neuanlegen angekommen", graph.lock.isLocked.value)

            // Wieder gesperrt (Karenzzeit vorbei): die Abfrage hängt nicht und entsperrt erneut.
            graph.lock.onBackground()
            graph.now += 6 * 60_000
            graph.lock.onForeground()
            idle()
            assertTrue(graph.lock.isLocked.value)
            assertEquals(2, graph.shows.size)
            graph.deliver(true)
            idle()
            assertFalse(graph.lock.isLocked.value)
        }
    }

    /** Android 10 bis 12L: ohne FLAG_SECURE zeigt die App-Übersicht Cluster-Namen und Zustände. */
    @Test
    @Config(sdk = [30])
    fun secureFlagOnAndroid11OutsideDemo() {
        ActivityScenario.launch(MainActivity::class.java).use { s ->
            idle()
            assertTrue(secure(s))
            graph.model.value!!.startDemo()
            idle()
            assertFalse("Demo: erfundene Daten", secure(s))
        }
    }

    /** Ab Android 13 genügt `setRecentsScreenshotEnabled(false)`; Bildschirmfotos in der App bleiben möglich. */
    @Test
    @Config(sdk = [33])
    fun noSecureFlagOnAndroid13() {
        ActivityScenario.launch(MainActivity::class.java).use { s ->
            idle()
            assertFalse(secure(s))
        }
    }
}
