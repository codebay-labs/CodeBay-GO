package com.codebay.chat.core

import android.content.Context
import java.io.File
import java.security.MessageDigest

/** App-private conversation cache; values are JSON documents keyed by endpoint. */
interface CacheStore {
    fun read(endpoint: String): String?
    fun write(endpoint: String, payload: String)
    fun clear(endpoint: String? = null)
}

class FileCacheStore(context: Context) : CacheStore {
    private val dir = File(context.applicationContext.filesDir, "conversation-cache")

    private fun key(endpoint: String): String =
        MessageDigest.getInstance("SHA-256")
            .digest(endpoint.toByteArray(Charsets.UTF_8))
            .joinToString("") { "%02x".format(it) }

    private fun file(endpoint: String): File = File(dir, key(endpoint) + ".json")

    override fun read(endpoint: String): String? = runCatching {
        val target = file(endpoint)
        if (!target.isFile || target.length() > MAX_BYTES) return null
        target.readText(Charsets.UTF_8)
    }.getOrNull()

    override fun write(endpoint: String, payload: String) {
        runCatching {
            if (payload.toByteArray(Charsets.UTF_8).size > MAX_BYTES) return
            if (!dir.isDirectory && !dir.mkdirs()) return
            val target = file(endpoint)
            val temp = File(dir, key(endpoint) + ".tmp")
            temp.writeText(payload, Charsets.UTF_8)
            if (!temp.renameTo(target)) {
                target.delete()
                if (!temp.renameTo(target)) temp.delete()
            }
        }
    }

    override fun clear(endpoint: String?) {
        runCatching {
            if (endpoint != null) {
                file(endpoint).delete()
                return
            }
            dir.listFiles()?.forEach { it.delete() }
        }
    }

    private companion object {
        const val MAX_BYTES = 8 * 1024 * 1024
    }
}
