package com.codebay.chat

import android.content.SharedPreferences
import com.codebay.chat.core.ApiParsing
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatKeys
import com.codebay.chat.core.ChatRepository
import com.codebay.chat.core.ChatTransport
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Conversation
import com.codebay.chat.core.GroupDto
import com.codebay.chat.core.HomeFilter
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.Loc
import com.codebay.chat.core.PairingOperations
import com.codebay.chat.core.PreviewDto
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.SessionStore
import com.codebay.chat.core.TopicDto
import com.codebay.chat.core.TopicView
import com.codebay.chat.core.UpdateHttpClient
import com.codebay.chat.core.UpdateResponse
import com.codebay.chat.core.sortConvs
import com.codebay.chat.core.sortTopics
import java.io.File
import java.io.IOException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestDispatcher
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
class SessionDisplayTest {
    private val token = "a".repeat(64)
    private val fingerprint = "b".repeat(64)
    private val endpoint = "https://relay.example.com/r/device-12345678"

    private lateinit var dispatcher: TestDispatcher

    @Before
    fun setUp() {
        dispatcher = UnconfinedTestDispatcher()
        Dispatchers.setMain(dispatcher)
    }

    @After
    fun tearDown() {
        Dispatchers.resetMain()
    }

    private fun settle() {
        dispatcher.scheduler.runCurrent()
    }

