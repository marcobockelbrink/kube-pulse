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

/** Hinweise zu verschwundenen Nodes: Vektor `notice_node`, Kurztext, Texte (wie iOS). */
class NodeNoticeTest {
    private val de = Locale.GERMAN
    private val en = Locale.ENGLISH
    private val cid = "66bd7e29306bc0837bebbf2b330fbb46"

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
    fun nodeVectorOpensWithKindNode() {
        val v = vectors()
        val n = v.getValue("notice_node").jsonObject
        val key = hexKey(v, "detail_key")
        val plain = NoticeCipher.open(key, n.str("cluster_id"), n.str("kind"), n.str("blob"))
        assertArrayEquals(n.str("plaintext").toByteArray(Charsets.UTF_8), plain)
        assertEquals("node", n.str("kind"))
        // Die Art steckt in der AAD.
        assertThrows(NoticeCipher.NoticeException::class.java) { NoticeCipher.open(key, n.str("cluster_id"), "cert", n.str("blob")) }
        val d = NodeDetails.parse(plain)
        assertEquals(NodeDetails("node-3", Instant.parse("2026-12-20T10:30:00Z"), ready = false, notReadyMinutes = 12), d)
        assertEquals(d, NoticeCipher.openNodeDetailsOrNull(key, n.str("cluster_id"), n.str("blob")))
    }

    /** Der Name im Push ist auf 64 Zeichen gekürzt (wie iOS). */
    @Test
    fun nodeNameInThePushIsCutTo64Characters() {
        val long = "n".repeat(200)
        val d = NodeDetails.parse("""{"n":"$long","t":"2026-12-20T10:30:00Z"}""".toByteArray())
        val text = PushText.renderNode(notice(), "P", d, de).second
        assertEquals("Node ${"n".repeat(64)} ist verschwunden (nicht vom Autoscaler entfernt)", text)
    }

    @Test
    fun detailsAreSanitisedAndValidated() {
        assertThrows(NoticeCipher.NoticeException::class.java) { NodeDetails.parse("""{"t":"2026-12-20T10:30:00Z"}""".toByteArray()) }
        assertThrows(NoticeCipher.NoticeException::class.java) { NodeDetails.parse("[1]".toByteArray()) }
        assertThrows(NoticeCipher.NoticeException::class.java) { NodeDetails.parse("kaputt".toByteArray()) }
        val odd = NodeDetails.parse("""{"n":"no\u202Ede  3","t":"gestern","s":"ready","m":-4}""".toByteArray())
        assertEquals("no de 3", odd.name)
        assertNull(odd.at)
        assertEquals(true, odd.ready)
        assertEquals(0, odd.notReadyMinutes)
        assertEquals(false, NodeDetails.parse("""{"n":"a","s":"???"}""".toByteArray()).ready)
        assertEquals(1_000_000, NodeDetails.parse("""{"n":"a","m":99999999999}""".toByteArray()).notReadyMinutes)
    }

    @Test
    fun brokenBlobGivesNoDetails() {
        val key = ByteArray(32) { 9 }
        val blob = seal(key, "$cid/node", """{"n":"node-3","t":"2026-12-20T10:30:00Z","s":"ready","m":0,"u":true}""")
        assertEquals("node-3", NoticeCipher.openNodeDetailsOrNull(key, cid, blob)?.name)
        assertNull(NoticeCipher.openNodeDetailsOrNull(key, cid, "kaputt"))
        assertNull(NoticeCipher.openNodeDetailsOrNull(key, cid, null))
        assertNull(NoticeCipher.openNodeDetailsOrNull(ByteArray(32), cid, blob))
        assertNull(NoticeCipher.openNodeDetailsOrNull(key, cid, seal(key, "$cid/cert", """{"n":"node-3"}""")))
        assertNull(NoticeCipher.openNodeDetailsOrNull(key, cid, seal(key, "$cid/node", """{"s":"ready"}""")))
    }

    private fun notice(n: Int = 1, st: String = "notice_new") = PushNotice(cid, PushStatus.parse(st), null, kind = "node", count = n, level = "lost")

    private fun details(name: String = "node-3") = NodeDetails(name, Instant.parse("2026-12-20T10:30:00Z"), ready = true, notReadyMinutes = 0)

    @Test
    fun oneNodeNamesTheNode() {
        assertEquals(
            "Cluster Produktion" to "Node node-3 ist verschwunden (nicht vom Autoscaler entfernt)",
            PushText.renderNode(notice(), "Produktion", details(), de),
        )
        assertEquals(
            "Cluster Production" to "Node node-3 disappeared (not removed by an autoscaler)",
            PushText.renderNode(notice(), "Production", details(), en),
        )
    }

    @Test
    fun severalGetACollectionText() {
        assertEquals("4 Nodes verschwunden", PushText.renderNode(notice(4), "P", details(), de).second)
        assertEquals("4 nodes disappeared", PushText.renderNode(notice(4), "P", null, en).second)
    }

    @Test
    fun withoutDetailsTheGeneralSentence() {
        assertEquals("Cluster P" to "Ein Node ist verschwunden", PushText.renderNode(notice(), "P", null, de))
        assertEquals("A node disappeared", PushText.renderNode(notice(), "P", null, en).second)
        // render() für einen Hinweis der Art node führt zum Text ohne Einzelheiten.
        assertEquals("Cluster P" to "Ein Node ist verschwunden", PushText.render(notice(), "P", null, de))
    }

    @Test
    fun unknownClusterOrWrongStatusGetsTheGenericNotice() {
        assertEquals("Neuer Hinweis zu einem Cluster" to "", PushText.renderNode(notice(), null, details(), de))
        assertEquals("New notice about a cluster" to "", PushText.renderNode(notice(), "  ", null, en))
        // Die Art `node` wird nie „behoben“.
        assertEquals("Neuer Hinweis zu einem Cluster" to "", PushText.renderNode(notice(st = "notice_resolved"), "P", details(), de))
        assertEquals("Neuer Hinweis zu einem Cluster" to "", PushText.renderNode(PushNotice(cid, PushStatus.RED, null, kind = "node"), "P", null, de))
        assertEquals("Cluster Prod uktion", PushText.renderNode(notice(), "Prod\u202Euktion", null, de).first)
    }
}
