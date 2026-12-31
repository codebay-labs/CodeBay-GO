package com.codebay.chat

import android.content.SharedPreferences
import com.codebay.chat.core.ArtifactItemDto
import com.codebay.chat.core.ChatTransport
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.DiffLineKind
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.PairingOperations
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.Screen
import com.codebay.chat.core.SessionStore
import com.codebay.chat.core.SnapshotItemDto
import com.codebay.chat.core.UnifiedDiffParser
import com.codebay.chat.core.UpdateHttpClient
import com.codebay.chat.core.UpdateResponse
import com.codebay.chat.core.WorkspaceConstants
import com.codebay.chat.core.WorkspaceManageApiParsing
import com.codebay.chat.core.WorkspaceManageBridgeActions
import com.codebay.chat.core.WorkspaceOutputsTab
import com.codebay.chat.core.WorkspaceSheetState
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
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import java.util.Base64

@OptIn(ExperimentalCoroutinesApi::class)
class WorkspaceManageTest {
    private val token = "c".repeat(64)
    private val fp = "d".repeat(64)
    private val endpoint = "https://relay.example.com/r/device-87654321"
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

    private fun makeVm(transport: ChatTransport): ChatViewModel {
        val sessions = WsStaticSessions(SavedSession(endpoint, token, fp))
        val vm = ChatViewModel(
            WsEmptyPrefs(),
            sessions,
            null,
            null,
            null,
            null,
            WsNoopUpdateHttp,
            transport,
            WsNoopPairing,
            { it() },
            dispatcher,
            null,
        )
        settle()
        return vm
    }

    @Test
    fun bridgeValidationAndWriteActions() {
        val expectedWrites = setOf(
            "group_create",
            "group_update",
            "group_delete",
            "topic_create_ext",
            "topic_update",
            "topic_clear",
            "topic_delete",
            "topic_verify",
            "artifact_upload",
        )
        assertEquals(expectedWrites, WorkspaceManageBridgeActions.WRITE_ACTIONS)

        val seen = mutableListOf<Pair<String, Map<String, Any?>?>>()
        val req: (String, Map<String, Any?>?) -> JValue = { path, payload ->
            seen.add(path to payload)
            Json.parse("""{"ok":true}""")
        }
        val enc: (String) -> String = Bridge::encodeQuery

        // Valid search and diff paths.
        assertNotNull(WorkspaceManageBridgeActions.dispatchOrNull("workspace_search", mapOf("group_id" to "g1", "topic_id" to "t1", "q" to "hello world"), req, enc))
        assertEquals("workspace/search?group_id=g1&topic_id=t1&q=hello%20world", seen.last().first)

        assertNotNull(WorkspaceManageBridgeActions.dispatchOrNull("snapshot_diff", mapOf("group_id" to "g1", "topic_id" to "t1", "message_id" to 42L, "to_current" to true), req, enc))
        assertEquals("workspace/snapshot/diff?group_id=g1&topic_id=t1&message_id=42&to_current=1", seen.last().first)

        // Unknown action returns null so Bridge chains to MemberBridgeActions.
        assertNull(WorkspaceManageBridgeActions.dispatchOrNull("members", emptyMap(), req, enc))

        // Invalid hops, bad filename, and >16 MiB upload fail fast.
        assertThrows(IllegalArgumentException::class.java) {
            WorkspaceManageBridgeActions.dispatchOrNull("group_create", mapOf("name" to "G", "project_key" to "my-app", "max_auto_hops" to 21), req, enc)
        }
        assertThrows(IllegalArgumentException::class.java) {
            WorkspaceManageBridgeActions.dispatchOrNull("artifact_upload", mapOf("group_id" to "g1", "topic_id" to "t1", "name" to "../bad.txt", "data" to "aGVsbG8="), req, enc)
        }
        val oversized = Base64.getEncoder().encodeToString(ByteArray(WorkspaceConstants.MAX_UPLOAD_BYTES + 1) { 1 })
        assertThrows(IllegalArgumentException::class.java) {
            WorkspaceManageBridgeActions.dispatchOrNull("artifact_upload", mapOf("group_id" to "g1", "topic_id" to "t1", "name" to "big.bin", "data" to oversized), req, enc)
        }
        assertThrows(IllegalArgumentException::class.java) {
            WorkspaceManageBridgeActions.dispatchOrNull("topic_create_ext", mapOf("group_id" to "g1", "title" to "T", "kind" to "unknown"), req, enc)
        }
    }

