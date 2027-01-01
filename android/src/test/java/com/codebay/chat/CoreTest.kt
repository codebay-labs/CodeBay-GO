package com.codebay.chat

import com.codebay.chat.core.ApiParsing
import com.codebay.chat.core.AvatarLogic
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatFormat
import com.codebay.chat.core.ChatRepository
import com.codebay.chat.core.DraftImage
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.Loc
import com.codebay.chat.core.Markdown
import com.codebay.chat.core.MemberView
import com.codebay.chat.core.MentionLogic
import com.codebay.chat.core.MdBlock
import com.codebay.chat.core.MdInline
import com.codebay.chat.core.Route
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test
import java.util.Base64

class CoreTest {
    private val code = Base64.getUrlEncoder().withoutPadding().encodeToString(ByteArray(32) { it.toByte() })
    private val fingerprint = "b".repeat(64)
    private val invite = """{"type":"codebay.chat.pair","v":1,"endpoint":"100.64.0.1:8787","code":"$code"}"""
    private val relayInvite = """{"type":"codebay.chat.pair","v":2,"endpoint":"https://relay.example.com/r/desk-12345678","code":"$code","fingerprint":"$fingerprint"}"""

    @Test
    fun chatTimeGroups() {
        val zone = java.time.ZoneOffset.UTC
        val today = java.time.LocalDate.of(2026, 6, 1)
        val midnight = today.atStartOfDay(zone).toInstant().toEpochMilli()
        fun label(prev: Long, time: Long) = ChatHelpers.chatTimeLabel(prev, time, zone, today)
        assertEquals(null, label(0, 0))
        assertEquals("00:00", label(0, midnight))
        assertEquals(null, label(midnight, midnight + 299999))
        assertEquals("00:05", label(midnight, midnight + 300000))
        assertEquals("00:00", label(midnight - 1000, midnight))
        assertTrue(label(0, midnight - 1000)!!.endsWith("23:59"))
        assertEquals("5/30 00:00", label(0, midnight - 2 * 86400000L))
    }

    @Test
    fun unreadBadgeTextBoundaries() {
        assertEquals("0", ChatHelpers.unreadBadgeText(0))
        assertEquals("1", ChatHelpers.unreadBadgeText(1))
        assertEquals("9", ChatHelpers.unreadBadgeText(9))
        assertEquals("10", ChatHelpers.unreadBadgeText(10))
        assertEquals("99", ChatHelpers.unreadBadgeText(99))
        assertEquals("99+", ChatHelpers.unreadBadgeText(100))
        assertEquals("99+", ChatHelpers.unreadBadgeText(12345))
    }

    private class RgbaImage(val width: Int, val height: Int, val rgba: ByteArray) {
        fun alphaAt(x: Int, y: Int): Int = rgba[(y * width + x) * 4 + 3].toInt() and 0xFF
        fun redAt(x: Int, y: Int): Int = rgba[(y * width + x) * 4].toInt() and 0xFF
        fun greenAt(x: Int, y: Int): Int = rgba[(y * width + x) * 4 + 1].toInt() and 0xFF
        fun blueAt(x: Int, y: Int): Int = rgba[(y * width + x) * 4 + 2].toInt() and 0xFF
    }

