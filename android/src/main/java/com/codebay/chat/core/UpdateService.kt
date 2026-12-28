package com.codebay.chat.core

import java.io.File
import java.io.FileOutputStream
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URI
import java.net.URL
import java.security.MessageDigest

object UpdateConfig {
    const val REPOSITORY = "codebay-labs/CodeBay-GO"
    const val MANIFEST_ASSET = "android-update.json"
    const val MANIFEST_URL =
        "https://github.com/codebay-labs/CodeBay-GO/releases/latest/download/$MANIFEST_ASSET"

    fun apkUrl(apk: String): String =
        "https://github.com/codebay-labs/CodeBay-GO/releases/latest/download/$apk"
}

data class UpdateInfo(
    val version: String,
    val versionCode: Int,
    val apk: String,
    val sha256: String,
    val notes: String,
)

enum class UpdateErrorKind {
    Network, NotFound, ManifestInvalid, Checksum, PackageInvalid, SignatureInvalid, Download, Cancelled,
}

class UpdateException(val kind: UpdateErrorKind, message: String, cause: Throwable? = null) :
    Exception(message, cause)

data class UpdateResponse(
    val status: Int,
    val contentType: String? = null,
    val location: String? = null,
    val text: String? = null,
)

interface UpdateHttpClient {
    fun fetchText(url: String, connectTimeoutMs: Int, readTimeoutMs: Int): UpdateResponse

    fun downloadTo(
        url: String,
        destination: File,
        connectTimeoutMs: Int,
        readTimeoutMs: Int,
        onProgress: (Long, Long) -> Unit,
    ): UpdateResponse
}

interface ApkInspector {
    fun inspect(file: File): ApkCertificateInfo

    fun installed(packageName: String): ApkCertificateInfo?
}

data class ApkCertificateInfo(
    val packageName: String,
    val versionCode: Long,
    val versionName: String,
    val signatureDigests: Set<String>,
)

object UpdateManifestParser {
    private val versionPattern = Regex("[0-9]+\\.[0-9]+\\.[0-9]+")
    private val apkPattern = Regex("CodeBay-[0-9]+\\.[0-9]+\\.[0-9]+-android\\.apk")
    private val shaPattern = Regex("[a-f0-9]{64}")

    fun parse(text: String): UpdateInfo {
        val root = try {
            Json.parse(text) as? JValue.Obj
        } catch (_: Exception) {
            null
        } ?: throw UpdateException(UpdateErrorKind.ManifestInvalid, "invalid manifest")
        val version = root.optString("version") ?: ""
        val versionCode = (root.get("version_code") as? JValue.Num)?.longOrNull()
        val apk = root.optString("apk") ?: ""
        val sha = root.optString("sha256") ?: ""
        val notes = root.optString("notes") ?: ""
        if (!version.matches(versionPattern) || versionCode == null || versionCode !in 1..Int.MAX_VALUE) {
            throw UpdateException(UpdateErrorKind.ManifestInvalid, "invalid version")
        }
        if (!apk.matches(apkPattern) || apk != "CodeBay-$version-android.apk") {
            throw UpdateException(UpdateErrorKind.ManifestInvalid, "invalid apk asset")
        }
        if (!sha.matches(shaPattern) || notes.toByteArray(Charsets.UTF_8).size > 8000) {
            throw UpdateException(UpdateErrorKind.ManifestInvalid, "invalid digest or notes")
        }
        return UpdateInfo(version, versionCode.toInt(), apk, sha, notes)
    }
}

object ApkVerifier {
    fun verify(file: File, info: UpdateInfo, inspector: ApkInspector) {
        val archive = try {
            inspector.inspect(file)
        } catch (e: UpdateException) {
            throw e
        } catch (e: Exception) {
            throw UpdateException(UpdateErrorKind.PackageInvalid, "cannot inspect apk", e)
        }
        if (archive.packageName != "com.codebay.chat" ||
            archive.versionCode != info.versionCode.toLong() ||
            archive.versionName != info.version
        ) {
            throw UpdateException(UpdateErrorKind.PackageInvalid, "apk metadata mismatch")
        }
        val installed = inspector.installed("com.codebay.chat")
            ?: throw UpdateException(UpdateErrorKind.PackageInvalid, "app not installed")
        if (info.versionCode < installed.versionCode) {
            throw UpdateException(UpdateErrorKind.PackageInvalid, "downgrade rejected")
        }
        if (installed.signatureDigests.isEmpty() ||
            archive.signatureDigests.isEmpty() ||
            !installed.signatureDigests.containsAll(archive.signatureDigests)
        ) {
            throw UpdateException(UpdateErrorKind.SignatureInvalid, "signature mismatch")
        }
    }
}

