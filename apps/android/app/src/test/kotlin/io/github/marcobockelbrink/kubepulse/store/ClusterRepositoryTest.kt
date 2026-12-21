package io.github.marcobockelbrink.kubepulse.store

import io.github.marcobockelbrink.kubepulse.core.push.PushSwitches
import io.github.marcobockelbrink.kubepulse.model.ClusterRow
import io.github.marcobockelbrink.kubepulse.model.SoftSealer
import io.github.marcobockelbrink.kubepulse.model.TestEnv
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import java.io.File
import java.nio.file.Files

@OptIn(ExperimentalCoroutinesApi::class)
@RunWith(RobolectricTestRunner::class)
class ClusterRepositoryTest {
    /** So schrieb die Ablage Einträge, bevor es Push-Schalter gab (kein Feld `push`). */
    private val oldStore = """
        {"v":1,"clusters":[{"id":"0b6c8c5e-4a8f-4a39-9c39-2b8f0b8d1e11","name":"Alt",
        "addr":"alt.example.org:9090","enroll":"alt.example.org:9443",
        "issuer":"https://login.example.org/realms/kube-pulse","client":"kube-pulse","ca":"AQID",
        "enrolled_at_ms":1800000000000,"device_not_after_ms":1802592000000,"signed_in_as":"alice"}],
        "chains":{},"tokens":{},"unbound":[],"push":{}}
    """.trimIndent()

    @Test
    fun oldRecordsDecodeWithPushOff() = runTest {
        val env = TestEnv(this)
        env.file.writeBytes(env.sealer.seal(oldStore.toByteArray()))

        assertTrue(env.repo.open())
        val record = env.repo.records().single()
        assertEquals("Alt", record.config.name)
        assertNull("nie eingestellt", record.push)
        assertEquals(0, env.wipes)

        val model = env.model()
        runCurrent()
        assertEquals(ClusterRow.PUSH_OFF, model.clusters.value.single().push)
    }

    @Test
    fun unreadableStoreIsNeverOverwritten() {
        val dir = Files.createTempDirectory("kp-store").toFile()
        val file = File(dir, "store.bin").apply { writeBytes(byteArrayOf(1, 2, 3, 4)) }
        var wipes = 0
        val repo = ClusterRepository(SecureFile(file, SoftSealer())) { wipes++ }

        assertFalse(repo.open())
        assertTrue(runCatching { repo.saveTokens("https://x.example", TestEnvTokens.sample) }.exceptionOrNull() is StoreUnavailable)
        assertEquals(listOf<Byte>(1, 2, 3, 4), file.readBytes().toList())
        assertEquals("keine Neuinstallation", 0, wipes)
    }

    @Test
    fun storeThatCannotBeCheckedIsNeverWipedOrOverwritten() {
        // Datei vorhanden, aber ihr Verzeichnis ist nicht zugänglich (wie gesperrter Speicher vor dem ersten
        // Entsperren oder EACCES/EIO): das ist keine Neuinstallation.
        val dir = Files.createTempDirectory("kp-store").toFile()
        val locked = File(dir, "store").apply { mkdirs() }
        val file = File(locked, "store.bin")
        val sealer = SoftSealer()
        assertTrue(ClusterRepository(SecureFile(file, sealer)) {}.open())
        val bytes = file.readBytes()
        var wipes = 0
        check(locked.setExecutable(false, false) && locked.setReadable(false, false))
        try {
            val repo = ClusterRepository(SecureFile(file, sealer)) { wipes++ }
            assertFalse(repo.open())
            assertEquals(StoreStatus.UNAVAILABLE, repo.status)
            assertEquals("keine Schlüssel gelöscht", 0, wipes)
        } finally {
            locked.setExecutable(true, false)
            locked.setReadable(true, false)
        }
        assertEquals("Datei unverändert", bytes.toList(), file.readBytes().toList())
        assertTrue(ClusterRepository(SecureFile(file, sealer)) { wipes++ }.open())
        assertEquals(0, wipes)
    }

