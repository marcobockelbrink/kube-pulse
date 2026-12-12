package io.github.marcobockelbrink.kubepulse.model

import io.github.marcobockelbrink.kubepulse.agent.InviteException
import io.github.marcobockelbrink.kubepulse.core.Access
import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.security.DeviceKeys
import io.github.marcobockelbrink.kubepulse.security.leafMatchesKey
import io.github.marcobockelbrink.kubepulse.store.ClusterRecord
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.async
import kotlinx.coroutines.test.TestScope
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.security.interfaces.ECPublicKey
import java.util.UUID

/**
 * Ablage eingeladener Geräte (Android-Pendant zu iOS `InviteEnrollmentTests`/`InterruptedPromotionTests`): je
 * Cluster zwei Schlüssel-Fächer, der gespeicherte Ketten-Datensatz nennt den Alias; der Wechsel ist ein
 * Schreibvorgang. Nach jeder Unterbrechung bleibt ein funktionierendes Paar (Schlüssel, Zertifikat).
 */
@OptIn(ExperimentalCoroutinesApi::class)
class InviteIdentitiesTest {
    private class Rig(val env: TestEnv, val agent: FakeInviteAgent, val ids: InviteIdentities, val id: UUID)

    private fun inviteConfig(id: UUID = UUID.randomUUID()) =
        ClusterConfig(id, "Prod", "kp.example.com:9090", "kp.example.com:9443", Access.Invite("anna", ""), byteArrayOf(1, 2, 3))

    /** Eingeladener, gespeicherter Cluster (wie nach dem Einlösen in der App). */
    private suspend fun TestScope.rig(): Rig {
        val env = TestEnv(this)
        check(env.repo.open())
        val agent = FakeInviteAgent { env.clock.instant() }
        val ids = InviteIdentities(env.repo, env.keys, agent, env.clock)
        val cfg = inviteConfig()
        val r = ids.redeem(cfg, "inv-1", ByteArray(32) { 0x11 }) {}
        val config = cfg.copy(access = Access.Invite(r.person, r.deviceId))
        env.repo.putCluster(ClusterRecord(config, env.clock.instant(), r.chain.notAfter, null, null), r.chain)
        return Rig(env, agent, ids, cfg.id)
    }

    private fun a(id: UUID) = DeviceKeys.inviteAlias(id, 'a')
    private fun b(id: UUID) = DeviceKeys.inviteAlias(id, 'b')

    /** Die Identität funktioniert: Kette vorhanden, Schlüssel unter dem genannten Alias passt zum Blatt. */
    private suspend fun Rig.works(): String {
        val identity = ids.identity(id)
        val alias = env.repo.chain(id)!!.keyAlias!!
        assertTrue("Schlüssel $alias passt zum Blatt", leafMatchesKey(identity.chainDer[0], env.keys.invitePublic(alias) as ECPublicKey))
        assertTrue(ids.chainValid(id))
        return identity.leaf
    }

    @Test
    fun redeemStoresIdentityOfTheCluster() = runTest {
        val r = rig()
        assertEquals(setOf(a(r.id)), r.env.keys.inviteAliases())
        assertEquals(a(r.id), r.env.repo.chain(r.id)!!.keyAlias)
        assertEquals(listOf("inv-1"), r.agent.redeemRequests.map { it.first })
        assertEquals(r.agent.lastIssued, r.works())
    }

    @Test
    fun redeemFailureLeavesNothing() = runTest {
        val env = TestEnv(this)
        check(env.repo.open())
        val agent = FakeInviteAgent { env.clock.instant() }
        val ids = InviteIdentities(env.repo, env.keys, agent, env.clock)
        agent.failRedeem(InviteException.Invalid())
        val cfg = inviteConfig()
        var sent = false
        val e = runCatching { ids.redeem(cfg, "inv-1", ByteArray(32)) { sent = true } }.exceptionOrNull()
        assertTrue("$e", e is InviteException.Invalid)
        assertTrue(sent)
        assertTrue("kein Schlüssel bleibt: ${env.keys.inviteAliases()}", env.keys.inviteAliases().isEmpty())
        assertNull(env.repo.chain(cfg.id))

        // Abgelehnte Kette (anderer Schlüssel): ebenfalls nichts übrig.
        agent.mismatchedChainOnce = true
        val e2 = runCatching { ids.redeem(cfg, "inv-1", ByteArray(32)) {} }.exceptionOrNull()
        assertTrue("$e2", e2 is InviteException.InvalidResponse)
        assertTrue(env.keys.inviteAliases().isEmpty())
    }

