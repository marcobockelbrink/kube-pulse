package io.github.marcobockelbrink.kubepulse.core.push

import io.github.marcobockelbrink.kubepulse.core.oidc.FakeIdp
import io.github.marcobockelbrink.kubepulse.core.oidc.TestClock
import io.github.marcobockelbrink.kubepulse.core.oidc.json
import kotlinx.coroutines.runBlocking
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.boolean
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import okhttp3.mockwebserver.MockResponse
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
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

    private fun errorOf(r: Result<Unit>): PushError = (r.exceptionOrNull() as PushException).error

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
        fun run(resp: MockResponse): Result<Unit> = withRelay({ resp }) { idp, c ->
            runBlocking { c.subscribe(cfg(idp), device, token, PushSwitches.DEFAULT_NEW) }
        }
        assertEquals(PushError.UNAUTHORIZED, errorOf(run(problem(401, "bad_signature"))))
        assertEquals(PushError.TOO_MANY_DEVICES, errorOf(run(problem(409, "too_many_devices"))))
        assertTrue(run(problem(409, "replayed")).isSuccess)
        assertEquals(PushError.RATE_LIMITED, errorOf(run(problem(429, "rate_limited").setHeader("Retry-After", "5"))))
        assertEquals(PushError.UNAVAILABLE, errorOf(run(problem(503, "busy"))))
        assertEquals(PushError.UNAVAILABLE, errorOf(run(problem(503, "push_unavailable"))))
        assertEquals(PushError.UNAVAILABLE, errorOf(run(problem(404, "unknown_cluster"))))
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
    fun httpRelayIsRefusedWithoutRequest() = withRelay({ json("{}") }) { idp, c ->
        val config = cfg(idp).copy(relayUrl = idp.url("/").replace("https://", "http://"))
        assertThrows(IllegalArgumentException::class.java) {
            runBlocking { c.subscribe(config, device, token, PushSwitches.DEFAULT_NEW) }
        }
        assertTrue(idp.requests.isEmpty())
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
}