    @Test
    fun lockedUserNeverCountsAsFreshInstall() {
        // Vor dem ersten Entsperren sind Dateinamen im CE-Speicher nicht auffindbar: „fehlt“ wäre gelogen.
        val dir = Files.createTempDirectory("kp-store").toFile()
        val file = File(dir, "store.bin")
        var wipes = 0
        val repo = ClusterRepository(SecureFile(file, SoftSealer()), userUnlocked = { false }) { wipes++ }
        assertFalse(repo.open())
        assertEquals(StoreStatus.UNAVAILABLE, repo.status)
        assertEquals(0, wipes)
        assertFalse("nichts angelegt", file.exists())
    }

    @Test
    fun missingFileWipesKeysOnceAndCreatesEmptyStore() {
        val dir = Files.createTempDirectory("kp-store").toFile()
        val file = File(dir, "store.bin")
        val sealer = SoftSealer()
        var wipes = 0
        assertTrue(ClusterRepository(SecureFile(file, sealer)) { wipes++ }.open())
        assertEquals(1, wipes)
        assertTrue(file.isFile)
        assertTrue(ClusterRepository(SecureFile(file, sealer)) { wipes++ }.open())
        assertEquals("Datei vorhanden: nichts löschen", 1, wipes)
    }

    /** So schreibt die Ablage heute (vor den Einladungen) einen OIDC-Cluster samt Kette: muss weiter lesbar sein. */
    private val currentOidcStore = """
        {"v":1,"clusters":[{"id":"0b6c8c5e-4a8f-4a39-9c39-2b8f0b8d1e11","name":"Prod",
        "addr":"kp.example.org:9090","enroll":"kp.example.org:9443",
        "issuer":"https://login.example.org/realms/kube-pulse","client":"kube-pulse","ca":"AQID",
        "enrolled_at_ms":1800000000000,"device_not_after_ms":1802592000000,"signed_in_as":"alice",
        "push":{"red":true,"yellow":false,"green":false,"details":false}}],
        "chains":{"0b6c8c5e-4a8f-4a39-9c39-2b8f0b8d1e11":{"der":["CQk=","CAg="],"not_after_ms":1802592000000}},
        "tokens":{},"unbound":[],"push":{},"push_synced":{},"push_unsubscribe":[]}
    """.trimIndent()

    @Test
    fun storedOidcConfigStillDecodes() = runTest {
        val env = TestEnv(this)
        env.file.writeBytes(env.sealer.seal(currentOidcStore.toByteArray()))
        assertTrue(env.repo.open())
        val id = java.util.UUID.fromString("0b6c8c5e-4a8f-4a39-9c39-2b8f0b8d1e11")
        val r = env.repo.record(id)!!
        assertEquals(
            io.github.marcobockelbrink.kubepulse.core.Access.Oidc(java.net.URI("https://login.example.org/realms/kube-pulse"), "kube-pulse"),
            r.config.access,
        )
        assertEquals("kp.example.org:9443", r.config.enrollAddr)
        assertTrue(r.config.serverCaDer.contentEquals(byteArrayOf(1, 2, 3)))
        assertEquals(java.time.Instant.ofEpochMilli(1802592000000), r.deviceNotAfter)
        assertNull(r.renewAttemptAt)
        val chain = env.repo.chain(id)!!
        assertEquals(listOf(listOf<Byte>(9, 9), listOf<Byte>(8, 8)), chain.chainDer.map { it.toList() })
        assertNull("OIDC: kein Alias", chain.keyAlias)
        assertNull(env.repo.pendingChain(id))

        // Wieder gespeichert, bleibt das OIDC-Format gleich (ältere Builds lesen es weiter).
        env.repo.setPush(id, io.github.marcobockelbrink.kubepulse.core.push.PushSwitches(red = false, yellow = true, green = false, details = false))
        val json = String(env.sealer.open(env.file.readBytes()))
        assertTrue(json, json.contains("\"issuer\":\"https://login.example.org/realms/kube-pulse\""))
        assertTrue(json, json.contains("\"client\":\"kube-pulse\""))
        assertFalse(json, json.contains("\"access\""))
        assertFalse(json, json.contains("pending_chains"))
    }

