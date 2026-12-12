package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.agent.ClientIdentity
import io.github.marcobockelbrink.kubepulse.agent.InvitationApi
import io.github.marcobockelbrink.kubepulse.agent.InviteException
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.watch.DeviceKeyLost
import io.github.marcobockelbrink.kubepulse.security.DeviceKeys
import io.github.marcobockelbrink.kubepulse.security.InviteKeys
import io.github.marcobockelbrink.kubepulse.security.isDeviceKeyGone
import io.github.marcobockelbrink.kubepulse.security.leafMatchesKey
import io.github.marcobockelbrink.kubepulse.security.mapDeviceKeyErrors
import io.github.marcobockelbrink.kubepulse.store.ClusterRepository
import io.github.marcobockelbrink.kubepulse.store.StoredChain
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.time.Clock
import java.time.Instant
import java.util.UUID

/** Ausstehende Identität nach einer Verlängerung. */
class PendingDevice(val identity: ClientIdentity, val notAfter: Instant, val receivedAt: Instant)

/** Ergebnis des Einlösens: Kette (mit dem Alias ihres Schlüssels), Person und Geräte-Kennung aus der Antwort. */
class RedeemedInvite(val chain: StoredChain, val person: String, val deviceId: String) {
    override fun toString(): String = "RedeemedInvite(person=$person)"
}

/**
 * Schlüssel und Ketten eingeladener Geräte (Android-Pendant zum Einladungsteil von iOS `DeviceEnrollment`).
 *
 * Ablage: je Cluster höchstens zwei Keystore-Aliasse `kp.invite.<clusterUUID>.a|b` ([DeviceKeys.inviteAlias]);
 * der Android Keystore kann nicht umbenennen. Der gespeicherte Datensatz der Kette (in der verschlüsselten Ablage)
 * **nennt** den Alias seines Schlüssels: aktuelle Kette [ClusterRepository.chain], ausstehende Kette einer
 * Verlängerung [ClusterRepository.pendingChain].
 *
 * - Verlängern legt den **neuen** Schlüssel im freien Fach an und speichert die ausstehende Kette mit dessen Alias;
 *   der aktuelle Schlüssel und die aktuelle Kette bleiben unberührt. Scheitert ein Schritt, wird nur der neue
 *   Schlüssel gelöscht.
 * - Der Wechsel ([promote]) ist **ein** Schreibvorgang ([ClusterRepository.promotePending]); erst danach wird der
 *   alte Alias gelöscht.
 * - Die Reparatur ([repair], vor jedem Vorgang) löscht nur Aliasse eines **gespeicherten** Clusters, die kein
 *   gespeicherter Datensatz nennt (Rest eines unterbrochenen Wechsels oder Verlängerns). Ein Schlüssel, den ein
 *   gespeichertes Zertifikat braucht, wird nie gelöscht; unbekannte Cluster fasst sie nie an (dafür [sweep]).
 *
 * Alle Vorgänge nacheinander (ein [Mutex]); Netzaufrufe laufen außerhalb der Sperre, ihre Aliasse sind solange vor
 * der Reparatur geschützt. Blockiert (Keystore, Ablage): nur auf IO aufrufen. Es wird nichts protokolliert.
 */
