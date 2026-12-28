package com.codebay.chat

import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import java.io.ByteArrayOutputStream
import java.net.HttpURLConnection
import java.net.Proxy
import java.net.URL
import java.util.Base64

class HttpFailure(val status: Int) : Exception()

data class PairingInvite(val endpoint: String, val code: String)

/** Credentials stay in process memory; persistence is encrypted by the caller. */
class Bridge private constructor(val address: String, private val token: String) {
    companion object {
        private val pairFields = setOf("type", "v", "endpoint", "code")
        private val tokenPattern = Regex("[a-f0-9]{64}")

        private fun validateEndpoint(endpoint: String) {
            val parts = endpoint.split('.', ':')
            require(parts.size == 5 && parts.all { part ->
                part.isNotEmpty() && part.all { it in '0'..'9' } &&
                    (part == "0" || !part.startsWith('0'))
            })
            val numbers = parts.map { it.toIntOrNull() ?: throw IllegalArgumentException("endpoint") }
            require(
                numbers[0] == 100 && numbers[1] in 64..127 &&
                    numbers[2] in 0..255 && numbers[3] in 0..255 && numbers[4] in 1..65535
            )
        }

        fun parseInvite(qr: String): PairingInvite {
            require(qr.toByteArray(Charsets.UTF_8).size <= 512)
            val root = try {
                Json.parse(qr)
            } catch (_: Exception) {
                throw IllegalArgumentException("invite")
            } as? JValue.Obj ?: throw IllegalArgumentException("invite")
            require(root.fields.size == 4 && root.fields.map { it.first }.toSet() == pairFields)
            require(root.string("type") == "codebay.chat.pair")
            require((root.get("v") as? JValue.Num)?.raw == "1")
            val endpoint = root.string("endpoint")
            validateEndpoint(endpoint)
            val code = root.string("code")
            require(code.matches(Regex("[A-Za-z0-9_-]{43}")))
            val bytes = Base64.getUrlDecoder().decode(code)
            require(bytes.size == 32 && Base64.getUrlEncoder().withoutPadding().encodeToString(bytes) == code)
            return PairingInvite(endpoint, code)
        }

        fun pair(qr: String): Bridge {
            val invite = parseInvite(qr)
            val response = Bridge(invite.endpoint, invite.code).request("pair", emptyMap())
            val token = parsePairResponse(response)
            return Bridge(invite.endpoint, token)
        }

        fun restore(endpoint: String, token: String): Bridge {
            validateEndpoint(endpoint)
            require(token.matches(tokenPattern))
            return Bridge(endpoint, token)
        }

        internal fun parsePairResponse(response: JValue): String {
            val root = response as? JValue.Obj ?: throw IllegalArgumentException("response")
            require(root.fields.size == 1 && root.get("token") != null)
            val token = root.string("token")
            require(token.matches(tokenPattern))
            return token
        }

        private fun encodeQuery(value: String): String {
            val bytes = value.toByteArray(Charsets.UTF_8)
            val out = StringBuilder(bytes.size)
            for (byte in bytes) {
                val unsigned = byte.toInt() and 0xff
                val ch = unsigned.toChar()
                if (ch in 'A'..'Z' || ch in 'a'..'z' || ch in '0'..'9' ||
                    ch == '-' || ch == '.' || ch == '_' || ch == '~'
                ) {
                    out.append(ch)
                } else {
                    out.append('%')
                    out.append(unsigned.toString(16).uppercase().padStart(2, '0'))
                }
            }
            return out.toString()
        }
    }

    internal fun credential(): Pair<String, String> = address to token

    private fun checkedId(args: Map<String, Any?>, key: String): String {
        val value = args[key] as? String ?: throw IllegalArgumentException("id")
        val bytes = value.toByteArray(Charsets.UTF_8)
        require(bytes.size in 1..200 && value.none { it.isISOControl() })
        return encodeQuery(value)
    }

