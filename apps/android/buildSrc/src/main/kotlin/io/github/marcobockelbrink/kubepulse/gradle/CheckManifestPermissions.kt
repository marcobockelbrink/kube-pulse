package io.github.marcobockelbrink.kubepulse.gradle

import org.gradle.api.DefaultTask
import org.gradle.api.GradleException
import org.gradle.api.file.RegularFileProperty
import org.gradle.api.provider.SetProperty
import org.gradle.api.tasks.Input
import org.gradle.api.tasks.InputFile
import org.gradle.api.tasks.PathSensitive
import org.gradle.api.tasks.PathSensitivity
import org.gradle.api.tasks.TaskAction

/**
 * Prüft das zusammengeführte Manifest: Alles außer [allowed] lässt die Prüfung fehlschlagen,
 * auch Berechtigungen aus Bibliotheken.
 */
abstract class CheckManifestPermissions : DefaultTask() {
    @get:InputFile
    @get:PathSensitive(PathSensitivity.NONE)
    abstract val manifest: RegularFileProperty

    @get:Input
    abstract val allowed: SetProperty<String>

    @TaskAction
    fun check() {
        val text = manifest.get().asFile.readText()
        val used = Regex("""<uses-permission(?:-sdk-\d+)?\s[^>]*?android:name="([^"]+)"""")
            .findAll(text).map { it.groupValues[1] }.toSet()
        val extra = used - allowed.get()
        if (extra.isNotEmpty()) {
            throw GradleException("Nicht erlaubte Berechtigungen im zusammengeführten Manifest: ${extra.sorted()}")
        }
    }
}