    private val inboxJson = """
        {
          "groups": [
            {"id":"g1","kind":"group","name":"Alpha","created_at":500,"updated_at":500,"members":[]},
            {"id":"g2","kind":"group","name":"Beta","hidden_in_all":true,"created_at":250,"updated_at":250,"members":[]},
            {"id":"d1","kind":"dm","name":"","hidden_in_all":true,"created_at":100,"updated_at":100,
              "members":[{"id":"m1","name":"Peer","handle":"peer","remote":"host","model":"demo-model"}]}
          ],
          "topics": {
            "g1": [
              {"id":"t0","title":"Main","is_main":true,"status":"open","created_at":10,"updated_at":10},
              {"id":"t1","title":"Open topic","status":"open","created_at":30,"updated_at":30},
              {"id":"t2","title":"Resolved topic","status":"resolved","created_at":40,"updated_at":40}
            ],
            "g2": [
              {"id":"t20","title":"Main","is_main":true,"status":"open","created_at":250,"updated_at":250}
            ]
          },
          "previews": {
            "t0": {"id":5,"text":"Latest main","created_at":900},
            "t1": {"id":6,"text":"topic preview","created_at":800}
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

    private class InboxTransport(
        private val inbox: String,
        private val onCall: (String, Map<String, Any?>) -> Unit = { _, _ -> },
    ) : ChatTransport {
        val actions = mutableListOf<Pair<String, Map<String, Any?>>>()
        var gate: CompletableDeferred<Unit>? = null
        var nextFailure: Throwable? = null

        override suspend fun call(bridge: Bridge, action: String, args: Map<String, Any?>): JValue {
            actions += action to args.toMap()
            onCall(action, args)
            if (action == "hide_channel" || action == "topic_status" || action == "send") {
                gate?.await()
                nextFailure?.let {
                    nextFailure = null
                    throw it
                }
            }
            return when (action) {
                "inbox" -> Json.parse(inbox)
                "messages" -> Json.parse("""{"messages":[]}""")
                else -> Json.parse("""{"ok":true}""")
            }
        }
    }

    @Test
    fun parseGroupAndTopicExposeVisibilityAndTimestamps() {
        val group = ApiParsing.parseGroup(
            Json.parse(
                """{"id":"g1","kind":"group","name":"Team","hidden_in_all":true,"created_at":1700000000000,"updated_at":1700000005000}""",
            ),
        )
        assertEquals("g1", group.id)
        assertTrue(group.hiddenInAll)
        assertEquals(1700000000000L, group.createdAt)
        assertEquals(1700000005000L, group.updatedAt)

        val topic = ApiParsing.parseTopic(
            Json.parse("""{"id":"t1","title":"Topic","status":"open","created_at":1700000001000,"updated_at":1700000002000}"""),
        )
        assertEquals(1700000001000L, topic.createdAt)
        assertEquals(1700000002000L, topic.updatedAt)

        val created = ApiParsing.parseTopicCreate(
            Json.parse("""{"id":"t2","title":"New","kind":"general","status":"open","created_at":1700000003000,"updated_at":1700000003000}"""),
        )
        assertEquals("general", created.kind)
        assertEquals("open", created.status)
        assertEquals(1700000003000L, created.createdAt)
    }

    @Test
    fun filteredConvsAndUnreadRespectResolvedAndHiddenRules() {
        val state = ChatUiState(
            homeFilter = HomeFilter.All,
            groups = listOf(GroupDto(id = "g1"), GroupDto(id = "g2", hiddenInAll = true)),
            convs = listOf(
                Conversation(type = "group", ref = "g1", title = "Alpha", timestamp = 300, unread = 2),
                Conversation(type = "group", ref = "g2", title = "Beta", timestamp = 200, hiddenInAll = true, unread = 2),
                Conversation(type = "dm", ref = "peer", title = "Peer", timestamp = 150, hiddenInAll = true, unread = 4),
                Conversation(type = "topic", ref = "t1", title = "Open topic", timestamp = 100, status = "open", unread = 3),
                Conversation(type = "topic", ref = "t2", title = "Resolved topic", timestamp = 400, status = "resolved", unread = 5),
            ),
        )

        val all = ChatHelpers.filteredConvs(state, "").map { it.title }
        assertEquals(listOf("Alpha", "Open topic"), all)
        assertEquals(11, ChatHelpers.unreadTotal(state))

        assertEquals(listOf("Alpha", "Beta"), ChatHelpers.filteredConvs(state.copy(homeFilter = HomeFilter.Group), "").map { it.title })
        assertEquals(listOf("Peer"), ChatHelpers.filteredConvs(state.copy(homeFilter = HomeFilter.Dm), "").map { it.title })
        assertEquals(
            listOf("Open topic", "Resolved topic"),
            ChatHelpers.filteredConvs(state.copy(homeFilter = HomeFilter.Topic), "").map { it.title },
        )

        // Searching in All still finds hidden channels and resolved topics.
        val searched = ChatHelpers.filteredConvs(state, "beta").map { it.title }
        assertEquals(listOf("Beta"), searched)
        val resolved = ChatHelpers.filteredConvs(state, "resolved").map { it.title }
        assertEquals(listOf("Resolved topic"), resolved)
    }

    @Test
    fun sortConvsOrdersByTimestampThenTitle() {
        val sorted = sortConvs(
            listOf(
                Conversation(type = "group", ref = "a", title = "beta", timestamp = 100),
                Conversation(type = "group", ref = "b", title = "Alpha", timestamp = 100),
                Conversation(type = "group", ref = "c", title = "Newest", timestamp = 500),
            ),
        )
        assertEquals(listOf("Newest", "Alpha", "beta"), sorted.map { it.title })

        val topics = sortTopics(
            listOf(
                TopicView(id = "1", rawId = "1", groupId = "g", title = "older", timestamp = 10),
                TopicView(id = "2", rawId = "2", groupId = "g", title = "newer", timestamp = 20),
            ),
        )
        assertEquals(listOf("newer", "older"), topics.map { it.title })
    }

    @Test
    fun viewModelSortsConversationsByUnifiedTimestamp() {
        val transport = InboxTransport(inboxJson)
        val vm = vm(transport)
        assertTrue(vm.state.inboxLoaded)
        // g1 preview 900, t1 preview 800, g2 fallback 200, dm fallback 100, t2 created 40.
        assertEquals(
            listOf("Alpha", "Open topic", "Beta", "Peer", "Resolved topic"),
            vm.state.convs.map { it.title },
        )
        val alpha = vm.state.convs.first { it.title == "Alpha" }
        assertEquals("g1", alpha.channelId)
        assertEquals(900L, alpha.timestamp)
        val beta = vm.state.convs.first { it.title == "Beta" }
        assertTrue(beta.hiddenInAll)
        assertEquals("g2", beta.channelId)
        val participant = vm.state.convs.first { it.title == "Peer" }
        assertEquals("d1", participant.channelId)
        assertTrue(participant.hiddenInAll)
        val open = vm.state.convs.first { it.title == "Open topic" }
        assertEquals("open", open.status)
        assertEquals(800L, open.timestamp)
        val resolved = vm.state.convs.first { it.title == "Resolved topic" }
        assertEquals("resolved", resolved.status)
        assertEquals(40L, resolved.timestamp)
        assertEquals(listOf("Open topic", "Resolved topic"), vm.state.topics["g1"]?.map { it.title })
        assertEquals(800L, vm.state.topics["g1"]?.first()?.timestamp)
    }

    @Test
    fun sendInMainChatRestoresHiddenChannelAndReorders() {
        val transport = InboxTransport(inboxJson)
        val vm = vm(transport)
        assertEquals("Alpha", vm.state.convs.first().title)
        vm.openGroup("g2")
        vm.setDraft("group:g2", "hello from Beta")
        vm.sendMessage()
        settle()
        val first = vm.state.convs.first()
        assertEquals("Beta", first.title)
        assertFalse(first.hiddenInAll)
        assertEquals("hello from Beta", first.preview)
        assertTrue(first.timestamp >= 900L)
        assertFalse(vm.state.groups.first { it.id == "g2" }.hiddenInAll)
        val send = transport.actions.last { it.first == "send" }.second
        assertEquals("g2", send["group_id"])
    }

    @Test
    fun hideChannelOptimisticallyHidesAndKeepsOnSuccess() {
        val transport = InboxTransport(inboxJson)
        val vm = vm(transport)
        val beta = vm.state.convs.first { it.title == "Alpha" }
        transport.gate = CompletableDeferred()
        vm.hideChannelInAll(beta)
        settle()
        assertTrue(vm.state.convs.first { it.title == "Alpha" }.hiddenInAll)
        assertTrue(vm.state.groups.first { it.id == "g1" }.hiddenInAll)
        assertTrue(transport.actions.any { it.first == "hide_channel" })
        transport.gate?.complete(Unit)
        settle()
        assertTrue(vm.state.convs.first { it.title == "Alpha" }.hiddenInAll)
        assertTrue(vm.state.groups.first { it.id == "g1" }.hiddenInAll)
        assertNull(vm.state.toast)
    }

    @Test
    fun hideChannelRollsBackWithUpdateHintOnNotFound() {
        val transport = InboxTransport(inboxJson)
        val vm = vm(transport)
        val beta = vm.state.convs.first { it.title == "Alpha" }
        transport.gate = CompletableDeferred()
        transport.nextFailure = HttpFailure(404)
        vm.hideChannelInAll(beta)
        settle()
        assertTrue(vm.state.convs.first { it.title == "Alpha" }.hiddenInAll)
        transport.gate?.complete(Unit)
        settle()
        assertFalse(vm.state.convs.first { it.title == "Alpha" }.hiddenInAll)
        assertFalse(vm.state.groups.first { it.id == "g1" }.hiddenInAll)
        assertEquals(Loc.t("请先更新电脑端", "Update desktop app first"), vm.state.toast?.text)
    }

    @Test
    fun hideChannelRollsBackOnServerError() {
        val transport = InboxTransport(inboxJson)
        val vm = vm(transport)
        val beta = vm.state.convs.first { it.title == "Alpha" }
        transport.gate = CompletableDeferred()
        transport.nextFailure = HttpFailure(500)
        vm.hideChannelInAll(beta)
        settle()
        assertTrue(vm.state.convs.first { it.title == "Alpha" }.hiddenInAll)
        transport.gate?.complete(Unit)
        settle()
        assertFalse(vm.state.convs.first { it.title == "Alpha" }.hiddenInAll)
        assertEquals(Loc.t("隐藏失败，请重试", "Hide failed. Try again."), vm.state.toast?.text)
    }

    @Test
    fun unhideChannelOptimisticallyRestoresAndKeepsOnSuccess() {
        val transport = InboxTransport(inboxJson)
        val vm = vm(transport)
        val beta = vm.state.convs.first { it.title == "Beta" }
        assertTrue(beta.hiddenInAll)
        transport.gate = CompletableDeferred()
        vm.setChannelHiddenInAll(beta, false)
        settle()
        assertFalse(vm.state.convs.first { it.title == "Beta" }.hiddenInAll)
        assertFalse(vm.state.groups.first { it.id == "g2" }.hiddenInAll)
        val action = transport.actions.last { it.first == "hide_channel" }
        assertEquals("g2", action.second["group_id"])
        assertEquals(false, action.second["hidden"])
        transport.gate?.complete(Unit)
        settle()
        assertFalse(vm.state.convs.first { it.title == "Beta" }.hiddenInAll)
        assertFalse(vm.state.groups.first { it.id == "g2" }.hiddenInAll)
        assertNull(vm.state.toast)
    }

    @Test
    fun unhideChannelRollsBackWithUpdateHintOnNotFound() {
        val transport = InboxTransport(inboxJson)
        val vm = vm(transport)
        val beta = vm.state.convs.first { it.title == "Beta" }
        transport.gate = CompletableDeferred()
        transport.nextFailure = HttpFailure(404)
        vm.setChannelHiddenInAll(beta, false)
        settle()
        assertFalse(vm.state.convs.first { it.title == "Beta" }.hiddenInAll)
        assertFalse(vm.state.groups.first { it.id == "g2" }.hiddenInAll)
        transport.gate?.complete(Unit)
        settle()
        assertTrue(vm.state.convs.first { it.title == "Beta" }.hiddenInAll)
        assertTrue(vm.state.groups.first { it.id == "g2" }.hiddenInAll)
        assertEquals(Loc.t("请先更新电脑端", "Update desktop app first"), vm.state.toast?.text)
    }

    @Test
    fun topicConversationNeverCarriesHiddenFlagAndDmSendUsesRouteGroup() {
        val inbox = """
            {
              "groups": [
                {"id":"g1","kind":"group","name":"Alpha","created_at":500,"updated_at":500,"members":[]},
                {"id":"g2","kind":"group","name":"Beta","hidden_in_all":true,"created_at":250,"updated_at":250,"members":[]},
                {"id":"d1","kind":"dm","name":"","hidden_in_all":true,"created_at":100,"updated_at":100,
                  "members":[{"id":"m1","name":"Peer","handle":"peer","remote":"host","model":"demo-model"}]}
              ],
              "topics": {
                "g1": [
                  {"id":"t0","title":"Main","is_main":true,"status":"open","created_at":10,"updated_at":10}
                ],
                "g2": [
                  {"id":"t20","title":"Main","is_main":true,"status":"open","created_at":250,"updated_at":250},
                  {"id":"t21","title":"Beta topic","status":"open","created_at":260,"updated_at":260}
                ],
                "d1": [
                  {"id":"t10","title":"Main","is_main":true,"status":"open","created_at":100,"updated_at":100}
                ]
              },
              "previews": {
                "t0": {"id":5,"text":"Latest main","created_at":900}
              }
            }
        """.trimIndent()
        val transport = InboxTransport(inbox)
        val vm = vm(transport)
        val topicConv = vm.state.convs.firstOrNull { it.title == "Beta topic" }
        assertNotNull(topicConv)
        assertFalse(topicConv!!.hiddenInAll)
        val beta = vm.state.convs.first { it.title == "Beta" }
        vm.setChannelHiddenInAll(beta, false)
        settle()
        assertFalse(vm.state.convs.first { it.title == "Beta topic" }.hiddenInAll)

        val peer = vm.state.convs.first { it.title == "Peer" }
        assertTrue(peer.hiddenInAll)
        vm.openDmChat(peer.ref)
        vm.setDraft("dm:${peer.ref}", "hello peer")
        vm.sendMessage()
        settle()
        val restored = vm.state.convs.first { it.title == "Peer" }
        assertFalse(restored.hiddenInAll)
        val send = transport.actions.last { it.first == "send" }
        assertEquals("d1", send.second["group_id"])
    }

    @Test
    fun topicStatusOptimisticallyUpdatesAndRollsBack() {
        val transport = InboxTransport(inboxJson)
        val vm = vm(transport)
        val key = ChatKeys.topicKey("g1", "t1")
        transport.gate = CompletableDeferred()
        transport.nextFailure = HttpFailure(500)
        vm.setTopicStatus("g1", "t1", key, "resolved")
        settle()
        assertEquals("resolved", vm.state.topics["g1"]?.first { it.id == key }?.status)
        assertEquals("resolved", vm.state.convs.first { it.ref == key }.status)
        transport.gate?.complete(Unit)
        settle()
        assertEquals("open", vm.state.topics["g1"]?.first { it.id == key }?.status)
        assertEquals("open", vm.state.convs.first { it.ref == key }.status)
        assertEquals(Loc.t("操作失败，请重试", "Action failed. Try again."), vm.state.toast?.text)
    }

    @Test
    fun topicStatusResolveAndReopenKeepTimestampOrder() {
        val transport = InboxTransport(inboxJson)
        val vm = vm(transport)
        val key = ChatKeys.topicKey("g1", "t1")
        val before = vm.state.topics["g1"]?.first { it.id == key }?.timestamp ?: 0L
        assertTrue(before > 40L)
        vm.setTopicStatus("g1", "t1", key, "resolved")
        settle()
        assertEquals("resolved", vm.state.topics["g1"]?.first { it.id == key }?.status)
        assertEquals(before, vm.state.topics["g1"]?.first { it.id == key }?.timestamp)
        // Resolved topics stay in Topic filter but disappear from All.
        val resolvedAll = ChatHelpers.filteredConvs(vm.state.copy(homeFilter = HomeFilter.All), "").map { it.title }
        assertFalse(resolvedAll.contains("Open topic"))
        val resolvedTopics = ChatHelpers.filteredConvs(vm.state.copy(homeFilter = HomeFilter.Topic), "").map { it.title }
        assertTrue(resolvedTopics.contains("Open topic"))

        vm.setTopicStatus("g1", "t1", key, "open")
        settle()
        assertEquals("open", vm.state.topics["g1"]?.first { it.id == key }?.status)
        assertEquals(before, vm.state.topics["g1"]?.first { it.id == key }?.timestamp)
        val openAll = ChatHelpers.filteredConvs(vm.state.copy(homeFilter = HomeFilter.All), "").map { it.title }
        assertTrue(openAll.contains("Open topic"))

        assertNotNull(vm.state.topics["g1"]?.first { it.id == key })
    }

    @Test
    fun repositoryMapsVisibilityAndTopicStatusWrites() {
        val calls = mutableListOf<Pair<String, Map<String, Any?>>>()
        val repo = ChatRepository { action, args ->
            calls += action to args
            Json.parse("""{"ok":true}""")
        }
        kotlinx.coroutines.runBlocking {
            repo.setChannelHiddenInAll("g1", true)
            repo.setTopicStatus("g1", "t1", "resolved")
        }
        assertEquals("hide_channel", calls[0].first)
        assertEquals("g1", calls[0].second["group_id"])
        assertEquals(true, calls[0].second["hidden"])
        assertEquals("topic_status", calls[1].first)
        assertEquals("g1", calls[1].second["group_id"])
        assertEquals("t1", calls[1].second["topic_id"])
        assertEquals("resolved", calls[1].second["status"])
    }

    @Test
    fun bridgeRejectsInvalidVisibilityPayloads() {
        val bridge = Bridge.restore(endpoint, token, fingerprint)
        assertThrows(IllegalArgumentException::class.java) {
            bridge.call("hide_channel", linkedMapOf("group_id" to "g1", "hidden" to "yes"))
        }
        assertThrows(IllegalArgumentException::class.java) {
            bridge.call(
                "topic_status",
                linkedMapOf("group_id" to "g1", "topic_id" to "t1", "status" to "done"),
            )
        }
        assertThrows(IllegalArgumentException::class.java) {
            bridge.call(
                "topic_status",
                linkedMapOf("group_id" to "g1", "topic_id" to "", "status" to "open"),
            )
        }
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
