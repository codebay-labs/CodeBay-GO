package com.codebay.chat

import java.security.MessageDigest
import java.security.SecureRandom
import java.security.cert.CertificateException
import java.security.cert.X509Certificate
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLSocketFactory
import javax.net.ssl.TrustManager
import javax.net.ssl.X509TrustManager

/**
 * Builds a per-connection SSL socket factory that accepts exactly one leaf
 * certificate SPKI fingerprint. Global TLS defaults are never modified.
 */
internal object PinnedTls {
    fun sslContext(expectedFingerprint: String): SSLContext {
        val expected = expectedFingerprint.lowercase()
        val trust = object : X509TrustManager {
            override fun checkClientTrusted(chain: Array<X509Certificate>, authType: String) {
                throw CertificateException("client certificates are not accepted")
            }

            override fun checkServerTrusted(chain: Array<X509Certificate>, authType: String) {
                val cert = chain.firstOrNull() ?: throw CertificateException("missing certificate")
                val actual = MessageDigest.getInstance("SHA-256")
                    .digest(cert.publicKey.encoded)
                    .joinToString("") { "%02x".format(it) }
                if (!MessageDigest.isEqual(actual.toByteArray(), expected.toByteArray())) {
                    throw CertificateException("certificate fingerprint mismatch")
                }
            }

            override fun getAcceptedIssuers(): Array<X509Certificate> = emptyArray()
        }
        val context = SSLContext.getInstance("TLS")
        context.init(null, arrayOf<TrustManager>(trust), SecureRandom())
        return context
    }

    fun socketFactory(expectedFingerprint: String): SSLSocketFactory =
        sslContext(expectedFingerprint).socketFactory
}