    @Test
    fun inviteConfigRoundTrips() = runTest {
        val env = TestEnv(this)
        check(env.repo.open())
        val id = java.util.UUID.randomUUID()
        val config = io.github.marcobockelbrink.kubepulse.core.ClusterConfig(
            id, "Eingeladen", "kp.example.com:9090", "kp.example.com:9443",
            io.github.marcobockelbrink.kubepulse.core.Access.Invite("anna-k", "0123456789abcdef0123456789abcdef"), byteArrayOf(4, 5),
        )
        val now = env.clock.instant()
        val record = ClusterRecord(config, now, now.plusSeconds(86_400), null, null, renewAttemptAt = now.minusSeconds(5))
        env.repo.putCluster(record, StoredChain(listOf(byteArrayOf(1), byteArrayOf(2)), now.plusSeconds(86_400), "kp.invite.$id.a"))
        env.repo.setPendingChain(id, StoredChain(listOf(byteArrayOf(3), byteArrayOf(2)), now.plusSeconds(2 * 86_400), "kp.invite.$id.b", now))

        val again = env.reopen()
        assertEquals(record, again.record(id))
        assertEquals(config.access, again.record(id)!!.config.access)
        assertNull("eingeladen: kein Aussteller", again.record(id)!!.config.oidc)
        val chain = again.chain(id)!!
        assertEquals("kp.invite.$id.a", chain.keyAlias)
        assertNull(chain.receivedAt)
        val pending = again.pendingChain(id)!!
        assertEquals("kp.invite.$id.b", pending.keyAlias)
        assertEquals(now, pending.receivedAt)
        assertEquals(listOf<Byte>(3), pending.chainDer[0].toList())

        // Wechsel: ein Schreibvorgang, danach nur noch die neue Kette.
        val writes = env.sealer.seals
        again.promotePending(id)
        assertEquals("ein Schreibvorgang", writes + 1, env.sealer.seals)
        val after = env.reopen()
        assertEquals("kp.invite.$id.b", after.chain(id)!!.keyAlias)
        assertNull(after.pendingChain(id))
        after.removeCluster(id)
        assertNull(env.reopen().pendingChain(id))
    }

    /** Eine unbekannte künftige Zugangsart stürzt nicht ab: die Ablage gilt als nicht lesbar (nichts wird überschrieben). */
    @Test
    fun unknownAccessKindDoesNotCrash() = runTest {
        val env = TestEnv(this)
        val future = currentOidcStore.replace("\"client\":\"kube-pulse\",", "\"client\":\"kube-pulse\",\"access\":\"passkey\",")
        val sealed = env.sealer.seal(future.toByteArray())
        env.file.writeBytes(sealed)
        assertFalse(env.repo.open())
        assertEquals(StoreStatus.UNAVAILABLE, env.repo.status)
        assertTrue("nicht überschrieben", env.file.readBytes().contentEquals(sealed))
        assertEquals(0, env.wipes)
    }



