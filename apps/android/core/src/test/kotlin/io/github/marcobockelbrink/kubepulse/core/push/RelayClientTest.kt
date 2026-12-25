package io.github.marcobockelbrink.kubepulse.core.push

import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.oidc.FakeIdp
import io.github.marcobockelbrink.kubepulse.core.oidc.TestClock
import io.github.marcobockelbrink.kubepulse.core.oidc.json
import io.github.marcobockelbrink.kubepulse.core.watch.WatchRelayAccess
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.MockResponse
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class RelayClientTest {
    private val cid = "66bd7e29306bc0837bebbf2b330fbb46"
    private val device = "0123456789abcdef0123456789abcdef"
    private val token = "a".repeat(40) + ":" + "B_-".repeat(30)
    private val key = ByteArray(32) { it.toByte() }
    private val clock = TestClock()

    private fun problem(status: Int, error: String) = MockResponse().setResponseCode(status)
        .setHeader("Content-Type", "application/problem+json")
        .setBody("""{"type":"about:blank","title":"x","status":$status,"error":"$error"}""")

    private fun cfg(idp: FakeIdp) = PushClusterConfig(idp.url("/"), cid, key, ByteArray(32))

    private fun <T> withRelay(handler: (io.github.marcobockelbrink.kubepulse.core.oidc.Recorded) -> MockResponse, block: (FakeIdp, RelayClient) -> T): T =
        FakeIdp(handler).use { block(it, RelayClient(it.http, clock)) }

    private fun errorOf(r: Result<*>): PushError = (r.exceptionOrNull() as PushException).error

    @Test
    fun subscribeSendsSignedJson() = withRelay({ json("""{"ok":true}""") }) { idp, c ->
        val r = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches(true, false, true, true)) }
        assertTrue(r.isSuccess)
        val req = idp.requests.single()
        assertEquals("PUT", req.method)
        assertEquals("/v1/subscriptions/$cid/$device", req.path)
        val body = Json.parseToJsonElement(req.body).jsonObject
        assertEquals("android", body.getValue("platform").jsonPrimitive.content)
        assertEquals(token, body.getValue("token").jsonPrimitive.content)
        assertEquals("production", body.getValue("environment").jsonPrimitive.content)
        assertEquals(listOf(true, false, true, true), listOf("red", "yellow", "green", "details").map { body.getValue(it).jsonPrimitive.boolean })
        val ts = clock.instant().epochSecond
        assertEquals(ts.toString(), req.header("KP-Timestamp"))
        assertEquals(RelaySignature.sign(key, "PUT", req.path, ts, req.body.toByteArray()), req.header("KP-Signature"))
        assertTrue(req.header("Content-Type")!!.startsWith("application/json"))
    }

    @Test
    fun unsubscribeSendsSignedDeleteWithEmptyBody() = withRelay({ json("""{"ok":true}""") }) { idp, c ->
        assertTrue(runBlocking { c.unsubscribe(cfg(idp), device) }.isSuccess)
        val req = idp.requests.single()
        assertEquals("DELETE", req.method)
        assertEquals("/v1/subscriptions/$cid/$device", req.path)
        assertEquals("", req.body)
        val ts = clock.instant().epochSecond
        assertEquals(RelaySignature.sign(key, "DELETE", req.path, ts, ByteArray(0)), req.header("KP-Signature"))
    }

    @Test
    fun errorMapping() {
        fun run(resp: MockResponse): Result<*> = withRelay({ resp }) { idp, c ->
            runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches.DEFAULT_NEW) }
        }
        assertEquals(PushError.UNAUTHORIZED, errorOf(run(problem(401, "bad_signature"))))
        assertEquals(PushError.TOO_MANY_DEVICES, errorOf(run(problem(409, "too_many_devices"))))
        assertTrue(run(problem(409, "replayed")).isSuccess)
        assertEquals(PushError.RATE_LIMITED, errorOf(run(problem(429, "rate_limited").setHeader("Retry-After", "5"))))
        assertEquals(PushError.UNAVAILABLE, errorOf(run(problem(503, "busy"))))
        assertEquals(PushError.UNAVAILABLE, errorOf(run(problem(503, "push_unavailable"))))
        // Eigene Art: beim Abmelden heißt das „schon weg“ (Relay hat den Cluster vergessen)
        assertEquals(PushError.UNKNOWN_CLUSTER, errorOf(run(problem(404, "unknown_cluster"))))
        assertEquals(PushError.SERVER, errorOf(run(problem(500, "internal"))))
        assertEquals(PushError.SERVER, errorOf(run(problem(400, "invalid_field"))))
        assertEquals(PushError.SERVER, errorOf(run(MockResponse().setResponseCode(500).setBody("<html>"))))
        // Weiterleitungen werden nie befolgt
        assertEquals(PushError.SERVER, errorOf(run(MockResponse().setResponseCode(302).setHeader("Location", "https://evil.example/"))))
    }

    @Test
    fun offlineMapsToOffline() {
        val idp = FakeIdp { json("{}") }
        val c = RelayClient(idp.http, clock)
        val config = cfg(idp)
        idp.close()
        assertEquals(PushError.OFFLINE, errorOf(runBlocking { c.subscribe(config, device, token, PushSwitches.DEFAULT_NEW) }))
    }

    @Test
    fun invalidIdsAndTokensAreRefusedWithoutRequest() = withRelay({ json("{}") }) { idp, c ->
        for (bad in listOf("", "x".repeat(99), "x".repeat(1025), "a b".repeat(40), "a/b".repeat(40))) {
            assertThrows(IllegalArgumentException::class.java) {
                runBlocking { c.subscribe(cfg(idp), device, bad, PushSwitches.DEFAULT_NEW) }
            }
        }
        assertThrows(IllegalArgumentException::class.java) {
            runBlocking { c.unsubscribe(cfg(idp), "../x") }
        }
        assertTrue(idp.requests.isEmpty())
    }

    @Test
    fun configNeverPrintsKeys() {
        val s = PushClusterConfig("https://r.example", cid, key, key).toString()
        assertFalse(s.contains("subscribeKey=[") || s.contains("00010203"))
    }

    @Test
    fun subscribeCarriesTheUnreachableSwitch() = withRelay({ json("""{"ok":true}""") }) { idp, c ->
        val r = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches.DEFAULT_NEW) }
        assertEquals(RelaySupport.ALL, r.getOrThrow())
        val body = Json.parseToJsonElement(idp.requests.single().body).jsonObject
        assertTrue(body.getValue("unreachable").jsonPrimitive.boolean)
    }

    /** Schwelle für Sicherheitslücken als `notice_min` (letztes Feld); aus: Feld fehlt. */
    @Test
    fun subscribeCarriesTheNoticeThreshold() = withRelay({ json("""{"ok":true}""") }) { idp, c ->
        runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches.DEFAULT_NEW) }.getOrThrow()
        val body = Json.parseToJsonElement(idp.requests.single().body).jsonObject
        assertEquals("""{"cve":"high","cert":"d30","node":"lost","support":"due"}""", body.getValue("notice_min").toString())
        assertEquals("notice_min", body.keys.last())
        runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches(true, false, false, false, unreachable = true)) }.getOrThrow()
        assertFalse(Json.parseToJsonElement(idp.requests.last().body).jsonObject.containsKey("notice_min"))
        runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches(false, false, false, false, cveMin = CveThreshold.CRITICAL)) }.getOrThrow()
        assertEquals("""{"cve":"critical"}""", Json.parseToJsonElement(idp.requests.last().body).jsonObject.getValue("notice_min").toString())
    }

    /** Relay ohne Hinweise: einmal ohne `notice_min`, „Nicht erreichbar“ bleibt; das Ergebnis sagt es. */
    @Test
    fun relayWithoutNoticesGetsTheSubscriptionWithoutTheThreshold() = withRelay({
        if (it.body.contains("notice_min")) problem(400, "invalid_field") else json("""{"ok":true}""")
    }) { idp, c ->
        val r = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches.DEFAULT_NEW) }
        assertEquals(RelaySupport(unreachable = true, notices = false, certNotices = false, nodeNotices = false, supportNotices = false), r.getOrThrow())
        assertEquals("alle vier, ohne support, ohne node, nur cve, keins", 5, idp.requests.size)
        assertEquals("""{"cve":"high"}""", Json.parseToJsonElement(idp.requests[3].body).jsonObject.getValue("notice_min").toString())
        val second = Json.parseToJsonElement(idp.requests.last().body).jsonObject
        assertFalse(second.containsKey("notice_min"))
        assertTrue(second.getValue("unreachable").jsonPrimitive.boolean)
        // Ohne Schwelle wird nichts abgelehnt: Hinweise gelten nicht als „unbekannt“.
        val off = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches(true, false, false, false, unreachable = true)) }
        assertEquals(RelaySupport.ALL, off.getOrThrow())
    }

    private fun noticeMin(req: io.github.marcobockelbrink.kubepulse.core.oidc.Recorded) =
        Json.parseToJsonElement(req.body).jsonObject["notice_min"]?.toString()

    /** Zertifikats-Schwelle allein: nur `cert`, nur gesetzte Felder. */
    @Test
    fun subscribeSendsOnlyTheThresholdsThatAreSet() = withRelay({ json("""{"ok":true}""") }) { idp, c ->
        runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches(false, false, false, false, certMin = CertThreshold.D7)) }.getOrThrow()
        assertEquals("""{"cert":"d7"}""", noticeMin(idp.requests.last()))
        runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches(true, false, false, false, cveMin = CveThreshold.MEDIUM, certMin = CertThreshold.D30)) }.getOrThrow()
        assertEquals("""{"cve":"medium","cert":"d30"}""", noticeMin(idp.requests.last()))
        val r = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches(true, false, false, false)) }.getOrThrow()
        assertNull(noticeMin(idp.requests.last()))
        assertEquals("ohne Schwelle ist nichts abgelehnt", RelaySupport.ALL, r)
    }

    /** Relay, der nur `cve` kennt: erst ohne `cert` wiederholen, `cve` bleibt; das Ergebnis sagt es. */
    @Test
    fun relayThatKnowsOnlyCveKeepsTheCveThreshold() = withRelay({
        if (it.body.contains("\"cert\"")) problem(400, "invalid_field") else json("""{"ok":true}""")
    }) { idp, c ->
        val r = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches.DEFAULT_NEW) }
        assertEquals(RelaySupport(unreachable = true, notices = true, certNotices = false, nodeNotices = false, supportNotices = false), r.getOrThrow())
        assertEquals(
            listOf("""{"cve":"high","cert":"d30","node":"lost","support":"due"}""", """{"cve":"high","cert":"d30","node":"lost"}""", """{"cve":"high","cert":"d30"}""", """{"cve":"high"}"""),
            idp.requests.map { noticeMin(it) },
        )
        val signed = idp.requests.last()
        assertEquals(RelaySignature.sign(key, "PUT", signed.path, clock.instant().epochSecond, signed.body.toByteArray()), signed.header("KP-Signature"))
        assertTrue(Json.parseToJsonElement(signed.body).jsonObject.getValue("unreachable").jsonPrimitive.boolean)
    }

    /** Nur `cert` verlangt und abgelehnt: ohne `notice_min` anmelden, Hinweise (cve) sind nicht abgelehnt. */
    @Test
    fun certOnlyOnACveOnlyRelayIsDeferred() = withRelay({
        if (it.body.contains("\"cert\"")) problem(400, "invalid_field") else json("""{"ok":true}""")
    }) { idp, c ->
        val r = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches(true, false, false, false, unreachable = true, certMin = CertThreshold.D30)) }
        assertEquals(RelaySupport(unreachable = true, notices = true, certNotices = false), r.getOrThrow())
        assertEquals(listOf("""{"cert":"d30"}""", null), idp.requests.map { noticeMin(it) })
    }

    /** Kette zu Ende: beide, nur cve, ohne Hinweise, ohne neue Felder; jede Stufe nur nach `invalid_field`. */
    @Test
    fun fallbackChainGoesDownStepByStep() = withRelay({
        if (it.body.contains("notice_min") || it.body.contains("unreachable")) problem(400, "invalid_field") else json("""{"ok":true}""")
    }) { idp, c ->
        val r = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches.DEFAULT_NEW) }
        assertEquals(RelaySupport(unreachable = false, notices = false, certNotices = false, nodeNotices = false, supportNotices = false), r.getOrThrow())
        assertEquals(listOf("""{"cve":"high","cert":"d30","node":"lost","support":"due"}""", """{"cve":"high","cert":"d30","node":"lost"}""", """{"cve":"high","cert":"d30"}""", """{"cve":"high"}""", null, null), idp.requests.map { noticeMin(it) })
        assertEquals(listOf(true, true, true, true, true, false), idp.requests.map { Json.parseToJsonElement(it.body).jsonObject.containsKey("unreachable") })
    }

    /** Relay mit `cve` und `cert`: `support` und `node` fallen weg, die anderen bleiben. */
    @Test
    fun relayThatKnowsCveAndCertDropsTheNewerKinds() = withRelay({
        if (it.body.contains("\"node\"")) problem(400, "invalid_field") else json("""{"ok":true}""")
    }) { idp, c ->
        val r = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches.DEFAULT_NEW) }
        assertEquals(RelaySupport(unreachable = true, notices = true, certNotices = true, nodeNotices = false, supportNotices = false), r.getOrThrow())
        assertEquals(listOf("""{"cve":"high","cert":"d30","node":"lost","support":"due"}""", """{"cve":"high","cert":"d30","node":"lost"}""", """{"cve":"high","cert":"d30"}"""), idp.requests.map { noticeMin(it) })
    }

    /** Relay ohne `support`: nur diese Art fällt weg. */
    @Test
    fun relayWithoutSupportKeepsTheRest() = withRelay({
        if (it.body.contains("\"support\"")) problem(400, "invalid_field") else json("""{"ok":true}""")
    }) { idp, c ->
        val r = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches.DEFAULT_NEW) }
        assertEquals(RelaySupport.ALL.copy(supportNotices = false), r.getOrThrow())
        assertEquals("""{"cve":"high","cert":"d30","node":"lost"}""", noticeMin(idp.requests.last()))
        assertEquals(2, idp.requests.size)
    }

    /** Nur `node` verlangt und abgelehnt: ohne `notice_min` anmelden, `cve` und `cert` sind nicht abgelehnt. */
    @Test
    fun nodeOnlyOnAnOlderRelayIsDeferred() = withRelay({
        if (it.body.contains("\"node\"")) problem(400, "invalid_field") else json("""{"ok":true}""")
    }) { idp, c ->
        val sw = PushSwitches(true, false, false, false, unreachable = true, nodeMin = NodeThreshold.LOST)
        val r = runBlocking { c.subscribe(cfg(idp), device, token, sw) }
        assertEquals(RelaySupport(unreachable = true, notices = true, certNotices = true, nodeNotices = false), r.getOrThrow())
        assertEquals(listOf("""{"node":"lost"}""", null), idp.requests.map { noticeMin(it) })
    }

    /** Ohne Schwelle für `node` wird nichts abgelehnt; die Auswahl „Aus“ sendet kein Feld. */
    @Test
    fun nodeOffSendsNoField() = withRelay({ json("""{"ok":true}""") }) { idp, c ->
        val sw = PushSwitches(true, false, false, false, cveMin = CveThreshold.HIGH, nodeMin = NodeThreshold.OFF)
        val r = runBlocking { c.subscribe(cfg(idp), device, token, sw) }.getOrThrow()
        assertEquals("""{"cve":"high"}""", noticeMin(idp.requests.last()))
        assertEquals(RelaySupport.ALL, r)
    }

    /** Ein anderer Fehler (kein `invalid_field`) beendet die Kette sofort. */
    @Test
    fun otherErrorsDoNotWalkTheChain() = withRelay({ problem(503, "busy") }) { idp, c ->
        val r = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches.DEFAULT_NEW) }
        assertEquals(PushError.UNAVAILABLE, errorOf(r))
        assertEquals(1, idp.requests.size)
    }

    /** Ein älterer Relay lehnt das neue Feld ab: einmal ohne das Feld anmelden und das melden. */
    @Test
    fun olderRelayGetsTheSubscriptionWithoutTheNewField() = withRelay({
        if (it.body.contains("unreachable")) problem(400, "invalid_field") else json("""{"ok":true}""")
    }) { idp, c ->
        val r = runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches.DEFAULT_NEW) }
        assertEquals(RelaySupport(unreachable = false, notices = false, certNotices = false, nodeNotices = false, supportNotices = false), r.getOrThrow())
        assertEquals("alle Schwellen, ohne support, ohne node, nur cve, ohne Schwelle, ohne beide Felder", 6, idp.requests.size)
        val second = idp.requests.last()
        assertFalse(Json.parseToJsonElement(second.body).jsonObject.containsKey("unreachable"))
        assertFalse(Json.parseToJsonElement(second.body).jsonObject.containsKey("notice_min"))
        val ts = clock.instant().epochSecond
        assertEquals(RelaySignature.sign(key, "PUT", second.path, ts, second.body.toByteArray()), second.header("KP-Signature"))
    }

    @Test
    fun sleepScheduleCalls() = withRelay({ json("""{"ok":true}""") }) { idp, c ->
        val sched = SleepSchedule.weekendsOnly("Europe/Berlin")
        assertTrue(runBlocking { c.putSleep(cfg(idp), device, sched) }.isSuccess)
        assertTrue(runBlocking { c.deleteSleep(cfg(idp), device) }.isSuccess)
        val ts = clock.instant().epochSecond
        val (put, del) = idp.requests
        assertEquals("PUT", put.method)
        assertEquals("/v1/clusters/$cid/sleep/$device", put.path)
        assertEquals(sched.wireJson(), put.body)
        assertEquals(RelaySignature.sign(key, "PUT", put.path, ts, put.body.toByteArray()), put.header("KP-Signature"))
        assertEquals("DELETE", del.method)
        assertEquals("/v1/clusters/$cid/sleep/$device", del.path)
        assertEquals(RelaySignature.sign(key, "DELETE", del.path, ts, ByteArray(0)), del.header("KP-Signature"))
    }

    @Test
    fun invalidScheduleIsRejectedLocally() = withRelay({ json("{}") }) { idp, c ->
        val r = runBlocking { c.putSleep(cfg(idp), device, SleepSchedule("Europe/Berlin", emptyList())) }
        assertEquals(PushError.INVALID_CONFIG, errorOf(r))
        assertTrue(idp.requests.isEmpty())
    }

    @Test
    fun stateIsASignedReadOfAnEmptyBody() = withRelay({
        json("""{"last_report":"2026-12-09T10:00:00Z","signed_off":"2026-12-09T10:01:00Z"}""")
    }) { idp, c ->
        val st = runBlocking { c.state(cfg(idp), device) }.getOrThrow()
        assertEquals(java.time.Instant.parse("2026-12-09T10:01:00Z"), st.signedOff)
        assertNull(st.sleep)
        val req = idp.requests.single()
        assertEquals("GET", req.method)
        assertEquals("/v1/clusters/$cid/state/$device", req.path)
        assertEquals("", req.body)
        val ts = clock.instant().epochSecond
        assertEquals(RelaySignature.sign(key, "GET", req.path, ts, ByteArray(0)), req.header("KP-Signature"))
    }

    /** Der Relay geht 1 min nach: Seine Zeiten kommen in Telefonzeit an. */
    @Test
    fun stateUsesTheDateHeaderOfTheRelay() {
        val phone = java.time.Instant.parse("2026-12-10T12:00:00Z")
        clock.now = phone
        withRelay({
            json("""{"last_report":"2026-12-10T11:59:00Z"}""").setHeader("Date", "Thu, 10 Dec 2026 11:59:00 GMT")
        }) { idp, c ->
            val st = runBlocking { c.state(cfg(idp), device) }.getOrThrow()
            assertEquals(phone, st.lastReport)
        }
    }

    /** Jede Unterschrift gilt beim Lesen einmal: Bei `409 replayed` fragt die App eine Sekunde später neu. */
    @Test
    fun replayedStateReadIsRetriedOnceWithANewTimestamp() {
        val first = clock.instant().epochSecond.toString()
        FakeIdp({
            if (it.header("KP-Timestamp") == first) problem(409, "replayed") else json("""{"last_report":"2026-12-09T10:00:00Z"}""")
        }).use { idp ->
            val c = RelayClient(idp.http, clock, null) { clock.advance(it.seconds) }
            assertTrue(runBlocking { c.state(cfg(idp), device) }.isSuccess)
            assertEquals(2, idp.requests.size)
            assertEquals((first.toLong() + 1).toString(), idp.requests.last().header("KP-Timestamp"))
        }
        FakeIdp({ problem(409, "replayed") }).use { idp ->
            val c = RelayClient(idp.http, clock, null) { }
            assertEquals(PushError.SERVER, errorOf(runBlocking { c.state(cfg(idp), device) }))
            assertEquals(2, idp.requests.size)
        }
    }

    @Test
    fun unreadableStateIsAnError() = withRelay({ json("""{"ok":true}""") }) { idp, c ->
        assertEquals(PushError.SERVER, errorOf(runBlocking { c.state(cfg(idp), device) }))
    }

    /** Die Uhr liest mit dem abgeleiteten Leseschlüssel: derselbe Weg samt Neuversuch, nur anders unterschrieben. */
    @Test
    fun stateWithReadKeySignsWithIt() {
        val readKey = stateReadKey(key, device)
        val first = clock.instant().epochSecond
        FakeIdp({
            if (it.header("KP-Timestamp") == first.toString()) problem(409, "replayed")
            else json("""{"last_report":"2026-12-09T10:00:00Z","status":"red"}""")
        }).use { idp ->
            val c = RelayClient(idp.http, clock, null) { clock.advance(it.seconds) }
            val st = runBlocking { c.state(WatchRelayAccess(idp.url("/"), cid, device, readKey)) }.getOrThrow()
            assertEquals(Light.RED, st.status)
            assertEquals(2, idp.requests.size)
            idp.requests.forEachIndexed { i, req ->
                assertEquals("GET", req.method)
                assertEquals("/v1/clusters/$cid/state/$device", req.path)
                assertEquals(RelaySignature.sign(readKey, "GET", req.path, first + i, ByteArray(0)), req.header("KP-Signature"))
            }
        }
    }

    /** Alles davon kommt vom Handy: nie werfen, nie ohne https fragen. */
    @Test
    fun stateWithReadKeyRefusesBadAccess() = withRelay({ json("""{"last_report":"2026-12-09T10:00:00Z"}""") }) { idp, c ->
        val good = idp.url("/")
        for (bad in listOf(
            WatchRelayAccess(good.replace("https://", "http://"), cid, device, key),
            WatchRelayAccess(good, "../x", device, key),
            WatchRelayAccess(good, cid, "../x", key),
            WatchRelayAccess(good, cid, device, ByteArray(31)),
        )) {
            assertEquals(PushError.INVALID_CONFIG, errorOf(runBlocking { c.state(bad) }))
        }
        assertTrue(idp.requests.isEmpty())
    }
}