    @Test
    fun parsersAndUnifiedDiffParser() {
        val groupDetail = WorkspaceManageApiParsing.parseGroupDetail(
            Json.parse("""{"id":"g1","kind":"group","name":"Team Alpha","avatar":"group:2","project_key":"my-app","pinned":true,"lead_member_id":"m1","max_auto_hops":8,"isolation_mode":"worktree","collab_mode":"once","instructions":"Be concise","members":[{"id":"m1","handle":"bot-1","name":"Builder","enabled":true}],"projects":["my-app","backend/api"]}"""),
        )
        assertEquals("Team Alpha", groupDetail.name)
        assertEquals(8, groupDetail.maxAutoHops)
        assertEquals("worktree", groupDetail.isolationMode)
        assertEquals("once", groupDetail.collabMode)
        assertEquals(2, groupDetail.projects.size)
        assertEquals("m1", groupDetail.members.single().id)
        val legacyGroup = WorkspaceManageApiParsing.parseGroupDetail(
            Json.parse("""{"id":"g1","members":[{"ID":"m0","Handle":"old","Name":"Old","Enabled":true}]}""")
        )
        assertEquals("m0", legacyGroup.members.single().id)

        val topicDetail = WorkspaceManageApiParsing.parseTopicDetail(
            Json.parse("""{"id":"t1","group_id":"g1","title":"API review","kind":"feature","status":"open","is_main":false,"done_means":"Tests pass","read_only":true,"verify_command":"go test ./pkg","can_verify":true,"verify":{"state":"pass","exit_code":0,"output":"ok","at":1700000000000}}"""),
        )
        assertTrue(topicDetail.readOnly)
        assertTrue(topicDetail.canVerify)
        assertEquals("pass", topicDetail.verify.state)

        val patch = """
            diff --git a/app.go b/app.go
            --- a/app.go
            +++ b/app.go
            @@ -10,3 +10,4 @@
             keep
            -old
            +new1
            +new2
        """.trimIndent()
        val lines = UnifiedDiffParser.parse(patch)
        assertEquals(DiffLineKind.FileHeader, lines[0].kind)
        assertEquals(DiffLineKind.Hunk, lines[3].kind)
        val context = lines.first { it.kind == DiffLineKind.Context }
        assertEquals(10, context.oldLine)
        assertEquals(10, context.newLine)
        val remove = lines.first { it.kind == DiffLineKind.Remove }
        assertEquals(11, remove.oldLine)
        assertNull(remove.newLine)
        val adds = lines.filter { it.kind == DiffLineKind.Add }
        assertEquals(2, adds.size)
        assertEquals(11, adds[0].newLine)
        assertEquals(12, adds[1].newLine)
    }

