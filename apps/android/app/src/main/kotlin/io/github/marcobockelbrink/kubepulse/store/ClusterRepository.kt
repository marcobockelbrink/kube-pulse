package io.github.marcobockelbrink.kubepulse.store

import io.github.marcobockelbrink.kubepulse.core.Access
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState
import io.github.marcobockelbrink.kubepulse.core.push.CertThreshold
import io.github.marcobockelbrink.kubepulse.core.push.NodeThreshold
import io.github.marcobockelbrink.kubepulse.core.push.SupportThreshold
import io.github.marcobockelbrink.kubepulse.core.push.CveThreshold
import io.github.marcobockelbrink.kubepulse.core.push.PushClusterConfig
import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonArray
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import java.io.IOException
import java.net.URI
import java.net.URISyntaxException
import java.security.SecureRandom
import java.time.Duration
import java.time.Instant
import java.util.Base64
import java.util.UUID

/**
 * Gespeicherter Cluster: Einrichtung plus Anzeige-Angaben zur Geräte-Registrierung (wie
 * `ClusterRecord` in iOS). Kette, Tokens und Push-Schlüssel liegen getrennt in derselben Ablage.
 *
 * @property signedInAs Name aus dem ID-Token (ungeprüft, nur Anzeige); nie protokollieren.
 * @property push Push-Schalter; `null` = nie eingestellt (ältere Einträge) = aus.
 * @property renewAttemptAt nur Einladung: letzter Verlängerungsversuch (lokale Uhr; höchstens einer am Tag).
 */
data class ClusterRecord(
    val config: ClusterConfig,
    val enrolledAt: Instant,
    val deviceNotAfter: Instant,
    val signedInAs: String?,
    val push: PushSwitches?,
    val renewAttemptAt: Instant? = null,
) {
    val id: UUID get() = config.id

    /** Nur OIDC: ab Tag 20 der Kettenlaufzeit um eine neue Anmeldung bitten (wie iOS). Eingeladene Geräte verlängern selbst. */
    fun needsRenewal(now: Instant): Boolean = !config.isInvite && !now.isBefore(enrolledAt.plus(RENEWAL_AFTER))

    /**
     * Einladung: Verlängern ist fällig, wenn weniger als 20 Tage übrig sind und der letzte Versuch mindestens einen
     * Tag zurückliegt (Betrag: auch bei zurückgestellter Uhr), wie iOS `inviteRenewalDue`.
     */
    fun inviteRenewalDue(now: Instant): Boolean {
        if (!config.isInvite || !Duration.between(now, deviceNotAfter).minus(INVITE_RENEW_BEFORE).isNegative) return false
        val last = renewAttemptAt ?: return true
        return Duration.between(last, now).abs() >= INVITE_RENEW_EVERY
    }

    override fun toString(): String = "ClusterRecord(id=$id)"

    companion object {
        val RENEWAL_AFTER: Duration = Duration.ofDays(20)

        /** Verlängern, sobald weniger als 20 Tage übrig sind … */
        val INVITE_RENEW_BEFORE: Duration = Duration.ofDays(20)

        /** … höchstens einmal am Tag (der Agent erlaubt eine Verlängerung je 10 Minuten). */
        val INVITE_RENEW_EVERY: Duration = Duration.ofDays(1)
    }
}

/**
 * Gerätekette eines Clusters (`[leaf, enrollment CA]`, DER) und ihr Ablauf.
 *
 * @property keyAlias nur Einladung: Keystore-Alias des Schlüssels zu diesem Zertifikat (der Datensatz nennt ihn,
 *   weil der Keystore nicht umbenennen kann; siehe `InviteIdentities`).
 * @property receivedAt nur ausstehende Verlängerung: wann das neue Zertifikat ankam (Gnadenfrist).
 */
class StoredChain(chainDer: List<ByteArray>, val notAfter: Instant, val keyAlias: String? = null, val receivedAt: Instant? = null) {
    val chainDer: List<ByteArray> = chainDer.map { it.copyOf() }

    fun sameCertificates(other: StoredChain): Boolean =
        chainDer.size == other.chainDer.size && chainDer.indices.all { chainDer[it].contentEquals(other.chainDer[it]) }

    override fun toString(): String = "StoredChain(notAfter=$notAfter)"
}

/**
 * Der Relay eines Clusters hat seit [since] eine Schwelle für Sicherheitslücken abgelehnt (älterer Relay). [cve]:
 * die abgelehnte Schwelle, die die App einmal am Tag still neu versucht (`null`: nicht mehr, eigene Wahl).
 */
data class DeferredNotices(val since: Instant, val cve: CveThreshold?)

/**
 * Der Relay eines Clusters hat seit [since] die Schwelle für Zertifikate abgelehnt (er kennt nur `cve`). [cert]: die
 * abgelehnte Schwelle, die die App einmal am Tag still neu versucht (`null`: nicht mehr, eigene Wahl).
 */
data class DeferredCerts(val since: Instant, val cert: CertThreshold?)

/**
 * Der Relay eines Clusters hat seit [since] die Schwelle für verschwundene Nodes abgelehnt (er kennt `node` nicht). [node]:
 * die abgelehnte Schwelle, die die App einmal am Tag still neu versucht (`null`: nicht mehr, eigene Wahl).
 */
data class DeferredNodes(val since: Instant, val node: NodeThreshold?)

/**
 * Der Relay eines Clusters hat seit [since] den Schalter „Support-Ende“ abgelehnt (er kennt `support` nicht). [support]:
 * was die App einmal am Tag still neu versucht (`null`: nicht mehr, eigene Wahl).
 */
data class DeferredSupport(val since: Instant, val support: SupportThreshold?)

/** Vorgemerkte Abmeldung beim Relay (Cluster entfernt, Relay nicht erreichbar). */
data class PendingUnsubscribe(val config: PushClusterConfig, val since: Instant)

/** Zustand der Ablage. */
enum class StoreStatus {
    /** Noch nicht geöffnet. */
    CLOSED,
    OPEN,

    /**
     * Vorhanden, aber nicht lesbar (Datei gesperrt, Verzeichnis nicht prüfbar, Gerät noch nicht entsperrt,
     * Schlüssel weg). Nichts wird gelöscht oder überschrieben; erneut [ClusterRepository.open] versuchen
     * oder ausdrücklich zurücksetzen.
     */
    UNAVAILABLE,
}

/** Die Ablage ist nicht gelesen (z. B. unlesbar): nichts wird geändert oder überschrieben (fail closed). */
class StoreUnavailable(cause: Throwable? = null) : IOException("store unavailable", cause)

