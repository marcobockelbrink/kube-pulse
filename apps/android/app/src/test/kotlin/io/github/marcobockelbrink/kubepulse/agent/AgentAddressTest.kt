package io.github.marcobockelbrink.kubepulse.agent

import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Test

class AgentAddressTest {
    @Test
    fun splitsHostAndPort() {
        assertEquals(AgentAddress("agent.example.com", 8443), AgentAddress.parse("agent.example.com:8443"))
        assertEquals(AgentAddress("10.0.0.7", 443), AgentAddress.parse("10.0.0.7:443"))
        assertEquals(AgentAddress("::1", 9443), AgentAddress.parse("[::1]:9443"))
    }

    @Test
    fun rejectsMalformedAddresses() {
        for (bad in listOf("", "agent", "agent:", ":443", "agent:0", "agent:65536", "agent:x", "::1:443", "[::1]", "[::1]443")) {
            assertThrows(bad, IllegalArgumentException::class.java) { AgentAddress.parse(bad) }
        }
    }
}
