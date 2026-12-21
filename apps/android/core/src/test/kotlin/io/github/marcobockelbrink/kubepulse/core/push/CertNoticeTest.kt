package io.github.marcobockelbrink.kubepulse.core.push

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Test
import java.io.File
import java.time.Instant
import java.util.Base64
import java.util.Locale
import javax.crypto.Cipher
import javax.crypto.spec.GCMParameterSpec
import javax.crypto.spec.SecretKeySpec

/** Hinweise zu ablaufenden Zertifikaten: Vektor, Kurztext, Texte je Stufe (wie iOS `KubePulseKit/CertTests`). */
class CertNoticeTest {
    private val de = Locale.GERMAN
    private val en = Locale.ENGLISH
    private val cid = "66bd7e29306bc0837bebbf2b330fbb46"
    private val now = Instant.parse("2026-12-30T12:00:00Z")

    private fun vectors(): JsonObject {
        val dir = System.getProperty("kp.testdata") ?: error("system property kp.testdata is not set")
        return Json.parseToJsonElement(File(dir, "push/vectors.json").readText()).jsonObject
    }

    private fun JsonObject.str(k: String) = getValue(k).jsonPrimitive.content

    private fun seal(key: ByteArray, aad: String, json: String): String {
        val nonce = ByteArray(12) { 3 }
        val c = Cipher.getInstance("AES/GCM/NoPadding")
        c.init(Cipher.ENCRYPT_MODE, SecretKeySpec(key, "AES"), GCMParameterSpec(128, nonce))
        c.updateAAD(aad.toByteArray())
        return Base64.getEncoder().encodeToString(nonce + c.doFinal(json.toByteArray()))
    }

    @Test
    fun certVectorOpensWithKindCert() {
        val v = vectors()
        val n = v.getValue("notice_cert").jsonObject
        val key = hexKey(v, "detail_key")
        val plain = NoticeCipher.open(key, n.str("cluster_id"), n.str("kind"), n.str("blob"))
        assertArrayEquals(n.str("plaintext").toByteArray(Charsets.UTF_8), plain)
        assertEquals("cert", n.str("kind"))
        // Die Art steckt in der AAD: als `cve` geöffnet gibt es keinen Klartext.
        assertThrows(NoticeCipher.NoticeException::class.java) { NoticeCipher.open(key, n.str("cluster_id"), "cve", n.str("blob")) }
        val d = CertDetails.parse(plain)
        assertEquals(CertDetails("kubelet", "node-3", Instant.parse("2027-01-04T00:00:00Z")), d)
        assertEquals(d, NoticeCipher.openCertDetailsOrNull(key, n.str("cluster_id"), n.str("blob")))
    }

    @Test
    fun detailsAreSanitisedAndValidated() {
        assertThrows(NoticeCipher.NoticeException::class.java) { CertDetails.parse("""{"n":"node-3"}""".toByteArray()) }
        assertThrows(NoticeCipher.NoticeException::class.java) { CertDetails.parse("[1]".toByteArray()) }
        assertThrows(NoticeCipher.NoticeException::class.java) { CertDetails.parse("kaputt".toByteArray()) }
        val odd = CertDetails.parse("""{"k":"kube\u202Elet","n":"a   b","na":"2027-02-30"}""".toByteArray())
        assertEquals("kube let", odd.kind)
        assertEquals("a b", odd.name)
        assertNull("kein Kalendertag", odd.notAfter)
        for (bad in listOf("2027-1-4", "27-01-04", "2027/01/04", "", "2027-01-04T00:00:00Z", "heute")) {
            assertNull(bad, CertDetails.parse("""{"k":"kubelet","na":"$bad"}""".toByteArray()).notAfter)
        }
        assertEquals("", CertDetails.parse("""{"k":"kubelet","n":7}""".toByteArray()).name)
    }

