package com.codebay.chat

import android.content.Context
import android.security.keystore.KeyGenParameterSpec
import android.security.keystore.KeyProperties
import android.util.Base64
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.SessionCodec
import com.codebay.chat.core.SessionLoadResult
import com.codebay.chat.core.SessionStore
import java.security.KeyStore
import javax.crypto.Cipher
import javax.crypto.KeyGenerator
import javax.crypto.SecretKey
import javax.crypto.spec.GCMParameterSpec

/**
 * Encrypts the session endpoint and token with an Android Keystore AES-GCM key.
 * Only ciphertext and IV are kept in private SharedPreferences; no plaintext
 * credential is ever written to disk or logs.
 */
class KeystoreSessionStore(context: Context) : SessionStore {
    private val prefs = context.applicationContext
        .getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)

    override fun save(endpoint: String, token: String, tlsFingerprint: String?): Boolean =
        saveSession(SavedSession(endpoint, token, tlsFingerprint))

    override fun saveSession(session: SavedSession): Boolean =
        synchronized(this) {
            try {
                val cipher = Cipher.getInstance(TRANSFORMATION)
                cipher.init(Cipher.ENCRYPT_MODE, getOrCreateKey())
                val payload = SessionCodec.encode(session).toByteArray(Charsets.UTF_8)
                val ciphertext = cipher.doFinal(payload)
                val encoded = Base64.encodeToString(cipher.iv, Base64.NO_WRAP) +
                    "." + Base64.encodeToString(ciphertext, Base64.NO_WRAP)
                prefs.edit().putString(KEY_SESSION, encoded).commit()
            } catch (_: Exception) {
                false
            }
        }

    override fun load(): SavedSession? = when (val result = loadForRestore()) {
        is SessionLoadResult.Loaded -> result.session
        SessionLoadResult.Empty, SessionLoadResult.Corrupt -> null
    }

    override fun loadForRestore(): SessionLoadResult = synchronized(this) {
        val encoded = prefs.getString(KEY_SESSION, null) ?: return SessionLoadResult.Empty
        try {
            val separator = encoded.indexOf('.')
            if (separator <= 0 || separator == encoded.length - 1) throw IllegalStateException()
            val iv = Base64.decode(encoded.substring(0, separator), Base64.NO_WRAP)
            val ciphertext = Base64.decode(encoded.substring(separator + 1), Base64.NO_WRAP)
            val cipher = Cipher.getInstance(TRANSFORMATION)
            cipher.init(Cipher.DECRYPT_MODE, getOrCreateKey(), GCMParameterSpec(128, iv))
            val plain = cipher.doFinal(ciphertext).toString(Charsets.UTF_8)
            val session = SessionCodec.decode(plain) ?: throw IllegalStateException()
            SessionLoadResult.Loaded(session)
        } catch (_: Exception) {
            prefs.edit().remove(KEY_SESSION).commit()
            SessionLoadResult.Corrupt
        }
    }

    override fun clear() {
        synchronized(this) {
            prefs.edit().remove(KEY_SESSION).commit()
        }
    }

    private fun getOrCreateKey(): SecretKey {
        val keyStore = KeyStore.getInstance(KEYSTORE).apply { load(null) }
        (keyStore.getKey(ALIAS, null) as? SecretKey)?.let { return it }
        return try {
            generateKey(256)
        } catch (_: Exception) {
            generateKey(128)
        }
    }

    private fun generateKey(bits: Int): SecretKey {
        val generator = KeyGenerator.getInstance(KeyProperties.KEY_ALGORITHM_AES, KEYSTORE)
        generator.init(
            KeyGenParameterSpec.Builder(
                ALIAS,
                KeyProperties.PURPOSE_ENCRYPT or KeyProperties.PURPOSE_DECRYPT,
            )
                .setBlockModes(KeyProperties.BLOCK_MODE_GCM)
                .setEncryptionPaddings(KeyProperties.ENCRYPTION_PADDING_NONE)
                .setKeySize(bits)
                .build(),
        )
        return generator.generateKey()
    }

    private companion object {
        const val KEYSTORE = "AndroidKeyStore"
        const val ALIAS = "codebay.chat.session.v1"
        const val PREFS_NAME = "session"
        const val KEY_SESSION = "session_v1"
        const val TRANSFORMATION = "AES/GCM/NoPadding"
    }
}
