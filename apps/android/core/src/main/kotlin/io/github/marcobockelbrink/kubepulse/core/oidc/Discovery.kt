package io.github.marcobockelbrink.kubepulse.core.oidc

import kotlinx.serialization.json.Json
import kotlinx.serialization.json.JsonArray
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import okhttp3.HttpUrl
import okhttp3.HttpUrl.Companion.toHttpUrlOrNull
import java.net.URI
import java.net.URISyntaxException

/**
 * Geprüftes Discovery-Dokument eines Anmeldedienstes: [issuer] stimmt exakt mit dem eingerichteten
 * überein, alle Endpunkte sind https, PKCE `S256` wird (falls angegeben) unterstützt. Wie
 * `OIDC.swift` `discover()`.
 */
data class Discovery(
    val issuer: String,
    val authorizationEndpoint: HttpUrl,
    val tokenEndpoint: HttpUrl,
    /** `null`: kein Widerruf (RFC 7009), Abmelden nur lokal. */
    val revocationEndpoint: HttpUrl?,
) {
    internal companion object {
        /** `<issuer ohne / am Ende>/.well-known/openid-configuration`; wirft bei nicht-https-Issuer. */
        fun url(issuer: String): HttpUrl {
            requireHttps(issuer)
            return (issuer.trimEnd('/') + "/.well-known/openid-configuration").toHttpUrlOrNull()
                ?: throw OidcException.InsecureUrl()
        }

        fun parse(issuer: String, body: String): Discovery {
            val doc = try {
                Json.parseToJsonElement(body) as? JsonObject
            } catch (_: IllegalArgumentException) {
                null
            } ?: throw OidcException.InvalidDiscovery()
            val docIssuer = doc.string("issuer") ?: throw OidcException.InvalidDiscovery()
            val auth = doc.string("authorization_endpoint") ?: throw OidcException.InvalidDiscovery()
            val token = doc.string("token_endpoint") ?: throw OidcException.InvalidDiscovery()
            val revocation = doc.optionalString("revocation_endpoint")
            val methods = doc.optionalStrings("code_challenge_methods_supported")

            if (docIssuer != issuer) throw OidcException.IssuerMismatch()
            if (methods != null && "S256" !in methods) throw OidcException.InvalidDiscovery()
            return Discovery(docIssuer, httpsUrl(auth), httpsUrl(token), revocation?.let(::httpsUrl))
        }

        /** https mit Host, sonst [OidcException.InsecureUrl]; unlesbar: [OidcException.InvalidDiscovery]. */
        private fun httpsUrl(s: String): HttpUrl {
            requireHttps(s, unreadable = { OidcException.InvalidDiscovery() })
            return s.toHttpUrlOrNull() ?: throw OidcException.InvalidDiscovery()
        }

        fun requireHttps(s: String, unreadable: () -> OidcException = { OidcException.InsecureUrl() }) {
            val u = try {
                URI(s)
            } catch (_: URISyntaxException) {
                throw unreadable()
            }
            if (!u.scheme.equals("https", ignoreCase = true) || u.host.isNullOrEmpty()) throw OidcException.InsecureUrl()
        }

        private fun JsonObject.string(name: String): String? = (this[name] as? JsonPrimitive)?.takeIf { it.isString }?.content

        /** Fehlt oder `null`: `null`; vorhanden, aber kein String: ungültig. */
        private fun JsonObject.optionalString(name: String): String? = when (this[name]) {
            null, JsonNull -> null
            else -> string(name) ?: throw OidcException.InvalidDiscovery()
        }

        private fun JsonObject.optionalStrings(name: String): List<String>? = when (val v = this[name]) {
            null, JsonNull -> null
            is JsonArray -> v.map { (it as? JsonPrimitive)?.takeIf { p -> p.isString }?.content ?: throw OidcException.InvalidDiscovery() }
            else -> throw OidcException.InvalidDiscovery()
        }
    }
}
