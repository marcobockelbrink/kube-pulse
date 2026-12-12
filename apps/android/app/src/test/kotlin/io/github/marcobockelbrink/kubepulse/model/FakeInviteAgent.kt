package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.agent.ClientIdentity
import io.github.marcobockelbrink.kubepulse.agent.EnrolledChain
import io.github.marcobockelbrink.kubepulse.agent.InvitationApi
import io.github.marcobockelbrink.kubepulse.agent.InviteException
import io.github.marcobockelbrink.kubepulse.agent.InviteRedemption
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.PulseStatus
import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSource
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSourceException
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.flow
import java.time.Duration
import java.time.Instant

/** Hex eines Blattzertifikats (Vergleich in Listen). */
fun leafHex(der: ByteArray): String = der.joinToString("") { "%02x".format(it) }

/** Blatt der Geräte-Identität. */
val ClientIdentity.leaf: String get() = leafHex(chainDer[0])

/**
 * Agent-Attrappe für eingeladene Geräte (wie `FakeInviteAgent` in den iOS-Tests): Einlösen, Verlängern und
 * Probeaufruf, dazu Puls-Ströme je Client-Zertifikat. Ablehnungen hängen am Blatt des Zertifikats.
 */
class FakeInviteAgent(private val now: () -> Instant) : InvitationApi {
    var person = "anna"
    val deviceId = "0123456789abcdef0123456789abcdef"

    /** Fehler der nächsten Einlöse- bzw. Verlängerungsaufrufe (danach Erfolg). */
    val redeemQueue = ArrayDeque<Exception>()
    val renewQueue = ArrayDeque<Exception>()

    val redeemRequests = mutableListOf<Pair<String, ByteArray>>()
    val renewLeaves = mutableListOf<String>()
    val probes = mutableListOf<String>()
    val watches = mutableListOf<String>()
    val closed = mutableListOf<String>()

    /** Tokens, mit denen Ströme geöffnet wurden (eingeladen: nie eins). */
    val watchTokens = mutableListOf<String>()
    var lastIssued: String? = null
    var lastIssuedNotAfter: Instant? = null

    /** Einmal eine Kette für einen anderen Schlüssel zurückgeben (abgelehnte Antwort nach dem Senden). */
    var mismatchedChainOnce = false

    /** Hält das nächste Verlängern im Aufruf an, bis es abgeschlossen wird. */
    var renewGate: kotlinx.coroutines.CompletableDeferred<Unit>? = null

    /** Neue Zertifikate sind zunächst auf dieser Replika nicht sichtbar (Unavailable). */
    var newCertsStartUnavailable = false

    private val revoked = mutableSetOf<String>()
    private val denied = mutableSetOf<String>()
    private val unavailable = mutableSetOf<String>()
    private val unauthenticated = mutableSetOf<String>()
    private val open = mutableListOf<Pair<String, Channel<Throwable?>>>()

    val redeemCount get() = redeemRequests.size
    val renewCount get() = renewLeaves.size

    fun failRedeem(vararg e: Exception) = redeemQueue.addAll(e)
    fun failRenew(vararg e: Exception) = renewQueue.addAll(e)
    fun revoke(leaf: String) {
        revoked += leaf
        end(leaf, PulseSourceException.PermissionDenied("revoked"))
    }
    fun deny(leaf: String) {
        denied += leaf
        end(leaf, PulseSourceException.PermissionDenied("access_denied"))
    }
    fun makeUnavailable(leaf: String) {
        unavailable += leaf
        end(leaf, PulseSourceException.Other())
    }
    fun makeAvailable(leaf: String) {
        unavailable -= leaf
    }
    fun rejectAsUnauthenticated(leaf: String) {
        unauthenticated += leaf
        end(leaf, PulseSourceException.Unauthenticated())
    }

    /** Ein neuer Puls auf allen offenen Strömen. */
    fun pulseAll() = open.toList().forEach { it.second.trySend(null) }

    private fun end(leaf: String, e: Throwable) = open.filter { it.first == leaf }.forEach { it.second.trySend(e) }

    private fun deviceRejection(leaf: String): InviteException? = when (leaf) {
        in revoked -> InviteException.Revoked()
        in denied -> InviteException.AccessDenied()
        in unavailable -> InviteException.Unavailable()
        in unauthenticated -> InviteException.Rejected()
        else -> null
    }

    private fun streamRejection(leaf: String): PulseSourceException? = when (leaf) {
        in revoked -> PulseSourceException.PermissionDenied("revoked")
        in denied -> PulseSourceException.PermissionDenied("access_denied")
        in unavailable -> PulseSourceException.Other()
        in unauthenticated -> PulseSourceException.Unauthenticated()
        else -> null
    }

    private fun issue(key: DeviceKeyMaterial): EnrolledChain {
        val notAfter = now().plus(Duration.ofDays(30))
        val chain = DeviceChains.chainFor(key.publicKey)
        lastIssued = leafHex(chain[0])
        lastIssuedNotAfter = notAfter
        return EnrolledChain(chain, notAfter)
    }

    override suspend fun redeem(config: ClusterConfig, invitationId: String, code: ByteArray, key: DeviceKeyMaterial, onSent: () -> Unit): InviteRedemption {
        key.signer.signDer(byteArrayOf(1)) // wie die CSR
        onSent()
        redeemRequests += invitationId to code.copyOf()
        redeemQueue.removeFirstOrNull()?.let { throw it }
        val k = if (mismatchedChainOnce) {
            mismatchedChainOnce = false
            val other = FakeKeys.newKeyPair()
            DeviceKeyMaterial(other.public as java.security.interfaces.ECPublicKey) { ByteArray(0) }
        } else {
            key
        }
        return InviteRedemption(issue(k), person, deviceId)
    }

    override suspend fun renew(config: ClusterConfig, current: ClientIdentity, newKey: DeviceKeyMaterial): EnrolledChain {
        newKey.signer.signDer(byteArrayOf(1))
        renewLeaves += current.leaf
        renewGate?.let { renewGate = null; it.await() }
        renewQueue.removeFirstOrNull()?.let { throw it }
        deviceRejection(current.leaf)?.let { throw it }
        val chain = issue(newKey)
        if (newCertsStartUnavailable) unavailable += lastIssued!!
        return chain
    }

    override suspend fun probe(config: ClusterConfig, identity: ClientIdentity) {
        val leaf = identity.leaf
        probes += leaf
        deviceRejection(leaf)?.let { throw it }
        // Wie der Agent: der erste Aufruf mit dem neuen Zertifikat macht es gültig und beendet die offenen
        // Ströme des alten mit `revoked`.
        open.filter { it.first != leaf }.forEach { it.second.trySend(PulseSourceException.PermissionDenied("revoked")) }
    }

    /** Puls-Strom mit [identity] (mTLS). */
    fun source(identity: ClientIdentity): PulseSource = object : PulseSource {
        override suspend fun open(token: String): Flow<PulseSnapshot> {
            val leaf = identity.leaf
            watches += leaf
            watchTokens += token
            streamRejection(leaf)?.let { throw it }
            val ch = Channel<Throwable?>(Channel.UNLIMITED)
            val entry = leaf to ch
            open += entry
            return flow {
                try {
                    emit(PulseSnapshot(PulseStatus.GREEN, 15, nodesTotal = 1, nodesReady = 1))
                    for (x in ch) {
                        if (x != null) throw x
                        emit(PulseSnapshot(PulseStatus.GREEN, 15, nodesTotal = 1, nodesReady = 1))
                    }
                } finally {
                    open.remove(entry)
                    closed += leaf
                }
            }
        }
    }
}
