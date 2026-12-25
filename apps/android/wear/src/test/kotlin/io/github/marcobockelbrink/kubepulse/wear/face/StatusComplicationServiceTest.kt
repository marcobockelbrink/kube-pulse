package io.github.marcobockelbrink.kubepulse.wear.face

import android.content.ComponentName
import android.content.Context
import android.content.Intent
import android.content.pm.PackageManager
import androidx.test.core.app.ApplicationProvider
import androidx.wear.watchface.complications.data.ComplicationType
import androidx.wear.watchface.complications.data.LongTextComplicationData
import androidx.wear.watchface.complications.data.NoDataComplicationData
import androidx.wear.watchface.complications.datasource.ComplicationRequest
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStorage
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.wear.MemoryStorage
import io.github.marcobockelbrink.kubepulse.wear.WearApplication
import io.github.marcobockelbrink.kubepulse.wear.cluster
import io.github.marcobockelbrink.kubepulse.wear.payload
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.Robolectric
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import java.time.Instant
import java.util.UUID

class TestWearApplication : WearApplication() {
    val memory = MemoryStorage()
    override fun storage(): WatchStorage = memory
}

/** Die Anbindung in der echten App: Paket → Bitte ans System → Dienst liest dieselbe Ablage. */
@RunWith(RobolectricTestRunner::class)
@Config(qualifiers = "de-w227dp-h227dp-round-watch-xhdpi", application = TestWearApplication::class)
class StatusComplicationServiceTest {
    private val app = ApplicationProvider.getApplicationContext<TestWearApplication>()
    private val service = Robolectric.buildService(StatusComplicationService::class.java).create()
    private val action = "android.support.wearable.complications.ACTION_REQUEST_UPDATE_ALL"

    private fun asked() = shadowOf(app).broadcastIntents.filter { it.action == action }
    private fun request(type: ComplicationType, immediate: Boolean = false) =
        runBlocking { service.get().onComplicationRequest(ComplicationRequest(1, type, immediate)) }

    private fun receive(light: WidgetLight, demo: Boolean = false) = runBlocking {
        app.model.received(payload(UUID.randomUUID(), 1, cluster(name = "geheim", light = light, at = Instant.now()), demo = demo))
    }

    /** Kein Fenster war je offen: Der Prozess lief nur für das Paket an. */
    @Test
    fun payloadInTheBackgroundReloadsTheFace() {
        receive(WidgetLight.RED)
        val intent = asked().single()
        @Suppress("DEPRECATION")
        val component = intent.getParcelableExtra<ComponentName>("android.support.wearable.complications.EXTRA_PROVIDER_COMPONENT")
        assertEquals(ComponentName(app, StatusComplicationService::class.java), component)
        for (immediate in listOf(false, true)) {
            val timeline = request(ComplicationType.LONG_TEXT, immediate)!!
            val first = timeline.timelineEntries.first().complicationData as LongTextComplicationData
            assertEquals("1 mit Problem", first.text.getTextAt(app.resources, Instant.now()).toString())
        }
        assertNotNull("überlebt den Neustart", app.getSharedPreferences("face", Context.MODE_PRIVATE).all.values.singleOrNull())
    }

    @Test
    fun demoNeverReachesTheFace() {
        receive(WidgetLight.RED, demo = true)
        val timeline = request(ComplicationType.LONG_TEXT)!!
        assertEquals(0, timeline.timelineEntries.size)
        val shown = timeline.defaultComplicationData as LongTextComplicationData
        assertEquals("Kube Pulse", shown.text.getTextAt(app.resources, Instant.now()).toString())
    }

    /** `null` hieße „nichts zu ändern“; ab Android 16 wartete die Bibliothek dann ewig. */
    @Test
    fun unknownTypeGetsNoData() {
        assertTrue(request(ComplicationType.RANGED_VALUE)!!.defaultComplicationData is NoDataComplicationData)
    }

    @Test
    fun previewShowsNothingReal() {
        receive(WidgetLight.RED)
        val preview = service.get().getPreviewData(ComplicationType.LONG_TEXT) as LongTextComplicationData
        assertEquals("Kube Pulse", preview.text.getTextAt(app.resources, Instant.now()).toString())
        assertNull(service.get().getPreviewData(ComplicationType.RANGED_VALUE))
    }

    @Test
    fun destroyedServiceMeansTheFaceIsDone() = runBlocking {
        receive(WidgetLight.RED)
        // Wie die Bibliothek: erst nach der Bitte startet der Dienst, lädt und endet.
        val started = Robolectric.buildService(StatusComplicationService::class.java).create()
        started.get().onComplicationRequest(ComplicationRequest(1, ComplicationType.LONG_TEXT, true))
        started.destroy()
        val before = System.nanoTime()
        app.face.settle()
        assertTrue("wartet nicht mehr", System.nanoTime() - before < 3_000_000_000)
    }

    /** Nur das System darf fragen, und es kennt unsere Formen unter den Namen aus dem Manifest. */
    @Test
    fun onlyTheSystemMayBind() {
        val found = app.packageManager.queryIntentServices(
            Intent("android.support.wearable.complications.ACTION_COMPLICATION_UPDATE_REQUEST").setPackage(app.packageName), PackageManager.GET_META_DATA,
        ).single().serviceInfo
        assertEquals(StatusComplicationService::class.java.name, found.name)
        assertTrue(found.exported)
        assertEquals("com.google.android.wearable.permission.BIND_COMPLICATION_PROVIDER", found.permission)
        assertTrue("Symbol und Name für die Auswahl", found.icon != 0 && found.labelRes != 0)
        assertEquals("SHORT_TEXT,LONG_TEXT,SMALL_IMAGE,ICON", found.metaData.getString("android.support.wearable.complications.SUPPORTED_TYPES"))
        assertEquals(1200, found.metaData.getInt("android.support.wearable.complications.UPDATE_PERIOD_SECONDS"))
    }
}