class UpdateClient(
    private val http: UpdateHttpClient,
    private val verifyPackage: ((File, UpdateInfo) -> Unit)? = null,
) {
    private var preferredManifest: String? = null
    private var preferredDownload: String? = null

    fun check(
        manifestUrl: String,
        currentVersionCode: Int,
        config: UpdateProxyConfig,
    ): UpdateInfo? {
        val candidates = UpdateProxy.candidates(config.source, config.customProxy)
        val body = fetchManifest(manifestUrl, candidates)
        val info = UpdateManifestParser.parse(body)
        if (info.versionCode <= currentVersionCode) return null
        return info
    }

    fun download(
        info: UpdateInfo,
        destination: File,
        config: UpdateProxyConfig,
        onProgress: (Long, Long) -> Unit,
        isCancelled: () -> Boolean = { false },
    ): File {
        val candidates = orderedCandidates(UpdateProxy.candidates(config.source, config.customProxy), preferredDownload)
        val url = UpdateConfig.apkUrl(info.apk)
        val temp = File(destination.parentFile, destination.name + ".part")
        destination.parentFile?.mkdirs()
        temp.delete()
        var lastError: Throwable? = null
        try {
            for (base in candidates) {
                if (isCancelled()) throw UpdateException(UpdateErrorKind.Cancelled, "cancelled")
                val attemptUrl = UpdateProxy.rewriteUrl(url, base)
                temp.delete()
                val response = try {
                    http.downloadTo(attemptUrl, temp, 10000, 30000) { read, total ->
                        if (isCancelled()) throw UpdateException(UpdateErrorKind.Cancelled, "cancelled")
                        if (read > MAX_APK_BYTES) {
                            throw UpdateException(UpdateErrorKind.Download, "apk too large")
                        }
                        onProgress(read, total)
                    }
                } catch (e: UpdateException) {
                    throw e
                } catch (e: IOException) {
                    lastError = e
                    temp.delete()
                    continue
                } catch (e: Exception) {
                    lastError = e
                    temp.delete()
                    if (isCancelled()) throw UpdateException(UpdateErrorKind.Cancelled, "cancelled", e)
                    continue
                }
                if (UpdateProxy.shouldFallback(response.status, response.contentType) || response.status != 200) {
                    lastError = UpdateException(
                        if (response.status == 404) UpdateErrorKind.NotFound else UpdateErrorKind.Download,
                        "download status ${response.status}",
                    )
                    temp.delete()
                    continue
                }
                if (!temp.isFile || temp.length() <= 0L || temp.length() > MAX_APK_BYTES) {
                    temp.delete()
                    throw UpdateException(UpdateErrorKind.Download, "invalid apk size")
                }
                val digest = sha256Hex(temp)
                if (!MessageDigest.isEqual(digest.toByteArray(), info.sha256.toByteArray())) {
                    temp.delete()
                    throw UpdateException(UpdateErrorKind.Checksum, "sha256 mismatch")
                }
                if (isCancelled()) throw UpdateException(UpdateErrorKind.Cancelled, "cancelled")
                verifyPackage?.invoke(temp, info)
                if (!temp.renameTo(destination)) {
                    destination.delete()
                    if (!temp.renameTo(destination)) {
                        temp.delete()
                        throw UpdateException(UpdateErrorKind.Download, "cannot move apk")
                    }
                }
                preferredDownload = base
                return destination
            }
            throw networkFailure(lastError)
        } catch (e: UpdateException) {
            temp.delete()
            throw e
        } catch (e: Exception) {
            temp.delete()
            if (isCancelled()) throw UpdateException(UpdateErrorKind.Cancelled, "cancelled", e)
            throw UpdateException(UpdateErrorKind.Download, "download failed", e)
        }
    }

    private fun fetchManifest(manifestUrl: String, candidates: List<String>): String {
        val ordered = orderedCandidates(candidates, preferredManifest)
        var lastError: Throwable? = null
        for (base in ordered) {
            val attemptUrl = UpdateProxy.rewriteUrl(manifestUrl, base)
            val response = try {
                http.fetchText(attemptUrl, 8000, 15000)
            } catch (e: IOException) {
                lastError = e
                continue
            } catch (e: Exception) {
                lastError = e
                continue
            }
            if (UpdateProxy.shouldFallback(response.status, response.contentType) || response.status != 200) {
                lastError = UpdateException(
                    if (response.status == 404) UpdateErrorKind.NotFound else UpdateErrorKind.Network,
                    "manifest status ${response.status}",
                )
                continue
            }
            val text = response.text ?: ""
            if (text.isEmpty() || text.toByteArray(Charsets.UTF_8).size > MAX_MANIFEST_BYTES) {
                lastError = UpdateException(UpdateErrorKind.ManifestInvalid, "invalid manifest size")
                continue
            }
            preferredManifest = base
            return text
        }
        throw networkFailure(lastError)
    }

    private fun orderedCandidates(candidates: List<String>, preferred: String?): List<String> {
        if (preferred == null || !candidates.contains(preferred)) return candidates
        return listOf(preferred) + candidates.filter { it != preferred }
    }

    private fun networkFailure(lastError: Throwable?): UpdateException {
        val last = lastError
        if (last is UpdateException) return last
        return UpdateException(UpdateErrorKind.Network, "network unavailable", last)
    }

    private fun sha256Hex(file: File): String {
        val digest = MessageDigest.getInstance("SHA-256")
        file.inputStream().use { input ->
            val buffer = ByteArray(32768)
            while (true) {
                val read = input.read(buffer)
                if (read < 0) break
                digest.update(buffer, 0, read)
            }
        }
        return digest.digest().joinToString("") { "%02x".format(it) }
    }

    companion object {
        const val MAX_MANIFEST_BYTES = 64 * 1024
        const val MAX_APK_BYTES = 256L * 1024 * 1024
    }
}

