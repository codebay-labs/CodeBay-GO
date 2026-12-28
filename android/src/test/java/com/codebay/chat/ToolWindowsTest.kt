package com.codebay.chat

import com.codebay.chat.core.ApiException
import com.codebay.chat.core.ApiParsing
import com.codebay.chat.core.ChatRepository
import com.codebay.chat.core.Json
import com.codebay.chat.core.MessageDto
import com.codebay.chat.core.Route
import com.codebay.chat.core.ToolDto
import com.codebay.chat.core.ToolWindows
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Test

class ToolWindowsTest {
    private fun toolJson(count: Int, start: Int, total: Int? = null, status: String = "completed"): String {
        val tools = (start until start + count).joinToString(",") { seq ->
            """{"name":"tool-$seq","kind":"execute","status":"$status","started_ms":${seq * 10},"ended_ms":${seq * 10 + 5}}"""
        }
        val declared = if (total != null) ""","tool_count":$total""" else ""
        return """{"id":42,"kind":"member","sender":"Dev","text":"working","status":"running","tools":[$tools]$declared}"""
    }

    private fun parseMessage(body: String): MessageDto =
        ApiParsing.parseMessagePage(Json.parse("""{"messages":[$body]}""")).messages.single()

    @Test
    fun legacyMessageWithoutToolCountUsesLoadedTools() {
        val message = parseMessage(toolJson(20, 0))
        assertEquals(20, message.toolCount)
        assertEquals((0 until 20).toList(), message.tools.map { it.seq })
        assertEquals("tool-19", message.tools.last().name)
        val namesOnly = parseMessage("""{"id":1,"text":"x","tool_names":["read","bash"]}""")
        assertEquals(2, namesOnly.toolCount)
        assertEquals(listOf(0, 1), namesOnly.tools.map { it.seq })
    }

    @Test
    fun newMessageCarriesRealTotalAndNewestWindow() {
        val m20 = parseMessage(toolJson(20, 0, 20))
        assertEquals(20, m20.toolCount)
        assertEquals(0, m20.tools.first().seq)
        val m21 = parseMessage(toolJson(20, 1, 21))
        assertEquals(21, m21.toolCount)
        assertEquals((1..20).toList(), m21.tools.map { it.seq })
        val m300 = parseMessage(toolJson(20, 280, 300))
        assertEquals(300, m300.toolCount)
        assertEquals((280..299).toList(), m300.tools.map { it.seq })
        assertEquals("tool-299", m300.tools.last().name)
        assertEquals(2990L, m300.tools.last().startedMs)
    }

    @Test
    fun parsesOlderToolPage() {
        val page = ApiParsing.parseMessageTools(Json.parse("""
            {"tools":[{"name":"a"},{"name":"b"}],"total":300,"start":260,"has_more":true}
        """.trimIndent()))
        assertEquals(300, page.total)
        assertEquals(260, page.start)
        assertTrue(page.hasMore)
        assertEquals(listOf(260, 261), page.tools.map { it.seq })
        assertEquals(listOf("a", "b"), page.tools.map { it.name })
    }

    @Test
    fun reconcileKeepsTotalAcrossStreamingAndSlidingWindow() {
        val first = parseMessage(toolJson(20, 0, 20))
        val second = parseMessage(toolJson(20, 1, 21))
        val merged21 = ToolWindows.reconcile(first, second)
        assertEquals(21, merged21.toolCount)
        // The previous window item stays loaded so local history only grows.
        assertEquals(21, merged21.tools.size)
        assertEquals((0..20).toList(), merged21.tools.map { it.seq })
        assertEquals(listOf("tool-0", "tool-20"), listOf(merged21.tools.first().name, merged21.tools.last().name))
        assertEquals(21, merged21.toolNames.size)

        // Same-length window sliding 280..299 -> 281..300 keeps the evicted item as
        // loaded history and gives new entries their absolute sequence numbers.
        val w300 = parseMessage(toolJson(20, 280, 300))
        val w301 = parseMessage(toolJson(20, 281, 301, status = "running"))
        val slid = ToolWindows.reconcile(w300, w301)
        assertEquals(301, slid.toolCount)
        assertEquals((280..300).toList(), slid.tools.map { it.seq })
        assertEquals("tool-280", slid.tools.first().name)
        assertEquals("running", slid.tools.last().status)
        assertEquals(300, slid.tools.last().seq)
    }

    @Test
    fun reconcilePreservesLoadedOlderHistoryAndCount() {
        val current = MessageDto(
            id = 42,
            tools = (260..299).map { ToolDto(name = "tool-$it", seq = it) },
            toolCount = 300,
        )
        val incoming = parseMessage(toolJson(20, 280, 300))
        val merged = ToolWindows.reconcile(current, incoming)
        assertEquals(300, merged.toolCount)
        assertEquals(40, merged.tools.size)
        assertEquals((260..299).toList(), merged.tools.map { it.seq })

        // Older page load merges by absolute sequence and keeps newer entries.
        val older = (240..279).map { ToolDto(name = "old-$it", seq = it) }
        val combined = ToolWindows.mergeOlder(merged.tools, older)
        assertEquals((240..299).toList(), combined.map { it.seq })
        assertEquals("old-240", combined.first().name)
        assertEquals("tool-279", combined.first { it.seq == 279 }.name)
        assertEquals(240, combined.first().seq)

        // Empty incoming tools keeps the locally loaded history and total.
        val empty = ToolWindows.reconcile(merged, MessageDto(id = 42, text = "status only", toolCount = 300))
        assertEquals(300, empty.toolCount)
        assertEquals(40, empty.tools.size)
    }

    @Test
    fun repositoryFetchToolsSendsCursorAndValidatesResponse() = runBlocking {
        val calls = mutableListOf<Map<String, Any?>>()
        val repo = ChatRepository { action, args ->
            assertEquals("tools", action)
            calls.add(args)
            Json.parse("""{"tools":[{"name":"a"}],"total":300,"start":260,"has_more":true}""")
        }
        val route = Route("g", "t")
        val page = repo.fetchTools(route, 42L, 280) { true }
        assertNotNull(page)
        assertEquals(260, page!!.start)
        assertEquals(listOf(260), page.tools.map { it.seq })
        assertEquals("g", calls.single()["group_id"])
        assertEquals("t", calls.single()["topic_id"])
        assertEquals(42L, calls.single()["message_id"])
        assertEquals(280, calls.single()["before"])

        // A non-advancing cursor must be rejected.
        val stuck = ChatRepository { _, _ ->
            Json.parse("""{"tools":[{"name":"a"}],"total":300,"start":280,"has_more":true}""")
        }
        var failed = false
        try {
            stuck.fetchTools(route, 42L, 280) { true }
        } catch (_: ApiException) {
            failed = true
        }
        assertTrue(failed)

        // Pages whose declared total contradicts start+size are normalized upward.
        val clamped = ApiParsing.parseMessageTools(Json.parse("""{"tools":[{"name":"a"}],"total":10,"start":20,"has_more":false}"""))
        assertEquals(21, clamped.total)
        assertEquals(20, clamped.tools.single().seq)
        assertFalse(repo.fetchTools(route, 42L, 0) { false } != null)
    }
}
