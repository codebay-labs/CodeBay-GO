package com.codebay.chat.core

import com.codebay.chat.Bridge

data class SavedSession(
    val endpoint: String,
    val token: String,
    val tlsFingerprint: String? = null,
)

/** Persists the pairing session through encrypted device storage. */
interface SessionStore {
    fun save(endpoint: String, token: String, tlsFingerprint: String? = null): Boolean
    fun load(): SavedSession?
    /** Distinguishes "never paired" from stored data that could not be read. */
    fun loadForRestore(): SessionLoadResult {
        val session = load() ?: return SessionLoadResult.Empty
        return SessionLoadResult.Loaded(session)
    }
    fun clear()
}

sealed interface SessionLoadResult {
    data class Loaded(val session: SavedSession) : SessionLoadResult
    data object Empty : SessionLoadResult
    data object Corrupt : SessionLoadResult
}

/** Strict plaintext payload codec used inside the encrypted session store. */
object SessionCodec {
    private val keys = setOf("endpoint", "token", "tls_fingerprint")

    fun encode(session: SavedSession): String {
        val fields = linkedMapOf<String, Any?>(
            "endpoint" to session.endpoint,
            "token" to session.token,
        )
        session.tlsFingerprint?.let { fields["tls_fingerprint"] = it }
        return Json.stringify(fields)
    }

    fun decode(plain: String): SavedSession? {
        val root = try {
            Json.parse(plain)
        } catch (_: Exception) {
            return null
        } as? JValue.Obj ?: return null
        val names = root.fields.map { it.first }
        if (names.size !in 2..3 || names.toSet().size != names.size) return null
        if (!names.all { it in keys } || "endpoint" !in names || "token" !in names) return null
        val endpoint = root.optString("endpoint") ?: return null
        val token = root.optString("token") ?: return null
        val fingerprint = if ("tls_fingerprint" in names) {
            (root.get("tls_fingerprint") as? JValue.Str)?.value ?: return null
        } else {
            null
        }
        return SavedSession(endpoint, token, fingerprint)
    }
}

/**
 * Commits a new pairing only after its encrypted session (including the LAN
 * certificate fingerprint) has been saved successfully.
 */
object PairingSession {
    fun commit(
        paired: Bridge,
        save: (endpoint: String, token: String, tlsFingerprint: String?) -> Boolean,
        apply: (Bridge) -> Unit,
    ): Boolean {
        val credential = paired.credential()
        if (!save(credential.first, credential.second, paired.fingerprint())) return false
        apply(paired)
        return true
    }
}
