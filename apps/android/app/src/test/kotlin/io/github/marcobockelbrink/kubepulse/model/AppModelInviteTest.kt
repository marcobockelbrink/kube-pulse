package io.github.marcobockelbrink.kubepulse.model

import android.app.Application
import android.content.res.Configuration
import android.content.res.Resources
import androidx.test.core.app.ApplicationProvider
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.agent.InviteException
import io.github.marcobockelbrink.kubepulse.agent.PushAvailability
import io.github.marcobockelbrink.kubepulse.core.Access
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.security.DeviceKeys
import io.github.marcobockelbrink.kubepulse.ui.ClusterSummary
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.advanceTimeBy
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import okhttp3.tls.HeldCertificate
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.io.ByteArrayInputStream
import java.net.URI
import java.security.MessageDigest
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.time.Duration
import java.util.Locale
import java.util.UUID
import kotlin.time.Duration.Companion.seconds

/**
 * Cluster per Einladung (Verhalten und Testnamen wie iOS `AppModelTests`, Einladungsteil): Bestätigung vor jedem
 * Netzverkehr, Einlösen ohne Anmeldung, Meldungen, Verlängern und Wechsel, Aufräumen, Ersetzen, Einstellungen, Push.
 */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AppModelInviteTest {
    private val app: Application = ApplicationProvider.getApplicationContext()

    private fun res(lang: String): Resources {
        val c = Configuration(app.resources.configuration).apply { setLocale(Locale.forLanguageTag(lang)) }
        return app.createConfigurationContext(c).resources
    }

    private val de get() = res("de")
    private val en get() = res("en")

    /** Fügt einen Cluster per Einladung hinzu (Server-CA wie im Link) und liefert seine ID. */
    private suspend fun TestScope.addInvited(
        env: TestEnv,
        model: AppModel,
        ca: ByteArray = linkCaDer(),
        name: String = "Prod Cluster",
        host: String = "kp.example.com",
        push: Boolean = false,
        acknowledgeReplacement: Boolean = false,
    ): UUID {
        env.caFetch = { _, _ -> ca }
        model.add(inviteLink(name = name, host = host, ca = ca))
        val p = model.pending.value
        assertNotNull("${model.problem.value}", p)
        if (acknowledgeReplacement) model.acknowledgeReplacement(p!!.id)
        model.setAddPush(push)
        model.confirmAdd()!!.join()
        assertEquals(AddProgress.Done, model.addProgress.value)
        runCurrent()
        return model.clusters.value.first { it.name == name }.id
    }

    private fun TestEnv.currentLeaf(id: UUID): String = leafHex(repo.chain(id)!!.chainDer[0])

    private fun TestEnv.noTokensStored(): Boolean = reopen().let { r -> listOf(ISSUER, LINK_ISSUER).all { r.tokens(it) == null } } && dnsCalls == 0

    private fun a(id: UUID) = DeviceKeys.inviteAlias(id, 'a')
    private fun b(id: UUID) = DeviceKeys.inviteAlias(id, 'b')

    private fun AppModel.state(id: UUID): ClusterState? = clusters.value.firstOrNull { it.id == id }?.state

    /** Startet die Ablage und liefert Modell, eingeladenen Cluster und dass er live ist. */
    private suspend fun TestScope.renewRig(env: TestEnv): Pair<AppModel, UUID> {
        val model = env.model()
        runCurrent()
        val id = addInvited(env, model)
        model.onForeground()
        runCurrent()
        assertTrue("${model.state(id)}", model.state(id) is ClusterState.Live)
        return model to id
    }

    /** Ein neuer Puls (eine Sekunde später, sonst wäre der Zustand gleich) und die Wartung dazu. */
    private fun TestScope.pulseAndWait(env: TestEnv, model: AppModel) {
        val before = model.inviteMaintenanceRuns.value
        advanceTimeBy(1.seconds)
        env.agent.pulseAll()
        runCurrent()
        assertTrue("Wartung lief", model.inviteMaintenanceRuns.value > before)
    }

    private fun TestEnv.days(n: Long) {
        clockOffset = clockOffset.plus(Duration.ofDays(n))
    }

    @Test
    fun inviteLinkShowsPersonBeforeRedeem() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        val seals = env.sealer.seals
        model.add(validLinkV3())

        val p = model.pending.value
        assertNotNull("${model.problem.value}", p)
        assertEquals("Prod Cluster", p!!.config.name)
        assertEquals("anna", p.invitePerson)
        assertNull("kein Aussteller", p.config.oidc)
        assertEquals("Zugang als anna (Einladung)", de.getString(R.string.invite_access_as, "anna"))
        // Vor der Bestätigung: nichts geprüft, eingelöst, gespeichert oder angemeldet.
        assertEquals(0, env.agent.redeemCount)
        assertTrue(env.caFetches.isEmpty())
        assertEquals(seals, env.sealer.seals)
        assertEquals(0, env.logins)
        assertTrue(env.keys.inviteAliases().isEmpty())
        assertTrue(env.marker.entries().isEmpty())
    }

    @Test
    fun inviteRedeemAddsClusterWithoutLogin() = runTest {
        val env = TestEnv(this)
        env.agent.person = "anna-k" // maßgeblich ist die Antwort, nicht `as` im Link
        val model = env.model()
        runCurrent()
        val ca = linkCaDer()
        var sha: ByteArray? = null
        env.caFetch = { _, s -> sha = s; ca }
        model.add(validLinkV3())
        model.confirmAdd()!!.join()
        assertEquals(AddProgress.Done, model.addProgress.value)
        runCurrent()
        val id = model.clusters.value.single().id

        assertEquals("Server zuerst über die CA aus dem Link geprüft", listOf("kp.example.com:9443"), env.caFetches)
        assertTrue(sha!!.contentEquals(MessageDigest.getInstance("SHA-256").digest(ca)))
        assertEquals(listOf("inv-7k2m9x"), env.agent.redeemRequests.map { it.first })
        assertTrue(env.agent.redeemRequests.single().second.contentEquals(ByteArray(32) { 0x11 }))
        val r = env.reopen().record(id)!!
        assertEquals(Access.Invite("anna-k", env.agent.deviceId), r.config.access)
        assertTrue(r.config.serverCaDer.contentEquals(ca))
        assertEquals(setOf(a(id)), env.keys.inviteAliases())
        assertEquals("kein Anmeldefenster", 0, env.logins)
        assertTrue(env.noTokensStored())
        assertNull(model.pending.value)

        model.onForeground()
        runCurrent()
        assertTrue("${model.state(id)}", model.state(id) is ClusterState.Live)
        assertEquals(0, env.logins)
        assertTrue("kein Token geholt", env.agent.watchTokens.all { it.isEmpty() })
        assertTrue(env.noTokensStored())
        model.onBackground()
    }

    @Test
    fun inviteInvalidShowsOneMessage() = runTest {
        val env = TestEnv(this)
        env.agent.failRedeem(InviteException.Invalid())
        val model = env.model()
        runCurrent()
        env.caFetch = { _, _ -> linkCaDer() }
        model.add(validLinkV3())
        model.confirmAdd()!!.join()

        assertEquals(AddProgress.Failed(Problem.INVITE_INVALID), model.addProgress.value)
        runCurrent()
        assertTrue(model.clusters.value.isEmpty())
        assertTrue(env.reopen().records().isEmpty())
        assertTrue("kein Schlüssel bleibt zurück", env.keys.inviteAliases().isEmpty())
        assertEquals(0, env.logins)
    }

    @Test
    fun inviteUnavailableThenInvalidAsksForNewInvitation() = runTest {
        val env = TestEnv(this)
        env.agent.failRedeem(InviteException.Unavailable(), InviteException.Invalid())
        val model = env.model()
        runCurrent()
        env.caFetch = { _, _ -> linkCaDer() }
        model.add(validLinkV3())
        model.confirmAdd()!!.join()
        assertEquals(AddProgress.Failed(Problem.INVITE_UNREACHABLE), model.addProgress.value)

        model.retryAdd()!!.join()
        assertEquals(AddProgress.Failed(Problem.INVITE_USED), model.addProgress.value)
        assertNotEquals(en.getString(R.string.problem_invite_used), en.getString(R.string.problem_invite_invalid))
        assertTrue(de.getString(R.string.problem_invite_used).contains("neue Einladung"))
        assertEquals(2, env.agent.redeemCount)
    }

    @Test
    fun inviteNoAccessShowsOwnMessage() = runTest {
        val env = TestEnv(this)
        env.agent.failRedeem(InviteException.AccessDenied())
        val model = env.model()
        runCurrent()
        env.caFetch = { _, _ -> linkCaDer() }
        model.add(validLinkV3())
        model.confirmAdd()!!.join()

        assertEquals(AddProgress.Failed(Problem.INVITE_NO_ACCESS), model.addProgress.value)
        assertNotEquals(en.getString(R.string.problem_invite_no_access), en.getString(R.string.problem_invite_invalid))
        assertNotNull("dieselbe Einladung lässt sich nach der Freigabe erneut einlösen", model.pending.value)
        // Admin gibt frei: derselbe Link klappt.
        model.retryAdd()!!.join()
        assertEquals(AddProgress.Done, model.addProgress.value)
        runCurrent()
        assertEquals(1, model.clusters.value.size)
    }

    @Test
    fun inviteUnavailableShowsUnreachable() = runTest {
        val env = TestEnv(this)
        env.agent.failRedeem(InviteException.Unavailable())
        val model = env.model()
        runCurrent()
        env.caFetch = { _, _ -> linkCaDer() }
        model.add(validLinkV3())
        model.confirmAdd()!!.join()
        assertEquals(AddProgress.Failed(Problem.INVITE_UNREACHABLE), model.addProgress.value)
        assertNotNull("erneut versuchen möglich", model.pending.value)
        runCurrent()
        assertTrue(model.clusters.value.isEmpty())
    }

    @Test
    fun inviteAgentTooOldShowsMessage() = runTest {
        for ((error, problem) in listOf(InviteException.NotSupported() to Problem.INVITE_AGENT_TOO_OLD, InviteException.RateLimited() to Problem.INVITE_RATE_LIMITED)) {
            val env = TestEnv(this)
            env.agent.failRedeem(error)
            val model = env.model()
            runCurrent()
            env.caFetch = { _, _ -> linkCaDer() }
            model.add(validLinkV3())
            model.confirmAdd()!!.join()
            assertEquals("$problem", AddProgress.Failed(problem), model.addProgress.value)
        }
    }

    @Test
    fun inviteRevokedGreysClusterWithHint() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        env.agent.revoke(env.currentLeaf(id))
        runCurrent()

        assertEquals(ClusterState.AccessRevoked, model.state(id))
        val s = ClusterSummary(model.state(id)!!, env.clock.instant(), invite = true)
        assertEquals(Light.GREY, s.light)
        assertEquals("Zugang entzogen – neue Einladung nötig", s.reason(de))
        assertTrue(model.needsNewInvitation(id))
        assertEquals(0, env.logins)
        model.onBackground()
    }

    @Test
    fun accessDeniedOnPulseIsNotRevoked() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        env.agent.deny(env.currentLeaf(id))
        runCurrent()
        assertEquals(ClusterState.NotAuthorized, model.state(id))
        assertFalse("fehlende Rechte sind kein Entzug", model.needsNewInvitation(id))
        model.onBackground()
    }

    @Test
    fun inviteUnavailableOnPulseShowsUnreachable() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        val before = env.agent.watches.size
        env.agent.makeUnavailable(env.currentLeaf(id))
        advanceTimeBy(5.seconds)
        runCurrent()
        assertTrue("Neuversuche mit Backoff", env.agent.watches.size >= before + 2)
        assertEquals(ClusterState.NoConnection, model.state(id))
        assertFalse(model.needsNewInvitation(id))
        model.onBackground()
    }

    @Test
    fun inviteClusterNeverStartsLogin() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        val before = env.agent.watches.size
        env.agent.rejectAsUnauthenticated(env.currentLeaf(id))
        advanceTimeBy(10.seconds)
        runCurrent()
        assertTrue(env.agent.watches.size >= before + 3)
        assertNotEquals("nie „Anmeldung nötig“ bei einer Einladung", ClusterState.LoginRequired, model.state(id))
        assertNull("„Neu anmelden“ tut nichts", model.signIn(id))
        assertNull(model.renewProgress.value)
        val record = model.clusters.value.single().record
        assertFalse("kein Erneuern-Hinweis", record.needsRenewal(env.clock.instant().plus(Duration.ofDays(29))))

        // Abgelaufen: neue Einladung statt Anmeldung.
        model.onBackground()
        env.days(31)
        model.onForeground()
        runCurrent()
        assertEquals(ClusterState.DeviceExpired, model.state(id))
        assertTrue("abgelaufen: neue Einladung statt Anmeldung", model.needsNewInvitation(id))
        assertNull(model.signIn(id))
        assertEquals("kein Anmeldefenster, bei keinem Fehler", 0, env.logins)
        assertTrue("kein Aufruf beim Anmeldedienst, keine Tokens", env.noTokensStored())
        model.onBackground()
    }

    // Verlängern

    @Test
    fun renewStartsBelow20DaysOncePerDay() = runTest {
        val env = TestEnv(this)
        val (model, _) = renewRig(env)
        env.agent.failRenew(InviteException.Unavailable(), InviteException.Unavailable(), InviteException.Unavailable())
        pulseAndWait(env, model)
        assertEquals("mehr als 20 Tage übrig", 0, env.agent.renewCount)

        env.days(11) // 19 Tage übrig
        pulseAndWait(env, model)
        assertEquals(1, env.agent.renewCount)
        pulseAndWait(env, model)
        env.clockOffset = env.clockOffset.plusHours(1)
        pulseAndWait(env, model)
        assertEquals("höchstens einmal am Tag", 1, env.agent.renewCount)

        env.days(1)
        pulseAndWait(env, model)
        assertEquals("am nächsten Tag erneut", 2, env.agent.renewCount)
        model.onBackground()
    }

    @Test
    fun renewFailureKeepsOldKey() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        val oldLeaf = env.currentLeaf(id)
        val oldKey = env.keys.invitePublic(a(id))
        env.agent.failRenew(InviteException.Unavailable())
        env.days(11)
        pulseAndWait(env, model)

        assertEquals(1, env.agent.renewCount)
        assertEquals("mit dem aktuellen Zertifikat", listOf(oldLeaf), env.agent.renewLeaves)
        assertEquals("alter Schlüssel bleibt", oldKey, env.keys.invitePublic(a(id)))
        assertEquals("neuer Schlüssel verworfen", setOf(a(id)), env.keys.inviteAliases())
        assertEquals(oldLeaf, env.currentLeaf(id))
        assertTrue("${model.state(id)}", model.state(id) is ClusterState.Live)
        model.onBackground()
    }

    @Test
    fun renewSwitchesAfterFirstSuccessWithNewCert() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        val oldLeaf = env.currentLeaf(id)
        val oldNotAfter = model.clusters.value.single().record.deviceNotAfter
        env.days(11)
        pulseAndWait(env, model)

        val newLeaf = env.agent.lastIssued!!
        assertEquals("ein Aufruf mit dem neuen Zertifikat", listOf(newLeaf), env.agent.probes)
        assertEquals(newLeaf, env.currentLeaf(id))
        assertEquals("alter Schlüssel gelöscht", setOf(b(id)), env.keys.inviteAliases())
        assertNull(env.repo.pendingChain(id))
        val record = model.clusters.value.single().record
        assertTrue(record.deviceNotAfter.isAfter(oldNotAfter))
        assertEquals("gespeichert", record.deviceNotAfter, env.reopen().record(id)!!.deviceNotAfter)
        assertEquals("Watcher neu mit dem neuen Zertifikat", newLeaf, env.agent.watches.last())
        assertTrue("alte Verbindung geschlossen", oldLeaf in env.agent.closed)
        // Der alte Stream endet beim Agenten mit `revoked`: das darf nie angezeigt werden.
        env.agent.revoke(oldLeaf)
        runCurrent()
        assertTrue("${model.state(id)}", model.state(id) is ClusterState.Live)
        assertFalse(model.needsNewInvitation(id))
        model.onBackground()
    }

    @Test
    fun renewNewCertUnavailableKeepsOld() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        val oldLeaf = env.currentLeaf(id)
        env.agent.newCertsStartUnavailable = true // auf dieser Replika noch nicht sichtbar
        env.days(11)
        pulseAndWait(env, model)

        val newLeaf = env.agent.lastIssued!!
        assertEquals(listOf(newLeaf), env.agent.probes)
        assertEquals("weiter mit dem alten", oldLeaf, env.currentLeaf(id))
        assertEquals("neues ausstehend, altes bleibt", setOf(a(id), b(id)), env.keys.inviteAliases())
        assertTrue("${model.state(id)}", model.state(id) is ClusterState.Live)
        pulseAndWait(env, model)
        assertEquals("nicht bei jedem Puls erneut", 1, env.agent.probes.size)

        // Später sichtbar: beim nächsten fälligen Versuch wird gewechselt.
        env.agent.makeAvailable(newLeaf)
        env.clockOffset = env.clockOffset.plusSeconds(120)
        pulseAndWait(env, model)
        assertEquals(newLeaf, env.agent.watches.last())
        assertEquals(newLeaf, env.currentLeaf(id))
        assertEquals("kein zweites Verlängern", 1, env.agent.renewCount)
        model.onBackground()
    }

    /** Ausstehendes neues Zertifikat, das alte wird abgelehnt (`revoked`): erst das neue genau einmal versuchen. */
    @Test
    fun oldCertRevokedTriesPendingOnce() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        val oldLeaf = env.currentLeaf(id)
        env.agent.newCertsStartUnavailable = true
        env.days(11)
        pulseAndWait(env, model)
        val newLeaf = env.agent.lastIssued!!
        assertEquals(oldLeaf, env.currentLeaf(id))
        val probesBefore = env.agent.probes.size

        // Inzwischen gilt beim Agenten das neue (z. B. über eine andere Replika): alt → revoked.
        env.agent.makeAvailable(newLeaf)
        env.agent.revoke(oldLeaf)
        runCurrent()

        assertEquals("${model.state(id)}", newLeaf, env.agent.watches.last())
        assertEquals("das neue genau einmal versucht", 1, env.agent.probes.size - probesBefore)
        assertTrue("${model.state(id)}", model.state(id) is ClusterState.Live)
        assertFalse(model.needsNewInvitation(id))
        model.onBackground()
    }

    @Test
    fun oldCertRevokedAndPendingRevokedShowsRevoked() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        val oldLeaf = env.currentLeaf(id)
        env.agent.newCertsStartUnavailable = true
        env.days(11)
        pulseAndWait(env, model)
        val newLeaf = env.agent.lastIssued!!

        env.clockOffset = env.clockOffset.plusMinutes(10) // das ausstehende ist älter als ein paar Minuten
        env.agent.makeAvailable(newLeaf)
        env.agent.revoke(newLeaf)
        env.agent.revoke(oldLeaf)
        runCurrent()
        assertEquals(ClusterState.AccessRevoked, model.state(id))
        assertTrue(model.needsNewInvitation(id))
        assertNull("ausstehendes verworfen", env.repo.pendingChain(id))
        assertEquals(setOf(a(id)), env.keys.inviteAliases())
        model.onBackground()
    }

    /** Das eigene ausstehende Zertifikat wird später `revoked`, das alte gilt weiter: verwerfen, weiterarbeiten, morgen neu verlängern. */
    @Test
    fun ownPendingRevokedLaterIsDiscardedAndOldKeptWorking() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        val oldLeaf = env.currentLeaf(id)
        env.agent.newCertsStartUnavailable = true
        env.days(11)
        pulseAndWait(env, model)
        assertEquals(1, env.agent.probes.size)
        val newLeaf = env.agent.lastIssued!!
        val watchesBefore = env.agent.watches.size

        env.clockOffset = env.clockOffset.plusMinutes(10)
        env.agent.makeAvailable(newLeaf)
        env.agent.revoke(newLeaf)
        pulseAndWait(env, model)
        assertEquals(2, env.agent.probes.size)
        assertNull("ausstehendes Zertifikat verworfen", env.repo.pendingChain(id))
        assertEquals("und sein Schlüssel", setOf(a(id)), env.keys.inviteAliases())
        assertEquals("weiter mit dem alten", oldLeaf, env.currentLeaf(id))
        assertTrue("${model.state(id)}", model.state(id) is ClusterState.Live)
        assertFalse(model.needsNewInvitation(id))
        assertEquals("laufender Stream nicht beendet", watchesBefore, env.agent.watches.size)

        env.days(1)
        env.agent.newCertsStartUnavailable = false
        pulseAndWait(env, model)
        assertEquals("am nächsten Tag erneut verlängert", 2, env.agent.renewCount)
        model.onBackground()
    }

    /** Das aktuelle Zertifikat ist abgelaufen, ein ausstehendes liegt vor: erst dieses einmal versuchen. */
    @Test
    fun expiredCurrentCertTriesPendingOnce() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        env.agent.newCertsStartUnavailable = true
        env.days(11)
        pulseAndWait(env, model)
        val newLeaf = env.agent.lastIssued!!
        val probesBefore = env.agent.probes.size

        model.onBackground()
        env.days(20) // altes abgelaufen (30 Tage), neues gilt noch
        env.agent.makeAvailable(newLeaf)
        // Das neue hat dann < 20 Tage: das fällige Verlängern danach scheitert hier (kein weiterer Probeaufruf).
        env.agent.failRenew(InviteException.Unavailable())
        model.onForeground()
        runCurrent()

        assertEquals("${model.state(id)}", newLeaf, env.agent.watches.last())
        assertEquals(1, env.agent.probes.size - probesBefore)
        assertTrue("${model.state(id)}", model.state(id) is ClusterState.Live)
        assertFalse(model.needsNewInvitation(id))
        model.onBackground()
    }

    /** Anzeige und 20-Tage-Regel nehmen den Ablauf aus dem gespeicherten Zertifikat, nicht aus einem veralteten Listenfeld. */
    @Test
    fun expiryComesFromStoredCertificate() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        val oldNotAfter = model.clusters.value.single().record.deviceNotAfter
        env.days(11)
        pulseAndWait(env, model)
        assertEquals(1, env.agent.probes.size)
        model.onBackground()
        // Wie ein gescheitertes Speichern des Datensatzes nach dem Wechsel: das Listenfeld ist alt.
        env.repo.updateRecord(id) { it.copy(deviceNotAfter = oldNotAfter, renewAttemptAt = null) }

        val restarted = env.model()
        runCurrent()
        val expected = env.agent.lastIssuedNotAfter!!
        assertEquals(expected, restarted.settingsInfo(id)?.certificateExpiry)
        restarted.onForeground()
        runCurrent()
        assertTrue(restarted.state(id) is ClusterState.Live)
        env.days(1)
        pulseAndWait(env, restarted)
        assertEquals("kein sinnloses Verlängern am nächsten Tag", 1, env.agent.renewCount)
        restarted.onBackground()
    }

    /**
     * Läuft die Wartung (Verlängerung fällig) genau während einer Umbenennung, darf sie den neuen Namen nicht mit
     * ihrer älteren Kopie des Datensatzes überschreiben (Merkposten aus PR #112).
     */
    @Test
    fun maintenanceDuringRenameKeepsNewName() = runTest {
        val env = TestEnv(this, holdableIo = true)
        val (model, id) = renewRig(env)
        env.days(11)
        // Hält am ersten io-Aufruf von runInviteMaintenance außerhalb von refreshExpiry an, also an
        // `identities.pending(id)` direkt nach `val r = record(id)`: Die Wartung hat den Datensatz gelesen und
        // wartet. Kommt dort später ein weiterer io-Aufruf vor dem Lesen dazu, muss das Prädikat mitziehen.
        env.ioHold.hold = { st -> st.any { it.methodName.contains("runInviteMaintenance") } && st.none { it.methodName.contains("refreshExpiry") } }
        advanceTimeBy(1.seconds)
        env.agent.pulseAll()
        runCurrent()
        assertTrue("Wartung steht an der Abfrage", env.ioHold.holding)
        model.rename(id, "Neuer Name")?.join()
        assertEquals("umbenannt", "Neuer Name", env.repo.record(id)!!.config.name)
        env.ioHold.release()
        runCurrent()
        assertTrue("Wartung lief", model.inviteMaintenanceRuns.value > 0)
        assertEquals("Verlängerung lief", 1, env.agent.renewCount)
        assertEquals("Liste", "Neuer Name", model.clusters.value.single().record.config.name)
        assertEquals("Ablage", "Neuer Name", env.repo.record(id)!!.config.name)
        model.onBackground()
    }

    @Test
    fun renewRateLimitedWaits() = runTest {
        val env = TestEnv(this)
        val (model, _) = renewRig(env)
        env.agent.failRenew(InviteException.RateLimited(), InviteException.RateLimited())
        env.days(11)
        pulseAndWait(env, model)
        assertEquals(1, env.agent.renewCount)
        env.clockOffset = env.clockOffset.plusMinutes(15)
        pulseAndWait(env, model)
        assertEquals("nicht vor dem nächsten Tag", 1, env.agent.renewCount)
        env.days(1)
        pulseAndWait(env, model)
        assertEquals(2, env.agent.renewCount)
        model.onBackground()
    }

    // Einstellungen

    @Test
    fun settingsShowInvitePersonDeviceAndExpiry() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        val id = addInvited(env, model)
        val info = model.settingsInfo(id)!!
        assertEquals("anna", info.invitePerson)
        assertEquals("Per Einladung als anna", de.getString(R.string.cluster_via_invite, "anna"))
        assertEquals("nur die ersten 8 Zeichen", "01234567", info.deviceId)
        assertEquals(model.clusters.value.single().record.deviceNotAfter, info.certificateExpiry)
        assertNull(info.serial)
        assertNull(info.issuerHost)
    }

    @Test
    fun oidcSettingsShowSerial() = runTest {
        val env = TestEnv(this)
        val cfg = testConfig("Produktion")
        env.seed(cfg)
        val model = env.model()
        runCurrent()
        val info = model.settingsInfo(cfg.id)!!
        val leaf = CertificateFactory.getInstance("X.509")
            .generateCertificate(ByteArrayInputStream(env.repo.chain(cfg.id)!!.chainDer[0])) as X509Certificate
        val hex = leaf.serialNumber.toByteArray().joinToString("") { "%02x".format(it) }.trimStart('0').ifEmpty { "0" }
        assertEquals(hex, info.serial)
        assertEquals("login.example.org", info.issuerHost)
        assertNull(info.deviceId)
        assertNull(info.invitePerson)
    }

    // Push, Doppelte, Texte

    @Test
    fun pushRegistrationWorksForInviteCluster() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        val cfg = PushClusterConfig("https://relay.example.org", "0123456789abcdef0123456789abcdef", ByteArray(32), ByteArray(32))
        env.pushAvailability = { PushAvailability.Available(cfg) }
        val model = env.model()
        runCurrent()
        addInvited(env, model, push = true)
        runCurrent()

        assertEquals(listOf(RelayCall("PUT", cfg.clusterId, TOKEN_A, io.github.marcobockelbrink.kubepulse.core.push.PushSwitches.DEFAULT_NEW)), env.relay.calls)
        assertEquals("GetPushConfig per mTLS ohne Token", listOf<String?>(null), env.pushTokens)
        assertEquals(0, env.logins)
        assertTrue("Push braucht kein OIDC-Token", env.noTokensStored())
    }

    /**
     * Gleicher Agent (`addr`) und gleiche Zugangsart gilt als doppelt; eine Einladung für einen per OIDC eingerichteten
     * Agenten ist erlaubt; ein entzogener eingeladener Cluster wird durch die neue Einladung ersetzt.
     */
    @Test
    fun inviteDuplicateRule() = runTest {
        val env = TestEnv(this)
        env.seed(ClusterConfig(UUID.randomUUID(), "OIDC", "kp.example.com:9090", "kp.example.com:9443", URI(ISSUER), "kube-pulse", linkCaDer()))
        val model = env.model()
        runCurrent()
        val id = addInvited(env, model, name = "Eingeladen")
        assertEquals("Einladung neben OIDC am selben Agenten", 2, model.clusters.value.size)

        model.add(inviteLink(name = "Nochmal"))
        assertNull(model.pending.value)
        assertEquals(Problem.DUPLICATE, model.problem.value)
        model.clearProblem()

        model.onForeground()
        runCurrent()
        env.agent.revoke(env.currentLeaf(id))
        runCurrent()
        assertEquals(ClusterState.AccessRevoked, model.state(id))
        val newId = addInvited(env, model, name = "Neu", acknowledgeReplacement = true)
        assertNull("entzogener Cluster ersetzt", env.repo.record(id))
        assertNotNull(env.repo.record(newId))
        assertEquals(2, model.clusters.value.size)
        assertFalse("alter Schlüssel gelöscht", env.keys.inviteAliases().any { it.startsWith(DeviceKeys.invitePrefix(id)) })
        model.onBackground()
    }

    /** Nach dem Senden zählt jeder andere Fehler als die eindeutigen wie „nicht erreichbar“: ein folgendes `invite_invalid` bekommt den Hinweis. */
    @Test
    fun redeemErrorAfterSendThenInvalidAsksForNewInvitation() = runTest {
        val kinds = listOf(InviteException.InvalidResponse(), InviteException.Rejected(), InviteException.Other(io.grpc.StatusException(io.grpc.Status.INTERNAL)))
        for (first in kinds) {
            val env = TestEnv(this)
            env.agent.failRedeem(first, InviteException.Invalid())
            val model = env.model()
            runCurrent()
            env.caFetch = { _, _ -> linkCaDer() }
            model.add(validLinkV3())
            model.confirmAdd()!!.join()
            model.retryAdd()!!.join()
            assertEquals("$first", AddProgress.Failed(Problem.INVITE_USED), model.addProgress.value)
        }
        // Eindeutige Antworten (die Einladung wurde nicht verbraucht) zählen nicht.
        val env = TestEnv(this)
        env.agent.failRedeem(InviteException.AccessDenied(), InviteException.Invalid())
        val model = env.model()
        runCurrent()
        env.caFetch = { _, _ -> linkCaDer() }
        model.add(validLinkV3())
        model.confirmAdd()!!.join()
        model.retryAdd()!!.join()
        assertEquals(AddProgress.Failed(Problem.INVITE_INVALID), model.addProgress.value)
    }

    /** Ein Einlöseversuch mit [setup], dann `invite_invalid` beim erneuten Versuch: die Meldung. */
    private suspend fun TestScope.messageAfter(setup: (TestEnv) -> Unit): AddProgress? {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        env.caFetch = { _, _ -> linkCaDer() }
        model.add(validLinkV3())
        model.setAddPush(false) // sonst schriebe schon die Push-Wahl vor dem Senden
        setup(env)
        model.confirmAdd()!!.join()
        env.keys.failCreate = false
        env.marker.failAdd = false
        env.sealer.failSeal = false
        env.agent.failRedeem(InviteException.Invalid())
        model.retryAdd()!!.join()
        return model.addProgress.value
    }

    /** Der Hinweis hängt am Stand des Versuchs: alles nach dem Senden zählt (auch eine abgelehnte Kette), alles davor nicht. */
    @Test
    fun redeemHintDecidedByStage() = runTest {
        val hint = AddProgress.Failed(Problem.INVITE_USED)
        val plain = AddProgress.Failed(Problem.INVITE_INVALID)
        assertEquals("zurückgegebene Kette abgelehnt: gesendet", hint, messageAfter { it.agent.mismatchedChainOnce = true })
        assertEquals(hint, messageAfter { it.agent.failRedeem(InviteException.RateLimited()) })
        assertEquals("Zeitlimit", hint, messageAfter { it.agent.failRedeem(InviteException.Unavailable(io.grpc.StatusException(io.grpc.Status.DEADLINE_EXCEEDED))) })
        assertEquals("Speichern der Liste scheiterte: gesendet", hint, messageAfter { it.sealer.failSeal = true })
        assertEquals("Schlüssel ließ sich nicht anlegen: nichts gesendet", plain, messageAfter { it.keys.failCreate = true })
        assertEquals("Vermerk ließ sich nicht schreiben: nichts gesendet", plain, messageAfter { it.marker.failAdd = true })
    }

    @Test
    fun leftoverSweepSkippedWhenListUnreadable() = runTest {
        val env = TestEnv(this)
        val orphan = UUID.randomUUID()
        env.marker.add(orphan)
        env.keys.createInviteKey(a(orphan))
        env.file.writeBytes(byteArrayOf(1, 2, 3)) // vorhanden, aber nicht lesbar
        val model = env.model()
        runCurrent()
        assertTrue(model.loadFailed.value)
        assertNull("ohne lesbare Liste kein Aufräumen", model.inviteSweep)
        assertTrue(a(orphan) in env.keys.inviteAliases())
        assertEquals("Vermerk bleibt", listOf(orphan.toString()), env.marker.entries())
    }

    /** App beendet nach dem Speichern der Liste, vor dem Löschen des Vermerks. */
    @Test
    fun knownClusterInMarkerKeepsKeys() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        val id = addInvited(env, model)
        assertEquals("nach dem Speichern gelöscht", emptyList<String>(), env.marker.entries())
        env.marker.add(id)

        val restarted = env.model()
        runCurrent()
        restarted.inviteSweep?.join()
        assertEquals(setOf(a(id)), env.keys.inviteAliases())
        assertNotNull(env.repo.chain(id))
        assertNotNull(env.repo.record(id))
        assertEquals(emptyList<String>(), env.marker.entries())
    }

    /** Einlösen scheitert und das eigene Aufräumen auch: der Vermerk bleibt, der nächste Start räumt auf; ein kaputter Eintrag fällt allein weg. */
    @Test
    fun failedRedeemWithFailingCleanupIsSweptNextStart() = runTest {
        val env = TestEnv(this)
        env.agent.mismatchedChainOnce = true // Kette passt nicht: nach dem Senden, Aufräumen nötig
        val model = env.model()
        runCurrent()
        env.caFetch = { _, _ -> linkCaDer() }
        model.add(validLinkV3())
        val pending = model.pending.value!!
        env.keys.failDelete = true
        model.confirmAdd()!!.join()
        env.keys.failDelete = false
        assertTrue("Rest geblieben", a(pending.id) in env.keys.inviteAliases())
        assertEquals("Vermerk bleibt nach einem Fehler", listOf(pending.id.toString()), env.marker.entries())
        model.cancelAdd()

        env.marker.set(listOf("kaputt", pending.id.toString()))
        env.keys.failDelete = true // erster Start: Löschen scheitert noch
        env.model().also { runCurrent() }.inviteSweep?.join()
        assertEquals("kaputter Eintrag weg, der andere bleibt", listOf(pending.id.toString()), env.marker.entries())
        env.keys.failDelete = false
        env.model().also { runCurrent() }.inviteSweep?.join()
        assertFalse(a(pending.id) in env.keys.inviteAliases())
        assertEquals(emptyList<String>(), env.marker.entries())
    }

    /** Erneuter Versuch derselben Bestätigung nutzt dieselbe ID; erst der Erfolg löscht den Vermerk. */
    @Test
    fun retryReusesInFlightIDAndSuccessClearsIt() = runTest {
        val env = TestEnv(this)
        env.agent.failRedeem(InviteException.Unavailable())
        val model = env.model()
        runCurrent()
        env.caFetch = { _, _ -> linkCaDer() }
        model.add(validLinkV3())
        val pending = model.pending.value!!
        model.confirmAdd()!!.join()
        assertEquals(listOf(pending.id.toString()), env.marker.entries())
        model.retryAdd()!!.join()
        assertEquals(AddProgress.Done, model.addProgress.value)
        runCurrent()
        assertEquals(listOf(pending.id), model.clusters.value.map { it.id })
        assertEquals(emptyList<String>(), env.marker.entries())
    }

    /** Ersetzen eines entzogenen Clusters: die Bestätigung nennt ihn, warnt bei anderer Server-CA und verlangt ausdrückliche Zustimmung. */
    @Test
    fun replacementNeedsExplicitConfirmationAndWarnsOnChangedCA() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        val oldCa = linkCaDer()
        val id = addInvited(env, model, ca = oldCa, name = "Eingeladen")
        model.onForeground()
        runCurrent()
        env.agent.revoke(env.currentLeaf(id))
        runCurrent()
        assertEquals(ClusterState.AccessRevoked, model.state(id))

        // Gleiche CA: Hinweis auf das Ersetzen, keine CA-Warnung.
        model.add(inviteLink(name = "Neu", ca = oldCa))
        var p = model.pending.value
        assertNotNull("${model.problem.value}", p)
        assertEquals("Eingeladen", p!!.replacesName)
        assertEquals("Ersetzt den Cluster „Eingeladen“ (Zugang entzogen oder abgelaufen).", de.getString(R.string.invite_replaces, p.replacesName))
        assertFalse(p.caChanged)
        model.cancelAdd()

        // Andere CA: deutliche Warnung; ohne Zustimmung wird nichts eingelöst.
        val newCa = HeldCertificate.Builder().certificateAuthority(0).build().certificate.encoded
        env.caFetch = { _, _ -> newCa }
        model.add(inviteLink(name = "Neu", ca = newCa))
        p = model.pending.value!!
        assertTrue(p.caChanged)
        val redeemsBefore = env.agent.redeemCount
        assertNull("ohne ausdrückliche Zustimmung nichts", model.confirmAdd())
        assertEquals(redeemsBefore, env.agent.redeemCount)
        assertNotNull(env.repo.record(id))
        assertNull(model.addProgress.value)

        model.acknowledgeReplacement(p.id)
        assertEquals(p.id, model.replacementAcknowledged.value)
        model.confirmAdd()!!.join()
        assertEquals(AddProgress.Done, model.addProgress.value)
        runCurrent()
        assertNull("ersetzt", env.repo.record(id))
        assertEquals(listOf("Neu"), model.clusters.value.map { it.name })
        model.onBackground()
    }

    @Test
    fun serverPersonDiffersShowsNotice() = runTest {
        val env = TestEnv(this)
        env.agent.person = "anna-k"
        val model = env.model()
        runCurrent()
        addInvited(env, model)
        assertEquals("anna-k", model.addNotice.value)
        assertTrue(de.getString(R.string.invite_person_differs, "anna-k").contains("anna-k"))

        val env2 = TestEnv(this)
        val model2 = env2.model()
        runCurrent()
        addInvited(env2, model2, name = "Zwei", host = "two.example.com")
        assertNull("gleiche Person: kein Hinweis", model2.addNotice.value)
    }

    /** Absturz zwischen Einlösen und Speichern der Liste: der nächste Start löscht die Schlüssel des unbekannten Clusters, bekannte bleiben. */
    @Test
    fun leftoverAfterCrashBetweenRedeemAndSaveIsRemovedOnStart() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        val known = addInvited(env, model)
        // Nachbilden: Einlösen gelang (Vermerk gesetzt), die Liste wurde nie gespeichert.
        val orphan = ClusterConfig(UUID.randomUUID(), "Weg", "gone.example.com:9090", "gone.example.com:9443", Access.Invite("anna", ""), linkCaDer())
        env.marker.add(orphan.id)
        InviteIdentities(env.repo, env.keys, env.agent, env.clock).redeem(orphan, "inv-x", ByteArray(32)) {}
        assertTrue(a(orphan.id) in env.keys.inviteAliases())

        val restarted = env.model()
        runCurrent()
        restarted.inviteSweep?.join()
        assertFalse(a(orphan.id) in env.keys.inviteAliases())
        assertTrue("bekannter Cluster bleibt", a(known) in env.keys.inviteAliases())
        assertNotNull(env.repo.chain(known))
        assertNotNull(env.repo.record(known))
        assertEquals(emptyList<String>(), env.marker.entries())
    }

    @Test
    fun inviteStringsExistInBothLanguages() {
        val ids = listOf(
            R.string.invite_access_as, R.string.problem_invite_invalid, R.string.problem_invite_used, R.string.problem_invite_no_access,
            R.string.problem_invite_unreachable, R.string.problem_invite_agent_too_old, R.string.problem_invite_rate_limited,
            R.string.state_access_revoked, R.string.state_invite_expired, R.string.note_access_revoked, R.string.note_invite_expired,
            R.string.detail_access, R.string.detail_scan_new_invitation, R.string.cluster_via_invite, R.string.cluster_access,
            R.string.cluster_device_id, R.string.cluster_certificate_expiry, R.string.cluster_serial, R.string.cluster_serial_footer,
            R.string.add_invite_continue, R.string.add_invite_continue_hint, R.string.add_invite_person, R.string.add_invite_step1_title,
            R.string.add_invite_step1_detail, R.string.add_invite_step2_title, R.string.add_invite_step2_detail,
            R.string.progress_server_checked, R.string.progress_redeeming, R.string.progress_redeemed, R.string.progress_redeem,
            R.string.progress_invite_title, R.string.invite_replaces, R.string.invite_replace_ca_changed, R.string.invite_replace_confirm,
            R.string.invite_person_differs,
        )
        for (id in ids) {
            val name = app.resources.getResourceEntryName(id)
            val g = de.getString(id, "x")
            val e = en.getString(id, "x")
            assertTrue("$name leer (de)", g.isNotBlank())
            assertTrue("$name leer (en)", e.isNotBlank())
            assertNotEquals("$name: de und en gleich", g, e)
        }
    }

    // Fix-Runde 1

    /** Speichern scheitert: trotzdem höchstens ein Verlängern am Tag, kein Rest-Schlüssel im freien Fach. */
    @Test
    fun renewAttemptKeptWhenSavingFails() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        env.days(11)
        env.sealer.failSeal = true
        pulseAndWait(env, model)
        pulseAndWait(env, model)
        pulseAndWait(env, model)
        assertEquals("genau ein Verlängerungsversuch", 1, env.agent.renewCount)
        assertEquals("kein Schlüssel im freien Fach", setOf(a(id)), env.keys.inviteAliases())
        assertTrue("${model.state(id)}", model.state(id) is ClusterState.Live)
        model.onBackground()
    }

    /** Aktuelles `revoked`, beim Lesen des ausstehenden ein vorübergehender Keystore-Fehler: nicht „Zugang entzogen“, beim nächsten Start erneut. */
    @Test
    fun transientKeystoreErrorOnPendingIsNotRevoked() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        val oldLeaf = env.currentLeaf(id)
        env.agent.newCertsStartUnavailable = true
        env.days(11)
        pulseAndWait(env, model)
        val newLeaf = env.agent.lastIssued!!
        assertNotNull(env.repo.pendingChain(id))

        env.agent.makeAvailable(newLeaf)
        env.keys.inviteKeyErrorOnce = java.security.ProviderException("keystore busy")
        env.agent.revoke(oldLeaf)
        runCurrent()
        assertEquals(ClusterState.NoConnection, model.state(id))
        assertFalse("nicht endgültig", model.needsNewInvitation(id))
        assertNotNull("ausstehendes bleibt", env.repo.pendingChain(id))

        model.onBackground()
        model.onForeground()
        runCurrent()
        assertEquals("nächster Start: Wechsel", newLeaf, env.agent.watches.last())
        assertTrue("${model.state(id)}", model.state(id) is ClusterState.Live)
        model.onBackground()
    }

    /** Die Erklärung „neue Einladung nötig“ passt auch, wenn der Schlüssel fehlt (nicht nur bei Ablauf). */
    @Test
    fun inviteExpiredNoteCoversLostKey() {
        assertTrue(de.getString(R.string.note_invite_expired).contains("Schlüssel"))
        assertTrue(en.getString(R.string.note_invite_expired).contains("key"))
    }

    // Fix-Runde 2

    /** Wie der Vordergrund: Ziehen zum Aktualisieren versucht nach einem vorübergehenden Fehler das ausstehende Zertifikat erneut. */
    @Test
    fun pullToRefreshRetriesPendingCertificate() = runTest {
        val env = TestEnv(this)
        val (model, id) = renewRig(env)
        val oldLeaf = env.currentLeaf(id)
        env.agent.newCertsStartUnavailable = true
        env.days(11)
        pulseAndWait(env, model)
        val newLeaf = env.agent.lastIssued!!
        env.agent.makeAvailable(newLeaf)
        env.keys.inviteKeyErrorOnce = java.security.ProviderException("keystore busy")
        env.agent.revoke(oldLeaf)
        runCurrent()
        assertEquals(ClusterState.NoConnection, model.state(id))

        model.refresh(listOf(id)).join()
        runCurrent()
        assertEquals("ausstehendes versucht und übernommen", newLeaf, env.currentLeaf(id))
        assertEquals(newLeaf, env.agent.watches.last())
        assertTrue("${model.state(id)}", model.state(id) is ClusterState.Live)
        model.onBackground()
    }

    /** Ersetzen: lässt sich der Vermerk für den alten Cluster nicht schreiben und scheitert das Löschen seiner Schlüssel, gibt es einen Hinweis. */
    @Test
    fun replacementReportsUnsweepableOldKeys() = runTest {
        val env = TestEnv(this)
        val model = env.model()
        runCurrent()
        val id = addInvited(env, model, name = "Eingeladen")
        model.onForeground()
        runCurrent()
        env.agent.revoke(env.currentLeaf(id))
        runCurrent()
        env.caFetch = { _, _ -> linkCaDer() }
        model.add(inviteLink(name = "Neu"))
        val p = model.pending.value!!
        model.acknowledgeReplacement(p.id)
        model.setAddPush(false)
        env.marker.failAddFor = setOf(id) // Vermerk für den alten Cluster lässt sich nicht schreiben
        env.keys.failDeletesAfter = 0 // und das Löschen seiner Schlüssel scheitert
        model.confirmAdd()!!.join()
        assertEquals(AddProgress.Done, model.addProgress.value)
        assertEquals("nicht still: Rest ließe sich nie mehr fegen", Problem.STORE_WRITE, model.problem.value)
        model.onBackground()
    }
}
