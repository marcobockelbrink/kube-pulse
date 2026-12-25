package io.github.marcobockelbrink.kubepulse

import android.content.Intent
import android.os.Build
import android.os.Bundle
import android.view.WindowManager
import androidx.activity.compose.setContent
import androidx.activity.enableEdgeToEdge
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.fragment.app.FragmentActivity
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import androidx.lifecycle.lifecycleScope
import androidx.lifecycle.repeatOnLifecycle
import com.google.mlkit.vision.barcode.common.Barcode
import com.google.mlkit.vision.codescanner.GmsBarcodeScannerOptions
import com.google.mlkit.vision.codescanner.GmsBarcodeScanning
import io.github.marcobockelbrink.kubepulse.core.demo.DemoPreview
import io.github.marcobockelbrink.kubepulse.model.LockReason
import io.github.marcobockelbrink.kubepulse.push.PushNotifications
import io.github.marcobockelbrink.kubepulse.ui.Kp
import io.github.marcobockelbrink.kubepulse.ui.KubePulsRoot
import io.github.marcobockelbrink.kubepulse.ui.KubePulsTheme
import io.github.marcobockelbrink.kubepulse.ui.windowPrivacy
import io.github.marcobockelbrink.kubepulse.watch.WatchHost
import io.github.marcobockelbrink.kubepulse.watch.uuidOrNull
import kotlinx.coroutines.CancellableContinuation
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.filterNotNull
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.flatMapLatest
import kotlinx.coroutines.flow.flowOf
import kotlinx.coroutines.launch
import kotlinx.coroutines.suspendCancellableCoroutine
import java.util.UUID
import kotlin.coroutines.resume

/**
 * Einrichtungs-Link aus den Startdaten, oder `null`. Ein Start aus der Liste der letzten Apps
 * (`FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY`) bringt den alten Intent wieder mit, bei einer Einladung samt Einmal-Code:
 * der zählt nie (für alle Link-Versionen).
 */
internal fun setupLinkToHandle(data: String?, flags: Int): String? {
    if (flags and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY != 0) return null
    return data?.takeIf(ADD_LINK::containsMatchIn)
}

private val ADD_LINK = Regex("^kubepulse://add(?![a-z0-9._-])", RegexOption.IGNORE_CASE)

/**
 * Cluster aus einem Link `kubepulse://cluster/<uuid>` („Auf dem Handy zeigen“ an der Uhr), oder `null`. Jede App und jede
 * Webseite kann ihn aufrufen: Er öffnet höchstens die Seite eines bekannten Clusters, hinter der Sperre.
 */
internal fun clusterLinkToOpen(data: String?, flags: Int): UUID? {
    if (data == null || flags and Intent.FLAG_ACTIVITY_LAUNCHED_FROM_HISTORY != 0) return null
    return CLUSTER_LINK.matchEntire(data)?.let { uuidOrNull(it.groupValues[1]) }
}

private val CLUSTER_LINK = Regex("kubepulse://cluster/([0-9a-f-]{36})", RegexOption.IGNORE_CASE)

/**
 * Einzige sichtbare Activity: Oberfläche, Einrichtungs-Links (`kubepulse://add?…`), QR-Scanner (Google Code
 * Scanner, ohne Kamera-Berechtigung) und die Abfrage der App-Sperre (BiometricPrompt mit Displaysperre).
 */
@OptIn(ExperimentalCoroutinesApi::class)
class MainActivity : FragmentActivity() {
    private val graph get() = application as AppGraph
    private var scanFailed by mutableStateOf(false)

    /** Aus einer Benachrichtigung oder einem Link: dieses Cluster-Detail öffnen (nach der Sperre). */
    private var openCluster by mutableStateOf<UUID?>(null)
    private lateinit var prompter: Prompter

    /** Für diese Sperre schon von selbst gefragt (sonst endlos nach einem Abbruch). */
    private var askedForThisLock = false

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        enableEdgeToEdge()
        prompter = graph.prompter(this, ::finishAuth)
        val lock = graph.lock
        val debugStart = if (BuildConfig.DEBUG) debugLaunch(intent, savedInstanceState) else null
        setContent {
            val model by graph.model.collectAsStateWithLifecycle()
            val state by lifecycle.currentStateFlow.collectAsStateWithLifecycle()
            val m = model
            if (m == null) {
                // Modell wird noch abseits von Main gebaut: nur der Hintergrund.
                KubePulsTheme { Box(Modifier.fillMaxSize().background(Kp.colors.background)) }
            } else {
                KubePulsRoot(
                    model = m,
                    lock = lock,
                    authenticate = ::authenticate,
                    onScanQr = ::scanQr,
                    scanFailed = scanFailed,
                    debugStart = debugStart,
                    foreground = state.isAtLeast(Lifecycle.State.RESUMED),
                    openCluster = openCluster,
                    onClusterOpened = { openCluster = null },
                    watch = (graph as? WatchHost)?.watchFeed(),
                )
            }
        }
        if (savedInstanceState == null) {
            handleLink(intent)
            handleNotification(intent)
        }

