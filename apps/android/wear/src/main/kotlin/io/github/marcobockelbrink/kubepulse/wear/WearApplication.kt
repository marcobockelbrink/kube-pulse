package io.github.marcobockelbrink.kubepulse.wear

import android.app.Application
import io.github.marcobockelbrink.kubepulse.core.push.RelayClient
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStore
import io.github.marcobockelbrink.kubepulse.store.KeystoreSealer
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import okhttp3.OkHttpClient
import java.io.File
import java.time.Clock

/** Hält die eine Ablage des Prozesses: Oberfläche, [PhoneListener] und Zifferblatt teilen sie. */
class WearApplication : Application() {
    val clock: Clock = Clock.systemUTC()

    /** OkHttp richtet beim Bauen TLS ein; das geschieht erst bei der ersten Abfrage, und die läuft auf IO. */
    private val relay by lazy { RelayClient(OkHttpClient(), clock) }

    val store: WatchStore by lazy {
        WatchStore(FileWatchStorage(SecureFile(File(filesDir, "watch.bin"), KeystoreSealer("kp.watch"))), { relay.state(it) }, clock)
    }

    /** Noch gibt es kein Zifferblatt, das neu zu laden wäre. */
    val model: WearModel by lazy { WearModel(store, DataLayerPhone(this), reloadFace = {}, clock) }
}
