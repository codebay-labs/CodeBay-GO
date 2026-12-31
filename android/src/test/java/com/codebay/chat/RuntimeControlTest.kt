package com.codebay.chat

import android.content.SharedPreferences
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatTransport
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Conversation
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.MessageDto
import com.codebay.chat.core.MemberView
import com.codebay.chat.core.PairingOperations
import com.codebay.chat.core.RuntimeApi
import com.codebay.chat.core.RuntimeApiParsing
import com.codebay.chat.core.RuntimeBridgeActions
import com.codebay.chat.core.RuntimeConfirm
import com.codebay.chat.core.RuntimeConfirmKind
import com.codebay.chat.core.RuntimeHelpers
import com.codebay.chat.core.RuntimeMemberDto
import com.codebay.chat.core.RuntimePendingDto
import com.codebay.chat.core.RuntimeRemoteHostDto
import com.codebay.chat.core.RuntimeTopicDto
import com.codebay.chat.core.RuntimeSnapshotDto
import com.codebay.chat.core.RuntimeUiState
import com.codebay.chat.core.Route
import com.codebay.chat.core.Overlay
import com.codebay.chat.core.RuntimeSheet
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.SessionStore
import com.codebay.chat.core.UpdateHttpClient
import com.codebay.chat.core.UpdateResponse
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestDispatcher
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.runTest
import kotlinx.coroutines.test.setMain
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class RuntimeControlTest {
    private val token = "a".repeat(64)
    private val fp = "b".repeat(64)
    private val endpoint = "https://relay.example.com/r/device-12345678"
    private lateinit var dispatcher: TestDispatcher

    private val snapshotJson = """
        {
          "running_count": 1,
          "topics": {
            "t1": {
              "paused": true,
              "members": {
                "m1": {
                  "state": "running",
                  "active_msg_id": 41,
                  "queued": 2,
                  "last_error": "",
                  "queue": [
                    {"id": "q1", "text": "first task", "images": 1},
                    {"id": "q2", "text": "second task", "images": 0}
                  ],
                  "started_at": 1700000000000,
                  "active_task": "Build",
                  "active_tool": "shell",
                  "tool_count": 3,
                  "worktree_branch": "feat/runtime"
                },
                "m2": {
                  "state": "needs_input",
                  "active_msg_id": 42,
                  "queued": 0,
                  "last_error": "boom"
                }
              }
            }
          },
          "remote": [
            {"host": "dev-server", "connected": false, "reconnecting": true, "error": "ssh down"}
          ],
          "pending": [
            {
              "group_id": "g1",
              "topic_id": "t1",
              "member_id": "m1",
              "kind": "permission",
              "request_id": 7,
              "expires_at": 1700000100000,
              "title": "Run shell command",
              "detail": "go test ./internal/chatbridge",
              "tool_kind": "shell",
              "locations": ["/workspace/my-app"],
              "options": [
                {"id": "allow_once", "name": "Allow once", "kind": "allow_once"},
                {"id": "reject_once", "name": "Reject", "kind": "reject_once"}
              ]
            },
            {
              "group_id": "g1",
              "topic_id": "t1",
              "member_id": "m2",
              "kind": "elicit",
              "request_id": 8,
              "title": "Confirm deploy target",
              "fields": [
                {"name": "env", "title": "Environment", "required": true, "type": "string", "options": ["staging", "prod"]},
                {"name": "note", "title": "Note", "type": "string"}
              ]
            },
            {"group_id": "g1", "topic_id": "t1", "member_id": "m1", "kind": "unknown", "request_id": 9}
          ],
          "updated_at": 1700000200000
        }
    """.trimIndent()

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

    @Test
    fun bridgeActionDispatchRoutesRuntimeAndMessageOperations() {
        val calls = mutableListOf<Pair<String, Map<String, Any?>?>>()
        val req: (String, Map<String, Any?>?) -> JValue = { path, payload ->
            calls.add(path to payload)
            if (path == "messages/edit") Json.parse("""{"ok":true,"message_id":42}""")
            else Json.parse("""{"ok":true}""")
        }
        val enc: (String) -> String = { it.replace(" ", "%20") }

        RuntimeBridgeActions.dispatch(
            "runtime",
            emptyMap(),
            req,
            enc,
        )
        assertEquals("runtime", calls.last().first)
        assertNull(calls.last().second)

        RuntimeBridgeActions.dispatch(
            "runtime",
            mapOf("group_id" to "g1", "topic_id" to "t1"),
            req,
            enc,
        )
        assertEquals("runtime?group_id=g1&topic_id=t1", calls.last().first)
        assertNull(calls.last().second)

        RuntimeBridgeActions.dispatch(
            "runtime_approve",
            mapOf(
                "group_id" to "g1", "topic_id" to "t1", "member_id" to "m1",
                "request_id" to 7L, "option_id" to "allow_once",
            ),
            req,
            enc,
        )
        assertEquals("runtime/approve", calls.last().first)
        assertEquals(7L, calls.last().second?.get("request_id"))
        assertEquals("allow_once", calls.last().second?.get("option_id"))

        RuntimeBridgeActions.dispatch(
            "runtime_elicit",
            mapOf(
                "group_id" to "g1", "topic_id" to "t1", "member_id" to "m2",
                "request_id" to 8L, "action" to "accept",
                "content" to mapOf("env" to "staging", "tags" to listOf("a", "b")),
            ),
            req,
            enc,
        )
        assertEquals("runtime/elicit", calls.last().first)
        assertEquals("accept", calls.last().second?.get("action"))
        assertEquals(mapOf("env" to "staging", "tags" to listOf("a", "b")), calls.last().second?.get("content"))

        RuntimeBridgeActions.dispatch("runtime_cancel", mapOf("group_id" to "g1", "topic_id" to "t1"), req, enc)
        assertEquals("runtime/cancel", calls.last().first)
        assertFalse(calls.last().second!!.containsKey("member_id"))

        RuntimeBridgeActions.dispatch(
            "runtime_cancel",
            mapOf("group_id" to "g1", "topic_id" to "t1", "member_id" to "m1"),
            req,
            enc,
        )
        assertEquals("m1", calls.last().second?.get("member_id"))

        RuntimeBridgeActions.dispatch(
            "runtime_pause",
            mapOf("group_id" to "g1", "topic_id" to "t1", "paused" to true),
            req,
            enc,
        )
        assertEquals("runtime/pause", calls.last().first)
        assertEquals(true, calls.last().second?.get("paused"))

        RuntimeBridgeActions.dispatch(
            "runtime_reset",
            mapOf("group_id" to "g1", "topic_id" to "t1", "member_id" to "m1"),
            req,
            enc,
        )
        assertEquals("runtime/reset", calls.last().first)

        RuntimeBridgeActions.dispatch(
            "runtime_queue",
            mapOf("group_id" to "g1", "topic_id" to "t1", "member_id" to "m1", "op" to "promote", "item_id" to "q2"),
            req,
            enc,
        )
        assertEquals("runtime/queue", calls.last().first)
        assertEquals("promote", calls.last().second?.get("op"))
        assertEquals("q2", calls.last().second?.get("item_id"))

        RuntimeBridgeActions.dispatch(
            "runtime_queue",
            mapOf("group_id" to "g1", "topic_id" to "t1", "member_id" to "m1", "op" to "clear"),
            req,
            enc,
        )
        assertEquals("clear", calls.last().second?.get("op"))
        assertFalse(calls.last().second!!.containsKey("item_id"))

        RuntimeBridgeActions.dispatch(
            "message_resend",
            mapOf("group_id" to "g1", "topic_id" to "t1", "message_id" to 44L),
            req,
            enc,
        )
        assertEquals("messages/resend", calls.last().first)
        assertEquals(44L, calls.last().second?.get("message_id"))

        val imgData = java.util.Base64.getEncoder().encodeToString(byteArrayOf(1, 2, 3))
        RuntimeBridgeActions.dispatch(
            "message_edit",
            mapOf(
                "group_id" to "g1", "topic_id" to "t1", "message_id" to 42L,
                "original" to "old", "text" to "new", "confirmed_through" to 41L,
                "images" to listOf(mapOf("mime_type" to "image/png", "data" to imgData)),
            ),
            req,
            enc,
        )
        assertEquals("messages/edit", calls.last().first)
        assertEquals("old", calls.last().second?.get("original"))
        assertEquals("new", calls.last().second?.get("text"))
        assertEquals(41L, calls.last().second?.get("confirmed_through"))
        assertEquals(1, (calls.last().second?.get("images") as List<*>).size)

        RuntimeBridgeActions.dispatch(
            "message_delete",
            mapOf("group_id" to "g1", "topic_id" to "t1", "message_id" to 43L),
            req,
            enc,
        )
        assertEquals("messages/delete", calls.last().first)
        assertEquals(43L, calls.last().second?.get("message_id"))

        val expectedWrites = setOf(
            "runtime_approve", "runtime_elicit", "runtime_cancel", "runtime_pause",
            "runtime_reset", "runtime_queue", "message_resend", "message_edit", "message_delete",
        )
        assertEquals(expectedWrites, RuntimeBridgeActions.WRITE_ACTIONS)
    }

    @Test
    fun bridgeActionRejectsInvalidPayloads() {
        val req: (String, Map<String, Any?>?) -> JValue = { _, _ -> Json.parse("""{"ok":true}""") }
        val enc: (String) -> String = { it }
        var failed = false
        try {
            RuntimeBridgeActions.dispatch("runtime", mapOf("topic_id" to "t1"), req, enc)
        } catch (_: IllegalArgumentException) {
            failed = true
        }
        assertTrue(failed)

        failed = false
        try {
            RuntimeBridgeActions.dispatch("runtime", mapOf("group_id" to ""), req, enc)
        } catch (_: IllegalArgumentException) {
            failed = true
        }
        assertTrue(failed)

        failed = false
        try {
            RuntimeBridgeActions.dispatch(
                "runtime_elicit",
                mapOf(
                    "group_id" to "g1", "topic_id" to "t1", "member_id" to "m1",
                    "request_id" to 1L, "action" to "bogus",
                ),
                req,
                enc,
            )
        } catch (_: IllegalArgumentException) {
            failed = true
        }
        assertTrue(failed)

        failed = false
        try {
            RuntimeBridgeActions.dispatch(
                "message_edit",
                mapOf(
                    "group_id" to "g1", "topic_id" to "t1", "message_id" to 1L,
                    "original" to "old", "text" to "new",
                    "images" to listOf(mapOf("mime_type" to "application/pdf", "data" to "AQID")),
                ),
                req,
                enc,
            )
        } catch (_: IllegalArgumentException) {
            failed = true
        }
        assertTrue(failed)
    }

    @Test
    fun parsesSnapshotAndDerivesPendingBadges() {
        val snapshot = RuntimeApiParsing.parseSnapshot(Json.parse(snapshotJson))
        assertEquals(1, snapshot.runningCount)
        assertEquals(1, snapshot.topics.size)
        val topic = snapshot.topics.getValue("t1")
        assertTrue(topic.paused)
        assertEquals("running", topic.members.getValue("m1").state)
        assertEquals(2, topic.members.getValue("m1").queue.size)
        assertEquals("q1", topic.members.getValue("m1").queue[0].id)
        assertEquals(1, topic.members.getValue("m1").queue[0].images)
        assertEquals(1, snapshot.remote.size)
        assertFalse(snapshot.remote[0].connected)
        assertEquals(2, snapshot.pending.size)
        val permission = snapshot.pending[0]
        assertEquals("permission", permission.kind)
        assertEquals(7L, permission.requestId)
        assertEquals(2, permission.options.size)
        assertEquals(listOf("/workspace/my-app"), permission.locations)
        val elicit = snapshot.pending[1]
        assertEquals("elicit", elicit.kind)
        assertEquals(2, elicit.fields.size)
        assertTrue(elicit.fields[0].required)
        assertEquals(listOf("staging", "prod"), elicit.fields[0].options)

        val state = ChatUiState(
            runtime = RuntimeUiState(snapshots = mapOf("g1" to snapshot)),
            members = mapOf(
                "g1:m1" to MemberView(key = "g1:m1", group = "g1", id = "m1", name = "Builder", host = "dev-server"),
            ),
        )
        assertEquals(2, RuntimeHelpers.totalPending(state))
        assertEquals(2, RuntimeHelpers.pendingForGroup(state, "g1").size)
        assertEquals(2, RuntimeHelpers.pendingForTopic(state, "g1", "t1").size)
        assertEquals(0, RuntimeHelpers.pendingForTopic(state, "g1", "t2").size)
        val topicConv = Conversation(
            type = "topic", ref = "t1", title = "Main", channelId = "g1", topicRaw = "t1",
        )
        assertEquals(2, RuntimeHelpers.pendingForConv(state, topicConv).size)
        val otherConv = Conversation(
            type = "topic", ref = "t2", title = "Other", channelId = "g1", topicRaw = "t2",
        )
        assertEquals(0, RuntimeHelpers.pendingForConv(state, otherConv).size)
        assertTrue(RuntimeHelpers.topicPaused(state, "g1", "t1"))
        assertEquals("running", RuntimeHelpers.topicMembers(state, "g1", "t1").getValue("m1").state)
        assertEquals(1, RuntimeHelpers.disconnectedRemote(state, "g1").size)
        val member = state.members.getValue("g1:m1")
        assertNotNull(RuntimeHelpers.memberRuntime(state, member))
        assertEquals("needs_input", RuntimeHelpers.memberRuntimeInTopic(state, "g1", "t1", "m2")?.state)
    }

    @Test
    fun groupAvatarErrorsAreScopedToTheDisplayedTopicAndMember() {
        val route = Route("g1", "t1")
        val failing = MemberView(key = "g1:m1", group = "g1", id = "m1")
        val normal = MemberView(key = "g1:m2", group = "g1", id = "m2", dmId = "dm2")
        val state = ChatUiState(runtime = RuntimeUiState(snapshots = mapOf(
            "g1" to RuntimeSnapshotDto(topics = mapOf(
                "t1" to RuntimeTopicDto(members = mapOf("m1" to RuntimeMemberDto(state = "error"), "m2" to RuntimeMemberDto())),
                "t2" to RuntimeTopicDto(members = mapOf("m2" to RuntimeMemberDto(state = "quota_exhausted"))),
            )),
            "dm2" to RuntimeSnapshotDto(topics = mapOf("dm" to RuntimeTopicDto(members = mapOf("m2" to RuntimeMemberDto(state = "error"))))),
        )))
        assertTrue(RuntimeHelpers.isMemberError(RuntimeHelpers.avatarRuntime(state, failing, route)))
        assertFalse(RuntimeHelpers.isMemberError(RuntimeHelpers.avatarRuntime(state, normal, route)))
        assertFalse(RuntimeHelpers.isMemberError(RuntimeHelpers.avatarRuntime(state, failing.copy(group = "g2"), route)))
        assertTrue(RuntimeHelpers.isMemberError(RuntimeMemberDto(state = "quota_exhausted")))
        assertFalse(RuntimeHelpers.isMemberError(RuntimeMemberDto(state = "running")))
        assertFalse(RuntimeHelpers.isMemberError(RuntimeMemberDto(state = "needs_input")))
    }

    @Test
    fun runtimeApiParsesOkAndErrors() = runTest {
        val api = RuntimeApi { action, args ->
            when (action) {
                "runtime" -> Json.parse(snapshotJson)
                "message_edit" -> Json.parse("""{"ok":true,"message_id":42}""")
                else -> Json.parse("""{"ok":true}""")
            }
        }
        val snapshot = api.snapshot("g1", "t1")
        assertEquals(1, snapshot.runningCount)
        assertEquals(42L, api.edit("g1", "t1", 42L, "old", "new"))
        var failed = false
        try {
            RuntimeApiParsing.requireOk(Json.parse("""{"ok":false}"""))
        } catch (_: Exception) {
            failed = true
        }
        assertTrue(failed)
        failed = false
        try {
            RuntimeApiParsing.parseMessageId(Json.parse("""{"ok":true}"""))
        } catch (_: Exception) {
            failed = true
        }
        assertTrue(failed)
    }

    @Test
    fun topicSummaryOnlyKeepsAttentionBarForExceptionalStates() {
        fun stateWith(
            memberState: String = "idle",
            queued: Int = 0,
            paused: Boolean = false,
            pending: Boolean = false,
            offline: Boolean = false,
        ): ChatUiState = ChatUiState(
            runtime = RuntimeUiState(
                snapshots = mapOf(
                    "g1" to RuntimeSnapshotDto(
                        topics = mapOf(
                            "t1" to RuntimeTopicDto(
                                groupId = "g1",
                                paused = paused,
                                members = mapOf("m1" to RuntimeMemberDto(state = memberState, queued = queued)),
                            ),
                        ),
                        remote = if (offline) {
                            listOf(RuntimeRemoteHostDto(host = "dev-server", connected = false, reconnecting = true))
                        } else {
                            emptyList()
                        },
                        pending = if (pending) {
                            listOf(
                                RuntimePendingDto(
                                    groupId = "g1",
                                    topicId = "t1",
                                    memberId = "m1",
                                    kind = "permission",
                                    requestId = 7L,
                                ),
                            )
                        } else {
                            emptyList()
                        },
                    ),
                ),
            ),
        )

        val idle = RuntimeHelpers.topicSummary(stateWith(), "g1", "t1")
        assertFalse(idle.attentionRequired)
        assertFalse(idle.primaryOffline)

        val running = RuntimeHelpers.topicSummary(stateWith(memberState = "running"), "g1", "t1")
        assertEquals(1, running.running)
        assertFalse(running.attentionRequired)

        val queued = RuntimeHelpers.topicSummary(stateWith(queued = 2), "g1", "t1")
        assertEquals(2, queued.queued)
        assertTrue(queued.attentionRequired)

        val needs = RuntimeHelpers.topicSummary(stateWith(memberState = "needs_input"), "g1", "t1")
        assertEquals(1, needs.needsInput)
        assertTrue(needs.attentionRequired)

        val pending = RuntimeHelpers.topicSummary(stateWith(pending = true), "g1", "t1")
        assertEquals(1, pending.pending)
        assertTrue(pending.attentionRequired)

        val paused = RuntimeHelpers.topicSummary(stateWith(paused = true), "g1", "t1")
        assertTrue(paused.paused)
        assertTrue(paused.attentionRequired)

        val error = RuntimeHelpers.topicSummary(stateWith(memberState = "quota_exhausted"), "g1", "t1")
        assertEquals(1, error.errors)
        assertTrue(error.attentionRequired)

        val offline = RuntimeHelpers.topicSummary(stateWith(offline = true), "g1", "t1")
        assertEquals(listOf("dev-server"), offline.offlineHosts)
        assertTrue(offline.attentionRequired)
        assertTrue(offline.primaryOffline)

        val runningOffline = RuntimeHelpers.topicSummary(
            stateWith(memberState = "running", offline = true),
            "g1",
            "t1",
        )
        assertEquals(1, runningOffline.running)
        assertEquals(listOf("dev-server"), runningOffline.offlineHosts)
        assertTrue(runningOffline.attentionRequired)
        assertFalse(runningOffline.primaryOffline)
    }

    @Test
    fun controllerRefreshesApprovesElicitsAndControls() {
        val sessions = StaticSessions(SavedSession(endpoint, token, fp))
        val actionsSeen = mutableListOf<Pair<String, Map<String, Any?>>>()
        var runtimeCalls = 0
        var nextStatus: Int? = null
        val transport = ChatTransport { _, action, args ->
            nextStatus?.let { status ->
                nextStatus = null
                throw HttpFailure(status)
            }
            actionsSeen.add(action to args)
            when (action) {
                "inbox" -> Json.parse(
                    """{"groups":[{"id":"g1","kind":"group","name":"Team","members":[{"id":"m1","handle":"bot-111","name":"Builder","agent_kind":"claudeCode","enabled":true}],"topics":{"unused":[]}}],"topics":{"g1":[{"id":"t1","title":"Main","is_main":true}]},"previews":{}}""".replace(
                        ""","topics":{"unused":[]}""",
                        "",
                    ),
                )
                "runtime" -> {
                    runtimeCalls += 1
                    Json.parse(snapshotJson)
                }
                "message_edit" -> Json.parse("""{"ok":true,"message_id":42}""")
                else -> Json.parse("""{"ok":true}""")
            }
        }
        val vm = ChatViewModel(
            EmptyPrefs(),
            sessions,
            null,
            null,
            null,
            null,
            NoopUpdateHttp,
            transport,
            NoopPairing,
            { it() },
            dispatcher,
            null,
        )
        settle()

        vm.runtimeActions.refresh("g1", "t1")
        settle()
        assertTrue(runtimeCalls >= 1)
        val snapshot = vm.state.runtime.snapshots["g1"]
        assertNotNull(snapshot)
        assertEquals(1, snapshot?.runningCount)
        assertEquals(2, vm.state.runtime.snapshots.getValue("g1").pending.size)

        val permission = snapshot!!.pending[0]
        vm.runtimeActions.approve(permission, "allow_once")
        settle()
        val approveCall = actionsSeen.last { it.first == "runtime_approve" }.second
        assertEquals("m1", approveCall["member_id"])
        assertEquals(7L, approveCall["request_id"])
        assertEquals("allow_once", approveCall["option_id"])
        assertFalse(vm.state.runtime.busy)

        val elicit = snapshot.pending[1]
        vm.runtimeActions.openElicit(elicit)
        vm.runtimeActions.submitElicit()
        settle()
        assertTrue(vm.state.runtime.elicitError.isNotEmpty())
        vm.runtimeActions.toggleElicitOption("env", "staging", false)
        vm.runtimeActions.updateElicitValue("note", "ship it")
        vm.runtimeActions.submitElicit()
        settle()
        val elicitCall = actionsSeen.last { it.first == "runtime_elicit" }.second
        assertEquals("accept", elicitCall["action"])
        assertEquals(mapOf("env" to "staging", "note" to "ship it"), elicitCall["content"])

        vm.runtimeActions.pauseTopic("g1", "t1", true)
        settle()
        val pauseCall = actionsSeen.last { it.first == "runtime_pause" }.second
        assertEquals(true, pauseCall["paused"])

        vm.runtimeActions.openQueue("g1", "t1", "m1")
        vm.runtimeActions.queueOp("g1", "t1", "m1", "promote", "q2")
        settle()
        val promoteCall = actionsSeen.last { it.first == "runtime_queue" }.second
        assertEquals("promote", promoteCall["op"])
        assertEquals("q2", promoteCall["item_id"])

        vm.runtimeActions.requestResetMember("g1", "t1", "m1")
        assertEquals(RuntimeConfirmKind.ResetMember, vm.state.runtime.confirm?.kind)
        vm.runtimeActions.confirm()
        settle()
        assertEquals("m1", actionsSeen.last { it.first == "runtime_reset" }.second["member_id"])
        assertNull(vm.state.runtime.confirm)

        vm.runtimeActions.requestCancelTopic("g1", "t1")
        vm.runtimeActions.confirm()
        settle()
        val cancelCall = actionsSeen.last { it.first == "runtime_cancel" }.second
        assertEquals("t1", cancelCall["topic_id"])
        assertFalse(cancelCall.containsKey("member_id"))

        vm.runtimeActions.requestDelete("g1", "t1", 42L)
        assertEquals(RuntimeConfirmKind.DeleteMessage, vm.state.runtime.confirm?.kind)
        vm.runtimeActions.confirm()
        settle()
        val deleteCall = actionsSeen.last { it.first == "message_delete" }.second
        assertEquals(42L, deleteCall["message_id"])

        vm.runtimeActions.resend("g1", "t1", 44L)
        settle()
        assertEquals(44L, actionsSeen.last { it.first == "message_resend" }.second["message_id"])

        val editable = MessageDto(id = 42L, kind = "user", text = "old", status = "done", editable = true)
        vm.runtimeActions.openEdit("g1", "t1", editable)
        assertEquals("old", vm.state.runtime.editOriginal)
        vm.runtimeActions.updateEditText("new")
        vm.runtimeActions.submitEdit()
        settle()
        val editCall = actionsSeen.last { it.first == "message_edit" }.second
        assertEquals("old", editCall["original"])
        assertEquals("new", editCall["text"])

        // 400 keeps pairing credentials and surfaces the localized failure.
        nextStatus = 400
        vm.runtimeActions.pauseTopic("g1", "t1", false)
        settle()
        assertNotNull(sessions.saved)
        assertNotNull(vm.state.toast)
        assertFalse(vm.state.runtime.busy)

        // 401 clears saved pairing credentials.
        nextStatus = 401
        vm.runtimeActions.refresh("g1", silent = false)
        settle()
        assertNull(sessions.saved)
    }

    @Test
    fun overviewFreeTextBooleanAndConfirmedThrough() {
        val sessions = StaticSessions(SavedSession(endpoint, token, fp))
        val actionsSeen = mutableListOf<Pair<String, Map<String, Any?>>>()
        val overviewJson = """
            {
              "running_count": 1,
              "topics": {
                "t1": {
                  "group_id": "g1",
                  "paused": false,
                  "members": {"m1": {"state": "running"}}
                },
                "t2": {
                  "group_id": "g2",
                  "paused": false,
                  "members": {"m2": {"state": "needs_input"}}
                }
              },
              "remote": [
                {"host": "dev-server", "connected": false, "reconnecting": true, "error": "down"},
                {"host": "other-server", "connected": false, "error": "unrelated"}
              ],
              "pending": [
                {
                  "group_id": "g1",
                  "topic_id": "t1",
                  "member_id": "m1",
                  "kind": "elicit",
                  "request_id": 11,
                  "title": "Free text question"
                },
                {
                  "group_id": "g2",
                  "topic_id": "t2",
                  "member_id": "m2",
                  "kind": "elicit",
                  "request_id": 12,
                  "title": "Confirm action",
                  "fields": [
                    {"name": "confirm", "title": "Confirm", "type": "boolean", "required": true, "options": ["true", "false"]}
                  ]
                }
              ],
              "updated_at": 1700000200000
            }
        """.trimIndent()
        val transport = ChatTransport { _, action, args ->
            actionsSeen.add(action to args)
            when (action) {
                "inbox" -> Json.parse(
                    """{"groups":[
                        {"id":"g1","kind":"group","name":"Remote Team","members":[{"id":"m1","handle":"dev","name":"Dev","remote":"dev-server","agent_kind":"claudeCode","enabled":true}]},
                        {"id":"g2","kind":"group","name":"Local Team","members":[{"id":"m2","handle":"qa","name":"QA","agent_kind":"codex","enabled":true}]}
                    ],"topics":{
                        "g1":[{"id":"t1","title":"Main","is_main":true}],
                        "g2":[{"id":"t2","title":"Main","is_main":true}]
                    },"previews":{}}""",
                )
                "messages" -> Json.parse(
                    """{"messages":[
                        {"id":42,"kind":"user","sender":"You","text":"old","status":"done","editable":true},
                        {"id":99,"kind":"member","sender":"Dev","text":"reply","status":"done"}
                    ],"has_more":false}""",
                )
                "runtime" -> Json.parse(overviewJson)
                "message_edit" -> Json.parse("""{"ok":true,"message_id":42}""")
                else -> Json.parse("""{"ok":true}""")
            }
        }
        val vm = ChatViewModel(
            EmptyPrefs(),
            sessions,
            null,
            null,
            null,
            null,
            NoopUpdateHttp,
            transport,
            NoopPairing,
            { it() },
            dispatcher,
            null,
        )
        settle()

        // applyIndex triggers overview refresh automatically.
        assertEquals(2, RuntimeHelpers.totalPending(vm.state))
        assertEquals(1, RuntimeHelpers.pendingForGroup(vm.state, "g1").size)
        assertEquals(1, RuntimeHelpers.pendingForGroup(vm.state, "g2").size)
        assertEquals(listOf("dev-server"), RuntimeHelpers.disconnectedRemote(vm.state, "g1").map { it.host })
        assertTrue(RuntimeHelpers.disconnectedRemote(vm.state, "g2").isEmpty())

        // Free-text elicit with empty fields requires a non-blank answer.
        val freeText = RuntimeHelpers.pendingForGroup(vm.state, "g1").single()
        vm.runtimeActions.openElicit(freeText)
        vm.runtimeActions.submitElicit()
        settle()
        assertTrue(vm.state.runtime.elicitError.isNotEmpty())
        vm.runtimeActions.updateElicitValue("answer", "looks good")
        vm.runtimeActions.submitElicit()
        settle()
        val freeCall = actionsSeen.last { it.first == "runtime_elicit" }.second
        assertEquals("accept", freeCall["action"])
        assertEquals(mapOf("answer" to "looks good"), freeCall["content"])

        // Boolean elicit submits a real Boolean instead of a String.
        val boolElicit = RuntimeHelpers.pendingForGroup(vm.state, "g2").single()
        vm.runtimeActions.openElicit(boolElicit)
        vm.runtimeActions.toggleElicitOption("confirm", "true", false)
        vm.runtimeActions.submitElicit()
        settle()
        val boolCall = actionsSeen.last { it.first == "runtime_elicit" }.second
        val boolContent = boolCall["content"] as Map<*, *>
        assertTrue(boolContent["confirm"] is Boolean)
        assertEquals(true, boolContent["confirm"])

        // The group more-menu closes the overlay and opens the original
        // runtime sheet for the exact main topic.
        vm.openGroup("g1")
        settle()
        vm.openOverlay(Overlay.GroupInfo)
        vm.openGroupRuntimeControls("g1")
        settle()
        assertEquals(Overlay.None, vm.state.overlay)
        assertEquals(RuntimeSheet.Actions, vm.state.runtime.sheet)
        assertEquals("g1", vm.state.runtime.sheetGroupId)
        assertEquals("t1", vm.state.runtime.sheetTopicId)
        vm.runtimeActions.closeSheet()
        // Edit forwards confirmed_through derived from the loaded topic page.
        val editable = MessageDto(id = 42L, kind = "user", text = "old", status = "done", editable = true)
        vm.runtimeActions.openEdit("g1", "t1", editable)
        assertEquals(99L, vm.state.runtime.editConfirmedThrough)
        vm.runtimeActions.updateEditText("new")
        vm.runtimeActions.submitEdit()
        settle()
        val editCall = actionsSeen.last { it.first == "message_edit" }.second
        assertEquals(99L, editCall["confirmed_through"])
        assertEquals(0L, vm.state.runtime.editConfirmedThrough)
    }

    private class StaticSessions(var saved: SavedSession?) : SessionStore {
        override fun load(): SavedSession? = saved
        override fun save(endpoint: String, token: String, tlsFingerprint: String?): Boolean {
            saved = SavedSession(endpoint, token, tlsFingerprint)
            return true
        }
        override fun saveSession(session: SavedSession): Boolean {
            saved = session
            return true
        }
        override fun clear() { saved = null }
    }

    private object NoopPairing : PairingOperations {
        override fun pairQr(qr: String, proof: PairingProof?): Bridge = error("unused")
        override fun pairLan(endpoint: String, password: String, fingerprint: String, proof: PairingProof?): Bridge = error("unused")
    }

    private object NoopUpdateHttp : UpdateHttpClient {
        override fun fetchText(url: String, connectTimeoutMs: Int, readTimeoutMs: Int): UpdateResponse = error("unused")
        override fun downloadTo(
            url: String,
            destination: java.io.File,
            connectTimeoutMs: Int,
            readTimeoutMs: Int,
            onProgress: (Long, Long) -> Unit,
        ): UpdateResponse = error("unused")
    }

    private class EmptyPrefs : SharedPreferences {
        private val data = mutableMapOf<String, Any?>()
        override fun getAll(): MutableMap<String, *> = data
        override fun getString(key: String?, defValue: String?): String? = data[key] as? String ?: defValue
        override fun getStringSet(key: String?, defValues: MutableSet<String>?): MutableSet<String>? = defValues
        override fun getInt(key: String?, defValue: Int): Int = data[key] as? Int ?: defValue
        override fun getLong(key: String?, defValue: Long): Long = data[key] as? Long ?: defValue
        override fun getFloat(key: String?, defValue: Float): Float = data[key] as? Float ?: defValue
        override fun getBoolean(key: String?, defValue: Boolean): Boolean = data[key] as? Boolean ?: defValue
        override fun contains(key: String?): Boolean = data.containsKey(key)
        override fun edit(): SharedPreferences.Editor = object : SharedPreferences.Editor {
            override fun putString(key: String?, value: String?) = apply { if (key != null) data[key] = value }
            override fun putStringSet(key: String?, values: MutableSet<String>?) = this
            override fun putInt(key: String?, value: Int) = apply { if (key != null) data[key] = value }
            override fun putLong(key: String?, value: Long) = apply { if (key != null) data[key] = value }
            override fun putFloat(key: String?, value: Float) = apply { if (key != null) data[key] = value }
            override fun putBoolean(key: String?, value: Boolean) = apply { if (key != null) data[key] = value }
            override fun remove(key: String?) = apply { data.remove(key) }
            override fun clear() = apply { data.clear() }
            override fun commit(): Boolean = true
            override fun apply() {}
        }
        override fun registerOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) {}
        override fun unregisterOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) {}
    }
}
