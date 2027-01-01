package io.github.marcobockelbrink.kubepulse.model

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import io.github.marcobockelbrink.kubepulse.agent.ClientIdentity
import io.github.marcobockelbrink.kubepulse.agent.InviteException
import io.github.marcobockelbrink.kubepulse.core.Access
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.ClusterSettings
import io.github.marcobockelbrink.kubepulse.core.NodeGrace
import io.github.marcobockelbrink.kubepulse.agent.SettingsException
import io.github.marcobockelbrink.kubepulse.core.ClusterRename
import io.github.marcobockelbrink.kubepulse.core.ClusterRenameException
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.DisplayLight
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.shownUpdate
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.ServerCaFetchException
import io.github.marcobockelbrink.kubepulse.core.SetupLink
import io.github.marcobockelbrink.kubepulse.core.demo.DemoCluster
import io.github.marcobockelbrink.kubepulse.core.demo.DemoDriver
import io.github.marcobockelbrink.kubepulse.core.demo.DemoPreview
import io.github.marcobockelbrink.kubepulse.core.demo.DemoScenario
import io.github.marcobockelbrink.kubepulse.core.eventlog.EventLog
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogEntry
import io.github.marcobockelbrink.kubepulse.core.eventlog.LogKind
import io.github.marcobockelbrink.kubepulse.core.light
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcException
import io.github.marcobockelbrink.kubepulse.core.oidc.TokenManager
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import io.github.marcobockelbrink.kubepulse.agent.PushAvailability
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.SilenceInfo
import io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushException
import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold
import io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold
import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.push.NoFcmToken
import io.github.marcobockelbrink.kubepulse.push.PushRegistrar
import io.github.marcobockelbrink.kubepulse.core.watch.DeviceKeyLost
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSource
import io.github.marcobockelbrink.kubepulse.core.watch.PulseWatcher
import io.github.marcobockelbrink.kubepulse.security.IssuerKeys
import io.github.marcobockelbrink.kubepulse.security.isDeviceKeyGone
import io.github.marcobockelbrink.kubepulse.security.leafMatchesKey
import io.github.marcobockelbrink.kubepulse.security.mapDeviceKeyErrors
import io.github.marcobockelbrink.kubepulse.store.AndroidTokenStore
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import io.github.marcobockelbrink.kubepulse.store.StoreStatus
import io.github.marcobockelbrink.kubepulse.store.StoreUnavailable
import io.github.marcobockelbrink.kubepulse.store.StoredChain
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.SharingStarted
import kotlinx.coroutines.flow.StateFlow
import kotlinx.coroutines.flow.asStateFlow
import kotlinx.coroutines.flow.combine
import kotlinx.coroutines.flow.flatMapLatest
import kotlinx.coroutines.flow.flowOn
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.flow.map
import kotlinx.coroutines.flow.stateIn
import kotlinx.coroutines.flow.update
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.plus
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import kotlin.coroutines.coroutineContext
import java.io.ByteArrayInputStream
import java.io.IOException
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate
import java.time.Duration
import java.time.Instant
import java.util.UUID
import kotlin.time.Duration.Companion.seconds

/**
 * App-Modell (wie iOS `AppModel` + `AppSession`): Cluster-Liste mit Zuständen, Ampel, Hinzufügen,
 * Neu-Anmelden, Entfernen, Push-Schalter und Demo.
 *
 * - Die echte Ablage ([AppEnvironment.repository]) ist die einzige Quelle; ist sie unlesbar, wird nichts
 *   geändert ([loadFailed], fail closed).
 * - Ein Einrichtungs-Link zeigt nur die Bestätigung ([pending]); gespeichert und kontaktiert wird erst
 *   nach [confirmAdd].
 * - Die Demo ([startDemo]) hat eigene, frische Daten im Speicher: sie liest und schreibt nie die
 *   Ablage, den Keystore oder Tokens und startet keine Verbindungen. Ändernde Aktionen wirken in der Demo
 *   nur auf die Demo ([setPush]) oder gar nicht ([remove], [signIn]); ein Link beendet sie.
 * - Watcher laufen nur im Vordergrund ([onForeground]/[onBackground]), je Cluster einer, mit
 *   [AppEnvironment.timeSource]. Ein verlorener Geräteschlüssel wird „Gerät neu anmelden“
 *   ([ClusterState.DeviceExpired]); Netz- und andere Fehler bleiben „keine Verbindung“ mit Neuversuch.
 *
 * Aktionen geben den gestarteten [Job] zurück (`null`, wenn nichts geschieht).
 */
@OptIn(ExperimentalCoroutinesApi::class)
class AppModel(private val env: AppEnvironment, scope: CoroutineScope? = null) : ViewModel() {
    private val scope: CoroutineScope = scope ?: viewModelScope

    /** Für die Watcher: gleiche Lebensdauer wie [scope], aber auf [AppEnvironment.io] (Keystore, TLS, DPoP, Ablage). */
    private val workScope: CoroutineScope = this.scope + env.io
    private val repo get() = env.repository
    private val tokenStore = AndroidTokenStore(env.repository, env.io)
    val tokens = TokenManager(tokenStore, env.oidc, env.clock)

    /** Schlüssel und Ketten eingeladener Geräte (Einlösen, Verlängern, Wechsel). */
    private val identities = InviteIdentities(env.repository, env.inviteKeys, env.invitations, env.clock)

    private val mutablePushDefaults = MutableStateFlow(PushSwitches.DEFAULT_NEW)

    /** Voreinstellung der Push-Schalter neuer Cluster (ab Werk Rot an, Rest aus; in der Ablage gespeichert). */
    val pushDefaults: StateFlow<PushSwitches> = mutablePushDefaults.asStateFlow()

    private val records = MutableStateFlow<List<ClusterRecord>>(emptyList())
    private val states = MutableStateFlow<Map<UUID, ClusterState>>(emptyMap())
    private val ticks = MutableStateFlow(0L)

    /**
     * Zuletzt gelesener Stand je Cluster beim Relay (auch vorgehalten in der Ablage). Steht hier oben, weil [realRows]
     * es kombiniert und [clusters] schon im Konstruktor sammelt (`stateIn(Eagerly)`): Weiter unten wäre es dann noch
     * `null`: Absturz, wenn das Modell auf Main.immediate entsteht, und ein Wettlauf, wenn es auf IO entsteht
     * (`ModelHost`) und der erste Sammler schon auf Main läuft.
     */
    private val relayStates = MutableStateFlow<Map<UUID, ClusterRelayState>>(emptyMap())
    private val demo = MutableStateFlow<DemoSession?>(null)

    private val mutableLoadFailed = MutableStateFlow(false)
    private val mutableStoreStatus = MutableStateFlow(StoreStatus.CLOSED)
    private val mutablePending = MutableStateFlow<PendingCluster?>(null)
    private val mutableUnbound = MutableStateFlow<UnboundPrompt?>(null)
    private val mutableBusy = MutableStateFlow<BusyStep?>(null)
    private val mutableAddProgress = MutableStateFlow<AddProgress?>(null)
    private val mutableRenewProgress = MutableStateFlow<RenewProgress?>(null)
    private val mutableProblem = MutableStateFlow<Problem?>(null)

    /** Die Ablage ließ sich nicht lesen: Ändern ist gesperrt (sonst überschriebe das Speichern die echte Liste). */
    val loadFailed: StateFlow<Boolean> = mutableLoadFailed.asStateFlow()

    /**
     * Zustand der Ablage. [StoreStatus.UNAVAILABLE]: vorhanden, aber nicht lesbar oder nicht prüfbar – nichts
     * wurde gelöscht; die Oberfläche bietet ein ausdrücklich bestätigtes Zurücksetzen an.
     */
    val storeStatus: StateFlow<StoreStatus> = mutableStoreStatus.asStateFlow()
    val pending: StateFlow<PendingCluster?> = mutablePending.asStateFlow()
    val unboundPrompt: StateFlow<UnboundPrompt?> = mutableUnbound.asStateFlow()
    val busy: StateFlow<BusyStep?> = mutableBusy.asStateFlow()
    val addProgress: StateFlow<AddProgress?> = mutableAddProgress.asStateFlow()
    val renewProgress: StateFlow<RenewProgress?> = mutableRenewProgress.asStateFlow()

    private val mutableAddPush = MutableStateFlow(false)

    /**
     * Schalter „Benachrichtigen, wenn der Cluster rot wird“ auf der Bestätigung (Einwilligung in Push für
     * diesen Cluster). Vorbelegt: an, wenn ein Schalter der Voreinstellung an ist; an heißt nach dem
     * Bestätigen die ganze Voreinstellung (ist sie ganz aus: Rot). Aus: kein Push, kein FCM, kein Relay.
     */
    val addPush: StateFlow<Boolean> = mutableAddPush.asStateFlow()

    fun setAddPush(on: Boolean) {
        if (mutableBusy.value == null) mutableAddPush.value = on
    }

    /** Neue Bestätigung zeigen; der Push-Schalter steht wie die Voreinstellung. */
    private fun showPending(p: PendingCluster, push: Boolean = mutablePushDefaults.value.anyOn) {
        mutableAddPush.value = push
        mutablePending.value = p
    }

    /** Letzte Meldung für einen Hinweis; [clearProblem] nach dem Anzeigen. */
    val problem: StateFlow<Problem?> = mutableProblem.asStateFlow()

    /** Steht vor [clusters]: [realRows] liest es schon beim ersten Sammeln (siehe [relayStates]). */
    private val registrar: PushRegistrar? = env.push?.let { PushRegistrar(env.repository, it.relay, it.fcm, env.clock) }

    val isDemo: StateFlow<Boolean> = demo.map { it != null }.stateIn(this.scope, SharingStarted.Eagerly, false)

    /** Angezeigte Cluster (echt oder Demo), schlimmster zuerst, dann nach Name. */
    val clusters: StateFlow<List<ClusterRow>> = demo.flatMapLatest { d -> d?.rows() ?: realRows() }
        .stateIn(this.scope, SharingStarted.Eagerly, emptyList())

    /** Gesamtampel der angezeigten Cluster; ohne Cluster grau. */
    val overall: StateFlow<DisplayLight> = clusters.map { rows ->
        // Wer planmäßig schläft, zählt nicht mit (sonst wäre die Ampel jedes Wochenende grau); schlafen alle, bleibt Grau.
        rows.filterNot { it.isSleeping }.ifEmpty { rows }.maxOfOrNull { it.display } ?: DisplayLight.GREY
    }
        .stateIn(this.scope, SharingStarted.Eagerly, DisplayLight.GREY)

    // Push

    private val fetchedPush = MutableStateFlow<Map<UUID, PushState>>(emptyMap())
    private val mutablePushBusy = MutableStateFlow<Set<UUID>>(emptySet())
    private val mutableNotificationRequest = MutableStateFlow(false)
    private var permissionAnswer: CompletableDeferred<Boolean>? = null

    /**
     * Push je angezeigtem Cluster für die Cluster-Seite (Demo: immer bereit, nur Demo-Daten). Leer, wenn die
     * App keinen Push kennt (Tests, Vorschau).
     */
    val pushStates: StateFlow<Map<UUID, PushState>> = combine(clusters, demo, fetchedPush) { rows, d, fetched ->
        val p = env.push
        when {
            d != null -> rows.associate { it.id to PushState.Ready }
            p == null -> emptyMap()
            !p.enabled -> rows.associate { it.id to PushState.NotInBuild }
            else -> rows.associate { r ->
                r.id to (fetched[r.id] ?: if (repo.pushConfig(r.id) != null) PushState.Ready else PushState.Loading)
            }
        }
    }.stateIn(this.scope, SharingStarted.Eagerly, emptyMap())

    /** Cluster, deren Push-Schalter gerade beim Relay gesetzt werden (Schalter gesperrt). */
    val pushBusy: StateFlow<Set<UUID>> = mutablePushBusy.asStateFlow()

    /** Die Oberfläche soll jetzt nach der Benachrichtigungs-Erlaubnis fragen; Antwort an [onNotificationPermission]. */
    val notificationRequest: StateFlow<Boolean> = mutableNotificationRequest.asStateFlow()

    private val watchers = HashMap<UUID, Watching>()

    // Verlauf

    private val log: EventLog get() = env.eventLog
    private val mutableEvents = MutableStateFlow<List<LogEntry>>(emptyList())

    /**
     * Der Verlauf aller bekannten Cluster (neueste zuerst) plus „Cluster entfernt“ der entfernten (wie iOS `events`).
     * Wird nach jedem Vorgang am Verlauf erneuert. Die Oberfläche filtert je Cluster selbst.
     */
    val events: StateFlow<List<LogEntry>> = mutableEvents.asStateFlow()

    /** Der letzte eingereihte Vorgang am Verlauf (alle laufen strikt nacheinander, siehe [logOp]). Nur auf [scope]. */
    @Volatile
    private var logOps: Job? = null

    /** Wann der Agent-Verlauf eines Clusters zuletzt abgerufen wurde, welche Cluster in dieser Vordergrund-Sitzung schon ganz geholt sind, laufende Abrufe. */
    private val lastFetch = HashMap<UUID, Instant>()
    private val fullFetched = HashSet<UUID>()
    private val fetchJobs = HashMap<UUID, Fetch>()

