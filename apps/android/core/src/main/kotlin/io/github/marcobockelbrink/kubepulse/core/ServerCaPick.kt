package io.github.marcobockelbrink.kubepulse.core

import java.security.MessageDigest
import java.security.cert.CertificateException
import java.security.cert.CertificateFactory
import java.security.cert.X509Certificate

/** Warum die Server-CA eines v2-Links nicht übernommen wurde. */
sealed class ServerCaFetchException(message: String, cause: Throwable? = null) : Exception(message, cause) {
    /** Der Agent schickt keine CA in seiner Kette mit. */
    class NotSent : ServerCaFetchException("agent does not send its CA")

    /** Eine CA ist da, passt aber nicht zum Fingerabdruck (oder das Zertifikat des Agenten nicht zu ihr). */
    class Mismatch : ServerCaFetchException("server CA does not match the link")

    /** Agent nicht erreichbar. */
    class Unreachable(cause: Throwable?) : ServerCaFetchException("agent unreachable", cause)
}

/**
 * Wählt aus der vom Agenten gesendeten Kette die CA mit dem Fingerabdruck aus dem Link (SHA-256
 * über die kompletten DER-Bytes; das Zertifikat muss CA:true haben). Ob das Zertifikat des Agenten
 * von ihr stammt, prüft der Aufrufer danach mit ihr als einzigem Anker.
 */
object ServerCaPick {
    fun pick(chainDer: List<ByteArray>, expectedSha256: ByteArray): ByteArray {
        var sawCa = false
        for (der in chainDer) {
            if (!isCa(der)) continue
            sawCa = true
            if (MessageDigest.isEqual(MessageDigest.getInstance("SHA-256").digest(der), expectedSha256)) return der
        }
        throw if (sawCa) ServerCaFetchException.Mismatch() else ServerCaFetchException.NotSent()
    }

    private fun isCa(der: ByteArray): Boolean = try {
        val c = CertificateFactory.getInstance("X.509").generateCertificate(der.inputStream()) as X509Certificate
        c.basicConstraints >= 0
    } catch (_: CertificateException) {
        false
    }
}
