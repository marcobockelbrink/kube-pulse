package io.github.marcobockelbrink.kubepulse

import android.content.Intent
import android.os.Build
import android.os.Bundle
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.biometric.BiometricManager.Authenticators.BIOMETRIC_WEAK
import androidx.biometric.BiometricManager.Authenticators.DEVICE_CREDENTIAL
import androidx.biometric.BiometricPrompt
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.core.content.ContextCompat
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import com.google.mlkit.vision.barcode.common.Barcode
import com.google.mlkit.vision.codescanner.GmsBarcodeScannerOptions
import com.google.mlkit.vision.codescanner.GmsBarcodeScanning
import io.github.marcobockelbrink.kubepulse.model.LockReason
import io.github.marcobockelbrink.kubepulse.ui.KubePulsRoot
import kotlinx.coroutines.CancellableContinuation
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import kotlin.coroutines.resume

/**
 * Einzige sichtbare Activity: Oberfläche, Einrichtungs-Links (`kubepulse://add?…`), QR-Scanner (Google Code
 * Scanner, ohne Kamera-Berechtigung) und die Abfrage der App-Sperre (BiometricPrompt mit Displaysperre).
 */
class MainActivity : FragmentActivity() {
    private val app get() = application as KubePulsApplication
    private var scanFailed by mutableStateOf(false)
    private var pendingAuth: CancellableContinuation<Boolean>? = null
    private lateinit var prompt: BiometricPrompt

    /** Für diese Sperre schon von selbst gefragt (sonst endlos nach einem Abbruch). */
    private var askedForThisLock = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        prompt = BiometricPrompt(this, ContextCompat.getMainExecutor(this), object : BiometricPrompt.AuthenticationCallback() {
            override fun onAuthenticationSucceeded(result: BiometricPrompt.AuthenticationResult) = finishAuth(true)
            override fun onAuthenticationError(errorCode: Int, errString: CharSequence) = finishAuth(false)
        })
        val model = app.model
        val lock = app.lock
        val debugStart = if (BuildConfig.DEBUG) debugLaunch(intent, savedInstanceState) else null
        setContent {
            KubePulsRoot(
                model = model,
                lock = lock,
                authenticate = ::authenticate,
                onScanQr = ::scanQr,
                scanFailed = scanFailed,
                debugStart = debugStart,
            )
        }
        if (savedInstanceState == null) handleLink(intent)

        // Gesperrt (beim Start oder nach der Karenzzeit): einmal von selbst fragen, sonst über den Knopf.
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.RESUMED) {
                combine(lock.ready, lock.isLocked, model.isDemo) { ready, locked, demo -> Triple(ready, locked, demo) }
                    .collect { (ready, locked, demo) ->
                        if (!locked) askedForThisLock = false
                        if (ready && locked && !demo && !askedForThisLock) {
                            askedForThisLock = true
                            lock.unlock(::authenticate)
                        }
                    }
            }
        }
        // Mit Sperre zeigt die App-Übersicht des Systems keinen Inhalt (wie iOS).
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            lifecycleScope.launch { lock.enabled.collect { setRecentsScreenshotEnabled(!it) } }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handleLink(intent)
    }

    /** Nur Einrichtungs-Links; den OIDC-Rücksprung nimmt die RedirectActivity an. */
    private fun handleLink(intent: Intent?) {
        val data = intent?.data ?: return
        if (data.scheme.equals("kubepulse", ignoreCase = true)) app.model.add(data.toString())
    }

    private fun scanQr() {
        scanFailed = false
        val options = GmsBarcodeScannerOptions.Builder().setBarcodeFormats(Barcode.FORMAT_QR_CODE).build()
        GmsBarcodeScanning.getClient(this, options).startScan()
            .addOnSuccessListener { code -> code.rawValue?.let { app.model.add(it) } }
            .addOnFailureListener { scanFailed = true }
    }

    private suspend fun authenticate(reason: LockReason): Boolean = suspendCancellableCoroutine { cont ->
        pendingAuth?.resume(false)
        pendingAuth = cont
        val info = BiometricPrompt.PromptInfo.Builder()
            .setTitle(getString(if (reason == LockReason.UNLOCK) R.string.lock_reason else R.string.lock_disable_reason))
            .setAllowedAuthenticators(BIOMETRIC_WEAK or DEVICE_CREDENTIAL)
            .build()
        prompt.authenticate(info)
        cont.invokeOnCancellation { prompt.cancelAuthentication() }
    }

    private fun finishAuth(ok: Boolean) {
        val c = pendingAuth ?: return
        pendingAuth = null
        if (c.isActive) c.resume(ok)
    }

    /** Nur Debug-Builds (wie iOS `-KPDemo`): Demo und Startbildschirm für Screenshots. */
    private fun debugLaunch(intent: Intent?, saved: Bundle?): String? {
        if (saved != null || intent == null) return null
        if (intent.getBooleanExtra("kp.demo", false)) app.model.startDemo()
        return intent.getStringExtra("kp.screen")
    }
}
