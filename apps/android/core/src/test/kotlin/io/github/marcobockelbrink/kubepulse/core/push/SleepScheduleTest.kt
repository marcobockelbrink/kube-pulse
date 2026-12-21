package io.github.marcobockelbrink.kubepulse.core.push

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.time.Instant

/** Gemeinsame Schlafzeit-Vektoren (`testdata/push/vectors.json`), dieselben wie für Go und iOS. */
class SleepScheduleTest {
    private fun vectors(): JsonObject {
        val dir = System.getProperty("kp.testdata") ?: error("system property kp.testdata is not set")
        return Json.parseToJsonElement(File(dir, "push/vectors.json").readText()).jsonObject
    }

    private fun utc(s: String) = Instant.parse(s)
    private fun wt(day: Int, time: String) = WeekTime(day, time)
    private fun win(a: WeekTime, b: WeekTime) = SleepWindow(a, b)
    private fun schedule(name: String) = SleepSchedule.parse(vectors().getValue(name).jsonObject.getValue("schedule").toString())!!

    @Test
    fun sharedVectors() {
        for (name in listOf("sleep", "sleep_dst")) {
            val s = schedule(name)
            assertTrue(name, s.isValid)
            for (c in vectors().getValue(name).jsonObject.getValue("cases").jsonArray.map { it.jsonObject }) {
                val at = c.getValue("at").jsonPrimitive.content
                val until = s.asleep(utc(at))
                assertEquals("$name $at", c.getValue("asleep").jsonPrimitive.boolean, until != null)
                assertEquals("$name $at", c["until"]?.jsonPrimitive?.content?.let(::utc), until)
            }
        }
    }

    @Test
    fun prevWakeIsTheLatestEndNotAfterNow() {
        val s = schedule("sleep")
        assertEquals(utc("2026-12-16T06:00:00Z"), s.prevWake(utc("2026-12-16T06:00:00Z")))
        assertEquals(utc("2026-12-16T06:00:00Z"), s.prevWake(utc("2026-12-16T12:00:00Z")))
        assertEquals(utc("2026-12-18T06:00:00Z"), s.prevWake(utc("2026-12-20T12:00:00Z")))
    }

    @Test
    fun validation() {
        val ok = win(wt(5, "20:00"), wt(1, "07:00"))
        assertTrue(SleepSchedule("Europe/Berlin", listOf(ok)).isValid)
        assertFalse(SleepSchedule("Europe/Berlin", emptyList()).isValid)
        assertFalse(SleepSchedule("Europe/Berlin", List(15) { ok }).isValid)
        assertFalse(SleepSchedule("Europe/Berlin", listOf(win(wt(1, "07:00"), wt(1, "07:00")))).isValid)
        for (bad in listOf(wt(0, "07:00"), wt(8, "07:00"), wt(1, "24:00"), wt(1, "7:00"), wt(1, "07:60"), wt(1, "0७:00"))) {
            assertFalse("$bad", SleepSchedule("Europe/Berlin", listOf(win(bad, wt(2, "08:00")))).isValid)
        }
        for (tz in listOf("", "Local", "Mars/Olympus", "Europe/Berlin; x", "a".repeat(65), "GMT+01:00", "+01:00")) {
            assertFalse(tz, SleepSchedule(tz, listOf(ok)).isValid)
        }
    }

    @Test
    fun jsonMatchesTheRelay() {
        val s = SleepSchedule("UTC", listOf(win(wt(5, "20:00"), wt(1, "07:00"))))
        val json = s.wireJson()
        assertEquals("""{"tz":"UTC","windows":[{"from":{"day":5,"time":"20:00"},"to":{"day":1,"time":"07:00"}}]}""", json)
        assertEquals(s, SleepSchedule.parse(json))
        assertNull(SleepSchedule.parse("""{"tz":"UTC"}"""))
        assertNull(SleepSchedule.parse("[]"))
    }

    @Test
    fun templates() {
        val weekend = SleepSchedule.weekendsOnly("Europe/Berlin")
        assertEquals(listOf(win(wt(5, "20:00"), wt(1, "07:00"))), weekend.windows)
        val evenings = SleepSchedule.eveningsAndWeekends("Europe/Berlin")
        assertEquals(
            listOf(
                win(wt(1, "20:00"), wt(2, "07:00")), win(wt(2, "20:00"), wt(3, "07:00")), win(wt(3, "20:00"), wt(4, "07:00")),
                win(wt(4, "20:00"), wt(5, "07:00")), win(wt(5, "20:00"), wt(1, "07:00")),
            ),
            evenings.windows,
        )
        assertEquals(SleepTemplate.Never, SleepTemplate.of(null))
        assertEquals(SleepTemplate.WeekendsOnly, SleepTemplate.of(weekend))
        assertEquals(SleepTemplate.EveningsAndWeekends, SleepTemplate.of(evenings))
        val nightly = SleepSchedule.custom("22:30", "06:15", allWeekend = false, tz = "UTC")
        assertTrue(nightly.windows.size == 7 && nightly.isValid)
        assertEquals(SleepTemplate.Custom("22:30", "06:15", false), SleepTemplate.of(nightly))
        val workdays = SleepSchedule.custom("22:30", "06:15", allWeekend = true, tz = "UTC")
        assertEquals(SleepTemplate.Custom("22:30", "06:15", true), SleepTemplate.of(workdays))
        // Einschlafen nach Mitternacht: Die Nacht nach Freitag beginnt am Samstag.
        val late = SleepSchedule.custom("01:00", "07:00", allWeekend = true, tz = "UTC")
        assertEquals(win(wt(6, "01:00"), wt(1, "07:00")), late.windows.last())
        assertTrue(late.isValid)
        assertEquals(SleepTemplate.Custom("01:00", "07:00", true), SleepTemplate.of(late))
        // Auf einem anderen Gerät gesetzt, hier nicht abbildbar.
        val foreign = SleepSchedule("UTC", listOf(win(wt(1, "20:00"), wt(2, "07:00")), win(wt(3, "21:00"), wt(4, "05:00"))))
        assertEquals(SleepTemplate.Foreign, SleepTemplate.of(foreign))
    }

