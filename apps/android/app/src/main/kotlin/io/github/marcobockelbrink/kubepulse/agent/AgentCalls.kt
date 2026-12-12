package io.github.marcobockelbrink.kubepulse.agent

import io.github.marcobockelbrink.kubepulse.core.Protocol
import io.github.marcobockelbrink.kubepulse.core.watch.PulseSourceException
import io.grpc.Metadata
import io.grpc.Status
import kotlin.coroutines.cancellation.CancellationException

/** Gemeinsames für alle Aufrufe an den Agenten: Metadaten und Einordnung der Antworten. */
internal object AgentCalls {
    private val AUTHORIZATION: Metadata.Key<String> = Metadata.Key.of("authorization", Metadata.ASCII_STRING_MARSHALLER)
    private val PROTOCOL: Metadata.Key<String> = Metadata.Key.of("kp-protocol", Metadata.ASCII_STRING_MARSHALLER)
    private val MIN_APP_LEVEL: Metadata.Key<String> = Metadata.Key.of("kp-min-app-level", Metadata.ASCII_STRING_MARSHALLER)
    private const val APP_TOO_OLD = "app_too_old"
    private const val MAX_LEVEL = 1_000_000

    /**
     * `kp-protocol: <Protocol.LEVEL>` und mit [accessToken] genau ein `authorization: Bearer <token>`. Ohne Token
     * (`null`, eingeladenes Gerät) oder mit leerem bzw. nur aus Leerzeichen bestehendem fehlt der Schlüssel
     * `authorization` ganz (nie ein `Bearer ` ohne Wert).
     */
    fun headers(accessToken: String?): Metadata = Metadata().apply {
        if (!accessToken.isNullOrBlank()) put(AUTHORIZATION, "Bearer $accessToken")
        put(PROTOCOL, Protocol.LEVEL.toString())
    }

    /**
     * Verlangte App-Stufe, wenn [e] die Ablehnung `FAILED_PRECONDITION` `app_too_old` ist, sonst `null`.
     * Fehlt das Metadatum `kp-min-app-level` oder ist es keine Zahl in 1…1 000 000, gilt die nächste Stufe.
     */
    fun appTooOld(e: Throwable): Int? {
        val status = Status.fromThrowable(e)
        if (status.code != Status.Code.FAILED_PRECONDITION || status.description != APP_TOO_OLD) return null
        val raw = Status.trailersFromThrowable(e)?.getAll(MIN_APP_LEVEL)?.singleOrNull()
        val level = raw?.takeIf { it.length in 1..7 && it.all { c -> c in '0'..'9' } }?.toInt()
        return if (level != null && level in 1..MAX_LEVEL) level else Protocol.LEVEL + 1
    }

    /** gRPC-Fehler als [PulseSourceException]; Abbrüche (Cancellation) laufen unverändert durch. */
    fun toPulseSourceException(e: Throwable): Throwable {
        if (e is CancellationException || e is PulseSourceException) return e
        appTooOld(e)?.let { return PulseSourceException.AppTooOld(it) }
        return when (Status.fromThrowable(e).code) {
            Status.Code.UNAUTHENTICATED -> PulseSourceException.Unauthenticated()
            Status.Code.PERMISSION_DENIED -> PulseSourceException.PermissionDenied(Status.fromThrowable(e).description)
            else -> PulseSourceException.Other(e)
        }
    }
}
