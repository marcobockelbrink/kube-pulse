package io.github.marcobockelbrink.kubepulse.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.only
import androidx.compose.foundation.layout.WindowInsetsSides
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.Text
import androidx.compose.material3.TextButton
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.saveable.listSaver
import androidx.compose.runtime.saveable.rememberSaveable
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.clearAndSetSemantics
import androidx.compose.ui.platform.LocalResources
import androidx.compose.ui.res.stringResource
import androidx.lifecycle.compose.collectAsStateWithLifecycle
import io.github.marcobockelbrink.kubepulse.BuildConfig
import io.github.marcobockelbrink.kubepulse.R
import io.github.marcobockelbrink.kubepulse.model.AddProgress
import io.github.marcobockelbrink.kubepulse.model.AppLock
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.LockReason
import io.github.marcobockelbrink.kubepulse.store.StoreStatus
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.util.UUID

/** Wo die App gerade ist (Übersicht unten im Stapel). */
sealed interface Route {
    data object Overview : Route
    data class Detail(val id: UUID) : Route
    data object Settings : Route
    data class ClusterSettings(val id: UUID) : Route

    companion object {
        fun encode(r: Route): String = when (r) {
            Overview -> "o"
            Settings -> "s"
            is Detail -> "d:${r.id}"
            is ClusterSettings -> "c:${r.id}"
        }

        fun decode(s: String): Route? = when {
            s == "o" -> Overview
            s == "s" -> Settings
            s.startsWith("d:") -> runCatching { Detail(UUID.fromString(s.substring(2))) }.getOrNull()
            s.startsWith("c:") -> runCatching { ClusterSettings(UUID.fromString(s.substring(2))) }.getOrNull()
            else -> null
        }

        val saver = listSaver<List<Route>, String>(
            save = { stack -> stack.map(::encode) },
            restore = { saved -> listOf<Route>(Overview) + saved.mapNotNull(::decode).filter { it != Overview } },
        )
    }
}

/**
 * Wurzel der Oberfläche: Übersicht/Begrüßung, Detail, Einstellungen, Hinzufügen; darüber Demo-Band,
 * Sperre, unlesbare Ablage und Fehlermeldungen. [lock] `null` = ohne App-Sperre (Vorschau, Tests).
 *
 * @param authenticate fragt nach Fingerabdruck, Gesicht oder Displaysperre (BiometricPrompt).
 * @param foreground Activity vorne und aktiv; sonst deckt der Sperrbildschirm den Inhalt ab.
 * @param onScanQr öffnet den Google Code Scanner; `null` = kein Scanner (Tests).
 */
@Composable
fun KubePulsRoot(
    model: AppModel,
    lock: AppLock? = null,
    authenticate: (suspend (LockReason) -> Boolean)? = null,
    onScanQr: (() -> Unit)? = null,
    scanFailed: Boolean = false,
    dark: Boolean? = null,
    debugStart: String? = null,
    foreground: Boolean = true,
) {
    KubePulsTheme(dark) {
        Box(Modifier.fillMaxSize().background(Kp.colors.background)) {
            // Außerhalb des Vordergrunds (wie iOS `phase != .active`) abgedeckt; der Inhalt bleibt darunter
            // erhalten (Navigation), ist aber für Bedienungshilfen unsichtbar.
            Box(if (foreground) Modifier.fillMaxSize() else Modifier.fillMaxSize().clearAndSetSemantics {}) {
                Content(model, lock, authenticate, onScanQr, scanFailed, debugStart)
            }
            if (!foreground) LockScreen(onUnlock = null)
        }
    }
}