    @Test
    fun relayStateDecoding() {
        val full = """{"sleep":{"tz":"UTC","windows":[{"from":{"day":5,"time":"20:00"},"to":{"day":1,"time":"07:00"}}]},"last_report":"2026-12-09T10:00:00Z","signed_off":"2026-12-09T10:01:00Z","future":1}"""
        val st = ClusterRelayState.parse(full)!!
        assertEquals(utc("2026-12-09T10:00:00Z"), st.lastReport)
        assertEquals(utc("2026-12-09T10:01:00Z"), st.signedOff)
        assertEquals(1, st.sleep?.windows?.size)
        // Kaputte Schlafzeit zählt als keine, der Rest bleibt lesbar.
        val b = ClusterRelayState.parse("""{"sleep":{"tz":"Mars/Olympus","windows":[]},"last_report":"2026-12-09T10:00:00Z"}""")!!
        assertNull(b.sleep)
        assertNull(b.signedOff)
        assertNull(ClusterRelayState.parse("""{"last_report":"gestern"}"""))
        assertNull(ClusterRelayState.parse("[]"))
        assertNull(ClusterRelayState.parse("kein json"))
        // Vorhalten: was die App speichert, liest sie wieder.
        assertEquals(st, ClusterRelayState.parse(st.toJson()))
    }

    /** Uhr der Fälle: Mittwoch, 09.12.2026, 12:00 UTC; Schlafzeit abends und am Wochenende (UTC). */
    @Test
    fun silenceInfoFollowsTheBehaviourTable() {
        val sched = SleepSchedule.eveningsAndWeekends("UTC")
        fun state(last: String, off: String? = null, sleep: SleepSchedule? = sched) =
            ClusterRelayState(sleep, utc(last), off?.let(::utc))
        val noon = utc("2026-12-09T12:00:00Z")
        val night = utc("2026-12-09T22:00:00Z")
        val wake = utc("2026-12-10T07:00:00Z")
        // Abmeldung oder Stille in der Schlafzeit: schläft.
        assertEquals(SilenceInfo.Sleeping(wake), SilenceInfo.of(state("2026-12-09T20:00:00Z", "2026-12-09T20:01:00Z"), night))
        assertEquals(SilenceInfo.Sleeping(wake), SilenceInfo.of(state("2026-12-09T19:50:00Z"), night))
        // Gerade noch gemeldet (wach in der Schlafzeit) und nur das Telefon erreicht ihn nicht: kein „schläft“.
        assertNull(SilenceInfo.of(state("2026-12-09T21:59:00Z"), night))
        // Abmeldung außerhalb: sofort „abgemeldet seit“.
        assertEquals(SilenceInfo.SignedOff(utc("2026-12-09T11:55:00Z")), SilenceInfo.of(state("2026-12-09T11:50:00Z", "2026-12-09T11:55:00Z"), noon))
        // Stille außerhalb: erst nach 20 Minuten.
        assertNull(SilenceInfo.of(state("2026-12-09T11:45:00Z"), noon))
        assertEquals(SilenceInfo.Unreachable(utc("2026-12-09T11:40:00Z")), SilenceInfo.of(state("2026-12-09T11:40:00Z"), noon))
        // Schlafzeit vorbei, keine Meldung: nach 20 Minuten „sollte wach sein“.
        val slept = state("2026-12-09T19:50:00Z", "2026-12-09T20:01:00Z")
        assertEquals(SilenceInfo.SignedOff(utc("2026-12-09T20:01:00Z")), SilenceInfo.of(slept, utc("2026-12-10T07:10:00Z")))
        assertEquals(SilenceInfo.Overslept(wake), SilenceInfo.of(slept, utc("2026-12-10T07:20:00Z")))
        // Nach der Weckzeit gemeldet und wieder verstummt: nicht erreichbar, nicht „sollte wach sein“.
        assertEquals(SilenceInfo.Unreachable(utc("2026-12-10T07:05:00Z")), SilenceInfo.of(state("2026-12-10T07:05:00Z"), utc("2026-12-10T08:00:00Z")))
        // Eine Meldung nach der Abmeldung hebt sie auf.
        assertNull(SilenceInfo.of(state("2026-12-09T11:58:00Z", "2026-12-09T11:55:00Z"), noon))
        // Ohne Schlafzeit.
        assertEquals(SilenceInfo.Unreachable(utc("2026-12-09T19:50:00Z")), SilenceInfo.of(state("2026-12-09T19:50:00Z", sleep = null), night))
        assertNull(SilenceInfo.of(null, noon))
    }

    /**
     * Die Uhrzeit für den Relay ist immer ASCII, auch wenn das Gerät eine Sprache mit eigenen Ziffern hat: Sonst wird
     * aus 07:05 auf Arabisch „٠٧:٠٥“, und der Relay lehnt die Schlafzeit ab (nur 0–9 erlaubt).
     */
    @Test
    fun clockTextIsAsciiOnAnyDevice() {
        val before = java.util.Locale.getDefault()
        try {
            for (tag in listOf("ar-EG", "fa-IR", "de-DE")) {
                java.util.Locale.setDefault(java.util.Locale.forLanguageTag(tag))
                assertEquals("Gerätesprache $tag", "07:05", clockText(7, 5))
            }
        } finally {
            java.util.Locale.setDefault(before)
        }
    }

}
