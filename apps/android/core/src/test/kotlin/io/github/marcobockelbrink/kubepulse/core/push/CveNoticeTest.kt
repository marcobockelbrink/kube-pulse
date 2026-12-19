package io.github.marcobockelbrink.kubepulse.core.push

import io.github.marcobockelbrink.kubepulse.core.CveCheck
import io.github.marcobockelbrink.kubepulse.core.CveLevel
import io.github.marcobockelbrink.kubepulse.core.CveState
import io.github.marcobockelbrink.kubepulse.core.VersionCount
import io.github.marcobockelbrink.kubepulse.core.Vulnerability
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.io.File
import java.time.Duration
import java.time.Instant
import java.util.Base64
import java.util.Locale
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

/** Hinweise zu Sicherheitslücken: Schlüssel, Texte, Schwelle (wie iOS `CVETests`, gleicher Testvektor). */
class CveNoticeTest {
    private val de = Locale.GERMAN
    private val en = Locale.ENGLISH
    private val cid = "66bd7e29306bc0837bebbf2b330fbb46"

    private fun vectors(): JsonObject {
        val dir = System.getProperty("kp.testdata") ?: error("system property kp.testdata is not set")
        return Json.parseToJsonElement(File(dir, "push/vectors.json").readText()).jsonObject
    }

    private fun JsonObject.str(k: String) = getValue(k).jsonPrimitive.content