    fun call(action: String, args: Map<String, Any?> = emptyMap()): JValue {
        val response = when (action) {
            "unpair" -> request("unpair", emptyMap())
            "dm" -> {
                val group = args["group_id"] as? String ?: throw IllegalArgumentException("group")
                val member = args["member_id"] as? String ?: throw IllegalArgumentException("member")
                checkedId(args, "group_id")
                checkedId(args, "member_id")
                request("dm", linkedMapOf("group_id" to group, "member_id" to member))
            }
            "inbox" -> request("inbox")
            "groups" -> request("groups")
            "topics" -> request("topics?group_id=" + checkedId(args, "group_id"))
            "messages" -> {
                val group = checkedId(args, "group_id")
                val topic = checkedId(args, "topic_id")
                val before = (args["before"] as? Number)?.toLong() ?: 0L
                val suffix = when {
                    args.containsKey("part") -> "&part=" + checkedId(args, "part")
                    before > 0 -> "&before=$before"
                    else -> ""
                }
                request("messages?group_id=$group&topic_id=$topic$suffix")
            }
            "tools" -> {
                val group = checkedId(args, "group_id")
                val topic = checkedId(args, "topic_id")
                val messageId = (args["message_id"] as? Number)?.toLong() ?: 0L
                require(messageId > 0L)
                val before = (args["before"] as? Number)?.toInt() ?: 0
                require(before >= 0)
                val suffix = if (before > 0) "&before=$before" else ""
                request("tools?group_id=$group&topic_id=$topic&message_id=$messageId$suffix")
            }
            "create", "send" -> {
                val group = args["group_id"] as? String ?: throw IllegalArgumentException("group")
                val raw = args[if (action == "send") "text" else "title"] as? String
                    ?: throw IllegalArgumentException("text")
                if (action == "send") {
                    val images = validateSendImages(args["images"])
                    val replyTo = (args["reply_to"] as? Number)?.toLong() ?: 0L
                    require(replyTo >= 0L)
                    val text = raw.trim()
                    require((text.isNotEmpty() || images.isNotEmpty()) && '\u0000' !in text)
                    require(text.codePointCount(0, text.length) <= 16000)
                    require(text.toByteArray(Charsets.UTF_8).size <= 16384)
                    val topic = args["topic_id"] as? String ?: throw IllegalArgumentException("topic")
                    val payload = linkedMapOf<String, Any?>(
                        "group_id" to group,
                        "topic_id" to topic,
                        "text" to text,
                    )
                    if (replyTo > 0L) payload["reply_to"] = replyTo
                    if (images.isNotEmpty()) payload["images"] = images
                    // Validate ids exactly like the read paths before sending.
                    payload["group_id"] = args["group_id"]
                    payload["topic_id"] = args["topic_id"]
                    checkedId(payload, "group_id")
                    checkedId(payload, "topic_id")
                    request("messages", payload)
                } else {
                    val text = raw.trim()
                    require(text.isNotEmpty() && '\u0000' !in text)
                    require(text.codePointCount(0, text.length) <= 200)
                    require(text.toByteArray(Charsets.UTF_8).size <= 512)
                    val payload = linkedMapOf<String, Any?>(
                        "group_id" to group,
                        "title" to text,
                    )
                    checkedId(payload, "group_id")
                    request("topics", payload)
                }
            }
            else -> throw IllegalArgumentException("operation")
        }
        return response
    }

    private fun validateSendImages(raw: Any?): List<Map<String, String>> {
        if (raw == null) return emptyList()
        val list = raw as? List<*> ?: throw IllegalArgumentException("images")
        require(list.size <= 4)
        var total = 0
        val out = ArrayList<Map<String, String>>(list.size)
        for (item in list) {
            val row = item as? Map<*, *> ?: throw IllegalArgumentException("images")
            val mime = (row["mime_type"] as? String)?.trim()?.lowercase()
                ?: throw IllegalArgumentException("images")
            require(mime in setOf("image/png", "image/jpeg", "image/webp", "image/gif"))
            val data = row["data"] as? String ?: throw IllegalArgumentException("images")
            val decoded = try {
                Base64.getDecoder().decode(data)
            } catch (_: Exception) {
                throw IllegalArgumentException("images")
            }
            require(decoded.isNotEmpty() && Base64.getEncoder().encodeToString(decoded) == data)
            total += decoded.size
            require(total <= 2 * 1024 * 1024)
            out.add(linkedMapOf("mime_type" to mime, "data" to data))
        }
        return out
    }

    private fun request(path: String, payload: Map<String, Any?>? = null): JValue {
        val conn = URL("http://$address/v1/$path").openConnection(Proxy.NO_PROXY) as HttpURLConnection
        try {
            conn.instanceFollowRedirects = false
            conn.useCaches = false
            conn.connectTimeout = 6000
            conn.readTimeout = 20000
            conn.setRequestProperty("Authorization", "Bearer $token")
            conn.setRequestProperty("Accept", "application/json")
            if (payload != null) {
                val data = Json.stringify(payload).toByteArray(Charsets.UTF_8)
                conn.requestMethod = "POST"
                conn.doOutput = true
                conn.setFixedLengthStreamingMode(data.size)
                conn.setRequestProperty("Content-Type", "application/json")
                conn.outputStream.use { it.write(data) }
            }
            val status = conn.responseCode
            if (status !in 200..299) throw HttpFailure(status)
            if (path == "pair") {
                require(status == 200)
                val cacheControl = conn.getHeaderField("Cache-Control")
                require(cacheControl != null && cacheControl.split(',').any {
                    it.trim().equals("no-store", ignoreCase = true)
                })
            }
            val out = ByteArrayOutputStream()
            conn.inputStream.use { input ->
                val buffer = ByteArray(8192)
                while (true) {
                    val len = input.read(buffer)
                    if (len < 0) break
                    require(out.size() + len <= 1048576)
                    out.write(buffer, 0, len)
                }
            }
            val text = out.toString("UTF-8")
            return Json.parse(text)
        } finally {
            conn.disconnect()
        }
    }
}
