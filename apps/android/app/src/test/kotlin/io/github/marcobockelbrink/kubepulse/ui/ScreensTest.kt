package io.github.marcobockelbrink.kubepulse.ui

import android.app.Application
import android.content.Intent
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsOff
import androidx.compose.ui.test.assertIsOn
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.test.core.app.ApplicationProvider
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.model.AppLock
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.LockReason
import io.github.marcobockelbrink.kubepulse.model.LockSettings
import io.github.marcobockelbrink.kubepulse.model.ScreenLock
import io.github.marcobockelbrink.kubepulse.model.testConfig
import io.github.marcobockelbrink.kubepulse.model.PushState
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.model.FakeNotifications
import io.github.marcobockelbrink.kubepulse.model.FakeRelay
import io.github.marcobockelbrink.kubepulse.push.PushServices
import io.github.marcobockelbrink.kubepulse.agent.PushAvailability
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import kotlinx.coroutines.Dispatchers
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import java.time.Duration
import java.time.Instant

@RunWith(RobolectricTestRunner::class)
class ScreensTest {
    @get:Rule
    val compose = createComposeRule()

    private val app: Application = ApplicationProvider.getApplicationContext()
    private fun s(id: Int) = app.getString(id)
    private val ui = UiEnv()

    @After
    fun tearDown() = ui.close()

