package com.codebay.chat.core

class JsonException(message: String) : Exception(message)

/** Strict JSON value used for both requests and server responses. */
sealed class JValue {
    data class Obj(val fields: List<Pair<String, JValue>>) : JValue() {
        fun get(name: String): JValue? = fields.firstOrNull { it.first == name }?.second
        fun string(name: String): String = (get(name) as? Str)?.value ?: throw JsonException("missing string")
        fun optString(name: String): String? = (get(name) as? Str)?.value
        fun bool(name: String): Boolean = (get(name) as? Bool)?.value ?: throw JsonException("missing bool")
        fun optBool(name: String, fallback: Boolean = false): Boolean =
            (get(name) as? Bool)?.value ?: fallback
        fun long(name: String): Long = (get(name) as? Num)?.longOrNull() ?: throw JsonException("missing number")
        fun optLong(name: String, fallback: Long = 0L): Long =
            (get(name) as? Num)?.longOrNull() ?: fallback
        fun obj(name: String): Obj = get(name) as? Obj ?: throw JsonException("missing object")
        fun arr(name: String): Arr = get(name) as? Arr ?: throw JsonException("missing array")
    }

    data class Arr(val items: List<JValue>) : JValue() {
        fun objs(): List<Obj> = items.map { it as? Obj ?: throw JsonException("expected object") }
        fun strings(): List<String> = items.map {
            (it as? Str)?.value ?: throw JsonException("expected string")
        }
    }

    data class Str(val value: String) : JValue()
    data class Num(val raw: String) : JValue() {
        fun longOrNull(): Long? =
            if (raw.matches(Regex("-?(0|[1-9][0-9]*)"))) raw.toLongOrNull() else null
    }
    data class Bool(val value: Boolean) : JValue()
    data object Null : JValue()
}

object Json {
    private const val MAX_DEPTH = 64

    fun parse(text: String): JValue {
        val parser = Parser(text)
        val value = parser.value(0)
        parser.skipWhitespace()
        if (!parser.atEnd()) throw JsonException("trailing data")
        return value
    }

    fun stringify(value: Any?): String = buildString {
        writeValue(this, value)
    }

    private fun writeValue(out: StringBuilder, value: Any?) {
        when (value) {
            null -> out.append("null")
            is String -> writeString(out, value)
            is Boolean -> out.append(if (value) "true" else "false")
            is Int, is Long, is Short, is Byte -> out.append(value.toString())
            is Double -> {
                if (!value.isFinite()) throw JsonException("unsupported value")
                out.append(value.toString())
            }
            is Float -> {
                if (!value.isFinite()) throw JsonException("unsupported value")
                out.append(value.toString())
            }
            is JValue.Obj -> {
                out.append('{')
                var first = true
                for ((key, item) in value.fields) {
                    if (!first) out.append(',')
                    first = false
                    writeString(out, key)
                    out.append(':')
                    writeValue(out, item)
                }
                out.append('}')
            }
            is JValue.Arr -> {
                out.append('[')
                var first = true
                for (item in value.items) {
                    if (!first) out.append(',')
                    first = false
                    writeValue(out, item)
                }
                out.append(']')
            }
            is JValue.Str -> writeString(out, value.value)
            is JValue.Num -> out.append(value.raw)
            is JValue.Bool -> out.append(if (value.value) "true" else "false")
            JValue.Null -> out.append("null")
            is Map<*, *> -> {
                out.append('{')
                var first = true
                for ((key, item) in value) {
                    val name = key as? String ?: throw JsonException("bad key")
                    if (!first) out.append(',')
                    first = false
                    writeString(out, name)
                    out.append(':')
                    writeValue(out, item)
                }
                out.append('}')
            }
            is Iterable<*> -> {
                out.append('[')
                var first = true
                for (item in value) {
                    if (!first) out.append(',')
                    first = false
                    writeValue(out, item)
                }
                out.append(']')
            }
            else -> throw JsonException("unsupported value")
        }
    }

    private fun writeString(out: StringBuilder, value: String) {
        out.append('"')
        for (ch in value) {
            when (ch) {
                '"' -> out.append("\\\"")
                '\\' -> out.append("\\\\")
                '\b' -> out.append("\\b")
                '\u000C' -> out.append("\\f")
                '\n' -> out.append("\\n")
                '\r' -> out.append("\\r")
                '\t' -> out.append("\\t")
                else -> {
                    if (ch.code < 0x20) {
                        out.append("\\u")
                        out.append(ch.code.toString(16).padStart(4, '0'))
                    } else {
                        out.append(ch)
                    }
                }
            }
        }
        out.append('"')
    }

