package com.codebay.chat.core

import java.io.ByteArrayOutputStream

/** A clickable target recognized inside a chat message or a Markdown document. */
sealed class LinkTarget {
    data class File(
        val path: String,
        val line: Int = 0,
        val endLine: Int = 0,
    ) : LinkTarget()

    data class Url(val url: String) : LinkTarget()
    data class Mention(val handle: String) : LinkTarget()
    data class MessageRef(val id: Long) : LinkTarget()
}

/** Classifies Markdown links, backtick paths, mentions and message references. */
object LinkParser {
    private val anchorPattern = Regex("""^(.*?)(?:#L(\d+)(?:-L?(\d+))?|:(\d+)(?:-(\d+))?)$""")
    private val inlinePathPattern = Regex("""^[\p{L}\p{N}_./~@+\-=#:]+$""")
    private val mentionPattern = Regex("""^@([A-Za-z0-9_.-]+)$""")
    private val messageRefPattern = Regex("""^#(\d+)$""")
    private val schemePattern = Regex("""^[A-Za-z][A-Za-z0-9+.-]*:""")
    private val urlPattern = Regex("""(?i)(?:https?://|mailto:)[^\s<>"'`\u3000]+""")
    private val bareFileExtensions = setOf(
        "go", "kt", "kts", "java", "py", "js", "jsx", "ts", "tsx", "json", "yaml", "yml",
        "toml", "md", "markdown", "txt", "log", "xml", "html", "htm", "css", "scss", "sh",
        "bash", "zsh", "sql", "c", "h", "cc", "cpp", "hpp", "rs", "rb", "php", "swift",
        "cs", "gradle", "properties", "ini", "conf", "cfg", "env", "lock", "csv", "tsv",
        "proto", "graphql", "vue", "svelte", "lua", "dart",
    )

    private fun stripFileScheme(value: String): String? {
        val lower = value.lowercase()
        return when {
            lower.startsWith("file://") -> value.substring("file://".length)
            lower.startsWith("codebay-file://") -> value.substring("codebay-file://".length)
            else -> null
        }
    }

    private fun hasControl(value: String): Boolean = value.any { it.isISOControl() }

    private fun isHttpOrMail(value: String): Boolean {
        val lower = value.lowercase()
        return lower.startsWith("http://") || lower.startsWith("https://") || lower.startsWith("mailto:")
    }

    private fun hexValue(b: Byte): Int {
        val c = b.toInt().toChar()
        return when (c) {
            in '0'..'9' -> c - '0'
            in 'a'..'f' -> c - 'a' + 10
            in 'A'..'F' -> c - 'A' + 10
            else -> -1
        }
    }

    private fun percentDecode(value: String): String? {
        if ('%' !in value) return value
        val bytes = value.toByteArray(Charsets.UTF_8)
        val out = ByteArrayOutputStream(bytes.size)
        var i = 0
        while (i < bytes.size) {
            val b = bytes[i]
            if (b == '%'.code.toByte()) {
                if (i + 2 < bytes.size) {
                    val hi = hexValue(bytes[i + 1])
                    val lo = hexValue(bytes[i + 2])
                    if (hi >= 0 && lo >= 0) {
                        out.write(hi * 16 + lo)
                        i += 3
                        continue
                    }
                }
            }
            out.write(b.toInt())
            i++
        }
        val decoded = String(out.toByteArray(), Charsets.UTF_8)
        if (decoded.contains('\uFFFD')) return null
        return decoded
    }

    /** Returns (hasScheme, decodedPath); decodedPath is null when decoding fails. */
    private fun decodeSchemePath(value: String): Pair<Boolean, String?> {
        val schemePath = stripFileScheme(value) ?: return false to null
        val decoded = percentDecode(schemePath) ?: return true to null
        if (decoded.isEmpty() || hasControl(decoded)) return true to null
        return true to decoded
    }

    private fun splitAnchor(value: String): Triple<String, Int, Int> {
        val match = anchorPattern.matchEntire(value) ?: return Triple(value, 0, 0)
        val path = match.groupValues[1]
        if (path.isEmpty()) return Triple(value, 0, 0)
        val lineGroup = match.groupValues[2].ifEmpty { match.groupValues[4] }
        val endGroup = match.groupValues[3].ifEmpty { match.groupValues[5] }
        val line = lineGroup.toIntOrNull() ?: 0
        val endLine = endGroup.toIntOrNull() ?: 0
        return Triple(path, line, if (endLine >= line) endLine else 0)
    }

    private fun bareFileNameAllowed(path: String): Boolean {
        val name = path.substringAfterLast('/').substringAfterLast('\\')
        val dot = name.lastIndexOf('.')
        if (dot <= 0 || dot == name.length - 1) return false
        return bareFileExtensions.contains(name.substring(dot + 1).lowercase())
    }

