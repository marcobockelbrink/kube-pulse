package io.github.marcobockelbrink.kubepulse.ui

import android.app.Application
import androidx.test.core.app.ApplicationProvider
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.time.Instant

@RunWith(RobolectricTestRunner::class)
class TextsTest {
    private val res = ApplicationProvider.getApplicationContext<Application>().resources
    private val now = Instant.parse("2026-12-10T12:00:00Z")

    /** Frischer Puls: nicht „vor 0 s“, sondern „gerade eben“; ab 5 s die Sekunden. */
    @Test
    fun freshPulseReadsJustNow() {
        assertEquals("just now", age(res, now, now))
        assertEquals("just now", age(res, now.minusSeconds(4), now))
        assertEquals("5 s ago", age(res, now.minusSeconds(5), now))
    }
}
