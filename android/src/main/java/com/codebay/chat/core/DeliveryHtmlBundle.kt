package com.codebay.chat.core

import java.io.ByteArrayInputStream
import java.io.ByteArrayOutputStream
import java.util.zip.ZipInputStream

internal const val DELIVERY_BUNDLE_MIME = "application/vnd.codebay.html-bundle+zip"
internal data class DeliveryBundleFile(val bytes: ByteArray, val mime: String)
internal data class DeliveryBundle(val entry: String, val files: Map<String, DeliveryBundleFile>, val warnings: List<String> = emptyList())

/** Strictly verifies immutable bundle bytes without extracting any file onto disk. */
internal object DeliveryHtmlBundle {
    private val mimeByExtension = mapOf("html" to "text/html", "htm" to "text/html", "css" to "text/css", "js" to "text/javascript", "mjs" to "text/javascript", "json" to "application/json", "svg" to "image/svg+xml", "png" to "image/png", "jpg" to "image/jpeg", "jpeg" to "image/jpeg", "gif" to "image/gif", "webp" to "image/webp", "avif" to "image/avif", "ico" to "image/x-icon", "woff" to "font/woff", "woff2" to "font/woff2", "ttf" to "font/ttf", "otf" to "font/otf", "mp4" to "video/mp4", "webm" to "video/webm", "mp3" to "audio/mpeg", "ogg" to "audio/ogg")
    private val sensitive = setOf("credentials", "credential", "secrets", "secret", "tokens", "token", "api-key", "api_key", "apikey", "password", "passwords", "passwd", "private-key", "private_key", "privatekey", "id_rsa", "id_ed25519", "auth-token", "auth_token", "config.local", "settings.local")
    private fun safeSegment(part: String): Boolean {
        val lower = part.lowercase(); val base = lower.substringBeforeLast('.', lower)
        return part.isNotBlank() && !part.startsWith('.') && lower !in setOf("node_modules", "vendor", "codebay-inbox", "__macosx") && base !in sensitive && listOf("secret-", "secrets-", "credentials-").none { base.startsWith(it) } && part.none(Char::isISOControl)
    }
    fun validPath(path: String): Boolean = path.isNotBlank() && path.toByteArray().size <= 512 && !path.startsWith('/') && path.none { it in "\\:%?#" } && path.split('/').all(::safeSegment)
    fun decode(bytes: ByteArray): DeliveryBundle {
        require(bytes.size in 1..DELIVERABLE_MAX_BYTES)
        val entries = linkedMapOf<String, ByteArray>(); val folded = hashSetOf<String>(); var sum = 0
        ZipInputStream(ByteArrayInputStream(bytes)).use { zip ->
            val buf = ByteArray(8192)
            while (true) {
                val entry = zip.nextEntry ?: break
                require(!entry.isDirectory && entry.method == java.util.zip.ZipEntry.STORED && validPath(entry.name) && folded.add(entry.name.lowercase()) && entries.size < 257 && entry.size in 0L..(8 * 1024 * 1024L))
                val out = ByteArrayOutputStream()
                while (true) {
                    val count = zip.read(buf); if (count < 0) break
                    sum += count; require(sum <= DELIVERABLE_MAX_BYTES && out.size() + count <= 8 * 1024 * 1024)
                    out.write(buf, 0, count)
                }
                require(out.size().toLong() == entry.size)
                entries[entry.name] = out.toByteArray(); zip.closeEntry()
            }
        }
        val manifest = entries.remove("manifest.json") ?: error("manifest missing")
        require(manifest.size <= 256 * 1024)
        val root = Json.parse(manifest.toString(Charsets.UTF_8)) as JValue.Obj
        require(root.long("version") == 1L)
        val entry = root.string("entry"); require(validPath(entry))
        val rows = root.arr("files").objs(); require(rows.size == entries.size && rows.size <= 256)
        val validated = linkedMapOf<String, DeliveryBundleFile>()
        for (row in rows) {
            val path = row.string("path"); require(validPath(path) && path !in validated)
            val data = entries[path] ?: error("manifest file missing")
            require(row.long("size") == data.size.toLong() && row.string("sha256") == sha256(data))
            val mime = row.string("mime").substringBefore(';').trim().lowercase()
            require(mime == mimeByExtension[path.substringAfterLast('.', "").lowercase()])
            validated[path] = DeliveryBundleFile(data, mime)
        }
        require(validated[entry]?.mime == "text/html")
        val warnings = (root.get("warnings") as? JValue.Arr)?.strings().orEmpty()
        require(warnings.size <= 256 && warnings.all { it.toByteArray().size <= 512 && it.none(Char::isISOControl) })
        return DeliveryBundle(entry, validated, warnings)
    }
    fun single(bytes: ByteArray): DeliveryBundle = DeliveryBundle("index.html", mapOf("index.html" to DeliveryBundleFile(bytes, "text/html")))
}