    @Test
    fun brokenBlobGivesNoDetails() {
        val key = ByteArray(32) { 9 }
        val blob = seal(key, "$cid/cert", """{"k":"kubelet","n":"node-3","na":"2027-01-04"}""")
        assertEquals("kubelet", NoticeCipher.openCertDetailsOrNull(key, cid, blob)?.kind)
        assertNull(NoticeCipher.openCertDetailsOrNull(key, cid, "kaputt"))
        assertNull(NoticeCipher.openCertDetailsOrNull(key, cid, null))
        assertNull(NoticeCipher.openCertDetailsOrNull(ByteArray(32), cid, blob))
        assertNull(NoticeCipher.openCertDetailsOrNull(key, cid, seal(key, "$cid/cve", """{"k":"kubelet"}""")))
        assertNull(NoticeCipher.openCertDetailsOrNull(key, cid, seal(key, "$cid/cert", """{"n":"x"}""")))
    }

    /** Die Stufe `d30` hat Ziffern: Das Wortmuster muss sie annehmen. */
    @Test
    fun pushNoticeAcceptsLevelsWithDigits() {
        val n = PushNotice.from(mapOf("cid" to cid, "st" to "notice_new", "k" to "cert", "n" to "2", "lvl" to "d30"))!!
        assertEquals("cert", n.kind)
        assertEquals("d30", n.level)
        assertEquals("d7", PushNotice.from(mapOf("cid" to cid, "st" to "notice_new", "k" to "cert", "lvl" to "d7"))!!.level)
        assertNull(PushNotice.from(mapOf("cid" to cid, "st" to "notice_new", "lvl" to "D30"))!!.level)
        assertNull(PushNotice.from(mapOf("cid" to cid, "st" to "notice_new", "lvl" to "d3/0"))!!.level)
        assertNull(PushNotice.from(mapOf("cid" to cid, "st" to "notice_new", "lvl" to "d".repeat(33)))!!.level)
    }

    private fun notice(st: String, lvl: String? = null, n: Int = 1) =
        PushNotice(cid, PushStatus.parse(st), null, kind = "cert", count = n, level = lvl)

    private fun details(inDays: Double?) = CertDetails("kubelet", "node-3", inDays?.let { now.plusSeconds((it * 86_400).toLong()) })

    @Test
    fun newByStageCountsDaysRoundedDown() {
        // 5,5 Tage Rest: 5 (abgerundet, wie in der App).
        assertEquals(
            "Cluster Produktion" to "Zertifikat läuft in 5 Tagen ab: kubelet node-3",
            PushText.renderCert(notice("notice_new", "d7"), "Produktion", details(5.5), de, now),
        )
        assertEquals(
            "Cluster Production" to "Certificate expires in 5 days: kubelet node-3",
            PushText.renderCert(notice("notice_new", "d7"), "Production", details(5.5), en, now),
        )
        assertEquals("Zertifikat läuft in 20 Tagen ab: kubelet node-3", PushText.renderCert(notice("notice_new", "d30"), "P", details(20.9), de, now).second)
        // Ein Tag: Einzahl.
        assertEquals("Zertifikat läuft in 1 Tag ab: kubelet node-3", PushText.renderCert(notice("notice_new", "d1"), "P", details(0.4), de, now).second)
        assertEquals("Certificate expires in 1 day: kubelet node-3", PushText.renderCert(notice("notice_new", "d1"), "P", details(0.4), en, now).second)
        assertEquals("Zertifikat läuft in 2 Tagen ab: kubelet node-3", PushText.renderCert(notice("notice_new", "d7"), "P", details(2.0), de, now).second)
    }

    /** Die Tage bleiben in den Grenzen der Stufe (d30: 8 bis 30, d7: 2 bis 7, d1: 1); ohne Datum die obere Grenze. */
    @Test
    fun daysStayInsideTheStage() {
        fun days(lvl: String, inDays: Double?, de: Boolean = true) =
            PushText.renderCert(notice("notice_new", lvl), "P", details(inDays), if (de) this.de else en, now).second
        assertEquals("Zertifikat läuft in 8 Tagen ab: kubelet node-3", days("d30", 3.0))
        assertEquals("Zertifikat läuft in 30 Tagen ab: kubelet node-3", days("d30", 45.0))
        assertEquals("Zertifikat läuft in 30 Tagen ab: kubelet node-3", days("d30", null))
        assertEquals("Zertifikat läuft in 2 Tagen ab: kubelet node-3", days("d7", 1.2))
        assertEquals("Zertifikat läuft in 7 Tagen ab: kubelet node-3", days("d7", 20.0))
        assertEquals("Zertifikat läuft in 7 Tagen ab: kubelet node-3", days("d7", null))
        assertEquals("Zertifikat läuft in 1 Tag ab: kubelet node-3", days("d1", 9.0))
        assertEquals("Zertifikat läuft in 1 Tag ab: kubelet node-3", days("d1", -3.0))
        assertEquals("Certificate expires in 7 days: kubelet node-3", days("d7", null, de = false))
    }