        // Gesperrt (beim Start oder nach der Karenzzeit): einmal von selbst fragen, sonst über den Knopf.
        lifecycleScope.launch {
            repeatOnLifecycle(Lifecycle.State.RESUMED) {
                graph.model.filterNotNull()
                    .flatMapLatest { model -> combine(lock.ready, lock.isLocked, model.isDemo) { r, l, d -> Triple(r, l, d) } }
                    .collect { (ready, locked, demo) ->
                        if (!locked) askedForThisLock = false
                        if (ready && locked && !demo && !askedForThisLock) {
                            askedForThisLock = true
                            lock.unlock(::authenticate)
                        }
                    }
            }
        }
        // Datenschutz in der App-Übersicht und bei Bildschirmfotos (wie iOS: nie Cluster-Inhalt im Umschalter).
        lifecycleScope.launch {
            graph.model.flatMapLatest { it?.isDemo ?: flowOf(false) }.collect { demo ->
                val p = windowPrivacy(Build.VERSION.SDK_INT, demo)
                if (p.secureFlag) window.addFlags(WindowManager.LayoutParams.FLAG_SECURE) else window.clearFlags(WindowManager.LayoutParams.FLAG_SECURE)
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) setRecentsScreenshotEnabled(p.recentsScreenshots)
            }
        }
    }

    override fun onNewIntent(intent: Intent) {
        super.onNewIntent(intent)
        handleLink(intent)
        handleNotification(intent)
    }

    /** Tipp auf eine Benachrichtigung: nur eine gültige Cluster-ID; geöffnet wird erst nach der Sperre. */
    private fun handleNotification(intent: Intent?) {
        val raw = intent?.getStringExtra(PushNotifications.EXTRA_CLUSTER) ?: return
        openCluster = runCatching { UUID.fromString(raw) }.getOrNull()
    }

    /**
     * Einrichtungs-Links und Links zu einem Cluster; den OIDC-Rücksprung nimmt die RedirectActivity an. Danach verliert der gehaltene Intent
     * die Daten, damit ein Neuaufbau der Activity den Link (bei Einladungen mit Einmal-Code) nicht erneut liefert.
     */
    private fun handleLink(intent: Intent?) {
        if (intent == null) return
        val link = setupLinkToHandle(intent.data?.toString(), intent.flags)
        val cluster = clusterLinkToOpen(intent.data?.toString(), intent.flags)
        if (intent.data != null) setIntent(Intent(intent).setData(null))
        if (cluster != null) {
            // Unbekannt: nichts tun, auch eine laufende Demo nicht beenden.
            lifecycleScope.launch { if (graph.model.filterNotNull().first().knows(cluster)) openCluster = cluster }
        }
        link ?: return
        lifecycleScope.launch { graph.model.filterNotNull().first().add(link) }
    }

    private fun scanQr() {
        scanFailed = false
        val options = GmsBarcodeScannerOptions.Builder().setBarcodeFormats(Barcode.FORMAT_QR_CODE).build()
        GmsBarcodeScanning.getClient(this, options).startScan()
            .addOnSuccessListener { code -> code.rawValue?.let { raw -> graph.model.value?.add(raw) } }
            .addOnFailureListener { scanFailed = true }
    }

    override fun onDestroy() {
        // Endgültig weg (nicht nur gedreht): offene Abfrage beenden, sonst hängt die Sperre in `asking`.
        if (!isChangingConfigurations) finishAuth(false)
        super.onDestroy()
    }

    private suspend fun authenticate(reason: LockReason): Boolean = suspendCancellableCoroutine { cont ->
        pendingAuth?.resume(false)
        pendingAuth = cont
        prompter.show(reason)
        val shownBy = prompter
        cont.invokeOnCancellation { shownBy.cancel() }
    }

    private fun finishAuth(ok: Boolean) {
        val c = pendingAuth ?: return
        pendingAuth = null
        if (c.isActive) c.resume(ok)
    }

    private companion object {
        /**
         * Wartende Abfrage für den ganzen Prozess, nicht je Activity: Nach Drehen oder Dunkelmodus-Wechsel
         * liefert androidx das Ergebnis an den Callback der neuen Activity, die sie hier wiederfindet.
         * Nur auf dem Main-Thread benutzt.
         */
        var pendingAuth: CancellableContinuation<Boolean>? = null
    }

    /** Nur Debug-Builds (wie iOS `-KPDemo`): Demo und Startbildschirm für Screenshots. */
    private fun debugLaunch(intent: Intent?, saved: Bundle?): String? {
        if (saved != null || intent == null) return null
        if (intent.getBooleanExtra("kp.demo", false)) {
            // `kp.preview`: fester Zustand für Bildschirmfotos, z. B. „updating“ oder „updating-sleeping“ (Plattform-Update).
            val preview = when (intent.getStringExtra("kp.preview")) {
                "updating" -> DemoPreview.UPDATING
                "updating-sleeping" -> DemoPreview.UPDATING_WITH_SLEEPING
                else -> null
            }
            lifecycleScope.launch { graph.model.filterNotNull().first().startDemo(preview) }
        }
        return intent.getStringExtra("kp.screen")
    }
}