/**
 * Die eine verschlüsselte Ablage der App ([SecureFile] im No-Backup-Verzeichnis): Cluster-Liste,
 * Ketten (bei Einladungen auch die ausstehende Kette einer Verlängerung), Tokens je Issuer, Zustimmungen zu
 * ungebundenen Tokens und Push-Schlüssel.
 *
 * - [open] liest die Datei. Fehlt sie **nachweislich** ([SecureFile.presence]) und ist das Gerät entsperrt
 *   ([userUnlocked]), ist die App neu installiert: zuerst [wipeKeys] (alte Keystore-Einträge), dann eine
 *   leere Ablage schreiben. Ist sie unlesbar oder lässt sich das Fehlen nicht sicher feststellen, bleibt
 *   die Ablage gesperrt ([StoreStatus.UNAVAILABLE]): nichts wird gelöscht, jede Änderung wirft
 *   [StoreUnavailable] und die Datei wird nie überschrieben.
 * - Jede Änderung schreibt die ganze Datei; erst danach gilt sie im Speicher (scheitert das Schreiben,
 *   bleibt der alte Stand).
 * - Thread-sicher; alle Aufrufe blockieren (Datei-E/A), also nicht auf dem Main-Thread aufrufen.
 */
class ClusterRepository(
    private val file: SecureFile,
    private val userUnlocked: () -> Boolean = { true },
    private val wipeKeys: () -> Unit,
) {
    private val lock = Any()

    @Volatile private var data: StoreData? = null

    @Volatile var status: StoreStatus = StoreStatus.CLOSED
        private set

    /** Ist die Ablage gelesen (bzw. nach Neuinstallation angelegt)? */
    val isOpen: Boolean get() = data != null

    /**
     * Liest die Ablage (erneuter Aufruf nach einem Fehlschlag versucht es wieder).
     * @return `true`, wenn sie jetzt offen ist.
     */
    fun open(): Boolean = synchronized(lock) {
        if (data != null) return true
        try {
            // Vor dem ersten Entsperren sind Dateien im CE-Speicher nicht auffindbar: das ist keine Neuinstallation.
            if (!userUnlocked()) throw StoreUnavailable()
            data = when (file.presence()) {
                // Nur eine nachweislich fehlende Datei ist eine Neuinstallation.
                Presence.ABSENT -> {
                    wipeKeys()
                    StoreData.EMPTY.also { file.write(StoreCodec.encode(it)) }
                }
                Presence.PRESENT -> StoreCodec.decode(file.read())
                // Nicht feststellbar: nichts löschen, nichts schreiben.
                Presence.UNKNOWN -> throw StoreUnavailable()
            }
            status = StoreStatus.OPEN
            true
        } catch (_: Exception) {
            status = StoreStatus.UNAVAILABLE
            false // unlesbar, nicht prüfbar, Schlüssel fehlt oder Keystore nicht bereit: gesperrt bleiben, später erneut
        }
    }

    /**
     * Nur auf ausdrücklichen Wunsch (bestätigter Dialog) und nur bei [StoreStatus.UNAVAILABLE]: löscht die
     * Datei und alle Keystore-Einträge der App ([wipeKeys]); danach legt [open] eine leere Ablage an.
     * Vor dem ersten Entsperren nie (die Datei wäre gar nicht erreichbar).
     *
     * @throws StoreUnavailable wenn das Gerät noch nicht entsperrt ist.
     * @throws IllegalStateException wenn die Ablage lesbar ist (dann gibt es nichts zurückzusetzen).
     */
    fun reset(): Unit = synchronized(lock) {
        check(data == null) { "store is readable" }
        if (!userUnlocked()) throw StoreUnavailable()
        file.delete()
        wipeKeys()
        status = StoreStatus.CLOSED
    }

    fun records(): List<ClusterRecord> = data?.records ?: emptyList()

    fun record(id: UUID): ClusterRecord? = data?.records?.firstOrNull { it.id == id }

    fun chain(id: UUID): StoredChain? = data?.chains?.get(id)

    /** Nur Einladung: ausstehende Kette einer Verlängerung (noch nicht beim Agenten benutzt). */
    fun pendingChain(id: UUID): StoredChain? = data?.pendingChains?.get(id)

    /** Ausstehende Kette speichern (nur für einen gespeicherten Cluster mit aktueller Kette). */
    fun setPendingChain(id: UUID, chain: StoredChain) = mutate { d ->
        check(d.records.any { it.id == id } && id in d.chains) { "no current chain" }
        d.copy(pendingChains = d.pendingChains + (id to chain))
    }

    fun dropPendingChain(id: UUID) = mutate { d -> if (id in d.pendingChains) d.copy(pendingChains = d.pendingChains - id) else d }

    /**
     * Macht die ausstehende Kette zur aktuellen: **ein** Schreibvorgang (aktuelle Kette samt Alias ersetzt,
     * ausstehende entfernt). Liefert die nun aktuelle Kette.
     */
    fun promotePending(id: UUID): StoredChain {
        var promoted: StoredChain? = null
        mutate { d ->
            val p = d.pendingChains[id] ?: throw IllegalStateException("no pending chain")
            check(d.records.any { it.id == id }) { "no cluster" }
            val current = StoredChain(p.chainDer, p.notAfter, p.keyAlias, null)
            promoted = current
            d.copy(chains = d.chains + (id to current), pendingChains = d.pendingChains - id)
        }
        return promoted!!
    }

    /**
     * Den gespeicherten Datensatz von [id] mit [change] ändern, unter der Sperre und auf dem aktuellen Stand: Wer
     * nur ein Feld setzt, überschreibt so nie eine gleichzeitige Änderung eines anderen Felds (z. B. Wartung und
     * Umbenennen). Ohne gespeicherten Cluster geschieht nichts.
     */
    fun updateRecord(id: UUID, change: (ClusterRecord) -> ClusterRecord) = mutate { d ->
        if (d.records.none { it.id == id }) d else d.copy(records = d.records.map { if (it.id == id) change(it) else it })
    }

    fun pushConfig(id: UUID): PushClusterConfig? = data?.push?.get(id)

    /**
     * Neuer oder erneuerter Cluster samt Kette (ersetzt einen Eintrag mit derselben ID). [replacing]: im selben
     * Schreibvorgang einen anderen Cluster entfernen (wie [removeCluster], z. B. eine entzogene Einladung).
     */
    fun putCluster(record: ClusterRecord, chain: StoredChain, replacing: UUID? = null, now: Instant = Instant.now()) = mutate { d ->
        val base = if (replacing != null && replacing != record.id) removed(d, replacing, now) else d
        val records = if (base.records.any { it.id == record.id }) {
            base.records.map { if (it.id == record.id) record else it }
        } else {
            base.records + record
        }
        base.copy(records = records, chains = base.chains + (record.id to chain), pendingChains = base.pendingChains - record.id)
    }

    /**
     * Neue Kette für einen Cluster und seinen Datensatz mit [change] ändern, unter der Sperre und auf dem
     * gespeicherten aktuellen Stand (wie [updateRecord]): So überschreibt ein erneutes Anmelden keine gleichzeitige
     * Umbenennung. Ist der Cluster nicht (mehr) gespeichert, wird [fallback] mit [change] angelegt.
     */
    fun putCluster(id: UUID, chain: StoredChain, fallback: ClusterRecord, change: (ClusterRecord) -> ClusterRecord) = mutate { d ->
        val current = d.records.firstOrNull { it.id == id }
        val records = if (current != null) {
            d.records.map { if (it.id == id) change(it) else it }
        } else {
            d.records + change(fallback)
        }
        d.copy(records = records, chains = d.chains + (id to chain), pendingChains = d.pendingChains - id)
    }

    /** Nur die Schalter (Demo-freie Ablage ohne Push-Dienst); siehe [applyPush]. */
    fun setPush(id: UUID, switches: PushSwitches) = mutate { d ->
        if (d.records.none { it.id == id }) return@mutate d
        d.copy(records = d.records.map { if (it.id == id) it.copy(push = switches) else it })
    }

    /**
     * Schalter speichern, nachdem der Relay sie angenommen hat. [synced]: Kennung des FCM-Tokens, mit dem das
     * Gerät jetzt angemeldet ist (`null` = abgemeldet). [notices]: Antwort auf eine gesendete Schwelle
     * (`null`: keine gesendet, dann bleibt der Vermerk, wie er ist; angenommen oder abgemeldet: gelöscht; abgelehnt:
     * vorgemerkt).
     * [certs]/[certsAccepted], [nodes]/[nodesAccepted] und [support]/[supportAccepted]: dasselbe für Zertifikate,
     * verschwundene Nodes und Support-Ende. Eine stille Umstellung ([quietPush]) ist
     * damit erledigt.
     */
    fun applyPush(
        id: UUID, switches: PushSwitches, synced: String?, silence: Boolean = true,
        notices: DeferredNotices? = null, noticesAccepted: Boolean = false,
        certs: DeferredCerts? = null, certsAccepted: Boolean = false,
        nodes: DeferredNodes? = null, nodesAccepted: Boolean = false,
        support: DeferredSupport? = null, supportAccepted: Boolean = false,
    ) = mutate { d ->
        if (d.records.none { it.id == id }) return@mutate d
        d.copy(
            records = d.records.map { if (it.id == id) it.copy(push = switches) else it },
            synced = if (synced == null) d.synced - id else d.synced + (id to synced),
            noSilence = if (silence) d.noSilence - id else d.noSilence + id,
            // Abgemeldet oder älterer Relay: Die App fragt den Stand nicht mehr ab und hält ihn nicht vor.
            relayStates = if (synced == null || !silence) d.relayStates - id else d.relayStates,
            noNotices = when {
                synced == null -> d.noNotices - id
                notices != null -> d.noNotices + (id to notices)
                noticesAccepted -> d.noNotices - id
                else -> d.noNotices
            },
            noCertNotices = when {
                synced == null -> d.noCertNotices - id
                certs != null -> d.noCertNotices + (id to certs)
                certsAccepted -> d.noCertNotices - id
                else -> d.noCertNotices
            },
            noNodeNotices = when {
                synced == null -> d.noNodeNotices - id
                nodes != null -> d.noNodeNotices + (id to nodes)
                nodesAccepted -> d.noNodeNotices - id
                else -> d.noNodeNotices
            },
            noSupportNotices = when {
                synced == null -> d.noSupportNotices - id
                support != null -> d.noSupportNotices + (id to support)
                supportAccepted -> d.noSupportNotices - id
                else -> d.noSupportNotices
            },
            quiet = d.quiet - id,
        )
    }

    /**
     * Der Relay dieses Clusters ist älter und kennt „Nicht erreichbar“ und Schlafzeiten nicht (die Anmeldung
     * gilt dann ohne den Schalter).
     */
    fun noSilence(id: UUID): Boolean = data?.noSilence?.contains(id) == true

    /** Der Relay dieses Clusters hat eine Schwelle für Sicherheitslücken abgelehnt; `null`: kennt Hinweise (oder nie gefragt). */
    fun deferredNotices(id: UUID): DeferredNotices? = data?.noNotices?.get(id)

    /** Der Relay dieses Clusters hat die Schwelle für Zertifikate abgelehnt (kennt nur `cve`); `null`: kennt sie (oder nie gefragt). */
    fun deferredCerts(id: UUID): DeferredCerts? = data?.noCertNotices?.get(id)

    /** Der Relay dieses Clusters hat die Schwelle für verschwundene Nodes abgelehnt (kennt `node` nicht); `null`: kennt sie (oder nie gefragt). */
    fun deferredNodes(id: UUID): DeferredNodes? = data?.noNodeNotices?.get(id)

    /** Der Relay dieses Clusters hat den Schalter „Support-Ende“ abgelehnt; `null`: kennt ihn (oder nie gefragt). */
    fun deferredSupport(id: UUID): DeferredSupport? = data?.noSupportNotices?.get(id)

    /** Mindestens ein vom Relay abgelehnter Schalter wird noch nachgeholt; er zählt auch, wenn sonst nichts an ist. */
    fun hasDeferred(id: UUID): Boolean =
        deferredNotices(id)?.cve != null || deferredCerts(id)?.cert != null || deferredNodes(id)?.node != null || deferredSupport(id)?.support != null

    /**
     * Die gespeicherten Schalter sind eine Umstellung, die der Nutzer nicht ausgelöst hat (Update: Schwellen „ab
     * hoch“ und „ab 30 Tagen“) und die der Relay noch nicht kennt. `PushRegistrar.sync` holt sie still nach und gibt nie auf.
     */
    fun quietPush(id: UUID): Boolean = data?.quiet?.contains(id) == true

    /** Eigene Wahl einer anderen Schwelle: die vorgemerkte wird nicht mehr nachgeholt (abgelehnt bleibt abgelehnt). */
    fun dropDeferredCve(id: UUID) = mutate { d ->
        val n = d.noNotices[id] ?: return@mutate d
        d.copy(noNotices = d.noNotices + (id to n.copy(cve = null)))
    }

    /** Eigene Wahl einer anderen Zertifikats-Schwelle: die vorgemerkte wird nicht mehr nachgeholt. */
    fun dropDeferredCert(id: UUID) = mutate { d ->
        val n = d.noCertNotices[id] ?: return@mutate d
        d.copy(noCertNotices = d.noCertNotices + (id to n.copy(cert = null)))
    }

    /** Eigene Wahl eines anderen Schalters „Verschwundene Nodes“: die vorgemerkte Schwelle wird nicht mehr nachgeholt. */
    fun dropDeferredNode(id: UUID) = mutate { d ->
        val n = d.noNodeNotices[id] ?: return@mutate d
        d.copy(noNodeNotices = d.noNodeNotices + (id to n.copy(node = null)))
    }

    /** Eigene Wahl des Schalters „Support-Ende“: der vorgemerkte wird nicht mehr nachgeholt. */
    fun dropDeferredSupport(id: UUID) = mutate { d ->
        val n = d.noSupportNotices[id] ?: return@mutate d
        d.copy(noSupportNotices = d.noSupportNotices + (id to n.copy(support = null)))
    }

    /** Zuletzt beim Relay gelesener Stand je Cluster (Schlafzeit, letzte Meldung, Abmeldung). */
    fun relayStates(): Map<UUID, ClusterRelayState> = data?.relayStates ?: emptyMap()

    fun setRelayState(id: UUID, state: ClusterRelayState) = mutate { d ->
        if (d.records.none { it.id == id }) d else d.copy(relayStates = d.relayStates + (id to state))
    }

    /** Kennung des FCM-Tokens der letzten erfolgreichen Anmeldung beim Relay; `null` = nicht angemeldet. */
    fun pushSynced(id: UUID): String? = data?.synced?.get(id)

    fun markPushSynced(id: UUID, synced: String) = mutate { d ->
        if (d.records.none { it.id == id }) d else d.copy(synced = d.synced + (id to synced))
    }

    /**
     * Push-Zugang des Clusters (vom Agenten) speichern. Ändert er sich, wird die Anmeldung unter dem alten
     * zum Abmelden vorgemerkt – immer, nicht nur nach bestätigter Anmeldung: eine verlorene Antwort kann eine
     * Anmeldung hinterlassen haben, und DELETE ist beim Relay folgenlos, wenn es keine gibt.
     */
    fun savePushConfig(id: UUID, config: PushClusterConfig, now: Instant = Instant.now()) = mutate { d ->
        // Cluster inzwischen entfernt (Abfrage lief noch): nichts speichern, sonst bliebe ein Zugang ohne Cluster.
        if (d.records.none { it.id == id }) return@mutate d
        val old = d.push[id]
        if (old == config) return@mutate d
        d.copy(
            push = d.push + (id to config),
            synced = d.synced - id,
            unsub = if (old != null) d.unsub + PendingUnsubscribe(old, now) else d.unsub,
        )
    }

    /** Geräte-ID beim Relay (32 Hex, zufällig, einmal je Installation). */
    fun deviceId(): String {
        data?.device?.let { return it }
        var id = ""
        mutate { d ->
            if (d.device != null) {
                id = d.device
                d
            } else {
                id = ByteArray(16).also { SecureRandom().nextBytes(it) }.joinToString("") { "%02x".format(it) }
                d.copy(device = id)
            }
        }
        return id
    }

    /**
     * Vom Nutzer beim Hinzufügen bestätigte Push-Schalter, die noch nicht beim Relay gesetzt sind (z. B.
     * `GetPushConfig` gescheitert); `null` = nichts offen. Wird beim nächsten Vordergrund oder Öffnen der
     * Cluster-Seite nachgeholt.
     */
    fun wantedPush(id: UUID): PushSwitches? = data?.wanted?.get(id)

    /** Offene Push-Wahl setzen ([switches] `null` oder alles aus: entfernen). */
    fun setWantedPush(id: UUID, switches: PushSwitches?) = mutate { d ->
        if (switches == null || !switches.anyOn) d.copy(wanted = d.wanted - id) else d.copy(wanted = d.wanted + (id to switches))
    }

    /** Push-Voreinstellung für neue Cluster (ab Werk: Rot an, Rest aus). */
    fun pushDefaults(): PushSwitches = data?.pushDefaults ?: PushSwitches.DEFAULT_NEW

    fun setPushDefaults(switches: PushSwitches) = mutate { d -> d.copy(pushDefaults = switches) }

    fun pendingUnsubscribes(): List<PendingUnsubscribe> = data?.unsub ?: emptyList()

    /** Abmeldung für diese cluster_id vorgemerkt (Cluster vom Nutzer entfernt). */
    fun unsubscribePending(clusterId: String): Boolean = data?.unsub?.any { it.config.clusterId == clusterId } ?: false

    fun dropPendingUnsubscribe(p: PendingUnsubscribe) = mutate { d -> d.copy(unsub = d.unsub - p) }

    /**
     * Entfernt den Cluster, seine Kette und seinen Push-Eintrag (Tokens gehören dem Issuer, siehe Aufrufer).
     * Hat der Cluster einen Push-Zugang, wird die Abmeldung im selben Schreibvorgang vorgemerkt – auch ohne
     * bestätigte Anmeldung (verlorene Antwort); geht offline, nachgeholt von `PushRegistrar.sync`.
     */
    fun removeCluster(id: UUID, now: Instant = Instant.now()) = mutate { d -> removed(d, id, now) }

    private fun removed(d: StoreData, id: UUID, now: Instant): StoreData {
        val cfg = d.push[id]
        val queue = cfg != null
        return d.copy(
            records = d.records.filterNot { it.id == id },
            chains = d.chains - id,
            pendingChains = d.pendingChains - id,
            push = d.push - id,
            synced = d.synced - id,
            noSilence = d.noSilence - id,
            relayStates = d.relayStates - id,
            noNotices = d.noNotices - id,
            noCertNotices = d.noCertNotices - id,
            noNodeNotices = d.noNodeNotices - id,
            noSupportNotices = d.noSupportNotices - id,
            quiet = d.quiet - id,
            wanted = d.wanted - id,
            unsub = if (queue) d.unsub + PendingUnsubscribe(cfg!!, now) else d.unsub,
        )
    }

    // Tokens und Zustimmungen je Issuer (für AndroidTokenStore)

    fun tokens(issuer: String): Tokens? = requireData().tokens[issuer]

    fun saveTokens(issuer: String, tokens: Tokens) = mutate { d -> d.copy(tokens = d.tokens + (issuer to tokens)) }

    fun deleteTokens(issuer: String) = mutate { d -> if (issuer in d.tokens) d.copy(tokens = d.tokens - issuer) else d }

    fun unboundConsent(issuer: String): Boolean = issuer in requireData().unbound

    fun saveUnboundConsent(issuer: String) = mutate { d -> d.copy(unbound = d.unbound + issuer) }

    fun deleteUnboundConsent(issuer: String) = mutate { d -> if (issuer in d.unbound) d.copy(unbound = d.unbound - issuer) else d }

    private fun requireData(): StoreData = data ?: throw StoreUnavailable()

    private fun mutate(change: (StoreData) -> StoreData): Unit = synchronized(lock) {
        val current = requireData()
        val next = change(current)
        if (next == current) return
        file.write(StoreCodec.encode(next))
        data = next
    }
}

