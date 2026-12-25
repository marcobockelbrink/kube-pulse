package io.github.marcobockelbrink.kubepulse.wear

import android.net.Uri
import com.google.android.gms.wearable.DataMap
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.currentTime
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.io.IOException
import java.util.UUID

@RunWith(RobolectricTestRunner::class)
class PhoneLinkTest {
    private class FakeNodes(var app: List<String> = emptyList(), var all: List<String> = emptyList()) : PhoneNodes {
        var started: Pair<String, Uri>? = null
        var lookup: Exception? = null
        var start: suspend () -> Unit = {}
        override suspend fun withApp() = lookup?.let { throw it } ?: app
        override suspend fun connected() = lookup?.let { throw it } ?: all
        override suspend fun start(node: String, link: Uri) {
            started = node to link
            start()
        }
    }

    private val id = UUID.fromString("0f8fad5b-d9cb-469f-a165-70867728950e")

    @Test
    fun opensTheClusterLinkOnThePhoneWithTheApp() = runTest {
        val nodes = FakeNodes(app = listOf("handy"), all = listOf("anderes", "handy"))
        assertEquals(OpenResult.SHOWN, showOnPhone(nodes, id))
        assertEquals("handy" to Uri.parse("kubepulse://cluster/$id"), nodes.started)
    }

    @Test
    fun openWithoutReachablePhoneIsUnreachable() = runTest {
        val nodes = FakeNodes()
        assertEquals(OpenResult.UNREACHABLE, showOnPhone(nodes, id))
        nodes.lookup = IOException("no play services")
        assertEquals(OpenResult.UNREACHABLE, showOnPhone(nodes, id))
        assertNull(nodes.started)
    }

    /** Handy da, aber ohne unsere App: nie ein anderes Gerät öffnen lassen. */
    @Test
    fun openWithoutPhoneAppIsFailed() = runTest {
        val nodes = FakeNodes(all = listOf("handy"))
        assertEquals(OpenResult.FAILED, showOnPhone(nodes, id))
        assertNull(nodes.started)
    }

    @OptIn(ExperimentalCoroutinesApi::class)
    @Test
    fun refusedOrSilentPhoneIsFailed() = runTest {
        val nodes = FakeNodes(app = listOf("handy"))
        nodes.start = { throw IOException("refused") }
        assertEquals(OpenResult.FAILED, showOnPhone(nodes, id))
        val before = currentTime
        nodes.start = { CompletableDeferred<Unit>().await() }
        assertEquals(OpenResult.FAILED, showOnPhone(nodes, id))
        assertEquals("der Knopf wartet nicht ewig", 15_000, currentTime - before)
    }

    /** Dokumentiert sind Elemente anderer Geräte nur mit `*` als Gerät. */
    @Test
    fun readsItemsOfAnyNode() {
        assertEquals("wear://*/kp/state", itemsOfAnyNode("/kp/state").toString())
        assertEquals("*", itemsOfAnyNode("/kp/state").host)
    }

    @Test
    fun appIsMissingOnlyWhenAPhoneIsConnected() = runTest {
        assertEquals(true, appMissing(FakeNodes(all = listOf("handy"))))
        assertEquals(false, appMissing(FakeNodes()))
        assertEquals(false, appMissing(FakeNodes(app = listOf("handy"), all = listOf("handy"))))
        assertEquals("nicht zu erfahren", false, appMissing(FakeNodes(all = listOf("handy")).apply { lookup = IOException() }))
    }

    @Test
    fun onlyTheExactStateItemCounts() {
        fun parse(uri: String, fill: DataMap.() -> Unit) = statePayload(Uri.parse(uri), DataMap().apply(fill))
        val ok = "wear://handy/kp/state"
        assertEquals("{}", parse(ok) { putString("p", "{}") })
        assertNull(parse(ok) {})
        assertNull(parse(ok) { putLong("p", 1) })
        assertNull(parse(ok) { putString("p", "{}"); putString("x", "") })
        for (uri in listOf("wear://handy/kp/state/x", "wear://handy/kp/ack", "wear:/kp/state", "https://handy/kp/state")) {
            assertNull(uri, parse(uri) { putString("p", "{}") })
        }
    }
}