    @Test
    fun renewGeneratesNewKey() = runTest {
        val r = rig()
        val oldLeaf = r.works()
        val oldKey = r.env.keys.invitePublic(a(r.id))

        r.ids.renew(r.id)

        assertEquals("mit dem aktuellen Zertifikat", listOf(oldLeaf), r.agent.renewLeaves)
        val pending = assertNotNull(r.ids.pending(r.id)).let { r.ids.pending(r.id)!! }
        assertEquals(b(r.id), r.env.repo.pendingChain(r.id)!!.keyAlias)
        assertNotEquals("neuer Schlüssel", oldKey, r.env.keys.invitePublic(b(r.id)))
        assertEquals(r.agent.lastIssued, pending.identity.leaf)
        assertEquals(r.env.clock.instant(), pending.receivedAt)
        assertEquals("altes Paar bleibt aktuell", oldLeaf, r.works())
        assertEquals(oldKey, r.env.keys.invitePublic(a(r.id)))
    }

    /** Verlängern scheitert beim Anlegen des Schlüssels, beim Aufruf oder beim Speichern: altes Paar bleibt, neuer Schlüssel weg. */
    @Test
    fun renewFailureKeepsCurrentAndDropsNewKey() = runTest {
        for (stage in listOf("key", "call", "store")) {
            val r = rig()
            val oldLeaf = r.works()
            when (stage) {
                "key" -> r.env.keys.failCreate = true
                "call" -> r.agent.failRenew(InviteException.Unavailable())
                "store" -> r.env.sealer.failSeal = true
            }
            val e = runCatching { r.ids.renew(r.id) }.exceptionOrNull()
            assertNotNull(stage, e)
            r.env.keys.failCreate = false
            r.env.sealer.failSeal = false
            assertEquals(stage, setOf(a(r.id)), r.env.keys.inviteAliases())
            assertNull(stage, r.env.repo.pendingChain(r.id))
            assertNull(stage, r.ids.pending(r.id))
            assertEquals(stage, oldLeaf, r.works())
            // Auch nach einem Neustart (Ablage neu gelesen) dasselbe.
            assertNull(stage, r.env.reopen().pendingChain(r.id))
        }
    }

    @Test
    fun promotePendingReplacesCurrent() = runTest {
        val r = rig()
        r.ids.renew(r.id)
        val newLeaf = r.agent.lastIssued
        val notAfter = r.ids.promote(r.id)

        assertEquals(r.agent.lastIssuedNotAfter, notAfter)
        assertEquals(newLeaf, r.works())
        assertEquals("alter Schlüssel gelöscht", setOf(b(r.id)), r.env.keys.inviteAliases())
        assertNull(r.env.repo.pendingChain(r.id))
        assertEquals(notAfter, r.ids.currentNotAfter(r.id))
        // Nächstes Verlängern nimmt wieder das freie Fach.
        r.ids.renew(r.id)
        assertEquals(a(r.id), r.env.repo.pendingChain(r.id)!!.keyAlias)
        assertEquals(newLeaf, r.works())
    }

