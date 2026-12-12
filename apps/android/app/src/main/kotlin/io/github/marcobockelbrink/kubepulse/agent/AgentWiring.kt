package io.github.marcobockelbrink.kubepulse.agent

import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSource
import io.github.marcobockelbrink.kubepulse.push.PushConfigSource
import io.grpc.ManagedChannel

/**
 * Verdrahtung der Puls-Aufrufe in der App (aus `productionEnvironment` herausgezogen, damit sie testbar ist): Kanal
 * zu `addr` mit der Geräte-Identität (mTLS). Ob ein Token mitgeht, entscheiden Quelle und Abrufer selbst nach der
 * Konfiguration (nur OIDC), nie der Aufrufer.
 */
object AgentWiring {
    fun pulseSource(
        config: ClusterConfig,
        identity: ClientIdentity,
        open: (String, ByteArray, ClientIdentity?) -> ManagedChannel = AgentChannel::open,
    ): PulseSource = GrpcPulseSource(config) { open(config.addr, config.serverCaDer, identity) }

    fun pushConfigs(open: (String, ByteArray, ClientIdentity?) -> ManagedChannel = AgentChannel::open): PushConfigSource =
        PushConfigSource { config, identity, token -> PushConfigFetcher(config, { open(config.addr, config.serverCaDer, identity) }).fetch(token) }
}