    @Test
    fun controllerGroupTopicDmLifecycle() {
        val actionsSeen = mutableListOf<Pair<String, Map<String, Any?>>>()
        val transport = ChatTransport { _, action, args ->
            actionsSeen.add(action to args)
            when (action) {
                "inbox" -> Json.parse(
                    """{"groups":[{"id":"g1","kind":"group","name":"Team Alpha","pinned":false,"members":[{"id":"m1","profile_id":"p1","handle":"bot-1","name":"Builder","agent_kind":"claudeCode","enabled":true}]},{"id":"dm1","kind":"dm","name":"Builder","pinned":false,"members":[{"id":"dm-m1","profile_id":"p1","handle":"bot-1","name":"Builder","agent_kind":"claudeCode","enabled":true}]}],"topics":{"g1":[{"id":"t-main","title":"Main","is_main":true,"status":"open"},{"id":"t-sub","title":"Sub","is_main":false,"status":"open"}],"dm1":[{"id":"dm-main","title":"Main","is_main":true,"status":"open"}]},"previews":{}}""",
                )
                "group_detail" -> Json.parse(
                    """{"id":"g1","kind":"group","name":"Team Alpha","project_key":"my-app","pinned":false,"max_auto_hops":6,"isolation_mode":"auto","collab_mode":"normal","instructions":"Legacy","members":[{"id":"m1","handle":"bot-1","name":"Builder","enabled":true}],"projects":["my-app","backend/api"]}""",
                )
                "group_create" -> Json.parse(
                    """{"id":"g2","kind":"group","name":"New Group","project_key":"my-app","max_auto_hops":8,"isolation_mode":"worktree","collab_mode":"once"}""",
                )
                "group_update" -> Json.parse(
                    """{"id":"g1","kind":"group","name":"Team Beta","project_key":"my-app","pinned":true,"max_auto_hops":6,"isolation_mode":"auto","collab_mode":"normal"}""",
                )
                "topic_create_ext" -> Json.parse(
                    """{"id":"t-new","title":"Fix crash","kind":"bug","status":"open","done_means":"Repro fixed"}""",
                )
                "topic_detail" -> Json.parse(
                    """{"id":"t-sub","group_id":"g1","title":"Sub","kind":"feature","status":"open","is_main":false,"done_means":"All green","read_only":false,"verify_command":"go test ./pkg","can_verify":true,"verify":{}}""",
                )
                "topic_update" -> Json.parse(
                    """{"id":"t-sub","group_id":"g1","title":"Sub v2","kind":"investigate","status":"open","is_main":false,"done_means":"All green","read_only":true,"verify_command":"go test ./pkg","can_verify":true,"verify":{}}""",
                )
                "topic_verify" -> Json.parse(
                    """{"state":"pass","exit_code":0,"output":"PASS","duration_ms":120,"command":"go test ./pkg","cwd":"/workspace/my-app","at":1700000005000}""",
                )
                "topic_clear" -> Json.parse("""{"ok":true,"archive_id":"arc-1","archive_title":"Backup"}""")
                "profiles" -> Json.parse("""{"profiles":[{"id":"p1","handle":"bot-1","name":"Builder","agent_kind":"claudeCode","work_dir":"/workspace/my-app","kind":"exec"}]}""")
                "members" -> Json.parse("""{"members":[]}""")
                "member_options" -> Json.parse("""{"workspaces":[],"hosts":[],"engines":[],"bili":{},"models":[],"thoughts":[],"modes":[],"skills":[]}""")
                "messages" -> Json.parse("""{"messages":[],"has_more":false}""")
                else -> Json.parse("""{"ok":true}""")
            }
        }

        val vm = makeVm(transport)

        // Create group.
        vm.workspaceActions.openCreateGroup()
        assertEquals(Screen.GroupSettings, vm.state.screen)
        vm.workspaceActions.updateGroupForm { it.copy(name = "New Group", projectKey = "my-app", maxAutoHops = 8, collabMode = "once", isolationMode = "worktree") }
        vm.workspaceActions.saveGroup()
        settle()
        assertTrue(actionsSeen.any { it.first == "group_create" && it.second["max_auto_hops"] == 8 })

        // Edit & pin group.
        vm.workspaceActions.openEditGroup("g1", Screen.Home)
        settle()
        vm.workspaceActions.updateGroupForm { it.copy(name = "Team Beta", pinned = true) }
        vm.workspaceActions.saveGroup()
        settle()
        assertTrue(actionsSeen.any { it.first == "group_update" && it.second["name"] == "Team Beta" && it.second["pinned"] == true })

        // Create topic with kind & done_means.
        vm.openNewTopic("g1")
        vm.setNewTopicDraft("Fix crash")
        vm.workspaceActions.setNewTopicKind("bug")
        vm.workspaceActions.setNewTopicDoneMeans("Repro fixed")
        vm.workspaceActions.createTopic()
        settle()
        val extCall = actionsSeen.last { it.first == "topic_create_ext" }.second
        assertEquals("bug", extCall["kind"])
        assertEquals("Repro fixed", extCall["done_means"])

        // Topic settings: edit + read_only + verify + archive clear + delete.
        vm.workspaceActions.openTopicSettings("g1", "t-sub", Screen.TopicChat)
        settle()
        assertEquals("go test ./pkg", vm.state.workspaceMgmt.topicForm?.verifyCommand)
        vm.workspaceActions.runTopicVerify("g1", "t-sub")
        settle()
        assertEquals("pass", vm.state.workspaceMgmt.topicForm?.verify?.state)
        assertEquals("pass", vm.state.workspaceMgmt.verifyOverrides["t-sub"]?.state)
        vm.workspaceActions.updateTopicForm { it.copy(title = "Sub v2", kind = "investigate", readOnly = true) }
        vm.workspaceActions.saveTopicSettings()
        settle()
        assertTrue(actionsSeen.any { it.first == "topic_update" && it.second["read_only"] == true })

        vm.workspaceActions.openClearTopic("g1", "t-sub", "Sub v2", false)
        val clearSheet = vm.state.workspaceMgmt.sheet as WorkspaceSheetState.ConfirmClearTopic
        vm.workspaceActions.executeClearTopic(clearSheet.copy(backup = true, archiveTitle = "Backup"))
        settle()
        assertTrue(actionsSeen.any { it.first == "topic_clear" && it.second["backup"] == true })

        vm.workspaceActions.confirmDeleteTopic("g1", "t-sub", "Sub v2")
        vm.workspaceActions.executeDeleteTopic("g1", "t-sub")
        settle()
        assertTrue(actionsSeen.any { it.first == "topic_delete" && it.second["topic_id"] == "t-sub" })

        // DM management: reset session & quick edit bot profile reuses MemberEditor.
        val dmKey = vm.state.routes.keys.first { it.startsWith("dm:") }.removePrefix("dm:")
        vm.workspaceActions.confirmResetDm(dmKey)
        val resetSheet = vm.state.workspaceMgmt.sheet as WorkspaceSheetState.ConfirmResetDm
        vm.workspaceActions.executeResetDm(resetSheet)
        settle()
        assertTrue(actionsSeen.any { it.first == "member_reset" && it.second["group_id"] == "dm1" })

        vm.workspaceActions.editDmBotProfile(dmKey)
        settle()
        assertEquals(Screen.MemberEditor, vm.state.screen)
        assertEquals("p1", vm.state.memberMgmt.editor?.profileId)

        // Delete DM.
        vm.workspaceActions.confirmDeleteGroup("dm1", "Builder", true)
        vm.workspaceActions.executeDeleteGroup("dm1", true)
        settle()
        assertTrue(actionsSeen.any { it.first == "group_delete" && it.second["group_id"] == "dm1" })
    }