    /**
     * Unterbrechung nach dem Umschalten des Datensatzes, bevor der alte Alias gelöscht ist (wie ein Absturz dort),
     * dann Laden, gescheitertes oder gelungenes Verlängern: immer ein funktionierendes Paar, am Ende genau ein
     * Schlüssel. Dazu ein Rest-Schlüssel aus einem abgebrochenen Verlängern (Absturz nach dem Anlegen).
     */
    @Test
    fun interruptedPromotionKeepsWorkingIdentity() = runTest {
        for (next in listOf("load", "renewFails", "renewSucceeds", "restart")) {
            val r = rig()
            r.ids.renew(r.id)
            val newLeaf = r.agent.lastIssued
            r.env.keys.failDelete = true // Löschen des alten Alias kommt nicht mehr zustande
            r.ids.promote(r.id)
            r.env.keys.failDelete = false
            assertEquals(next, setOf(a(r.id), b(r.id)), r.env.keys.inviteAliases())
            assertEquals("$next: Datensatz schon umgeschaltet", b(r.id), r.env.repo.chain(r.id)!!.keyAlias)

            when (next) {
                "load" -> {
                    assertEquals(next, newLeaf, r.works())
                    assertEquals("$next: alter Rest weg", setOf(b(r.id)), r.env.keys.inviteAliases())
                }
                "renewFails" -> {
                    r.agent.failRenew(InviteException.Unavailable())
                    assertTrue(runCatching { r.ids.renew(r.id) }.isFailure)
                    assertEquals(next, newLeaf, r.works())
                    assertEquals(next, setOf(b(r.id)), r.env.keys.inviteAliases())
                }
                "renewSucceeds" -> {
                    r.ids.renew(r.id)
                    assertEquals("$next: mit dem neuen aktuellen", newLeaf, r.agent.renewLeaves.last())
                    assertEquals(next, newLeaf, r.works())
                    assertEquals(next, a(r.id), r.env.repo.pendingChain(r.id)!!.keyAlias)
                    r.ids.promote(r.id)
                    assertEquals(next, r.agent.lastIssued, r.works())
                    assertEquals("$next: genau ein Schlüssel", setOf(a(r.id)), r.env.keys.inviteAliases())
                }
                "restart" -> {
                    val reopened = InviteIdentities(r.env.reopen(), r.env.keys, r.agent, r.env.clock)
                    assertEquals(next, newLeaf, reopened.identity(r.id).leaf)
                    assertEquals(next, setOf(b(r.id)), r.env.keys.inviteAliases())
                }
            }
        }

        // Absturz nach dem Anlegen des neuen Schlüssels, vor dem Speichern der ausstehenden Kette; dann Neustart.
        val r = rig()
        val leaf = r.works()
        r.env.keys.createInviteKey(b(r.id))
        val restarted = InviteIdentities(r.env.reopen(), r.env.keys, r.agent, r.env.clock)
        assertEquals(leaf, restarted.identity(r.id).leaf)
        assertEquals("unbenannter Rest gelöscht", setOf(a(r.id)), r.env.keys.inviteAliases())
    }

    /** Die Reparatur löscht nie einen Schlüssel, den ein gespeichertes Zertifikat braucht, und nie Schlüssel unbekannter Cluster. */
    @Test
    fun repairNeverDeletesKeyOfStoredCertificate() = runTest {
        val r = rig()
        r.ids.renew(r.id)
        r.ids.repair(r.id)
        assertEquals(setOf(a(r.id), b(r.id)), r.env.keys.inviteAliases())
        assertNotNull(r.ids.pending(r.id))

        val unknown = UUID.randomUUID()
        r.env.keys.createInviteKey(a(unknown))
        r.ids.repair(unknown)
        assertTrue("unbekannter Cluster unberührt", a(unknown) in r.env.keys.inviteAliases())
    }

    @Test
    fun dropPendingDeletesOnlyThePendingKey() = runTest {
        val r = rig()
        val leaf = r.works()
        r.ids.renew(r.id)
        r.ids.dropPending(r.id)
        assertNull(r.ids.pending(r.id))
        assertEquals(setOf(a(r.id)), r.env.keys.inviteAliases())
        assertEquals(leaf, r.works())
    }

    @Test
    fun removeInviteIdentityDeletesBothKeysAndChains() = runTest {
        val r = rig()
        r.ids.renew(r.id)
        r.env.repo.removeCluster(r.id)
        r.ids.remove(r.id)
        assertTrue(r.env.keys.inviteAliases().isEmpty())
        assertNull(r.env.repo.chain(r.id))
        assertNull(r.env.repo.pendingChain(r.id))
        assertFalse(runCatching { r.ids.identity(r.id) }.isSuccess)
    }

    @Test
    fun sweepDeletesKeysOfUnknownCluster() = runTest {
        val r = rig()
        val unknown = UUID.randomUUID()
        r.env.keys.createInviteKey(a(unknown))
        r.ids.sweep(unknown)
        assertEquals(setOf(a(r.id)), r.env.keys.inviteAliases())
        // Ein bekannter Cluster wird nie gefegt.
        r.ids.sweep(r.id)
        assertEquals(setOf(a(r.id)), r.env.keys.inviteAliases())
    }

    /** Abgelaufene aktuelle Kette: ungültig (dann versucht die App einmal die ausstehende). */
    @Test
    fun expiredCurrentChainIsInvalid() = runTest {
        val r = rig()
        r.env.clockOffset = java.time.Duration.ofDays(31)
        assertFalse(r.ids.chainValid(r.id))
    }

