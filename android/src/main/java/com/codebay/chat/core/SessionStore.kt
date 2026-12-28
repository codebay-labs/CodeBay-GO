package com.codebay.chat.core

data class SavedSession(val endpoint: String, val token: String)

/** Persists the pairing session through encrypted device storage. */
interface SessionStore {
    fun save(endpoint: String, token: String): Boolean
    fun load(): SavedSession?
    fun clear()
}
