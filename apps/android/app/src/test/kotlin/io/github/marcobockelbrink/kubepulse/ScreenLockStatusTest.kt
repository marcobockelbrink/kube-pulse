package io.github.marcobockelbrink.kubepulse

import android.app.Application
import android.app.KeyguardManager
import android.hardware.biometrics.BiometricManager
import androidx.test.core.app.ApplicationProvider
import io.github.marcobockelbrink.kubepulse.model.ScreenLock
import org.junit.Assert.assertEquals
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.Shadows.shadowOf
import org.robolectric.shadow.api.Shadow
import org.robolectric.shadows.ShadowBiometricManager

/** Nur eine sicher fehlende Displaysperre heißt „keine“; ein Fehlerstatus ist unklar (Sperre bleibt). */
@RunWith(RobolectricTestRunner::class)
class ScreenLockStatusTest {
    private val app: Application = ApplicationProvider.getApplicationContext()
    private val keyguard = shadowOf(app.getSystemService(KeyguardManager::class.java))
    private val biometric: ShadowBiometricManager = Shadow.extract(app.getSystemService(BiometricManager::class.java))

    @Test
    fun onlyAnInsecureDeviceHasNoScreenLock() {
        keyguard.setIsDeviceSecure(false)
        assertEquals(ScreenLock.NO_SCREEN_LOCK, KubePulsApplication.screenLock(app))
    }

    @Test
    fun errorStatusOnSecureDeviceIsUnknown() {
        keyguard.setIsDeviceSecure(true)
        biometric.setCanAuthenticate(false)
        assertEquals(ScreenLock.UNKNOWN, KubePulsApplication.screenLock(app))
    }

    @Test
    fun secureDeviceWithWorkingPromptIsAvailable() {
        keyguard.setIsDeviceSecure(true)
        biometric.setCanAuthenticate(true)
        biometric.setAuthenticatorType(BiometricManager.Authenticators.BIOMETRIC_WEAK or BiometricManager.Authenticators.DEVICE_CREDENTIAL)
        assertEquals(ScreenLock.AVAILABLE, KubePulsApplication.screenLock(app))
    }
}
