package com.codebay.chat

import com.codebay.chat.core.ApiParsing
import com.codebay.chat.core.AvatarLogic
import com.codebay.chat.core.ChatRepository
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.Markdown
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
    private val invite = """{"type":"codebay.chat.pair","v":1,"endpoint":"100.64.0.1:8787","code":"$code"}"""

    @Test
    fun parsesStrictInvite() {
        val parsed = Bridge.parseInvite(invite)
        assertEquals("100.64.0.1:8787", parsed.endpoint)
        assertEquals(code, parsed.code)
        assertEquals(43, code.length)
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
        )
        for (value in invalid) {
            assertThrows(value, IllegalArgumentException::class.java) { Bridge.parseInvite(value) }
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
        assertEquals("100.64.0.1:8787", Bridge.restore("100.64.0.1:8787", token).address)
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("127.0.0.1:8787", token) }
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("100.64.0.1:0", token) }
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("100.64.0.1:8787", token.dropLast(1) + "A") }
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("100.64.0.1:8787", "") }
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
}