    @Test
    fun controllerSearchAnchorArtifactsUploadAndDiff() {
        val actionsSeen = mutableListOf<Pair<String, Map<String, Any?>>>()
        var messagePollCount = 0
        val transport = ChatTransport { _, action, args ->
            actionsSeen.add(action to args)
            when (action) {
                "inbox" -> Json.parse(
                    """{"groups":[{"id":"g1","kind":"group","name":"Team Alpha","members":[{"id":"m1","handle":"bot-1","name":"Builder","enabled":true}]}],"topics":{"g1":[{"id":"t-main","title":"Main","is_main":true,"status":"open"},{"id":"t-old","title":"Old Topic","is_main":false,"status":"open"}]},"previews":{}}""",
                )
                "workspace_search" -> Json.parse(
                    """{"query":"needle","hits":[{"topic_id":"t-old","topic_title":"Old Topic","message_id":42,"sender":"Builder","snippet":"found needle here"}]}""",
                )
                "message_context" -> Json.parse(
                    """{"target_id":42,"target_found":true,"has_more":true,"has_newer":true,"messages":[{"id":41,"sender":"You","kind":"user","text":"before","status":"done"},{"id":42,"sender":"Builder","kind":"member","text":"found needle here","status":"done"}]}""",
                )
                "messages" -> {
                    messagePollCount++
                    Json.parse("""{"messages":[{"id":500,"sender":"You","kind":"user","text":"latest","status":"done"}],"has_more":false}""")
                }
                "workspace_artifacts" -> Json.parse(
                    """{"stats":{"goal":"Ship v4","tools":3,"tokens":420,"millis":2100,"pending_notes":1},"shared_files_enabled":true,"topic_resolved":false,"max_upload_bytes":716800,"artifacts":[{"id":9,"message_id":55,"version":2,"size":100,"author":"Builder","name":"notes.md","kind":"file","mime":"text/plain","description":"Summary"}]}""",
                )
                "artifact_read" -> Json.parse(
                    """{"path":"notes.md","name":"notes.md","kind":"text","mime_type":"text/plain","bytes":100,"text":"# Hello","start_line":1,"end_line":1,"total_lines":1,"has_more":false}""",
                )
                "workspace_snapshots" -> Json.parse(
                    """{"snapshots":[{"message_id":77,"member_id":"m1","member_name":"Builder","work_dir":"/workspace/my-app","has_after":true,"before_short":"11112222","after_short":"aaaabbbb"}]}""",
                )
                "snapshot_diff" -> Json.parse(
                    """{"message_id":77,"to_current":${args["to_current"] == true},"patch":"diff --git a/a.go b/a.go\n--- a/a.go\n+++ b/a.go\n@@ -1,1 +1,2 @@\n package a\n+var x = 1\n","files_changed":1,"additions":1,"deletions":0,"total_bytes":80}""",
                )
                else -> Json.parse("""{"ok":true}""")
            }
        }

        val vm = makeVm(transport)

        // Search -> jump to old message sets highlight and anchors poller.
        vm.workspaceActions.openSearch("g1", "t-old", Screen.Group)
        vm.workspaceActions.setSearchQuery("needle")
        vm.workspaceActions.submitSearch()
        settle()
        assertEquals(1, vm.state.workspaceMgmt.search.hits.size)

        vm.workspaceActions.openSearchHit(vm.state.workspaceMgmt.search.hits.first())
        settle()
        assertEquals(Screen.TopicChat, vm.state.screen)
        assertEquals(42L, vm.state.highlightMessageId)
        assertTrue(vm.workspaceActions.isAnchored("topic:${vm.state.topicId}"))

        // Unforced poll MUST be skipped while anchored.
        val beforePoll = messagePollCount
        vm.loadMessages(older = false, force = false)
        settle()
        assertEquals(beforePoll, messagePollCount)

        // Returning to latest clears anchor and fetches tail.
        vm.workspaceActions.returnToLatestMessages()
        settle()
        assertFalse(vm.workspaceActions.isAnchored("topic:${vm.state.topicId}"))
        assertEquals(beforePoll + 1, messagePollCount)
        assertEquals(500L, vm.state.pages["topic:${vm.state.topicId}"]?.list?.lastOrNull()?.id)

        // Outputs -> artifact preview reuses Screen.FilePreview and returns to Screen.WorkspaceOutputs.
        vm.workspaceActions.openWorkspaceOutputs("g1", "t-old", "Old Topic", WorkspaceOutputsTab.Artifacts, Screen.TopicChat)
        settle()
        assertEquals(1, vm.state.workspaceMgmt.outputs.artifactsData.artifacts.size)
        val art = ArtifactItemDto(id = 9, messageId = 55, version = 2, name = "notes.md", mime = "text/plain")
        vm.workspaceActions.openArtifactPreview(art)
        settle()
        assertEquals(Screen.FilePreview, vm.state.screen)
        assertEquals(9L, vm.state.preview.artifactId)
        assertEquals("# Hello", vm.state.preview.content)
        assertTrue(vm.goBack())
        assertEquals(Screen.WorkspaceOutputs, vm.state.screen)

        // Upload enforces 16 MiB limit.
        val uploadsBefore = actionsSeen.count { it.first == "artifact_upload" }
        vm.workspaceActions.uploadArtifactFile("too-big.bin", ByteArray(WorkspaceConstants.MAX_UPLOAD_BYTES + 1) { 1 })
        settle()
        assertEquals(uploadsBefore, actionsSeen.count { it.first == "artifact_upload" })

        vm.workspaceActions.uploadArtifactFile("notes.txt", "hello".toByteArray())
        settle()
        assertEquals(uploadsBefore + 1, actionsSeen.count { it.first == "artifact_upload" })

        // Snapshots & read-only diff mode toggle.
        vm.workspaceActions.switchOutputsTab(WorkspaceOutputsTab.Snapshots)
        settle()
        assertEquals(1, vm.state.workspaceMgmt.outputs.snapshots.size)
        vm.workspaceActions.openSnapshotDiff(SnapshotItemDto(messageId = 77, memberName = "Builder", hasAfter = true))
        settle()
        assertEquals(Screen.SnapshotDiff, vm.state.screen)
        assertFalse(vm.state.workspaceMgmt.diff.diff?.toCurrent ?: true)
        vm.workspaceActions.toggleSnapshotDiffMode(true)
        settle()
        assertTrue(vm.state.workspaceMgmt.diff.diff?.toCurrent ?: false)
    }

