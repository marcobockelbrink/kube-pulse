package io.github.marcobockelbrink.kubepulse.wear.face

import android.content.ComponentName
import android.content.Context
import android.content.pm.PackageManager
import android.os.Build
import androidx.test.core.app.ApplicationProvider
import androidx.wear.watchface.complications.datasource.ComplicationDataSourceUpdateRequester
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.util.ReflectionHelpers
import java.io.File

/** Nur Fehler aus dem Neuladen der Bibliothek beenden die App nicht; alles andere geht seinen gewohnten Weg. */
@RunWith(RobolectricTestRunner::class)
@Config(application = android.app.Application::class)
class FaceCrashGuardTest {
    private val main = Thread.currentThread()
    private val worker = Thread("DefaultDispatcher-worker-1")
    private val passed = mutableListOf<Throwable>()
    private var failures = 0
    private val guard = FaceCrashGuard(main, { _, e -> passed += e }) { failures++ }

    /** Ein echter Fehler der Bibliothek: Unter Robolectric fehlen die Klassen des Uhr-Systems. */
    private fun fromLibrary(): Throwable {
        val app = ApplicationProvider.getApplicationContext<Context>()
        shadowOf(app.packageManager).setSystemFeature(PackageManager.FEATURE_WATCH, true)
        val requester = ComplicationDataSourceUpdateRequester.create(app, ComponentName(app, StatusComplicationService::class.java))
        // Robolectric braucht für Android 16 ein neueres Java; hier zählt nur, welchen Weg die Bibliothek nimmt.
        val sdk = Build.VERSION.SDK_INT
        ReflectionHelpers.setStaticField(Build.VERSION::class.java, "SDK_INT", 36)
        try {
            return checkNotNull(runCatching { requester.requestUpdateAll() }.exceptionOrNull()) { "die Bibliothek warf nichts" }
        } finally {
            ReflectionHelpers.setStaticField(Build.VERSION::class.java, "SDK_INT", sdk)
        }
    }

    private fun thrownAt(name: String) = IllegalStateException("x").apply { stackTrace = arrayOf(StackTraceElement(name, "m", null, 1)) }

    @Test
    fun errorsOfTheLibraryDoNotEndTheApp() {
        val e = fromLibrary()
        val systemDied = thrownAt("com.google.wear.services.manager.WearServiceManager$1")
        for (x in listOf(e, RuntimeException("außen", e).apply { stackTrace = emptyArray() }, systemDied)) guard.uncaughtException(worker, x)
        assertEquals(emptyList<Throwable>(), passed)
        assertEquals("nicht weiter warten", 3, failures)
    }

    @Test
    fun everythingElseGoesOn() {
        val own = listOf(
            IllegalStateException("eigener Fehler"), OutOfMemoryError().apply { stackTrace = fromLibrary().stackTrace },
            thrownAt("androidx.wear.watchface.complications.data.Text"), thrownAt("com.google.wear.services.ambient.AmbientManager"),
        )
        for (e in own) guard.uncaughtException(worker, e)
        val onMain = fromLibrary()
        guard.uncaughtException(main, onMain)
        assertEquals(own + onMain, passed)
        assertEquals(0, failures)
    }

    @Test
    fun causeCyclesEnd() {
        val a = IllegalStateException("a")
        a.initCause(IllegalStateException("b", a))
        guard.uncaughtException(worker, a)
        assertEquals(listOf<Throwable>(a), passed)
    }

    /** Ohne die Regel hieße die Bibliothek im Release-Build etwa `k4.p` und der Fehler wäre nicht zu erkennen. */
    @Test
    fun releaseBuildKeepsTheNames() {
        assertTrue(File("proguard-rules.pro").readLines().contains("-keepnames class androidx.wear.watchface.complications.datasource.**"))
    }
}