    private fun parseFilePath(value: String, strictInline: Boolean): LinkTarget.File? {
        if (value.isEmpty() || value.length > 2048 || hasControl(value)) return null
        if (strictInline && value.any { it == ' ' || it == '\t' }) return null
        if (value.contains("://")) return null
        if (strictInline && !inlinePathPattern.matches(value)) return null
        val (path, line, endLine) = splitAnchor(value)
        if (path.isEmpty()) return null
        if (strictInline) {
            val hasSlash = '/' in path
            if (!hasSlash && line == 0 && endLine == 0 && !bareFileNameAllowed(path)) return null
        } else {
            val hasPathHint = path.any { it == '/' || it == '\\' || it == '.' || it == ':' }
            if (!hasPathHint && line == 0 && endLine == 0) return null
        }
        // A scheme-like token such as "javascript:alert" is never a workspace path.
        if (schemePattern.containsMatchIn(path) && !path.startsWith("./")) {
            // Drive-less colon suffix anchors were already stripped by splitAnchor.
            if (!path.contains('/')) return null
        }
        return LinkTarget.File(path, line, endLine)
    }

    /** Parses a Markdown link URL or inline link target. */
    fun parseTarget(raw: String): LinkTarget? {
        val value = raw.trim()
        if (value.isEmpty()) return null
        if (isHttpOrMail(value)) return LinkTarget.Url(value)
        messageRefPattern.matchEntire(value)?.let { match ->
            val id = match.groupValues[1].toLongOrNull() ?: return null
            if (id > 0L) return LinkTarget.MessageRef(id)
        }
        mentionPattern.matchEntire(value)?.let { match ->
            return LinkTarget.Mention(match.groupValues[1])
        }
        return parseFileTarget(value)
    }

    /** Parses a file path with optional #L10 / #L10-L25 / :42 anchor. */
    fun parseFileTarget(raw: String): LinkTarget.File? {
        val value = raw.trim()
        val (hasScheme, decodedPath) = decodeSchemePath(value)
        val candidate = if (hasScheme) decodedPath ?: return null else value
        return parseFilePath(candidate, strictInline = false)
    }

    /** Recognizes a backtick code span that looks like a workspace file path. */
    fun parseInlinePath(code: String): LinkTarget.File? {
        val value = code.trim()
        if (value.isEmpty()) return null
        // Inline paths never carry a URL scheme or a drive-relative URL.
        if (value.contains("://") || isHttpOrMail(value)) return null
        return parseFilePath(value, strictInline = true)
    }

    /** Resolves a relative Markdown link against the current preview path. */
    fun resolveRelative(currentPath: String, linkPath: String): String {
        val cleaned = linkPath.replace('\\', '/')
        val current = currentPath.replace('\\', '/')
        val absoluteBase = current.startsWith("/")
        if (cleaned.startsWith("/")) {
            return if (absoluteBase) cleaned else cleaned.trimStart('/')
        }
        val base = current.split('/').dropLast(1)
        val stack = ArrayList<String>()
        for (part in base) {
            if (part.isEmpty() || part == ".") continue
            stack.add(part)
        }
        for (part in cleaned.split('/')) {
            when {
                part.isEmpty() || part == "." -> Unit
                part == ".." -> when {
                    stack.isNotEmpty() && stack.last() != ".." -> stack.removeAt(stack.size - 1)
                    !absoluteBase -> stack.add("..")
                }
                else -> stack.add(part)
            }
        }
        val result = stack.joinToString("/")
        return if (absoluteBase) "/$result" else result
    }

    /** Finds bare http(s):// and mailto: URLs inside plain text. */
    fun urlMatches(text: String): List<Pair<IntRange, String>> {
        val out = mutableListOf<Pair<IntRange, String>>()
        for (match in urlPattern.findAll(text)) {
            var value = match.value
            while (value.isNotEmpty() && value.last() in ".,;:!?，。；：！？") {
                value = value.dropLast(1)
            }
            if (value.isEmpty()) continue
            val start = match.range.first
            out.add((start..start + value.length - 1) to value)
        }
        return out
    }

    /** Finds #123 message references inside plain text, skipping URLs and words. */
    fun messageRefs(text: String): List<Pair<IntRange, Long>> {
        val out = mutableListOf<Pair<IntRange, Long>>()
        val urls = urlMatches(text)
        var i = 0
        while (i < text.length) {
            val url = urls.firstOrNull { i in it.first }
            if (url != null) {
                i = url.first.last + 1
                continue
            }
            if (text[i] != '#') {
                i++
                continue
            }
            if (i > 0) {
                val prev = text[i - 1]
                if (prev.isLetterOrDigit() || prev == '_' || prev == '&' || prev == '/' || prev == '#') {
                    i++
                    continue
                }
            }
            var end = i + 1
            while (end < text.length && text[end].isDigit()) end++
            if (end > i + 1) {
                val id = text.substring(i + 1, end).toLongOrNull()
                if (id != null && id > 0L) {
                    out.add((i until end) to id)
                }
                i = end
            } else {
                i++
            }
        }
        return out
    }

    /** Builds link labels for tests and tooling. */
    fun describe(target: LinkTarget): String = when (target) {
        is LinkTarget.File -> buildString {
            append(target.path)
            if (target.line > 0) {
                append("#L").append(target.line)
                if (target.endLine > target.line) append("-L").append(target.endLine)
            }
        }
        is LinkTarget.Url -> target.url
        is LinkTarget.Mention -> "@${target.handle}"
        is LinkTarget.MessageRef -> "#${target.id}"
    }
}