@Composable
private fun Content(
    model: AppModel,
    lock: AppLock?,
    authenticate: (suspend (LockReason) -> Boolean)?,
    onScanQr: (() -> Unit)?,
    scanFailed: Boolean,
    debugStart: String?,
) {
    val rows by model.clusters.collectAsStateWithLifecycle()
    val overall by model.overall.collectAsStateWithLifecycle()
    val isDemo by model.isDemo.collectAsStateWithLifecycle()
    val storeStatus by model.storeStatus.collectAsStateWithLifecycle()
    val busy by model.busy.collectAsStateWithLifecycle()
    val problem by model.problem.collectAsStateWithLifecycle()
    val pending by model.pending.collectAsStateWithLifecycle()
    val addProgress by model.addProgress.collectAsStateWithLifecycle()
    val renewProgress by model.renewProgress.collectAsStateWithLifecycle()
    val tick by model.tickCount.collectAsStateWithLifecycle()
    val now = remember(tick, rows) { model.now() }

    // Sperre: bis der Schalter gelesen ist nichts zeigen; gesperrt nur außerhalb der Demo (wie iOS).
    if (lock != null) {
        val ready by lock.ready.collectAsStateWithLifecycle()
        val locked by lock.isLocked.collectAsStateWithLifecycle()
        if (!ready) return
        if (locked && !isDemo) {
            LockScreen(onUnlock = { authenticate?.let { lock.unlock(it) } })
            return
        }
    }

    var stack by rememberSaveable(stateSaver = Route.saver) { mutableStateOf(listOf<Route>(Route.Overview)) }
    var showAdd by rememberSaveable { mutableStateOf(false) }
    val scope = rememberCoroutineScope()
    var refreshing by remember { mutableStateOf(false) }
    fun refresh(ids: List<UUID>?) {
        if (refreshing) return
        refreshing = true
        scope.launch {
            try {
                model.refresh(ids).join()
            } finally {
                refreshing = false
            }
        }
    }

    // Demo an/aus oder ein neuer Link: frisch bei der Übersicht beginnen (wie iOS).
    LaunchedEffect(isDemo) { stack = listOf(Route.Overview) }
    LaunchedEffect(pending?.id) { if (pending != null) stack = listOf(Route.Overview) }
    // Nur Debug (Screenshots): Startbildschirm „settings“, „add“, „detail:<Name>“, „cluster:<Name>“.
    var debugDone by rememberSaveable { mutableStateOf(debugStart == null) }
    if (!debugDone && debugStart != null) {
        LaunchedEffect(debugStart, rows) {
            val byName = { name: String -> rows.firstOrNull { it.name == name }?.id }
            when {
                debugStart == "settings" -> stack = listOf(Route.Overview, Route.Settings)
                debugStart == "add" -> showAdd = true
                debugStart.startsWith("detail:") -> byName(debugStart.removePrefix("detail:"))?.let { stack = listOf(Route.Overview, Route.Detail(it)) } ?: return@LaunchedEffect
                debugStart.startsWith("cluster:") -> byName(debugStart.removePrefix("cluster:"))
                    ?.let { stack = listOf(Route.Overview, Route.Settings, Route.ClusterSettings(it)) } ?: return@LaunchedEffect
            }
            debugDone = true
        }
    }

    val addVisible = showAdd || pending != null || addProgress != null
    val top = stack.last()
    BackHandler(enabled = addVisible || stack.size > 1) {
        if (addVisible) {
            if (busy == null) {
                model.cancelAdd()
                showAdd = false
            }
        } else {
            stack = stack.dropLast(1)
        }
    }
    val startDemo = {
        showAdd = false
        model.startDemo()
    }
    val addOwn = {
        model.endDemo()
        showAdd = true
    }

    Column(Modifier.fillMaxSize()) {
        if (isDemo) DemoBanner(onAddOwn = addOwn, onEnd = { model.endDemo() })
        val insets = if (isDemo) WindowInsets.safeDrawing.only(WindowInsetsSides.Horizontal + WindowInsetsSides.Bottom) else WindowInsets.safeDrawing
        Box(Modifier.weight(1f).windowInsetsPadding(insets)) {
            when {
                storeStatus == StoreStatus.UNAVAILABLE && !isDemo ->
                    StoreUnavailableScreen(busy = busy != null, onRetry = { model.retryStore() }, onReset = { model.resetStore() })
                addVisible -> AddClusterScreen(model, onClose = { showAdd = false }, onScanQr = onScanQr, scanFailed = scanFailed)
                else -> Screen(
                    top = top,
                    rows = rows,
                    now = now,
                    model = model,
                    lock = lock,
                    authenticate = authenticate,
                    isDemo = isDemo,
                    busy = busy != null,
                    refreshing = refreshing,
                    onRefresh = ::refresh,
                    push = { stack = stack + it },
                    pop = { stack = stack.dropLast(1) },
                    onAdd = { if (isDemo) addOwn() else showAdd = true },
                    onStartDemo = startDemo,
                )
            }
            renewProgress?.let { rp ->
                if (top is Route.Detail && top.id == rp.id && !addVisible) {
                    SignInProgressOverlay(
                        title = stringResource(R.string.progress_renew_title),
                        progress = rp.step,
                        retry = {
                            model.clearRenewProgress()
                            model.signIn(rp.id)
                        },
                        cancel = { model.clearRenewProgress() },
                    )
                    LaunchedEffect(rp) {
                        if (rp.step == AddProgress.Done) {
                            delay(1200)
                            model.clearRenewProgress()
                        }
                    }
                }
            }
        }
    }

    problem?.let { p ->
        val res = LocalResources.current
        AlertDialog(
            onDismissRequest = { model.clearProblem() },
            title = { Text(stringResource(R.string.error_title)) },
            text = { Text(problemText(res, p)) },
            confirmButton = { TextButton(onClick = { model.clearProblem() }) { Text(stringResource(R.string.error_ok)) } },
        )
    }
}