    private class Fetch(val job: Job, val full: Boolean)

    /** War der Cluster beim letzten beobachteten Zustand live (für „Verbindung verloren/wiederhergestellt“). */
    private val lastLive = HashMap<UUID, Boolean>()

    /** Watcher, die wir selbst angehalten haben (Hintergrund, Entfernen, Anmelden): ihre Zustände sind keine Ereignisse. */
    private val quiet = HashSet<UUID>()

    /** Versuche je Cluster, bei denen es kein FCM-Token gab (nur auf [scope], nicht gespeichert). */
    private val fcmMisses = HashMap<UUID, Int>()
    private var heldLogin: Pair<ClusterConfig, Tokens>? = null

    /** App im Vordergrund (vom Lebenszyklus gemeldet). */
    private var foreground = false

    /** Watcher des echten Modells laufen. */
    private var active = false
    private var ticker: Job? = null


    private class Watching(val watcher: PulseWatcher, val collector: Job)

    private inner class DemoSession(val driver: DemoDriver) {
        val push = MutableStateFlow<Map<UUID, PushSwitches>>(emptyMap())

        fun rows(): Flow<List<ClusterRow>> = combine(driver.clusters, push, ticks) { list, switches, _ -> rowsOf(list, switches) }

        fun currentRows(): List<ClusterRow> = rowsOf(driver.clusters.value, push.value)

        private fun rowsOf(list: List<DemoCluster>, switches: Map<UUID, PushSwitches>): List<ClusterRow> {
            val now = env.clock.instant()
            return sortRows(
                list.map { c ->
                    val record = ClusterRecord(c.config, c.enrolledAt, c.deviceNotAfter, c.signedInAs, switches[c.config.id] ?: mutablePushDefaults.value)
                    ClusterRow(record, c.state, light(c.state, now), update = shownUpdate(c.state, now), silence = c.sleepingUntil?.let { SilenceInfo.Sleeping(it) })
                },
            )
        }
    }

    private fun realRows(): Flow<List<ClusterRow>> = combine(records, states, ticks, relayStates) { list, s, _, relay -> rowsOf(list, s, relay) }

    /** Die eigenen Cluster in diesem Moment, auch während der Demo (Uhr, Links). */
    fun ownRows(): List<ClusterRow> = rowsOf(records.value, states.value, relayStates.value)

    /** Ist [id] ein eigener Cluster? Wartet, bis die Ablage gelesen ist. */
    suspend fun knows(id: UUID): Boolean {
        opened.join()
        return record(id) != null
    }

    /** Die Beispiele der laufenden Demo in diesem Moment; `null` ohne Demo. */
    fun demoRows(): List<ClusterRow>? = demo.value?.currentRows()

    private fun rowsOf(list: List<ClusterRecord>, s: Map<UUID, ClusterState>, relay: Map<UUID, ClusterRelayState>): List<ClusterRow> {
        val now = env.clock.instant()
        return sortRows(
            list.map { r ->
                val state = s[r.id] ?: ClusterState.NoConnection
                val active = registrar?.relayActive(r.id) == true && env.push?.enabled == true
                ClusterRow(
                    r, state, light(state, now),
                    update = shownUpdate(state, now),
                    // Nur ohne Verbindung; jeder andere Grund (Anmeldung nötig …) bleibt stehen.
                    silence = if (active && state == ClusterState.NoConnection) SilenceInfo.of(relay[r.id], now) else null,
                    sleep = if (active) relay[r.id]?.sleep else null,
                    sleepAvailable = active,
                    silenceSupported = !repo.noSilence(r.id),
                    noticesSupported = repo.deferredNotices(r.id) == null,
                    certNoticesSupported = repo.deferredCerts(r.id) == null,
                    nodeNoticesSupported = repo.deferredNodes(r.id) == null,
                    supportNoticesSupported = repo.deferredSupport(r.id) == null,
                )
            },
        )
    }

    /** Schlimmster zuerst; schlafende Cluster stehen hinter den grünen. */
    private fun sortRows(items: List<ClusterRow>): List<ClusterRow> =
        items.sortedWith(
            compareByDescending<ClusterRow> { if (it.isSleeping) -1 else it.display.ordinal }.thenBy(String.CASE_INSENSITIVE_ORDER) { it.name },
        )

    /** Ampel neu berechnen (Veraltung hängt an der Zeit); im Vordergrund jede Sekunde von selbst. */
    fun tick() = ticks.update { it + 1 }

    /** Takt für die Oberfläche („vor 5 s“ altert auch ohne neue Daten). */
    val tickCount: StateFlow<Long> = ticks.asStateFlow()

    /** Jetzt laut Uhr des Modells (für Alter und Veraltung in der Oberfläche). */
    fun now(): java.time.Instant = env.clock.instant()

    fun clearProblem() {
        mutableProblem.value = null
    }

    // Ablage

    private fun openStore(): Boolean {
        val ok = repo.open()
        mutableStoreStatus.value = repo.status
        mutableLoadFailed.value = !ok
        if (ok) {
            records.value = repo.records()
            mutablePushDefaults.value = repo.pushDefaults()
            relayStates.value = repo.relayStates()
        }
        return ok
    }

    /** UI tests only: shows clusters that the test has put into the store. */
    @androidx.annotation.VisibleForTesting
    internal fun reloadStore(): Job = scope.launch {
        opened.join()
        withContext(env.io) { openStore() }
    }

    /** `false` (mit Hinweis), solange die Ablage nicht gelesen ist. */
    private fun listReadable(): Boolean {
        if (!opened.isCompleted || mutableLoadFailed.value) {
            mutableProblem.value = Problem.STORE_UNREADABLE
            return false
        }
        return true
    }

    /**
     * Alles mit Keystore, Signatur (DPoP, CSR), Ablage oder Netz läuft hier, nie auf Main (StrongBox-Signaturen
     * dauern bis zu einigen 100 ms, Keystore-Abfragen lesen dessen Datenbank).
     */
    private suspend fun <T> io(block: suspend () -> T): T = withContext(env.io) { block() }

    private fun record(id: UUID): ClusterRecord? = records.value.firstOrNull { it.id == id }

    private fun hasCluster(issuer: String) = records.value.any { it.config.oidc?.issuer?.toString() == issuer }

    // Lebenszyklus

    /** App im Vordergrund: Watcher starten (bzw. in der Demo nur deren Zeitstempel auffrischen), Takt an. */
    fun onForeground(): Job = scope.launch {
        foreground = true
        startTicker()
        demo.value?.let {
            it.driver.refreshTimestamps()
            return@launch
        }
        startRealIfForeground()
    }

    /** App im Hintergrund: alle Watcher stoppen, Takt aus. */
    fun onBackground() {
        foreground = false
        ticker?.cancel()
        ticker = null
        active = false
        watchers.keys.toList().forEach(::quietStop)
    }

    private suspend fun startRealIfForeground() {
        if (!foreground || active) return
        opened.join()
        if (mutableLoadFailed.value) withContext(env.io) { openStore() } // Start vor dem ersten Entsperren o. Ä.
        if (mutableLoadFailed.value || !foreground || demo.value != null) return
        sweepRemovedClusters() // Verlauf ggf. erst jetzt lesbar: ausstehendes Löschen nachholen
        active = true
        fullFetched.clear() // je Vordergrund-Sitzung ein ganzer Abruf
        records.value.forEach { startWatcher(it) }
        launchPushSync() // Offenes beim Relay nachholen (Abmeldungen, neues Token)
        records.value.forEach { refreshRelayState(it.id) } // schläft ein Cluster, hat er sich abgemeldet?
        // Beim Hinzufügen gewählter Push, der noch nicht gesetzt ist (z. B. Agent war nicht erreichbar).
        records.value.filter { repo.wantedPush(it.id) != null }.forEach { r -> scope.launch { applyWantedPush(r.id) } }
    }

    private fun startTicker() {
        if (ticker?.isActive == true) return
        ticker = scope.launch {
            while (isActive) {
                tick()
                delay(1.seconds)
            }
        }
    }

    // Demo

    /** Startet die Demo (läuft sie schon, bleibt es bei der einen): frische erfundene Daten, nur im Speicher. */
    fun startDemo() = startDemo(null)

    /**
     * Wie [startDemo]; [preview] (nur Debug-Builds für Bildschirmfotos, siehe `MainActivity`) zeigt einen festen Zustand
     * statt des Drehbuchs.
     */
    fun startDemo(preview: DemoPreview?) {
        if (demo.value != null) return
        val now = env.clock.instant()
        val name = env.demoProductionName()
        val driver = if (preview == null) {
            DemoDriver(scope, env.clock, DemoScenario.initial(now, name))
        } else {
            DemoDriver(scope, env.clock, DemoScenario.preview(preview, now, name), scripted = false)
        }
        driver.start()
        demo.value = DemoSession(driver)
        // Der Verlauf der Demo (erfunden, nur im Speicher) ersetzt die Anzeige, solange sie läuft; der echte bleibt unberührt.
        mutableEvents.value = DemoScenario.events(driver.clusters.value.map { it.config.id }, env.clock.instant())
    }

    /** Beendet die Demo und verwirft ihre Daten (auch die Push-Schalter). */
    fun endDemo() {
        val d = demo.value ?: return
        d.driver.stop()
        demo.value = null
        mutableSettings.value = emptyMap()
        mutableEvents.value = emptyList()
        logOp { } // echten Verlauf wieder anzeigen
        scope.launch { startRealIfForeground() }
    }

    // Hinzufügen

    /**
     * Einrichtungs-Link (`kubepulse://add?…`). Zeigt nur die Bestätigung; gespeichert und kontaktiert wird
     * erst nach [confirmAdd]. Eine laufende Demo endet.
     */
    fun add(link: String) {
        endDemo()
        if (mutableBusy.value != null || !listReadable()) return
        // Eine offene Bestätigung nie still ersetzen (ein fremder Link könnte sie austauschen).
        if (mutablePending.value != null) {
            mutableProblem.value = Problem.PENDING_OPEN
            return
        }
        val parsed = try {
            SetupLink.parse(link.trim())
        } catch (_: Exception) {
            mutableProblem.value = Problem.INVALID_LINK
            return
        }
        // v3: Einladung. Nie über OIDC; erst die Bestätigung mit „Zugang als <Person>“.
        if (parsed.invite != null) {
            addInvite(parsed)
            return
        }
        val config = parsed.config ?: run {
            mutableProblem.value = Problem.INVALID_LINK
            return
        }
        if (records.value.any { it.config.addr == config.addr && it.config.oidc?.issuer == config.issuer }) {
            mutableProblem.value = Problem.DUPLICATE
            return
        }
        showPending(PendingCluster(config, records.value, parsed.caSha256))
    }

    fun cancelAdd() {
        // Offene Warnung (ungebundenes Token) nur über cancelUnbound: dort wird widerrufen.
        if (mutableBusy.value != null || mutableUnbound.value != null) return
        mutablePending.value?.let { inviteSawUnavailable -= it.id }
        mutablePending.value = null
        mutableAddProgress.value = null
        mutableAddNotice.value = null
        mutableReplacementAcknowledged.value = null
    }

    /** Fortschrittskarte schließen. */
    fun clearAddProgress() {
        if (mutableBusy.value == null) {
            mutableAddProgress.value = null
            mutableAddNotice.value = null
        }
    }

