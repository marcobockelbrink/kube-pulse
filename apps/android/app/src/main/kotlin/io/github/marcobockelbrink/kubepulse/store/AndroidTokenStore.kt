package io.github.marcobockelbrink.kubepulse.store

import io.github.marcobockelbrink.kubepulse.core.oidc.TokenStore
import io.github.marcobockelbrink.kubepulse.core.oidc.Tokens
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

/**
 * Tokens und Zustimmungen zu ungebundenen Tokens je Issuer in der verschlüsselten Ablage
 * ([ClusterRepository], Keystore-AES-GCM). Schlüssel ist der exakte Issuer-String. Ist die Ablage
 * gesperrt, kommt [StoreUnavailable] (ein `IOException`: vorübergehend, nie „neu anmelden“).
 */
class AndroidTokenStore(
    private val repository: ClusterRepository,
    private val io: CoroutineDispatcher = Dispatchers.IO,
) : TokenStore {
    override suspend fun load(issuer: String): Tokens? = withContext(io) { repository.tokens(issuer) }

    override suspend fun save(issuer: String, tokens: Tokens) = withContext(io) { repository.saveTokens(issuer, tokens) }

    override suspend fun delete(issuer: String) = withContext(io) { repository.deleteTokens(issuer) }

    override suspend fun loadUnboundConsent(issuer: String): Boolean = withContext(io) { repository.unboundConsent(issuer) }

    override suspend fun saveUnboundConsent(issuer: String) = withContext(io) { repository.saveUnboundConsent(issuer) }

    override suspend fun deleteUnboundConsent(issuer: String) = withContext(io) { repository.deleteUnboundConsent(issuer) }
}