/** Inhalt der Ablage (unveränderlich; jede Änderung ist eine Kopie). */
internal data class StoreData(
    val records: List<ClusterRecord>,
    val chains: Map<UUID, StoredChain>,
    val tokens: Map<String, Tokens>,
    val unbound: Set<String>,
    val push: Map<UUID, PushClusterConfig>,
    /** Geräte-ID beim Relay. */
    val device: String? = null,
    /** Je Cluster: Kennung des FCM-Tokens der letzten Anmeldung beim Relay. */
    val synced: Map<UUID, String> = emptyMap(),
    /** Vorgemerkte Abmeldungen entfernter Cluster. */
    val unsub: List<PendingUnsubscribe> = emptyList(),
    /** Push-Voreinstellung für neue Cluster; `null` = ab Werk ([PushSwitches.DEFAULT_NEW]). */
    val pushDefaults: PushSwitches? = null,
    /** Beim Hinzufügen bestätigte, noch nicht gesetzte Push-Schalter (siehe [ClusterRepository.wantedPush]). */
    val wanted: Map<UUID, PushSwitches> = emptyMap(),
    /** Nur Einladung: ausstehende Ketten einer Verlängerung. */
    val pendingChains: Map<UUID, StoredChain> = emptyMap(),
    /** Cluster, deren Relay „Nicht erreichbar“ und Schlafzeiten nicht kennt. */
    val noSilence: Set<UUID> = emptySet(),
    /** Zuletzt gelesener Stand je Cluster beim Relay (nicht geheim; für die Anzeige ohne Relay). */
    val relayStates: Map<UUID, ClusterRelayState> = emptyMap(),
    /** Cluster, deren Relay eine Schwelle für Sicherheitslücken abgelehnt hat (siehe [DeferredNotices]). */
    val noNotices: Map<UUID, DeferredNotices> = emptyMap(),
    /** Cluster, deren Relay die Schwelle für Zertifikate abgelehnt hat (siehe [DeferredCerts]). */
    val noCertNotices: Map<UUID, DeferredCerts> = emptyMap(),
    /** Cluster, deren Schalter eine noch nicht angemeldete stille Umstellung sind ([ClusterRepository.quietPush]). */
    val quiet: Set<UUID> = emptySet(),
    /** Cluster, deren Relay die Schwelle für verschwundene Nodes abgelehnt hat (siehe [DeferredNodes]). */
    val noNodeNotices: Map<UUID, DeferredNodes> = emptyMap(),
    /** Cluster, deren Relay den Schalter „Support-Ende“ abgelehnt hat (siehe [DeferredSupport]). */
    val noSupportNotices: Map<UUID, DeferredSupport> = emptyMap(),
) {
    companion object {
        val EMPTY = StoreData(emptyList(), emptyMap(), emptyMap(), emptySet(), emptyMap())
    }
}