    /**
     * `putCluster(id, …, change)` wendet die Änderung auf den gespeicherten Stand an, nie auf die übergebene
     * (womöglich ältere) Ersatzkopie; fehlt der Cluster, wird die Ersatzkopie angelegt. Kette neu, ausstehende weg.
     */
    @Test
    fun putClusterWithChangeAppliesToStoredRecord() = runTest {
        val env = TestEnv(this)
        check(env.repo.open())
        val id = java.util.UUID.randomUUID()
        val config = io.github.marcobockelbrink.kubepulse.core.ClusterConfig(
            id, "Alt", "kp.example.com:9090", "kp.example.com:9443",
            io.github.marcobockelbrink.kubepulse.core.Access.Invite("anna-k", "0123456789abcdef0123456789abcdef"), byteArrayOf(4, 5),
        )
        val now = env.clock.instant()
        val stale = ClusterRecord(config, now, now.plusSeconds(86_400), null, null)
        env.repo.putCluster(stale, StoredChain(listOf(byteArrayOf(1)), now.plusSeconds(86_400), "kp.invite.$id.a"))
        env.repo.setPendingChain(id, StoredChain(listOf(byteArrayOf(3)), now.plusSeconds(2 * 86_400), "kp.invite.$id.b", now))
        env.repo.updateRecord(id) { it.copy(config = it.config.copy(name = "Neu")) }

        val later = now.plusSeconds(40 * 86_400)
        env.repo.putCluster(id, StoredChain(listOf(byteArrayOf(7)), later, "kp.invite.$id.c"), fallback = stale) {
            it.copy(deviceNotAfter = later, signedInAs = "bob")
        }
        val again = env.reopen()
        val r = again.record(id)!!
        assertEquals("gespeicherter Name bleibt, nicht der aus der Ersatzkopie", "Neu", r.config.name)
        assertEquals(later, r.deviceNotAfter)
        assertEquals("bob", r.signedInAs)
        assertEquals(later, again.chain(id)!!.notAfter)
        assertNull("ausstehende Kette verworfen", again.pendingChain(id))

        val other = java.util.UUID.randomUUID()
        val fresh = ClusterRecord(config.copy(id = other, name = "Ersatz"), now, now.plusSeconds(86_400), null, null)
        env.repo.putCluster(other, StoredChain(listOf(byteArrayOf(9)), later, null), fallback = fresh) { it.copy(signedInAs = "carol") }
        assertEquals("fehlt der Cluster: Ersatzkopie mit Änderung", fresh.copy(signedInAs = "carol"), env.reopen().record(other))
    }
}

private object TestEnvTokens {
    val sample = io.github.marcobockelbrink.kubepulse.core.oidc.Tokens(
        "a", "r", null, java.time.Instant.EPOCH, true, "kube-pulse",
    )
}

/** Ablage: Schalter „Nicht erreichbar“, Stand beim Relay, Bestand der vorigen App-Version. */
class StoreSilenceTest {
    private val now = java.time.Instant.parse("2026-12-09T10:00:00Z")
    private val config = io.github.marcobockelbrink.kubepulse.model.testConfig("Produktion")
    private fun data(push: PushSwitches) = StoreData(
        records = listOf(ClusterRecord(config, now, now.plusSeconds(86_400), "alice", push)),
        chains = emptyMap(), tokens = emptyMap(), unbound = emptySet(), push = emptyMap(),
        synced = mapOf(config.id to "tag"),
    )

    /** Macht aus einer neuen Ablage eine der vorigen Version: ohne das Feld und ohne den Vermerk. */
    private fun asPreviousVersion(bytes: ByteArray): ByteArray {
        val root = kotlinx.serialization.json.Json.parseToJsonElement(bytes.toString(Charsets.UTF_8)) as kotlinx.serialization.json.JsonObject
        val clusters = (root.getValue("clusters") as kotlinx.serialization.json.JsonArray).map { c ->
            val o = c as kotlinx.serialization.json.JsonObject
            kotlinx.serialization.json.JsonObject(o + ("push" to kotlinx.serialization.json.JsonObject((o.getValue("push") as kotlinx.serialization.json.JsonObject) - "unreachable")))
        }
        return kotlinx.serialization.json.JsonObject(root - "push_unreachable" + ("clusters" to kotlinx.serialization.json.JsonArray(clusters)))
            .toString().toByteArray(Charsets.UTF_8)
    }

