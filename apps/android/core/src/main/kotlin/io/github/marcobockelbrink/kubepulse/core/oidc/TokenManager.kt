package io.github.marcobockelbrink.kubepulse.core.oidc

import io.github.marcobockelbrink.kubepulse.core.crypto.DeviceKeyMaterial
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.NonCancellable
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock
import kotlinx.coroutines.withContext
import java.time.Clock
import java.time.Duration
import java.time.Instant
import java.util.concurrent.ConcurrentHashMap

/** Ergebnis der Abmeldung. Lokal gelöscht wird immer. */
enum class LogoutResult {
    /** Refresh-Token beim Anmeldedienst widerrufen und lokal gelöscht. */
    REVOKED,

    /** Es war keine Sitzung (bzw. kein Refresh-Token) gespeichert. */
    NOTHING_STORED,

    /** Kein `revocation_endpoint`: nur lokal gelöscht. */
    REVOCATION_UNSUPPORTED,

    /** Widerruf fehlgeschlagen (Netz, Dienst): nur lokal gelöscht, das Token läuft von selbst ab. */
    REVOCATION_FAILED,
}

/**
 * Tokens je Issuer, wie `TokenManager.swift` (Protokoll-Notizen §2): liefert gültige Access-Tokens
 * (noch > 60 s), erneuert sonst mit Refresh-Rotation; je Issuer höchstens eine Erneuerung gleichzeitig,
 * höchstens 2 erzwungene Erneuerungen je 60 s. `invalid_grant`, Issuer-Abweichung, nicht-https,
 * `invalid_client`, `unauthorized_client` beenden die Sitzung ([OidcException.LoginRequired]);
 * Netzfehler behalten die Tokens.
 *
 * Alle Vorgänge eines Issuers (Abruf, Erneuerung, Speichern, Abmelden) laufen nacheinander unter einem
 * [Mutex]; wer auf eine laufende Erneuerung gewartet hat, bekommt deren Ergebnis statt einer zweiten.
 */
