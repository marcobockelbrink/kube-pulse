package io.github.marcobockelbrink.kubepulse

import android.app.Application
import androidx.fragment.app.FragmentActivity
import io.github.marcobockelbrink.kubepulse.model.AppLock
import io.github.marcobockelbrink.kubepulse.model.AppModel
import io.github.marcobockelbrink.kubepulse.model.LockReason
import io.github.marcobockelbrink.kubepulse.model.LockSettings
import io.github.marcobockelbrink.kubepulse.model.ScreenLock
import io.github.marcobockelbrink.kubepulse.ui.UiEnv
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.flow.MutableStateFlow

/** Application für Activity-Tests: Abhängigkeiten aus [FakeGraph.current]. */
class GraphTestApp : Application(), AppGraph {
    private val graph get() = FakeGraph.current
    override val model get() = graph.model
    override val lock get() = graph.lock
    override fun prompter(activity: FragmentActivity, onResult: (Boolean) -> Unit) = graph.prompter(activity, onResult)
}

/**
 * Modell aus [UiEnv], Sperre mit einstellbarer Uhr, Abfrage wie androidx: das Ergebnis geht an den
 * Callback der zuletzt angelegten Activity (auch nach Drehen oder Dunkelmodus-Wechsel).
 */
class FakeGraph(val ui: UiEnv) : AppGraph {
    var now = 1_000_000L
    val shows = mutableListOf<LockReason>()
    var cancels = 0
    private var callback: ((Boolean) -> Unit)? = null

    override val model = MutableStateFlow<AppModel?>(ui.model())
    override val lock = AppLock(
        settings = object : LockSettings {
            override fun load() = true
            override fun save(enabled: Boolean) {}
        },
        screenLock = { ScreenLock.AVAILABLE },
        elapsedMillis = { now },
        scope = ui.scope,
        io = Dispatchers.Unconfined,
    )

    override fun prompter(activity: FragmentActivity, onResult: (Boolean) -> Unit): Prompter {
        callback = onResult
        return object : Prompter {
            override fun show(reason: LockReason) {
                shows += reason
            }

            override fun cancel() {
                cancels++
            }
        }
    }

    /** Ergebnis der offenen Abfrage (das System schickt es an die aktuelle Activity). */
    fun deliver(ok: Boolean) = checkNotNull(callback)(ok)

    companion object {
        lateinit var current: FakeGraph
    }
}