    @org.junit.Test
    fun storeOfThePreviousVersionStillLoadsAndSubscribesAgain() {
        val old = asPreviousVersion(StoreCodec.encode(data(PushSwitches(true, false, false, false))))
        val d = StoreCodec.decode(old)
        org.junit.Assert.assertEquals(PushSwitches(true, false, false, false, unreachable = true), d.records.single().push)
        org.junit.Assert.assertTrue("Anmeldung gilt als offen: einmal neu anmelden", d.synced.isEmpty())
        // Danach ist die Umstellung vermerkt.
        val again = StoreCodec.decode(StoreCodec.encode(d.copy(synced = mapOf(config.id to "tag"))))
        org.junit.Assert.assertEquals(mapOf(config.id to "tag"), again.synced)
    }

    @org.junit.Test
    fun switchedOffClusterOfThePreviousVersionStaysOff() {
        val d = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(PushSwitches(false, false, false, false)))))
        org.junit.Assert.assertFalse(d.records.single().push!!.anyOn)
    }

    @org.junit.Test
    fun relayStateAndNoSilenceRoundTrip() {
        val state = io.github.marcobockelbrink.kubepulse.core.push.ClusterRelayState(
            io.github.marcobockelbrink.kubepulse.core.push.SleepSchedule.weekendsOnly("Europe/Berlin"), now, now.plusSeconds(60),
        )
        val d = data(PushSwitches(true, false, false, false, unreachable = false))
            .copy(noSilence = setOf(config.id), relayStates = mapOf(config.id to state))
        val back = StoreCodec.decode(StoreCodec.encode(d))
        org.junit.Assert.assertEquals(setOf(config.id), back.noSilence)
        org.junit.Assert.assertEquals(mapOf(config.id to state), back.relayStates)
        org.junit.Assert.assertFalse(back.records.single().push!!.unreachable)
    }
}

/** Ablage: Schwelle für Sicherheitslücken, Umstellung des Bestands, Relay ohne Hinweise (wie iOS `PushRecord`). */
class StoreNoticesTest {
    private val now = java.time.Instant.parse("2026-12-09T10:00:00Z")
    private val config = io.github.marcobockelbrink.kubepulse.model.testConfig("Produktion")
    private val other = io.github.marcobockelbrink.kubepulse.model.testConfig("Staging")
    private val high = io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.HIGH
    private val off = io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.OFF

    private fun data(push: PushSwitches?, defaults: PushSwitches? = null) = StoreData(
        records = listOf(
            ClusterRecord(config, now, now.plusSeconds(86_400), "alice", push),
            ClusterRecord(other, now, now.plusSeconds(86_400), "alice", PushSwitches(false, false, false, false)),
        ),
        chains = emptyMap(), tokens = emptyMap(), unbound = emptySet(), push = emptyMap(),
        synced = mapOf(config.id to "tag"),
        pushDefaults = defaults,
    )

    /** Ablage der vorigen App-Version: ohne `cve` in den Schaltern und ohne den Vermerk. */
    private fun asPreviousVersion(bytes: ByteArray): ByteArray {
        val root = kotlinx.serialization.json.Json.parseToJsonElement(bytes.toString(Charsets.UTF_8)) as kotlinx.serialization.json.JsonObject
        fun strip(e: kotlinx.serialization.json.JsonElement?) = (e as? kotlinx.serialization.json.JsonObject)?.let { kotlinx.serialization.json.JsonObject(it - "cve") }
        val clusters = (root.getValue("clusters") as kotlinx.serialization.json.JsonArray).map { c ->
            val o = c as kotlinx.serialization.json.JsonObject
            strip(o["push"])?.let { kotlinx.serialization.json.JsonObject(o + ("push" to it)) } ?: o
        }
        var out = root - "push_notices" + ("clusters" to kotlinx.serialization.json.JsonArray(clusters))
        strip(root["push_defaults"])?.let { out = out + ("push_defaults" to it) }
        return kotlinx.serialization.json.JsonObject(out).toString().toByteArray(Charsets.UTF_8)
    }