    /**
     * Nach Bestätigung: frische Anmeldung, Gerät registrieren, Cluster speichern. Liefert der
     * Anmeldedienst beim ersten Cluster seines Issuers ein ungebundenes Token, wartet die Übernahme auf
     * [confirmUnbound]/[cancelUnbound].
     */
    fun confirmAdd(): Job? {
        val p = mutablePending.value ?: return null
        if (p.invite != null) return confirmInvite(p)
        if (p.conflict != null || mutableBusy.value != null || mutableUnbound.value != null || !listReadable()) return null
        // Push-Wahl jetzt festhalten (Einwilligung mit „Weiter“): an = die ganze Voreinstellung; ist die ganz
        // aus, die Voreinstellung ab Werk (wie der Hinweis unter dem Schalter sagt).
        val pushChoice = if (pushInBuild && mutableAddPush.value) {
            mutablePushDefaults.value.takeIf { it.anyOn } ?: PushSwitches.DEFAULT_NEW
        } else {
            null
        }
        mutableBusy.value = BusyStep.SIGNING_IN
        mutableAddProgress.value = AddProgress.SigningIn
        return scope.launch {
            var config = p.config
            val issuer = config.issuer.toString()
            val newIssuer = !hasCluster(issuer)
            var outcome: AddProgress? = null
            var fresh: Tokens? = null
            // v2-Link: erst die Server-CA holen und prüfen, vor jeder Anmeldung.
            if (config.serverCaDer.isEmpty()) {
                mutableAddProgress.value = AddProgress.CheckingServer
                try {
                    config = config.copy(serverCaDer = io { env.serverCaFetcher.fetch(config.enrollAddr, p.caSha256) })
                } catch (e: CancellationException) {
                    mutableBusy.value = null
                    mutableAddProgress.value = null
                    throw e
                } catch (e: ServerCaFetchException) {
                    mutableBusy.value = null
                    if (e is ServerCaFetchException.Unreachable) {
                        mutableAddProgress.value = AddProgress.Failed(Problem.NETWORK)
                    } else {
                        // Kein „Erneut versuchen“: der Link passt nicht zu diesem Agenten (möglicher Angriff).
                        mutableAddProgress.value = null
                        mutablePending.value = null
                        mutableProblem.value = if (e is ServerCaFetchException.Mismatch) Problem.CA_MISMATCH else Problem.CA_NOT_SENT
                    }
                    return@launch
                } catch (e: Exception) {
                    // Unerwartet (nicht im Vertrag des Abrufers): nichts darf hängen bleiben; neuer Versuch möglich.
                    mutableBusy.value = null
                    mutableAddProgress.value = AddProgress.Failed(Problem.of(e))
                    return@launch
                }
                mutableAddProgress.value = AddProgress.SigningIn
            }
            try {
                // Nur lokal; übersteht einen Prozess-Tod während der Anmeldung im Browser (resumeLogin).
                io { repo.setWantedPush(config.id, pushChoice) }
                val key = io { env.keys.forIssuer(issuer) }
                val t = env.login.login(config, key)
                fresh = t
                mutableAddProgress.value = AddProgress.SignedIn
                if (io { needsUnboundConsent(t, issuer, newIssuer) }) {
                    heldLogin = config to t
                    mutableAddProgress.value = null
                    mutableUnbound.value = UnboundPrompt(config.id, p.issuerHost)
                    return@launch
                }
                finishAdd(config, t)
                outcome = AddProgress.Done
            } catch (e: CancellationException) {
                throw e
            } catch (_: LoginCancelled) {
                mutableAddProgress.value = null
                if (newIssuer) abandonIssuer(config, null)
                forgetWantedPush(config.id)
            } catch (e: Exception) {
                outcome = AddProgress.Failed(Problem.of(e))
                if (newIssuer) {
                    abandonIssuer(config, fresh)
                } else {
                    fresh?.let { discardFreshLogin(it, config) }
                }
                forgetWantedPush(config.id)
            } finally {
                mutableBusy.value = null
                outcome?.let { mutableAddProgress.value = it }
            }
        }
    }

    /** Neuer Versuch nach [AddProgress.Failed] mit derselben Bestätigung. */
    fun retryAdd(): Job? = if (mutableAddProgress.value is AddProgress.Failed) confirmAdd() else null

    /** Zustimmung zur Warnung: Dieser Issuer darf ungebundene Tokens liefern. */
    fun confirmUnbound(id: UUID): Job? {
        val prompt = mutableUnbound.value ?: return null
        val held = heldLogin ?: return null
        if (prompt.id != id || mutableBusy.value != null || !listReadable()) return null
        mutableUnbound.value = null
        heldLogin = null
        mutableBusy.value = BusyStep.REGISTERING
        mutableAddProgress.value = AddProgress.SignedIn
        return scope.launch {
            val (config, t) = held
            val issuer = config.issuer.toString()
            val newIssuer = !hasCluster(issuer)
            var outcome: AddProgress? = null
            try {
                io { tokens.allowUnbound(issuer) }
                finishAdd(config, t)
                outcome = AddProgress.Done
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                outcome = AddProgress.Failed(Problem.of(e))
                if (newIssuer) abandonIssuer(config, t) else discardFreshLogin(t, config)
                forgetWantedPush(config.id)
            } finally {
                mutableBusy.value = null
                outcome?.let { mutableAddProgress.value = it }
            }
        }
    }

    /** Ablehnung der Warnung: Hinzufügen abbrechen, Token widerrufen und verwerfen. */
    fun cancelUnbound(id: UUID): Job? {
        val prompt = mutableUnbound.value ?: return null
        val held = heldLogin ?: return null
        if (prompt.id != id || mutableBusy.value != null) return null
        mutableUnbound.value = null
        heldLogin = null
        mutablePending.value = null
        mutableBusy.value = BusyStep.REMOVING
        return scope.launch {
            try {
                val (config, t) = held
                if (hasCluster(config.issuer.toString())) revoke(t, config) else abandonIssuer(config, t)
                forgetWantedPush(config.id)
            } finally {
                mutableBusy.value = null
            }
        }
    }

    /**
     * `true`: ungebundenes Token beim ersten Cluster eines Issuers ohne Zustimmung → Warnung zeigen. Bei
     * einem schon eingerichteten Issuer ohne Zustimmung wird es abgelehnt (nie Herabstufen).
     */
    private suspend fun needsUnboundConsent(t: Tokens, issuer: String, newIssuer: Boolean): Boolean {
        if (t.isBound) return false
        if (tokens.allowsUnbound(issuer)) return false
        if (newIssuer) return true
        throw OidcException.NotSenderConstrained()
    }

    /** Registrieren und speichern; ersetzt die Anmeldung eine bestehende Sitzung, wird deren Token danach widerrufen. */
    private suspend fun finishAdd(config: ClusterConfig, t: Tokens) {
        if (!repo.isOpen) throw StoreUnavailable()
        mutableBusy.value = BusyStep.REGISTERING
        mutableAddProgress.value = AddProgress.Registering
        val issuer = config.issuer.toString()
        val chain = withContext(env.io) { env.enroller.enroll(config, t.accessToken, t.idToken, env.keys.existing(issuer)) }
        val record = ClusterRecord(
            config = config,
            enrolledAt = env.clock.instant(),
            deviceNotAfter = chain.notAfter,
            signedInAs = IdTokenClaims.displayName(t.idToken),
            push = null, // Push erst mit Erlaubnis und Relay-Anmeldung (applyWantedPush), und nur, wenn gewählt
        )
        val replaced = io { tokens.store(issuer, t) }
        try {
            io { repo.putCluster(record, StoredChain(chain.chainDer, chain.notAfter)) }
        } catch (e: Exception) {
            // Die neuen Tokens sind schon die Sitzung des Issuers; die alte ist ersetzt.
            replaced?.let { revokeReplaced(it, t, config) }
            throw e
        }
        records.value = repo.records()
        mutablePending.value = null
        recordEvents(listOf(LogKind.CLUSTER_ADDED, LogKind.DEVICE_ENROLLED), record.id)
        if (active) startWatcher(record)
        // Nur mit dem Push-Schalter der Bestätigung; das Hinzufügen wartet nicht darauf.
        if (registrar != null && repo.wantedPush(record.id) != null) scope.launch { applyWantedPush(record.id) }
        replaced?.let { revokeReplaced(it, t, config) }
    }

