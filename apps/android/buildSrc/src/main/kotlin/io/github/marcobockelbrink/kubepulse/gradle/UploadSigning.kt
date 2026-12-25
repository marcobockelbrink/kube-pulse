package io.github.marcobockelbrink.kubepulse.gradle

import org.gradle.api.GradleException
import org.gradle.api.Project
import java.io.File

/** Play-Upload-Schlüssel: Keystore (PKCS12, Alias "upload") und Passwort, das auch den Schlüssel schützt. */
class UploadSigning(val keystore: File, val password: String)

/**
 * Release-Signierung mit dem Play-Upload-Schlüssel, der nie im Repo liegt:
 * Keystore (PKCS12, Alias "upload") aus KP_UPLOAD_KEYSTORE oder ~/.config/kube-puls/upload-keystore.p12,
 * Passwort nur aus KP_UPLOAD_KEY_PASSWORD (lokal aus dem macOS-Schlüsselbund, siehe apps/android/README.md).
 * Ohne Passwort bleibt bundleRelease unsigniert (CI): Ergebnis `null`. Ist das Passwort gesetzt, aber der Keystore
 * fehlt, oder zeigt KP_UPLOAD_KEYSTORE ins Leere, bricht der Build ab: sonst entstünde still ein unsigniertes Bundle.
 */
fun Project.uploadSigning(): UploadSigning? {
    val keystoreEnv = providers.environmentVariable("KP_UPLOAD_KEYSTORE").orNull
    val keystore = File(keystoreEnv ?: "${System.getProperty("user.home")}/.config/kube-puls/upload-keystore.p12")
    val password: String? = providers.environmentVariable("KP_UPLOAD_KEY_PASSWORD").orNull
        ?.takeIf { it.isNotEmpty() }
    if ((keystoreEnv != null || password != null) && !keystore.isFile) {
        throw GradleException(
            "Upload-Keystore nicht gefunden: ${keystore.path}. " +
                "KP_UPLOAD_KEYSTORE korrigieren oder KP_UPLOAD_KEYSTORE/KP_UPLOAD_KEY_PASSWORD entfernen (dann unsigniert).",
        )
    }
    if (keystoreEnv != null && password == null) {
        throw GradleException("KP_UPLOAD_KEYSTORE ist gesetzt, aber KP_UPLOAD_KEY_PASSWORD fehlt.")
    }
    return password?.let { UploadSigning(keystore, it) }
}
