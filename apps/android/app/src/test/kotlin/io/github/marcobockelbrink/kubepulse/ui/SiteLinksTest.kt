package io.github.marcobockelbrink.kubepulse.ui

import android.content.Context
import androidx.test.core.app.ApplicationProvider
import io.github.marcobockelbrink.kubepulse.R
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.annotation.Config

/** Links to the website open the page in the language of the app texts, directly and without a redirect. */
@RunWith(RobolectricTestRunner::class)
class SiteLinksTest {
    private val context = ApplicationProvider.getApplicationContext<Context>()

    private fun links() = listOf(R.string.url_privacy, R.string.url_imprint, R.string.url_agent_update).map(context::getString)

    @Test
    @Config(qualifiers = "de")
    fun germanTextsLinkToTheGermanPages() {
        assertEquals(
            listOf(
                "https://kube-pulse.app/datenschutz/",
                "https://kube-pulse.app/impressum/",
                "https://kube-pulse.app/de/#update",
            ),
            links(),
        )
    }

    @Test
    @Config(qualifiers = "fr")
    fun otherLanguagesLinkToTheEnglishPages() {
        assertEquals(
            listOf(
                "https://kube-pulse.app/en/privacy/",
                "https://kube-pulse.app/en/imprint/",
                "https://kube-pulse.app/en/#update",
            ),
            links(),
        )
    }
}