private fun boom(@Suppress("UNUSED_PARAMETER") h: okhttp3.OkHttpClient, @Suppress("UNUSED_PARAMETER") r: okhttp3.Request): okhttp3.Call =
    throw IllegalStateException("boom")

class RelayClientFixTest {
    private val cid = "66bd7e29306bc0837bebbf2b330fbb46"
    private val device = "0123456789abcdef0123456789abcdef"
    private val token = "a".repeat(120)
    private val key = ByteArray(32) { it.toByte() }
    private val clock = TestClock()

    private fun check(base: (FakeIdp) -> String, expectPath: String, expectQuery: String? = null) =
        FakeIdp { json("""{"ok":true}""") }.use { idp ->
            val c = RelayClient(idp.http, clock)
            val cfg = PushClusterConfig(base(idp), cid, key, ByteArray(32))
            assertTrue(runBlocking { c.subscribe(cfg, device, token, PushSwitches.DEFAULT_NEW) }.isSuccess)
            val req = idp.requests.single()
            assertEquals(expectPath, req.path)
            assertEquals(
                RelaySignature.sign(key, "PUT", expectPath, clock.instant().epochSecond, req.body.toByteArray()),
                req.header("KP-Signature"),
            )
            assertNull(req.query)
        }

    @Test
    fun relayBasePathIsKept() {
        check({ it.url("/relay/") }, "/relay/v1/subscriptions/$cid/$device")
        check({ it.url("/relay") }, "/relay/v1/subscriptions/$cid/$device")
        check({ it.url("/") }, "/v1/subscriptions/$cid/$device")
    }