    private fun decodeRgbaPng(file: java.io.File): RgbaImage {
        val bytes = file.readBytes()
        val sig = byteArrayOf(0x89.toByte(), 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A)
        assertTrue("invalid PNG signature", bytes.size >= 8 && bytes.copyOfRange(0, 8).contentEquals(sig))
        val input = java.io.DataInputStream(java.io.ByteArrayInputStream(bytes, 8, bytes.size - 8))
        var width = 0
        var height = 0
        val idat = java.io.ByteArrayOutputStream()
        while (input.available() >= 8) {
            val len = input.readInt()
            val typeBytes = ByteArray(4)
            input.readFully(typeBytes)
            val type = String(typeBytes, Charsets.US_ASCII)
            val data = ByteArray(len)
            input.readFully(data)
            input.readInt() // CRC
            when (type) {
                "IHDR" -> {
                    val hdr = java.io.DataInputStream(java.io.ByteArrayInputStream(data))
                    width = hdr.readInt()
                    height = hdr.readInt()
                    assertEquals("expected 8-bit PNG", 8, hdr.readUnsignedByte())
                    assertEquals("expected RGBA PNG", 6, hdr.readUnsignedByte())
                    assertEquals("expected deflate compression", 0, hdr.readUnsignedByte())
                    assertEquals("expected standard filter", 0, hdr.readUnsignedByte())
                    assertEquals("expected non-interlaced PNG", 0, hdr.readUnsignedByte())
                }
                "IDAT" -> idat.write(data)
                "IEND" -> break
            }
        }
        val bpp = 4
        val stride = width * bpp
        val raw = java.util.zip.InflaterInputStream(java.io.ByteArrayInputStream(idat.toByteArray())).use {
            it.readBytes()
        }
        assertEquals(height * (stride + 1), raw.size)
        val out = ByteArray(height * stride)
        fun paeth(a: Int, b: Int, c: Int): Int {
            val p = a + b - c
            val pa = kotlin.math.abs(p - a)
            val pb = kotlin.math.abs(p - b)
            val pc = kotlin.math.abs(p - c)
            return when {
                pa <= pb && pa <= pc -> a
                pb <= pc -> b
                else -> c
            }
        }
        for (y in 0 until height) {
            val filter = raw[y * (stride + 1)].toInt() and 0xFF
            val srcOff = y * (stride + 1) + 1
            val dstOff = y * stride
            val prevOff = (y - 1) * stride
            for (i in 0 until stride) {
                val x = raw[srcOff + i].toInt() and 0xFF
                val a = if (i >= bpp) out[dstOff + i - bpp].toInt() and 0xFF else 0
                val b = if (y > 0) out[prevOff + i].toInt() and 0xFF else 0
                val c = if (y > 0 && i >= bpp) out[prevOff + i - bpp].toInt() and 0xFF else 0
                val recon = when (filter) {
                    0 -> x
                    1 -> x + a
                    2 -> x + b
                    3 -> x + ((a + b) ushr 1)
                    4 -> x + paeth(a, b, c)
                    else -> error("unsupported PNG filter: $filter")
                }
                out[dstOff + i] = recon.toByte()
            }
        }
        return RgbaImage(width, height, out)
    }

    @Test
    fun launcherForegroundIconCenteredInSafeZone() {
        val candidates = listOf(
            java.io.File("src/main/res/drawable-nodpi/launcher_foreground.png"),
            java.io.File("android/src/main/res/drawable-nodpi/launcher_foreground.png"),
        )
        val file = candidates.firstOrNull { it.isFile }
            ?: error("launcher_foreground.png not found in ${candidates.map { it.path }}")
        val image = decodeRgbaPng(file)
        assertEquals(1024, image.width)
        assertEquals(1024, image.height)

        val corners = listOf(
            image.alphaAt(0, 0),
            image.alphaAt(image.width - 1, 0),
            image.alphaAt(0, image.height - 1),
            image.alphaAt(image.width - 1, image.height - 1),
        )
        for (alpha in corners) {
            assertEquals("corner pixel must be transparent", 0, alpha)
        }

        var minX = image.width
        var maxX = -1
        var minY = image.height
        var maxY = -1
        var maxRadius = 0.0
        val centerX = image.width / 2.0
        val centerY = image.height / 2.0
        for (y in 0 until image.height) {
            for (x in 0 until image.width) {
                val alpha = image.alphaAt(x, y)
                if (alpha <= 30) continue
                val r = image.redAt(x, y)
                val g = image.greenAt(x, y)
                val b = image.blueAt(x, y)
                val sat = maxOf(r, g, b) - minOf(r, g, b)
                if (sat <= 20) continue
                if (x < minX) minX = x
                if (x > maxX) maxX = x
                if (y < minY) minY = y
                if (y > maxY) maxY = y
                val dist = kotlin.math.hypot(x - centerX, y - centerY)
                if (dist > maxRadius) maxRadius = dist
            }
        }
        assertTrue("colored artwork pixels must exist", maxX >= minX && maxY >= minY)

        val cx = (minX + maxX) / 2.0
        val cy = (minY + maxY) / 2.0
        assertTrue(
            "horizontal center off: cx=$cx (expected near $centerX)",
            kotlin.math.abs(cx - centerX) <= image.width * 0.01,
        )
        assertTrue(
            "vertical center off: cy=$cy (expected near $centerY)",
            kotlin.math.abs(cy - centerY) <= image.height * 0.03,
        )
        val safeRadius = image.width * (33.0 / 108.0)
        assertTrue(
            "artwork exceeds 66dp safe circle: maxRadius=$maxRadius > $safeRadius",
            maxRadius <= safeRadius,
        )
    }

