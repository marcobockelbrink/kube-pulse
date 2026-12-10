package io.github.marcobockelbrink.kubepulse.agent

import android.os.SystemClock
import io.grpc.Deadline
import kotlin.time.AbstractLongTimeSource
import kotlin.time.DurationUnit
import kotlin.time.TimeSource

/**
 * Monotone Zeit, die im Tiefschlaf weiterläuft (`SystemClock.elapsedRealtimeNanos`); `System.nanoTime`
 * (TimeSource.Monotonic, gRPC-Standard) bleibt im Tiefschlaf stehen. Für Fristen ([ticker]) und die
 * Watch-Schleife ([timeSource]).
 */
class ElapsedRealtime(private val nanos: () -> Long = SystemClock::elapsedRealtimeNanos) {
    val timeSource: TimeSource.WithComparableMarks = object : AbstractLongTimeSource(DurationUnit.NANOSECONDS) {
        override fun read(): Long = nanos()
    }

    val ticker: Deadline.Ticker = object : Deadline.Ticker() {
        override fun nanoTime(): Long = nanos()
    }
}
