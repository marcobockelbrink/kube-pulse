package io.github.marcobockelbrink.kubepulse.core.push

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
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

    @OptIn(ExperimentalStdlibApi::class)
    @Test
    fun stateReadKeyMatchesGoVector() {
        val v = vectors()
        val s = v.getValue("state_read_key").jsonObject
        assertEquals(s.str("key"), stateReadKey(hexKey(v, "subscribe_key"), s.str("device_id")).toHexString())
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

    /** Wie `pushproto.SealDetails` (Go): Base64(Nonce ‖ Ciphertext ‖ Tag), AAD = cluster_id. */
    private fun seal(key: ByteArray, clusterId: String, json: String): String {
        val nonce = ByteArray(12) { 7 }
        val c = javax.crypto.Cipher.getInstance("AES/GCM/NoPadding")
        c.init(javax.crypto.Cipher.ENCRYPT_MODE, javax.crypto.spec.SecretKeySpec(key, "AES"), javax.crypto.spec.GCMParameterSpec(128, nonce))
        c.updateAAD(clusterId.toByteArray())
        return java.util.Base64.getEncoder().encodeToString(nonce + c.doFinal(json.toByteArray()))
    }

    /** `pods_stuck` ist optional: fehlt es (älterer Agent), zählt es als 0; unbrauchbare Werte ebenso. */
    @Test
    fun detailReadsOptionalPodsStuck() {
        val key = ByteArray(32) { 5 }
        fun open(json: String) = DetailCipher.open(key, cid, seal(key, cid, json))
        assertEquals(
            PushDetails(0, 1, listOf("loki-0"), podsStuck = 2),
            open("""{"nodes_not_ready":0,"pods_crashing":1,"pods_stuck":2,"names":["loki-0"]}"""),
        )
        assertEquals(0, open("""{"nodes_not_ready":1,"pods_crashing":2,"names":[]}""").podsStuck)
        assertEquals(0, open("""{"pods_stuck":-3}""").podsStuck)
        assertEquals(0, open("""{"pods_stuck":"4"}""").podsStuck)
    }

    @Test
    fun textNamesStuckPods() {
        val n = PushNotice(cid, PushStatus.YELLOW, null)
        fun body(d: PushDetails, l: Locale) = PushText.render(n, "Staging", d, l).second
        assertEquals("1 Pod hängt", body(PushDetails(0, 0, emptyList(), podsStuck = 1), de))
        assertEquals("2 Pods hängen: loki-0", body(PushDetails(0, 0, listOf("loki-0"), podsStuck = 2), de))
        assertEquals("1 pod stuck", body(PushDetails(0, 0, emptyList(), podsStuck = 1), en))
        assertEquals("2 pods stuck", body(PushDetails(0, 0, emptyList(), podsStuck = 2), en))
        assertEquals(
            "1 Node nicht bereit, 2 Pods im Crash-Loop, 3 Pods hängen: web-7d9f",
            body(PushDetails(1, 2, listOf("web-7d9f"), podsStuck = 3), de),
        )
    }

    /** Vektor `details_rollouts` (Go): Rollout-Namen vorn, `rollouts_stuck` gezählt und im Text nach den Pods. */
    @Test
    fun detailRolloutsMatchGoVector() {
        val v = vectors()
        val d = v.getValue("details_rollouts").jsonObject
        val details = DetailCipher.open(hexKey(v, "detail_key"), d.str("cluster_id"), d.str("blob"))
        assertEquals(PushDetails(0, 1, listOf("shop/web", "shop/web-7d9f-abcde"), rolloutsStuck = 1), details)
        val n = PushNotice(d.str("cluster_id"), PushStatus.YELLOW, d.str("blob"))
        assertEquals(
            "Staging ist gelb" to "1 Pod im Crash-Loop, 1 Rollout hängt: shop/web, shop/web-7d9f-abcde",
            PushText.render(n, "Staging", details, de),
        )
        assertEquals(
            "Staging is yellow" to "1 pod crash-looping, 1 rollout stuck: shop/web, shop/web-7d9f-abcde",
            PushText.render(n, "Staging", details, en),
        )
    }

    /** `rollouts_stuck` ist optional: fehlt es (älterer Agent), zählt es als 0; unbrauchbare Werte ebenso. */
    @Test
    fun detailReadsOptionalRolloutsStuck() {
        val key = ByteArray(32) { 5 }
        fun open(json: String) = DetailCipher.open(key, cid, seal(key, cid, json))
        assertEquals(3, open("""{"rollouts_stuck":3,"names":["shop/web"]}""").rolloutsStuck)
        assertEquals(0, open("""{"nodes_not_ready":1,"pods_crashing":2,"names":[]}""").rolloutsStuck)
        assertEquals(0, open("""{"rollouts_stuck":-3}""").rolloutsStuck)
        assertEquals(0, open("""{"rollouts_stuck":"4"}""").rolloutsStuck)
    }

    /** „1 Rollout hängt“ / „N Rollouts hängen“, nach den hängenden Pods, Namen dahinter. */
    @Test
    fun textNamesStuckRollouts() {
        val n = PushNotice(cid, PushStatus.YELLOW, null)
        fun body(d: PushDetails, l: Locale) = PushText.render(n, "Staging", d, l).second
        assertEquals("1 Rollout hängt", body(PushDetails(0, 0, emptyList(), rolloutsStuck = 1), de))
        assertEquals("2 Rollouts hängen: shop/web", body(PushDetails(0, 0, listOf("shop/web"), rolloutsStuck = 2), de))
        assertEquals("1 rollout stuck", body(PushDetails(0, 0, emptyList(), rolloutsStuck = 1), en))
        assertEquals("2 rollouts stuck", body(PushDetails(0, 0, emptyList(), rolloutsStuck = 2), en))
        assertEquals(
            "1 Node nicht bereit, 2 Pods im Crash-Loop, 3 Pods hängen, 4 Rollouts hängen: shop/web",
            body(PushDetails(1, 2, listOf("shop/web"), podsStuck = 3, rolloutsStuck = 4), de),
        )
        assertEquals(
            "1 pod stuck, 1 rollout stuck",
            body(PushDetails(0, 0, emptyList(), podsStuck = 1, rolloutsStuck = 1), en),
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
        assertEquals(PushSwitches(red = true, yellow = false, green = false, details = false, unreachable = true, cveMin = CveThreshold.HIGH, certMin = CertThreshold.D30, nodeMin = NodeThreshold.LOST, supportMin = SupportThreshold.DUE), PushSwitches.DEFAULT_NEW)
        assertEquals(true, PushSwitches.DEFAULT_NEW.anyOn)
        assertEquals(false, PushSwitches(false, false, false, true).anyOn)
    }

    @Test
    fun unknownStatusRendersFallback() {
        val n = PushNotice.from(mapOf("cid" to cid, "st" to "purple"))!!
        assertEquals(PushStatus.UNKNOWN, n.status)
        assertEquals("Ein Cluster hat seinen Status geändert" to "", PushText.render(n, "Produktion", null, de))
        assertEquals("A cluster changed its status", PushText.render(n, "Production", null, en).first)
        assertEquals(PushStatus.UNKNOWN, PushNotice.from(mapOf("cid" to cid))!!.status)
    }

    @Test
    fun oversizedDetailsAreIgnored() {
        val n = PushNotice.from(mapOf("cid" to cid, "st" to "red", "d" to "A".repeat(2049)))!!
        assertNull(n.details)
        assertEquals("Produktion ist rot", PushText.render(n, "Produktion", null, de).first)
        assertEquals("A".repeat(2048), PushNotice.from(mapOf("cid" to cid, "st" to "red", "d" to "A".repeat(2048)))!!.details)
    }

    private fun noLoneSurrogates(s: String) {
        var i = 0
        while (i < s.length) {
            val c = s[i]
            if (Character.isHighSurrogate(c)) { assertEquals(true, i + 1 < s.length && Character.isLowSurrogate(s[i + 1])); i += 2; continue }
            assertEquals(false, Character.isLowSurrogate(c)); i++
        }
    }

    @Test
    fun untrustedNamesAreSanitised() {
        val n = PushNotice(cid, PushStatus.RED, null)
        val evil = "node-a\nFAKE\u202Eevil\u2066x\u2029y\u0007z\u200Fq"
        val (_, body) = PushText.render(n, "Prod", PushDetails(1, 0, listOf(evil, "x".repeat(300))), de)
        for (bad in listOf('\n', '\u202E', '\u2066', '\u2029', '\u0007', '\u200F')) assertEquals(false, body.contains(bad))
        assertEquals(true, body.contains("node-a FAKE evil x y z q"))
        assertEquals(false, body.contains("  "))
        // 300 Zeichen auf 64 Codepoints gekappt
        assertEquals(true, body.contains("x".repeat(64)) && !body.contains("x".repeat(65)))
        // Emoji genau an der Schnittstelle: ganz oder gar nicht, nie halb
        val emoji = "\uD83D\uDE00"
        val at63 = "a".repeat(63) + emoji + "tail"
        val b1 = PushText.render(n, "P", PushDetails(0, 0, listOf(at63)), de).second
        assertEquals(true, b1.contains("a".repeat(63) + emoji) && !b1.contains("tail"))
        val at64 = "a".repeat(64) + emoji
        val b2 = PushText.render(n, "P", PushDetails(0, 0, listOf(at64)), de).second
        assertEquals("a".repeat(64), b2)
        noLoneSurrogates(b1); noLoneSurrogates(b2)
    }

    @Test
    fun localNameIsSanitisedAndCapped() {
        val n = PushNotice(cid, PushStatus.RED, null)
        val t = PushText.render(n, "Pro\nd\u202Euktion", null, de).first
        assertEquals("Pro d uktion ist rot", t)
        val emoji = "\uD83D\uDE00"
        val long = PushText.render(n, "a".repeat(79) + emoji + "zzz", null, de).first
        assertEquals("a".repeat(79) + emoji + " ist rot", long)
        noLoneSurrogates(PushText.render(n, "a".repeat(80) + emoji, null, de).first)
        assertEquals("Ein Cluster hat seinen Status geändert", PushText.render(n, "\n\u202E ", null, de).first)
    }

    @Test
    fun silenceNoticesCarryTheClusterNameAndNoDetails() {
        val details = PushDetails(1, 2, listOf("node-a"))
        for ((wire, texts) in mapOf(
            "unreachable" to ("Produktion ist nicht erreichbar" to "Produktion is unreachable"),
            "not_awake" to ("Produktion ist nicht aufgewacht" to "Produktion did not wake up"),
            "reachable" to ("Produktion ist wieder erreichbar" to "Produktion is reachable again"),
        )) {
            val n = PushNotice.from(mapOf("cid" to cid, "st" to wire))!!
            assertTrue(wire, n.status.isSilence)
            assertEquals(texts.first to "", PushText.render(n, "Produktion", details, de))
            assertEquals(texts.second, PushText.render(n, "Produktion", null, en).first)
            assertEquals("Ein Cluster hat seinen Status geändert", PushText.render(n, null, null, de).first)
        }
        assertFalse(PushStatus.RED.isSilence)
    }

    @Test
    fun unreachableAloneKeepsTheSubscription() {
        assertTrue(PushSwitches(false, false, false, false, unreachable = true).anyOn)
        assertFalse(PushSwitches(false, false, false, true).anyOn)
        assertTrue(PushSwitches.DEFAULT_NEW.unreachable && PushSwitches.DEFAULT_NEW.red)
    }
}
