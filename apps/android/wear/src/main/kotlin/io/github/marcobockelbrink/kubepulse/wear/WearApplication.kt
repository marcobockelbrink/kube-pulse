package io.github.marcobockelbrink.kubepulse.wear

import android.app.Application
import android.content.ComponentName
import android.os.Build
import androidx.core.content.edit
import androidx.wear.watchface.complications.datasource.ComplicationDataSourceUpdateRequester
import io.github.marcobockelbrink.kubepulse.core.push.RelayClient
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStorage
import io.github.marcobockelbrink.kubepulse.core.watch.WatchStore
import io.github.marcobockelbrink.kubepulse.store.KeystoreSealer
import io.github.marcobockelbrink.kubepulse.store.SecureFile
import io.github.marcobockelbrink.kubepulse.wear.face.FaceCrashGuard
import io.github.marcobockelbrink.kubepulse.wear.face.FaceLoader
import io.github.marcobockelbrink.kubepulse.wear.face.FaceMemory
import io.github.marcobockelbrink.kubepulse.wear.face.FaceUpdates
import io.github.marcobockelbrink.kubepulse.wear.face.StatusComplicationService
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import okhttp3.OkHttpClient
import java.io.File
import java.time.Clock

/** Hält die eine Ablage des Prozesses: Oberfläche, [PhoneListener] und Zifferblatt teilen sie. */
open class WearApplication : Application() {
    override fun onCreate() {
        super.onCreate()
        Thread.setDefaultUncaughtExceptionHandler(FaceCrashGuard(mainLooper.thread, Thread.getDefaultUncaughtExceptionHandler(), face::failed))
    }

    val clock: Clock = Clock.systemUTC()

    /** OkHttp richtet beim Bauen TLS ein; das geschieht erst bei der ersten Abfrage, und die läuft auf IO. */
    private val relay by lazy { RelayClient(OkHttpClient(), clock) }

    val store: WatchStore by lazy {
        WatchStore(storage(), { relay.state(it) }, clock)
    }

    /** In Tests ersetzbar: Unter Robolectric gibt es keinen Keystore. */
    protected open fun storage(): WatchStorage = FileWatchStorage(SecureFile(File(filesDir, "watch.bin"), KeystoreSealer("kp.watch")))

    /** Was das Zifferblatt zuletzt bekam; ohne Namen, darum unverschlüsselt. */
    val shownFace: FaceMemory by lazy {
        val prefs by lazy { getSharedPreferences("face", MODE_PRIVATE) }
        FaceMemory({ prefs.getString("shown", null) }) { prefs.edit { putString("shown", it) } }
    }

    val face = FaceUpdates(direct = Build.VERSION.SDK_INT >= Build.VERSION_CODES.BAKLAVA) {
        ComplicationDataSourceUpdateRequester.create(this, ComponentName(this, StatusComplicationService::class.java)).requestUpdateAll()
    }

    val model: WearModel by lazy { WearModel(store, DataLayerPhone(this), face::reload, clock, shownFace) }

    val faceLoader: FaceLoader by lazy {
        FaceLoader(store, clock, shownFace, CoroutineScope(SupervisorJob() + Dispatchers.Default), face::reload, { model.checkFace() }, { model.faceFoundNothing() })
    }
}