    @org.junit.Test
    fun thresholdAndDeferralRoundTrip() {
        val d = data(PushSwitches(true, false, false, false, cveMin = io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.CRITICAL))
            .copy(noNotices = mapOf(config.id to DeferredNotices(now, high), other.id to DeferredNotices(now, null)), quiet = setOf(config.id))
        val back = StoreCodec.decode(StoreCodec.encode(d))
        org.junit.Assert.assertEquals(d.records, back.records)
        org.junit.Assert.assertEquals(d.noNotices, back.noNotices)
        org.junit.Assert.assertEquals(setOf(config.id), back.quiet)
    }

    /** Bestand: Jeder Cluster mit einem Schalter an bekommt einmal „ab hoch“, still nachgeholt; aus bleibt aus. */
    @org.junit.Test
    fun previousVersionGetsHighQuietly() {
        val d = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(PushSwitches(true, false, false, false, unreachable = true)))))
        org.junit.Assert.assertEquals(PushSwitches(true, false, false, false, unreachable = true, cveMin = high), d.records[0].push)
        org.junit.Assert.assertEquals("ausgeschaltet bleibt aus", PushSwitches(false, false, false, false), d.records[1].push)
        org.junit.Assert.assertEquals(setOf(config.id), d.quiet)
        org.junit.Assert.assertEquals("Anmeldung bleibt (Schlafzeiten weiter da)", mapOf(config.id to "tag"), d.synced)
        // Voreinstellung: ab Werk schon mit Schwelle; eine gespeicherte mit Schalter an bekommt sie, eine ganz aus nicht.
        val withDefaults = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(null, defaults = PushSwitches(true, true, false, false)))))
        org.junit.Assert.assertEquals(high, withDefaults.pushDefaults!!.cveMin)
        val offDefaults = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(null, defaults = PushSwitches(false, false, false, false)))))
        org.junit.Assert.assertEquals(off, offDefaults.pushDefaults!!.cveMin)
    }

    /** Nach der Umstellung gilt „Aus“ als eigene Wahl und überlebt den Neustart. */
    @org.junit.Test
    fun explicitOffAfterMigrationSurvivesRestart() {
        val migrated = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(PushSwitches(true, false, false, false)))))
        val chosen = migrated.copy(records = migrated.records.map { if (it.id == config.id) it.copy(push = it.push!!.copy(cveMin = off)) else it }, quiet = emptySet())
        val again = StoreCodec.decode(StoreCodec.encode(chosen))
        org.junit.Assert.assertEquals(off, again.records[0].push!!.cveMin)
        org.junit.Assert.assertTrue(again.quiet.isEmpty())
    }

    @org.junit.Test
    fun unknownThresholdReadsAsOff() {
        val bytes = String(StoreCodec.encode(data(PushSwitches(true, false, false, false, cveMin = high)))).replace("\"cve\":\"high\"", "\"cve\":\"purple\"")
        org.junit.Assert.assertEquals(off, StoreCodec.decode(bytes.toByteArray()).records[0].push!!.cveMin)
    }
}

/** Ablage: Schwelle für Zertifikate, Umstellung des Bestands, Relay, der nur `cve` kennt (wie iOS `PushRecord`). */
class StoreCertsTest {
    private val now = java.time.Instant.parse("2026-12-20T10:00:00Z")
    private val config = io.github.marcobockelbrink.kubepulse.model.testConfig("Produktion")
    private val other = io.github.marcobockelbrink.kubepulse.model.testConfig("Staging")
    private val d30 = io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.D30
    private val d7 = io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.D7
    private val off = io.github.marcobockelbrink.kubepulse.core.push.CertThreshold.OFF
    private val high = io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.HIGH

