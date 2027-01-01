package io.github.marcobockelbrink.kubepulse.ui

import android.Manifest
import android.content.Context
import android.content.Intent
import android.os.Build
import android.provider.Settings
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.ui.platform.LocalContext
import androidx.lifecycle.compose.LifecycleResumeEffect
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
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.model.AddProgress
import io.github.marcobockelbrink.kubepulse.model.AppLock
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.LockReason
import io.github.marcobockelbrink.kubepulse.store.StoreStatus
import io.github.marcobockelbrink.kubepulse.watch.WatchFeed
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import java.util.UUID

/** Wo die App gerade ist (Übersicht unten im Stapel). */
sealed interface Route {
    data object Overview : Route
    data class Detail(val id: UUID) : Route
    data object Settings : Route
    data class ClusterSettings(val id: UUID) : Route
    data object PushDefaults : Route

    /** Verlauf aller Cluster ([id] `null`) oder eines Clusters. */
    data class History(val id: UUID?) : Route

    /** Seite „Uhr“ (nur mit einer Uhr, auf der unsere Uhr-App ist). */
    data object Watch : Route

    companion object {
        fun encode(r: Route): String = when (r) {
            Overview -> "o"
            Settings -> "s"
            is Detail -> "d:${r.id}"
            is ClusterSettings -> "c:${r.id}"
            PushDefaults -> "p"
            Watch -> "w"
            is History -> if (r.id == null) "h" else "h:${r.id}"
        }

        fun decode(s: String): Route? = when {
            s == "o" -> Overview
            s == "s" -> Settings
            s == "p" -> PushDefaults
            s == "w" -> Watch
            s == "h" -> History(null)
            s.startsWith("h:") -> runCatching { History(UUID.fromString(s.substring(2))) }.getOrNull()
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
    openCluster: UUID? = null,
    onClusterOpened: () -> Unit = {},
    watch: WatchFeed? = null,
) {
    KubePulsTheme(dark) {
        Box(Modifier.fillMaxSize().background(Kp.colors.background)) {
            // Außerhalb des Vordergrunds (wie iOS `phase != .active`) abgedeckt; der Inhalt bleibt darunter
            // erhalten (Navigation), ist aber für Bedienungshilfen unsichtbar.
            Box(if (foreground) Modifier.fillMaxSize() else Modifier.fillMaxSize().clearAndSetSemantics {}) {
                Content(model, lock, authenticate, onScanQr, scanFailed, debugStart, openCluster, onClusterOpened, watch)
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
    openCluster: UUID?,
    onClusterOpened: () -> Unit,
    watch: WatchFeed?,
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
    val events by model.events.collectAsStateWithLifecycle()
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
    // Gemerkt über das Neuanlegen hinweg: Drehen startet den Effekt neu, ist aber kein Wechsel.
    var stackIsDemo by rememberSaveable { mutableStateOf(isDemo) }
    LaunchedEffect(isDemo) {
        if (stackIsDemo != isDemo) {
            stackIsDemo = isDemo
            stack = listOf(Route.Overview)
        }
    }
    LaunchedEffect(pending?.id) { if (pending != null) stack = listOf(Route.Overview) }
    // Nur Debug (Screenshots): Startbildschirm „settings“, „history“, „add“, „detail:<Name>“, „cluster:<Name>“.
    var debugDone by rememberSaveable { mutableStateOf(debugStart == null) }
    if (!debugDone && debugStart != null) {
        LaunchedEffect(debugStart, rows) {
            val byName = { name: String -> rows.firstOrNull { it.name == name }?.id }
            when {
                debugStart == "settings" -> stack = listOf(Route.Overview, Route.Settings)
                debugStart == "history" -> stack = listOf(Route.Overview, Route.History(null))
                debugStart == "add" -> showAdd = true
                debugStart.startsWith("detail:") -> byName(debugStart.removePrefix("detail:"))?.let { stack = listOf(Route.Overview, Route.Detail(it)) } ?: return@LaunchedEffect
                debugStart.startsWith("cluster:") -> byName(debugStart.removePrefix("cluster:"))
                    ?.let { stack = listOf(Route.Overview, Route.Settings, Route.ClusterSettings(it)) } ?: return@LaunchedEffect
            }
            debugDone = true
        }
    }

    // Tipp auf eine Benachrichtigung: Detail des Clusters (erst nach der Sperre, die oben zuerst kommt).
    LaunchedEffect(openCluster, rows, isDemo) {
        val id = openCluster ?: return@LaunchedEffect
        if (isDemo) {
            model.endDemo() // die Meldung gilt einem echten Cluster
            return@LaunchedEffect
        }
        if (rows.any { it.id == id }) {
            showAdd = false
            stack = listOf(Route.Overview, Route.Detail(id))
            onClusterOpened()
        }
    }
    // Nicht (mehr) vorhanden, z. B. inzwischen entfernt: nach kurzer Zeit verwerfen und bei der Übersicht
    // bleiben. Die Frist läuft erst nach dem Entsperren (vorher kommt Content gar nicht hierher) und deckt das
    // Laden der Liste beim Kaltstart ab.
    LaunchedEffect(openCluster) {
        if (openCluster == null) return@LaunchedEffect
        delay(OPEN_CLUSTER_TIMEOUT_MS)
        onClusterOpened()
    }

    // Benachrichtigungs-Erlaubnis (ab Android 13), wenn das Modell darum bittet; nur einmal je Bitte zeigen,
    // auch wenn die Activity währenddessen neu angelegt wird.
    val askNotifications by model.notificationRequest.collectAsStateWithLifecycle()
    var asked by rememberSaveable { mutableStateOf(false) }
    val permission = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        asked = false
        model.onNotificationPermission(granted)
    }
    LaunchedEffect(askNotifications) {
        if (!askNotifications) {
            asked = false
        } else if (!asked && Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            asked = true
            permission.launch(Manifest.permission.POST_NOTIFICATIONS)
        } else if (Build.VERSION.SDK_INT < Build.VERSION_CODES.TIRAMISU) {
            model.onNotificationPermission(false)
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
                    events = events,
                    now = now,
                    model = model,
                    watch = watch,
                    lock = lock,
                    authenticate = authenticate,
                    isDemo = isDemo,
                    busy = busy != null,
                    refreshing = refreshing,
                    onRefresh = ::refresh,
                    push = { stack = stack + it },
                    // Eine Seite schließt nur sich selbst: Endet die Demo auf einer Cluster-Seite, ist der Stapel schon neu
                    // gesetzt (Übersicht oder der Cluster einer Mitteilung), wenn die alte Seite sich noch schließen will.
                    pop = { if (stack.size > 1 && stack.last() == top) stack = stack.dropLast(1) },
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
    events: List<LogEntry>,
    now: java.time.Instant,
    model: AppModel,
    watch: WatchFeed?,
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
            isDemo = isDemo,
            events = events,
            onHistory = { push(Route.History(null)) },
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
                    needsNewInvitation = model.needsNewInvitation(row.id),
                    onScanNewInvitation = onAdd,
                    refreshing = refreshing,
                    onRefresh = { onRefresh(listOf(row.id)) },
                    events = remember(events, row.id) { events.filter { it.clusterId == row.id } },
                    onShowAllEvents = { push(Route.History(row.id)) },
                )
            }
        }
        is Route.History -> EventLogScreen(
            entries = events,
            names = remember(rows) { rows.associate { it.id to it.name } },
            only = top.id,
            now = now,
            timeStyle = rememberTimeStyle(),
            onBack = pop,
        )
        Route.Settings -> {
            val lockOption = lock?.let {
                LockOption(it.enabled.collectAsStateWithLifecycle().value, it.available.collectAsStateWithLifecycle().value)
            }
            SettingsScreen(
                rows = rows,
                isDemo = isDemo,
                lock = lockOption,
                versionLine = "Kube Pulse ${BuildConfig.VERSION_NAME} (Build ${BuildConfig.VERSION_CODE})",
                onToggleLock = { on -> authenticate?.let { lock?.setEnabled(on, it) } },
                onOpenCluster = { push(Route.ClusterSettings(it)) },
                pushStates = model.pushStates.collectAsStateWithLifecycle().value,
                pushDefaults = model.pushDefaults.collectAsStateWithLifecycle().value.takeIf { !isDemo && model.pushInBuild },
                onOpenPushDefaults = { push(Route.PushDefaults) },
                onOpenWatch = { push(Route.Watch) }.takeIf { !isDemo && watch?.settings?.collectAsStateWithLifecycle()?.value?.installed == true },
                onStartDemo = onStartDemo,
                onBack = pop,
            )
        }
        is Route.ClusterSettings -> {
            val row = rows.firstOrNull { it.id == top.id }
            if (row == null) {
                LaunchedEffect(top) { pop() }
            } else {
                val pushStates by model.pushStates.collectAsStateWithLifecycle()
                val pushBusy by model.pushBusy.collectAsStateWithLifecycle()
                val settingsStates by model.settingsStates.collectAsStateWithLifecycle()
                val context = LocalContext.current
                // Bei jedem Öffnen und Zurückkommen: Push-Zugang beim Agenten prüfen, Systemschalter lesen.
                var blocked by remember { mutableStateOf(false) }
                var renameError by remember { mutableStateOf<io.github.marcobockelbrink.kubepulse.core.ClusterRenameException?>(null) }
                LifecycleResumeEffect(row.id) {
                    model.loadPush(row.id)
                    model.loadSettings(row.id)
                    model.refreshRelayState(row.id, force = true) // Schlafzeit, wie sie jetzt beim Relay steht
                    blocked = !isDemo && !model.notificationsAllowed()
                    onPauseOrDispose {}
                }
                ClusterSettingsScreen(
                    row = row,
                    isDemo = isDemo,
                    busy = busy,
                    push = pushStates[row.id],
                    pushBusy = row.id in pushBusy,
                    notificationsBlocked = blocked,
                    renameError = renameError,
                    onRename = { name ->
                        var ok = true
                        model.rename(row.id, name) { e -> renameError = e; ok = false }
                        ok
                    },
                    onClearRenameError = { renameError = null },
                    validateName = { name ->
                        try {
                            io.github.marcobockelbrink.kubepulse.core.ClusterRename.validate(name, rows.map { it.record.config }, row.id)
                            null
                        } catch (e: io.github.marcobockelbrink.kubepulse.core.ClusterRenameException) {
                            e
                        }
                    },
                    onRestoreOriginalName = {
                        var ok = true
                        model.restoreOriginalName(row.id) { e -> renameError = e; ok = false }
                        ok
                    },
                    nodeSettings = settingsStates[row.id],
                    onSaveNodeSettings = { model.saveSettings(row.id, it) },
                    onPushChange = { model.setPush(row.id, it) },
                    onSleepChange = { model.setSleep(row.id, it) },
                    onRetryPush = { model.loadPush(row.id) },
                    onOpenNotificationSettings = { openNotificationSettings(context) },
                    onBack = pop,
                    onRemove = { model.remove(row.id) },
                )
            }
        }
        Route.Watch -> {
            val settings = watch?.settings?.collectAsStateWithLifecycle()?.value
            if (watch == null || isDemo || settings?.installed == false) {
                LaunchedEffect(top) { pop() } // Uhr-App inzwischen weg
            } else if (settings != null) {
                WatchSettingsScreen(rows, settings, onSelect = { id, on -> watch.select(id, on) }, onNotice = watch::setNotice, onBack = pop)
            }
        }
        Route.PushDefaults -> {
            if (isDemo || !model.pushInBuild) {
                LaunchedEffect(top) { pop() }
            } else {
                PushDefaultsScreen(
                    defaults = model.pushDefaults.collectAsStateWithLifecycle().value,
                    onChange = { model.setPushDefaults(it) },
                    onBack = pop,
                )
            }
        }
    }
}

/** So lange wartet ein Tipp auf eine Benachrichtigung darauf, dass sein Cluster in der Liste erscheint. */
private const val OPEN_CLUSTER_TIMEOUT_MS = 10_000L

/** Benachrichtigungs-Einstellungen der App im System öffnen. */
fun openNotificationSettings(context: Context) {
    val intent = Intent(Settings.ACTION_APP_NOTIFICATION_SETTINGS)
        .putExtra(Settings.EXTRA_APP_PACKAGE, context.packageName)
        .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)
    try {
        context.startActivity(intent)
    } catch (_: android.content.ActivityNotFoundException) {
    }
}