class TokenManager(
    private val store: TokenStore,
    private val client: OidcClient,
    private val clock: Clock = Clock.systemUTC(),
) {
    private class IssuerState {
        val mutex = Mutex()

        /** Erhöht bei jeder abgeschlossenen Erneuerung, jedem Speichern und Abmelden. */
        @Volatile var version = 0L

        /** Ergebnis des letzten Vorgangs: für Aufrufer, die währenddessen gewartet haben. */
        var last: Result<String>? = null

        /** Zeitpunkte der erzwungenen Erneuerungen (Begrenzung). */
        val forcedAt = ArrayDeque<Instant>()
    }

    private val states = ConcurrentHashMap<String, IssuerState>()

    private fun state(issuer: String) = states.computeIfAbsent(issuer) { IssuerState() }

    /**
     * Gültiges Access-Token (noch mehr als 60 s), sonst wird mit [key] (DPoP) erneuert. [force] erneuert
     * auch ein noch gültiges Token (z. B. wenn der Agent es abgelehnt hat) – höchstens 2-mal je 60 s und
     * Issuer, darüber hinaus gilt das aktuelle Token. Eine zurückgestellte Uhr öffnet das Fenster nicht.
     *
     * @throws OidcException.LoginRequired keine Sitzung (mehr): neu anmelden.
     * @throws OidcException andere Fehler ([OidcException.isRetryable]: Tokens bleiben, später erneut).
     */
    suspend fun accessToken(issuer: String, key: DeviceKeyMaterial, force: Boolean = false): String {
        val s = state(issuer)
        val seen = s.version
        return s.mutex.withLock {
            // Während des Wartens lief eine Erneuerung, Anmeldung oder Abmeldung: deren Ergebnis gilt.
            if (s.version != seen) s.last?.let { return@withLock it.getOrThrow() }

            val stored = store.load(issuer) ?: throw OidcException.LoginRequired()
            val now = clock.instant()
            val valid = Duration.between(now, stored.expiresAt) > REFRESH_MARGIN
            val forcing = valid && force && forcedRefreshAllowed(s, now)
            if (valid && !forcing) return@withLock stored.accessToken
            val refreshToken = stored.refreshToken ?: throw OidcException.LoginRequired()
            if (forcing) s.forcedAt.addLast(now)

            val result = try {
                Result.success(refresh(issuer, stored, refreshToken, key).accessToken)
            } catch (e: CancellationException) {
                throw e
            } catch (e: Exception) {
                Result.failure(e)
            }
            s.last = result
            s.version++
            result.getOrThrow()
        }
    }

    /**
     * Speichert Tokens nach einer Anmeldung (ersetzt eine bestehende Sitzung). Ungebundene Tokens
     * liefert [OidcClient.exchange] nur mit Zustimmung.
     * @return die ersetzte Sitzung (zum Widerrufen durch den Aufrufer), sonst `null`.
     */
    suspend fun store(issuer: String, tokens: Tokens): Tokens? {
        val s = state(issuer)
        return s.mutex.withLock {
            val previous = store.load(issuer)
            store.save(issuer, tokens)
            s.last = Result.success(tokens.accessToken)
            s.version++
            previous
        }
    }

    /**
     * Widerruft das Refresh-Token (falls möglich, mit [key] als DPoP-Nachweis; `null`, wenn der Schlüssel
     * schon fehlt) und löscht die Sitzung des Issuers. Läuft gerade eine Erneuerung, wird danach das
     * rotierte Token widerrufen. Wirft nur, wenn das lokale Löschen scheitert.
     */
    suspend fun logout(issuer: String, key: DeviceKeyMaterial?): LogoutResult {
        val s = state(issuer)
        return s.mutex.withLock {
            try {
                val refreshToken = store.load(issuer)?.let { t -> t.refreshToken?.let { it to t.clientId } }
                if (refreshToken == null) {
                    LogoutResult.NOTHING_STORED
                } else {
                    try {
                        client.revoke(client.discover(issuer), refreshToken.second, refreshToken.first, key)
                        LogoutResult.REVOKED
                    } catch (_: OidcException.RevocationUnsupported) {
                        LogoutResult.REVOCATION_UNSUPPORTED
                    } catch (e: CancellationException) {
                        throw e
                    } catch (_: Exception) {
                        LogoutResult.REVOCATION_FAILED
                    }
                }
            } finally {
                withContext(NonCancellable) {
                    store.delete(issuer)
                    s.last = Result.failure(OidcException.LoginRequired())
                    s.version++
                }
            }
        }
    }

    /** Einträge zählen, bis sie 60 s alt sind; Einträge „in der Zukunft“ (Uhr zurückgestellt) zählen weiter. */
    private fun forcedRefreshAllowed(s: IssuerState, now: Instant): Boolean {
        s.forcedAt.removeAll { Duration.between(it, now) >= FORCED_WINDOW }
        return s.forcedAt.size < MAX_FORCED_REFRESHES
    }

    private suspend fun refresh(issuer: String, stored: Tokens, refreshToken: String, key: DeviceKeyMaterial): Tokens {
        val fresh = try {
            // Eine gebundene Sitzung bleibt gebunden; eine ungebundene gibt es nur nach Zustimmung.
            client.refresh(client.discover(issuer), stored.clientId, refreshToken, key, allowUnbound = !stored.isBound)
        } catch (e: OidcException) {
            if (!e.endsSession) throw e
            // Refresh-Token abgelaufen/widerrufen/benutzt, Client abgelehnt oder Dienst nicht mehr
            // vertrauenswürdig: die Sitzung ist weg.
            store.delete(issuer)
            throw OidcException.LoginRequired(e)
        }
        store.save(issuer, fresh)
        return fresh
    }

    companion object {
        /** Restlaufzeit, unter der das Access-Token erneuert wird. */
        val REFRESH_MARGIN: Duration = Duration.ofSeconds(60)
        const val MAX_FORCED_REFRESHES = 2
        val FORCED_WINDOW: Duration = Duration.ofSeconds(60)
    }
}
