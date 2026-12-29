package com.codebay.chat.core

sealed class MdInline {
    data class Text(val value: String, val mention: Boolean = false) : MdInline()
    data class Bold(val children: List<MdInline>) : MdInline()
    data class Italic(val children: List<MdInline>) : MdInline()
    data class Code(val value: String) : MdInline()
    data class Link(val children: List<MdInline>, val url: String = "") : MdInline()
    data class Br(val hard: Boolean = true) : MdInline()
}

sealed class MdBlock {
    data class Paragraph(val inline: List<MdInline>) : MdBlock()
    data class Heading(val level: Int, val inline: List<MdInline>) : MdBlock()
    data class ListBlock(
        val ordered: Boolean,
        val start: Int,
        val items: List<List<MdBlock>>,
    ) : MdBlock()
    data class Quote(val blocks: List<MdBlock>) : MdBlock()
    data class CodeBlock(val language: String, val text: String) : MdBlock()
    data class Table(val headers: List<List<MdInline>>, val rows: List<List<List<MdInline>>>) : MdBlock()
    data object Rule : MdBlock()
}

/** Restricted, non-interactive Markdown parser ported from the mobile web client. */
object Markdown {
    private val cache = object : LinkedHashMap<String, List<MdBlock>>(64, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, List<MdBlock>>?): Boolean =
            size > 180
    }
    private var cachedChars = 0

    fun clear() {
        synchronized(cache) {
            cache.clear()
            cachedChars = 0
        }
    }

    fun parse(source: String): List<MdBlock> {
        synchronized(cache) {
            cache[source]?.let { return it }
        }
        val blocks = parseBlocks(source.replace("\r\n", "\n").replace('\r', '\n'))
        if (source.length <= 200_000) {
            synchronized(cache) {
                cache[source] = blocks
                cachedChars += source.length
                while (cachedChars > 2_000_000 || cache.size > 180) {
                    val iterator = cache.entries.iterator()
                    if (!iterator.hasNext()) break
                    val entry = iterator.next()
                    cachedChars -= entry.key.length
                    iterator.remove()
                }
            }
        }
        return blocks
    }

    private data class Fence(val char: Char, val length: Int, val language: String)
    private data class ListItem(val indent: Int, val ordered: Boolean, val start: Int, val content: String)

    private fun parseBlocks(text: String): List<MdBlock> {
        val lines = text.split("\n")
        val blocks = mutableListOf<MdBlock>()
        var index = 0
        while (index < lines.size) {
            val line = lines[index]
            if (line.isBlank()) {
                index++
                continue
            }
            val fence = fenceOpen(line)
            if (fence != null) {
                index++
                val code = mutableListOf<String>()
                while (index < lines.size && !isFenceClose(lines[index], fence)) {
                    code.add(lines[index])
                    index++
                }
                if (index < lines.size) index++
                blocks.add(MdBlock.CodeBlock(fence.language, code.joinToString("\n")))
                continue
            }
            headingMatch(line)?.let { (level, content) ->
                blocks.add(MdBlock.Heading(level, parseInline(content)))
                index++
                continue
            }
            if (isRule(line)) {
                blocks.add(MdBlock.Rule)
                index++
                continue
            }
            if (quoteLine(line) != null) {
                val quoted = mutableListOf<String>()
                while (index < lines.size) {
                    quoted.add(quoteLine(lines[index]) ?: break)
                    index++
                }
                blocks.add(MdBlock.Quote(parseBlocks(quoted.joinToString("\n"))))
                continue
            }
            val table = tableAt(lines, index)
            if (table != null) {
                blocks.add(table.first)
                index = table.second
                continue
            }
            if (listItem(line) != null) {
                val parsed = parseList(lines, index)
                blocks.add(parsed.first)
                index = parsed.second
                continue
            }
            val paragraph = mutableListOf<String>()
            while (index < lines.size) {
                val current = lines[index]
                if (current.isBlank() || fenceOpen(current) != null || headingMatch(current) != null ||
                    isRule(current) || quoteLine(current) != null || listItem(current) != null
                ) {
                    break
                }
                paragraph.add(current)
                index++
            }
            if (paragraph.isNotEmpty()) {
                blocks.add(MdBlock.Paragraph(parseInline(paragraph.joinToString("\n"))))
            } else {
                index++
            }
        }
        return blocks
    }

    private fun fenceOpen(line: String): Fence? {
        val match = Regex("^ {0,3}(`{3,}|~{3,})[ \\t]*([^\\s`]*)").matchAt(line, 0) ?: return null
        if (match.range.last != line.length - 1) {
            // Allow an info string with additional words after the language token.
            val prefix = Regex("^ {0,3}(`{3,}|~{3,})[ \\t]*").matchAt(line, 0) ?: return null
            val marker = prefix.groupValues[1]
            val rest = line.substring(prefix.range.last + 1)
            if (marker.startsWith("`") && '`' in rest) return null
            return Fence(marker[0], marker.length, rest.trim().split(Regex("\\s+")).firstOrNull() ?: "")
        }
        val marker = match.groupValues[1]
        return Fence(marker[0], marker.length, match.groupValues[2])
    }

    private fun isFenceClose(line: String, fence: Fence): Boolean {
        val match = Regex("^ {0,3}(`{3,}|~{3,})[ \\t]*$").matchEntire(line) ?: return false
        val marker = match.groupValues[1]
        return marker[0] == fence.char && marker.length >= fence.length
    }

    private fun headingMatch(line: String): Pair<Int, String>? {
        val match = Regex("^ {0,3}(#{1,6})[ \\t]+(.*)$").matchEntire(line) ?: return null
        val content = match.groupValues[2].trimEnd().replace(Regex("[ \\t]+#+$"), "")
        return match.groupValues[1].length to content
    }

    private fun isRule(line: String): Boolean =
        Regex("^ {0,3}([-*_])(?:[ \\t]*\\1){2,}[ \\t]*$").matches(line)

    private fun quoteLine(line: String): String? =
        Regex("^ {0,3}>[ \\t]?(.*)$").matchEntire(line)?.groupValues?.get(1)

    private fun listItem(line: String): ListItem? {
        val match = Regex("^( *)([-+*]|([0-9]{1,9})[.)])[ \\t]+(.*)$").matchEntire(line) ?: return null
        val marker = match.groupValues[2]
        val ordered = marker.first().isDigit()
        val start = if (ordered) marker.dropLast(1).toIntOrNull() ?: 1 else 1
        return ListItem(match.groupValues[1].length, ordered, start, match.groupValues[4])
    }

    private fun parseList(lines: List<String>, startIndex: Int): Pair<MdBlock, Int> {
        val first = listItem(lines[startIndex])
            ?: return (MdBlock.Paragraph(parseInline(lines[startIndex]))) to (startIndex + 1)
        val baseIndent = first.indent
        val ordered = first.ordered
        val items = mutableListOf<List<MdBlock>>()
        var index = startIndex
        while (index < lines.size) {
            val item = listItem(lines[index])
            if (item == null || item.indent != baseIndent || item.ordered != ordered) break
            val content = mutableListOf(item.content)
            index++
            var blanks = 0
            while (index < lines.size) {
                val current = lines[index]
                if (current.isBlank()) {
                    blanks++
                    index++
                    continue
                }
                val nextItem = listItem(current)
                if (nextItem != null && nextItem.indent == baseIndent) break
                val indent = current.takeWhile { it == ' ' }.length
                if (nextItem != null && nextItem.indent < baseIndent) break
                if (indent > baseIndent) {
                    repeat(blanks) { content.add("") }
                    blanks = 0
                    content.add(current.drop((baseIndent + 2).coerceAtMost(indent)))
                    index++
                    continue
                }
                // Lazy continuation only for non-block lines at the base indent.
                if (blanks == 0 && nextItem == null && !current.isBlank() &&
                    fenceOpen(current) == null && headingMatch(current) == null &&
                    !isRule(current) && quoteLine(current) == null
                ) {
                    content.add(current)
                    index++
                    continue
                }
                break
            }
            items.add(parseBlocks(content.joinToString("\n")))
        }
        return MdBlock.ListBlock(ordered, first.start, items) to index
    }

    private fun splitRow(line: String): List<String> {
        var value = line.trim()
        if (value.startsWith("|")) value = value.removePrefix("|")
        if (value.endsWith("|") && !value.endsWith("\\|")) value = value.dropLast(1)
        val cells = mutableListOf<String>()
        val cell = StringBuilder()
        var index = 0
        while (index < value.length) {
            val ch = value[index]
            if (ch == '\\' && index + 1 < value.length && value[index + 1] == '|') {
                cell.append('|')
                index += 2
                continue
            }
            if (ch == '|') {
                cells.add(cell.toString().trim())
                cell.clear()
            } else {
                cell.append(ch)
            }
            index++
        }
        cells.add(cell.toString().trim())
        return cells
    }

    private fun isDelimiterRow(line: String): List<String>? {
        if ('|' !in line && !line.contains('-')) return null
        val cells = splitRow(line)
        if (cells.isEmpty() || cells.any { !Regex("^:?-{1,}:?$").matches(it) }) return null
        return cells
    }

    private fun tableAt(lines: List<String>, start: Int): Pair<MdBlock, Int>? {
        if (start + 1 >= lines.size) return null
        val headerLine = lines[start]
        if ('|' !in headerLine) return null
        val delimiters = isDelimiterRow(lines[start + 1]) ?: return null
        if ('|' !in lines[start + 1]) return null
        val headers = splitRow(headerLine)
        val columns = delimiters.size
        if (headers.isEmpty() || columns == 0) return null
        val normalizedHeaders = List(columns) { headers.getOrElse(it) { "" } }.map(::parseInline)
        val rows = mutableListOf<List<List<MdInline>>>()
        var index = start + 2
        while (index < lines.size) {
            val line = lines[index]
            if (line.isBlank() || '|' !in line) break
            if (listItem(line) != null || fenceOpen(line) != null || quoteLine(line) != null) break
            val cells = splitRow(line)
            rows.add(List(columns) { cells.getOrElse(it) { "" } }.map(::parseInline))
            index++
        }
        return MdBlock.Table(normalizedHeaders, rows) to index
    }

    private val mentionRegex = Regex("(^|[\\s(（，。])@([\\w\\u4e00-\\u9fa5.-]+)")

    private fun appendText(target: MutableList<MdInline>, raw: String) {
        if (raw.isEmpty()) return
        var last = 0
        for (match in mentionRegex.findAll(raw)) {
            val start = match.range.first
            if (start > last) target.add(MdInline.Text(raw.substring(last, start)))
            val prefix = match.groupValues[1]
            if (prefix.isNotEmpty()) target.add(MdInline.Text(prefix))
            target.add(MdInline.Text("@" + match.groupValues[2], mention = true))
            last = match.range.last + 1
        }
        if (last < raw.length) target.add(MdInline.Text(raw.substring(last)))
    }

    private fun parseInline(text: String): List<MdInline> {
        val out = mutableListOf<MdInline>()
        parseInlineInto(text, out)
        return out
    }

    private fun parseInlineInto(text: String, out: MutableList<MdInline>) {
        val buffer = StringBuilder()
        fun flush() {
            if (buffer.isNotEmpty()) {
                appendText(out, buffer.toString())
                buffer.clear()
            }
        }
        var index = 0
        while (index < text.length) {
            val ch = text[index]
            if (ch == '\\' && index + 1 < text.length &&
                text[index + 1] in "\\`*_{}[]()#+-.!~|>"
            ) {
                buffer.append(text[index + 1])
                index += 2
                continue
            }
            if (ch == '`') {
                var run = 1
                while (index + run < text.length && text[index + run] == '`') run++
                val closing = text.indexOf("`".repeat(run), index + run)
                if (closing >= 0) {
                    flush()
                    out.add(MdInline.Code(text.substring(index + run, closing).replace('\n', ' ')))
                    index = closing + run
                    continue
                }
                buffer.append(text, index, index + run)
                index += run
                continue
            }
            if (ch == '!' && index + 1 < text.length && text[index + 1] == '[') {
                val parsed = parseBracketLink(text, index + 1)
                if (parsed != null) {
                    flush()
                    out.add(MdInline.Text(parsed.label))
                    index = parsed.next
                    continue
                }
            }
            if (ch == '[') {
                val parsed = parseBracketLink(text, index)
                if (parsed != null) {
                    flush()
                    out.add(MdInline.Link(parseInline(parsed.label), parsed.url))
                    index = parsed.next
                    continue
                }
            }
            if (ch == '*' || ch == '_') {
                val double = index + 1 < text.length && text[index + 1] == ch
                if (double) {
                    val close = findDelimiter(text, index + 2, "$ch$ch", ch == '_')
                    if (close > index + 2) {
                        flush()
                        out.add(MdInline.Bold(parseInline(text.substring(index + 2, close))))
                        index = close + 2
                        continue
                    }
                }
                val canOpen = index + 1 < text.length && !text[index + 1].isWhitespace() &&
                    (ch != '_' || index == 0 || (!text[index - 1].isLetterOrDigit()))
                if (canOpen) {
                    val close = findDelimiter(text, index + 1, ch.toString(), ch == '_')
                    if (close > index + 1) {
                        flush()
                        out.add(MdInline.Italic(parseInline(text.substring(index + 1, close))))
                        index = close + 1
                        continue
                    }
                }
            }
            if (ch == '\n') {
                flush()
                out.add(MdInline.Br(true))
                index++
                continue
            }
            buffer.append(ch)
            index++
        }
        flush()
    }

    private data class BracketLink(val label: String, val url: String, val next: Int)

    private fun parseBracketLink(text: String, bracket: Int): BracketLink? {
        if (bracket >= text.length || text[bracket] != '[') return null
        var index = bracket + 1
        val label = StringBuilder()
        var depth = 1
        while (index < text.length) {
            val ch = text[index]
            if (ch == '\\' && index + 1 < text.length) {
                label.append(text[index + 1])
                index += 2
                continue
            }
            if (ch == '[') depth++
            if (ch == ']') {
                depth--
                if (depth == 0) {
                    index++
                    break
                }
            }
            label.append(ch)
            index++
        }
        if (depth != 0 || index >= text.length || text[index] != '(') return null
        index++
        val url = StringBuilder()
        var parens = 1
        while (index < text.length) {
            val ch = text[index]
            if (ch == '(') parens++
            if (ch == ')') {
                parens--
                if (parens == 0) {
                    index++
                    return BracketLink(label.toString(), url.toString(), index)
                }
            }
            url.append(ch)
            index++
        }
        return null
    }

    private fun findDelimiter(text: String, from: Int, delimiter: String, underscore: Boolean): Int {
        var index = from
        while (index <= text.length - delimiter.length) {
            if (text[index] == '\\') {
                index += 2
                continue
            }
            if (text.startsWith(delimiter, index)) {
                val before = if (index > 0) text[index - 1] else ' '
                val after = if (index + delimiter.length < text.length) text[index + delimiter.length] else ' '
                val closes = !before.isWhitespace() &&
                    (!underscore || !after.isLetterOrDigit())
                if (closes) return index
            }
            index++
        }
        return -1
    }
}