    @Test
    fun expiredAndRenewed() {
        assertEquals("Zertifikat abgelaufen: kubelet node-3", PushText.renderCert(notice("notice_new", "expired"), "P", details(-1.0), de, now).second)
        assertEquals("Certificate expired: kubelet node-3", PushText.renderCert(notice("notice_new", "expired"), "P", details(-1.0), en, now).second)
        assertEquals("Zertifikat erneuert: kubelet node-3", PushText.renderCert(notice("notice_resolved"), "P", details(null), de, now).second)
        assertEquals("Certificate renewed: kubelet node-3", PushText.renderCert(notice("notice_resolved"), "P", details(null), en, now).second)
        // Ohne Kurztext: ohne Einzelheiten.
        assertEquals("Zertifikat erneuert", PushText.renderCert(notice("notice_resolved"), "P", null, de, now).second)
        assertEquals("Certificate renewed", PushText.renderCert(notice("notice_resolved"), "P", null, en, now).second)
        // Fundort ohne Namen: nur die Art.
        assertEquals(
            "Zertifikat abgelaufen: cluster-ca",
            PushText.renderCert(notice("notice_new", "expired"), "P", CertDetails("cluster-ca", "", null), de, now).second,
        )
    }

    @Test
    fun severalGetCollectionTexts() {
        assertEquals("Cluster Produktion" to "3 Zertifikate laufen bald ab", PushText.renderCert(notice("notice_new", "d7", 3), "Produktion", details(5.0), de, now))
        assertEquals("3 certificates expire soon", PushText.renderCert(notice("notice_new", "d7", 3), "P", null, en, now).second)
        assertEquals("2 Zertifikate erneuert", PushText.renderCert(notice("notice_resolved", n = 2), "P", null, de, now).second)
        assertEquals("2 certificates renewed", PushText.renderCert(notice("notice_resolved", n = 2), "P", details(5.0), en, now).second)
    }

    @Test
    fun withoutDetailsOrLevelTheGeneralSentence() {
        assertEquals("Cluster P" to "Ein Zertifikat läuft bald ab", PushText.renderCert(notice("notice_new", "d7"), "P", null, de, now))
        assertEquals("A certificate expires soon", PushText.renderCert(notice("notice_new", "d7"), "P", null, en, now).second)
        assertEquals("Ein Zertifikat läuft bald ab", PushText.renderCert(notice("notice_new", null), "P", details(5.0), de, now).second)
        assertEquals("Ein Zertifikat läuft bald ab", PushText.renderCert(notice("notice_new", "purple"), "P", details(5.0), de, now).second)
    }

    @Test
    fun unknownClusterGetsTheGenericNotice() {
        assertEquals("Neuer Hinweis zu einem Cluster" to "", PushText.renderCert(notice("notice_new", "d7"), null, details(5.0), de, now))
        assertEquals("New notice about a cluster" to "", PushText.renderCert(notice("notice_new", "d7"), "  ", null, en, now))
        assertEquals("Neuer Hinweis zu einem Cluster" to "", PushText.renderCert(PushNotice(cid, PushStatus.RED, null, kind = "cert"), "P", null, de, now))
        assertEquals("Neuer Hinweis zu einem Cluster" to "", PushText.renderCert(PushNotice(cid, PushStatus.NOTICE_NEW, null, kind = "cve"), "P", null, de, now))
        // render() für einen Hinweis der Art cert führt zum Text ohne Einzelheiten.
        assertEquals("Cluster P" to "Ein Zertifikat läuft bald ab", PushText.render(notice("notice_new", "d7"), "P", null, de))
        // Fremde Zeichen im Namen werden gesäubert.
        assertEquals("Cluster Prod uktion", PushText.renderCert(notice("notice_new", "d7"), "Prod\u202Euktion", null, de, now).first)
    }
}
