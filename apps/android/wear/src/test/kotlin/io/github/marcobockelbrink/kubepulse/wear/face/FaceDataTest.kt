package io.github.marcobockelbrink.kubepulse.wear.face

import android.content.Context
import android.content.res.Configuration
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.drawable.Icon
import androidx.test.core.app.ApplicationProvider
import androidx.wear.watchface.complications.data.ComplicationData
import androidx.wear.watchface.complications.data.ComplicationText
import androidx.wear.watchface.complications.data.ComplicationType
import androidx.wear.watchface.complications.data.LongTextComplicationData
import androidx.wear.watchface.complications.data.MonochromaticImageComplicationData
import androidx.wear.watchface.complications.data.ShortTextComplicationData
import androidx.wear.watchface.complications.data.SmallImageComplicationData
import androidx.wear.watchface.complications.data.SmallImageType
import io.github.marcobockelbrink.kubepulse.core.watch.FaceContent
import io.github.marcobockelbrink.kubepulse.core.watch.WatchContent
import io.github.marcobockelbrink.kubepulse.core.watch.faceSchedule
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetCluster
import io.github.marcobockelbrink.kubepulse.core.widget.WidgetLight
import io.github.marcobockelbrink.kubepulse.wear.START
import io.github.marcobockelbrink.kubepulse.wear.WearActivity
import io.github.marcobockelbrink.kubepulse.wear.cluster
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Config
import org.robolectric.annotation.GraphicsMode
import java.time.Instant
import java.util.Locale

/** Was die Complication zeigt; dieselben Fälle wie `ComplicationTests.swift`. */
@RunWith(RobolectricTestRunner::class)
@Config(qualifiers = "w227dp-h227dp-round-watch-xhdpi", application = android.app.Application::class)
@GraphicsMode(GraphicsMode.Mode.NATIVE)
class FaceDataTest {
    private val app = ApplicationProvider.getApplicationContext<Context>()
    private val de = language("de")
    private val en = language("en")
    private val types = listOf(ComplicationType.SHORT_TEXT, ComplicationType.LONG_TEXT, ComplicationType.SMALL_IMAGE, ComplicationType.MONOCHROMATIC_IMAGE)

    private fun language(tag: String) =
        app.createConfigurationContext(Configuration(app.resources.configuration).apply { setLocale(Locale.forLanguageTag(tag)) })

    private fun content(vararg lights: WidgetLight, source: WatchContent.Source = WatchContent.Source.PHONE) =
        WatchContent(source, lights.mapIndexed { i, l -> cluster(name = "geheim-$i", light = l).let { it to WidgetCluster(it.id, it.name, it.reading, null) } })

    private fun face(vararg lights: WidgetLight, source: WatchContent.Source = WatchContent.Source.PHONE) =
        faceSchedule(content(*lights, source = source), START).first().second

    private fun ComplicationText.at(context: Context) = getTextAt(context.resources, START).toString()
    private fun description(d: ComplicationData, context: Context) = when (d) {
        is ShortTextComplicationData -> d.contentDescription
        is LongTextComplicationData -> d.contentDescription
        is SmallImageComplicationData -> d.contentDescription
        is MonochromaticImageComplicationData -> d.contentDescription
        else -> null
    }!!.at(context)

    private fun short(c: FaceContent, context: Context = de) = faceData(c, ComplicationType.SHORT_TEXT, context) as ShortTextComplicationData
    private fun long(c: FaceContent, context: Context = de) = faceData(c, ComplicationType.LONG_TEXT, context) as LongTextComplicationData
    private fun small(c: FaceContent) = faceData(c, ComplicationType.SMALL_IMAGE, de) as SmallImageComplicationData
    private fun mono(c: FaceContent) = faceData(c, ComplicationType.MONOCHROMATIC_IMAGE, de) as MonochromaticImageComplicationData