    @Test
    fun welcomeShowsAddAndDemo() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.overview_no_clusters)).assertExists()
        compose.onNodeWithText(s(R.string.overview_add_first)).assertExists()
        compose.onNodeWithText(s(R.string.demo_start)).assertExists()
    }

    @Test
    fun demoShowsBannerAndThreeClusters() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.demo_banner)).assertIsDisplayed()
        compose.onNodeWithText(s(R.string.demo_add_own)).assertExists()
        compose.onNodeWithText(s(R.string.demo_end)).assertExists()
        for (name in listOf("Produktion", "Staging", "docker-lab")) {
            compose.onNodeWithText(name, substring = false).assertExists()
        }

        compose.onNodeWithText(s(R.string.demo_end)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_banner)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.overview_no_clusters)).assertExists()
    }

    @Test
    fun settingsOffersDemoWhileClustersExist() {
        ui.seed(testConfig("Echt"))
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText("Echt").assertExists()

        compose.onNodeWithContentDescription(s(R.string.settings_title)).performClick()
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_banner)).assertExists()
        assertTrue(model.isDemo.value)
    }

    @Test
    fun detailShowsNotReadyNodesAndCrashingPods() {
        val model = ui.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.demo_start)).performScrollTo().performClick()
        compose.waitForIdle()

        // Produktion ist rot: worker-4 nicht bereit
        compose.onNodeWithText("Produktion").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.detail_nodes)).assertExists()
        compose.onNodeWithText("worker-4").assertExists()
        compose.onNodeWithText("KubeletNotReady").assertExists()
        compose.onNodeWithContentDescription(s(R.string.nav_back)).performClick()
        compose.waitForIdle()

        // Staging ist gelb: crashende Pods mit Namespace
        compose.onNodeWithText("Staging").performScrollTo().performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.detail_crashing_pods)).assertExists()
        compose.onNodeWithText("api-7f9c4d8b6-x2kqp").assertExists()
    }

    private fun row(state: ClusterState): ClusterRow {
        val now = Instant.now()
        val record = ClusterRecord(testConfig("Produktion"), now, now.plus(Duration.ofDays(30)), "alice", null)
        return ClusterRow(record, state, io.github.marcobockelbrink.kubepulse.core.light(state, now))
    }

    @Test
    fun updateRequiredExplainsAndOpensPlayStore() {
        val r = row(ClusterState.UpdateRequired(minAppLevel = 2))
        assertEquals(Light.GREY, r.light)
        compose.setContent {
            KubePulsTheme { ClusterDetail(r, Instant.now(), isDemo = false, busy = false, onBack = {}, onRenew = {}, onRemove = {}) }
        }
        compose.onNodeWithText(s(R.string.light_grey), substring = true).assertExists()
        compose.onNodeWithText(s(R.string.state_update_required), substring = true).assertExists()
        compose.onNodeWithText(s(R.string.note_update_required)).assertExists()

        compose.onNodeWithText(s(R.string.update_open_store)).performScrollTo().performClick()
        val started: Intent = shadowOf(app).nextStartedActivity
        assertEquals(Intent.ACTION_VIEW, started.action)
        assertEquals("market://details?id=io.github.marcobockelbrink.kubepulse", started.dataString)
    }

    @Test
    fun pushDefaultsPageChangesStoredDefaults() {
        val relay = FakeRelay()
        val push = PushServices(true, relay, { null }, { _, _, _ -> PushAvailability.Disabled }, FakeNotifications(allowed = true))
        val env = UiEnv(push = push)
        try {
            env.seed(testConfig("Echt"))
            val model = env.model()
            compose.setContent { KubePulsRoot(model) }
            compose.waitForIdle()
            compose.onNodeWithContentDescription(s(R.string.settings_title)).performClick()
            compose.waitForIdle()

            compose.onNodeWithText(s(R.string.settings_notifications)).performScrollTo().assertExists()
            compose.onNodeWithText(s(R.string.settings_push_defaults)).performScrollTo().performClick()
            compose.waitForIdle()
            compose.onNodeWithText(s(R.string.push_defaults_footer)).assertExists()
            compose.onNodeWithText(s(R.string.push_yellow)).performScrollTo().performClick()
            compose.waitForIdle()

            val expected = PushSwitches(red = true, yellow = true, green = false, details = false)
            assertEquals(expected, model.pushDefaults.value)
            val reread = ClusterRepository(SecureFile(env.file, env.sealer)) {}
            assertTrue(reread.open())
            assertEquals(expected, reread.pushDefaults())
            assertTrue("kein Relay-Aufruf", relay.calls.isEmpty())
        } finally {
            env.close()
        }
    }

    /** Bestätigung zeigt den Push-Schalter, vorbelegt aus der Voreinstellung; ohne Push im Build nicht. */
    @Test
    fun addScreenShowsPushSwitchWithDefault() {
        val push = PushServices(true, FakeRelay(), { null }, { _, _, _ -> PushAvailability.Disabled }, FakeNotifications(allowed = true))
        val env = UiEnv(push = push)
        try {
            val model = env.model()
            compose.waitForIdle()
            model.add(io.github.marcobockelbrink.kubepulse.model.validLink())
            compose.setContent { KubePulsTheme { AddClusterScreen(model, onClose = {}, onScanQr = null, scanFailed = false) } }
            compose.waitForIdle()

            compose.onNodeWithText(s(R.string.add_push_switch)).performScrollTo().assertIsOn()
            compose.onNodeWithText(s(R.string.add_push_defaults_note)).assertExists()
            compose.onNodeWithText(s(R.string.add_push_switch)).performClick()
            compose.waitForIdle()
            compose.onNodeWithText(s(R.string.add_push_switch)).assertIsOff()
            assertFalse(model.addPush.value)
        } finally {
            env.close()
        }
    }

    @Test
    fun addScreenHidesPushSwitchWithoutPushInBuild() {
        val push = PushServices(false, FakeRelay(), { null }, { _, _, _ -> PushAvailability.Disabled }, FakeNotifications(allowed = true))
        val env = UiEnv(push = push)
        try {
            val model = env.model()
            compose.waitForIdle()
            model.add(io.github.marcobockelbrink.kubepulse.model.validLink())
            compose.setContent { KubePulsTheme { AddClusterScreen(model, onClose = {}, onScanQr = null, scanFailed = false) } }
            compose.waitForIdle()
            compose.onNodeWithText(s(R.string.add_continue)).assertExists()
            compose.onNodeWithText(s(R.string.add_push_switch)).assertDoesNotExist()
        } finally {
            env.close()
        }
    }

    @Test
    fun disabledAndTooOldShowHint() {
        val r = row(ClusterState.NoConnection)
        var push by mutableStateOf<PushState>(PushState.Disabled)
        val changes = mutableListOf<PushSwitches>()
        compose.setContent {
            KubePulsTheme {
                ClusterSettingsScreen(r, isDemo = false, busy = false, push = push, onPushChange = { changes += it }, onBack = {}, onRemove = {})
            }
        }
        compose.onNodeWithText(s(R.string.push_title)).assertExists()
        compose.onNodeWithText(s(R.string.push_disabled_hint), substring = true).assertExists()
        compose.onNodeWithText(s(R.string.push_red)).assertDoesNotExist()

        push = PushState.AgentTooOld
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_agent_too_old_hint)).assertExists()
        compose.onNodeWithText(s(R.string.push_disabled_hint), substring = true).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.push_red)).assertDoesNotExist()

        // Push verfügbar: die vier Schalter statt des Hinweises.
        push = PushState.Ready
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.push_agent_too_old_hint)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.push_details)).assertExists()
        compose.onNodeWithText(s(R.string.push_red)).performScrollTo().performClick()
        assertEquals(listOf(PushSwitches(red = true, yellow = false, green = false, details = false)), changes)
    }

    @Test
    fun notificationTapOpensDetailAfterUnlock() {
        val record = ui.seed(testConfig("Echt"))
        val model = ui.model()
        val lock = AppLock(
            settings = object : LockSettings {
                override fun load() = true
                override fun save(enabled: Boolean) {}
            },
            screenLock = { ScreenLock.AVAILABLE },
            elapsedMillis = { 0L },
            scope = ui.scope,
            io = Dispatchers.Unconfined,
        )
        lock.onForeground()
        var open by mutableStateOf<java.util.UUID?>(record.id)
        compose.setContent {
            KubePulsRoot(model, lock = lock, authenticate = { true }, openCluster = open, onClusterOpened = { open = null })
        }
        compose.waitForIdle()
        // Gesperrt: erst die Sperre, kein Cluster-Inhalt.
        compose.onNodeWithText(s(R.string.lock_locked)).assertExists()
        compose.onNodeWithText(s(R.string.detail_signed_in_as), substring = true).assertDoesNotExist()

        compose.onNodeWithText(s(R.string.lock_unlock)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.lock_locked)).assertDoesNotExist()
        // Detail des Clusters (nur dort steht „Angemeldet als“), nicht die Übersicht.
        compose.onNodeWithText(s(R.string.detail_signed_in_as), substring = true).assertExists()
        compose.onNodeWithContentDescription(s(R.string.nav_back)).assertExists()
        assertEquals("Wunsch verbraucht", null, open)
    }

    @Test
    fun agentTooOldAsksForAgentUpdate() {
        val r = row(ClusterState.AgentTooOld)
        assertEquals(Light.GREY, r.light)
        compose.setContent {
            KubePulsTheme { ClusterDetail(r, Instant.now(), isDemo = false, busy = false, onBack = {}, onRenew = {}, onRemove = {}) }
        }
        compose.onNodeWithText(s(R.string.state_agent_too_old), substring = true).assertExists()
        compose.onNodeWithText(s(R.string.note_agent_too_old)).assertExists()
        // Die App ist aktuell genug: kein Store-Knopf
        compose.onNodeWithText(s(R.string.update_open_store)).assertDoesNotExist()
    }

    @Test
    fun storeUnavailableRetryReadsAgain() {
        val broken = UiEnv(BrokenSealer())
        broken.writeUnreadableStore(testConfig("Echt"))
        val model = broken.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.store_unavailable_title)).assertExists()
        compose.onNodeWithText("Echt").assertDoesNotExist()

        (broken.sealer as BrokenSealer).broken = false // z. B. Gerät inzwischen entsperrt
        compose.onNodeWithText(s(R.string.store_retry)).performClick()
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.store_unavailable_title)).assertDoesNotExist()
        compose.onNodeWithText("Echt").assertExists()
        assertEquals("nie gelöscht", 0, broken.wipes)
        broken.close()
    }

    @Test
    fun storeResetNeedsConfirmationAndWipes() {
        val broken = UiEnv(BrokenSealer())
        broken.writeUnreadableStore(testConfig("Echt"))
        val before = broken.file.readBytes()
        val model = broken.model()
        compose.setContent { KubePulsRoot(model) }
        compose.waitForIdle()

        // Abbrechen löscht nichts
        compose.onNodeWithText(s(R.string.store_reset)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.store_reset_confirm_text)).assertExists()
        compose.onNodeWithText(s(R.string.store_reset_cancel)).performClick()
        compose.waitForIdle()
        assertTrue(before.contentEquals(broken.file.readBytes()))
        assertEquals(0, broken.wipes)

        // Bestätigen: Datei und kp.*-Schlüssel weg, leere Ablage, Begrüßung
        compose.onNodeWithText(s(R.string.store_reset)).performClick()
        compose.waitForIdle()
        compose.onNodeWithText(s(R.string.store_reset_confirm)).performClick()
        compose.waitForIdle()

        assertTrue("Schlüssel gelöscht", broken.wipes >= 1)
        assertFalse("alter Inhalt weg", before.contentEquals(broken.file.readBytes()))
        assertTrue(model.clusters.value.isEmpty())
        compose.onNodeWithText(s(R.string.store_unavailable_title)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.overview_no_clusters)).assertExists()
        broken.close()
    }

    @Test
    fun lockCoversContentUntilUnlocked() {
        ui.seed(testConfig("Echt"))
        val model = ui.model()
        var asked = 0
        val lock = AppLock(
            settings = object : LockSettings {
                override fun load() = true
                override fun save(enabled: Boolean) {}
            },
            screenLock = { ScreenLock.AVAILABLE },
            elapsedMillis = { 0L },
            scope = ui.scope,
            io = Dispatchers.Unconfined,
        )
        compose.setContent {
            KubePulsRoot(model, lock = lock, authenticate = { reason ->
                asked++
                assertEquals(LockReason.UNLOCK, reason)
                true
            })
        }
        compose.waitForIdle()

        compose.onNodeWithText(s(R.string.lock_locked)).assertExists()
        compose.onNodeWithText("Echt").assertDoesNotExist()

        compose.onNodeWithText(s(R.string.lock_unlock)).performClick()
        compose.waitForIdle()
        assertTrue(asked >= 1)
        compose.onNodeWithText(s(R.string.lock_locked)).assertDoesNotExist()
        compose.onNodeWithText("Echt").assertExists()
    }

    /** Wie iOS `LockCover` (`phase != .active`): außerhalb des Vordergrunds nichts vom Inhalt, auch ohne Sperre. */
    @Test
    fun coverHidesContentOutsideForeground() {
        ui.seed(testConfig("Echt"))
        val model = ui.model()
        var foreground by mutableStateOf(false)
        compose.setContent { KubePulsRoot(model, foreground = foreground) }
        compose.waitForIdle()
        compose.onNodeWithText("Echt").assertDoesNotExist()
        compose.onNodeWithText("Kube Puls").assertExists()

        foreground = true
        compose.waitForIdle()
        compose.onNodeWithText("Echt").assertExists()
        compose.onNodeWithText("Kube Puls").assertDoesNotExist()
    }

    /** Einladung: Bestätigung mit Person, ohne Anmeldedienst; Knopf „Einladung einlösen“. */
    @Test
    fun inviteConfirmationShowsPersonAndRedeemButton() {
        val model = ui.model()
        compose.waitForIdle()
        model.add(io.github.marcobockelbrink.kubepulse.model.validLinkV3())
        compose.setContent { KubePulsTheme { AddClusterScreen(model, onClose = {}, onScanQr = null, scanFailed = false) } }
        compose.waitForIdle()
        compose.onNodeWithText(app.getString(R.string.invite_access_as, "anna")).assertExists()
        compose.onNodeWithText(s(R.string.add_invite_continue)).assertExists()
        compose.onNodeWithText(s(R.string.add_invite_continue_hint)).assertExists()
        compose.onNodeWithText(s(R.string.add_signs_in_at)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.add_continue)).assertDoesNotExist()
    }

    /** Cluster-Einstellungen eines eingeladenen Clusters: Zugang, Geräte-Kennung (8 Zeichen), Ablauf; keine Seriennummer. */
    @Test
    fun inviteSettingsShowAccessDeviceAndExpiry() {
        val cfg = io.github.marcobockelbrink.kubepulse.core.ClusterConfig(
            java.util.UUID.randomUUID(), "Eingeladen", "kp.example.com:9090", "kp.example.com:9443",
            io.github.marcobockelbrink.kubepulse.core.Access.Invite("anna", "0123456789abcdef0123456789abcdef"), byteArrayOf(1),
        )
        val now = Instant.now()
        val r = ClusterRow(ClusterRecord(cfg, now, now.plus(Duration.ofDays(30)), null, null), ClusterState.NoConnection, Light.GREY)
        val info = io.github.marcobockelbrink.kubepulse.model.ClusterSettingsInfo("anna", null, "01234567", now.plus(Duration.ofDays(30)), null)
        compose.setContent { KubePulsTheme { ClusterSettingsScreen(r, isDemo = false, busy = false, info = info, onBack = {}, onRemove = {}) } }
        compose.onNodeWithText(app.getString(R.string.cluster_via_invite, "anna")).assertExists()
        compose.onNodeWithText("01234567").assertExists()
        compose.onNodeWithText(s(R.string.cluster_certificate_expiry)).assertExists()
        compose.onNodeWithText(s(R.string.cluster_serial)).assertDoesNotExist()
        compose.onNodeWithText(s(R.string.cluster_issuer)).assertDoesNotExist()
    }
}
