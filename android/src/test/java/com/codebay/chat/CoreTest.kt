package com.codebay.chat

import com.codebay.chat.core.ApiParsing
import com.codebay.chat.core.AvatarLogic
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatFormat
import com.codebay.chat.core.ChatRepository
import com.codebay.chat.core.DraftImage
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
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
        assertEquals("第一" to "二三四", AvatarLogic.groupLabel("第一二三四"))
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
        assertEquals(listOf(4L, 5L), page!!.messages.map { it.id })
        assertEquals("abc", page.messages.last().text)
        assertTrue(page.hasMore)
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
              "context":{"used":1200,"size":8000,"managed":true,"proxy_input":1300,"proxy_output":50,"compact":"compacted","after_used":300,"after_size":8000}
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