    /** So wie ein fremdes Zifferblatt das Bild zeichnet. */
    private fun pixels(icon: Icon): List<Int> {
        val bitmap = Bitmap.createBitmap(48, 48, Bitmap.Config.ARGB_8888)
        icon.loadDrawable(app)!!.apply { setBounds(0, 0, 48, 48) }.draw(Canvas(bitmap))
        return IntArray(48 * 48).also { bitmap.getPixels(it, 0, 48, 0, 0, 48, 48) }.toList()
    }

    private val every = WidgetLight.entries.map { face(it) } + FaceContent(null, 0)

    @Test
    fun shortTextShowsSymbolAndNumberOrAShortWord() {
        val red = short(face(WidgetLight.GREEN, WidgetLight.YELLOW, WidgetLight.RED))
        assertEquals("2", red.text.at(de))
        assertNotNull(red.smallImage)
        assertNotNull(red.monochromaticImage)
        assertEquals("ok", short(face(WidgetLight.GREEN)).text.at(de))
        for ((context, name) in listOf(de to "de", en to "en")) {
            val words = every.filter { it.problems == 0 }.map { short(it, context).text.at(context) }
            assertEquals("$name: jeder Zustand hat ein eigenes Wort: $words", words.size, words.toSet().size)
            for (w in words) assertTrue("$name: „$w“ passt nicht", w.length in 1..ShortTextComplicationData.MAX_TEXT_LENGTH)
        }
    }

    @Test
    fun longTextSaysItInWords() {
        assertEquals("2 mit Problem", long(face(WidgetLight.RED, WidgetLight.YELLOW)).text.at(de))
        assertEquals("1 with a problem", long(face(WidgetLight.YELLOW), en).text.at(en))
        assertEquals("2 with problems", long(face(WidgetLight.YELLOW, WidgetLight.RED), en).text.at(en))
        assertEquals("Alles grün", long(face(WidgetLight.GREEN)).text.at(de))
        assertEquals("All green", long(face(WidgetLight.GREEN), en).text.at(en))
        assertEquals("Stand veraltet", long(FaceContent(WidgetLight.STALE, 0)).text.at(de))
        assertEquals("Kube Pulse", long(FaceContent(null, 0)).text.at(de))
        assertNotNull(long(face(WidgetLight.RED)).smallImage)
    }

    @Test
    fun everyTypeIsDescribedInWordsWithoutNames() {
        for (type in types) {
            fun spoken(c: FaceContent, context: Context) = description(faceData(c, type, context)!!, context)
            assertEquals("Rot, 2 Cluster mit Problem", spoken(face(WidgetLight.RED, WidgetLight.YELLOW), de))
            assertEquals("Yellow, 1 cluster with a problem", spoken(face(WidgetLight.YELLOW), en))
            assertEquals("Alles grün", spoken(face(WidgetLight.GREEN), de))
            assertEquals("Update läuft", spoken(face(WidgetLight.UPDATING), de))
            assertEquals("Kube Pulse", spoken(FaceContent(null, 0), de))
            for (c in every) assertFalse("$type", faceData(c, type, de).toString().contains("geheim"))
        }
    }

    /** Nie Farbe allein: Auch einfarbig unterscheiden sich alle Zustände. Bunt ist nur das kleine Bild. */
    @Test
    fun everyStateHasItsOwnSymbolAndColour() {
        val shapes = every.map { c -> pixels(mono(c).monochromaticImage.image) }
        assertEquals(shapes.size, shapes.toSet().size)
        fun colour(c: FaceContent): Int {
            val image = small(c).smallImage
            assertEquals(SmallImageType.ICON, image.type)
            return pixels(image.image).groupingBy { it }.eachCount().filterKeys { it ushr 24 == 0xFF }.maxBy { it.value }.key
        }
        assertEquals("Farben für schwarzen Hintergrund", nightColour(io.github.marcobockelbrink.kubepulse.shared.R.color.kp_widget_red), colour(face(WidgetLight.RED)))
        assertEquals(nightColour(io.github.marcobockelbrink.kubepulse.shared.R.color.kp_widget_green), colour(face(WidgetLight.GREEN)))
        assertEquals("neutral", 0xFFFFFFFF.toInt(), colour(FaceContent(null, 0)))
    }

