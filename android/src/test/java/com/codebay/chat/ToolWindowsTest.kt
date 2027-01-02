package com.codebay.chat

import com.codebay.chat.core.ApiException
import com.codebay.chat.core.ApiParsing
import com.codebay.chat.core.ChatRepository
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.MessageDto
import com.codebay.chat.core.Route
import com.codebay.chat.core.ToolDto
import com.codebay.chat.core.ToolWindows
import com.codebay.chat.core.TurnPresentation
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
    fun legacyProgressUsesPublicPhaseButNeverCommandAndFinalIgnoresProgress() {
        val legacy = parseMessage("""{"id":42,"status":"running","text":"","tools":[
            {"name":"tool","phase":"Public phase one","phase_idx":1,"command":"PRIVATE_COMMAND"},
            {"name":"tool2","phase":"Public phase two","phase_idx":2,"output":"RAW_OUTPUT"},
            {"name":"question","kind":"channel_question","status":"pending"},
            {"name":"failed","status":"failed"}
        ]}""")
        assertEquals("Public phase two", TurnPresentation.visibleText(legacy))
        assertEquals(1, TurnPresentation.inputReceipts(legacy).size)
        assertEquals(1, TurnPresentation.failedTools(legacy).size)
        assertEquals("Current reply", TurnPresentation.visibleText(legacy.copy(text="Current reply")))
        assertEquals("Final text", TurnPresentation.visibleText(legacy.copy(status="done", text="Final text", progressText="Old")))
        assertEquals("", TurnPresentation.visibleText(legacy.copy(status="failed", text="", progressText="Old")))
        assertEquals("", TurnPresentation.visibleText(legacy.copy(tools=listOf(ToolDto("raw", command="DO NOT SHOW", output="RAW_OUTPUT")))))
    }

    @Test
    fun independentReceiptsAndFailureCountSurviveNewestWindowWithoutDuplicate() {
        val msg = parseMessage("""{
            "id":42,"status":"done","text":"Final result","tool_count":100,
            "tools":[
              {"name":"same receipt","kind":"channel_permission","status":"allow_once"},
              {"name":"last command","status":"completed"}
            ],
            "input_receipts":[
              {"name":"earlier question","kind":"channel_question","status":"answered","output":"B"},
              {"name":"same receipt","kind":"channel_permission","status":"allow_once"}
            ],
            "input_receipt_count":12,"tool_issue_count":4
        }""")
        assertEquals(listOf("earlier question","same receipt"), TurnPresentation.inputReceipts(msg).map { it.name })
        assertEquals("B", TurnPresentation.inputReceipts(msg).first().output)
        assertEquals(12, TurnPresentation.inputReceiptCount(msg))
        assertEquals(4, TurnPresentation.failedToolCount(msg))
        assertEquals("Final result", TurnPresentation.visibleText(msg))
        // A positive projected failure count still appears with no tool rows;
        // an old daemon continues to use the visible real tools instead.
        val noTools = parseMessage("""{"id":43,"tool_count":40,"input_receipts":[],"input_receipt_count":0,"tool_issue_count":3}""")
        assertTrue(TurnPresentation.inputReceipts(noTools).isEmpty())
        assertEquals(3, TurnPresentation.failedToolCount(noTools))
        val legacy = parseMessage("""{"id":44,"tools":[{"name":"q","kind":"channel_question","status":"answered"},{"name":"failed","status":"error"}]}""")
        assertEquals(1, TurnPresentation.inputReceiptCount(legacy))
        assertEquals(1, TurnPresentation.failedToolCount(legacy))
    }

    @Test
    fun cachedNameWindowIsNotMistakenForLoadedDetails() {
        val cached = parseMessage("""{"id":42,"tool_names":["read","terminal"],"tool_count":2}""")
        assertFalse(cached.toolWindowLoaded)
        assertEquals(0, ToolWindows.nextLoadCursor(cached))
        val page = ApiParsing.parseMessageTools(Json.parse("""{"tools":[{"name":"read","status":"completed"},{"name":"terminal","status":"failed","output":"real detail"}],"total":2,"start":0,"has_more":false}"""))
        val displayed = ToolWindows.applyPage(cached, page, latest=true)
        assertTrue(displayed.toolWindowLoaded)
        assertEquals("real detail", displayed.tools.last().output)
        assertEquals(null, ToolWindows.nextLoadCursor(displayed))
        val metadata = parseMessage("""{"id":42,"tool_count":3}""")
        val refreshed = ToolWindows.reconcile(displayed, metadata)
        assertEquals("real detail", refreshed.tools.last().output)
        assertEquals(0, ToolWindows.nextLoadCursor(refreshed))
    }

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
        // Default streaming keeps only the newest window unless history was loaded.
        assertEquals(20, merged21.tools.size)
        assertEquals((1..20).toList(), merged21.tools.map { it.seq })
        assertEquals(listOf("tool-1", "tool-20"), listOf(merged21.tools.first().name, merged21.tools.last().name))
        assertEquals(20, merged21.toolNames.size)

        // Same-length window sliding 280..299 -> 281..300 stays bounded to 20.
        val w300 = parseMessage(toolJson(20, 280, 300))
        val w301 = parseMessage(toolJson(20, 281, 301, status = "running"))
        val slid = ToolWindows.reconcile(w300, w301)
        assertEquals(301, slid.toolCount)
        assertEquals((281..300).toList(), slid.tools.map { it.seq })
        assertEquals("tool-281", slid.tools.first().name)
        assertEquals("running", slid.tools.last().status)
        assertEquals(300, slid.tools.last().seq)
    }

    @Test
    fun reconcilePreservesLoadedOlderHistoryAndCount() {
        val current = MessageDto(
            id = 42,
            tools = (260..299).map { ToolDto(name = "tool-$it", seq = it) },
            toolCount = 300,
            toolHistory = true,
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
        assertTrue(empty.toolHistory)
    }

    private fun serverPage(before: Int, total: Int, limit: Int = 20): List<ToolDto> {
        var end = before
        if (end <= 0 || end > total) end = total
        val start = maxOf(0, end - limit)
        return (start until end).map { ToolDto(name = "tool-$it", seq = it) }
    }

    private fun loadOlder(message: MessageDto, before: Int, page: List<ToolDto>, pageTotal: Int): MessageDto {
        val merged = ToolWindows.mergeOlder(message.tools, page)
        return message.copy(
            tools = merged,
            toolNames = merged.map { it.name },
            toolCount = maxOf(message.toolCount, pageTotal, merged.size),
            toolHistory = true,
        )
    }

    @Test
    fun streamingRefreshesStayBoundedWithoutLoadedHistory() {
        var message = parseMessage(toolJson(20, 0, 20))
        for (total in 21..320) {
            message = ToolWindows.reconcile(message, parseMessage(toolJson(20, total - 20, total)))
            assertEquals(total, message.toolCount)
            assertEquals(20, message.tools.size)
            assertEquals((total - 20 until total).toList(), message.tools.map { it.seq })
            assertFalse(message.toolHistory)
        }
        assertEquals((320 - 20 until 320).toList(), message.tools.map { it.seq })
    }

    @Test
    fun jumpFrom21To301RecoversAllToolsByPaging() {
        val m20 = parseMessage(toolJson(20, 0, 20))
        val m21 = ToolWindows.reconcile(m20, parseMessage(toolJson(20, 1, 21)))
        assertEquals(21, m21.toolCount)
        val jumped = ToolWindows.reconcile(m21, parseMessage(toolJson(20, 281, 301)))
        assertEquals(301, jumped.toolCount)
        assertEquals(20, jumped.tools.size)
        assertEquals((281..300).toList(), jumped.tools.map { it.seq })
        assertEquals(281, ToolWindows.loadCursor(jumped.tools))

        var loaded = jumped
        var pages = 0
        while (true) {
            val cursor = ToolWindows.loadCursor(loaded.tools)
            if (cursor <= 0 || loaded.tools.size >= loaded.toolCount) break
            loaded = loadOlder(loaded, cursor, serverPage(cursor, loaded.toolCount), loaded.toolCount)
            pages++
            assertTrue(pages < 40)
        }
        assertEquals(301, loaded.toolCount)
        assertEquals((0..300).toList(), loaded.tools.map { it.seq })
        assertEquals(0, ToolWindows.loadCursor(loaded.tools))
        assertTrue(loaded.toolHistory)
    }

    @Test
    fun jumpAfterLoadedHistoryPreservesHistoryAndFillsGap() {
        var history = parseMessage(toolJson(20, 0, 20))
        history = loadOlder(history, 0, serverPage(0, 20), 20)
        assertEquals((0..19).toList(), history.tools.map { it.seq })
        assertTrue(history.toolHistory)

        val jumped = ToolWindows.reconcile(history, parseMessage(toolJson(20, 281, 301)))
        assertEquals(301, jumped.toolCount)
        assertEquals((0..19).toList() + (281..300).toList(), jumped.tools.map { it.seq })
        assertEquals(281, ToolWindows.loadCursor(jumped.tools))

        var loaded = jumped
        var pages = 0
        while (true) {
            val cursor = ToolWindows.loadCursor(loaded.tools)
            if (cursor <= 0 || loaded.tools.size >= loaded.toolCount) break
            loaded = loadOlder(loaded, cursor, serverPage(cursor, loaded.toolCount), loaded.toolCount)
            pages++
            assertTrue(pages < 40)
        }
        assertEquals(301, loaded.toolCount)
        assertEquals((0..300).toList(), loaded.tools.map { it.seq })
    }

    @Test
    fun olderPageReturningAfterWindowSlideRecovers() {
        val current = parseMessage(toolJson(20, 283, 303))
        assertEquals((283..302).toList(), current.tools.map { it.seq })
        // The in-flight page (262..281) was requested before the window slid to
        // 283..302, so seq 282 is missing between page and window.
        val stale = loadOlder(current, 282, serverPage(282, 303), 303)
        assertEquals(40, stale.tools.size)
        assertEquals(283, ToolWindows.loadCursor(stale.tools))

        val next = loadOlder(stale, ToolWindows.loadCursor(stale.tools), serverPage(283, 303), 303)
        assertEquals((262..302).toList(), next.tools.map { it.seq })
        assertEquals(262, ToolWindows.loadCursor(next.tools))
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

    private fun cachedMessageRow(tools: Int, start: Int, total: Int?, withDetails: Boolean): String {
        val toolsJson = (start until start + tools).joinToString(",") { seq ->
            """{"name":"tool-$seq","kind":"execute","status":"completed","started_ms":${seq * 10},"ended_ms":${seq * 10 + 5}}"""
        }
        val names = (start until start + tools).joinToString(",") { seq -> "\"tool-$seq\"" }
        val declared = if (total != null) ""","tool_count":$total""" else ""
        val body = if (withDetails) ""","tools":[$toolsJson]""" else ""
        return """{"id":42,"kind":"member","sender":"Dev","text":"working","status":"running","tool_names":[$names]$declared$body,"images":[{"mime_type":"image/png","data":"abc"}]}"""
    }

    @Test
    fun cachedRowStripsDetailsButKeepsCountAndNameWindow() = runBlocking {
        val row = cachedMessageRow(20, 281, 301, withDetails = true)
        val repo = ChatRepository { action, _ ->
            assertEquals("messages", action)
            Json.parse("""{"messages":[$row],"has_more":false}""")
        }
        val load = repo.fetchPageWithRaw(Route("g", "t"), 0L) { true }
        assertNotNull(load)
        val raw = load!!.rawMessages!!
        assertEquals(1, raw.size)
        val cachedFields = (raw.single() as JValue.Obj).fields.associate { it.first to it.second }
        assertFalse(cachedFields.containsKey("tools"))
        assertFalse(cachedFields.containsKey("images"))
        assertTrue(cachedFields.containsKey("tool_names"))
        assertEquals(301L, (cachedFields["tool_count"] as JValue.Num).raw.toLong())

        // Restored cache keeps the real total and places the name window at 281..300.
        val cached = ApiParsing.parseStoredMessages(Json.parse(Json.stringify(raw))).single()
        assertEquals(301, cached.toolCount)
        assertEquals((281..300).toList(), cached.tools.map { it.seq })
        assertEquals("tool-281", cached.tools.first().name)
        assertEquals("tool-300", cached.tools.last().name)
        assertEquals(0L, cached.tools.last().startedMs)
        assertEquals(281, ToolWindows.loadCursor(cached.tools))
        assertFalse(cached.toolHistory)

        // Old protocol rows without tool_count still start at zero.
        val legacyRow = cachedMessageRow(2, 0, null, withDetails = false)
        val legacy = ApiParsing.parseStoredMessages(Json.parse("[$legacyRow]")).single()
        assertEquals(2, legacy.toolCount)
        assertEquals(listOf(0, 1), legacy.tools.map { it.seq })
    }

    @Test
    fun cacheToPagingToOnlineReplacesPlaceholders() {
        val cached = ApiParsing.parseStoredMessages(
            Json.parse("[${cachedMessageRow(20, 281, 301, withDetails = false)}]"),
        ).single()
        assertEquals(301, cached.toolCount)
        assertEquals((281..300).toList(), cached.tools.map { it.seq })

        // Clicking load history from a cache-restored card advances from 281.
        var loaded = loadOlder(cached, ToolWindows.loadCursor(cached.tools), serverPage(281, 301), 301)
        assertEquals((261..300).toList(), loaded.tools.map { it.seq })
        assertEquals(301, loaded.toolCount)
        assertTrue(loaded.toolHistory)

        // A live refresh replaces the cached placeholders with real details while
        // keeping the older page the user already loaded.
        val live = parseMessage(toolJson(20, 281, 301))
        val merged = ToolWindows.reconcile(loaded, live)
        assertEquals(301, merged.toolCount)
        assertEquals((261..300).toList(), merged.tools.map { it.seq })
        assertEquals(40, merged.tools.size)
        val newest = merged.tools.last()
        assertEquals("tool-300", newest.name)
        assertEquals(3000L, newest.startedMs)
        assertEquals("completed", newest.status)
        assertTrue(merged.toolHistory)

        // Without loaded history the live window replaces the cache placeholders.
        val direct = ToolWindows.reconcile(cached, live)
        assertEquals(301, direct.toolCount)
        assertEquals((281..300).toList(), direct.tools.map { it.seq })
        assertEquals(3000L, direct.tools.last().startedMs)
    }
}