    private fun data(push: PushSwitches?, defaults: PushSwitches? = null) = StoreData(
        records = listOf(
            ClusterRecord(config, now, now.plusSeconds(86_400), "alice", push),
            ClusterRecord(other, now, now.plusSeconds(86_400), "alice", PushSwitches(false, false, false, false)),
        ),
        chains = emptyMap(), tokens = emptyMap(), unbound = emptySet(), push = emptyMap(),
        synced = mapOf(config.id to "tag"),
        pushDefaults = defaults,
    )

    private fun json(bytes: ByteArray) = kotlinx.serialization.json.Json.parseToJsonElement(bytes.toString(Charsets.UTF_8)) as kotlinx.serialization.json.JsonObject

    /** Ablage der vorigen App-Version: ohne `cert` in den Schaltern und ohne den Vermerk `push_certs`. */
    private fun asPreviousVersion(bytes: ByteArray): ByteArray {
        val root = json(bytes)
        fun strip(e: kotlinx.serialization.json.JsonElement?) = (e as? kotlinx.serialization.json.JsonObject)?.let { kotlinx.serialization.json.JsonObject(it - "cert") }
        val clusters = (root.getValue("clusters") as kotlinx.serialization.json.JsonArray).map { c ->
            val o = c as kotlinx.serialization.json.JsonObject
            strip(o["push"])?.let { kotlinx.serialization.json.JsonObject(o + ("push" to it)) } ?: o
        }
        var out = root - "push_certs" + ("clusters" to kotlinx.serialization.json.JsonArray(clusters))
        strip(root["push_defaults"])?.let { out = out + ("push_defaults" to it) }
        return kotlinx.serialization.json.JsonObject(out).toString().toByteArray(Charsets.UTF_8)
    }

    @org.junit.Test
    fun thresholdAndDeferralRoundTrip() {
        val d = data(PushSwitches(true, false, false, false, cveMin = high, certMin = d7))
            .copy(noCertNotices = mapOf(config.id to DeferredCerts(now, d30), other.id to DeferredCerts(now, null)), quiet = setOf(config.id))
        val back = StoreCodec.decode(StoreCodec.encode(d))
        org.junit.Assert.assertEquals(d.records, back.records)
        org.junit.Assert.assertEquals(d.noCertNotices, back.noCertNotices)
        org.junit.Assert.assertEquals(setOf(config.id), back.quiet)
        org.junit.Assert.assertEquals("cve bleibt daneben unberührt", high, back.records[0].push!!.cveMin)
    }

