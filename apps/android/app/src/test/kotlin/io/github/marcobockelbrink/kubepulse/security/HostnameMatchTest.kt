package io.github.marcobockelbrink.kubepulse.security

import okhttp3.tls.HeldCertificate
import org.junit.Assert.assertEquals
import org.junit.Test

class HostnameMatchTest {
    private fun cert(vararg sans: String, cn: String? = null) = HeldCertificate.Builder()
        .apply { sans.forEach { addSubjectAlternativeName(it) }; if (cn != null) commonName(cn) }
        .build().certificate

    @Test
    fun dnsNamesMatchCaseInsensitivelyAndExactly() {
        val c = cert("agent.example.com", "Other.Example.org")
        assertEquals(true, HostnameMatch.matches("agent.example.com", c))
        assertEquals(true, HostnameMatch.matches("AGENT.example.COM", c))
        assertEquals(true, HostnameMatch.matches("other.example.org", c))
        assertEquals(true, HostnameMatch.matches("agent.example.com.", c))
        assertEquals(false, HostnameMatch.matches("x.agent.example.com", c))
        assertEquals(false, HostnameMatch.matches("example.com", c))
        assertEquals(false, HostnameMatch.matches("", c))
    }

    @Test
    fun wildcardCoversExactlyOneLeftmostLabel() {
        val c = cert("*.pulse.example.com")
        assertEquals(true, HostnameMatch.matches("a.pulse.example.com", c))
        assertEquals(false, HostnameMatch.matches("a.b.pulse.example.com", c))
        assertEquals(false, HostnameMatch.matches("pulse.example.com", c))
        // Zu breite Platzhalter gelten nie.
        assertEquals(false, HostnameMatch.matches("example.com", cert("*.com")))
        assertEquals(false, HostnameMatch.matches("ab.example.com", cert("a*.example.com")))
    }

    @Test
    fun ipAddressesMatchOnlyIpSans() {
        val c = cert("10.0.0.7", "::1", "agent.example.com")
        assertEquals(true, HostnameMatch.matches("10.0.0.7", c))
        assertEquals(true, HostnameMatch.matches("::1", c))
        assertEquals(true, HostnameMatch.matches("0:0:0:0:0:0:0:1", c))
        assertEquals(false, HostnameMatch.matches("10.0.0.8", c))
        // Eine IP passt nie auf einen DNS-Namen gleichen Texts und umgekehrt.
        assertEquals(false, HostnameMatch.matches("10.0.0.7", cert("agent.example.com", cn = "10.0.0.7")))
    }

    @Test
    fun commonNameIsNeverUsed() {
        assertEquals(false, HostnameMatch.matches("agent.example.com", cert("other.example.com", cn = "agent.example.com")))
    }
}
