package com.codebay.chat.core

data class Mirror(val id: String, val label: String, val base: String)

data class UpdateProxyConfig(val source: String = UpdateProxy.SOURCE_AUTO, val customProxy: String = "")

/** Mirrors the desktop update proxy ordering and fallback rules. */
object UpdateProxy {
    const val SOURCE_AUTO = "auto"
    const val SOURCE_DIRECT = "direct"
    const val SOURCE_CUSTOM = "custom"

    val builtin = listOf(
        Mirror("gh-proxy", "gh-proxy", "https://gh-proxy.org/"),
        Mirror("hk-gh-proxy", "hk-gh-proxy", "https://hk.gh-proxy.org/"),
        Mirror("edgeone-gh-proxy", "edgeone-gh-proxy", "https://edgeone.gh-proxy.org/"),
        Mirror("ghfast", "ghfast", "https://ghfast.top/"),
    )

    private val defaultAttemptTimeoutMs = 8000

    fun attemptTimeoutMs(): Int = defaultAttemptTimeoutMs

    fun normalize(raw: String): String {
        val trimmed = raw.trim()
        if (trimmed.isEmpty()) return ""
        val uri = try {
            java.net.URI(trimmed)
        } catch (_: Exception) {
            throw IllegalArgumentException("proxy")
        }
        require(uri.scheme.equals("https", ignoreCase = true))
        require(!uri.host.isNullOrEmpty())
        require(uri.rawQuery == null && uri.rawFragment == null && uri.rawUserInfo == null)
        val path = (uri.rawPath ?: "").trimEnd('/') + "/"
        val port = if (uri.port >= 0) ":${uri.port}" else ""
        return "https://${uri.host}$port$path"
    }

    fun candidates(source: String, customProxy: String): List<String> {
        return when (source) {
            SOURCE_DIRECT -> listOf("")
            SOURCE_CUSTOM -> {
                val base = normalize(customProxy)
                if (base.isEmpty()) listOf("") else listOf(base)
            }
            SOURCE_AUTO, "" -> builtin.map { it.base } + ""
            else -> {
                val mirror = builtin.firstOrNull { it.id == source }
                if (mirror != null) listOf(mirror.base) else builtin.map { it.base } + ""
            }
        }
    }

    fun isGithubUrl(url: String): Boolean {
        val uri = try {
            java.net.URI(url)
        } catch (_: Exception) {
            return false
        }
        if (!uri.scheme.equals("https", ignoreCase = true)) return false
        val host = uri.host?.lowercase() ?: return false
        return host == "github.com" || host.endsWith(".githubusercontent.com")
    }

    fun rewriteUrl(url: String, proxyBase: String): String {
        if (proxyBase.isEmpty() || !isGithubUrl(url)) return url
        if (url.startsWith(proxyBase)) return url
        return proxyBase + url
    }

    fun shouldFallback(status: Int, contentType: String?): Boolean {
        if (status >= 400) return true
        if (status == 200) {
            val type = contentType?.substringBefore(';')?.trim()?.lowercase() ?: ""
            return type == "text/html" || type == "application/xhtml+xml"
        }
        return false
    }

    fun label(source: String, customProxy: String): String = when (source) {
        SOURCE_DIRECT -> Loc.t("直接连接", "Direct")
        SOURCE_CUSTOM -> customProxy.ifBlank { Loc.t("直接连接", "Direct") }
        SOURCE_AUTO, "" -> Loc.t("自动", "Auto")
        else -> builtin.firstOrNull { it.id == source }?.label ?: Loc.t("自动", "Auto")
    }
}
