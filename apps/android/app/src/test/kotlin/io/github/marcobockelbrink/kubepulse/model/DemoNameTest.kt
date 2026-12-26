package io.github.marcobockelbrink.kubepulse.model

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/** The first demo cluster is named in the app's language, like the widget preview; same as iOS. */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class DemoNameTest {
    private fun demoNames(): List<String> {
        var names = emptyList<String>()
        runTest {
            val model = TestEnv(this).model()
            runCurrent()
            model.startDemo()
            runCurrent()
            names = model.clusters.value.map { it.name }
            model.endDemo()
        }
        return names
    }

    @Test
    @Config(qualifiers = "en")
    fun englishDemoSaysProduction() = assertEquals(setOf("Production", "Staging", "docker-lab"), demoNames().toSet())

    @Test
    @Config(qualifiers = "de")
    fun germanDemoSaysProduktion() = assertEquals(setOf("Produktion", "Staging", "docker-lab"), demoNames().toSet())
}
