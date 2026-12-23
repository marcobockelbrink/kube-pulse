package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.agent.EnrolledChain
import io.github.marcobockelbrink.kubepulse.agent.PushAvailability
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.io.IOException
import java.time.Duration

/** Push je Cluster: Voreinstellung, Erlaubnis, Anmeldung beim Relay, Abmeldung, neues FCM-Token. */
@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class AppModelPushTest {
    private fun relayConfig(n: Int) = PushClusterConfig(
        relayUrl = "https://relay.example.org",
        clusterId = "%032x".format(n),
        subscribeKey = ByteArray(32) { n.toByte() },
        detailKey = ByteArray(32) { (n + 100).toByte() },
    )

    private val red = PushSwitches(red = true, yellow = false, green = false, details = false)
    private val off = PushSwitches(red = false, yellow = false, green = false, details = false)

    private fun TestScope.agentEnrolls(env: TestEnv) {
        env.enroll = { _, key ->
            key.signer.signDer(byteArrayOf(1))
            EnrolledChain(DeviceChains.chainFor(key.publicKey), env.clock.instant().plus(Duration.ofDays(30)))
        }
    }

    @Test
    fun newClusterGetsDefaults() = runTest {
        val env = TestEnv(this)
        env.login = { _, _ -> env.tokens(access = "fresh") }
        agentEnrolls(env)
        val cfg = relayConfig(1)
        env.pushAvailability = { PushAvailability.Available(cfg) }
        val model = env.model()
        runCurrent()

        model.add(validLink())
        model.confirmAdd()!!.join()
        runCurrent()
        assertEquals(AddProgress.Done, model.addProgress.value)
        assertTrue("fragt nach der Erlaubnis, weil Rot voreingestellt an ist", model.notificationRequest.value)

        env.notifications.allowed = true
        model.onNotificationPermission(true)
        runCurrent()

        val row = model.clusters.value.single()
        assertEquals(PushSwitches.DEFAULT_NEW, row.record.push)
        assertEquals(listOf(RelayCall("PUT", cfg.clusterId, TOKEN_A, PushSwitches.DEFAULT_NEW)), env.relay.calls)
        val stored = env.reopen()
        assertEquals(cfg, stored.pushConfig(row.id))
        assertEquals(PushSwitches.DEFAULT_NEW, stored.record(row.id)?.push)
    }

    @Test
    fun changedDefaultsApplyToNextNewCluster() = runTest {
        val env = TestEnv(this)
        env.login = { _, _ -> env.tokens(access = "fresh") }
        env.notifications.allowed = true
        agentEnrolls(env)
        val cfg = relayConfig(1)
        env.pushAvailability = { PushAvailability.Available(cfg) }
        val model = env.model()
        runCurrent()
        assertEquals("ab Werk: Rot an, Rest aus", PushSwitches.DEFAULT_NEW, model.pushDefaults.value)

        val changed = PushSwitches(red = true, yellow = true, green = false, details = true)
        model.setPushDefaults(changed)!!.join()
        runCurrent()
        assertTrue("Voreinstellung ändern meldet nichts beim Relay", env.relay.calls.isEmpty())
        assertEquals(changed, env.reopen().pushDefaults())

        model.add(validLink())
        model.confirmAdd()!!.join()
        runCurrent()

        val row = model.clusters.value.single()
        assertEquals(changed, row.record.push)
        assertEquals(listOf(RelayCall("PUT", cfg.clusterId, TOKEN_A, changed)), env.relay.calls)
        assertEquals(changed, env.reopen().record(row.id)?.push)
    }

    @Test
    fun turningOnAsksPermissionOnce() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        val b = testConfig("Staging")
        env.seed(a, push = relayConfig(1))
        env.seed(b, push = relayConfig(2))
        val model = env.model()
        runCurrent()

        val first = model.setPush(a.id, red)!!
        runCurrent()
        assertTrue(model.notificationRequest.value)
        env.notifications.allowed = true
        model.onNotificationPermission(true)
        first.join()
        assertFalse(model.notificationRequest.value)

        model.setPush(b.id, red)!!.join()
        model.setPush(a.id, red.copy(yellow = true))!!.join()

        assertEquals("nur beim ersten Einschalten gefragt", 1, env.notifications.asks)
        assertEquals(3, env.relay.calls.count { it.method == "PUT" })
        runCurrent()
        assertEquals(red.copy(yellow = true), model.clusters.value.first { it.id == a.id }.record.push)
        assertEquals(red, model.clusters.value.first { it.id == b.id }.record.push)
    }

    @Test
    fun permissionDeniedRevertsSwitch() = runTest {
        val env = TestEnv(this)
        val a = testConfig("Produktion")
        env.seed(a, push = relayConfig(1))
        val model = env.model()
        runCurrent()

        val job = model.setPush(a.id, red)!!
        runCurrent()
        assertTrue(model.notificationRequest.value)
        model.onNotificationPermission(false)
        job.join()
        runCurrent()

        assertEquals("Schalter bleibt aus", ClusterRow.PUSH_OFF, model.clusters.value.single().push)
        assertNull(env.reopen().record(a.id)?.push?.takeIf { it.anyOn })
        assertTrue("kein Relay-Aufruf", env.relay.calls.isEmpty())
        assertEquals(Problem.NOTIFICATIONS_OFF, model.problem.value)

        // Ein zweiter Versuch fragt nicht noch einmal (einmal gefragt), der Schalter bleibt aus.
        model.clearProblem()
        model.setPush(a.id, red)!!.join()
        runCurrent()
        assertFalse(model.notificationRequest.value)
        assertEquals(1, env.notifications.asks)
        assertEquals(ClusterRow.PUSH_OFF, model.clusters.value.single().push)
        assertTrue(env.relay.calls.isEmpty())
    }

    @Test
    fun switchesSubscribeWithFcmToken() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        val a = testConfig("Produktion")
        env.seed(a) // noch ohne Push-Zugang: wird beim Agenten abgerufen
        val cfg = relayConfig(1)
        env.pushAvailability = { PushAvailability.Available(cfg) }
        val model = env.model()
        runCurrent()

        val all = PushSwitches(red = true, yellow = false, green = true, details = true)
        model.setPush(a.id, all)!!.join()
        model.setPush(a.id, red)!!.join()

        assertEquals(
            listOf(RelayCall("PUT", cfg.clusterId, TOKEN_A, all), RelayCall("PUT", cfg.clusterId, TOKEN_A, red)),
            env.relay.calls,
        )
        val devices = env.relay.devices.toSet()
        assertEquals("eine Geräte-ID für alle Aufrufe", 1, devices.size)
        assertTrue(Regex("[0-9a-f]{32}").matches(devices.single()))
        runCurrent()
        assertEquals(red, model.clusters.value.single().record.push)
        val stored = env.reopen()
        assertEquals(cfg, stored.pushConfig(a.id))
        assertEquals(red, stored.record(a.id)?.push)
    }

    @Test
    fun allOffUnsubscribes() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        val a = testConfig("Produktion")
        val cfg = relayConfig(1)
        env.seed(a, push = cfg)
        val model = env.model()
        runCurrent()
        model.setPush(a.id, red)!!.join()

        model.setPush(a.id, off)!!.join()

        assertEquals(listOf("PUT", "DELETE"), env.relay.calls.map { it.method })
        assertEquals(cfg.clusterId, env.relay.calls.last().clusterId)
        runCurrent()
        assertFalse(model.clusters.value.single().push.anyOn)
        assertFalse(env.reopen().record(a.id)!!.push!!.anyOn)
    }

    @Test
    fun removeClusterUnsubscribesEvenOffline() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        val a = testConfig("Produktion")
        val cfg = relayConfig(1)
        env.seed(a, push = cfg)
        val model = env.model()
        runCurrent()
        model.setPush(a.id, red)!!.join()

        env.relay.failure = PushError.OFFLINE
        model.remove(a.id)!!.join()
        runCurrent()

        assertTrue("lokal sofort weg", model.clusters.value.isEmpty())
        val offline = env.reopen()
        assertTrue(offline.records().isEmpty())
        assertNull(offline.pushConfig(a.id))
        assertEquals("Abmeldung vorgemerkt", listOf(cfg), offline.pendingUnsubscribes().map { it.config })

        // Wieder online: beim nächsten Vordergrund nachgeholt.
        env.relay.failure = null
        env.relay.calls.clear()
        model.onForeground()
        runCurrent()

        assertEquals(listOf(RelayCall("DELETE", cfg.clusterId, null, null)), env.relay.calls)
        assertTrue(env.reopen().pendingUnsubscribes().isEmpty())
    }

    /** Antwort auf die Anmeldung ging verloren (der Relay kann sie gespeichert haben): Entfernen meldet trotzdem ab. */
    @Test
    fun lostSubscribeAnswerStillUnsubscribesOnRemove() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        val a = testConfig("Produktion")
        val cfg = relayConfig(1)
        env.seed(a, push = cfg)
        val model = env.model()
        runCurrent()
        env.relay.failure = PushError.OFFLINE // z. B. Lesezeitüberschreitung nach dem PUT
        model.setPush(a.id, red)!!.join()

        model.remove(a.id)!!.join()
        runCurrent()
        assertEquals("Abmeldung vorgemerkt", listOf(cfg), env.reopen().pendingUnsubscribes().map { it.config })

        env.relay.failure = null
        model.onForeground()
        runCurrent()
        assertEquals(listOf(RelayCall("DELETE", cfg.clusterId, null, null)), env.relay.calls)
        assertTrue(env.reopen().pendingUnsubscribes().isEmpty())
    }

    @Test
    fun allOffUnsubscribesWithoutConfirmedSubscription() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        val a = testConfig("Produktion")
        val cfg = relayConfig(1)
        env.seed(a, push = cfg)
        val model = env.model()
        runCurrent()
        env.relay.failure = PushError.OFFLINE
        model.setPush(a.id, red)!!.join()
        env.relay.failure = null

        model.setPush(a.id, off)!!.join()

        assertEquals("abgemeldet, obwohl nie bestätigt", listOf(RelayCall("DELETE", cfg.clusterId, null, null)), env.relay.calls)
        runCurrent()
        assertFalse(model.clusters.value.single().push.anyOn)
    }

    @Test
    fun newFcmTokenResubscribesAll() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        val a = testConfig("Produktion")
        val b = testConfig("Staging")
        val c = testConfig("Spielwiese")
        env.seed(a, push = relayConfig(1))
        env.seed(b, push = relayConfig(2))
        env.seed(c, push = relayConfig(3))
        val model = env.model()
        runCurrent()
        val yellow = off.copy(yellow = true, details = true)
        model.setPush(a.id, red)!!.join()
        model.setPush(b.id, yellow)!!.join()
        env.relay.calls.clear()

        env.fcmToken = TOKEN_B
        model.onNewFcmToken(TOKEN_B)
        runCurrent()

        assertEquals(
            setOf(
                RelayCall("PUT", relayConfig(1).clusterId, TOKEN_B, red),
                RelayCall("PUT", relayConfig(2).clusterId, TOKEN_B, yellow),
            ),
            env.relay.calls.toSet(),
        )
        assertEquals("Spielwiese hat keinen Push", 2, env.relay.calls.size)

        // Schon mit dem neuen Token angemeldet: der nächste Vordergrund meldet nichts erneut an.
        env.relay.calls.clear()
        model.onForeground()
        runCurrent()
        assertTrue(env.relay.calls.isEmpty())
    }

    /** Schalter auf der Bestätigung aus: kein FCM, kein Relay, keine Abfrage beim Agenten, keine Erlaubnis-Frage. */
    @Test
    fun addWithSwitchOffMakesNoPushContact() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        env.login = { _, _ -> env.tokens(access = "fresh") }
        agentEnrolls(env)
        env.pushAvailability = { PushAvailability.Available(relayConfig(1)) }
        val model = env.model()
        runCurrent()

        model.add(validLink())
        assertTrue("vorbelegt aus der Voreinstellung (Rot an)", model.addPush.value)
        model.setAddPush(false)
        model.confirmAdd()!!.join()
        runCurrent()

        assertEquals(AddProgress.Done, model.addProgress.value)
        assertEquals("kein FCM-Token geholt", 0, env.fcmCalls)
        assertTrue("kein Relay-Aufruf", env.relay.calls.isEmpty())
        assertEquals("kein GetPushConfig", 0, env.pushConfigCalls)
        assertFalse(model.notificationRequest.value)
        assertEquals(ClusterRow.PUSH_OFF, model.clusters.value.single().push)

        // Auch der nächste Vordergrund holt nichts nach.
        model.onForeground()
        runCurrent()
        assertEquals(0, env.fcmCalls)
        assertTrue(env.relay.calls.isEmpty())
        model.onBackground()
    }

    /** Schalter an: erst nach „Weiter“ Erlaubnis, Token, Anmeldung beim Relay mit der ganzen Voreinstellung. */
    @Test
    fun addWithSwitchOnAppliesDefaults() = runTest {
        val env = TestEnv(this)
        env.login = { _, _ -> env.tokens(access = "fresh") }
        agentEnrolls(env)
        val cfg = relayConfig(1)
        env.pushAvailability = { PushAvailability.Available(cfg) }
        val model = env.model()
        runCurrent()
        // Voreinstellung ganz aus: Schalter auf der Bestätigung aus.
        model.setPushDefaults(off)!!.join()
        model.add(validLink())
        runCurrent()
        assertFalse(model.addPush.value)
        model.cancelAdd()

        val defaults = PushSwitches(red = false, yellow = true, green = true, details = true)
        model.setPushDefaults(defaults)!!.join()
        model.add(validLink())
        runCurrent()
        assertTrue("an, weil ein Schalter der Voreinstellung an ist", model.addPush.value)
        assertEquals("vor der Bestätigung kein Kontakt", 0, env.fcmCalls + env.pushConfigCalls + env.relay.calls.size)
        assertFalse(model.notificationRequest.value)

        model.confirmAdd()!!.join()
        runCurrent()
        assertTrue("Erlaubnis-Abfrage (ab Android 13)", model.notificationRequest.value)
        assertEquals(0, env.fcmCalls)
        env.notifications.allowed = true
        model.onNotificationPermission(true)
        runCurrent()

        assertEquals("die ganze Voreinstellung", listOf(RelayCall("PUT", cfg.clusterId, TOKEN_A, defaults)), env.relay.calls)
        assertEquals(defaults, model.clusters.value.single().push)
    }

    /** GetPushConfig scheitert beim Hinzufügen: die Wahl bleibt gespeichert und wird nachgeholt. */
    @Test
    fun pushChoiceSurvivesFailedConfigFetch() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        env.login = { _, _ -> env.tokens(access = "fresh") }
        agentEnrolls(env)
        val cfg = relayConfig(1)
        env.pushAvailability = { throw IOException("agent offline") }
        val model = env.model()
        runCurrent()

        model.add(validLink())
        model.confirmAdd()!!.join()
        runCurrent()
        assertTrue("noch nichts beim Relay", env.relay.calls.isEmpty())
        val id = model.clusters.value.single().id
        assertEquals("Wahl gespeichert", PushSwitches.DEFAULT_NEW, env.reopen().wantedPush(id))

        // Cluster-Seite geöffnet, Agent noch offline: weiter nichts, die Wahl bleibt.
        model.loadPush(id)?.join()
        runCurrent()
        assertTrue(env.relay.calls.isEmpty())

        // Neustart der App (neues Modell, dieselbe Ablage), Agent wieder da: nächster Vordergrund holt es nach.
        env.pushAvailability = { PushAvailability.Available(cfg) }
        val restarted = env.model()
        runCurrent()
        restarted.onForeground()
        runCurrent()
        assertEquals(listOf(RelayCall("PUT", cfg.clusterId, TOKEN_A, PushSwitches.DEFAULT_NEW)), env.relay.calls)
        assertEquals(PushSwitches.DEFAULT_NEW, env.reopen().record(id)?.push)
        assertNull("erledigt", env.reopen().wantedPush(id))

        // Erledigt: ein weiterer Vordergrund meldet nicht noch einmal an.
        restarted.onBackground()
        restarted.onForeground()
        runCurrent()
        assertEquals(1, env.relay.calls.size)
        restarted.onBackground()
    }

    /** Entfernen, während GetPushConfig noch läuft: danach kein PUT für den entfernten Cluster. */
    @Test
    fun removeDuringPendingPushConfigMakesNoSubscribe() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        val a = testConfig("Produktion")
        env.seed(a) // noch ohne Push-Zugang
        val cfg = relayConfig(1)
        val answer = CompletableDeferred<PushAvailability>()
        env.pushAvailability = { answer.await() }
        val model = env.model()
        runCurrent()

        val switching = model.setPush(a.id, red)!!
        runCurrent()
        assertEquals("GetPushConfig läuft", 1, env.pushConfigCalls)
        model.remove(a.id)!!.join()
        runCurrent()

        answer.complete(PushAvailability.Available(cfg))
        switching.join()
        runCurrent()

        assertTrue("kein PUT: ${env.relay.calls}", env.relay.calls.none { it.method == "PUT" })
        val stored = env.reopen()
        assertTrue(stored.records().isEmpty())
        assertNull("kein Push-Zugang für den entfernten Cluster", stored.pushConfig(a.id))
    }

    /** Entfernen nimmt die angezeigte Benachrichtigung des Clusters weg (sie kann Details zeigen). */
    @Test
    fun removeCancelsClusterNotification() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        val a = testConfig("Produktion")
        val cfg = relayConfig(1)
        env.seed(a, push = cfg)
        val model = env.model()
        runCurrent()

        model.remove(a.id)!!.join()
        runCurrent()

        assertEquals(listOf(cfg.clusterId), env.notifications.cancelled)
    }

    /** Voreinstellung ganz aus, Schalter auf der Bestätigung trotzdem an: die Voreinstellung ab Werk (wie der Hinweis sagt). */
    @Test
    fun switchOnWithAllDefaultsOffUsesFactoryDefault() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        env.login = { _, _ -> env.tokens(access = "fresh") }
        agentEnrolls(env)
        val cfg = relayConfig(1)
        env.pushAvailability = { PushAvailability.Available(cfg) }
        val model = env.model()
        runCurrent()
        model.setPushDefaults(off)!!.join()

        model.add(validLink())
        assertFalse("vorbelegt aus", model.addPush.value)
        model.setAddPush(true)
        model.confirmAdd()!!.join()
        runCurrent()

        assertEquals(listOf(RelayCall("PUT", cfg.clusterId, TOKEN_A, PushSwitches.DEFAULT_NEW)), env.relay.calls)
        assertEquals(PushSwitches.DEFAULT_NEW, model.clusters.value.single().push)
    }

    /** Ohne Play-Dienste (nie ein FCM-Token): nach 3 Versuchen aufgeben, Wahl löschen, Hinweis zeigen. */
    @Test
    fun missingFcmTokenStopsRetryingAfterThreeAttempts() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        env.fcmToken = null
        env.login = { _, _ -> env.tokens(access = "fresh") }
        agentEnrolls(env)
        env.pushAvailability = { PushAvailability.Available(relayConfig(1)) }
        val model = env.model()
        runCurrent()

        model.add(validLink())
        model.confirmAdd()!!.join() // Versuch 1
        runCurrent()
        val id = model.clusters.value.single().id
        assertEquals(1, env.fcmCalls)
        assertEquals("noch still", null, model.problem.value)
        assertEquals(PushSwitches.DEFAULT_NEW, env.reopen().wantedPush(id))

        model.onForeground() // Versuch 2
        runCurrent()
        model.onBackground()
        assertEquals(null, model.problem.value)
        model.onForeground() // Versuch 3: aufgeben
        runCurrent()
        model.onBackground()

        assertEquals(3, env.fcmCalls)
        assertEquals(Problem.PUSH_UNAVAILABLE, model.problem.value)
        assertNull("Wahl gelöscht", env.reopen().wantedPush(id))
        model.onForeground() // kein weiterer Versuch
        runCurrent()
        model.onBackground()
        assertEquals(3, env.fcmCalls)
        assertTrue(env.relay.calls.isEmpty())
    }

    /** Benachrichtigungen im System aus und keine Abfrage mehr möglich: Hinweis wie bei setPush. */
    @Test
    fun blockedNotificationsOnAddShowHint() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = false
        env.notifications.asks = 1 // schon einmal gefragt: keine Abfrage mehr
        env.login = { _, _ -> env.tokens(access = "fresh") }
        agentEnrolls(env)
        env.pushAvailability = { PushAvailability.Available(relayConfig(1)) }
        val model = env.model()
        runCurrent()

        model.add(validLink())
        model.confirmAdd()!!.join()
        runCurrent()

        assertFalse(model.notificationRequest.value)
        assertEquals(Problem.NOTIFICATIONS_OFF, model.problem.value)
        assertTrue(env.relay.calls.isEmpty())
        assertEquals(ClusterRow.PUSH_OFF, model.clusters.value.single().push)
    }

    /** Prozess-Tod während der Anmeldung im Browser: die bestätigte Push-Wahl gilt nach dem Fortsetzen. */
    @Test
    fun resumeAfterProcessDeathAppliesStoredPushChoice() = runTest {
        val env = TestEnv(this)
        env.notifications.allowed = true
        agentEnrolls(env)
        val cfg = relayConfig(1)
        env.pushAvailability = { PushAvailability.Available(cfg) }
        val hanging = CompletableDeferred<Nothing>()
        env.login = { _, _ -> hanging.await() } // Browser vorne, dann stirbt der Prozess
        val dying = env.model()
        runCurrent()
        dying.setPushDefaults(PushSwitches(red = true, yellow = true, green = false, details = false))!!.join()
        dying.add(validLink())
        val config = dying.pending.value!!.config
        assertTrue(dying.addPush.value)
        dying.confirmAdd()
        runCurrent()
        assertTrue("vor der Anmeldung kein Push-Kontakt", env.relay.calls.isEmpty() && env.fcmCalls == 0)

        env.login = { _, _ -> env.tokens(access = "after-restart") }
        val fresh = env.model()
        runCurrent()
        fresh.resumeLogin(config).join()
        runCurrent()

        assertEquals(AddProgress.Done, fresh.addProgress.value)
        val chosen = PushSwitches(red = true, yellow = true, green = false, details = false)
        assertEquals(listOf(RelayCall("PUT", cfg.clusterId, TOKEN_A, chosen)), env.relay.calls)
        assertEquals(chosen, env.reopen().record(config.id)?.push)
    }
}
