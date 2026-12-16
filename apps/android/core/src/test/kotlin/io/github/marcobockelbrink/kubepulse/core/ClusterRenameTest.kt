package io.github.marcobockelbrink.kubepulse.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Assert.fail
import org.junit.Test
import java.net.URI
import java.util.UUID

class ClusterRenameTest {

    private fun cluster(name: String, addr: String = "pulse.example.org:9090") = ClusterConfig(
        id = UUID.randomUUID(),
        name = name,
        addr = addr,
        enrollAddr = "pulse.example.org:9443",
        issuer = URI("https://sso.example.org/realms/ops"),
        clientId = "kube-pulse",
        serverCaDer = byteArrayOf(0x30, 0x00),
    )

    @Test
    fun validNameIsTrimmedAndAccepted() {
        val clusters = listOf(cluster("prod", "a:9090"), cluster("stage", "b:9090"))
        val name = ClusterRename.validate("  prod-eu  ", clusters, clusters[0].id)
        assertEquals("prod-eu", name)
    }

    @Test
    fun emptyNameIsRejected() {
        val c = cluster("prod")
        for (bad in listOf("", "   ", "\t\n")) {
            try {
                ClusterRename.validate(bad, listOf(c), c.id)
                fail("empty name accepted: '$bad'")
            } catch (e: ClusterRenameException) {
                assertTrue(e is ClusterRenameException.Empty)
            }
        }
    }

    @Test
    fun duplicateNameIsRejectedAndNamesTheOtherCluster() {
        val a = cluster("prod", "a:9090")
        val b = cluster("stage", "b:9090")
        try {
            ClusterRename.validate("stage", listOf(a, b), a.id)
            fail("duplicate name accepted")
        } catch (e: ClusterRenameException.Duplicate) {
            // Der Hinweis soll Adresse/ID des kollidierenden Clusters nennen.
            assertEquals(b.id, e.cluster.id)
            assertEquals("b:9090", e.cluster.addr)
        }
    }

    @Test
    fun keepingOwnNameIsAllowed() {
        val a = cluster("prod")
        assertEquals("prod", ClusterRename.validate("prod", listOf(a), a.id))
    }

    @Test
    fun originalNameDefaultsToNameAndSurvivesRename() {
        val c = cluster("prod")
        assertEquals("prod", c.originalName) // Default: Link-Name
        val renamed = c.copy(name = "prod-eu") // vom Nutzer umbenannt
        assertEquals("prod-eu", renamed.name)
        assertEquals("prod", renamed.originalName) // für „Originalname wiederherstellen“
    }
}