    /** Entfernen während eines laufenden Verlängerns: kein Schlüssel bleibt, und das Entfernen meldet den laufenden Vorgang. */
    @Test
    fun removeDuringRenewalLeavesNoKey() = runTest {
        val r = rig()
        val gate = kotlinx.coroutines.CompletableDeferred<Unit>()
        r.agent.renewGate = gate
        val renewal = async { runCatching { r.ids.renew(r.id) } }
        testScheduler.runCurrent()
        assertEquals("neuer Schlüssel angelegt", setOf(a(r.id), b(r.id)), r.env.keys.inviteAliases())

        r.env.repo.removeCluster(r.id)
        assertFalse("Verlängern läuft noch: Vermerk nicht löschen", r.ids.remove(r.id))
        gate.complete(Unit)
        assertTrue(renewal.await().isFailure)
        assertTrue("kein Rest: ${r.env.keys.inviteAliases()}", r.env.keys.inviteAliases().isEmpty())
        assertTrue("danach nichts mehr in Arbeit", r.ids.remove(r.id))
    }

    /** Lesen zählt die Aliasse nicht bei jedem Aufruf auf: einmal je Cluster, danach nur nach ändernden Schritten. */
    @Test
    fun repairListsAliasesOnlyOnceForReads() = runTest {
        val r = rig()
        val reopened = InviteIdentities(r.env.reopen(), r.env.keys, r.agent, r.env.clock)
        r.env.keys.aliasListings = 0
        repeat(5) {
            reopened.identity(r.id)
            reopened.chainValid(r.id)
            reopened.currentNotAfter(r.id)
            reopened.pending(r.id)
        }
        assertEquals("einmal beim ersten Zugriff", 1, r.env.keys.aliasListings)
        reopened.renew(r.id)
        val afterRenew = r.env.keys.aliasListings
        repeat(3) { reopened.identity(r.id) }
        assertEquals(afterRenew, r.env.keys.aliasListings)
    }

    // Fix-Runde 2

    /** Entfernen während des Aufrufs, Datensatz noch da: das Verlängern speichert nichts und lässt keinen Schlüssel. */
    @Test
    fun removeDuringRenewalCallStoresNothing() = runTest {
        val r = rig()
        val gate = kotlinx.coroutines.CompletableDeferred<Unit>()
        r.agent.renewGate = gate
        val renewal = async { runCatching { r.ids.renew(r.id) } }
        testScheduler.runCurrent()
        assertFalse(r.ids.remove(r.id))
        gate.complete(Unit)
        assertTrue(renewal.await().isFailure)
        assertNull("keine ausstehende Kette gespeichert", r.env.repo.pendingChain(r.id))
        assertTrue("kein Schlüssel: ${r.env.keys.inviteAliases()}", r.env.keys.inviteAliases().isEmpty())
    }

    /** Schon entfernt (Löschen der Schlüssel scheiterte), Datensatz noch da: kein neuer Schlüssel, kein `RenewDevice`. */
    @Test
    fun renewAfterRemovalStartsNothing() = runTest {
        val r = rig()
        r.env.keys.failDelete = true
        assertTrue(runCatching { r.ids.remove(r.id) }.isFailure)
        r.env.keys.failDelete = false
        val creates = r.env.keys.inviteCreates
        assertTrue(runCatching { r.ids.renew(r.id) }.isFailure)
        assertEquals("kein neuer Schlüssel", creates, r.env.keys.inviteCreates)
        assertEquals("kein Aufruf", 0, r.agent.renewCount)
        assertEquals(setOf(a(r.id)), r.env.keys.inviteAliases())
    }

    /** Eine ausstehende Kette, deren Schlüssel nicht passt, wird verworfen und der Schlüssel sofort gelöscht. */
    @Test
    fun mismatchedPendingKeyIsRemovedAtOnce() = runTest {
        val r = rig()
        r.ids.renew(r.id)
        r.env.keys.createInviteKey(b(r.id)) // anderer Schlüssel unter dem Alias der ausstehenden Kette
        assertNull(r.ids.pending(r.id))
        assertNull(r.env.repo.pendingChain(r.id))
        assertEquals("verwaister Schlüssel weg", setOf(a(r.id)), r.env.keys.inviteAliases())
    }

    /** Eine früher entfernte ID (nie gespeichert) blockiert ein späteres Einlösen unter derselben ID nicht. */
    @Test
    fun redeemClearsStaleRemoval() = runTest {
        val env = TestEnv(this)
        check(env.repo.open())
        val agent = FakeInviteAgent { env.clock.instant() }
        val ids = InviteIdentities(env.repo, env.keys, agent, env.clock)
        val cfg = inviteConfig()
        ids.remove(cfg.id)
        val red = ids.redeem(cfg, "inv-1", ByteArray(32)) {}
        env.repo.putCluster(ClusterRecord(cfg.copy(access = Access.Invite(red.person, red.deviceId)), env.clock.instant(), red.chain.notAfter, null, null), red.chain)
        ids.renew(cfg.id)
        assertNotNull(ids.pending(cfg.id))
    }
}
