package io.github.marcobockelbrink.kubepulse.core.oidc

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.buildJsonObject
import kotlinx.serialization.json.longOrNull
import kotlinx.serialization.json.put
import java.time.Instant

/**
 * Ablage der Tokens je Issuer (exakter Issuer-String als Schlüssel). In der App verschlüsselt
 * (Task 9), in Tests im Speicher. Nur [TokenManager] schreibt hinein.
 */
interface TokenStore {
    suspend fun load(issuer: String): Tokens?
    suspend fun save(issuer: String, tokens: Tokens)
    suspend fun delete(issuer: String)

    /** Hat der Nutzer für diesen Issuer ungebundenen Tokens zugestimmt? (Swift: Eintrag `unbound.<issuer>`) */
    suspend fun loadUnboundConsent(issuer: String): Boolean
    suspend fun saveUnboundConsent(issuer: String)
    suspend fun deleteUnboundConsent(issuer: String)
}

/**
 * Tokens eines Anmeldedienstes. [toString] verrät keine Token-Inhalte.
 *
 * @property isBound `token_type: DPoP`: an den Geräteschlüssel gebunden (`cnf.jkt`). Ungebunden
 *   nur nach Zustimmung je Issuer ([TokenManager.allowUnbound]); eine gebundene Sitzung wird nie ungebunden.
 * @property idToken nicht geprüft (das macht der Agent), nur für einen Anzeigenamen.
 * @property clientId Client, an den die Tokens ausgegeben wurden (für Erneuerung und Widerruf).
 */
data class Tokens(
    val accessToken: String,
    val refreshToken: String?,
    val idToken: String?,
    val expiresAt: Instant,
    val isBound: Boolean,
    val clientId: String,
) {
    override fun toString(): String =
        "Tokens(access=<redacted>, refresh=${if (refreshToken == null) "none" else "<redacted>"}, " +
            "bound=$isBound, expiresAt=$expiresAt, clientId=$clientId)"

    /** JSON für die Ablage (enthält die Tokens – nur verschlüsselt speichern). */
    fun toJson(): String = buildJsonObject {
        put("access_token", accessToken)
        refreshToken?.let { put("refresh_token", it) }
        idToken?.let { put("id_token", it) }
        put("expires_at_ms", expiresAt.toEpochMilli())
        put("bound", isBound)
        put("client_id", clientId)
    }.toString()

    companion object {
        /** Gegenstück zu [toJson]; unlesbar oder unvollständig: `null` (dann neu anmelden). */
        fun fromJson(s: String): Tokens? {
            val o = try {
                Json.parseToJsonElement(s) as? JsonObject
            } catch (_: IllegalArgumentException) {
                null
            } ?: return null
            fun str(n: String) = (o[n] as? JsonPrimitive)?.takeIf { it.isString }?.content
            val access = str("access_token")?.takeIf { it.isNotEmpty() } ?: return null
            val expires = (o["expires_at_ms"] as? JsonPrimitive)?.takeIf { !it.isString }?.longOrNull ?: return null
            val bound = (o["bound"] as? JsonPrimitive)?.takeIf { !it.isString }?.booleanOrNull ?: return null
            val client = str("client_id")?.takeIf { it.isNotEmpty() } ?: return null
            return Tokens(access, str("refresh_token"), str("id_token"), Instant.ofEpochMilli(expires), bound, client)
        }
    }
}
