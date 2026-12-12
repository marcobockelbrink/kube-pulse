package io.github.marcobockelbrink.kubepulse.model

import androidx.lifecycle.ViewModel
import androidx.lifecycle.viewModelScope
import io.github.marcobockelbrink.kubepulse.agent.ClientIdentity
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.ClusterState
import io.github.marcobockelbrink.kubepulse.core.Light
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.ServerCaFetchException
import io.github.marcobockelbrink.kubepulse.core.SetupLink
import io.github.marcobockelbrink.kubepulse.core.demo.DemoDriver
import io.github.marcobockelbrink.kubepulse.core.light
import io.github.marcobockelbrink.kubepulse.core.oidc.OidcException
import io.github.marcobockelbrink.kubepulse.core.oidc.TokenManager
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import io.github.marcobockelbrink.kubepulse.agent.PushAvailability
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushError
import io.github.marcobockelbrink.kubepulse.core.push.PushException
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
import java.io.IOException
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

    private val mutablePushDefaults = MutableStateFlow(PushSwitches.DEFAULT_NEW)

    /** Voreinstellung der Push-Schalter neuer Cluster (ab Werk Rot an, Rest aus; in der Ablage gespeichert). */
    val pushDefaults: StateFlow<PushSwitches> = mutablePushDefaults.asStateFlow()

    private val records = MutableStateFlow<List<ClusterRecord>>(emptyList())
    private val states = MutableStateFlow<Map<UUID, ClusterState>>(emptyMap())
    private val ticks = MutableStateFlow(0L)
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

    val isDemo: StateFlow<Boolean> = demo.map { it != null }.stateIn(this.scope, SharingStarted.Eagerly, false)

    /** Angezeigte Cluster (echt oder Demo), schlimmster zuerst, dann nach Name. */
    val clusters: StateFlow<List<ClusterRow>> = demo.flatMapLatest { d -> d?.rows() ?: realRows() }
        .stateIn(this.scope, SharingStarted.Eagerly, emptyList())

    /** Gesamtampel der angezeigten Cluster; ohne Cluster grau. */
    val overall: StateFlow<Light> = clusters.map { rows -> rows.maxOfOrNull { it.light } ?: Light.GREY }
        .stateIn(this.scope, SharingStarted.Eagerly, Light.GREY)

    // Push

    private val registrar: PushRegistrar? = env.push?.let { PushRegistrar(env.repository, it.relay, it.fcm, env.clock) }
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

    /** Versuche je Cluster, bei denen es kein FCM-Token gab (nur auf [scope], nicht gespeichert). */
    private val fcmMisses = HashMap<UUID, Int>()
    private var heldLogin: Pair<ClusterConfig, Tokens>? = null

    /** App im Vordergrund (vom Lebenszyklus gemeldet). */
    private var foreground = false

    /** Watcher des echten Modells laufen. */
    private var active = false
    private var ticker: Job? = null

    private val opened: Job = this.scope.launch { withContext(env.io) { openStore() } }

    private class Watching(val watcher: PulseWatcher, val collector: Job)

    private inner class DemoSession(val driver: DemoDriver) {
        val push = MutableStateFlow<Map<UUID, PushSwitches>>(emptyMap())

        fun rows(): Flow<List<ClusterRow>> = combine(driver.clusters, push, ticks) { list, switches, _ ->
            sortRows(
                list.map { c ->
                    ClusterRecord(c.config, c.enrolledAt, c.deviceNotAfter, c.signedInAs, switches[c.config.id] ?: mutablePushDefaults.value) to c.state
                },
            )
        }
    }

    private fun realRows(): Flow<List<ClusterRow>> = combine(records, states, ticks) { list, s, _ ->
        sortRows(list.map { it to (s[it.id] ?: ClusterState.NoConnection) })
    }

    private fun sortRows(items: List<Pair<ClusterRecord, ClusterState>>): List<ClusterRow> {
        val now = env.clock.instant()
        return items.map { (r, s) -> ClusterRow(r, s, light(s, now)) }
            .sortedWith(compareByDescending<ClusterRow> { it.light }.thenBy(String.CASE_INSENSITIVE_ORDER) { it.name })
    }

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
        }
        return ok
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

    private fun hasCluster(issuer: String) = records.value.any { it.config.issuer.toString() == issuer }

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
        watchers.values.forEach { it.watcher.stop() }
    }

    private suspend fun startRealIfForeground() {
        if (!foreground || active) return
        opened.join()
        if (mutableLoadFailed.value) withContext(env.io) { openStore() } // Start vor dem ersten Entsperren o. Ä.
        if (mutableLoadFailed.value || !foreground || demo.value != null) return
        active = true
        records.value.forEach { startWatcher(it) }
        launchPushSync() // Offenes beim Relay nachholen (Abmeldungen, neues Token)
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
    fun startDemo() {
        if (demo.value != null) return
        val driver = DemoDriver(scope, env.clock)
        driver.start()
        demo.value = DemoSession(driver)
    }

    /** Beendet die Demo und verwirft ihre Daten (auch die Push-Schalter). */
    fun endDemo() {
        val d = demo.value ?: return
        d.driver.stop()
        demo.value = null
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
        // v3 (Einladung) ist in diesem Schritt noch nicht in der App-Oberfläche; nie über OIDC laufen lassen.
        if (parsed.invite != null) {
            mutableProblem.value = Problem.INVALID_LINK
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
        mutablePending.value = null
        mutableAddProgress.value = null
    }

    /** Fortschrittskarte schließen. */
    fun clearAddProgress() {
        if (mutableBusy.value == null) mutableAddProgress.value = null
    }

    /**
     * Nach Bestätigung: frische Anmeldung, Gerät registrieren, Cluster speichern. Liefert der
     * Anmeldedienst beim ersten Cluster seines Issuers ein ungebundenes Token, wartet die Übernahme auf
     * [confirmUnbound]/[cancelUnbound].
     */
    fun confirmAdd(): Job? {
        val p = mutablePending.value ?: return null
        if (p.conflict != null || mutableBusy.value != null || mutableUnbound.value != null || !listReadable()) return null
        // Push-Wahl jetzt festhalten (Einwilligung mit „Weiter“): an = die ganze Voreinstellung; ist die ganz
        // aus, Rot (wie die Beschriftung des Schalters).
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
                watchers[id]?.watcher?.stop()
                stopped = true
                val chain = withContext(env.io) { env.enroller.enroll(config, t.accessToken, t.idToken, env.keys.existing(issuer)) }
                val old = io { tokens.store(issuer, t) }
                fresh = null
                old?.let { replaced = it to t }
                val current = record(id) ?: target
                val updated = current.copy(
                    enrolledAt = env.clock.instant(),
                    deviceNotAfter = chain.notAfter,
                    signedInAs = IdTokenClaims.displayName(t.idToken) ?: current.signedInAs,
                )
                io { repo.putCluster(updated, StoredChain(chain.chainDer, chain.notAfter)) }
                records.value = repo.records()
                outcome = AddProgress.Done
                // Neue Tokens gelten für alle Cluster des Issuers: deren Watcher neu starten.
                records.value.filter { it.config.issuer.toString() == issuer }.forEach { restartWatcher(it.id) }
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
     * Entfernt den Cluster samt Kette und Push-Eintrag. War es der letzte Cluster seines Issuers, zuerst
     * beim Issuer abmelden (Widerruf, Tokens und Zustimmung löschen), danach den Schlüssel des Issuers.
     * In der Demo wirkungslos.
     */
    fun remove(id: UUID): Job? {
        if (demo.value != null) return null
        val target = record(id) ?: return null
        if (mutableBusy.value != null || !listReadable()) return null
        mutableBusy.value = BusyStep.REMOVING
        return scope.launch {
            try {
                watchers[id]?.watcher?.stop()
                val issuer = target.config.issuer.toString()
                val last = records.value.none { it.id != id && it.config.issuer.toString() == issuer }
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
                fetchedPush.update { it - id }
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
                val turningOn = (switches.red && !before.red) || (switches.yellow && !before.yellow) || (switches.green && !before.green)
                if (turningOn && !ensureNotifications()) {
                    mutableProblem.value = Problem.NOTIFICATIONS_OFF
                    return@launch
                }
                val cfg = io { repo.pushConfig(id) } ?: fetchPushConfig(id) ?: run {
                    (fetchedPush.value[id] as? PushState.Failed)?.let { mutableProblem.value = it.problem }
                    return@launch
                }
                io { reg.apply(id, cfg, switches) }.onFailure { mutableProblem.value = Problem.of(it) }
                records.value = repo.records()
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
        val issuer = r.config.issuer.toString()
        val stored = io { repo.pushConfig(id) }
        if (stored == null) fetchedPush.update { it + (id to PushState.Loading) }
        val availability = try {
            val token = accessToken(issuer, false)
            io { source.fetch(r.config, identity(id, issuer), token) }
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
            } catch (e: CancellationException) {
                throw e
            } catch (_: Exception) {
                // Nächster Vordergrund oder nächstes Token versucht es wieder.
            }
        }
    }

    // Watcher

    private fun startWatcher(record: ClusterRecord) {
        val w = watcher(record) ?: return
        w.start()
    }

    private fun restartWatcher(id: UUID) {
        if (!active) return
        record(id)?.let { startWatcher(it) }
    }

    private fun discardWatcher(id: UUID) {
        watchers.remove(id)?.let {
            it.watcher.stop()
            it.collector.cancel()
        }
        states.update { it - id }
    }

    private fun watcher(record: ClusterRecord): PulseWatcher? {
        watchers[record.id]?.let { return it.watcher }
        val sources = env.pulseSources ?: return null
        val id = record.id
        val config = record.config
        val issuer = config.issuer.toString()
        val source = object : PulseSource {
            override suspend fun open(token: String): Flow<PulseSnapshot> =
                io { sources.source(config, identity(id, issuer)).open(token) }.flowOn(env.io)
        }
        val w = PulseWatcher(
            source = source,
            tokens = { force -> accessToken(issuer, force) },
            chainValid = { chainValid(id, issuer) },
            scope = workScope, // Prüfungen, Token, TLS-Aufbau nie auf Main
            clock = env.clock,
            random = env.random,
            timeSource = env.timeSource,
        )
        val collector = scope.launch { w.state.collect { s -> states.update { it + (id to s) } } }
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

    private fun identity(id: UUID, issuer: String): ClientIdentity = mapDeviceKeyErrors {
        val chain = repo.chain(id) ?: throw DeviceKeyLost()
        ClientIdentity(chain.chainDer, env.keys.privateKey(issuer))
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
        val targets = (ids ?: records.value.map { it.id }).filter { record(it) != null && states.value[it] !is ClusterState.Live }
        targets.forEach { id -> watchers[id]?.watcher?.start() }
        if (targets.isEmpty()) return@launch
        withTimeoutOrNull(REFRESH_TIMEOUT) {
            states.first { s -> targets.all { s[it] is ClusterState.Live || record(it) == null } }
        }
    }

    // Ablage nicht lesbar

    /** Ablage erneut lesen (z. B. nach dem Entsperren); löscht nie etwas. */
    fun retryStore(): Job = scope.launch {
        opened.join()
        if (!mutableLoadFailed.value) return@launch
        if (withContext(env.io) { openStore() }) startRealIfForeground()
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
            if (ok) startRealIfForeground()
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
            if (records.value.any { it.config.addr == config.addr && it.config.issuer == config.issuer }) return@launch
            // Die Push-Wahl der Bestätigung liegt in der Ablage (confirmAdd); ohne Eintrag war sie aus.
            showPending(PendingCluster(config, records.value), push = io { repo.wantedPush(config.id) } != null)
        }
        confirmAdd()?.join()
    }

    override fun onCleared() {
        watchers.values.forEach { it.watcher.stop() }
        demo.value?.driver?.stop()
    }

    internal companion object {
        /** So oft wird eine offene Push-Wahl ohne FCM-Token (keine Play-Dienste) versucht, dann verworfen. */
        const val MAX_FCM_ATTEMPTS = 3

        /** Wie iOS `refreshTimeout`. */
        val REFRESH_TIMEOUT = 5.seconds

        /** `true` nur, wenn beide ID-Tokens eine Sitzung (`sid`) nennen und sie sich unterscheiden. */
        fun separateSessions(a: Tokens, b: Tokens?): Boolean {
            val sa = IdTokenClaims.sessionId(a.idToken) ?: return false
            val sb = IdTokenClaims.sessionId(b?.idToken) ?: return false
            return sa != sb
        }
    }
}