    @Test
    fun relayQueryAndFragmentAreDropped() =
        check({ it.url("/relay/") + "?q=1#frag" }, "/relay/v1/subscriptions/$cid/$device")

    @Test
    fun relayUserinfoIsInvalidConfig() = FakeIdp { json("{}") }.use { idp ->
        val c = RelayClient(idp.http, clock)
        val url = idp.url("/").replace("https://", "https://user:pw@")
        val r = runBlocking { c.subscribe(PushClusterConfig(url, cid, key, key), device, token, PushSwitches.DEFAULT_NEW) }
        assertEquals(PushError.INVALID_CONFIG, (r.exceptionOrNull() as PushException).error)
        assertTrue(idp.requests.isEmpty())
    }

    @Test
    fun badConfigIsResultNotThrow() = FakeIdp { json("{}") }.use { idp ->
        val c = RelayClient(idp.http, clock)
        fun err(cfg: PushClusterConfig) =
            (runBlocking { c.unsubscribe(cfg, device) }.exceptionOrNull() as PushException).error
        assertEquals(PushError.INVALID_CONFIG, err(PushClusterConfig(idp.url("/").replace("https://", "http://"), cid, key, key)))
        assertEquals(PushError.INVALID_CONFIG, err(PushClusterConfig("not a url", cid, key, key)))
        assertEquals(PushError.INVALID_CONFIG, err(PushClusterConfig(idp.url("/"), "../x", key, key)))
        assertEquals(PushError.INVALID_CONFIG, err(PushClusterConfig(idp.url("/"), cid, ByteArray(0), key)))
        assertTrue(idp.requests.isEmpty())
    }

    @Test
    fun unexpectedExceptionBecomesServerError() = FakeIdp { json("{}") }.use { idp ->
        val c = RelayClient(idp.http, clock, ::boom)
        val cfg = PushClusterConfig(idp.url("/"), cid, key, key)
        val r = runBlocking { c.subscribe(cfg, device, token, PushSwitches.DEFAULT_NEW) }
        assertEquals(PushError.SERVER, (r.exceptionOrNull() as PushException).error)
        val u = runBlocking { c.unsubscribe(cfg, device) }
        assertEquals(PushError.SERVER, (u.exceptionOrNull() as PushException).error)
    }
}