    /** Wie `pushproto.SealNotice` (Go): AAD = cluster_id "/" kind. */
    private fun seal(key: ByteArray, aad: String, json: String): String {
        val nonce = ByteArray(12) { 3 }
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.ENCRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(128, nonce))
        c.updateAAD(aad.toByteArray())
        return Base64.getEncoder().encodeToString(nonce + c.doFinal(json.toByteArray()))
    }

    @Test
    fun noticeOpenMatchesGoVector() {
        val v = vectors()
        val n = v.getValue("notice").jsonObject
        val key = hexKey(v, "detail_key")
        val plain = NoticeCipher.open(key, n.str("cluster_id"), n.str("kind"), n.str("blob"))
        assertArrayEquals(n.str("plaintext").toByteArray(Charsets.UTF_8), plain)
        // Andere Art oder anderer Cluster (AAD), fremder Schlüssel, kaputter Blob: kein Klartext.
        assertThrows(NoticeCipher.NoticeException::class.java) { NoticeCipher.open(key, n.str("cluster_id"), "other", n.str("blob")) }
        assertThrows(NoticeCipher.NoticeException::class.java) { NoticeCipher.open(key, "0".repeat(32), "cve", n.str("blob")) }
        assertThrows(NoticeCipher.NoticeException::class.java) { NoticeCipher.open(ByteArray(32), n.str("cluster_id"), "cve", n.str("blob")) }
        assertThrows(NoticeCipher.NoticeException::class.java) { NoticeCipher.open(key, n.str("cluster_id"), "cve", "nicht base64!") }
        assertThrows(NoticeCipher.NoticeException::class.java) { NoticeCipher.open(key, n.str("cluster_id"), "cve", "A".repeat(257)) }
        assertThrows(NoticeCipher.NoticeException::class.java) { NoticeCipher.open(ByteArray(16), n.str("cluster_id"), "cve", n.str("blob")) }
    }

    @Test
    fun cveDetailsFromTheVector() {
        val v = vectors()
        val n = v.getValue("notice").jsonObject
        val d = CveDetails.parse(n.str("plaintext").toByteArray())
        assertEquals(CveDetails("CVE-2025-1767", "kubelet", CveLevel.HIGH, "1.31.2×3", "1.31.5"), d)
        // Ohne CVE-Nummer oder kein Objekt: Fehler; unbekannte Stufe: null; fremde Zeichen gesäubert.
        assertThrows(NoticeCipher.NoticeException::class.java) { CveDetails.parse("""{"c":"kubelet"}""".toByteArray()) }
        assertThrows(NoticeCipher.NoticeException::class.java) { CveDetails.parse("[1]".toByteArray()) }
        assertThrows(NoticeCipher.NoticeException::class.java) { CveDetails.parse("kaputt".toByteArray()) }
        val odd = CveDetails.parse("""{"id":"CVE-1\u202Ex","s":"purple","c":7}""".toByteArray())
        assertEquals("CVE-1 x", odd.id)
        assertNull(odd.level)
        assertEquals("", odd.component)
    }

    @Test
    fun pushNoticeReadsKindCountAndLevel() {
        val n = PushNotice.from(mapOf("cid" to cid, "st" to "notice_new", "k" to "cve", "n" to "4", "lvl" to "critical"))!!
        assertEquals(PushStatus.NOTICE_NEW, n.status)
        assertTrue(n.status.isNotice)
        assertFalse(n.status.isSilence)
        assertEquals("cve", n.kind)
        assertEquals(4, n.count)
        assertEquals("critical", n.level)
        assertEquals(PushStatus.NOTICE_RESOLVED, PushNotice.from(mapOf("cid" to cid, "st" to "notice_resolved"))!!.status)
        // Ungültige Werte: Art/Stufe null, Anzahl 0 bzw. gekappt.
        val bad = PushNotice.from(mapOf("cid" to cid, "st" to "notice_new", "k" to "CVE/../x", "n" to "-3", "lvl" to "Hoch!"))!!
        assertNull(bad.kind)
        assertNull(bad.level)
        assertEquals(0, bad.count)
        assertEquals(0, PushNotice.from(mapOf("cid" to cid, "st" to "notice_new", "n" to "abc"))!!.count)
        assertEquals(9999, PushNotice.from(mapOf("cid" to cid, "st" to "notice_new", "n" to "123456"))!!.count)
        assertEquals(0, PushNotice.from(mapOf("cid" to cid, "st" to "notice_new", "n" to "1".repeat(13)))!!.count)
        assertNull(PushNotice.from(mapOf("cid" to cid, "st" to "notice_new", "k" to "x".repeat(33)))!!.kind)
        assertFalse(PushStatus.RED.isNotice)
    }

    private fun notice(st: String, n: Int = 1, lvl: String? = null, kind: String? = "cve") =
        PushNotice(cid, PushStatus.parse(st), null, kind = kind, count = n, level = lvl)

    private val vector = CveDetails("CVE-2025-1767", "kubelet", CveLevel.HIGH, "1.31.2×3,1.31.4", "1.31.5")

    @Test
    fun singleNewWithDetails() {
        assertEquals(
            "Cluster Produktion" to "CVE-2025-1767 (hoch) in kubelet 1.31.2×3, 1.31.4, behoben in 1.31.5",
            PushText.renderNotice(notice("notice_new"), "Produktion", vector, de),
        )
        assertEquals(
            "Cluster Production" to "CVE-2025-1767 (high) in kubelet 1.31.2×3, 1.31.4, fixed in 1.31.5",
            PushText.renderNotice(notice("notice_new"), "Production", vector, en),
        )
    }

    @Test
    fun singleNewWithoutFixOrVersion() {
        val d = CveDetails("CVE-2025-1", "kube-apiserver", null, "", "")
        assertEquals("CVE-2025-1 (kritisch) in kube-apiserver, noch kein Fix", PushText.renderNotice(notice("notice_new", lvl = "critical"), "P", d, de).second)
        assertEquals("CVE-2025-1 (critical) in kube-apiserver, no fix yet", PushText.renderNotice(notice("notice_new", lvl = "critical"), "P", d, en).second)
        assertEquals("CVE-2025-1, noch kein Fix", PushText.renderNotice(notice("notice_new"), "P", CveDetails("CVE-2025-1", "", null, "", ""), de).second)
    }

    @Test
    fun collectionWithoutDetails() {
        assertEquals(
            "Cluster Produktion" to "4 neue Sicherheitslücken, höchste: kritisch",
            PushText.renderNotice(notice("notice_new", 4, "critical"), "Produktion", null, de),
        )
        assertEquals("4 new vulnerabilities, highest: critical", PushText.renderNotice(notice("notice_new", 4, "critical"), "P", null, en).second)
        assertEquals("1 neue Sicherheitslücke, höchste: hoch", PushText.renderNotice(notice("notice_new", 1, "high"), "P", null, de).second)
        assertEquals("1 new vulnerability, highest: high", PushText.renderNotice(notice("notice_new", 1, "high"), "P", null, en).second)
        // Ohne Anzahl: eine; unbekannte Stufe: ohne „höchste“.
        assertEquals("1 neue Sicherheitslücke", PushText.renderNotice(notice("notice_new", 0, "purple"), "P", null, de).second)
    }

    @Test
    fun resolved() {
        assertEquals("Cluster Produktion" to "CVE-2025-1767 behoben", PushText.renderNotice(notice("notice_resolved"), "Produktion", vector, de))
        assertEquals("CVE-2025-1767 fixed", PushText.renderNotice(notice("notice_resolved"), "P", vector, en).second)
        assertEquals("2 Sicherheitslücken behoben", PushText.renderNotice(notice("notice_resolved", 2), "P", null, de).second)
        assertEquals("1 Sicherheitslücke behoben", PushText.renderNotice(notice("notice_resolved", 1), "P", null, de).second)
        assertEquals("2 vulnerabilities fixed", PushText.renderNotice(notice("notice_resolved", 2), "P", null, en).second)
        assertEquals("1 vulnerability fixed", PushText.renderNotice(notice("notice_resolved", 1), "P", null, en).second)
    }

    @Test
    fun genericWithoutNameOrForUnknownKind() {
        assertEquals("Neuer Hinweis zu einem Cluster" to "", PushText.renderNotice(notice("notice_new", 3, "high"), null, null, de))
        assertEquals("New notice about a cluster" to "", PushText.renderNotice(notice("notice_new", 3, "high"), "  ", null, en))
        assertEquals("Neuer Hinweis zu einem Cluster" to "", PushText.renderNotice(notice("notice_new", kind = "secret"), "P", null, de))
        assertEquals("Neuer Hinweis zu einem Cluster" to "", PushText.renderNotice(notice("notice_new", kind = null), "P", null, de))
        // render() für einen Hinweis führt zum selben Text (ohne Details).
        assertEquals("Cluster P" to "3 neue Sicherheitslücken, höchste: hoch", PushText.render(notice("notice_new", 3, "high"), "P", null, de))
        assertEquals("Neuer Hinweis zu einem Cluster", PushText.genericNotice(de))
        assertEquals("New notice about a cluster", PushText.genericNotice(Locale.FRENCH))
    }

    @Test
    fun brokenBlobFallsBackToTheCount() {
        val key = ByteArray(32) { 9 }
        val blob = seal(key, "$cid/cve", """{"id":"CVE-2025-1767","s":"high"}""")
        assertEquals("CVE-2025-1767", CveDetails.parse(NoticeCipher.open(key, cid, "cve", blob)).id)
        assertNull(NoticeCipher.openDetailsOrNull(key, cid, "cve", "kaputt"))
        assertNull(NoticeCipher.openDetailsOrNull(key, cid, "cve", seal(key, "$cid/cve", """{"s":"high"}""")))
        assertNull(NoticeCipher.openDetailsOrNull(key, cid, "cve", null))
        assertEquals("CVE-2025-1767", NoticeCipher.openDetailsOrNull(key, cid, "cve", blob)?.id)
    }

    @Test
    fun levelNamesBothLanguages() {
        assertEquals(listOf("niedrig", "mittel", "hoch", "kritisch"), CveLevel.entries.map { PushText.levelName(it, true) })
        assertEquals(listOf("low", "medium", "high", "critical"), CveLevel.entries.map { PushText.levelName(it, false) })
    }

    @Test
    fun thresholdWireAndDefault() {
        assertEquals(listOf("", "medium", "high", "critical"), CveThreshold.entries.map { it.wire })
        assertEquals(CveThreshold.HIGH, PushSwitches.DEFAULT_NEW.cveMin)
        assertEquals(CveThreshold.OFF, PushSwitches(true, false, false, false).cveMin)
        assertTrue("nur die Schwelle hält die Anmeldung", PushSwitches(false, false, false, false, cveMin = CveThreshold.CRITICAL).anyOn)
        assertTrue("Details gibt es auch zu Sicherheitslücken", PushSwitches(false, false, false, false, cveMin = CveThreshold.MEDIUM).hasDetails)
        assertFalse(PushSwitches(false, false, false, true, unreachable = true).hasDetails)
        assertEquals(CveThreshold.HIGH, CveThreshold.parse("high"))
        assertEquals(CveThreshold.OFF, CveThreshold.parse("purple"))
        assertEquals(CveThreshold.OFF, CveThreshold.parse(null))
    }

    @Test
    fun safeLinksOnly() {
        assertEquals("https://www.cve.org/CVERecord?id=CVE-2025-1767", Vulnerability.safeUrl("https://www.cve.org/CVERecord?id=CVE-2025-1767"))
        assertEquals("HTTPS://example.org/x", Vulnerability.safeUrl("HTTPS://example.org/x"))
        for (bad in listOf("http://example.org", "https://", "https:///x", "https://user:pw@example.org/", "https://user@example.org/",
            "javascript:alert(1)", "", "https://example.org/" + "x".repeat(600), "https://exa mple.org/", "intent://x#Intent;end")) {
            assertNull(bad, Vulnerability.safeUrl(bad))
        }
    }

    private fun vuln(id: String, level: CveLevel) = Vulnerability(id, "kubelet", level, listOf(VersionCount("1.31.2", 3)), listOf("1.31.6"), null, false)

    @Test
    fun cveCheckBadgeHiddenAndStale() {
        val now = Instant.ofEpochSecond(1_800_000_000)
        val list = CveCheck(CveState.OK, now.minus(Duration.ofHours(2)), listOf(vuln("a", CveLevel.MEDIUM), vuln("b", CveLevel.CRITICAL)), total = 5)
        assertEquals(3, list.hidden)
        assertEquals(CveLevel.CRITICAL, list.highest)
        assertEquals(CveCheck.Badge(5, CveLevel.CRITICAL), list.badge)
        assertFalse(list.isStale(now))
        assertFalse(list.isStale(now.plus(Duration.ofHours(22))))
        assertTrue("älter als 24 h", list.isStale(now.plus(Duration.ofHours(22)).plusSeconds(1)))
        // Nichts offen, keine Liste, Agent zu alt: kein Schild, nie veraltet.
        assertNull(CveCheck(CveState.OK, now, emptyList(), 0).badge)
        assertNull(CveCheck(CveState.NO_PUSH, null, emptyList(), 0).badge)
        assertNull(CveCheck.AGENT_TOO_OLD.badge)
        assertFalse(CveCheck(CveState.PENDING, now.minus(Duration.ofDays(3)), emptyList(), 0).isStale(now))
        assertEquals(CveState.AGENT_TOO_OLD, io.github.marcobockelbrink.kubepulse.core.PulseSnapshot(io.github.marcobockelbrink.kubepulse.core.PulseStatus.GREEN, 15).cve.state)
    }
}