@Composable
private fun Screen(
    top: Route,
    rows: List<ClusterRow>,
    now: java.time.Instant,
    model: AppModel,
    lock: AppLock?,
    authenticate: (suspend (LockReason) -> Boolean)?,
    isDemo: Boolean,
    busy: Boolean,
    refreshing: Boolean,
    onRefresh: (List<UUID>?) -> Unit,
    push: (Route) -> Unit,
    pop: () -> Unit,
    onAdd: () -> Unit,
    onStartDemo: () -> Unit,
) {
    when (top) {
        Route.Overview -> OverviewScreen(
            rows = rows,
            overall = model.overall.collectAsStateWithLifecycle().value,
            now = now,
            refreshing = refreshing,
            onRefresh = { onRefresh(null) },
            onOpen = { push(Route.Detail(it)) },
            onSettings = { push(Route.Settings) },
            onAdd = onAdd,
            onStartDemo = onStartDemo,
        )
        is Route.Detail -> {
            val row = rows.firstOrNull { it.id == top.id }
            if (row == null) {
                LaunchedEffect(top) { pop() } // entfernt oder Demo vorbei
            } else {
                ClusterDetail(
                    row = row,
                    now = now,
                    isDemo = isDemo,
                    busy = busy,
                    onBack = pop,
                    onRenew = { model.signIn(row.id) },
                    onRemove = { model.remove(row.id) },
                    refreshing = refreshing,
                    onRefresh = { onRefresh(listOf(row.id)) },
                )
            }
        }
        Route.Settings -> {
            val lockOption = lock?.let {
                LockOption(it.enabled.collectAsStateWithLifecycle().value, it.available.collectAsStateWithLifecycle().value)
            }
            SettingsScreen(
                rows = rows,
                isDemo = isDemo,
                lock = lockOption,
                versionLine = "Kube Puls ${BuildConfig.VERSION_NAME} (Build ${BuildConfig.VERSION_CODE})",
                onToggleLock = { on -> authenticate?.let { lock?.setEnabled(on, it) } },
                onOpenCluster = { push(Route.ClusterSettings(it)) },
                onStartDemo = onStartDemo,
                onBack = pop,
            )
        }
        is Route.ClusterSettings -> {
            val row = rows.firstOrNull { it.id == top.id }
            if (row == null) {
                LaunchedEffect(top) { pop() }
            } else {
                ClusterSettingsScreen(row, isDemo, busy, onBack = pop, onRemove = { model.remove(row.id) })
            }
        }
    }
}
