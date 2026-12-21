package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.agent.EnrollException
import io.github.marcobockelbrink.kubepulse.agent.EnrolledChain
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.ServerCaFetchException
import io.github.marcobockelbrink.kubepulse.agent.PushAvailability
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.store.StoreStatus
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.net.URI
import java.time.Duration
import java.util.UUID
import kotlin.time.Duration.Companion.seconds

/** Hinzufügen, Zustimmung zu ungebundenen Tokens, Neu-Anmelden (Verhalten wie iOS `AppModel`) und Main-Thread-Freiheit. */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AppModelFlowTest {
    private fun TestScope.agentEnrolls(env: TestEnv, notAfterDays: Long = 30) {
        env.enroll = { _, key ->
            key.signer.signDer(byteArrayOf(1)) // wie die CSR
            EnrolledChain(DeviceChains.chainFor(key.publicKey), env.clock.instant().plus(Duration.ofDays(notAfterDays)))
        }
    }

    private fun linkCluster(name: String = "Andere", id: UUID = UUID.randomUUID()) = ClusterConfig(
        id, name, "${name.lowercase()}.example.com:9090", "${name.lowercase()}.example.com:9443",
        URI(LINK_ISSUER), "kube-pulse-ios", byteArrayOf(1),
    )

    @Test
    fun confirmedAddStoresClusterTokensAndChain() = runTest {
        val env = TestEnv(this)
        env.login = { _, _ -> env.tokens(access = "fresh", idToken = idToken("alice", "s1")) }
        agentEnrolls(env)
        val model = env.model()
        runCurrent()

        model.add(validLink())
        val pending = assertNotNull(model.pending.value).let { model.pending.value!! }
        assertTrue("nichts vor der Bestätigung", env.logins == 0 && env.keys.calls == 0)
        model.confirmAdd()!!.join()

        assertEquals(AddProgress.Done, model.addProgress.value)
        assertNull(model.pending.value)
        runCurrent()
        val row = model.clusters.value.single()
        assertEquals(pending.id, row.id)
        assertEquals("alice", row.record.signedInAs)
        assertNull("Push erst mit der Push-Anmeldung", row.record.push)
        val stored = env.reopen()
        assertEquals("fresh", stored.tokens(LINK_ISSUER)?.accessToken)
        assertNotNull(stored.chain(pending.id))
        assertTrue(env.keys.has(LINK_ISSUER))
    }

    /** Hinzufügen und Erneuern schicken das ID-Token der gerade erfolgten Anmeldung mit (Frischebeleg ohne `auth_time` im Access-Token, z. B. Zitadel). */
    @Test
    fun enrollSendsIdTokenOfTheFreshLogin() = runTest {
        val env = TestEnv(this)
        val first = idToken("alice", "s1")
        val second = idToken("alice", "s2")
        env.login = { _, _ -> env.tokens(access = "fresh", idToken = if (env.logins == 1) first else second) }
        agentEnrolls(env)
        val model = env.model()
        runCurrent()
        model.add(validLink())
        val id = model.pending.value!!.id
        model.confirmAdd()!!.join()

        model.signIn(id)!!.join()

        assertEquals(listOf(first, second), env.enrolledIdTokens)
    }

    /** v2: Bestätigung zeigt den Fingerabdruck aus dem Link; „Weiter“ holt zuerst die CA, gespeichert wird genau sie. */
    @Test
    fun v2LinkFetchesCABeforeLoginAndStoresIt() = runTest {
        val env = TestEnv(this)
        val ca = linkCaDer()
        env.caFetch = { _, _ -> assertEquals("vor der Anmeldung", 0, env.logins); ca }
        env.login = { _, _ -> env.tokens(access = "fresh", idToken = idToken("alice", "s1")) }
        agentEnrolls(env)
        val model = env.model()
        runCurrent()

        model.add(validLinkV2())
        val pending = model.pending.value!!
        assertEquals(PendingCluster.fingerprint(ca), pending.fingerprint)
        model.confirmAdd()!!.join()

        assertEquals(AddProgress.Done, model.addProgress.value)
        assertEquals(listOf("kp.example.com:9443"), env.caFetches)
        runCurrent()
        assertTrue(model.clusters.value.single().record.config.serverCaDer.contentEquals(ca))
    }

    /** CA passt nicht zum Link: Bestätigung verworfen, keine Anmeldung, nichts gespeichert, kein „Erneut versuchen“. */
    @Test
    fun v2MismatchDiscardsPendingWithoutLoginOrSaving() = runTest {
        val env = TestEnv(this)
        env.caFetch = { _, _ -> throw ServerCaFetchException.Mismatch() }
        val model = env.model()
        runCurrent()
        model.add(validLinkV2())
        model.confirmAdd()!!.join()

        assertNull(model.pending.value)
        assertNull(model.addProgress.value)
        assertEquals(Problem.CA_MISMATCH, model.problem.value)
        assertEquals(0, env.logins)
        assertTrue(model.clusters.value.isEmpty())
    }

    /** Agent schickt keine CA: eigene Erklärung, Bestätigung verworfen. */
    @Test
    fun v2NotSentExplainsAndDiscardsPending() = runTest {
        val env = TestEnv(this)
        env.caFetch = { _, _ -> throw ServerCaFetchException.NotSent() }
        val model = env.model()
        runCurrent()
        model.add(validLinkV2())
        model.confirmAdd()!!.join()

        assertNull(model.pending.value)
        assertEquals(Problem.CA_NOT_SENT, model.problem.value)
        assertEquals(0, env.logins)
    }

    /** Netzfehler beim Abruf: Karte mit „Erneut versuchen“; der neue Versuch holt erneut. */
    @Test
    fun v2RetryAfterUnreachableFetchesAgain() = runTest {
        val env = TestEnv(this)
        val ca = linkCaDer()
        env.caFetch = { _, _ -> if (env.caFetches.size == 1) throw ServerCaFetchException.Unreachable(null) else ca }
        env.login = { _, _ -> env.tokens(access = "fresh", idToken = idToken("alice", "s1")) }
        agentEnrolls(env)
        val model = env.model()
        runCurrent()
        model.add(validLinkV2())
        model.confirmAdd()!!.join()
        assertEquals(AddProgress.Failed(Problem.NETWORK), model.addProgress.value)
        assertNotNull(model.pending.value)
        assertEquals(0, env.logins)

        model.retryAdd()!!.join()

        assertEquals(AddProgress.Done, model.addProgress.value)
        assertEquals(2, env.caFetches.size)
    }

    /** Unerwarteter Fehler beim Abruf: nichts bleibt hängen, Karte mit „Erneut versuchen“. */
    @Test
    fun v2UnexpectedFetchErrorDoesNotBlock() = runTest {
        val env = TestEnv(this)
        env.caFetch = { _, _ -> throw IllegalStateException("boom") }
        val model = env.model()
        runCurrent()
        model.add(validLinkV2())
        model.confirmAdd()!!.join()

        assertNull(model.busy.value)
        assertTrue(model.addProgress.value is AddProgress.Failed)
        assertNotNull(model.pending.value)
        assertEquals(0, env.logins)
    }

    /** v1-Links bringen die CA mit: kein Abruf. */
    @Test
    fun v1LinkNeverFetches() = runTest {
        val env = TestEnv(this)
        env.login = { _, _ -> env.tokens(access = "fresh", idToken = idToken("alice", "s1")) }
        agentEnrolls(env)
        val model = env.model()
        runCurrent()
        model.add(validLink())
        model.confirmAdd()!!.join()

        assertEquals(AddProgress.Done, model.addProgress.value)
        assertTrue(env.caFetches.isEmpty())
    }

    @Test
    fun cancelledLoginForNewIssuerLeavesNothing() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        model.add(validLink())
        model.confirmAdd()!!.join()

        assertNull("kein Fehler", model.addProgress.value)
        assertNotNull("Bestätigung bleibt offen", model.pending.value)
        assertFalse("Schlüssel des neuen Issuers wieder gelöscht", env.keys.has(LINK_ISSUER))
        assertNull(env.reopen().tokens(LINK_ISSUER))
    }

    @Test
    fun failedEnrollmentAbandonsNewIssuer() = runTest {
        val env = TestEnv(this)
        env.login = { _, _ -> env.tokens(access = "fresh") }
        env.enroll = { _, _ -> throw EnrollException.NotAuthorized() }
        val model = env.model()
        runCurrent()
        model.add(validLink())
        model.confirmAdd()!!.join()

        assertEquals(AddProgress.Failed(Problem.NOT_AUTHORIZED), model.addProgress.value)
        assertNotNull(model.pending.value)
        runCurrent()
        assertTrue(model.clusters.value.isEmpty())
        assertNull(env.reopen().tokens(LINK_ISSUER))
        assertFalse(env.keys.has(LINK_ISSUER))
    }

    @Test
    fun unboundTokenWaitsForConsentThenIsStored() = runTest {
        val env = TestEnv(this)
        env.login = { _, _ -> env.tokens(access = "unbound", bound = false) }
        agentEnrolls(env)
        val model = env.model()
        runCurrent()
        model.add(validLink())
        model.confirmAdd()!!.join()

        val prompt = assertNotNull(model.unboundPrompt.value).let { model.unboundPrompt.value!! }
        assertEquals("idp.example.com", prompt.issuerHost)
        assertEquals("vor der Zustimmung nichts gespeichert", 0, env.enrolls)
        assertNull(env.reopen().tokens(LINK_ISSUER))

        model.confirmUnbound(prompt.id)!!.join()
        assertEquals(AddProgress.Done, model.addProgress.value)
        val stored = env.reopen()
        assertEquals("unbound", stored.tokens(LINK_ISSUER)?.accessToken)
        assertTrue(stored.unboundConsent(LINK_ISSUER))
    }

    @Test
    fun declinedUnboundTokenIsRevokedAndNothingKept() = runTest {
        val env = TestEnv(this)
        env.login = { _, _ -> env.tokens(access = "unbound", bound = false) }
        val model = env.model()
        runCurrent()
        model.add(validLink())
        model.confirmAdd()!!.join()
        val prompt = model.unboundPrompt.value!!

        model.cancelUnbound(prompt.id)!!.join()
        assertNull(model.pending.value)
        assertNull(model.unboundPrompt.value)
        assertTrue("Widerruf versucht", env.dnsCalls > 0)
        val stored = env.reopen()
        assertNull(stored.tokens(LINK_ISSUER))
        assertFalse(stored.unboundConsent(LINK_ISSUER))
        assertFalse(env.keys.has(LINK_ISSUER))
        assertEquals(0, env.enrolls)
    }

    @Test
    fun unboundTokenForBoundIssuerIsRejected() = runTest {
        val env = TestEnv(this)
        env.seed(linkCluster(), tokens = env.tokens(access = "kept"))
        env.login = { _, _ -> env.tokens(access = "unbound", bound = false) }
        agentEnrolls(env)
        val model = env.model()
        runCurrent()
        model.add(validLink())
        model.confirmAdd()!!.join()

        assertEquals(AddProgress.Failed(Problem.NOT_SENDER_CONSTRAINED), model.addProgress.value)
        assertNull("nie Herabstufen per Rückfrage", model.unboundPrompt.value)
        assertEquals(0, env.enrolls)
        assertEquals("kept", env.reopen().tokens(LINK_ISSUER)?.accessToken)
        assertEquals(1, env.reopen().records().size)
    }

    /**
     * Benennt man einen Cluster um, während seine erneute Anmeldung gerade das Ergebnis speichert, bleibt der neue
     * Name: `signIn` darf keine ältere Kopie des ganzen Datensatzes zurückschreiben (wie #151 für die Wartung).
     */
    @Test
    fun renameDuringSignInKeepsNewName() = runTest {
        val env = TestEnv(this, holdableIo = true)
        val a = testConfig("Produktion")
        val sid = idToken("alice", "s1")
        env.seed(a, tokens = env.tokens(idToken = sid))
        advanceTimeBy(60.seconds)
        env.login = { _, _ -> env.tokens(access = "access-2", refresh = "refresh-2", idToken = idToken("bob", "s1")) }
        agentEnrolls(env, notAfterDays = 40)
        val model = env.model()
        runCurrent()

        // Hält den io-Aufruf von signIn an, der nach dem Speichern der neuen Tokens kommt: `repo.putCluster`.
        // Die Umbenennung landet vorher in der Ablage; putCluster muss sie übernehmen. Dass die Änderung auf den
        // gespeicherten Stand wirkt, prüft ClusterRepositoryTest.putClusterWithChangeAppliesToStoredRecord.
        val issuer = a.oidc!!.issuer.toString()
        env.ioHold.hold = { st -> st.any { it.className.contains("\$signIn\$") || it.methodName == "signIn" } && env.repo.tokens(issuer)?.accessToken == "access-2" }
        val job = model.signIn(a.id)!!
        runCurrent()
        assertTrue("signIn steht vor dem Speichern", env.ioHold.holding)
        model.rename(a.id, "Neuer Name")?.join()
        assertEquals("umbenannt", "Neuer Name", env.repo.record(a.id)!!.config.name)
        env.ioHold.release()
        job.join()

        assertEquals(RenewProgress(a.id, AddProgress.Done), model.renewProgress.value)
        assertEquals("Liste", "Neuer Name", model.clusters.value.single().record.config.name)
        val stored = env.reopen().record(a.id)!!
        assertEquals("Ablage", "Neuer Name", stored.config.name)
        assertEquals("Anmeldung trotzdem gespeichert", "bob", stored.signedInAs)
        assertEquals(env.clock.instant().plus(Duration.ofDays(40)), stored.deviceNotAfter)
    }

    @Test
    fun signInRenewsOnlyThatCluster() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        val b = testConfig("Staging")
        val sid = idToken("alice", "s1")
        val ra = env.seed(a, tokens = env.tokens(idToken = sid))
        val rb = env.seed(b, tokens = env.tokens(idToken = sid))
        advanceTimeBy(60.seconds)
        env.login = { _, _ -> env.tokens(access = "access-2", refresh = "refresh-2", idToken = idToken("bob", "s1")) }
        agentEnrolls(env, notAfterDays = 40)
        val model = env.model()
        runCurrent()

        model.signIn(a.id)!!.join()

        assertEquals(RenewProgress(a.id, AddProgress.Done), model.renewProgress.value)
        val stored = env.reopen()
        val na = stored.record(a.id)!!
        assertEquals(env.clock.instant(), na.enrolledAt)
        assertEquals(env.clock.instant().plus(Duration.ofDays(40)), na.deviceNotAfter)
        assertEquals("bob", na.signedInAs)
        assertEquals(env.clock.instant().plus(Duration.ofDays(40)), stored.chain(a.id)!!.notAfter)
        assertEquals("anderer Cluster unverändert", rb.enrolledAt, stored.record(b.id)!!.enrolledAt)
        assertEquals(rb.deviceNotAfter, stored.chain(b.id)!!.notAfter)
        assertEquals("access-2", stored.tokens(ISSUER)?.accessToken)
        assertEquals("gleiche Sitzung (sid): kein Widerruf der alten", 0, env.dnsCalls)
        check(ra.enrolledAt != na.enrolledAt)
    }

    @Test
    fun signInWithNewSessionRevokesReplacedRefreshToken() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        env.seed(a, tokens = env.tokens(idToken = idToken("alice", "s1")))
        env.login = { _, _ -> env.tokens(access = "access-2", refresh = "refresh-2", idToken = idToken("alice", "s2")) }
        agentEnrolls(env)
        val model = env.model()
        runCurrent()

        model.signIn(a.id)!!.join()
        assertEquals(RenewProgress(a.id, AddProgress.Done), model.renewProgress.value)
        assertTrue("Widerruf der ersetzten Sitzung versucht", env.dnsCalls > 0)
        assertEquals("access-2", env.reopen().tokens(ISSUER)?.accessToken)
    }

    @Test
    fun cancelledSignInKeepsEverything() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        val r = env.seed(a)
        val model = env.model()
        runCurrent()

        model.signIn(a.id)!!.join()
        assertNull(model.renewProgress.value)
        val stored = env.reopen()
        assertEquals("access-1", stored.tokens(ISSUER)?.accessToken)
        assertEquals(r.enrolledAt, stored.record(a.id)!!.enrolledAt)
        assertTrue(env.keys.has(ISSUER))
    }

    @Test
    fun unavailableStoreIsSurfacedAndLocksChanges() = runTest {
        val env = TestEnv(this)
        env.file.writeBytes(byteArrayOf(1, 2, 3)) // vorhanden, aber nicht entschlüsselbar
        val model = env.model()
        runCurrent()
        assertEquals(StoreStatus.UNAVAILABLE, model.storeStatus.value)
        model.add(validLink())
        assertNull(model.pending.value)
        assertEquals(Problem.STORE_UNREADABLE, model.problem.value)
        assertEquals(0, env.wipes)
        assertEquals(listOf<Byte>(1, 2, 3), env.file.readBytes().toList())
    }

    @Test
    fun noKeystoreSigningStoreOrNetworkOnMain() = runTest {
        ThreadMarks.reset()
        val env = TestEnv(this, marked = true)
        val a = testConfig("Produktion")
        // Abgelaufenes Token: der Watcher erneuert (Keystore + Anmeldedienst) und verbindet sich.
        env.seed(a, tokens = env.tokens(expiresIn = Duration.ofHours(-1)))
        env.login = { _, _ -> env.tokens(access = "fresh", idToken = idToken("alice", "s9")) }
        agentEnrolls(env)
        // Push an: Abruf beim Agenten, Relay-Anmeldung und Abmeldung laufen mit (Erlaubnis schon erteilt).
        env.notifications.allowed = true
        env.pushAvailability = { c ->
            PushAvailability.Available(PushClusterConfig("https://relay.example.org", "%032x".format(c.name.length), ByteArray(32), ByteArray(32)))
        }
        ThreadMarks.reset()
        val model = env.model()

        model.onForeground()
        advanceTimeBy(5.seconds)
        runCurrent()
        model.add(validLink())
        model.confirmAdd()!!.join()
        assertEquals(AddProgress.Done, model.addProgress.value)
        runCurrent()
        model.signIn(a.id)!!.join()
        model.setPush(a.id, PushSwitches.DEFAULT_NEW)!!.join()
        val added = model.clusters.value.first { it.id != a.id }.id
        model.remove(added)!!.join()
        advanceTimeBy(5.seconds)
        runCurrent()
        model.onBackground()

        assertTrue("Relay-Anmeldungen und -Abmeldung liefen", env.relay.calls.map { it.method }.containsAll(listOf("PUT", "DELETE")))
        assertTrue("Zugriffe wurden gezählt (${ThreadMarks.recorded})", ThreadMarks.recorded >= 10)
        assertEquals("auf Main: ${ThreadMarks.onMain.distinct()}", emptyList<String>(), ThreadMarks.onMain)
    }

    /** Abgebrochenes Neu-Anmelden lässt einen laufenden Watcher in Ruhe (kein Neuaufbau der Verbindung). */
    @Test
    fun cancelledSignInKeepsRunningWatcher() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        env.seed(a)
        val model = env.model()
        model.onForeground()
        runCurrent()
        assertEquals("Watcher verbunden", 1, env.sourceOpens)

        model.signIn(a.id)!!.join() // Login abgebrochen (Standard der TestEnv)
        runCurrent()

        assertEquals("nicht neu verbunden", 1, env.sourceOpens)
        model.onBackground()
    }
}