    /**
     * Nicht übernommene Anmeldung bei einem schon eingerichteten Issuer verwerfen (best effort). Widerrufen
     * wird nur, was nicht die gespeicherte Sitzung ist und sie nicht mitreißen kann (gleiche `sid`).
     */
    private suspend fun discardFreshLogin(t: Tokens, config: ClusterConfig) {
        val kept = try {
            io { tokenStore.load(config.issuer.toString()) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            return
        }
        if (kept != null && kept.refreshToken == t.refreshToken) return // schon übernommen
        if (t.isBound && kept != null && !separateSessions(t, kept)) return
        revoke(t, config)
    }

    private suspend fun revokeReplaced(old: Tokens, new: Tokens, config: ClusterConfig) {
        val refresh = old.refreshToken ?: return
        if (refresh == new.refreshToken || !separateSessions(old, new)) return
        revoke(old, config)
    }

    /** Widerruft das Refresh-Token einer nicht (mehr) gespeicherten Anmeldung (best effort, nichts protokolliert). */
    private suspend fun revoke(t: Tokens, config: ClusterConfig) {
        val refresh = t.refreshToken ?: return
        val issuer = config.issuer.toString()
        try {
            io { env.oidc.revoke(env.oidc.discover(issuer), t.clientId, refresh, env.keys.existingOrNull(issuer)) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
        }
    }

    /** Gescheiterte erste Einrichtung eines Issuers: Token widerrufen, Sitzung, Zustimmung und Schlüssel löschen. */
    private suspend fun abandonIssuer(config: ClusterConfig, t: Tokens?) {
        val issuer = config.issuer.toString()
        if (hasCluster(issuer)) return
        t?.let { revoke(it, config) }
        try {
            io {
                tokens.logout(issuer, env.keys.existingOrNull(issuer))
                env.keys.delete(issuer)
            }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
        }
    }

    /** Vorhandener Schlüssel oder `null` (Widerruf dann ohne DPoP-Nachweis). Nur auf [AppEnvironment.io]. */
    private fun IssuerKeys.existingOrNull(issuer: String) = try {
        existing(issuer)
    } catch (_: Exception) {
        null
    }

    // Neu anmelden

    /**
     * Frische Anmeldung beim Issuer des Clusters und neue Registrierung **nur** dieses Clusters. In der
     * Demo wirkungslos.
     */
    fun signIn(id: UUID): Job? {
        if (demo.value != null) return null
        val target = record(id) ?: return null
        // Eingeladene Geräte melden sich nie an (verlängern selbst bzw. brauchen eine neue Einladung).
        if (target.config.isInvite) return null
        if (mutableBusy.value != null || !listReadable()) return null
        mutableBusy.value = BusyStep.SIGNING_IN
        mutableRenewProgress.value = RenewProgress(id, AddProgress.SigningIn)
        return scope.launch {
            val config = target.config
            val issuer = config.issuer.toString()
            var outcome: AddProgress? = null
            var fresh: Tokens? = null
            var replaced: Pair<Tokens, Tokens>? = null
            var stopped = false // Watcher erst fürs Registrieren angehalten; nur dann neu starten
            try {
                val key = io { env.keys.forIssuer(issuer) }
                val t = env.login.login(config, key)
                fresh = t
                mutableRenewProgress.value = RenewProgress(id, AddProgress.SignedIn)
                io { needsUnboundConsent(t, issuer, newIssuer = false) }
                mutableBusy.value = BusyStep.REGISTERING
                mutableRenewProgress.value = RenewProgress(id, AddProgress.Registering)
                quietStop(id)
                stopped = true
                val chain = withContext(env.io) { env.enroller.enroll(config, t.accessToken, t.idToken, env.keys.existing(issuer)) }
                val old = io { tokens.store(issuer, t) }
                fresh = null
                old?.let { replaced = it to t }
                // Änderung je Feld auf den gespeicherten Stand: eine gleichzeitige Umbenennung bleibt erhalten.
                val enrolledAt = env.clock.instant()
                val signedInAs = IdTokenClaims.displayName(t.idToken)
                val fallback = record(id) ?: target
                io {
                    repo.putCluster(id, StoredChain(chain.chainDer, chain.notAfter), fallback = fallback) {
                        it.copy(enrolledAt = enrolledAt, deviceNotAfter = chain.notAfter, signedInAs = signedInAs ?: it.signedInAs)
                    }
                }
                records.value = repo.records()
                outcome = AddProgress.Done
                recordEvents(listOf(LogKind.DEVICE_RENEWED), id)
                // Neue Tokens gelten für alle Cluster des Issuers: deren Watcher neu starten.
                records.value.filter { it.config.oidc?.issuer?.toString() == issuer }.forEach { restartWatcher(it.id) }
            } catch (e: CancellationException) {
                throw e
            } catch (_: LoginCancelled) {
                mutableRenewProgress.value = null
                if (stopped) restartWatcher(id)
            } catch (e: Exception) {
                outcome = AddProgress.Failed(Problem.of(e))
                fresh?.let { discardFreshLogin(it, config) }
                if (stopped) restartWatcher(id)
            } finally {
                mutableBusy.value = null
                outcome?.let { mutableRenewProgress.value = RenewProgress(id, it) }
            }
            replaced?.let { (old, new) -> revokeReplaced(old, new, config) }
        }
    }

    fun clearRenewProgress() {
        if (mutableBusy.value == null) mutableRenewProgress.value = null
    }

    // Entfernen

    /**
     * Benennt einen Cluster um (Name gilt pro Gerät; Push rendert die App lokal mit diesem Namen).
     * Leer oder doppelt wird abgelehnt, [onError] bekommt den Fehler mit dem kollidierenden Cluster
     * (Adresse/ID) für den Hinweis. In der Demo wirkungslos.
     */
    fun rename(id: UUID, newName: String, onError: (ClusterRenameException) -> Unit = {}): Job? {
        if (demo.value != null) return null
        val target = record(id) ?: return null
        val name = try {
            ClusterRename.validate(newName, records.value.map { it.config }, id)
        } catch (e: ClusterRenameException) {
            onError(e)
            return null
        }
        return scope.launch { saveNameChange(target, name) }
    }

    /**
     * Stellt den Namen aus dem Einrichtungs-Link wieder her. Heißt inzwischen ein anderer Cluster so,
     * wird das wie beim Umbenennen abgelehnt ([onError]). In der Demo wirkungslos.
     */
    fun restoreOriginalName(id: UUID, onError: (ClusterRenameException) -> Unit = {}): Job? {
        if (demo.value != null) return null
        val target = record(id) ?: return null
        val original = target.config.originalName
        if (original == target.config.name) return null
        val name = try {
            ClusterRename.validate(original, records.value.map { it.config }, id)
        } catch (e: ClusterRenameException) {
            onError(e)
            return null
        }
        return scope.launch { saveNameChange(target, name) }
    }

    /**
     * Entfernt den Cluster samt Kette und Push-Eintrag. War es der letzte Cluster seines Issuers, zuerst
     * beim Issuer abmelden (Widerruf, Tokens und Zustimmung löschen), danach den Schlüssel des Issuers.
     * In der Demo wirkungslos.
     */
    fun remove(id: UUID): Job? {
        if (demo.value != null) return null
        val target = record(id) ?: return null
        if (mutableBusy.value != null || !listReadable()) return null
        mutableBusy.value = BusyStep.REMOVING
        if (target.config.isInvite) return removeInvite(target)
        return scope.launch {
            try {
                quietStop(id)
                val issuer = target.config.issuer.toString()
                val last = records.value.none { it.id != id && it.config.oidc?.issuer?.toString() == issuer }
                if (last) {
                    try {
                        io { tokens.logout(issuer, env.keys.existingOrNull(issuer)) }
                    } catch (e: CancellationException) {
                        throw e
                    } catch (e: Exception) {
                        mutableProblem.value = Problem.of(e)
                        if (active) startWatcher(target)
                        return@launch
                    }
                }
                var notificationTag: String? = null
                try {
                    io {
                        notificationTag = repo.pushConfig(id)?.clusterId
                        repo.removeCluster(id, env.clock.instant()) // merkt die Relay-Abmeldung vor
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    mutableProblem.value = Problem.STORE_WRITE
                    if (active) startWatcher(target)
                    return@launch
                }
                if (last) {
                    try {
                        io { env.keys.delete(issuer) }
                    } catch (e: CancellationException) {
                        throw e
                    } catch (_: Exception) {
                        // Ein übrig gebliebener Schlüssel ist ohne Kette und Tokens nutzlos.
                    }
                }
                // Eine angezeigte Benachrichtigung (Name, evtl. Details) gehört zu den Daten des Clusters.
                notificationTag?.let { tag ->
                    try {
                        io { env.push?.notifications?.cancel(tag) }
                    } catch (e: CancellationException) {
                        throw e
                    } catch (_: Exception) {
                    }
                }
                discardWatcher(id)
                records.value = repo.records()
                removeEvents(id)
                fetchedPush.update { it - id }
                relayStates.update { it - id }
                relayReadAt -= id
                launchPushSync() // Abmeldung beim Relay; offline: beim nächsten Vordergrund
            } finally {
                mutableBusy.value = null
            }
        }
    }

    // Push

    /**
     * Push-Schalter eines Clusters setzen; in der Demo nur in den Demo-Daten.
     *
     * - Wird ein Status-Schalter eingeschaltet, braucht es die Benachrichtigungs-Erlaubnis: einmal fragen
     *   ([notificationRequest]); abgelehnt → Schalter bleibt, wie er war, mit Hinweis.
     * - Erst nimmt der Relay die Schalter an (alle aus: Abmeldung), dann werden sie gespeichert; scheitert
     *   das, bleibt der alte Stand und es gibt einen Hinweis.
     * - Den Push-Zugang holt das Modell beim Agenten, falls er noch fehlt.
     */
    fun setPush(id: UUID, switches: PushSwitches): Job? {
        demo.value?.let { d ->
            d.push.update { it + (id to switches) }
            return null
        }
        if (record(id) == null || !listReadable()) return null
        val reg = registrar ?: return scope.launch {
            // Ohne Push-Dienst (Tests, Vorschau): nur speichern.
            try {
                io { repo.setPush(id, switches) }
                records.value = repo.records()
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                mutableProblem.value = Problem.STORE_WRITE
            }
        }
        if (env.push?.enabled != true || id in mutablePushBusy.value) return null
        mutablePushBusy.update { it + id }
        return scope.launch {
            try {
                io { repo.setWantedPush(id, null) } // eine offene Wahl vom Hinzufügen ist damit überholt
                val before = record(id)?.push ?: ClusterRow.PUSH_OFF
                val turningOn = (switches.red && !before.red) || (switches.yellow && !before.yellow) ||
                    (switches.green && !before.green) || (switches.unreachable && !before.unreachable) ||
                    (switches.cveMin != CveThreshold.OFF && before.cveMin == CveThreshold.OFF) ||
                    (switches.certMin != CertThreshold.OFF && before.certMin == CertThreshold.OFF) ||
                    (switches.nodeMin != NodeThreshold.OFF && before.nodeMin == NodeThreshold.OFF) ||
                    (switches.supportMin != SupportThreshold.OFF && before.supportMin == SupportThreshold.OFF)
                if (turningOn && !ensureNotifications()) {
                    mutableProblem.value = Problem.NOTIFICATIONS_OFF
                    return@launch
                }
                val cfg = io { repo.pushConfig(id) } ?: fetchPushConfig(id) ?: run {
                    (fetchedPush.value[id] as? PushState.Failed)?.let { mutableProblem.value = it.problem }
                    return@launch
                }
                // Eigene Wahl einer anderen Schwelle ersetzt die vorgemerkte (wie iOS `setPush`).
                if (switches.cveMin != before.cveMin) io { repo.dropDeferredCve(id) }
                if (switches.certMin != before.certMin) io { repo.dropDeferredCert(id) }
                if (switches.nodeMin != before.nodeMin) io { repo.dropDeferredNode(id) }
                if (switches.supportMin != before.supportMin) io { repo.dropDeferredSupport(id) }
                io { reg.apply(id, cfg, switches) }.onFailure { mutableProblem.value = Problem.of(it) }
                records.value = repo.records()
                relayStates.value = repo.relayStates()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                mutableProblem.value = if (e is IOException && e !is PushException) Problem.STORE_WRITE else Problem.of(e)
            } finally {
                mutablePushBusy.update { it - id }
            }
        }
    }

    // Schlafzeit, Abmeldung und Stille: was die App beim Relay über einen Cluster liest und setzt

    private val relayReadAt = HashMap<UUID, java.time.Instant>()

    /**
     * Stand eines Clusters beim Relay lesen (Schlafzeit, letzte Meldung, Abmeldung). Fehler bleiben still:
     * Dann gilt der letzte bekannte Stand. [force]: aus Anlass (Verbindung verloren, Cluster-Seite), sonst
     * höchstens einmal je [RELAY_STATE_INTERVAL]; nie öfter als einmal je Sekunde (jede Unterschrift gilt beim
     * Relay einmal). Ohne Schalter fragt die App nicht.
     */
    fun refreshRelayState(id: UUID, force: Boolean = false): Job? {
        val reg = registrar ?: return null
        if (env.push?.enabled != true || demo.value != null || !repo.isOpen || !reg.relayActive(id)) return null
        val now = env.clock.instant()
        relayReadAt[id]?.let { last ->
            val since = Duration.between(last, now)
            if (!since.isNegative && since < (if (force) Duration.ofSeconds(1) else RELAY_STATE_INTERVAL)) return null
        }
        relayReadAt[id] = now
        return scope.launch {
            try {
                if (io { reg.readState(id) } != null) relayStates.value = repo.relayStates()
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                // Der vorgehaltene Stand gilt weiter.
            }
        }
    }

    /**
     * Schlafzeit des Clusters setzen ([schedule] `null`: keine). Scheitert es, bleibt die bisherige, und der
     * Grund steht in [problem].
     */
    fun setSleep(id: UUID, schedule: SleepSchedule?): Job? {
        val reg = registrar ?: return null
        if (env.push?.enabled != true || demo.value != null || id in mutablePushBusy.value || !reg.relayActive(id)) return null
        mutablePushBusy.update { it + id }
        return scope.launch {
            try {
                io { reg.setSleep(id, schedule) }.onFailure { mutableProblem.value = Problem.of(it) }
                relayStates.value = repo.relayStates()
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                mutableProblem.value = if (e is IOException && e !is PushException) Problem.STORE_WRITE else Problem.of(e)
            } finally {
                mutablePushBusy.update { it - id }
            }
        }
    }

    /**
     * Cluster-Seite geöffnet: Push-Zugang beim Agenten abfragen (Push aus, Agent zu alt, Schlüssel neu?).
     * Ist eine beim Hinzufügen gewählte Push-Einstellung noch offen, wird sie dabei nachgeholt.
     */
    fun loadPush(id: UUID): Job? {
        if (demo.value != null || env.push?.enabled != true || record(id) == null) return null
        if (!opened.isCompleted || mutableLoadFailed.value || fetchedPush.value[id] == PushState.Loading) return null
        if (id in mutablePushBusy.value) return null
        return scope.launch {
            if (io { repo.wantedPush(id) } != null) applyWantedPush(id) else fetchPushConfig(id)
        }
    }

    // Einstellungen „Nodes“ (Anlaufzeit, Wartungsfrist) beim Agenten

    private val mutableSettings = MutableStateFlow<Map<UUID, SettingsState>>(emptyMap())

    /** Einstellungen je Cluster für die Cluster-Seite; ein Cluster ohne Eintrag (nie geladen, keine Quelle) zeigt nichts. */
    val settingsStates: StateFlow<Map<UUID, SettingsState>> = mutableSettings.asStateFlow()

    private fun setSettingsState(id: UUID, state: SettingsState?) = mutableSettings.update { if (state == null) it - id else it + (id to state) }

    private suspend fun settingsToken(config: ClusterConfig): String? =
        // Eingeladen: kein Token (mTLS mit dem Gerätezertifikat), nie den Token-Manager fragen.
        config.oidc?.let { accessToken(it.issuer.toString(), false) }

    /**
     * Cluster-Seite geöffnet: Anlaufzeit und Wartungsfrist beim Agenten lesen. Ein Agent ohne die Aufrufe lässt den
     * Abschnitt entfallen; ein Fehler steht als [SettingsState.Failed], ein schon gelesener Stand bleibt dabei sichtbar.
     * In der Demo gelten die Standardwerte nur im Speicher.
     */
    fun loadSettings(id: UUID): Job? {
        demo.value?.let {
            if (mutableSettings.value[id] == null) {
                setSettingsState(id, SettingsState.Ready(ClusterSettings(NodeGrace.DEFAULT, version = 0, editable = true, persisted = true)))
            }
            return scope.launch { }
        }
        val source = env.settings ?: return null
        val r = record(id) ?: return null
        if (!opened.isCompleted || mutableLoadFailed.value) return null
        if (mutableSettings.value[id] is SettingsState.Loading) return null
        return scope.launch {
            if (mutableSettings.value[id] == null) setSettingsState(id, SettingsState.Loading)
            fetchSettings(id, r.config, source, changed = false)
        }
    }

    private suspend fun fetchSettings(id: UUID, config: ClusterConfig, source: ClusterSettingsSource, changed: Boolean) {
        try {
            val token = settingsToken(config)
            val settings = io { source.get(config, identity(config), token) }
            if (record(id) != null) setSettingsState(id, SettingsState.Ready(settings, changedMeanwhile = changed))
        } catch (e: CancellationException) {
            throw e
        } catch (_: SettingsException.Unsupported) {
            setSettingsState(id, SettingsState.Unsupported)
        } catch (e: Exception) {
            // Ein schon gelesener Stand bleibt sichtbar (ein laufendes Speichern endet), der Fehler steht dabei; sonst steht er allein da.
            val problem = Problem.of(e)
            val shown = mutableSettings.value[id] as? SettingsState.Ready
            setSettingsState(id, shown?.copy(saving = false, changedMeanwhile = changed || shown.changedMeanwhile, loadError = problem) ?: SettingsState.Failed(problem))
        }
    }

    /**
     * Speichert Anlaufzeit und Wartungsfrist (nur [ClusterSettings.editable] und Werte in den Bereichen, sonst `null`
     * und kein Aufruf). Der Agent prüft die Basisversion: `ABORTED` (ein anderes Gerät war schneller) und
     * `PERMISSION_DENIED` laden den gültigen Stand neu; bei `ABORTED` sagt die Anzeige es ([SettingsState.Ready.changedMeanwhile]).
     * Andere Fehler lassen den Stand stehen und melden ein [Problem].
     */
    fun saveSettings(id: UUID, grace: NodeGrace): Job? {
        val current = (mutableSettings.value[id] as? SettingsState.Ready) ?: return null
        if (!current.settings.editable || !grace.isValid || current.saving) return null
        demo.value?.let {
            setSettingsState(id, current.copy(settings = current.settings.copy(grace = grace, version = current.settings.version + 1)))
            return scope.launch { }
        }
        val source = env.settings ?: return null
        val r = record(id) ?: return null
        setSettingsState(id, current.copy(saving = true, changedMeanwhile = false))
        return scope.launch {
            try {
                val token = settingsToken(r.config)
                val saved = io { source.set(r.config, identity(r.config), token, grace, current.settings.version) }
                if (record(id) != null) setSettingsState(id, SettingsState.Ready(saved))
            } catch (e: CancellationException) {
                throw e
            } catch (_: SettingsException.Aborted) {
                fetchSettings(id, r.config, source, changed = true)
            } catch (_: SettingsException.Denied) {
                fetchSettings(id, r.config, source, changed = false)
            } catch (e: Exception) {
                mutableProblem.value = Problem.of(e)
                // Vom jetzigen Stand aus, nicht vom Stand vor dem Speichern (ein Nachladen kann dazwischen gelaufen sein).
                (mutableSettings.value[id] as? SettingsState.Ready)?.let { setSettingsState(id, it.copy(saving = false)) }
            }
        }
    }

    /** Antwort der Systemabfrage `POST_NOTIFICATIONS`. */
    fun onNotificationPermission(granted: Boolean) {
        mutableNotificationRequest.value = false
        permissionAnswer?.complete(granted)
    }

    /** Neues FCM-Token (`onNewToken`): alle Cluster mit Push mit dem neuen Token neu anmelden. */
    fun onNewFcmToken(token: String) {
        scope.launch {
            opened.join()
            if (!mutableLoadFailed.value) launchPushSync(token)
        }
    }

    /**
     * Voreinstellung für neue Cluster ändern (nur auf dem Gerät, kein Relay-Aufruf; gilt für den nächsten neuen
     * Cluster). In der Demo nicht änderbar: die Ablage bleibt unberührt.
     */
    fun setPushDefaults(switches: PushSwitches): Job? {
        if (demo.value != null || !listReadable()) return null
        return scope.launch {
            try {
                io { repo.setPushDefaults(switches) }
                mutablePushDefaults.value = switches
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                mutableProblem.value = Problem.STORE_WRITE
            }
        }
    }

    /** Push ist in diesem Build eingebaut (mit google-services.json gebaut). */
    val pushInBuild: Boolean get() = env.push?.enabled == true

    /** Dürfen Benachrichtigungen erscheinen? (Hinweis auf der Cluster-Seite, wenn nicht.) */
    fun notificationsAllowed(): Boolean = env.push?.notifications?.allowed() ?: true

    /**
     * Beim Hinzufügen bestätigte Push-Schalter ([ClusterRepository.wantedPush]) setzen: Push-Zugang holen,
     * einmal um Erlaubnis fragen (ab Android 13), FCM-Token holen, beim Relay anmelden.
     *
     * - Erledigt (angemeldet), abgelehnt bzw. im System aus (dann aus, Hinweis [Problem.NOTIFICATIONS_OFF]),
     *   Push am Agenten aus, Agent zu alt oder ein bleibender Relay-Fehler: die offene Wahl wird gelöscht.
     * - Kein FCM-Token (keine Play-Dienste): nach [MAX_FCM_ATTEMPTS] Versuchen gelöscht, mit Hinweis.
     * - Agent oder Relay gerade nicht erreichbar: die Wahl bleibt und wird beim nächsten Vordergrund bzw.
     *   beim Öffnen der Cluster-Seite still erneut versucht ([startRealIfForeground], [loadPush]).
     */
    private suspend fun applyWantedPush(id: UUID) {
        val reg = registrar ?: return
        if (env.push?.enabled != true || demo.value != null || record(id) == null || id in mutablePushBusy.value) return
        mutablePushBusy.update { it + id }
        try {
            val wanted = io { repo.wantedPush(id) } ?: return
            val cfg = fetchPushConfig(id)
            if (cfg == null) {
                val state = fetchedPush.value[id]
                if (state == PushState.Disabled || state == PushState.AgentTooOld) forgetWantedPush(id)
                return // sonst: später erneut
            }
            if (record(id) == null) return // inzwischen entfernt
            if (!ensureNotifications()) {
                io {
                    repo.setPush(id, ClusterRow.PUSH_OFF)
                    repo.setWantedPush(id, null)
                }
                mutableProblem.value = Problem.NOTIFICATIONS_OFF // wie setPush
            } else {
                val result = io { reg.apply(id, cfg, wanted) }
                val failure = result.exceptionOrNull()
                val error = (failure as? PushException)?.error
                val retry = when {
                    result.isSuccess -> false
                    // Kein FCM-Token (z. B. keine Play-Dienste): nur [MAX_FCM_ATTEMPTS] Versuche je Prozess.
                    failure is NoFcmToken -> (fcmMisses.merge(id, 1, Int::plus) ?: 1) < MAX_FCM_ATTEMPTS
                    else -> error == PushError.OFFLINE || error == PushError.UNAVAILABLE
                }
                if (!retry) {
                    fcmMisses.remove(id)
                    forgetWantedPush(id)
                    result.onFailure { mutableProblem.value = Problem.of(it) }
                }
            }
            records.value = repo.records()
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // Wahl bleibt offen; nächster Vordergrund oder die Cluster-Seite versucht es wieder.
        } finally {
            mutablePushBusy.update { it - id }
        }
    }

    /** Offene Push-Wahl verwerfen (best effort; nur für Cluster ohne bzw. mit erledigter Anmeldung). */
    private suspend fun forgetWantedPush(id: UUID) {
        try {
            io { repo.setWantedPush(id, null) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
        }
    }

    /**
     * `GetPushConfig` beim Agenten. Verfügbar: speichern (ein neuer Zugang meldet über [launchPushSync] neu
     * an). Push aus oder Agent zu alt: als Zustand für die Cluster-Seite. Fehler: ein schon gespeicherter
     * Zugang gilt weiter, sonst [PushState.Failed].
     */
    private suspend fun fetchPushConfig(id: UUID): PushClusterConfig? {
        val source = env.push?.configs ?: return null
        val r = record(id) ?: return null
        val stored = io { repo.pushConfig(id) }
        if (stored == null) fetchedPush.update { it + (id to PushState.Loading) }
        val availability = try {
            // Eingeladen: kein Token (GetPushConfig per mTLS mit dem Gerätezertifikat), nie den Token-Manager fragen.
            val token = r.config.oidc?.let { accessToken(it.issuer.toString(), false) }
            io { source.fetch(r.config, identity(r.config), token) }
        } catch (e: CancellationException) {
            throw e
        } catch (e: Exception) {
            fetchedPush.update { if (stored == null) it + (id to PushState.Failed(Problem.of(e))) else it - id }
            return stored
        }
        // Während der Abfrage entfernt: nichts mehr speichern oder anmelden.
        if (record(id) == null || io { repo.record(id) } == null) {
            fetchedPush.update { it - id }
            return null
        }
        return when (availability) {
            is PushAvailability.Available -> {
                io { repo.savePushConfig(id, availability.config, env.clock.instant()) }
                fetchedPush.update { it + (id to PushState.Ready) }
                if (stored != null && stored != availability.config) launchPushSync()
                availability.config
            }
            PushAvailability.Disabled -> {
                fetchedPush.update { it + (id to PushState.Disabled) }
                null
            }
            PushAvailability.AgentTooOld -> {
                fetchedPush.update { it + (id to PushState.AgentTooOld) }
                null
            }
        }
    }

    /** `true`, wenn Benachrichtigungen erlaubt sind oder der Nutzer es gerade erlaubt hat (nur einmal gefragt). */
    private suspend fun ensureNotifications(): Boolean {
        val n = env.push?.notifications ?: return false
        if (io { n.allowed() }) return true
        permissionAnswer?.let { return it.await() } // läuft schon
        if (!io { n.canAsk() }) return false
        io { n.markAsked() }
        val answer = CompletableDeferred<Boolean>()
        permissionAnswer = answer
        mutableNotificationRequest.value = true
        return try {
            answer.await()
        } finally {
            if (permissionAnswer === answer) permissionAnswer = null
            mutableNotificationRequest.value = false
        }
    }

    /** Offenes beim Relay nachholen, im Hintergrund (nie in der Demo, nie mit unlesbarer Ablage). */
    private fun launchPushSync(token: String? = null) {
        val reg = registrar ?: return
        if (env.push?.enabled != true || demo.value != null || !repo.isOpen) return
        workScope.launch {
            try {
                reg.sync(token)
                records.value = repo.records() // ein älterer Relay nimmt „Nicht erreichbar“ nicht an
                relayStates.value = repo.relayStates()
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                // Nächster Vordergrund oder nächstes Token versucht es wieder.
            }
        }
    }

    // Watcher

    private fun startWatcher(record: ClusterRecord) {
        // Eingeladen und zuletzt entzogen/abgelaufen: frischer Watcher, sonst käme dasselbe Ergebnis beim Neustart nicht
        // erneut an (gleicher Zustand) und das ausstehende Zertifikat würde nie wieder versucht.
        if (record.config.isInvite) {
            val last = watchers[record.id]?.watcher?.state?.value
            if (last == ClusterState.AccessRevoked || last == ClusterState.DeviceExpired) dropWatcher(record.id)
        }
        val w = watcher(record) ?: return
        revokedFinal -= record.id
        quiet -= record.id
        w.start()
    }

    private fun restartWatcher(id: UUID) {
        if (!active) return
        record(id)?.let { startWatcher(it) }
    }

    private fun discardWatcher(id: UUID) {
        dropWatcher(id)
        revokedFinal -= id
        lastPendingTry -= id
        renewAttempts -= id
        lastFetch -= id
        fullFetched -= id
        states.update { it - id }
    }

    /** Watcher samt Beobachter weg (ein später gelieferter Zustand des alten Laufs kommt nie mehr an). */
    private fun dropWatcher(id: UUID) {
        quiet -= id
        lastLive -= id
        watchers.remove(id)?.let {
            it.watcher.stop()
            it.collector.cancel()
        }
    }

    private fun watcher(record: ClusterRecord): PulseWatcher? {
        watchers[record.id]?.let { return it.watcher }
        val sources = env.pulseSources ?: return null
        val id = record.id
        val config = record.config
        val oidc = config.oidc
        val source = object : PulseSource {
            override suspend fun open(token: String): Flow<PulseSnapshot> =
                io { sources.source(config, identity(config)).open(token) }.flowOn(env.io)
        }
        val w = PulseWatcher(
            source = source,
            // Eingeladenes Gerät: nie den Token-Manager fragen (die Verbindung sendet ohnehin keins).
            tokens = { force -> if (oidc == null) "" else accessToken(oidc.issuer.toString(), force) },
            chainValid = { if (oidc == null) io { identities.chainValid(id) } else chainValid(id, oidc.issuer.toString()) },
            scope = workScope, // Prüfungen, Token, TLS-Aufbau nie auf Main
            clock = env.clock,
            random = env.random,
            timeSource = env.timeSource,
            invite = config.isInvite,
        )
        val collector = scope.launch { w.state.collect { s -> mirror(s, id) } }
        watchers[id] = Watching(w, collector)
        return w
    }

    /**
     * Token für den Watcher. Ein verlorener oder dauerhaft ungültiger Geräteschlüssel wird [DeviceKeyLost]
     * (→ „Gerät neu anmelden“); andere Fehler laufen unverändert durch (Anmeldedienst: wie `TokenManager`
     * sie einordnet, Netz u. Ä.: Neuversuch).
     */
    private suspend fun accessToken(issuer: String, force: Boolean): String = mapDeviceKeyErrors {
        io { tokens.accessToken(issuer, env.keys.existing(issuer), force) }
    }

    /** Geräte-Identität (mTLS): OIDC mit dem Schlüssel des Issuers, Einladung mit dem Schlüssel des Clusters. Nur auf IO. */
    private suspend fun identity(config: ClusterConfig): ClientIdentity {
        val oidc = config.oidc ?: return identities.identity(config.id)
        return mapDeviceKeyErrors {
            val chain = repo.chain(config.id) ?: throw DeviceKeyLost()
            ClientIdentity(chain.chainDer, env.keys.privateKey(oidc.issuer.toString()))
        }
    }

    /**
     * Kette vorhanden, nicht abgelaufen, und ihr Blattzertifikat trägt den **aktuellen** Schlüssel des Issuers
     * (wie iOS `loadIdentity` → `reEnrollNeeded`). Fehlt der Schlüssel, ist er dauerhaft ungültig oder gehört
     * die Kette zu einem früheren Schlüssel (anderer Cluster desselben Issuers neu registriert): `false` →
     * „Gerät neu anmelden“. Ein anderer Keystore-Fehler beim Nachsehen entscheidet nicht. Nur auf IO.
     */
    private fun chainValid(id: UUID, issuer: String): Boolean {
        val chain = repo.chain(id) ?: return false
        if (!chain.notAfter.isAfter(env.clock.instant())) return false
        val leaf = chain.chainDer.firstOrNull() ?: return false
        val current = try {
            env.keys.existing(issuer).publicKey
        } catch (e: Exception) {
            return !isDeviceKeyGone(e)
        }
        return leafMatchesKey(leaf, current)
    }

    // Verlauf: App-Ereignisse und Agent-Verlauf

    /** Wartet, bis alle eingereihten Vorgänge am Verlauf erledigt sind (Tests). */
    suspend fun flushEventLog() {
        while (true) {
            val last = logOps ?: return
            last.join()
            if (logOps === last) return
        }
    }

    /**
     * Reiht einen Vorgang am Verlauf hinter alle vorherigen ein (feste Reihenfolge auch über Suspendierungen hinweg),
     * läuft auf [AppEnvironment.io] und erneuert danach [events]. Fehler der Ablage bleiben still (nichts wird
     * protokolliert, nie ein Hinweis). Nur auf [scope] aufrufen.
     */
    private fun logOp(op: suspend (EventLog) -> Unit): Job {
        val previous = logOps
        val job = workScope.launch {
            previous?.join()
            try {
                op(log)
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                // Verlauf nicht lesbar oder nicht schreibbar: still; der nächste Vorgang versucht es wieder.
            }
            refreshEvents()
        }
        logOps = job
        return job
    }

    private suspend fun refreshEvents() {
        // Erst lesen, dann die Demo prüfen: sie kann während des Lesens starten und zeigt ihren eigenen Verlauf.
        val read = log.entries(null)
        if (demo.value != null) return
        val known = records.value.map { it.id }.toSet()
        val shown = read.filter { it.clusterId in known || it.kind == LogKind.CLUSTER_REMOVED }
        // startDemo setzt `demo` vor der Anzeige; startet sie zwischen Prüfung und Setzen, gewinnt die Demo.
        mutableEvents.update { current -> if (demo.value != null) current else shown }
    }

    private fun recordEvents(kinds: List<LogKind>, id: UUID) {
        logOp { l -> for (kind in kinds) l.record(kind, id) }
    }

    /** Löscht die Einträge des entfernten Clusters und vermerkt nur noch „Cluster entfernt“. */
    private fun removeEvents(id: UUID) {
        logOp { l ->
            l.removeCluster(id)
            l.record(LogKind.CLUSTER_REMOVED, id)
        }
    }

    /**
     * Löscht Einträge von Clustern, die nicht mehr in der Liste stehen (das Löschen beim Entfernen scheiterte oder die
     * App wurde vorher beendet), und vermerkt je Cluster „Cluster entfernt“ (wie iOS `sweepRemovedClusters`). Nur mit
     * gelesener Liste, sonst gälten alle als entfernt. Scheitert ein Löschen, bricht es ab; der nächste Vordergrund versucht es erneut.
     */
    private fun sweepRemovedClusters() {
        if (mutableLoadFailed.value) return
        logOp { l ->
            if (mutableLoadFailed.value) return@logOp
            val known = records.value.map { it.id }.toSet()
            val orphans = l.entries(null).filter { it.kind != LogKind.CLUSTER_REMOVED && it.clusterId !in known }.map { it.clusterId }.toSet()
            for (id in orphans) {
                l.removeCluster(id)
                l.record(LogKind.CLUSTER_REMOVED, id)
            }
        }
    }

    /** Watcher anhalten, ohne dass der dadurch graue Zustand als Verbindungsverlust im Verlauf landet. */
    private fun quietStop(id: UUID) {
        quiet += id
        lastLive -= id
        watchers[id]?.watcher?.stop()
    }

    /**
     * Zustandswechsel eines laufenden Watchers in den Verlauf (nur Wechsel; Wiederholungen derselben Art fängt
     * [EventLog.record] ab). Der erste beobachtete Zustand ist nur der Ausgangspunkt, kein Wechsel.
     */
    private fun observe(s: ClusterState, id: UUID) {
        if (id in quiet || record(id) == null) return
        val previous = lastLive[id]
        lastLive[id] = s is ClusterState.Live
        when (s) {
            is ClusterState.Live -> {
                if (previous != true) recordRestored(id)
                fetchAgentHistoryIfDue(id)
            }
            ClusterState.NoConnection -> if (previous == true) recordEvents(listOf(LogKind.CONNECTION_LOST), id)
            ClusterState.LoginRequired -> recordEvents(listOf(LogKind.LOGIN_REQUIRED), id)
            ClusterState.NotAuthorized -> recordEvents(listOf(LogKind.NOT_AUTHORIZED), id)
            // Hinweise in der Ansicht, keine eigene Art im Verlauf.
            ClusterState.DeviceExpired, ClusterState.AgentTooOld, ClusterState.AccessRevoked, is ClusterState.UpdateRequired -> Unit
        }
    }

    /** „Verbindung wiederhergestellt“ nur nach einem gemeldeten Problem (verloren, Anmeldung nötig, keine Berechtigung), auch über Neustarts hinweg. */
    private fun recordRestored(id: UUID) {
        logOp { l ->
            val problems = setOf(LogKind.CONNECTION_LOST, LogKind.LOGIN_REQUIRED, LogKind.NOT_AUTHORIZED)
            val appKinds = problems + setOf(LogKind.CONNECTION_RESTORED, LogKind.CLUSTER_ADDED, LogKind.DEVICE_ENROLLED, LogKind.DEVICE_RENEWED)
            val last = l.entries(id).firstOrNull { it.kind in appKinds }
            if (last != null && last.kind in problems) l.record(LogKind.CONNECTION_RESTORED, id)
        }
    }

    /**
     * Agent-Verlauf holen und zusammenführen: höchstens einmal je [EVENT_FETCH_INTERVAL] je Cluster, nur im Vordergrund,
     * nie zwei zugleich. Der erste Abruf je Vordergrund-Sitzung holt immer alles (nur so zeigt sich eine Lücke, die ein
     * Teil-Abruf verdeckt), danach nur ab dem jüngsten gespeicherten Agent-Wechsel minus [EVENT_FETCH_OVERLAP]
     * (Uhrenabweichung, Replika-Versatz; Doppelte fängt `merge` ab). Fehler bleiben still.
     */
    private fun fetchAgentHistoryIfDue(id: UUID) {
        if (!active || env.eventSource == null || record(id) == null || id in fetchJobs) return
        val now = env.clock.instant()
        val last = lastFetch[id]
        if (last != null && !now.isBefore(last) && Duration.between(last, now) < EVENT_FETCH_INTERVAL) return
        startHistoryFetch(id, full = id !in fullFetched)
    }

    /** Startet einen Abruf (nur wenn keiner läuft); [full]: ganzer Verlauf. */
    private fun startHistoryFetch(id: UUID, full: Boolean): Job? {
        val source = env.eventSource ?: return null
        val config = record(id)?.config ?: return null
        if (!active || id in fetchJobs) return null
        lastFetch[id] = env.clock.instant()
        val job = scope.launch(start = CoroutineStart.LAZY) {
            try {
                val newest = if (full) null else io { log.newestAgentChange(id) }
                val since = newest?.minus(EVENT_FETCH_OVERLAP)
                // Eingeladenes Gerät: nie den Token-Manager fragen (der Aufruf sendet ohnehin kein Token).
                val token = config.oidc?.let { accessToken(it.issuer.toString(), false) }
                val history = io { source.listEvents(config, identity(config), since, token) }
                if (record(id) == null) return@launch
                var merged = false
                logOp { l ->
                    if (record(id) != null) { // inzwischen entfernt: nichts mehr eintragen
                        l.merge(id, history)
                        merged = true
                    }
                }.join()
                if (full && merged) fullFetched += id // erst nach erfolgreichem Zusammenführen
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                // Still; der nächste fällige Puls versucht es wieder, ein ganzer Abruf bleibt ein ganzer.
            } finally {
                if (fetchJobs[id]?.job === coroutineContext[Job]) fetchJobs.remove(id)
            }
        }
        fetchJobs[id] = Fetch(job, full)
        job.start()
        return job
    }

    /** Ganzer Verlauf auf Wunsch des Nutzers: ein laufender Abruf wird abgewartet, war er schon ein ganzer, genügt er. */
    private suspend fun fetchFullHistory(id: UUID) {
        while (true) {
            val running = fetchJobs[id] ?: break
            running.job.join()
            if (running.full) return
        }
        startHistoryFetch(id, full = true)?.join()
    }

    // Ziehen zum Aktualisieren

    /**
     * Ziehen zum Aktualisieren (wie iOS `refresh`); `null` = alle Cluster. Cluster ohne Live-Daten sofort
     * neu verbinden, ohne den Backoff abzuwarten; laufende Live-Ströme bleiben. Kehrt zurück, wenn sie
     * wieder einen Puls haben, spätestens nach [REFRESH_TIMEOUT]. In der Demo nur frische Zeitstempel.
     */
    fun refresh(ids: List<UUID>? = null): Job = scope.launch {
        demo.value?.let {
            it.driver.refreshTimestamps()
            return@launch
        }
        if (!active || mutableBusy.value != null) return@launch
        val wanted = (ids ?: records.value.map { it.id }).filter { record(it) != null }
        val targets = wanted.filter { states.value[it] !is ClusterState.Live }
        // Wie der Vordergrund: über startWatcher (eingeladen im Endzustand: frischer Watcher, ausstehendes erneut versucht).
        targets.forEach { id -> record(id)?.let { startWatcher(it) } }
        // Dazu der ganze Agent-Verlauf, auch innerhalb der Minutengrenze, aber nie parallel zu einem laufenden Abruf. Die Abrufe
        // laufen unabhängig weiter, wenn die Frist abläuft.
        val fetches = wanted.filter { removing != it }.map { id -> scope.launch { fetchFullHistory(id) } }
        if (targets.isEmpty() && fetches.isEmpty()) return@launch
        withTimeoutOrNull(REFRESH_TIMEOUT) {
            states.first { s -> targets.all { s[it] is ClusterState.Live || record(it) == null } }
            fetches.forEach { it.join() }
        }
    }

    // Ablage nicht lesbar

    /** Ablage erneut lesen (z. B. nach dem Entsperren); löscht nie etwas. */
    fun retryStore(): Job = scope.launch {
        opened.join()
        if (!mutableLoadFailed.value) return@launch
        if (withContext(env.io) { openStore() }) {
            afterOpen()
            startRealIfForeground()
        }
    }

    /**
     * Ablage zurücksetzen – nur nach ausdrücklicher Bestätigung in der Oberfläche und nur, wenn sie nicht
     * lesbar ist ([StoreStatus.UNAVAILABLE]): Datei und alle `kp.*`-Keystore-Einträge löschen, dann eine
     * leere Ablage anlegen. Danach werden Cluster neu über ihre Einrichtungs-Links hinzugefügt.
     */
    fun resetStore(): Job? {
        if (!opened.isCompleted || mutableStoreStatus.value != StoreStatus.UNAVAILABLE || mutableBusy.value != null) return null
        mutableBusy.value = BusyStep.REMOVING
        return scope.launch {
            val ok = try {
                withContext(env.io) {
                    repo.reset()
                    openStore()
                }
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                mutableStoreStatus.value = repo.status
                mutableProblem.value = Problem.STORE_WRITE
                false
            } finally {
                mutableBusy.value = null
            }
            if (ok) {
                // Wie eine frische Installation: der Verlauf beginnt leer, der Abgleich macht nichts zu „Cluster entfernt“.
                logOp { it.wipe() }
                afterOpen()
                startRealIfForeground()
            }
        }
    }

    // Anmeldung nach Prozess-Tod

    /**
     * Setzt eine Anmeldung fort, deren Prozess starb, während der Browser vorne war: Hinzufügen (Cluster
     * noch nicht gespeichert) oder Neu-Anmelden (Cluster vorhanden). Die Tokens holt der [LoginProvider] aus
     * dem gespeicherten Rücksprung, ohne den Browser erneut zu öffnen.
     */
    fun resumeLogin(config: ClusterConfig): Job = scope.launch {
        opened.join()
        endDemo()
        if (record(config.id) != null) {
            signIn(config.id)?.join()
            return@launch
        }
        if (mutablePending.value?.id != config.id) {
            if (mutablePending.value != null || mutableBusy.value != null) return@launch
            if (records.value.any { it.config.addr == config.addr && it.config.oidc?.issuer == config.issuer }) return@launch
            // Die Push-Wahl der Bestätigung liegt in der Ablage (confirmAdd); ohne Eintrag war sie aus.
            showPending(PendingCluster(config, records.value), push = io { repo.wantedPush(config.id) } != null)
        }
        confirmAdd()?.join()
    }


    // Einladung (wie iOS `AppModel`, Abschnitt Einladung)

    private val mutableAddNotice = MutableStateFlow<String?>(null)

    /** Nach erfolgreichem Einlösen: die Person aus der Antwort, wenn sie sich von `as` im Link unterscheidet. */
    val addNotice: StateFlow<String?> = mutableAddNotice.asStateFlow()

    private val mutableReplacementAcknowledged = MutableStateFlow<UUID?>(null)

    /** Bestätigung, deren Ersetzen eines entzogenen Clusters ausdrücklich bestätigt ist. */
    val replacementAcknowledged: StateFlow<UUID?> = mutableReplacementAcknowledged.asStateFlow()

    private val mutableMaintenanceRuns = MutableStateFlow(0)

    /** Abgeschlossene Wartungsläufe eingeladener Cluster (für Tests: Signal statt Pause). */
    val inviteMaintenanceRuns: StateFlow<Int> = mutableMaintenanceRuns.asStateFlow()

    /** Laufendes Aufräumen nach dem Start (für Tests); `null`, wenn nichts zu tun war oder die Liste nicht lesbar ist. */
    var inviteSweep: Job? = null
        private set

    /** Bestätigungen, deren Einlösen nach dem Senden scheiterte (die Einladung kann verbraucht sein). */
    private val inviteSawUnavailable = HashSet<UUID>()

    /** Cluster mit laufender Wartung, laufendem Wechsel bzw. laufender Prüfung nach `revoked`. */
    private val inviteWork = HashSet<UUID>()
    private val switching = HashSet<UUID>()
    private val revokeChecks = HashSet<UUID>()

    /** `revoked`/abgelaufen, gemeldet während eines Wechsels; ausgewertet erst danach (nur wenn er nicht gelang). */
    private val revokedWhileSwitching = HashMap<UUID, ClusterState>()

    /** „Zugang entzogen“ bzw. „abgelaufen“ steht fest (bis zum nächsten Start des Watchers). */
    private val revokedFinal = HashSet<UUID>()

    /** Letzter Versuch mit dem ausstehenden Zertifikat (Wanduhr). */
    private val lastPendingTry = HashMap<UUID, Instant>()

    /**
     * Letzter Verlängerungsversuch je Cluster im Speicher, gesetzt **vor** dem Speichern: „höchstens einmal am Tag“
     * gilt auch, wenn die Ablage nicht geschrieben werden kann (sonst jeder Puls ein neuer Schlüssel und ein Aufruf).
     */
    private val renewAttempts = HashMap<UUID, Instant>()

    /** Cluster, der gerade entfernt wird (keine Wartung). */
    private var removing: UUID? = null

    private enum class PendingSwitch { NONE, SWITCHED, KEPT, DISCARDED }

    /** Ausdrückliche Zustimmung zum Ersetzen ([PendingCluster.replaces]); `false` nimmt sie zurück. */
    fun acknowledgeReplacement(id: UUID, on: Boolean = true) {
        val p = mutablePending.value ?: return
        if (p.id != id || p.replaces == null || mutableBusy.value != null) return
        mutableReplacementAcknowledged.value = if (on) id else null
    }

    /**
     * Eingeladener Cluster, dessen Zugang entzogen oder abgelaufen ist: nur eine neue Einladung hilft (grau mit
     * Hinweis; „Entfernen“ und „Neue Einladung scannen“).
     */
    fun needsNewInvitation(id: UUID): Boolean {
        if (record(id)?.config?.isInvite != true) return false
        val s = states.value[id]
        return s == ClusterState.AccessRevoked || s == ClusterState.DeviceExpired
    }

    /** Angaben für die Cluster-Einstellungen (aus dem Speicher der Ablage, ohne Keystore oder Netz). */
    fun settingsInfo(id: UUID): ClusterSettingsInfo? {
        val r = (demo.value?.let { clusters.value.firstOrNull { c -> c.id == id }?.record }) ?: record(id) ?: return null
        val chain = if (demo.value == null) repo.chain(id) else null
        val expiry = chain?.notAfter ?: r.deviceNotAfter
        return when (val a = r.config.access) {
            is Access.Oidc -> ClusterSettingsInfo(
                invitePerson = null,
                issuerHost = a.issuer.host ?: a.issuer.toString(),
                deviceId = null,
                certificateExpiry = expiry,
                serial = chain?.chainDer?.firstOrNull()?.let(::serialText),
            )
            is Access.Invite -> ClusterSettingsInfo(a.person, null, a.deviceId.take(8), expiry, null)
        }
    }

    /**
     * Doppelt ist (wie bei OIDC: Adresse + Aussteller) ein schon per Einladung eingerichteter Cluster mit derselben
     * Agent-Adresse. Eine Einladung neben einem OIDC-Cluster desselben Agenten ist erlaubt (andere Identität). Ist der
     * eingeladene Cluster entzogen oder abgelaufen, ersetzt ihn die neue Einladung (nach Zustimmung und Einlösen).
     */
    private fun addInvite(parsed: io.github.marcobockelbrink.kubepulse.core.ParsedSetupLink) {
        val same = records.value.filter { it.config.isInvite && it.config.addr == parsed.addr }
        val replaceable = same.firstOrNull { needsNewInvitation(it.id) }
        if (same.isNotEmpty() && (replaceable == null || same.size > 1)) {
            mutableProblem.value = Problem.DUPLICATE
            return
        }
        mutableReplacementAcknowledged.value = null
        mutableAddNotice.value = null
        showPending(PendingCluster.invite(parsed, replaceable))
    }

    /**
     * Einladung bestätigt: Server über die CA aus dem Link prüfen (wie v2), einlösen, speichern. Kein Anmeldefenster,
     * kein Token. Fehler in der Fortschrittskarte, die Bestätigung bleibt (bei `access_denied` hilft derselbe Link nach
     * der Freigabe). Ersetzen eines entzogenen Clusters nur nach ausdrücklicher Zustimmung.
     */
    private fun confirmInvite(p: PendingCluster): Job? {
        val invite = p.invite ?: return null
        if (mutableBusy.value != null || mutableUnbound.value != null || !listReadable()) return null
        if (p.replaces != null && mutableReplacementAcknowledged.value != p.id) return null
        val pushChoice = if (pushInBuild && mutableAddPush.value) {
            mutablePushDefaults.value.takeIf { it.anyOn } ?: PushSwitches.DEFAULT_NEW
        } else {
            null
        }
        mutableBusy.value = BusyStep.REGISTERING
        mutableAddNotice.value = null
        mutableAddProgress.value = AddProgress.CheckingServer
        return scope.launch {
            var config = p.config
            try {
                config = config.copy(serverCaDer = io { env.serverCaFetcher.fetch(config.enrollAddr, p.caSha256) })
            } catch (e: CancellationException) {
                mutableBusy.value = null
                mutableAddProgress.value = null
                throw e
            } catch (e: ServerCaFetchException) {
                mutableBusy.value = null
                if (e is ServerCaFetchException.Unreachable) {
                    mutableAddProgress.value = AddProgress.Failed(Problem.INVITE_UNREACHABLE)
                } else {
                    // Wie v2: der Link passt nicht zu diesem Agenten (möglicher Angriff), kein „Erneut versuchen“.
                    mutableAddProgress.value = null
                    mutablePending.value = null
                    mutableProblem.value = if (e is ServerCaFetchException.Mismatch) Problem.CA_MISMATCH else Problem.CA_NOT_SENT
                }
                return@launch
            } catch (e: Exception) {
                mutableBusy.value = null
                mutableAddProgress.value = AddProgress.Failed(Problem.of(e))
                return@launch
            }
            mutableAddProgress.value = AddProgress.Redeeming
            var outcome: AddProgress? = null
            var sent = false
            try {
                io { repo.setWantedPush(config.id, pushChoice) }
                // Vermerk vor dem Einlösen, synchron; gelöscht erst, wenn die Liste gespeichert ist. Ein Rest nach Fehler
                // oder Absturz verschwindet beim nächsten Start (sweepInviteLeftovers).
                io { env.inviteMarker.add(config.id) }
                val r = io { identities.redeem(config, invite.id, invite.code) { sent = true } }
                // Maßgeblich ist die Person aus der Antwort des Agenten, nicht `as` aus dem Link.
                val redeemed = config.copy(access = Access.Invite(r.person, r.deviceId))
                finishInvite(redeemed, r, p.replaces)
                runCatching { io { env.inviteMarker.remove(config.id.toString()) } }
                inviteSawUnavailable -= p.id
                mutableReplacementAcknowledged.value = null
                if (r.person != invite.person) mutableAddNotice.value = r.person
                if (registrar != null && repo.wantedPush(redeemed.id) != null) scope.launch { applyWantedPush(redeemed.id) }
                outcome = AddProgress.Done
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                outcome = AddProgress.Failed(inviteProblem(e, afterUnavailable = p.id in inviteSawUnavailable))
                if (inviteMayBeUsed(e, sent)) inviteSawUnavailable += p.id
                forgetWantedPush(config.id)
            } finally {
                mutableBusy.value = null
                outcome?.let { mutableAddProgress.value = it }
            }
        }
    }

    /**
     * Speichern nach dem Einlösen: Cluster und Kette (mit dem Alias ihres Schlüssels) in **einem** Schreibvorgang,
     * beim Ersetzen samt Entfernen des alten Clusters. Scheitert das, werden die neuen Schlüssel gelöscht.
     */
    private suspend fun finishInvite(config: ClusterConfig, r: RedeemedInvite, replaces: UUID?) {
        if (!repo.isOpen) throw StoreUnavailable()
        val record = ClusterRecord(config, env.clock.instant(), r.chain.notAfter, signedInAs = null, push = null)
        val old = replaces?.let { record(it) }
        // Ein beim Löschen übrig bleibender alter Schlüssel wird beim nächsten Start gefegt (nur mit Vermerk).
        val oldMarked = old?.let { o -> runCatching { io { env.inviteMarker.add(o.id) } }.isSuccess } ?: true
        var notificationTag: String? = null
        try {
            io {
                notificationTag = old?.let { repo.pushConfig(it.id)?.clusterId }
                repo.putCluster(record, r.chain, replacing = old?.id, now = env.clock.instant())
            }
        } catch (e: Exception) {
            runCatching { io { identities.remove(config.id) } }
            old?.let { o -> runCatching { io { env.inviteMarker.remove(o.id.toString()) } } }
            throw e
        }
        // Sofort nach dem Speichern und vor jedem weiteren Warten: die Liste im Speicher ist die gespeicherte.
        records.value = repo.records()
        mutablePending.value = null
        if (old != null) {
            discardWatcher(old.id)
            removeEvents(old.id)
            fetchedPush.update { it - old.id }
            val gone = runCatching { io { identities.remove(old.id) } }.getOrDefault(false)
            if (gone) {
                runCatching { io { env.inviteMarker.remove(old.id.toString()) } }
            } else if (!oldMarked) {
                // Weder gelöscht noch vermerkt: nicht still bleiben (wie beim Entfernen).
                mutableProblem.value = Problem.STORE_WRITE
            }
            notificationTag?.let { tag -> runCatching { io { env.push?.notifications?.cancel(tag) } } }
            launchPushSync()
        }
        recordEvents(listOf(LogKind.CLUSTER_ADDED, LogKind.DEVICE_ENROLLED), record.id)
        if (active) startWatcher(record)
    }

    /** Eingeladenen Cluster entfernen: kein Abmelden beim Anmeldedienst, nur Ablage und eigene Schlüssel. */
    private fun removeInvite(target: ClusterRecord): Job {
        val id = target.id
        removing = id
        return scope.launch {
            try {
                quietStop(id)
                var notificationTag: String? = null
                try {
                    // Scheitert das Löschen der Schlüssel danach, räumt der nächste Start auf.
                    io { env.inviteMarker.add(id) }
                    io {
                        notificationTag = repo.pushConfig(id)?.clusterId
                        repo.removeCluster(id, env.clock.instant())
                    }
                } catch (e: CancellationException) {
                    throw e
                } catch (_: Exception) {
                    runCatching { io { env.inviteMarker.remove(id.toString()) } }
                    mutableProblem.value = Problem.STORE_WRITE
                    if (active) startWatcher(target)
                    return@launch
                }
                // Vermerk erst löschen, wenn alle Schlüssel weg sind und kein Verlängern mehr läuft; sonst fegt der nächste Start.
                if (runCatching { io { identities.remove(id) } }.getOrDefault(false)) runCatching { io { env.inviteMarker.remove(id.toString()) } }
                notificationTag?.let { tag -> runCatching { io { env.push?.notifications?.cancel(tag) } } }
                discardWatcher(id)
                records.value = repo.records()
                removeEvents(id)
                fetchedPush.update { it - id }
                mutableSettings.update { it - id }
                launchPushSync()
            } finally {
                removing = null
                mutableBusy.value = null
            }
        }
    }

    /** Nach dem Lesen der Ablage: Reste unterbrochener Einlösungen fegen, Abläufe aus den gespeicherten Ketten übernehmen. */
    private suspend fun afterOpen() {
        sweepRemovedClusters()
        sweepInviteLeftovers()
        for (r in records.value.filter { it.config.isInvite }) refreshExpiry(r.id)
    }

    /**
     * Vermerkte Einlösungen, deren Cluster nicht in der gelesenen Liste steht, verlieren ihre Schlüssel. Bekannte
     * Cluster werden nie angefasst (nur der Vermerk fällt weg); ohne lesbare Liste geschieht nichts. Ein unlesbarer
     * Eintrag fällt allein weg; scheitert das Löschen, bleibt der Eintrag für den nächsten Start.
     */
    private fun sweepInviteLeftovers() {
        if (mutableLoadFailed.value || !repo.isOpen) return
        val marker = env.inviteMarker
        val entries = runCatching { marker.entries() }.getOrDefault(emptyList())
        if (entries.isEmpty()) return
        val known = records.value.map { it.id }.toSet()
        inviteSweep = workScope.launch {
            for (entry in entries) {
                val id = runCatching { UUID.fromString(entry) }.getOrNull()
                if (id == null || id.toString() != entry) {
                    runCatching { marker.remove(entry) }
                    continue
                }
                if (id !in known) {
                    try {
                        identities.sweep(id)
                    } catch (e: CancellationException) {
                        throw e
                    } catch (_: Exception) {
                        continue
                    }
                }
                runCatching { marker.remove(entry) }
            }
        }
    }

    /**
     * Ablauf des gespeicherten aktuellen Zertifikats in den Datensatz übernehmen (die Liste kann veraltet sein, wenn
     * ihr Speichern nach einem Wechsel scheiterte). `null`, wenn nicht lesbar.
     */
    private suspend fun refreshExpiry(id: UUID): Instant? {
        val notAfter = try {
            io { identities.currentNotAfter(id) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            null
        } ?: return null
        val r = record(id) ?: return notAfter
        if (r.deviceNotAfter != notAfter) saveRecord(id) { it.copy(deviceNotAfter = notAfter) }
        return notAfter
    }

    /**
     * Datensatz von [id] mit [change] ändern und speichern (bestmöglich), dann die Liste im Speicher erneuern.
     * [change] wirkt auf den gespeicherten aktuellen Stand, nie auf eine ältere Kopie: So überschreibt die Wartung
     * keine gleichzeitige Umbenennung und umgekehrt. `false`: nicht gespeichert, die Liste zeigt weiter den alten
     * Stand. Hintergrund-Daten (Ablauf, Versuchszeit) kommen beim nächsten Vorgang wieder; was die Nutzerin selbst
     * ändert, meldet der Aufrufer ([saveNameChange]).
     */
    private suspend fun saveRecord(id: UUID, change: (ClusterRecord) -> ClusterRecord): Boolean {
        val saved = try {
            io { repo.updateRecord(id, change) }
            true
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            false
        }
        records.value = repo.records()
        return saved
    }

    /** Neuen Namen speichern; scheitert das, bleibt der alte Name und es gibt einen Hinweis (wie iOS). */
    private suspend fun saveNameChange(target: ClusterRecord, name: String) {
        if (!saveRecord(target.id) { it.copy(config = it.config.copy(name = name)) }) mutableProblem.value = Problem.STORE_WRITE
    }

    /**
     * Zustand aus dem Watcher übernehmen; eingeladene Cluster prüfen `revoked` bzw. ein abgelaufenes Zertifikat erst
     * gegen ein ausstehendes; ein Puls stößt ihre Wartung an.
     */
    private fun mirror(s: ClusterState, id: UUID) {
        observe(s, id)
        if (record(id)?.config?.isInvite == true) {
            when (s) {
                ClusterState.AccessRevoked, ClusterState.DeviceExpired -> {
                    currentCertRefused(id, s)
                    return
                }
                is ClusterState.Live -> {
                    revokedFinal -= id
                    states.update { it + (id to s) }
                    inviteMaintenance(id)
                    return
                }
                else -> Unit
            }
        }
        if (id in revokedFinal) return
        // Verbindung verloren: beim Relay nachfragen, ob der Cluster schläft oder sich abgemeldet hat.
        val before = states.value[id]
        states.update { it + (id to s) }
        if (s == ClusterState.NoConnection && before != null && before != ClusterState.NoConnection) refreshRelayState(id, force = true)
    }

    /**
     * Wartung eines eingeladenen Clusters bei jedem Puls (nur im Vordergrund): ein ausstehendes neues Zertifikat
     * versuchen (höchstens je [PENDING_RETRY_INTERVAL]), sonst verlängern, wenn fällig.
     */
    private fun inviteMaintenance(id: UUID) {
        if (!active || id in inviteWork || id in switching || removing == id) return
        inviteWork += id
        scope.launch {
            try {
                runInviteMaintenance(id)
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                // Nächster Puls versucht es wieder.
            } finally {
                inviteWork -= id
                mutableMaintenanceRuns.update { it + 1 }
            }
        }
    }

    private suspend fun runInviteMaintenance(id: UUID) {
        if (record(id) == null) return
        val now = env.clock.instant()
        // Maßgeblich ist der Ablauf des gespeicherten Zertifikats (nicht nur die Liste).
        val notAfter = refreshExpiry(id)
        val r = record(id) ?: return
        if (io { identities.pending(id) } != null) {
            val last = lastPendingTry[id]
            if (last != null && !now.isBefore(last) && Duration.between(last, now) < PENDING_RETRY_INTERVAL) return
            // Verworfen (eigenes ausstehendes `revoked`): mit dem alten weiter, am nächsten Tagesslot neu verlängern.
            trySwitchToPending(id)
            return
        }
        val lastAttempt = listOfNotNull(r.renewAttemptAt, renewAttempts[id]).maxOrNull()
        val due = r.copy(deviceNotAfter = notAfter ?: r.deviceNotAfter, renewAttemptAt = lastAttempt).inviteRenewalDue(now)
        if (!due) return
        // Erst den Versuch vermerken, im Speicher vor dem Schreiben (auch wenn die Antwort verloren geht oder das
        // Speichern scheitert: morgen wieder).
        renewAttempts[id] = now
        saveRecord(id) { it.copy(renewAttemptAt = now) }
        try {
            io { identities.renew(id) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            return // altes Paar bleibt; nächster Versuch frühestens morgen
        }
        trySwitchToPending(id)
    }

    /** Ein Wechselversuch; ein `revoked` des alten während des Versuchs wird danach ausgewertet, wenn er nicht gelang. */
    private suspend fun trySwitchToPending(id: UUID): PendingSwitch {
        val r = record(id) ?: return PendingSwitch.KEPT
        if (!r.config.isInvite || id in switching) return PendingSwitch.KEPT
        switching += id
        val result = try {
            switchToPending(r)
        } finally {
            switching -= id
        }
        revokedWhileSwitching.remove(id)?.let { refused -> if (result != PendingSwitch.SWITCHED) currentCertRefused(id, refused) }
        return result
    }

    /**
     * Ein Aufruf mit dem ausstehenden Zertifikat. Gelingt er, gilt es beim Agenten: hier zum aktuellen machen (alten
     * Schlüssel löschen), alte Verbindung schließen, neu verbinden. `Unavailable` (oder `revoked` kurz nach dem
     * Verlängern: auf dieser Replika noch nicht sichtbar) → beim alten bleiben, später erneut. `revoked` später →
     * ausstehendes Zertifikat und Schlüssel verwerfen.
     */
    private suspend fun switchToPending(r: ClusterRecord): PendingSwitch {
        val id = r.id
        val pending = try {
            io { identities.pending(id) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            // Nicht entscheidbar (z. B. Keystore gerade nicht bereit): nie „Zugang entzogen“, später erneut.
            return PendingSwitch.KEPT
        } ?: return PendingSwitch.NONE
        val now = env.clock.instant()
        lastPendingTry[id] = now
        try {
            io { identities.probe(r.config, pending.identity) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: InviteException.Revoked) {
            if (Duration.between(pending.receivedAt, now) < PENDING_GRACE) return PendingSwitch.KEPT
            runCatching { io { identities.dropPending(id) } }
            return PendingSwitch.DISCARDED
        } catch (_: Exception) {
            return PendingSwitch.KEPT
        }
        val notAfter = try {
            io { identities.promote(id) }
        } catch (e: CancellationException) {
            throw e
        } catch (_: Exception) {
            return PendingSwitch.KEPT
        }
        val enrolledAt = env.clock.instant()
        saveRecord(id) { it.copy(deviceNotAfter = notAfter, enrolledAt = enrolledAt, renewAttemptAt = null) }
        recordEvents(listOf(LogKind.DEVICE_RENEWED), id)
        renewAttempts -= id
        lastPendingTry -= id
        // Alte Verbindung schließen: ihr Stream endet beim Agenten mit `revoked`; der verworfene Beobachter meldet
        // keinen Zustand mehr, angezeigt wird nur der neue.
        dropWatcher(id)
        restartWatcher(id)
        return PendingSwitch.SWITCHED
    }

    /**
     * Der Watcher meldet `revoked` bzw. ein abgelaufenes aktuelles Zertifikat: liegt ein ausstehendes vor, dieses
     * einmal versuchen, bevor [final] („Zugang entzogen“ bzw. „abgelaufen – neue Einladung“) gilt.
     */
    private fun currentCertRefused(id: UUID, final: ClusterState) {
        if (id in switching) {
            revokedWhileSwitching[id] = final
            return
        }
        if (id in revokeChecks) return
        revokeChecks += id
        states.update { it + (id to ClusterState.NoConnection) }
        scope.launch {
            try {
                val r = record(id) ?: return@launch
                if (id in switching) {
                    revokedWhileSwitching[id] = final
                    return@launch
                }
                switching += id
                val result = try {
                    switchToPending(r)
                } finally {
                    switching -= id
                    revokedWhileSwitching -= id
                }
                when (result) {
                    PendingSwitch.SWITCHED -> Unit
                    PendingSwitch.NONE, PendingSwitch.DISCARDED -> finalRefused(id, final)
                    // Nicht entscheidbar (z. B. nicht erreichbar): „keine Verbindung“, nächster Versuch beim nächsten
                    // Start des Watchers (Vordergrund, Ziehen).
                    PendingSwitch.KEPT -> states.update { it + (id to ClusterState.NoConnection) }
                }
            } finally {
                revokeChecks -= id
            }
        }
    }

    private fun finalRefused(id: UUID, final: ClusterState) {
        if (record(id) == null) return
        revokedFinal += id
        states.update { it + (id to final) }
    }

    override fun onCleared() {
        watchers.values.forEach { it.watcher.stop() }
        demo.value?.driver?.stop()
    }


    /**
     * Öffnet die Ablage. Steht als letzte Eigenschaft der Klasse: `openStore` und `afterOpen` laufen sonst womöglich
     * (auf IO bzw. Main, parallel zum Konstruktor, siehe `ModelHost`) los, bevor weiter unten deklarierte Felder gesetzt
     * sind, und ein späterer Initialisierer überschriebe dann z. B. einen schon gestarteten Job mit `null`.
     */
    private val opened: Job = this.scope.launch { if (withContext(env.io) { openStore() }) afterOpen() }

    internal companion object {
        /** Ohne Anlass fragt die App den Stand eines Clusters beim Relay höchstens so oft ab. */
        val RELAY_STATE_INTERVAL: Duration = Duration.ofSeconds(60)

        /** So oft wird eine offene Push-Wahl ohne FCM-Token (keine Play-Dienste) versucht, dann verworfen. */
        const val MAX_FCM_ATTEMPTS = 3

        /** Wie iOS `refreshTimeout`. */
        val REFRESH_TIMEOUT = 5.seconds

        /** Agent-Verlauf höchstens so oft je Cluster abrufen (wie iOS `eventFetchInterval`). */
        val EVENT_FETCH_INTERVAL: Duration = Duration.ofSeconds(60)

        /** Teil-Abrufe beginnen so viel vor dem jüngsten gespeicherten Wechsel (wie iOS `eventFetchOverlap`). */
        val EVENT_FETCH_OVERLAP: Duration = Duration.ofSeconds(120)

        /** Ausstehendes Zertifikat erst nach so langer Zeit (ohne Erfolg) erneut versuchen. */
        val PENDING_RETRY_INTERVAL: Duration = Duration.ofSeconds(60)

        /** `revoked` auf dem eigenen ausstehenden Zertifikat zählt erst danach (der Agent nimmt 3 min). */
        val PENDING_GRACE: Duration = Duration.ofMinutes(5)

        /**
         * Kann die Einladung schon verbraucht sein? Entscheidet der Stand des Versuchs: nur wenn `RedeemInvitation`
         * gesendet wurde ([sent]), und dann bei jedem Fehler außer den eindeutigen Antworten `invite_invalid`,
         * `access_denied` und „Agent zu alt“ (auch bei abgelehnter Kette und gescheitertem Speichern).
         */
        fun inviteMayBeUsed(e: Throwable, sent: Boolean): Boolean = sent && when (e) {
            is InviteException.Invalid, is InviteException.AccessDenied, is InviteException.NotSupported,
            is InviteException.AppTooOld, is InviteException.NotSent -> false
            else -> true
        }

        /** Meldung zu einem gescheiterten Einlösen; `invite_invalid` nach einem abgebrochenen Versuch mit dem Hinweis auf eine neue Einladung. */
        fun inviteProblem(e: Throwable, afterUnavailable: Boolean): Problem = when (e) {
            is InviteException.Invalid -> if (afterUnavailable) Problem.INVITE_USED else Problem.INVITE_INVALID
            else -> Problem.of(e)
        }

        /** Seriennummer wie Go `big.Int.Text(16)`: Kleinbuchstaben, ohne führende Nullen. */
        fun serialText(leafDer: ByteArray): String? = try {
            (CertificateFactory.getInstance("X.509").generateCertificate(ByteArrayInputStream(leafDer)) as X509Certificate)
                .serialNumber.toString(16)
        } catch (_: Exception) {
            null
        }

        /** `true` nur, wenn beide ID-Tokens eine Sitzung (`sid`) nennen und sie sich unterscheiden. */
        fun separateSessions(a: Tokens, b: Tokens?): Boolean {
            val sa = IdTokenClaims.sessionId(a.idToken) ?: return false
            val sb = IdTokenClaims.sessionId(b?.idToken) ?: return false
            return sa != sb
        }
    }
}