    @Test
    fun parsesStrictInvite() {
        val parsed = Bridge.parseInvite(invite)
        assertEquals("100.64.0.1:8787", parsed.endpoint)
        assertEquals(code, parsed.code)
        assertNull(parsed.fingerprint)
        assertEquals(43, code.length)

        val relayParsed = Bridge.parseInvite(relayInvite)
        assertEquals("https://relay.example.com/r/desk-12345678", relayParsed.endpoint)
        assertEquals(fingerprint, relayParsed.fingerprint)
    }

    @Test
    fun rejectsInvalidInvites() {
        val invalid = listOf(
            invite.replace("100.64", "127.0"),
            invite.replace("8787", "0"),
            invite.replace("8787", "65536"),
            invite.replace("100.64.0.1", "100.64.0.1/x"),
            invite.replace("\"v\":1", "\"v\":1,\"v\":1"),
            invite.replace("\"v\":1", "\"v\":1.0"),
            invite.replace("\"type\":\"codebay.chat.pair\"", "\"type\":\"codebay.chat.pair\",\"extra\":\"x\""),
            invite.replace(code, "x"),
            invite.replace(code, code.dropLast(1) + "="),
            invite + "{}",
            invite + " {}",
            "{\"type\":\"codebay.chat.pair\",\"v\":1,\"endpoint\":\"100.64.0.1:8787\",\"code\":\"$code\",\"x\":\"y\"}",
            invite.replace("\"type\":\"codebay.chat.pair\",", "\"type\":\"codebay.chat.pair\",\"fingerprint\":\"$fingerprint\","),
            relayInvite.replace("\"fingerprint\":\"$fingerprint\"", "\"fingerprint\":\"bad\""),
            relayInvite.replace(",\"fingerprint\":\"$fingerprint\"", ""),
            relayInvite.replace("\"v\":2", "\"v\":1"),
            relayInvite.replace("https://relay.example.com/r/desk-12345678", "100.64.0.1:8787"),
            invite.replace("100.64.0.1:8787", "https://relay.example.com/r/desk-12345678"),
            relayInvite.replace(code, code.dropLast(1) + "="),
        )
        for ((index, value) in invalid.withIndex()) {
            assertThrows("case $index: $value", IllegalArgumentException::class.java) { Bridge.parseInvite(value) }
        }
        assertThrows(IllegalArgumentException::class.java) {
            Bridge.parseInvite(invite + " ".repeat(513))
        }
    }

    @Test
    fun jsonParserIsStrict() {
        assertEquals("a", (Json.parse("""{"k":"a"}""") as JValue.Obj).string("k"))
        assertThrows(Exception::class.java) { Json.parse("""{"k":1,"k":2}""") }
        assertThrows(Exception::class.java) { Json.parse("""{"k":1} trailing""") }
        assertThrows(Exception::class.java) { Json.parse("""[1,]""") }
        assertEquals("""{"a":"x\"y","b":[1,true,null]}""", Json.stringify(
            linkedMapOf("a" to "x\"y", "b" to listOf(1, true, null))
        ))
    }

