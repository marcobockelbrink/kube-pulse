package io.github.marcobockelbrink.kubepulse.agent

import io.github.marcobockelbrink.kubepulse.core.ClusterConfig
import io.github.marcobockelbrink.kubepulse.core.PulseSnapshot
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSource
import io.grpc.ManagedChannel
import kotlinx.coroutines.flow.Flow
import kotlinx.coroutines.flow.catch
import kotlinx.coroutines.flow.flow
import kubepulse.v1.PulseOuterClass
import kubepulse.v1.PulseServiceGrpcKt

/**
 * `WatchPulse` über einen neuen Kanal je Versuch ([channels], z. B. [AgentChannel.open] mit mTLS), ohne
 * Frist, `waitForReady` aus. Der Kanal entsteht erst beim Sammeln und wird danach immer geschlossen.
 * gRPC-Fehler kommen als `PulseSourceException`. Ob ein Token mitgeht, folgt aus [config]: nur bei OIDC; bei einem
 * eingeladenen Gerät fehlt `authorization` ganz, das übergebene Token wird nicht verwendet.
 */
class GrpcPulseSource(private val config: ClusterConfig, private val channels: () -> ManagedChannel) : PulseSource {
    override suspend fun open(token: String): Flow<PulseSnapshot> {
        val headers = AgentCalls.headers(if (config.oidc != null) token else null)
        return flow {
            val channel = channels()
            try {
                PulseServiceGrpcKt.PulseServiceCoroutineStub(channel)
                    .watchPulse(PulseOuterClass.WatchPulseRequest.getDefaultInstance(), headers)
                    .collect { emit(PulseMapper.toSnapshot(it)) }
            } finally {
                channel.shutdownNow()
            }
        }.catch { e -> throw AgentCalls.toPulseSourceException(e) }
    }
}
