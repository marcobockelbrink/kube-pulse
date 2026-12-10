package io.github.marcobockelbrink.kubepulse.security

import android.security.keystore.KeyPermanentlyInvalidatedException
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcException
import io.github.marcobockelbrink.kubepulse.core.watch.DeviceKeyLost
import org.junit.Assert.assertFalse
import org.junit.Assert.assertSame
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.io.IOException
import java.security.UnrecoverableKeyException

@RunWith(RobolectricTestRunner::class)
class DeviceKeyErrorsTest {
    @Test
    fun lostKeyBecomesDeviceKeyLost() {
        for (e in listOf(
            KeyPermanentlyInvalidatedException("x"),
            UnrecoverableKeyException("x"),
            DeviceKeyMissing(),
            IllegalStateException("wrapped", KeyPermanentlyInvalidatedException("x")),
        )) {
            val thrown = runCatching { mapDeviceKeyErrors<Unit> { throw e } }.exceptionOrNull()
            assertTrue("$e", thrown is DeviceKeyLost)
        }
    }

    @Test
    fun otherErrorsPassThroughUnchanged() {
        for (e in listOf(IOException("offline"), OidcException.Network(IOException("x")), OidcException.LoginRequired())) {
            val thrown = runCatching { mapDeviceKeyErrors<Unit> { throw e } }.exceptionOrNull()
            assertSame(e, thrown)
            assertFalse(isDeviceKeyGone(e))
        }
    }
}