/**
 * JSON der Ablage, Version 1. Unbekannte Felder werden ignoriert, fehlende optionale (z. B. `push`
 * älterer Einträge) gelten als nicht gesetzt. Ein unlesbarer Pflichtteil macht die ganze Ablage
 * unlesbar (fail closed, nie still Cluster verlieren).
 */
internal object StoreCodec {
    private const val VERSION = 1L
    private const val ACCESS_INVITE = "invite"
    private const val UNREACHABLE_MIGRATED = "push_unreachable"
    private const val NOTICES_MIGRATED = "push_notices"
    private const val CERTS_MIGRATED = "push_certs"
    private const val NODES_MIGRATED = "push_nodes"
    private const val SUPPORT_MIGRATED = "push_support"
    private val DEVICE = Regex("[0-9a-f]{32}")
    private val b64 = Base64.getEncoder()
    private val b64d = Base64.getDecoder()

    class Invalid(what: String) : IOException("store: invalid $what")

    fun encode(d: StoreData): ByteArray = buildJsonObject {
        put("v", VERSION)
        put("clusters", buildJsonArray { d.records.forEach { add(record(it)) } })
        put("chains", buildJsonObject { d.chains.forEach { (id, c) -> put(id.toString(), chain(c)) } })
        if (d.pendingChains.isNotEmpty()) put("pending_chains", buildJsonObject { d.pendingChains.forEach { (id, c) -> put(id.toString(), chain(c)) } })
        put("tokens", buildJsonObject { d.tokens.forEach { (issuer, t) -> put(issuer, Json.parseToJsonElement(t.toJson())) } })
        put("unbound", buildJsonArray { d.unbound.sorted().forEach { add(JsonPrimitive(it)) } })
        put("push", buildJsonObject {
            d.push.forEach { (id, p) ->
                put(id.toString(), pushConfig(p))
            }
        })
        d.device?.let { put("device", it) }
        put("push_synced", buildJsonObject { d.synced.forEach { (id, h) -> put(id.toString(), h) } })
        put("push_unsubscribe", buildJsonArray {
            d.unsub.forEach { u ->
                add(buildJsonObject {
                    put("config", pushConfig(u.config))
                    put("since_ms", u.since.toEpochMilli())
                })
            }
        })
        d.pushDefaults?.let { put("push_defaults", switches(it)) }
        if (d.wanted.isNotEmpty()) put("push_wanted", buildJsonObject { d.wanted.forEach { (id, w) -> put(id.toString(), switches(w)) } })
        // Die Umstellung des Bestands auf „Nicht erreichbar“ ist erledigt (siehe decode).
        put(UNREACHABLE_MIGRATED, true)
        if (d.noSilence.isNotEmpty()) put("push_no_silence", buildJsonArray { d.noSilence.forEach { add(JsonPrimitive(it.toString())) } })
        if (d.relayStates.isNotEmpty()) {
            put("relay_state", buildJsonObject { d.relayStates.forEach { (id, s) -> put(id.toString(), Json.parseToJsonElement(s.toJson())) } })
        }
        // Die Umstellung des Bestands auf die Schwelle „ab hoch“ ist erledigt (siehe decode).
        put(NOTICES_MIGRATED, true)
        if (d.noNotices.isNotEmpty()) {
            put("push_no_notices", buildJsonObject {
                d.noNotices.forEach { (id, n) ->
                    put(id.toString(), buildJsonObject {
                        put("since_ms", n.since.toEpochMilli())
                        n.cve?.let { put("cve", it.wire) }
                    })
                }
            })
        }
        // Die Umstellung des Bestands auf die Schwelle „ab 30 Tagen“ für Zertifikate ist erledigt (siehe decode).
        put(CERTS_MIGRATED, true)
        if (d.noCertNotices.isNotEmpty()) {
            put("push_no_cert_notices", buildJsonObject {
                d.noCertNotices.forEach { (id, n) ->
                    put(id.toString(), buildJsonObject {
                        put("since_ms", n.since.toEpochMilli())
                        n.cert?.let { put("cert", it.wire) }
                    })
                }
            })
        }
        // Die Umstellung des Bestands auf „Verschwundene Nodes: an“ ist erledigt (siehe decode).
        put(NODES_MIGRATED, true)
        if (d.noNodeNotices.isNotEmpty()) {
            put("push_no_node_notices", buildJsonObject {
                d.noNodeNotices.forEach { (id, n) ->
                    put(id.toString(), buildJsonObject {
                        put("since_ms", n.since.toEpochMilli())
                        n.node?.let { put("node", it.wire) }
                    })
                }
            })
        }
        // Die Umstellung des Bestands auf „Support-Ende: an“ ist erledigt (siehe decode).
        put(SUPPORT_MIGRATED, true)
        if (d.noSupportNotices.isNotEmpty()) {
            put("push_no_support_notices", buildJsonObject {
                d.noSupportNotices.forEach { (id, n) ->
                    put(id.toString(), buildJsonObject {
                        put("since_ms", n.since.toEpochMilli())
                        n.support?.let { put("support", it.wire) }
                    })
                }
            })
        }
        if (d.quiet.isNotEmpty()) put("push_quiet", buildJsonArray { d.quiet.forEach { add(JsonPrimitive(it.toString())) } })
    }.toString().toByteArray(Charsets.UTF_8)

