package io.github.marcobockelbrink.kubepulse

import androidx.biometric.BiometricManager.Authenticators.BIOMETRIC_WEAK
import androidx.biometric.BiometricManager.Authenticators.DEVICE_CREDENTIAL
import androidx.biometric.BiometricPrompt
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import io.github.marcobockelbrink.kubepulse.model.LockReason

/**
 * BiometricPrompt mit Displaysperre als Ausweich. Im `onCreate` jeder (auch neu angelegten) Activity
 * anlegen: androidx liefert das Ergebnis einer laufenden Abfrage nach dem Neuanlegen an den neuen Callback.
 */
class BiometricPrompter(private val activity: FragmentActivity, onResult: (Boolean) -> Unit) : Prompter {
    private val prompt = BiometricPrompt(activity, ContextCompat.getMainExecutor(activity), object : BiometricPrompt.AuthenticationCallback() {
        override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) = onResult(true)
        override fun onAuthenticationError(errorCode: Int, errString: CharSequence) = onResult(false)
    })

    override fun show(reason: LockReason) {
        val info = BiometricPrompt.PromptInfo.Builder()
            .setTitle(activity.getString(if (reason == LockReason.UNLOCK) R.string.lock_reason else R.string.lock_disable_reason))
            .setAllowedAuthenticators(BIOMETRIC_WEAK or DEVICE_CREDENTIAL)
            .build()
        prompt.authenticate(info)
    }

    override fun cancel() = prompt.cancelAuthentication()
}