    @Test
    fun parsesInboxAndMessages() {
        val inbox = ApiParsing.parseInbox(Json.parse("""
            {"self_avatar":"portrait:12","groups":[{"id":"g","name":"Team","avatar":"group:9",
             "members":[{"id":"m","profile_id":"agent1","name":"Dev","handle":"dev","avatar":"portrait:12"}]}],
             "topics":{"g":[{"id":"a","is_main":true}]},
             "previews":{"a":{"id":1,"text":"hello","created_at":10}}}
        """.trimIndent()))
        assertEquals("portrait:12", inbox.selfAvatar)
        assertEquals("Team", inbox.groups.single().name)
        assertEquals("a", inbox.topics.getValue("g").single().id)
        assertEquals("hello", inbox.previews.getValue("a").text)

        val page = ApiParsing.parseMessagePage(Json.parse("""
            {"split":true,"has_more":true,"next_part":"next",
             "messages":[{"id":3,"kind":"member","sender":"Other","sender_id":"m","text":"x","tool_names":["read"]}]}
        """.trimIndent()))
        assertTrue(page.split)
        assertTrue(page.hasMore)
        assertEquals("next", page.nextPart)
        assertEquals(listOf("read"), page.messages.single().toolNames)
    }

    @Test
    fun markdownMatchesRestrictedRendererFeatures() {
        val source = """
            - **分支**：`feature/demo`
            - **状态**：完成

            ```js
            @dev
            ```

            <img src=x>

            |A|B|
            |-|-|
            |1|2|
        """.trimIndent()
        val blocks = Markdown.parse(source)
        val list = blocks[0] as MdBlock.ListBlock
        assertEquals(2, list.items.size)
        val bold = list.items[0].first() as MdBlock.Paragraph
        assertTrue(bold.inline[0] is MdInline.Bold)
        assertTrue(bold.inline.any { it is MdInline.Code && it.value == "feature/demo" })
        val code = blocks[1] as MdBlock.CodeBlock
        assertEquals("js", code.language)
        assertEquals("@dev", code.text)
        val raw = blocks[2] as MdBlock.Paragraph
        assertEquals("<img src=x>", (raw.inline.single() as MdInline.Text).value)
        val table = blocks[3] as MdBlock.Table
        assertEquals(2, table.headers.size)
        assertEquals(1, table.rows.size)
        val plain = Markdown.parse("hello @dev, hi").single() as MdBlock.Paragraph
        assertTrue(plain.inline.any { it is MdInline.Text && it.mention && it.value == "@dev" })
        val link = Markdown.parse("[label](https://example.invalid)").single() as MdBlock.Paragraph
        assertTrue(link.inline.single() is MdInline.Link)
    }

    @Test
    fun avatarHelpersMatchDesktopRules() {
        assertEquals(0xe40c292cu, AvatarLogic.hash("a"))
        assertEquals(null, AvatarLogic.portraitOrdinal("portrait:0"))
        assertEquals(15, AvatarLogic.portraitOrdinal("portrait:16"))
        assertEquals("abc=", AvatarLogic.photoBase64("photo:abc="))
        assertNull(AvatarLogic.photoBase64("photo:abc!/"))
        assertEquals("claudecode", AvatarLogic.agentIconName("custom:claude"))
        assertEquals("antigravity", AvatarLogic.agentIconName("agy"))
        assertEquals(4, AvatarLogic.groupPresetIndex("group:5"))
        assertNotNull(AvatarLogic.groupTextSpec("text:solid:3"))
        assertFalse(AvatarLogic.groupTextSpec("text:solid:9") != null)
        assertEquals("第一" to "二三", AvatarLogic.groupLabel("第一二三四"))
        assertEquals("🐱组" to "开发", AvatarLogic.groupLabel("#🐱组 开发"))
        for ((kind, icon) in mapOf("general" to "channels", "unknown" to "channels", "investigate" to "search", "feature" to "sparkles", "bug" to "bug")) {
            assertEquals(icon, ChatFormat.topicKind(kind, "Example").icon)
        }
        assertEquals("clock", ChatFormat.topicKind("general", "[定时] Example").icon)
    }