class InviteIdentities(
    private val repo: ClusterRepository,
    private val keys: InviteKeys,
    private val api: InvitationApi,
    private val clock: Clock,
) {
    private val mutex = Mutex()

    /** Aliasse, die ein laufendes Einlösen oder Verlängern gerade angelegt hat (nur unter [mutex]). */
    private val inUse = mutableSetOf<String>()

    /**
     * Löst eine Einladung ein: neuer Schlüssel im Fach `a` des (neuen) Clusters `config.id`, `RedeemInvitation`,
     * Kette prüfen. Gespeichert wird nichts: die App speichert Kette (mit Alias) und Cluster in **einem**
     * Schreibvorgang. Scheitert ein Schritt, wird der Schlüssel gelöscht (scheitert auch das, räumt der Vermerk
     * beim nächsten Start auf).
     */
    suspend fun redeem(config: ClusterConfig, invitationId: String, code: ByteArray, onSent: () -> Unit): RedeemedInvite {
        val alias = DeviceKeys.inviteAlias(config.id, 'a')
        val key = mutex.withLock {
            check(repo.chain(config.id) == null) { "cluster already has a device certificate" }
            // Rest eines abgebrochenen Versuchs (Schlüssel ohne Datensatz): ersetzen.
            keys.inviteAliases(config.id).forEach { keys.deleteInviteKey(it) }
            inUse += alias
            try {
                keys.createInviteKey(alias)
            } catch (e: Exception) {
                inUse -= alias
                runCatching { keys.deleteInviteKey(alias) }
                throw e
            }
        }
        try {
            val r = api.redeem(config, invitationId, code, key, onSent)
            if (!leafMatchesKey(r.chain.chainDer[0], key.publicKey)) throw InviteException.InvalidResponse()
            return RedeemedInvite(StoredChain(r.chain.chainDer, r.chain.notAfter, alias), r.person, r.deviceId)
        } catch (e: Throwable) {
            locked { runCatching { keys.deleteInviteKey(alias) } }
            throw e
        } finally {
            locked { inUse -= alias }
        }
    }

    /** Aktuelle Identität (mTLS); fehlt Kette oder Schlüssel: [DeviceKeyLost]. */
    suspend fun identity(id: UUID): ClientIdentity = mutex.withLock {
        repairLocked(id)
        current(id)
    }

    /**
     * Aktuelle Kette vorhanden, nicht abgelaufen, und der genannte Schlüssel passt zum Blatt. Ein anderer
     * Keystore-Fehler beim Nachsehen entscheidet nicht (`true`, wie bei OIDC).
     */
    suspend fun chainValid(id: UUID): Boolean = mutex.withLock {
        repairLocked(id)
        val chain = repo.chain(id) ?: return@withLock false
        if (!chain.notAfter.isAfter(clock.instant())) return@withLock false
        val alias = chain.keyAlias ?: return@withLock false
        val leaf = chain.chainDer.firstOrNull() ?: return@withLock false
        val key = try {
            keys.inviteKey(alias).publicKey
        } catch (e: Exception) {
            return@withLock !isDeviceKeyGone(e)
        }
        leafMatchesKey(leaf, key)
    }

    /** Ablauf der gespeicherten aktuellen Kette (maßgeblich für Anzeige und 20-Tage-Regel); `null` ohne Kette. */
    suspend fun currentNotAfter(id: UUID): Instant? = mutex.withLock {
        repairLocked(id)
        repo.chain(id)?.notAfter
    }

    /** Ausstehende Identität nach einer Verlängerung, oder `null`. Eine Kette ohne passenden Schlüssel wird verworfen. */
    suspend fun pending(id: UUID): PendingDevice? = mutex.withLock {
        repairLocked(id)
        val p = repo.pendingChain(id) ?: return@withLock null
        val alias = p.keyAlias
        val usable = alias != null && try {
            leafMatchesKey(p.chainDer[0], keys.inviteKey(alias).publicKey)
        } catch (e: Exception) {
            if (!isDeviceKeyGone(e)) throw e
            false
        }
        if (!usable) {
            repo.dropPendingChain(id)
            return@withLock null
        }
        PendingDevice(ClientIdentity(p.chainDer, keys.invitePrivateKey(alias!!)), p.notAfter, p.receivedAt ?: Instant.EPOCH)
    }

    /**
     * Verlängert: **neuer** Schlüssel im freien Fach, `RenewDevice` mit dem aktuellen Zertifikat, neue Kette als
     * ausstehend speichern (mit Empfangszeit). Eine ältere ausstehende wird ersetzt (der Agent ersetzt sie ebenso).
     * Aktuelles Paar bleibt unberührt; scheitert etwas, wird nur der neue Schlüssel gelöscht.
     * @return Ablauf des neuen (ausstehenden) Zertifikats.
     */
    suspend fun renew(id: UUID): Instant {
        val (config, current, newAlias) = mutex.withLock {
            repairLocked(id)
            val config = repo.record(id)?.config?.takeIf { it.isInvite } ?: throw DeviceKeyLost()
            val currentAlias = repo.chain(id)?.keyAlias ?: throw DeviceKeyLost()
            val identity = current(id)
            repo.pendingChain(id)?.let { p ->
                repo.dropPendingChain(id)
                p.keyAlias?.takeIf { it != currentAlias }?.let { runCatching { keys.deleteInviteKey(it) } }
            }
            val next = DeviceKeys.inviteAlias(id, if (currentAlias.endsWith(".a")) 'b' else 'a')
            check(next != currentAlias)
            inUse += next
            Triple(config, identity, next)
        }
        try {
            // Legt im freien Fach neu an (ein Rest dort wird ersetzt); nie das Fach des aktuellen Zertifikats.
            val newKey = locked { keys.createInviteKey(newAlias) }
            val chain = api.renew(config, current, newKey)
            if (!leafMatchesKey(chain.chainDer[0], newKey.publicKey)) throw InviteException.InvalidResponse()
            locked { repo.setPendingChain(id, StoredChain(chain.chainDer, chain.notAfter, newAlias, clock.instant())) }
            return chain.notAfter
        } catch (e: Throwable) {
            locked {
                if (repo.pendingChain(id)?.keyAlias != newAlias && repo.chain(id)?.keyAlias != newAlias) {
                    runCatching { keys.deleteInviteKey(newAlias) }
                }
            }
            throw e
        } finally {
            locked { inUse -= newAlias }
        }
    }

    /**
     * Macht die ausstehende Identität zur aktuellen, nachdem ein Aufruf damit gelungen ist: **ein** Schreibvorgang
     * (Kette samt Alias), danach den alten Alias löschen (scheitert das oder endet der Prozess vorher, löscht ihn
     * die nächste Reparatur).
     * @return Ablauf des nun aktuellen Zertifikats.
     */
    suspend fun promote(id: UUID): Instant = mutex.withLock {
        repairLocked(id)
        val p = repo.pendingChain(id) ?: throw IllegalStateException("no pending certificate")
        val alias = p.keyAlias ?: throw DeviceKeyLost()
        val matches = mapDeviceKeyErrors { leafMatchesKey(p.chainDer[0], keys.inviteKey(alias).publicKey) }
        if (!matches) {
            repo.dropPendingChain(id)
            throw DeviceKeyLost()
        }
        val old = repo.chain(id)?.keyAlias
        val promoted = repo.promotePending(id)
        if (old != null && old != alias) runCatching { keys.deleteInviteKey(old) }
        promoted.notAfter
    }

    /** Verwirft eine ausstehende Verlängerung (Kette und ihren Schlüssel); das aktuelle Paar bleibt. */
    suspend fun dropPending(id: UUID): Unit = mutex.withLock {
        repairLocked(id)
        val p = repo.pendingChain(id) ?: return@withLock
        repo.dropPendingChain(id)
        p.keyAlias?.takeIf { it != repo.chain(id)?.keyAlias }?.let { runCatching { keys.deleteInviteKey(it) } }
    }

    /** Probeaufruf mit einer Identität (für den Wechsel auf das ausstehende Zertifikat). */
    suspend fun probe(config: ClusterConfig, identity: ClientIdentity) = api.probe(config, identity)

    /** Löscht alle Schlüssel des Clusters (nach dem Entfernen aus der Ablage). Scheitert ein Löschen, kommt der Fehler. */
    suspend fun remove(id: UUID): Unit = mutex.withLock {
        keys.inviteAliases(id).forEach { keys.deleteInviteKey(it) }
    }

    /**
     * Rest eines Einlösens, dessen Cluster nie gespeichert wurde (Vermerk): alle Schlüssel dieser ID löschen.
     * Ein gespeicherter Cluster wird nie angefasst. Scheitert ein Löschen, kommt der Fehler (Vermerk bleibt).
     */
    suspend fun sweep(id: UUID): Unit = mutex.withLock {
        if (repo.record(id) != null || repo.chain(id) != null) return@withLock
        keys.inviteAliases(id).filter { it !in inUse }.forEach { keys.deleteInviteKey(it) }
    }

    /** Schließt einen unterbrochenen Wechsel ab bzw. räumt Reste auf (idempotent, siehe Klassenbeschreibung). */
    suspend fun repair(id: UUID): Unit = mutex.withLock { repairLocked(id) }

    /** Nur unter [mutex]. Bestmöglich: ein scheiterndes Aufräumen hält keinen Vorgang auf (nächstes Mal erneut). */
    private fun repairLocked(id: UUID) {
        val current = repo.chain(id) ?: return // unbekannter Cluster: nie anfassen
        if (current.keyAlias == null) return // kein eingeladener Cluster
        val pending = repo.pendingChain(id)
        if (pending != null && (pending.keyAlias == null || pending.keyAlias == current.keyAlias || pending.sameCertificates(current))) {
            runCatching { repo.dropPendingChain(id) }
        }
        val named = setOfNotNull(current.keyAlias, repo.pendingChain(id)?.keyAlias)
        val aliases = runCatching { keys.inviteAliases(id) }.getOrDefault(emptyList())
        for (a in aliases) if (a !in named && a !in inUse) runCatching { keys.deleteInviteKey(a) }
    }

    /** Nur unter [mutex]: aktuelle Identität. */
    private fun current(id: UUID): ClientIdentity = mapDeviceKeyErrors {
        val chain = repo.chain(id) ?: throw DeviceKeyLost()
        val alias = chain.keyAlias ?: throw DeviceKeyLost()
        ClientIdentity(chain.chainDer, keys.invitePrivateKey(alias))
    }

    /** Kurz unter der Sperre, auch wenn der Aufrufer abgebrochen wurde (Aufräumen). */
    private suspend fun <T> locked(block: () -> T): T = withContext(NonCancellable) { mutex.withLock { block() } }
}