    private fun chain(c: StoredChain): JsonObject = buildJsonObject {
        put("der", buildJsonArray { c.chainDer.forEach { add(JsonPrimitive(b64.encodeToString(it))) } })
        put("not_after_ms", c.notAfter.toEpochMilli())
        c.keyAlias?.let { put("key_alias", it) }
        c.receivedAt?.let { put("received_at_ms", it.toEpochMilli()) }
    }

    private fun pushConfig(p: PushClusterConfig): JsonObject = buildJsonObject {
        put("relay_url", p.relayUrl)
        put("cluster_id", p.clusterId)
        put("subscribe_key", b64.encodeToString(p.subscribeKey))
        put("detail_key", b64.encodeToString(p.detailKey))
    }

    fun decode(bytes: ByteArray): StoreData {
        val root = try {
            Json.parseToJsonElement(bytes.toString(Charsets.UTF_8)) as? JsonObject
        } catch (_: IllegalArgumentException) {
            null
        } ?: throw Invalid("json")
        if (root.long("v") != VERSION) throw Invalid("version")
        val records = (root["clusters"] as? JsonArray ?: throw Invalid("clusters")).map { record(it) }
        val chains = root.obj("chains").entries.associate { (k, v) -> uuid(k) to chain(v) }
        val tokens = root.obj("tokens").entries.associate { (k, v) ->
            k to (Tokens.fromJson(v.toString()) ?: throw Invalid("tokens"))
        }
        val unbound = (root["unbound"] as? JsonArray ?: JsonArray(emptyList())).map {
            (it as? JsonPrimitive)?.takeIf { p -> p.isString }?.content ?: throw Invalid("unbound")
        }.toSet()
        val push = root.obj("push").entries.associate { (k, v) -> uuid(k) to pushConfig(v) }
        val device = root.optStr("device")?.also { if (!DEVICE.matches(it)) throw Invalid("device") }
        // Ablage der vorigen App-Version (ohne den Vermerk): Die Anmeldungen gelten als offen, damit sich jeder
        // Cluster mit einem Schalter an einmal neu anmeldet, jetzt mit „Nicht erreichbar“ (PushRegistrar.sync).
        val migrated = (root[UNREACHABLE_MIGRATED] as? JsonPrimitive)?.takeIf { !it.isString }?.booleanOrNull == true
        val synced = if (!migrated) emptyMap() else root.obj("push_synced").entries.associate { (k, v) ->
            uuid(k) to ((v as? JsonPrimitive)?.takeIf { it.isString }?.content ?: throw Invalid("push_synced"))
        }
        val noSilence = (root["push_no_silence"] as? JsonArray ?: JsonArray(emptyList())).map {
            uuid((it as? JsonPrimitive)?.takeIf { p -> p.isString }?.content ?: throw Invalid("push_no_silence"))
        }.toSet()
        // Nur vorgehaltene Anzeige-Daten: Unlesbares entfällt, statt die Ablage unlesbar zu machen.
        val relayStates = (root["relay_state"] as? JsonObject)?.entries?.mapNotNull { (k, v) ->
            val id = runCatching { UUID.fromString(k) }.getOrNull() ?: return@mapNotNull null
            ClusterRelayState.parse(v.toString())?.let { id to it }
        }?.toMap() ?: emptyMap()
        val unsub = (root["push_unsubscribe"] as? JsonArray ?: JsonArray(emptyList())).map {
            val o = it as? JsonObject ?: throw Invalid("push_unsubscribe")
            PendingUnsubscribe(pushConfig(o["config"] ?: throw Invalid("push_unsubscribe")), Instant.ofEpochMilli(o.long("since_ms")))
        }
        val defaults = root["push_defaults"]?.let { switches(it as? JsonObject ?: throw Invalid("push_defaults")) }
        val wanted = root.obj("push_wanted").entries.associate { (k, v) ->
            uuid(k) to switches(v as? JsonObject ?: throw Invalid("push_wanted"))
        }
        val pendingChains = root.obj("pending_chains").entries.associate { (k, v) -> uuid(k) to chain(v) }
        // Nur Vermerke zum Relay: Unlesbares entfällt (dann fragt die App beim nächsten Anmelden neu).
        val noNotices = (root["push_no_notices"] as? JsonObject)?.entries?.mapNotNull { (k, v) ->
            val id = runCatching { UUID.fromString(k) }.getOrNull() ?: return@mapNotNull null
            val o = v as? JsonObject ?: return@mapNotNull null
            val since = (o["since_ms"] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull ?: return@mapNotNull null
            val cve = (o["cve"] as? JsonPrimitive)?.takeIf { it.isString }?.content?.let(CveThreshold::parse)?.takeIf { it != CveThreshold.OFF }
            id to DeferredNotices(Instant.ofEpochMilli(since), cve)
        }?.toMap() ?: emptyMap()
        val noCertNotices = (root["push_no_cert_notices"] as? JsonObject)?.entries?.mapNotNull { (k, v) ->
            val id = runCatching { UUID.fromString(k) }.getOrNull() ?: return@mapNotNull null
            val o = v as? JsonObject ?: return@mapNotNull null
            val since = (o["since_ms"] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull ?: return@mapNotNull null
            val cert = (o["cert"] as? JsonPrimitive)?.takeIf { it.isString }?.content?.let(CertThreshold::parse)?.takeIf { it != CertThreshold.OFF }
            id to DeferredCerts(Instant.ofEpochMilli(since), cert)
        }?.toMap() ?: emptyMap()
        val noNodeNotices = (root["push_no_node_notices"] as? JsonObject)?.entries?.mapNotNull { (k, v) ->
            val id = runCatching { UUID.fromString(k) }.getOrNull() ?: return@mapNotNull null
            val o = v as? JsonObject ?: return@mapNotNull null
            val since = (o["since_ms"] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull ?: return@mapNotNull null
            val node = (o["node"] as? JsonPrimitive)?.takeIf { it.isString }?.content?.let(NodeThreshold::parse)?.takeIf { it != NodeThreshold.OFF }
            id to DeferredNodes(Instant.ofEpochMilli(since), node)
        }?.toMap() ?: emptyMap()
        val noSupportNotices = (root["push_no_support_notices"] as? JsonObject)?.entries?.mapNotNull { (k, v) ->
            val id = runCatching { UUID.fromString(k) }.getOrNull() ?: return@mapNotNull null
            val o = v as? JsonObject ?: return@mapNotNull null
            val since = (o["since_ms"] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull ?: return@mapNotNull null
            val support = (o["support"] as? JsonPrimitive)?.takeIf { it.isString }?.content?.let(SupportThreshold::parse)?.takeIf { it != SupportThreshold.OFF }
            id to DeferredSupport(Instant.ofEpochMilli(since), support)
        }?.toMap() ?: emptyMap()
        val quiet = (root["push_quiet"] as? JsonArray)?.mapNotNull {
            (it as? JsonPrimitive)?.takeIf { p -> p.isString }?.content?.let { s -> runCatching { UUID.fromString(s) }.getOrNull() }
        }?.toSet() ?: emptySet()
        val data = StoreData(
            records, chains, tokens, unbound, push, device, synced, unsub, defaults, wanted, pendingChains, noSilence, relayStates,
            noNotices, noCertNotices, quiet, noNodeNotices, noSupportNotices,
        )
        val noticesMigrated = (root[NOTICES_MIGRATED] as? JsonPrimitive)?.takeIf { !it.isString }?.booleanOrNull == true
        val certsMigrated = (root[CERTS_MIGRATED] as? JsonPrimitive)?.takeIf { !it.isString }?.booleanOrNull == true
        val nodesMigrated = (root[NODES_MIGRATED] as? JsonPrimitive)?.takeIf { !it.isString }?.booleanOrNull == true
        val notices = if (noticesMigrated) data else migrateToNotices(data)
        val certs = if (certsMigrated) notices else migrateToCerts(notices)
        val supportMigrated = (root[SUPPORT_MIGRATED] as? JsonPrimitive)?.takeIf { !it.isString }?.booleanOrNull == true
        val nodes = if (nodesMigrated) certs else migrateToNodes(certs)
        return if (supportMigrated) nodes else migrateToSupport(nodes)
    }

    /**
     * Bestand vor den Hinweisen (wie iOS `migrateToNotices`): Jeder Cluster mit einem Schalter an bekommt einmal die
     * Schwelle „ab hoch“ (wie neue Cluster), vermerkt als stille Umstellung ([StoreData.quiet]); `PushRegistrar.sync`
     * meldet ihn damit neu an. Auch eine gespeicherte Voreinstellung mit einem Schalter an bekommt sie.
     */
    private fun migrateToNotices(d: StoreData): StoreData {
        val ids = mutableSetOf<UUID>()
        val records = d.records.map { r ->
            val p = r.push
            if (p != null && p.anyOn && p.cveMin == CveThreshold.OFF) {
                ids += r.id
                r.copy(push = p.copy(cveMin = CveThreshold.HIGH))
            } else {
                r
            }
        }
        val defaults = d.pushDefaults?.let { if (it.anyOn && it.cveMin == CveThreshold.OFF) it.copy(cveMin = CveThreshold.HIGH) else it }
        return d.copy(records = records, pushDefaults = defaults, quiet = d.quiet + ids)
    }

    /**
     * Bestand vor den Zertifikats-Hinweisen (wie iOS `migrateToCerts`): Jeder Cluster mit einem Schalter an bekommt
     * einmal die Schwelle „ab 30 Tagen“ (wie neue Cluster), vermerkt als stille Umstellung ([StoreData.quiet]);
     * `PushRegistrar.sync` meldet ihn damit neu an. Auch eine gespeicherte Voreinstellung mit einem Schalter an bekommt
     * sie. Wer schon umgestellt ist (Vermerk `push_certs`), behält seine Wahl, auch „Aus“.
     */
    private fun migrateToCerts(d: StoreData): StoreData {
        val ids = mutableSetOf<UUID>()
        val records = d.records.map { r ->
            val p = r.push
            if (p != null && p.anyOn && p.certMin == CertThreshold.OFF) {
                ids += r.id
                r.copy(push = p.copy(certMin = CertThreshold.D30))
            } else {
                r
            }
        }
        val defaults = d.pushDefaults?.let { if (it.anyOn && it.certMin == CertThreshold.OFF) it.copy(certMin = CertThreshold.D30) else it }
        return d.copy(records = records, pushDefaults = defaults, quiet = d.quiet + ids)
    }

    /**
     * Bestand vor den Hinweisen zu verschwundenen Nodes (wie iOS `migrateToNodes`): Jeder Cluster mit einem Schalter an
     * bekommt einmal „Verschwundene Nodes: an“ (wie neue Cluster), vermerkt als stille Umstellung ([StoreData.quiet]);
     * `PushRegistrar.sync` meldet ihn damit neu an. Auch eine gespeicherte Voreinstellung mit einem Schalter an bekommt
     * sie. Wer schon umgestellt ist (Vermerk `push_nodes`), behält seine Wahl, auch „Aus“.
     */
    private fun migrateToNodes(d: StoreData): StoreData {
        val ids = mutableSetOf<UUID>()
        val records = d.records.map { r ->
            val p = r.push
            if (p != null && p.anyOn && p.nodeMin == NodeThreshold.OFF) {
                ids += r.id
                r.copy(push = p.copy(nodeMin = NodeThreshold.LOST))
            } else {
                r
            }
        }
        val defaults = d.pushDefaults?.let { if (it.anyOn && it.nodeMin == NodeThreshold.OFF) it.copy(nodeMin = NodeThreshold.LOST) else it }
        return d.copy(records = records, pushDefaults = defaults, quiet = d.quiet + ids)
    }

    /**
     * Bestand vor den Hinweisen zum Support-Ende (wie iOS `migrateToSupport`): wie [migrateToNodes], jetzt mit
     * „Support-Ende: an“. Wer schon umgestellt ist (Vermerk `push_support`), behält seine Wahl, auch „Aus“.
     */
    private fun migrateToSupport(d: StoreData): StoreData {
        fun on(p: PushSwitches) = if (p.anyOn && p.supportMin == SupportThreshold.OFF) p.copy(supportMin = SupportThreshold.DUE) else p
        val records = d.records.map { r -> r.push?.let { r.copy(push = on(it)) } ?: r }
        val changed = records.zip(d.records).filter { (new, old) -> new.push != old.push }.map { it.first.id }
        return d.copy(records = records, pushDefaults = d.pushDefaults?.let(::on), quiet = d.quiet + changed)
    }

    /**
     * OIDC wie bisher (`issuer`, `client`, kein `access`: ältere Builds lesen den Eintrag weiter); Einladung mit
     * `access: "invite"`, `invite_person`, `invite_device` und ohne Aussteller.
     */
    fun record(r: ClusterRecord): JsonObject = buildJsonObject {
        val c = r.config
        put("id", c.id.toString())
        put("name", c.name)
        put("original_name", c.originalName) // unbekannter Schlüssel: ältere Builds ignorieren ihn beim Lesen
        put("addr", c.addr)
        put("enroll", c.enrollAddr)
        when (val a = c.access) {
            is Access.Oidc -> {
                put("issuer", a.issuer.toString())
                put("client", a.clientId)
            }
            is Access.Invite -> {
                put("access", ACCESS_INVITE)
                put("invite_person", a.person)
                put("invite_device", a.deviceId)
            }
        }
        put("ca", b64.encodeToString(c.serverCaDer))
        r.renewAttemptAt?.let { put("renew_attempt_ms", it.toEpochMilli()) }
        put("enrolled_at_ms", r.enrolledAt.toEpochMilli())
        put("device_not_after_ms", r.deviceNotAfter.toEpochMilli())
        r.signedInAs?.let { put("signed_in_as", it) }
        r.push?.let { put("push", switches(it)) }
    }

    private fun switches(p: PushSwitches): JsonObject = buildJsonObject {
        put("red", p.red)
        put("yellow", p.yellow)
        put("green", p.green)
        put("details", p.details)
        put("unreachable", p.unreachable)
        put("cve", p.cveMin.wire)
        put("cert", p.certMin.wire)
        put("node", p.nodeMin.wire)
        put("support", p.supportMin.wire)
    }

    /**
     * Ablagen der vorigen App-Version kennen `unreachable` nicht. Dort gilt der Schalter als an, wenn schon
     * ein anderer an ist (sonst bliebe ein ausgeschalteter Cluster nicht aus). Ohne `cve` (oder unbekannt) ist die
     * Schwelle aus; den Bestand stellt [migrateToNotices] um. Ebenso `cert` und [migrateToCerts].
     */
    private fun switches(p: JsonObject): PushSwitches {
        val red = p.bool("red")
        val yellow = p.bool("yellow")
        val green = p.bool("green")
        val unreachable = if (p.containsKey("unreachable")) p.bool("unreachable") else red || yellow || green
        val cve = CveThreshold.parse((p["cve"] as? JsonPrimitive)?.takeIf { it.isString }?.content)
        val cert = CertThreshold.parse((p["cert"] as? JsonPrimitive)?.takeIf { it.isString }?.content)
        val node = NodeThreshold.parse((p["node"] as? JsonPrimitive)?.takeIf { it.isString }?.content)
        val support = SupportThreshold.parse((p["support"] as? JsonPrimitive)?.takeIf { it.isString }?.content)
        return PushSwitches(red, yellow, green, p.bool("details"), unreachable, cve, cert, node, support)
    }

    fun record(e: JsonElement): ClusterRecord {
        val o = e as? JsonObject ?: throw Invalid("cluster")
        val access = access(o)
        val config = ClusterConfig(
            id = uuid(o.str("id")),
            name = o.str("name"),
            originalName = o.optStr("original_name") ?: o.str("name"), // ältere Einträge: Anzeigename = Link-Name
            addr = o.str("addr"),
            enrollAddr = o.str("enroll"),
            access = access,
            serverCaDer = bytes(o.str("ca")),
        )
        val push = (o["push"] as? JsonObject)?.let { switches(it) }
        return ClusterRecord(
            config = config,
            enrolledAt = Instant.ofEpochMilli(o.long("enrolled_at_ms")),
            deviceNotAfter = Instant.ofEpochMilli(o.long("device_not_after_ms")),
            signedInAs = o.optStr("signed_in_as"),
            push = push,
            renewAttemptAt = o["renew_attempt_ms"]?.let { Instant.ofEpochMilli(o.long("renew_attempt_ms")) },
        )
    }

    /** Ohne `access` (alle Einträge vor den Einladungen) OIDC; eine unbekannte Art macht die Ablage unlesbar (nie still raten). */
    private fun access(o: JsonObject): Access = when (val kind = o["access"]?.let { (it as? JsonPrimitive)?.takeIf { p -> p.isString }?.content ?: throw Invalid("access") }) {
        null -> {
            val issuer = try {
                URI(o.str("issuer"))
            } catch (_: URISyntaxException) {
                throw Invalid("issuer")
            }
            Access.Oidc(issuer, o.str("client"))
        }
        ACCESS_INVITE -> {
            if ("issuer" in o || "client" in o) throw Invalid("access")
            val person = o.str("invite_person")
            val device = o.str("invite_device")
            if (person.isEmpty() || !DEVICE.matches(device)) throw Invalid("invite")
            Access.Invite(person, device)
        }
        else -> throw Invalid("access $kind")
    }

    private fun chain(e: JsonElement): StoredChain {
        val o = e as? JsonObject ?: throw Invalid("chain")
        val der = (o["der"] as? JsonArray ?: throw Invalid("chain")).map {
            bytes((it as? JsonPrimitive)?.takeIf { p -> p.isString }?.content ?: throw Invalid("chain"))
        }
        val received = (o["received_at_ms"] as? JsonPrimitive)?.let { Instant.ofEpochMilli(o.long("received_at_ms")) }
        return StoredChain(der, Instant.ofEpochMilli(o.long("not_after_ms")), o.optStr("key_alias"), received)
    }

    private fun pushConfig(e: JsonElement): PushClusterConfig {
        val o = e as? JsonObject ?: throw Invalid("push")
        return PushClusterConfig(o.str("relay_url"), o.str("cluster_id"), bytes(o.str("subscribe_key")), bytes(o.str("detail_key")))
    }

    private fun JsonObject.obj(name: String): JsonObject = when (val v = this[name]) {
        null -> JsonObject(emptyMap())
        is JsonObject -> v
        else -> throw Invalid(name)
    }

    private fun JsonObject.optStr(name: String): String? =
        (this[name] as? JsonPrimitive)?.takeIf { it.isString }?.content

    private fun JsonObject.str(name: String): String = optStr(name) ?: throw Invalid(name)

    private fun JsonObject.long(name: String): Long =
        (this[name] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull ?: throw Invalid(name)

    private fun JsonObject.bool(name: String): Boolean =
        (this[name] as? JsonPrimitive)?.takeIf { !it.isString }?.booleanOrNull ?: throw Invalid(name)

    private fun uuid(s: String): UUID = try {
        UUID.fromString(s)
    } catch (_: IllegalArgumentException) {
        throw Invalid("id")
    }

    private fun bytes(s: String): ByteArray = try {
        b64d.decode(s)
    } catch (_: IllegalArgumentException) {
        throw Invalid("base64")
    }
}
