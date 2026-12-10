package io.github.marcobockelbrink.kubepulse.agent

import android.os.SystemClock
import kotlin.time.AbstractLongTimeSource
import kotlin.time.DurationUnit
import kotlin.time.TimeSource

/**
 * Monotone Zeit, die im Tiefschlaf weiterläuft (`SystemClock.elapsedRealtimeNanos`); `System.nanoTime`
 * (TimeSource.Monotonic) bleibt im Tiefschlaf stehen. Nur für Zeit, die unser eigener Code misst (z. B.
 * `PulseWatcher(timeSource = …)`).
 *
 * Nicht für gRPC-Fristen: gRPC plant den Abbruch ohnehin auf `System.nanoTime`, und ein eigener
 * `Deadline.Ticker` führt beim Vergleich mit Context- oder Service-Config-Fristen zu einem `AssertionError`.
 */
class ElapsedRealtime(private val nanos: () -> Long = SystemClock::elapsedRealtimeNanos) {
    val timeSource: TimeSource.WithComparableMarks = object : AbstractLongTimeSource(DurationUnit.NANOSECONDS) {
        override fun read(): Long = nanos()
    }
}