    private class Parser(private val text: String) {
        private var index = 0

        fun atEnd(): Boolean = index >= text.length

        fun skipWhitespace() {
            while (index < text.length && text[index] in " \t\r\n") index++
        }

        private fun peek(): Char {
            if (index >= text.length) throw JsonException("unexpected end")
            return text[index]
        }

        private fun expect(ch: Char) {
            if (peek() != ch) throw JsonException("expected $ch")
            index++
        }

        fun value(depth: Int): JValue {
            if (depth > MAX_DEPTH) throw JsonException("too deep")
            skipWhitespace()
            return when (peek()) {
                '{' -> objectValue(depth)
                '[' -> arrayValue(depth)
                '"' -> JValue.Str(stringValue())
                't' -> literal("true", JValue.Bool(true))
                'f' -> literal("false", JValue.Bool(false))
                'n' -> literal("null", JValue.Null)
                '-', in '0'..'9' -> numberValue()
                else -> throw JsonException("unexpected character")
            }
        }

        private fun literal(word: String, value: JValue): JValue {
            if (!text.startsWith(word, index)) throw JsonException("bad literal")
            index += word.length
            return value
        }

        private fun objectValue(depth: Int): JValue.Obj {
            expect('{')
            val fields = mutableListOf<Pair<String, JValue>>()
            val seen = HashSet<String>()
            skipWhitespace()
            if (peek() == '}') {
                index++
                return JValue.Obj(fields)
            }
            while (true) {
                skipWhitespace()
                if (peek() != '"') throw JsonException("expected key")
                val name = stringValue()
                if (!seen.add(name)) throw JsonException("duplicate key")
                skipWhitespace()
                expect(':')
                fields.add(name to value(depth + 1))
                skipWhitespace()
                when (peek()) {
                    ',' -> index++
                    '}' -> {
                        index++
                        return JValue.Obj(fields)
                    }
                    else -> throw JsonException("expected separator")
                }
            }
        }

        private fun arrayValue(depth: Int): JValue.Arr {
            expect('[')
            val items = mutableListOf<JValue>()
            skipWhitespace()
            if (peek() == ']') {
                index++
                return JValue.Arr(items)
            }
            while (true) {
                items.add(value(depth + 1))
                skipWhitespace()
                when (peek()) {
                    ',' -> index++
                    ']' -> {
                        index++
                        return JValue.Arr(items)
                    }
                    else -> throw JsonException("expected separator")
                }
            }
        }

        private fun stringValue(): String {
            expect('"')
            val out = StringBuilder()
            while (true) {
                if (atEnd()) throw JsonException("unterminated string")
                val ch = text[index++]
                when {
                    ch == '"' -> return out.toString()
                    ch == '\\' -> {
                        if (atEnd()) throw JsonException("bad escape")
                        when (val esc = text[index++]) {
                            '"', '\\', '/' -> out.append(esc)
                            'b' -> out.append('\b')
                            'f' -> out.append('\u000C')
                            'n' -> out.append('\n')
                            'r' -> out.append('\r')
                            't' -> out.append('\t')
                            'u' -> {
                                if (index + 4 > text.length) throw JsonException("bad unicode")
                                val hex = text.substring(index, index + 4)
                                if (!hex.matches(Regex("[0-9a-fA-F]{4}"))) throw JsonException("bad unicode")
                                out.append(hex.toInt(16).toChar())
                                index += 4
                            }
                            else -> throw JsonException("bad escape")
                        }
                    }
                    ch.code < 0x20 -> throw JsonException("control character")
                    else -> out.append(ch)
                }
            }
        }

        private fun numberValue(): JValue.Num {
            val start = index
            if (peek() == '-') index++
            if (atEnd()) throw JsonException("bad number")
            if (peek() == '0') {
                index++
                if (!atEnd() && text[index] in '0'..'9') throw JsonException("bad number")
            } else if (peek() in '1'..'9') {
                while (!atEnd() && text[index] in '0'..'9') index++
            } else {
                throw JsonException("bad number")
            }
            if (!atEnd() && text[index] == '.') {
                index++
                if (atEnd() || text[index] !in '0'..'9') throw JsonException("bad number")
                while (!atEnd() && text[index] in '0'..'9') index++
            }
            if (!atEnd() && (text[index] == 'e' || text[index] == 'E')) {
                index++
                if (!atEnd() && (text[index] == '+' || text[index] == '-')) index++
                if (atEnd() || text[index] !in '0'..'9') throw JsonException("bad number")
                while (!atEnd() && text[index] in '0'..'9') index++
            }
            return JValue.Num(text.substring(start, index))
        }
    }
}
