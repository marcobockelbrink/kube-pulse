package io.github.marcobockelbrink.kubepulse.model

import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Test

/** App-Sperre wie iOS (Face ID → BiometricPrompt): beim Öffnen und nach mehr als 5 min im Hintergrund. */
@OptIn(ExperimentalCoroutinesApi::class)
class AppLockTest {
    private class Settings(var enabled: Boolean = true) : LockSettings {
        var saves = 0
        override fun load() = enabled
        override fun save(enabled: Boolean) {
            saves++
            this.enabled = enabled
        }
    }

    private var now = 1_000_000L
    private var status: () -> ScreenLock = { ScreenLock.AVAILABLE }

    private fun kotlinx.coroutines.test.TestScope.lock(settings: Settings = Settings()) = AppLock(
        settings = settings,
        screenLock = { status() },
        elapsedMillis = { now },
        scope = backgroundScope,
        io = StandardTestDispatcher(testScheduler),
    ).also { runCurrent() }

    @Test
    fun locksOnStartWhenEnabled() = runTest {
        val l = lock()
        assertTrue(l.ready.value)
        assertTrue(l.isLocked.value)
    }

    @Test
    fun staysOpenWhenDisabledOrNoScreenLock() = runTest {
        assertFalse(lock(Settings(enabled = false)).isLocked.value)
        status = { ScreenLock.NO_SCREEN_LOCK } // sicher keine Displaysperre: nie aussperren (wie iOS ohne Code)
        assertFalse(lock().isLocked.value)
    }

    @Test
    fun unlockNeedsSuccessfulAuthentication() = runTest {
        val l = lock()
        l.unlock { false }.join()
        assertTrue(l.isLocked.value)
        l.unlock { reason -> assertEquals(LockReason.UNLOCK, reason); true }.join()
        assertFalse(l.isLocked.value)
    }

    @Test
    fun shortBackgroundKeepsUnlockedLongBackgroundLocks() = runTest {
        val l = lock()
        l.unlock { true }.join()

        l.onBackground()
        now += 4 * 60_000
        l.onForeground().join()
        assertFalse("unter 5 min", l.isLocked.value)

        l.onBackground()
        now += 5 * 60_000
        l.onForeground().join()
        assertTrue("ab 5 min", l.isLocked.value)
    }

    @Test
    fun earliestBackgroundCounts() = runTest {
        val l = lock()
        l.unlock { true }.join()
        l.onBackground()
        now += 3 * 60_000
        l.onBackground() // zweite Hintergrund-Meldung ohne Vordergrund dazwischen
        now += 3 * 60_000
        l.onForeground().join()
        assertTrue(l.isLocked.value)
    }

    @Test
    fun disablingNeedsAuthenticationEnablingNot() = runTest {
        val settings = Settings()
        val l = lock(settings)
        l.unlock { true }.join()

        l.setEnabled(false) { false }.join()
        assertTrue("abgelehnt: bleibt an", l.enabled.value)
        l.setEnabled(false) { reason -> assertEquals(LockReason.DISABLE, reason); true }.join()
        assertFalse(l.enabled.value)
        assertFalse(settings.enabled)

        l.setEnabled(true) { error("keine Abfrage beim Einschalten") }.join()
        assertTrue(l.enabled.value)
        assertTrue(settings.enabled)
        assertFalse("Einschalten sperrt nicht sofort", l.isLocked.value)
    }

    /** Wie iOS `sceneBecameActive`: nach der Karenzzeit gesperrt, bevor irgendetwas weiterläuft (kein Bild vom Inhalt). */
    @Test
    fun returnAfterGraceLocksSynchronously() = runTest {
        val l = lock()
        l.unlock { true }.join()
        l.onBackground()
        now += 5 * 60_000
        l.onForeground() // weder join noch runCurrent: kein Bild dazwischen
        assertTrue(l.isLocked.value)
    }

    /** Sicher keine Displaysperre mehr (im Hintergrund entfernt): nach der Prüfung offen, sonst käme niemand hinein. */
    @Test
    fun noScreenLockOpens() = runTest {
        val l = lock()
        l.unlock { true }.join()
        l.onBackground()
        now += 6 * 60_000
        status = { ScreenLock.NO_SCREEN_LOCK }
        l.onForeground()
        assertTrue("erst sperren", l.isLocked.value)
        runCurrent()
        assertFalse(l.isLocked.value)
        assertFalse(l.available.value)
    }

    /** Unklare Antwort (Hardware gerade weg, Fehlerstatus, Ausnahme): gesperrt bleibt gesperrt. */
    @Test
    fun unknownStatusKeepsLock() = runTest {
        for (answer in listOf<() -> ScreenLock>({ ScreenLock.UNKNOWN }, { throw IllegalStateException("biometric service down") })) {
            status = { ScreenLock.AVAILABLE }
            val l = lock()
            l.unlock { true }.join()
            l.onBackground()
            now += 6 * 60_000
            status = answer
            l.onForeground()
            runCurrent()
            assertTrue("nach der Karenzzeit gesperrt", l.isLocked.value)

            // Auch eine schon bestehende Sperre löst sich nicht (kurz weg, unklare Antwort).
            l.onBackground()
            now += 60_000
            l.onForeground()
            runCurrent()
            assertTrue("bestehende Sperre bleibt", l.isLocked.value)

            // Die Abfrage läuft wie sonst; erst ihr Erfolg entsperrt.
            l.unlock { false }.join()
            assertTrue(l.isLocked.value)
            l.unlock { true }.join()
            assertFalse(l.isLocked.value)
        }
    }

    /** Beim Start dieselbe Regel: unklar oder Ausnahme heißt gesperrt (sofern die Sperre an ist). */
    @Test
    fun startupUnknownDoesNotDisableLock() = runTest {
        status = { ScreenLock.UNKNOWN }
        val a = lock()
        assertTrue(a.ready.value)
        assertTrue(a.isLocked.value)
        status = { throw SecurityException("no access") }
        val b = lock()
        assertTrue(b.ready.value)
        assertTrue(b.isLocked.value)
    }
}