    @Test
    fun pairResponseIsStrict() {
        val token = "a".repeat(64)
        assertEquals(token, Bridge.parsePairResponse(Json.parse("""{"token":"$token"}""")))
        val invalid = listOf(
            """{"token":"${token.dropLast(1)}A"}""",
            """{"token":"${token.uppercase()}"}""",
            """{"token":"$token","x":"y"}""",
            """{"x":"$token"}""",
            """["$token"]""",
            """{"token":"$token","token":"$token"}""",
        )
        for (body in invalid) {
            assertThrows(Exception::class.java) {
                Bridge.parsePairResponse(Json.parse(body))
            }
        }
    }

    @Test
    fun restoreValidatesEndpointAndToken() {
        val token = "a".repeat(64)
        val fp = "b".repeat(64)
        assertEquals("100.64.0.1:8787", Bridge.restore("100.64.0.1:8787", token).address)
        assertEquals("192.168.1.20:8788", Bridge.restore("192.168.1.20:8788", token, fp).address)
        assertEquals("desktop.local:8788", Bridge.restore("desktop.local:8788", token, fp).address)
        assertEquals(
            "https://relay.example.com/r/desk-12345678",
            Bridge.restore("https://relay.example.com/r/desk-12345678", token, fp).address,
        )
        assertEquals("100.64.0.1:8787", Bridge.restore("100.64.0.1:8787", token, null).address)
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("127.0.0.1:8787", token) }
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("100.64.0.1:0", token) }
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("100.64.0.1:8787", token.dropLast(1) + "A") }
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("100.64.0.1:8787", "") }
        // LAN sessions must carry a valid certificate fingerprint and never downgrade to plaintext.
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("192.168.1.20:8788", token) }
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("desktop.local:8788", token) }
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("192.168.1.20:8788", token, "bad") }
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("192.168.1.20:8788", token, fp.uppercase()) }
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("100.64.0.1:8787", token, fp) }
        // Relay sessions must pin the desktop certificate fingerprint too.
        assertThrows(IllegalArgumentException::class.java) {
            Bridge.restore("https://relay.example.com/r/desk-12345678", token)
        }
        assertThrows(IllegalArgumentException::class.java) {
            Bridge.restore("https://relay.example.com/r/desk-12345678", token, null)
        }
        assertThrows(IllegalArgumentException::class.java) {
            Bridge.restore("https://relay.example.com/r/desk-12345678", token, "bad")
        }
        assertTrue(Bridge.requiresFingerprint("https://relay.example.com/r/desk-12345678"))
        assertTrue(Bridge.isRelayEndpoint("https://relay.example.com/r/desk-12345678"))
        assertFalse(Bridge.isRelayEndpoint("100.64.0.1:8787"))
    }

    @Test
    fun repositoryFallsBackAndValidatesPagination() = runBlocking {
        val calls = mutableListOf<String>()
        val repo = ChatRepository { action, args ->
            calls.add(action)
            when (action) {
                "inbox" -> throw HttpFailure(404)
                "groups" -> Json.parse("""{"groups":[{"id":"g","name":"G","members":[]},{"id":"d","kind":"dm","members":[]}]}""")
                "topics" -> {
                    val group = args["group_id"]
                    if (group == "g") Json.parse("""{"topics":[{"id":"a","is_main":true}]}""")
                    else Json.parse("""{"topics":[{"id":"m","is_main":true}]}""")
                }
                "messages" -> {
                    val part = args["part"] as? String
                    val before = (args["before"] as? Number)?.toLong() ?: 0L
                    when {
                        part == "p1" -> Json.parse("""{"id":5,"text":"b","next_part":"p2"}""")
                        part == "p2" -> Json.parse("""{"id":5,"text":"c"}""")
                        before == 0L -> Json.parse("""{"split":true,"has_more":true,"next_part":"p1","messages":[{"id":5,"text":"a"}]}""")
                        before == 5L -> Json.parse("""{"has_more":true,"messages":[{"id":4,"text":"two"}]}""")
                        before == 4L -> Json.parse("""{"messages":[{"id":3,"text":"one"},{"id":4,"text":"bad-cursor"}]}""")
                        else -> error("unexpected before $before")
                    }
                }
                else -> error("unexpected $action")
            }
        }
        val inbox = repo.loadChannels()
        assertEquals(listOf("g", "d"), inbox.groups.map { it.id })
        assertEquals("m", inbox.topics.getValue("d").single().id)
        assertEquals(listOf("inbox", "groups", "topics", "topics"), calls.take(4))

        val route = Route("g", "a")
        val page = repo.fetchPage(route, 0L) { true }
        assertNotNull(page)
        assertEquals(listOf(5L), page!!.messages.map { it.id })
        assertEquals("abc", page.messages.last().text)
        assertTrue(page.hasMore)
        assertEquals(listOf(4L), repo.fetchPage(route, 5L) { true }!!.messages.map { it.id })
        var failed = false
        runBlocking {
            try {
                repo.fetchPage(route, 4L) { true }
            } catch (_: com.codebay.chat.core.ApiException) {
                failed = true
            }
        }
        assertTrue(failed)
    }

    @Test
    fun modelDisplayUnwrapsJsonQuotesAndArrays() {
        assertEquals("xiaoduo/deepseek-v4.1-flash", ChatFormat.modelDisplay("\"xiaoduo/deepseek-v4.1-flash\""))
        assertEquals("deepseek-official / deepseek-v4.1-flash", ChatFormat.modelDisplay("[\"deepseek-official\",\"deepseek-v4.1-flash\"]"))
        assertEquals("deepseek-official / deepseek-v4.1-flash", ChatFormat.modelDisplay("\"[\\\"deepseek-official\\\",\\\"deepseek-v4.1-flash\\\"]\""))
        assertEquals("gpt-6.3-astra", ChatFormat.modelDisplay("gpt-6.3-astra"))
        assertEquals("", ChatFormat.modelDisplay(""))
    }

    @Test
    fun richMessageAndTopicParsing() {
        val inbox = ApiParsing.parseInbox(Json.parse("""
            {"groups":[{"id":"g","name":"Team","avatar":"group:9",
             "members":[{"id":"m","profile_id":"agent1","name":"Mac1","handle":"local-02","avatar":"portrait:12","model":"\"[\\\"deepseek-official\\\",\\\"deepseek-v4.1-flash\\\"]\""}]}],
             "topics":{"g":[{"id":"a","title":"需求A","kind":"feature","status":"open","is_main":true,"updated_at":1700000000000}]}}
        """.trimIndent()))
        assertEquals("deepseek-official / deepseek-v4.1-flash", inbox.groups.single().members.single().model)
        assertEquals("feature", inbox.topics.getValue("g").single().kind)
        assertEquals(1700000000000L, inbox.topics.getValue("g").single().updatedAt)

        val page = ApiParsing.parseMessagePage(Json.parse("""
            {"has_more":false,"messages":[{
              "id":9,"kind":"member","sender":"Mac1","sender_id":"m","text":"done","status":"done",
              "duration_ms":8700,"trigger_id":8,"mentions":["local-02"],"hop":2,
              "work_action":"member_assign","dispatch_mode":"assign_review",
              "tools":[{"name":"bash","kind":"execute","status":"completed","command":"ls -la","output":"a\nb","started_ms":10,"ended_ms":90,"saved_tokens":120,"phase_idx":1,"phase":"检查"}],
              "images":[{"mime_type":"image/png","data":"aGk="}],
              "context":{"used":1200,"size":8000,"managed":true,"proxy_input":1300,"proxy_output":50,"compact":"compacted","after_used":300,"after_size":8000,"builtin_health":"observe","builtin_reason":"unsupported_request","proxy_usage":"measured","folded_items":2,"saved_tokens":42,"storage_bytes":2048}
            }]}
        """.trimIndent()))
        val message = page.messages.single()
        assertEquals(8700L, message.durationMs)
        assertEquals(8L, message.triggerId)
        assertEquals(listOf("local-02"), message.mentions)
        assertEquals(2, message.hop)
        assertEquals("member_assign", message.workAction)
        assertEquals("assign_review", message.dispatchMode)
        val tool = message.tools.single()
        assertEquals("bash", tool.name)
        assertEquals("ls -la", tool.command)
        assertEquals("a\nb", tool.output)
        assertEquals(80L, tool.endedMs - tool.startedMs)
        assertEquals(120L, tool.savedTokens)
        assertEquals("检查", tool.phase)
        assertEquals("image/png", message.images.single().mimeType)
        assertEquals(1200L, message.context?.used)
        assertEquals(8000L, message.context?.size)
        assertEquals("compacted", message.context?.compact)
        assertEquals("observe", message.context?.builtinHealth)
        assertEquals("unsupported_request", message.context?.builtinReason)
        assertEquals("measured", message.context?.proxyUsage)
        assertEquals(2L, message.context?.foldedItems)
        assertEquals(42L, message.context?.savedTokens)
        assertEquals(2048L, message.context?.storageBytes)
        assertEquals(false, ChatFormat.contextWarning(message.context!!))
        assertTrue(ChatFormat.contextDetails(message.context!!).contains(Loc.t("本次请求格式不支持改写。", "This request format does not support rewriting.")))
        val fallback = message.context!!.copy(proxyUsage = "missing_sample", proxyInput = 0L, proxyOutput = 0L)
        assertEquals(1200L, ChatFormat.contextUsed(fallback))
        assertEquals(Loc.t("客户端 ", "Client "), ChatFormat.contextSource(fallback))
        assertTrue(ChatFormat.contextDetails(fallback).contains(Loc.t("请求未返回可识别的用量。", "Request returned no recognizable usage.")))
        assertEquals("bash", message.toolNames.single())
        assertEquals(16, ChatFormat.contextPercent(message.context!!))
        assertEquals("8.7s", ChatFormat.duration(8700))
        assertEquals("1.2k", ChatFormat.tokenCount(1200))
        assertEquals("sparkles", ChatFormat.topicKind("feature", "需求").icon)
        assertEquals("bug", ChatFormat.topicKind("bug", "Bug").icon)
        assertEquals("clock", ChatFormat.topicKind("general", "[定时] 巡检").icon)
    }

    @Test
    fun mentionLogicUsesLabelsHandlesAndBoundaries() {
        val mac = MemberView(key = "g|m1", id = "m1", name = "Mac1", handle = "local-02", group = "g")
        val dev = MemberView(key = "g|m2", id = "m2", name = "开发", handle = "dev", group = "g")
        val members = listOf(mac, dev)
        assertEquals("@Mac1", MentionLogic.tokenFor(mac, members))
        assertEquals("@开发", MentionLogic.tokenFor(dev, members))
        val inserted = MentionLogic.insert("", mac, members)
        assertEquals("@Mac1 ", inserted)
        assertTrue(MentionLogic.isMentioned(inserted, mac, members))
        assertTrue(MentionLogic.isMentioned("@local-02 你好", mac, members))
        assertTrue(MentionLogic.isMentioned("请@Mac1图标", mac, members))
        assertFalse(MentionLogic.isMentioned("a@Mac1", mac, members))
        assertFalse(MentionLogic.isMentioned("@Mac10", mac, members))
        assertEquals("帮我", MentionLogic.remove("@Mac1 帮我", mac.key, members))
        assertEquals("hi @开发 ", MentionLogic.toggle("hi", dev, members))
        assertEquals("hi ", MentionLogic.toggle("hi @开发 ", dev, members))
    }

    @Test
    fun repositorySendIncludesImagesAndQuote() = runBlocking {
        var sentArgs: Map<String, Any?>? = null
        val repo = ChatRepository { action, args ->
            assertEquals("send", action)
            sentArgs = args
            Json.parse("""{"ok":true}""")
        }
        val image = DraftImage("image", "image/png", "aGk=")
        repo.send(Route("g", "t"), "hello", listOf(image), 12L)
        val args = sentArgs!!
        assertEquals("g", args["group_id"])
        assertEquals("t", args["topic_id"])
        assertEquals("hello", args["text"])
        assertEquals(12L, args["reply_to"])
        @Suppress("UNCHECKED_CAST")
        val images = args["images"] as List<Map<String, String>>
        assertEquals("image/png", images.single()["mime_type"])
        assertEquals("aGk=", images.single()["data"])
    }
}