/** Real HTTP implementation with explicit redirect checks and no chat credentials. */
class HttpUpdateClient : UpdateHttpClient {
    override fun fetchText(url: String, connectTimeoutMs: Int, readTimeoutMs: Int): UpdateResponse {
        val connection = openFollowingRedirects(url, connectTimeoutMs, readTimeoutMs, "application/json")
        try {
            val status = connection.responseCode
            val type = connection.contentType
            if (status != 200) return UpdateResponse(status, type)
            val out = java.io.ByteArrayOutputStream()
            connection.inputStream.use { input ->
                val buffer = ByteArray(8192)
                while (true) {
                    val read = input.read(buffer)
                    if (read < 0) break
                    if (out.size() + read > UpdateClient.MAX_MANIFEST_BYTES) {
                        throw UpdateException(UpdateErrorKind.ManifestInvalid, "manifest too large")
                    }
                    out.write(buffer, 0, read)
                }
            }
            return UpdateResponse(status, type, text = out.toString("UTF-8"))
        } finally {
            connection.disconnect()
        }
    }

    override fun downloadTo(
        url: String,
        destination: File,
        connectTimeoutMs: Int,
        readTimeoutMs: Int,
        onProgress: (Long, Long) -> Unit,
    ): UpdateResponse {
        val connection = openFollowingRedirects(url, connectTimeoutMs, readTimeoutMs, "application/octet-stream")
        try {
            val status = connection.responseCode
            val type = connection.contentType
            if (status != 200) return UpdateResponse(status, type)
            val total = connection.contentLengthLong.takeIf { it > 0L } ?: -1L
            if (total > UpdateClient.MAX_APK_BYTES) {
                throw UpdateException(UpdateErrorKind.Download, "apk too large")
            }
            var readTotal = 0L
            FileOutputStream(destination).use { out ->
                connection.inputStream.use { input ->
                    val buffer = ByteArray(32768)
                    while (true) {
                        val read = input.read(buffer)
                        if (read < 0) break
                        readTotal += read
                        if (readTotal > UpdateClient.MAX_APK_BYTES) {
                            throw UpdateException(UpdateErrorKind.Download, "apk too large")
                        }
                        out.write(buffer, 0, read)
                        onProgress(readTotal, total)
                    }
                }
            }
            return UpdateResponse(status, type)
        } finally {
            connection.disconnect()
        }
    }

    private fun openFollowingRedirects(
        rawUrl: String,
        connectTimeoutMs: Int,
        readTimeoutMs: Int,
        accept: String,
    ): HttpURLConnection {
        var current = rawUrl
        for (hop in 0..5) {
            val url = try {
                URL(current)
            } catch (e: Exception) {
                throw IOException("invalid update url", e)
            }
            val connection = url.openConnection(java.net.Proxy.NO_PROXY) as HttpURLConnection
            connection.instanceFollowRedirects = false
            connection.useCaches = false
            connection.connectTimeout = connectTimeoutMs
            connection.readTimeout = readTimeoutMs
            connection.setRequestProperty("Accept", accept)
            connection.setRequestProperty("User-Agent", "CodeBay-Android-Update")
            val status = connection.responseCode
            if (status !in listOf(301, 302, 303, 307, 308)) return connection
            val location = connection.getHeaderField("Location")
            connection.disconnect()
            if (location.isNullOrBlank()) throw IOException("missing redirect")
            if (hop == 5) throw IOException("too many redirects")
            val resolved = URI(current).resolve(location)
            if (!resolved.scheme.equals("https", ignoreCase = true)) {
                val host = resolved.host?.lowercase() ?: ""
                if (!(resolved.scheme.equals("http", ignoreCase = true) && (host == "localhost" || host == "127.0.0.1"))) {
                    throw IOException("insecure redirect")
                }
            }
            current = resolved.toString()
        }
        throw IOException("too many redirects")
    }
}