    private fun nightColour(id: Int): Int = app.createConfigurationContext(
        Configuration(app.resources.configuration).apply { uiMode = Configuration.UI_MODE_TYPE_WATCH or Configuration.UI_MODE_NIGHT_YES },
    ).getColor(id)

    @Test
    fun otherTypesGetNothing() {
        for (type in ComplicationType.entries - types.toSet()) assertNull("$type", faceData(face(WidgetLight.RED), type, de))
        assertNull(faceTimeline(faceSchedule(content(WidgetLight.RED), START), ComplicationType.RANGED_VALUE, de))
    }

    /** Beispiele, leere Liste und nie etwas bekommen sehen auf dem Zifferblatt gleich aus: nur unser Symbol. */
    @Test
    fun demoAndEmptyStoreShowOnlyTheAppSymbol() {
        val neutral = long(FaceContent(null, 0))
        for (c in listOf(face(WidgetLight.RED, source = WatchContent.Source.DEMO), face(), face(source = WatchContent.Source.NOTHING), face(source = WatchContent.Source.UNREADABLE))) {
            assertEquals("Kube Pulse", long(c).text.at(de))
            assertEquals(pixels(neutral.smallImage!!.image), pixels(long(c).smallImage!!.image))
        }
    }

    @Test
    fun tapOpensTheApp() {
        for (type in types) {
            val tap = checkNotNull(faceData(face(WidgetLight.RED), type, app)!!.tapAction) { "$type" }
            assertTrue(tap.isImmutable && tap.isActivity)
            val intent = shadowOf(tap).savedIntent
            assertEquals(WearActivity::class.java.name, intent.component?.className)
            assertNull("trägt nichts mit", intent.extras)
        }
    }

    /** Lückenlos, und danach gilt der letzte Zustand: Ein altes Grün wird ohne neues Laden grau. */
    @Test
    fun scheduleBecomesSectionsWithoutGaps() {
        for (type in types) {
            val schedule = faceSchedule(content(WidgetLight.GREEN), START)
            assertTrue(schedule.size > 1)
            val t = faceTimeline(schedule, type, de)!!
            val sections = t.timelineEntries.toList()
            assertEquals(schedule.dropLast(1).map { it.first }, sections.map { it.validity.start })
            assertEquals(schedule.drop(1).map { it.first }, sections.map { it.validity.end })
            assertEquals("Alles grün", description(sections.first().complicationData, de))
            assertEquals("Stand veraltet", description(t.defaultComplicationData, de))
        }
    }

    @Test
    fun severalChangesFollowEachOther() {
        val schedule = listOf(FaceContent(WidgetLight.RED, 2), FaceContent(WidgetLight.YELLOW, 1), FaceContent(WidgetLight.STALE, 0))
            .mapIndexed { i, c -> START.plusSeconds(600L * i) to c }
        val t = faceTimeline(schedule, ComplicationType.SHORT_TEXT, de)!!
        assertEquals(listOf("2", "1"), t.timelineEntries.map { (it.complicationData as ShortTextComplicationData).text.at(de) })
        val ends: List<Instant> = t.timelineEntries.map { it.validity.end }
        assertEquals(listOf(START.plusSeconds(600), START.plusSeconds(1200)), ends)
    }

    @Test
    fun unchangingStateIsJustTheDefault() {
        val t = faceTimeline(listOf(START to FaceContent(null, 0)), ComplicationType.LONG_TEXT, de)!!
        assertEquals(0, t.timelineEntries.size)
        assertEquals("Kube Pulse", description(t.defaultComplicationData, de))
    }
}
