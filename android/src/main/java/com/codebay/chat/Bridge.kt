package com.codebay.chat

import android.net.Uri
import android.util.JsonReader
import android.util.JsonToken
import org.json.JSONObject
import java.io.ByteArrayOutputStream
import java.io.StringReader
import java.net.HttpURLConnection
import java.net.Proxy
import java.net.URL
import java.util.Base64

class HttpFailure(val status: Int) : Exception()

// Credentials never cross the WebView boundary.
class Bridge private constructor(val address: String, private val token: String) {
    companion object {
        private fun fields(text: String): Map<String, String> {
            val result = mutableMapOf<String, String>()
            JsonReader(StringReader(text)).use { reader ->
                reader.beginObject()
                while (reader.hasNext()) {
                    val name = reader.nextName()
                    require(name !in result)
                    require(reader.peek() == if (name == "v") JsonToken.NUMBER else JsonToken.STRING)
                    result[name] = reader.nextString()
                }
                reader.endObject()
                require(reader.peek() == JsonToken.END_DOCUMENT)
            }
            return result
        }

        fun pair(qr: String): Bridge {
            require(qr.toByteArray().size <= 512)
            val invite = fields(qr)
            require(invite.size == 4 && invite["type"] == "codebay.chat.pair" && invite["v"] == "1")
            val endpoint = invite.getValue("endpoint")
            val parts = endpoint.split('.', ':')
            require(parts.size == 5 && parts.all { it.toInt().toString() == it })
            val n = parts.map(String::toInt)
            require(n[0] == 100 && n[1] in 64..127 && n[2] in 0..255 &&
                n[3] in 0..255 && n[4] in 1..65535)
            val code = invite.getValue("code")
            val bytes = Base64.getUrlDecoder().decode(code)
            require(bytes.size == 32 && Base64.getUrlEncoder().withoutPadding().encodeToString(bytes) == code)
            val response = fields(Bridge(endpoint, code).request("pair", JSONObject()))
            val token = response.getValue("token")
            require(response.size == 1 && token.matches(Regex("[a-f0-9]{64}")))
            return Bridge(endpoint, token)
        }
    }

    fun call(action: String, args: JSONObject): JSONObject {
        fun id(key: String): String {
            val value = args.getString(key)
            require(value.toByteArray().size in 1..200 && value.none { it.isISOControl() })
            return Uri.encode(value)
        }
        val result = when (action) {
            "unpair" -> request("unpair", JSONObject())
            "dm" -> {
                id("group_id")
                id("member_id")
                request("dm", args)
            }
            "inbox" -> request("inbox")
            "groups" -> request("groups")
            "topics" -> request("topics?group_id=" + id("group_id"))
            "messages" -> {
                val cursor = args.optLong("before")
                val query = "group_id=" + id("group_id") + "&topic_id=" + id("topic_id")
                val suffix = when {
                    args.has("part") -> "&part=" + id("part")
                    cursor > 0 -> "&before=$cursor"
                    else -> ""
                }
                request("messages?$query$suffix")
            }
            "create", "send" -> {
                id("group_id")
                val send = action == "send"
                if (send) id("topic_id")
                val text = args.getString(if (send) "text" else "title").trim()
                require(text.isNotEmpty() && '\u0000' !in text)
                require(text.codePointCount(0, text.length) <= if (send) 16000 else 200)
                request(if (send) "messages" else "topics", args)
            }
            else -> error("Unknown operation")
        }
        return JSONObject(result)
    }

    private fun request(path: String, payload: JSONObject? = null): String {
        val conn = URL("http://$address/v1/$path").openConnection(Proxy.NO_PROXY) as HttpURLConnection
        try {
            conn.instanceFollowRedirects = false
            conn.useCaches = false
            conn.connectTimeout = 6000
            conn.readTimeout = 20000
            conn.setRequestProperty("Authorization", "Bearer $token")
            conn.setRequestProperty("Accept", "application/json")
            if (payload != null) {
                val data = payload.toString().toByteArray()
                conn.requestMethod = "POST"
                conn.doOutput = true
                conn.setFixedLengthStreamingMode(data.size)
                conn.setRequestProperty("Content-Type", "application/json")
                conn.outputStream.use { it.write(data) }
            }
            if (conn.responseCode !in 200..299) throw HttpFailure(conn.responseCode)
            if (path == "pair") {
                require(conn.responseCode == 200)
                require(conn.getHeaderField("Cache-Control")?.split(',')?.any {
                    it.trim().equals("no-store", ignoreCase = true)
                } == true)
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
            return out.toString("UTF-8")
        } finally {
            conn.disconnect()
        }
    }
}