    /** Bestand: Jeder Cluster mit einem Schalter an bekommt einmal „ab 30 Tagen“, still nachgeholt; aus bleibt aus. */
    @org.junit.Test
    fun previousVersionGetsThirtyDaysQuietly() {
        val d = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(PushSwitches(true, false, false, false, unreachable = true, cveMin = high)))))
        org.junit.Assert.assertEquals(PushSwitches(true, false, false, false, unreachable = true, cveMin = high, certMin = d30), d.records[0].push)
        org.junit.Assert.assertEquals("ausgeschaltet bleibt aus", PushSwitches(false, false, false, false), d.records[1].push)
        org.junit.Assert.assertEquals(setOf(config.id), d.quiet)
        org.junit.Assert.assertEquals("Anmeldung bleibt (Schlafzeiten weiter da)", mapOf(config.id to "tag"), d.synced)
        val withDefaults = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(null, defaults = PushSwitches(true, true, false, false)))))
        org.junit.Assert.assertEquals(d30, withDefaults.pushDefaults!!.certMin)
        val offDefaults = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(null, defaults = PushSwitches(false, false, false, false)))))
        org.junit.Assert.assertEquals(off, offDefaults.pushDefaults!!.certMin)
    }

    /** Ohne `cert` gelesen ist die Schwelle aus; nur die Umstellung (einmal) macht „ab 30 Tagen“ daraus. */
    @org.junit.Test
    fun storedDataWithoutCertReadsAsOffUntilMigrated() {
        val bytes = StoreCodec.encode(data(PushSwitches(true, false, false, false, certMin = d7)))
        val noCert = kotlinx.serialization.json.JsonObject(
            json(bytes) + ("clusters" to kotlinx.serialization.json.JsonArray(
                (json(bytes).getValue("clusters") as kotlinx.serialization.json.JsonArray).map { c ->
                    val o = c as kotlinx.serialization.json.JsonObject
                    kotlinx.serialization.json.JsonObject(o + ("push" to kotlinx.serialization.json.JsonObject((o.getValue("push") as kotlinx.serialization.json.JsonObject) - "cert")))
                },
            )),
        ).toString().toByteArray()
        // Vermerk `push_certs` da: schon umgestellt, also bleibt es aus.
        org.junit.Assert.assertEquals(off, StoreCodec.decode(noCert).records[0].push!!.certMin)
        org.junit.Assert.assertTrue(StoreCodec.decode(noCert).quiet.isEmpty())
        // Vermerk weg: einmal umgestellt.
        val migrated = StoreCodec.decode(json(noCert).let { kotlinx.serialization.json.JsonObject(it - "push_certs") }.toString().toByteArray())
        org.junit.Assert.assertEquals(d30, migrated.records[0].push!!.certMin)
    }

    /** Mehrere Updates auf einmal (vor Sicherheitslücken und Zertifikaten): beide Schwellen, eine stille Umstellung. */
    @org.junit.Test
    fun versionBeforeBothThresholdsGetsBoth() {
        val bytes = asPreviousVersion(StoreCodec.encode(data(PushSwitches(true, false, false, false, unreachable = true))))
        val root = json(bytes)
        fun strip(e: kotlinx.serialization.json.JsonElement?) = (e as? kotlinx.serialization.json.JsonObject)?.let { kotlinx.serialization.json.JsonObject(it - "cve") }
        val clusters = (root.getValue("clusters") as kotlinx.serialization.json.JsonArray).map { c ->
            val o = c as kotlinx.serialization.json.JsonObject
            strip(o["push"])?.let { kotlinx.serialization.json.JsonObject(o + ("push" to it)) } ?: o
        }
        val old = kotlinx.serialization.json.JsonObject(root - "push_notices" + ("clusters" to kotlinx.serialization.json.JsonArray(clusters)))
        val d = StoreCodec.decode(old.toString().toByteArray())
        org.junit.Assert.assertEquals(
            PushSwitches(true, false, false, false, unreachable = true, cveMin = io.github.marcobockelbrink.kubepulse.core.push.CveThreshold.HIGH, certMin = d30),
            d.records[0].push,
        )
        org.junit.Assert.assertEquals(setOf(config.id), d.quiet)
    }

    /** Nach der Umstellung gilt „Aus“ als eigene Wahl und überlebt den Neustart. */
    @org.junit.Test
    fun explicitOffAfterMigrationSurvivesRestart() {
        val migrated = StoreCodec.decode(asPreviousVersion(StoreCodec.encode(data(PushSwitches(true, false, false, false)))))
        val chosen = migrated.copy(records = migrated.records.map { if (it.id == config.id) it.copy(push = it.push!!.copy(certMin = off)) else it }, quiet = emptySet())
        val again = StoreCodec.decode(StoreCodec.encode(chosen))
        org.junit.Assert.assertEquals(off, again.records[0].push!!.certMin)
        org.junit.Assert.assertTrue(again.quiet.isEmpty())
    }

    @org.junit.Test
    fun unknownThresholdReadsAsOff() {
        val bytes = String(StoreCodec.encode(data(PushSwitches(true, false, false, false, certMin = d30)))).replace("\"cert\":\"d30\"", "\"cert\":\"d1\"")
        org.junit.Assert.assertEquals(off, StoreCodec.decode(bytes.toByteArray()).records[0].push!!.certMin)
    }
}
