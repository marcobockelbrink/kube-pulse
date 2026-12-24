package io.github.marcobockelbrink.kubepulse.core.push

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.time.Instant
import java.time.LocalDate
import java.util.Locale

/** Hinweise zum Support-Ende der Kubernetes-Version: Vektor `notice_support`, Kurztext, Texte (wie iOS). */
class SupportNoticeTest {
    private val de = Locale.GERMAN
    private val en = Locale.ENGLISH
    private val cid = "66bd7e29306bc0837bebbf2b330fbb46"
    private val details = SupportDetails("1.35", LocalDate.of(2027, 2, 28))

    private fun notice(n: Int = 1, st: String = "notice_new") = PushNotice(cid, PushStatus.parse(st), null, kind = "support", count = n, level = "due")

    @Test
    fun supportVectorOpens() {
        val dir = System.getProperty("kp.testdata") ?: error("system property kp.testdata is not set")
        val v = Json.parseToJsonElement(File(dir, "push/vectors.json").readText()).jsonObject
        val n = v.getValue("notice_support").jsonObject.mapValues { it.value.jsonPrimitive.content }
        val key = hexKey(v, "detail_key")
        assertEquals(n["plaintext"], String(NoticeCipher.open(key, n.getValue("cluster_id"), n.getValue("kind"), n.getValue("blob"))))
        assertEquals(details, NoticeCipher.openSupportDetailsOrNull(key, cid, n["blob"]))
        assertNull(NoticeCipher.openSupportDetailsOrNull(key, cid, "kaputt"))
        assertNull(NoticeCipher.openSupportDetailsOrNull(key, cid, null))
        assertNull(NoticeCipher.openSupportDetailsOrNull(ByteArray(32), cid, n["blob"]))
    }

    @Test
    fun brokenDetailsAreRejected() {
        for (json in listOf(
            "[]", "{}", "kaputt", """{"v":"1.35"}""", """{"v":"","e":"2027-02-28"}""", """{"v":"1.35","e":"2027-02-30"}""",
            """{"v":"1.35","e":"bald"}""", """{"v":135,"e":"2027-02-28"}""",
        )) {
            assertThrows(json, NoticeCipher.NoticeException::class.java) { SupportDetails.parse(json.toByteArray()) }
        }
    }

    /** Die Tage rechnet das Telefon in UTC: Kommt die Mitteilung später an, stimmt der Text trotzdem. */
    @Test
    fun textWithDetails() {
        for ((now, german, english) in listOf(
            Triple("2026-12-30T08:00:00Z", "Support endet in 60 Tagen (28.02.2027)", "support ends in 60 days (Feb 28, 2027)"),
            Triple("2027-02-14T08:00:00Z", "Support endet in 14 Tagen (28.02.2027)", "support ends in 14 days (Feb 28, 2027)"),
            Triple("2027-02-15T23:59:00Z", "Support endet in 13 Tagen (28.02.2027)", "support ends in 13 days (Feb 28, 2027)"),
            Triple("2027-02-26T12:00:00Z", "Support endet in 2 Tagen (28.02.2027)", "support ends in 2 days (Feb 28, 2027)"),
            Triple("2027-02-27T12:00:00Z", "Support endet morgen (28.02.2027)", "support ends tomorrow (Feb 28, 2027)"),
            Triple("2027-02-28T23:59:00Z", "Support endet heute (28.02.2027)", "support ends today (Feb 28, 2027)"),
            Triple("2027-03-01T08:00:00Z", "Support endete am 28.02.2027", "support ended on Feb 28, 2027"),
        )) {
            val at = Instant.parse(now)
            assertEquals("Cluster Produktion" to "Kubernetes 1.35: $german", PushText.renderSupport(notice(), "Produktion", details, de, at))
            assertEquals("Kubernetes 1.35: $english", PushText.renderSupport(notice(), "Produktion", details, en, at).second)
        }
    }

    /** Ohne Kurztext und als Sammelmitteilung: ein Satz ohne Version und Zeitpunkt. */
    @Test
    fun generalSentenceNamesNeitherVersionNorTime() {
        val german = "Cluster P" to "Support-Ende der Kubernetes-Version: Näheres in der App"
        assertEquals(german, PushText.renderSupport(notice(), "P", null, de))
        assertEquals(german, PushText.renderSupport(notice(2), "P", details, de))
        assertEquals(german, PushText.render(notice(), "P", null, de))
        assertEquals("End of support for the Kubernetes version: see the app", PushText.renderSupport(notice(), "P", null, en).second)
    }

    @Test
    fun unknownClusterOrWrongStatusGetsTheGenericNotice() {
        val generic = "Neuer Hinweis zu einem Cluster" to ""
        assertEquals(generic, PushText.renderSupport(notice(), null, details, de))
        assertEquals(generic, PushText.renderSupport(notice(st = "notice_resolved"), "P", details, de))
    }

    @Test
    fun switchCountsAndIsOnByDefault() {
        val only = PushSwitches(false, false, false, false, supportMin = SupportThreshold.DUE)
        assertTrue(only.anyOn && only.hasDetails)
        assertEquals(SupportThreshold.DUE, PushSwitches.DEFAULT_NEW.supportMin)
        assertEquals(SupportThreshold.OFF, SupportThreshold.parse("bald"))
        assertFalse(PushSwitches(false, false, false, false).anyOn)
    }
}
