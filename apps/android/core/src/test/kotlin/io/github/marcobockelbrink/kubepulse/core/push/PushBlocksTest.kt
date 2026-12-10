package io.github.marcobockelbrink.kubepulse.core.push

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Test
import java.io.File
import java.util.Locale

private fun vectors(): JsonObject {
    val dir = System.getProperty("kp.testdata") ?: error("system property kp.testdata is not set")
    return Json.parseToJsonElement(File(dir, "push/vectors.json").readText()).jsonObject
}

private fun JsonObject.str(k: String) = getValue(k).jsonPrimitive.content

@OptIn(ExperimentalStdlibApi::class)
internal fun hexKey(v: JsonObject, name: String): ByteArray = v.str(name).hexToByteArray()

class PushBlocksTest {
    private val de = Locale.GERMAN
    private val en = Locale.ENGLISH
    private val cid = "66bd7e29306bc0837bebbf2b330fbb46"

    @Test
    fun signatureMatchesGoVectors() {
        val v = vectors()
        for (name in listOf("status_signature", "subscription_signature")) {
            val s = v.getValue(name).jsonObject
            val sig = RelaySignature.sign(
                hexKey(v, s.str("key")), s.str("method"), s.str("path"),
                s.str("timestamp").toLong(), s.str("body").toByteArray(),
            )
            assertEquals(name, s.str("signature"), sig)
        }
    }

    @Test
    fun detailOpenMatchesGoVectors() {
        val v = vectors()
        val d = v.getValue("details").jsonObject
        val details = DetailCipher.open(hexKey(v, "detail_key"), d.str("cluster_id"), d.str("blob"))
        assertEquals(PushDetails(1, 2, listOf("node-a", "web-7d9f")), details)
        // andere Cluster-ID (AAD) oder verfälschter Blob: kein Klartext
        org.junit.Assert.assertThrows(DetailCipher.DetailException::class.java) {
            DetailCipher.open(hexKey(v, "detail_key"), "0".repeat(32), d.str("blob"))
        }
        org.junit.Assert.assertThrows(DetailCipher.DetailException::class.java) {
            DetailCipher.open(hexKey(v, "detail_key"), d.str("cluster_id"), "nicht base64!")
        }
    }

    @Test
    fun noticeParsesData() {
        val n = PushNotice.from(mapOf("cid" to cid, "st" to "red", "d" to "QUJD"))!!
        assertEquals(cid, n.clusterId)
        assertEquals(PushStatus.RED, n.status)
        assertEquals("QUJD", n.details)
        assertNull(PushNotice.from(mapOf("cid" to cid, "st" to "green"))!!.details)
        assertNull(PushNotice.from(mapOf("st" to "red")))
        assertNull(PushNotice.from(mapOf("cid" to cid, "st" to "purple")))
        assertNull(PushNotice.from(mapOf("cid" to "../x", "st" to "red")))
    }

    @Test
    fun textRedWithName() {
        val n = PushNotice(cid, PushStatus.RED, null)
        assertEquals("Produktion ist rot" to "", PushText.render(n, "Produktion", null, de))
        assertEquals("Produktion ist gelb", PushText.render(n.copy(status = PushStatus.YELLOW), "Produktion", null, de).first)
        assertEquals("Produktion ist wieder grün", PushText.render(n.copy(status = PushStatus.GREEN), "Produktion", null, de).first)
    }

    @Test
    fun textFallsBackWithoutName() {
        val n = PushNotice(cid, PushStatus.RED, null)
        assertEquals("Ein Cluster hat seinen Status geändert" to "", PushText.render(n, null, null, de))
        assertEquals("Ein Cluster hat seinen Status geändert", PushText.render(n, "  ", null, de).first)
        assertEquals("A cluster changed its status", PushText.render(n, null, null, en).first)
    }

    @Test
    fun textIncludesDetailsWhenDecryptable() {
        val v = vectors()
        val d = v.getValue("details").jsonObject
        val n = PushNotice(d.str("cluster_id"), PushStatus.RED, d.str("blob"))
        val details = DetailCipher.openOrNull(hexKey(v, "detail_key"), n.clusterId, n.details)
        assertNotNull(details)
        assertEquals(
            "Produktion ist rot" to "1 Node nicht bereit, 2 Pods im Crash-Loop: node-a, web-7d9f",
            PushText.render(n, "Produktion", details, de),
        )
        assertEquals(
            "Production is red" to "1 node not ready, 2 pods crash-looping: node-a, web-7d9f",
            PushText.render(n, "Production", details, en),
        )
    }

    @Test
    fun textIgnoresBrokenDetails() {
        val v = vectors()
        val d = v.getValue("details").jsonObject
        assertNull(DetailCipher.openOrNull(hexKey(v, "detail_key"), d.str("cluster_id"), "kaputt"))
        assertNull(DetailCipher.openOrNull(ByteArray(32), d.str("cluster_id"), d.str("blob")))
        assertNull(DetailCipher.openOrNull(hexKey(v, "detail_key"), d.str("cluster_id"), null))
        val n = PushNotice(cid, PushStatus.RED, "kaputt")
        assertEquals("Produktion ist rot" to "", PushText.render(n, "Produktion", null, de))
    }

    @Test
    fun englishTexts() {
        val n = PushNotice(cid, PushStatus.RED, null)
        assertEquals("Production is red", PushText.render(n, "Production", null, en).first)
        assertEquals("Production is yellow", PushText.render(n.copy(status = PushStatus.YELLOW), "Production", null, en).first)
        assertEquals("Production is green again", PushText.render(n.copy(status = PushStatus.GREEN), "Production", null, en).first)
        // jede andere Sprache: Englisch
        assertEquals("Production is red", PushText.render(n, "Production", null, Locale.FRENCH).first)
    }

    @Test
    fun switchesDefaults() {
        assertEquals(PushSwitches(red = true, yellow = false, green = false, details = false), PushSwitches.DEFAULT_NEW)
        assertEquals(true, PushSwitches.DEFAULT_NEW.anyOn)
        assertEquals(false, PushSwitches(false, false, false, true).anyOn)
    }
}
