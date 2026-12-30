package com.codebay.chat

import android.content.SharedPreferences
import com.codebay.chat.core.ApiParsing
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatRepository
import com.codebay.chat.core.ChatTransport
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.LinkParser
import com.codebay.chat.core.LinkTarget
import com.codebay.chat.core.Loc
import com.codebay.chat.core.Markdown
import com.codebay.chat.core.MdBlock
import com.codebay.chat.core.MdInline
import com.codebay.chat.core.MemberView
import com.codebay.chat.core.PairingOperations
import com.codebay.chat.core.Route
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.Screen
import com.codebay.chat.core.SessionStore
import com.codebay.chat.core.UpdateHttpClient
import com.codebay.chat.core.UpdateResponse
import java.io.File
import java.io.IOException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.setMain
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class LinkPreviewTest {
    private val token = "a".repeat(64)
    private val fingerprint = "b".repeat(64)
    private val endpoint = "https://relay.example.com/r/device-12345678"
    private val dispatcher = UnconfinedTestDispatcher()

    @Before
    fun setUp() {
        Dispatchers.setMain(dispatcher)
    }

    @After
    fun tearDown() {
        Dispatchers.resetMain()
    }

    private fun settle() {
        dispatcher.scheduler.runCurrent()
    }

    @Test
    fun linkParserHandlesFilesUrlsMentionsAndMessageRefs() {
        assertEquals(
            LinkTarget.File("backend/api/handler.go", 42, 0),
            LinkParser.parseTarget("backend/api/handler.go:42"),
        )
        assertEquals(
            LinkTarget.File("internal/app/foo.go", 10, 25),
            LinkParser.parseTarget("internal/app/foo.go#L10-L25"),
        )
        assertEquals(
            LinkTarget.File("/workspace/demo/main.go", 7, 0),
            LinkParser.parseTarget("codebay-file:///workspace/demo/main.go#L7"),
        )
        assertEquals(
            LinkTarget.File("/workspace/demo/main.go", 3, 0),
            LinkParser.parseTarget("file:///workspace/demo/main.go#L3"),
        )
        assertEquals(LinkTarget.Url("https://example.com/a?b=1"), LinkParser.parseTarget("https://example.com/a?b=1"))
        assertEquals(LinkTarget.Url("mailto:dev@example.com"), LinkParser.parseTarget("mailto:dev@example.com"))
        assertEquals(LinkTarget.Mention("dev"), LinkParser.parseTarget("@dev"))
        assertEquals(LinkTarget.MessageRef(123L), LinkParser.parseTarget("#123"))
        assertNull(LinkParser.parseTarget("not a link"))
        assertNull(LinkParser.parseTarget("#0"))
        assertNull(LinkParser.parseTarget("javascript:alert(1)"))
        assertNull(LinkParser.parseInlinePath("git status"))
        assertNull(LinkParser.parseInlinePath("https://example.com/a.go"))
        assertEquals(
            LinkTarget.File("backend/api/handler.go", 42, 50),
            LinkParser.parseInlinePath("`backend/api/handler.go#L42-L50`".trim('`')),
        )
        assertNotNull(LinkParser.parseInlinePath("README.md"))
        assertEquals("backend/api/other.go", LinkParser.resolveRelative("backend/api/handler.go", "./other.go"))
        assertEquals("internal/app/foo.go", LinkParser.resolveRelative("backend/api/handler.go", "../../internal/app/foo.go"))
        assertEquals("backend/api/handler.go", LinkParser.resolveRelative("backend/api/handler.go", "/backend/api/handler.go"))
        assertEquals(listOf(31L, 32L), LinkParser.messageRefs("see #31 and #32").map { it.second })
        assertTrue(LinkParser.messageRefs("https://example.com/#99 and a#12").isEmpty())
    }

    @Test
    fun markdownLinkKeepsUrlAndInlinePathStaysCode() {
        val paragraph = Markdown.parse("[go](backend/api/handler.go#L10-L25)").single() as MdBlock.Paragraph
        val link = paragraph.inline.single() as MdInline.Link
        assertEquals("backend/api/handler.go#L10-L25", link.url)
        assertEquals("go", (link.children.single() as MdInline.Text).value)

        val code = Markdown.parse("`internal/app/foo.go#L10-L25`").single() as MdBlock.Paragraph
        val span = code.inline.single() as MdInline.Code
        val target = LinkParser.parseInlinePath(span.value)
        assertNotNull(target)
        assertEquals("internal/app/foo.go", target!!.path)
        assertEquals(10, target.line)
        assertEquals(25, target.endLine)
    }

    @Test
    fun memberEnabledFlagDefaultsTrueAndKeepsExplicitFalse() {
        val inbox = ApiParsing.parseInbox(
            Json.parse(
                """
                {"groups":[{"id":"g","name":"Team","members":[
                  {"id":"m1","name":"On","handle":"on","enabled":true},
                  {"id":"m2","name":"Off","handle":"off","enabled":false},
                  {"id":"m3","name":"Legacy","handle":"legacy"}
                ]}]}
                """.trimIndent(),
            ),
        )
        val members = inbox.groups.single().members
        assertTrue(members[0].enabled)
        assertFalse(members[1].enabled)
        assertTrue(members[2].enabled)
    }

    @Test
    fun filePreviewParsingAndRepositoryArguments() = kotlinx.coroutines.runBlocking {
        var seen: Map<String, Any?>? = null
        val repo = ChatRepository { action, args ->
            assertEquals("file_preview", action)
            seen = args
            Json.parse(
                """
                {"path":"backend/api/handler.go","name":"handler.go","remote":"dev-box",
                 "kind":"text","mime_type":"text/plain; charset=utf-8","bytes":120,"mod_time":1700000000000,
                 "text":"line one\nline two","start_line":10,"end_line":12,"total_lines":40,
                 "target_line":11,"target_end_line":11,"truncated":true,"has_more":true,"next_offset":13}
                """.trimIndent(),
            )
        }
        val dto = repo.fetchFilePreview("g1", "t2", 9L, "backend/api/handler.go", 11, 11, 13)
        val args = seen!!
        assertEquals("g1", args["group_id"])
        assertEquals("t2", args["topic_id"])
        assertEquals(9L, args["message_id"])
        assertEquals("backend/api/handler.go", args["path"])
        assertEquals(11, args["line"])
        assertEquals(11, args["end_line"])
        assertEquals(13, args["offset"])
        assertEquals("handler.go", dto.name)
        assertEquals("dev-box", dto.remote)
        assertEquals("text", dto.kind)
        assertEquals("line one\nline two", dto.text)
        assertEquals(10, dto.startLine)
        assertEquals(12, dto.endLine)
        assertEquals(40, dto.totalLines)
        assertEquals(11, dto.targetLine)
        assertTrue(dto.truncated)
        assertTrue(dto.hasMore)
        assertEquals(13, dto.nextOffset)
        assertEquals(1700000000000L, dto.modTime)
    }

    @Test
    fun bridgeRejectsInvalidFilePreviewPayloads() {
        val bridge = Bridge.restore(endpoint, token, fingerprint)
        assertThrows(IllegalArgumentException::class.java) {
            bridge.call("file_preview", linkedMapOf("group_id" to "g1", "message_id" to 0L, "path" to "a.go"))
        }
        assertThrows(IllegalArgumentException::class.java) {
            bridge.call("file_preview", linkedMapOf("group_id" to "g1", "message_id" to 3L, "path" to ""))
        }
        assertThrows(IllegalArgumentException::class.java) {
            bridge.call(
                "file_preview",
                linkedMapOf("group_id" to "g1", "message_id" to 3L, "path" to "a.go", "line" to 20, "end_line" to 10),
            )
        }
        assertThrows(IllegalArgumentException::class.java) {
            bridge.call("file_preview", linkedMapOf("group_id" to "g1", "message_id" to 3L, "path" to "a\u0000.go"))
        }
    }

    private class PreviewTransport(
        private val inbox: String,
        private val onCall: (String, Map<String, Any?>) -> Unit = { _, _ -> },
        private val failMore: Boolean = false,
        private val slowGate: CompletableDeferred<JValue>? = null,
    ) : ChatTransport {
        val actions = mutableListOf<Pair<String, Map<String, Any?>>>()

        override suspend fun call(bridge: Bridge, action: String, args: Map<String, Any?>): JValue {
            actions += action to args.toMap()
            onCall(action, args)
            return when (action) {
                "inbox" -> Json.parse(inbox)
                "messages" -> Json.parse("""{"messages":[]}""")
                "file_preview" -> {
                    if (args["path"] == "slow.go" && slowGate != null) return slowGate.await()
                    val offset = args["offset"] as? Int ?: 0
                    if (offset > 0 && failMore) throw HttpFailure(500)
                    if (offset > 0) {
                        Json.parse(
                            """{"path":"backend/api/handler.go","name":"handler.go","kind":"text",
                               "bytes":200,"mod_time":1700000000000,"text":"line five",
                               "start_line":5,"end_line":5,"total_lines":5,"target_line":2,"target_end_line":2,
                               "truncated":false,"has_more":false,"next_offset":0}""",
                        )
                    } else {
                        Json.parse(
                            """{"path":"backend/api/handler.go","name":"handler.go","remote":"dev-box",
                               "kind":"text","bytes":120,"mod_time":1700000000000,"text":"line one\nline two\nline three",
                               "start_line":2,"end_line":4,"total_lines":5,"target_line":2,"target_end_line":2,
                               "truncated":true,"has_more":true,"next_offset":5}""",
                        )
                    }
                }
                else -> Json.parse("""{"ok":true}""")
            }
        }
    }

    private val inboxJson = """
        {
          "groups": [
            {"id":"g1","kind":"group","name":"Alpha","created_at":500,"updated_at":500,
             "members":[
               {"id":"m1","name":"On","handle":"on","remote":"dev-box","enabled":true},
               {"id":"m2","name":"Off","handle":"off","remote":"","enabled":false}
             ]},
            {"id":"g2","kind":"group","name":"Dormant","created_at":400,"updated_at":400,
             "members":[{"id":"m3","name":"Gone","handle":"gone","enabled":false}]}
          ],
          "topics": {
            "g1": [{"id":"t0","title":"Main","is_main":true,"status":"open"}],
            "g2": [{"id":"t20","title":"Main","is_main":true,"status":"open"}]
          }
        }
    """.trimIndent()

    private fun vm(transport: ChatTransport): ChatViewModel {
        val vm = ChatViewModel(
            MemoryPrefs(),
            FakeSessions(SavedSession(endpoint, token, fingerprint)),
            null,
            null,
            null,
            null,
            FakeUpdateHttp,
            transport,
            NoPairing,
            { block -> block() },
            dispatcher,
            null,
        )
        settle()
        return vm
    }

    @Test
    fun viewModelFiltersDisabledMembersAndLoadsPreview() {
        val transport = PreviewTransport(inboxJson)
        val vm = vm(transport)
        assertTrue(vm.state.inboxLoaded)
        val on = vm.state.members.values.first { it.handle == "on" }
        val off = vm.state.members.values.first { it.handle == "off" }
        assertTrue(on.enabled)
        assertFalse(off.enabled)

        vm.openGroup("g1")
        settle()
        assertEquals(Screen.Group, vm.state.screen)
        assertEquals("group:g1", vm.state.routes.keys.first { it == "group:g1" })
        assertEquals("t0", vm.state.routes.getValue("group:g1").topicId)

        vm.openFilePreview("backend/api/handler.go", 2, 2, 3L)
        settle()
        assertEquals(Screen.FilePreview, vm.state.screen)
        val preview = vm.state.preview
        assertFalse(preview.loading)
        assertEquals("g1", preview.channelId)
        assertEquals("t0", preview.topicId)
        assertEquals(3L, preview.messageId)
        assertEquals("backend/api/handler.go", preview.path)
        assertEquals(2, preview.line)
        assertEquals(2, preview.startLine)
        assertEquals("line one\nline two\nline three", preview.content)
        assertTrue(preview.hasMore)
        assertEquals(5, preview.nextOffset)
        assertEquals("handler.go", preview.dto?.name)
        assertEquals("dev-box", preview.dto?.remote)

        vm.loadMoreFilePreview()
        settle()
        assertEquals("line one\nline two\nline three\nline five", vm.state.preview.content)
        assertEquals(2, vm.state.preview.startLine)
        assertFalse(vm.state.preview.hasMore)
        val moreCall = transport.actions.last { it.first == "file_preview" }.second
        assertEquals(5, moreCall["offset"])

        vm.openPreviewRelative("./helper.go", 4, 0)
        settle()
        assertEquals("backend/api/helper.go", vm.state.preview.path)
        assertEquals(4, vm.state.preview.line)
        assertEquals(3L, vm.state.preview.messageId)

        assertTrue(vm.goBack())
        assertEquals(Screen.Group, vm.state.screen)

        vm.openFilePreview("backend/api/handler.go", 0, 0, 0L)
        settle()
        assertEquals(Screen.Group, vm.state.screen)
        assertEquals(Loc.t("消息发送后可预览文件", "Preview is available after the message is sent"), vm.state.toast?.text)
    }

    @Test
    fun viewModelRejectsDisabledMentionsAndDmTargets() {
        val transport = PreviewTransport(inboxJson)
        val vm = vm(transport)
        vm.openGroup("g1")
        settle()

        vm.insertMention("off")
        assertEquals(Loc.t("该成员已停用", "This member is disabled"), vm.state.toast?.text)
        assertEquals("", vm.state.drafts["group:g1"].orEmpty())

        vm.openDmChat(vm.state.members.values.first { it.handle == "off" }.key)
        assertEquals(Loc.t("该成员已停用", "This member is disabled"), vm.state.toast?.text)
        assertNull(vm.state.routes["dm:" + vm.state.members.values.first { it.handle == "off" }.key])

        vm.clearToast(vm.state.toast?.id ?: 0L)
        val allDisabled = PreviewTransport(
            """{"groups":[{"id":"g9","kind":"group","name":"Dormant","created_at":1,"updated_at":1,
                "members":[{"id":"m9","name":"Gone","handle":"gone","enabled":false}]}],
               "topics":{"g9":[{"id":"t9","title":"Main","is_main":true,"status":"open"}]}}""",
        )
        val idle = vm(allDisabled)
        idle.openDmPicker()
        assertEquals(Loc.t("暂无可私聊的启用成员", "No enabled members yet"), idle.state.toast?.text)
    }

    @Test
    fun linkParserHardensBareIdentifiersUnicodePercentAndRelativePaths() {
        assertNull(LinkParser.parseInlinePath("m.Enabled"))
        assertNull(LinkParser.parseInlinePath("state.preview"))
        assertNull(LinkParser.parseInlinePath("vm.goBack"))
        assertNull(LinkParser.parseInlinePath("MdInline.Link"))
        assertEquals(LinkTarget.File("Makefile", 10, 0), LinkParser.parseInlinePath("Makefile:10"))
        assertEquals(LinkTarget.File("docs/说明.md", 10, 0), LinkParser.parseInlinePath("docs/说明.md#L10"))
        assertNull(LinkParser.parseInlinePath("docs/说 明.md"))
        assertNull(LinkParser.parseInlinePath("docs/说明.md\u0001"))

        assertEquals(
            LinkTarget.File("/srv/app/docs/a b.go"),
            LinkParser.parseTarget("file:///srv/app/docs/a%20b.go"),
        )
        assertEquals(
            LinkTarget.File("/srv/app/docs/a b.go"),
            LinkParser.parseFileTarget("file:///srv/app/docs/a%20b.go"),
        )
        val decoded = "codebay-file://docs/%E8%AF%B4%E6%98%8E.md#L3"
        assertEquals(LinkTarget.File("docs/说明.md", 3, 0), LinkParser.parseTarget(decoded))
        assertEquals(LinkParser.parseTarget(decoded), LinkParser.parseFileTarget(decoded))
        assertEquals(
            LinkTarget.File("docs/说明.md", 3, 0),
            LinkParser.parseTarget("file://docs/说明.md#L3"),
        )
        assertNull(LinkParser.parseTarget("codebay-file://docs/a%0A.md"))
        assertNull(LinkParser.parseFileTarget("codebay-file://docs/a%0A.md"))
        assertNull(LinkParser.parseTarget("file:///srv/app/a%00.go"))

        assertEquals("/srv/app/docs/guide.md", LinkParser.resolveRelative("/srv/app/docs/README.md", "./guide.md"))
        assertEquals("/srv/app/guide.md", LinkParser.resolveRelative("/srv/app/docs/README.md", "../guide.md"))
        assertEquals("/srv/app/docs/guide.md", LinkParser.resolveRelative("/srv/app/docs/README.md", "/srv/app/docs/guide.md"))
        assertEquals("backend/api/helper.go", LinkParser.resolveRelative("backend/api/handler.go", "./helper.go"))
        assertEquals("/srv/app/docs/说明.md", LinkParser.resolveRelative("/srv/app/docs/README.md", "./说明.md"))

        val urls = LinkParser.urlMatches("see https://example.com/a?b=1。 and mailto:dev@example.com!")
        assertEquals(
            listOf("https://example.com/a?b=1", "mailto:dev@example.com"),
            urls.map { it.second },
        )
        assertEquals(
            listOf(12L),
            LinkParser.messageRefs("https://example.com/p?#99 and #12").map { it.second },
        )
    }

    @Test
    fun directoryMergePrefersEnabledMember() {
        val disabled = MemberView(
            key = "g1|m1",
            profile = "profile-1",
            group = "g1",
            id = "m1",
            name = "Dev",
            handle = "dev",
            enabled = false,
        )
        val enabled = MemberView(
            key = "g2|m1",
            profile = "profile-1",
            group = "g2",
            id = "m1",
            name = "Dev",
            handle = "dev",
            enabled = true,
            dmId = "dm1",
        )
        val merged = ChatHelpers.rebuildDirectory(linkedMapOf(disabled.key to disabled, enabled.key to enabled))
        assertEquals(1, merged.size)
        assertTrue(merged.single().enabled)
        assertEquals("dm1", merged.single().dmId)

        val mergedReverse = ChatHelpers.rebuildDirectory(
            linkedMapOf(
                enabled.key to enabled,
                "g3|m1" to disabled.copy(key = "g3|m1", group = "g3", dmId = "dm2"),
            ),
        )
        assertEquals(1, mergedReverse.size)
        assertTrue(mergedReverse.single().enabled)
        assertEquals("dm1", mergedReverse.single().dmId)

        val contacts = ChatHelpers.contactMembers(
            ChatUiState(memberList = listOf(disabled, enabled)),
            "",
        )
        assertEquals(listOf("g2|m1"), contacts.map { it.key })
    }

    @Test
    fun highlightJumpRepeatsAndClears() {
        val vm = vm(PreviewTransport(inboxJson))
        vm.openGroup("g1")
        settle()
        vm.jumpToMessage(8L)
        assertEquals(8L, vm.state.highlightMessageId)
        val firstSeq = vm.state.highlightSeq
        assertTrue(firstSeq > 0L)

        vm.jumpToMessage(8L)
        assertEquals(8L, vm.state.highlightMessageId)
        assertTrue(vm.state.highlightSeq > firstSeq)
        settle()

        vm.openGroup("g2")
        settle()
        assertEquals(0L, vm.state.highlightMessageId)

        vm.jumpToMessage(3L)
        settle()
        assertEquals(3L, vm.state.highlightMessageId)
        dispatcher.scheduler.advanceTimeBy(2800L)
        dispatcher.scheduler.runCurrent()
        assertEquals(0L, vm.state.highlightMessageId)
    }

    @Test
    fun previewLoadMoreFailureKeepsContent() {
        val vm = vm(PreviewTransport(inboxJson, failMore = true))
        vm.openGroup("g1")
        settle()
        vm.openFilePreview("backend/api/handler.go", 2, 2, 3L)
        settle()
        val content = vm.state.preview.content
        assertTrue(vm.state.preview.hasMore)
        vm.loadMoreFilePreview()
        settle()
        assertEquals(content, vm.state.preview.content)
        assertFalse(vm.state.preview.loadingMore)
        assertEquals("", vm.state.preview.error)
        assertEquals(Loc.t("无法预览该文件", "Could not preview this file"), vm.state.toast?.text)
    }

    @Test
    fun previewStaleResponseIsIgnoredAndRelativeUsesCanonicalPath() {
        val gate = CompletableDeferred<JValue>()
        val transport = PreviewTransport(inboxJson, slowGate = gate)
        val vm = vm(transport)
        vm.openGroup("g1")
        settle()
        vm.openFilePreview("slow.go", 1, 0, 3L)
        assertTrue(vm.state.preview.loading)

        vm.openPreviewRelative("./fast.go", 0, 0)
        settle()
        assertEquals("fast.go", vm.state.preview.path)
        assertEquals("line one\nline two\nline three", vm.state.preview.content)

        gate.complete(
            Json.parse(
                """{"path":"slow.go","name":"slow.go","kind":"text","text":"stale","start_line":1,
                   "end_line":1,"total_lines":1}""",
            ),
        )
        settle()
        assertEquals("fast.go", vm.state.preview.path)
        assertFalse(vm.state.preview.content.contains("stale"))

        vm.goBack()
        settle()
        vm.openFilePreview("handler.go", 2, 0, 3L)
        settle()
        assertEquals("backend/api/handler.go", vm.state.preview.dto?.path)
        vm.openPreviewRelative("./helper.go", 4, 0)
        settle()
        val last = transport.actions.last { it.first == "file_preview" }.second
        assertEquals("backend/api/helper.go", last["path"])
    }

    private class FakeSessions(initial: SavedSession?) : SessionStore {
        var saved: SavedSession? = initial

        override fun save(endpoint: String, token: String, tlsFingerprint: String?): Boolean {
            saved = SavedSession(endpoint, token, tlsFingerprint)
            return true
        }

        override fun load(): SavedSession? = saved

        override fun clear() {
            saved = null
        }
    }

    private object NoPairing : PairingOperations {
        override fun pairQr(qr: String, proof: PairingProof?): Bridge = throw IOException("offline")

        override fun pairLan(endpoint: String, password: String, fingerprint: String, proof: PairingProof?): Bridge =
            throw IOException("offline")
    }

    private object FakeUpdateHttp : UpdateHttpClient {
        override fun fetchText(url: String, connectTimeoutMs: Int, readTimeoutMs: Int): UpdateResponse =
            throw IOException("offline")

        override fun downloadTo(
            url: String,
            destination: File,
            connectTimeoutMs: Int,
            readTimeoutMs: Int,
            onProgress: (Long, Long) -> Unit,
        ): UpdateResponse = throw IOException("offline")
    }

    private class MemoryPrefs : SharedPreferences {
        private val values = LinkedHashMap<String, Any>()

        override fun getAll(): MutableMap<String, *> = HashMap(values)

        override fun getString(key: String?, defValue: String?): String? =
            values[key] as? String ?: defValue

        override fun getStringSet(key: String?, defValues: MutableSet<String>?): MutableSet<String>? =
            @Suppress("UNCHECKED_CAST")
            (values[key] as? MutableSet<String>) ?: defValues

        override fun getInt(key: String?, defValue: Int): Int = values[key] as? Int ?: defValue

        override fun getLong(key: String?, defValue: Long): Long = values[key] as? Long ?: defValue

        override fun getFloat(key: String?, defValue: Float): Float = values[key] as? Float ?: defValue

        override fun getBoolean(key: String?, defValue: Boolean): Boolean =
            values[key] as? Boolean ?: defValue

        override fun contains(key: String?): Boolean = values.containsKey(key)

        override fun edit(): SharedPreferences.Editor = PrefsEditor()

        override fun registerOnSharedPreferenceChangeListener(
            listener: SharedPreferences.OnSharedPreferenceChangeListener?,
        ) = Unit

        override fun unregisterOnSharedPreferenceChangeListener(
            listener: SharedPreferences.OnSharedPreferenceChangeListener?,
        ) = Unit

        private inner class PrefsEditor : SharedPreferences.Editor {
            private val updates = LinkedHashMap<String, Any>()
            private val removals = HashSet<String>()
            private var clearAll = false

            override fun putString(key: String?, value: String?): SharedPreferences.Editor = apply {
                if (key != null && value != null) updates[key] = value
            }

            override fun putStringSet(key: String?, values: MutableSet<String>?): SharedPreferences.Editor = apply {
                if (key != null && values != null) updates[key] = HashSet(values)
            }

            override fun putInt(key: String?, value: Int): SharedPreferences.Editor = apply {
                if (key != null) updates[key] = value
            }

            override fun putLong(key: String?, value: Long): SharedPreferences.Editor = apply {
                if (key != null) updates[key] = value
            }

            override fun putFloat(key: String?, value: Float): SharedPreferences.Editor = apply {
                if (key != null) updates[key] = value
            }

            override fun putBoolean(key: String?, value: Boolean): SharedPreferences.Editor = apply {
                if (key != null) updates[key] = value
            }

            override fun remove(key: String?): SharedPreferences.Editor = apply {
                if (key != null) {
                    removals += key
                    updates.remove(key)
                }
            }

            override fun clear(): SharedPreferences.Editor = apply {
                clearAll = true
                updates.clear()
                removals.clear()
            }

            override fun commit(): Boolean {
                applyChanges()
                return true
            }

            override fun apply() {
                applyChanges()
            }

            private fun applyChanges() {
                if (clearAll) values.clear()
                for (key in removals) values.remove(key)
                for ((key, value) in updates) values[key] = value
            }
        }
    }
}