    private fun <T : Throwable> assertThrows(expected: Class<T>, block: () -> Unit) {
        try {
            block()
            throw AssertionError("Expected ${expected.simpleName}")
        } catch (t: Throwable) {
            if (!expected.isInstance(t)) throw t
        }
    }
}

private class WsStaticSessions(private var value: SavedSession?) : SessionStore {
    override fun load(): SavedSession? = value
    override fun save(endpoint: String, token: String, tlsFingerprint: String?): Boolean {
        value = SavedSession(endpoint, token, tlsFingerprint)
        return true
    }
    override fun saveSession(session: SavedSession): Boolean {
        value = session
        return true
    }
    override fun clear() {
        value = null
    }
}

private object WsNoopPairing : PairingOperations {
    override fun pairQr(qr: String, proof: PairingProof?): Bridge = error("unused")
    override fun pairLan(endpoint: String, password: String, fingerprint: String, proof: PairingProof?): Bridge = error("unused")
}

private object WsNoopUpdateHttp : UpdateHttpClient {
    override fun fetchText(url: String, connectTimeoutMs: Int, readTimeoutMs: Int): UpdateResponse = error("unused")
    override fun downloadTo(
        url: String,
        destination: java.io.File,
        connectTimeoutMs: Int,
        readTimeoutMs: Int,
        onProgress: (Long, Long) -> Unit,
    ): UpdateResponse = error("unused")
}

private class WsEmptyPrefs : SharedPreferences {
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
        override fun remove(key: String?) = apply { if (key != null) data.remove(key) }
        override fun clear() = apply { data.clear() }
        override fun commit(): Boolean = true
        override fun apply() = Unit
    }
    override fun registerOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) = Unit
    override fun unregisterOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) = Unit
}
