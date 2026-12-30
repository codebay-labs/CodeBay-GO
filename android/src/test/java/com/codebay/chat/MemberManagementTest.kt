package com.codebay.chat

import android.content.SharedPreferences
import com.codebay.chat.core.ChatTransport
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.MemberApiParsing
import com.codebay.chat.core.MemberBridgeActions
import com.codebay.chat.core.MemberConstants
import com.codebay.chat.core.MemberDetailDto
import com.codebay.chat.core.MemberDraft
import com.codebay.chat.core.MemberEditorMode
import com.codebay.chat.core.PairingOperations
import com.codebay.chat.core.ProfileDto
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.Screen
import com.codebay.chat.core.SessionStore
import com.codebay.chat.core.SyncConfirmAction
import com.codebay.chat.core.SyncPreviewBuilder
import com.codebay.chat.core.UpdateHttpClient
import com.codebay.chat.core.UpdateResponse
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

@OptIn(ExperimentalCoroutinesApi::class)
class MemberManagementTest {
    private val token = "a".repeat(64)
    private val fp = "b".repeat(64)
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

    @Test
    fun parsesMembersProfilesAndOptions() {
        val membersJson = Json.parse(
            """{"members":[{"id":"m1","group_id":"g1","group_name":"Team","group_kind":"group","profile_id":"p1","profile_overrides":{"model":true},"avatar":"portrait:2","handle":"bot-aaa111","name":"Builder","agent_kind":"claudeCode","model":"sonnet","thought_level":"high","permission_mode":"acceptEdits","kind":"exec","role_kind":"dev","remote":"","work_dir":"/workspace/my-app","role":"Build code","persona":"Be concise","skill_mode":"manual","skills":["go-test"],"auto_approve":true,"compact_percent":80,"billion_context":false,"enabled":true,"config_version":4}]}""",
        )
        val members = MemberApiParsing.parseMembers(membersJson)
        assertEquals(1, members.size)
        val m = members[0]
        assertEquals("bot-aaa111", m.handle)
        assertEquals(setOf("model"), m.profileOverrides)
        assertEquals(listOf("go-test"), m.skills)
        assertEquals("manual", m.skillMode)
        assertEquals(80, m.compactPercent)
        assertTrue(m.autoApprove)

        val profilesJson = Json.parse(
            """{"profiles":[{"id":"p1","handle":"bot-aaa111","name":"Builder","avatar":"portrait:2","agent_kind":"claudeCode","kind":"exec","role_kind":"dev","work_dir":"/workspace/my-app","skill_mode":"auto","billion_context":true}]}""",
        )
        val profiles = MemberApiParsing.parseProfiles(profilesJson)
        assertEquals(1, profiles.size)
        assertTrue(profiles[0].billionContext)

        val optionsJson = Json.parse(
            """{"remote":"","agent_kind":"claudeCode","work_dir":"/workspace/my-app","workspaces":[{"id":"w1","name":"api","path":"/workspace/api","remote":""}],"hosts":[{"host":"dev-server","connected":true}],"engines":[{"kind":"claudeCode","name":"Claude Code","installed":true}],"bili":{"context_engine":"builtin","effective_ready":true},"models":[{"value":"\"sonnet\"","name":"Sonnet"}],"thoughts":[{"value":"\"high\"","name":"High"}],"model_thoughts":{"\"opus\"":[{"value":"\"xhigh\"","name":"XHigh"}]},"modes":[{"value":"plan","name":"Plan"}],"current_mode":"plan","skills":[{"name":"go-test","description":"Run Go tests","scope":"user"}],"refreshed":true}""",
        )
        val options = MemberApiParsing.parseMemberOptions(optionsJson)
        assertEquals(1, options.workspaces.size)
        assertTrue(options.hosts[0].connected)
        assertTrue(options.bili.effectiveReady)
        assertEquals("builtin", options.bili.contextEngine)
        assertEquals(1, options.modelThoughts["\"opus\""]?.size)
        assertEquals("go-test", options.skills[0].name)
        assertTrue(options.refreshed)
    }

    @Test
    fun memberDisplayNameHandlesBlankStringsAndPathPreviewKeepsTail() {
        assertEquals("dev", MemberConstants.memberDisplayName("   ", " dev ", "m1"))
        assertEquals("m1", MemberConstants.memberDisplayName("\t", "  ", " m1 "))
        assertEquals("", MemberConstants.memberDisplayName(" ", "", " "))
        val member = MemberDetailDto(id = "m1", groupId = "g1", name = "   ", handle = " @helper-02 ")
        assertEquals("helper-02", member.label())
        assertEquals("…/backend/api", MemberConstants.pathPreview("/srv/workspace/backend/api"))
        assertEquals("backend/api", MemberConstants.pathPreview("backend/api"))
        val longPath = "/workspace/very-long-workspace-name/backend/api-service"
        val tail = MemberConstants.pathPreview(longPath, maxSegments = 2, maxChars = 20)
        assertTrue(tail.startsWith("…"))
        assertTrue(tail.endsWith("api-service"))
    }

    @Test
    fun syncPreviewBuilderMatchesDesktopSemantics() {
        val profile = ProfileDto(
            id = "p1",
            handle = "bot-111",
            name = "Builder",
            agentKind = "claudeCode",
            model = "sonnet",
            workDir = "",
            kind = "exec",
            roleKind = "dev",
            skillMode = "auto",
        )
        val linkedA = MemberDetailDto(
            id = "m1",
            groupId = "g1",
            groupName = "Alpha",
            profileId = "p1",
            profileOverrides = setOf("model"),
            handle = "bot-111",
            name = "Builder",
            agentKind = "claudeCode",
            model = "opus",
            workDir = "/workspace/a",
            kind = "exec",
            roleKind = "dev",
            skillMode = "auto",
        )
        val linkedB = MemberDetailDto(
            id = "m2",
            groupId = "g2",
            groupName = "Beta",
            profileId = "p1",
            profileOverrides = setOf("role"),
            handle = "bot-222",
            name = "Builder",
            agentKind = "claudeCode",
            model = "sonnet",
            workDir = "/workspace/b",
            role = "Custom",
            kind = "exec",
            roleKind = "dev",
            skillMode = "auto",
        )

        // OverwriteLinked skips empty profile workDir and reports affected member overrides.
        val draftProfile = MemberDraft.fromProfile(profile, MemberEditorMode.EditProfile, Screen.ProfileDetail)
            .copy(model = "sonnet", workDir = "")
        val overwrite = SyncPreviewBuilder.buildPreview(
            SyncConfirmAction.OverwriteLinked,
            draftProfile,
            profile,
            listOf(linkedA, linkedB),
        )
        assertEquals(2, overwrite.linkedCount)
        assertEquals(2, overwrite.overrides.size)
        assertFalse(overwrite.changedFields.contains("项目目录"))
        assertFalse(overwrite.changedFields.contains("directory"))

        // PushProfile reports changed fields, own overrides cleared, and other member overrides kept.
        val draftMember = MemberDraft.fromMember(linkedA, Screen.Group).copy(model = "opus")
        val push = SyncPreviewBuilder.buildPreview(
            SyncConfirmAction.PushProfile,
            draftMember,
            profile,
            listOf(linkedA, linkedB),
        )
        assertEquals(1, push.otherCount)
        assertEquals(1, push.ownOverrides.size)
        assertEquals(1, push.otherOverrides.size)
        assertTrue(push.changedFields.isNotEmpty())

        // FollowProfile restores own overridden fields.
        val follow = SyncPreviewBuilder.buildPreview(
            SyncConfirmAction.FollowProfile,
            draftMember,
            profile,
            listOf(linkedA, linkedB),
        )
        assertEquals(push.ownOverrides, follow.changedFields)
    }

    @Test
    fun bridgeActionDispatchAndWriteActionGuards() {
        val calls = mutableListOf<Pair<String, Map<String, Any?>?>>()
        val req: (String, Map<String, Any?>?) -> JValue = { path, payload ->
            calls.add(path to payload)
            Json.parse("""{"ok":true}""")
        }
        val enc: (String) -> String = { it.replace(" ", "%20").replace("\"", "%22") }

        MemberBridgeActions.dispatch(
            "member_options",
            mapOf("remote" to "dev server", "agent_kind" to "claudeCode", "model" to "\"opus\"", "refresh" to true),
            req,
            enc,
        )
        assertEquals(
            "member-options?remote=dev%20server&agent_kind=claudeCode&model=%22opus%22&refresh=1",
            calls.last().first,
        )
        assertNull(calls.last().second)

        MemberBridgeActions.dispatch("dm_profile", mapOf("profile_id" to "p1"), req, enc)
        assertEquals("dm", calls.last().first)
        assertEquals("p1", calls.last().second?.get("profile_id"))

        // Every write action must be classified as non-retryable in MemberBridgeActions.WRITE_ACTIONS.
        val expectedWrites = setOf(
            "member_add", "member_update", "member_delete", "member_enabled",
            "member_reset", "member_copy", "profile_save", "profile_delete",
            "profile_duplicate", "profile_promote", "profile_sync", "profile_unlink", "dm_profile",
        )
        assertEquals(expectedWrites, MemberBridgeActions.WRITE_ACTIONS)
    }

    @Test
    fun controllerDuplicateSwitchesCopyAndProtectsHandleAndErrors() {
        val sessions = StaticSessions(SavedSession(endpoint, token, fp))
        val actionsSeen = mutableListOf<Pair<String, Map<String, Any?>>>()
        var nextStatus: Int? = null
        var lastCopiedPayload: Map<String, Any?>? = null

        val transport = ChatTransport { _, action, args ->
            nextStatus?.let { status ->
                nextStatus = null
                throw HttpFailure(status)
            }
            actionsSeen.add(action to args)
            when (action) {
                "inbox" -> Json.parse(
                    """{"groups":[{"id":"g1","kind":"group","name":"Team","members":[{"id":"m1","profile_id":"p1","handle":"bot-111","name":"Builder","agent_kind":"claudeCode"}],"topics":{"unused":[]}}],"topics":{"g1":[{"id":"t1","title":"Main","is_main":true}]},"previews":{}}""".replace(
                        ""","topics":{"unused":[]}""",
                        "",
                    ),
                )
                "profiles" -> Json.parse(
                    """{"profiles":[{"id":"p1","handle":"bot-111","name":"Builder","agent_kind":"claudeCode","work_dir":"/workspace/app","kind":"exec"}]}""",
                )
                "members" -> Json.parse(
                    """{"members":[{"id":"m1","group_id":"g1","group_name":"Team","profile_id":"p1","profile_overrides":{"model":true},"handle":"bot-111","name":"Builder","agent_kind":"claudeCode","model":"opus","work_dir":"/workspace/app","enabled":true}]}""",
                )
                "member_options" -> Json.parse(
                    """{"workspaces":[],"hosts":[],"engines":[{"kind":"claudeCode","name":"Claude Code","installed":true}],"bili":{"effective_ready":true},"models":[],"thoughts":[],"modes":[],"skills":[]}""",
                )
                "profile_duplicate" -> Json.parse(
                    """{"id":"p2","handle":"bot-222","name":"Builder (Copy)","agent_kind":"claudeCode","work_dir":"/workspace/app","kind":"exec"}""",
                )
                "member_copy" -> {
                    lastCopiedPayload = args
                    Json.parse(
                        """{"id":"m2","group_id":"g2","group_name":"Beta","profile_id":"","handle":"bot-333","name":"Builder","agent_kind":"claudeCode","work_dir":"/workspace/app","enabled":true}""",
                    )
                }
                "profile_save" -> Json.parse(
                    """{"id":"p2","handle":"bot-222","name":"Builder Copy Edited","agent_kind":"claudeCode","work_dir":"/workspace/app","kind":"exec"}""",
                )
                "profile_sync" -> Json.parse(
                    """{"profile":{"id":"p1","handle":"bot-111","name":"Builder","agent_kind":"claudeCode","work_dir":"/workspace/app","kind":"exec"},"count":1}""",
                )
                "profile_unlink" -> Json.parse("""{"count":1}""")
                "profile_promote" -> Json.parse(
                    """{"profile":{"id":"p9","handle":"bot-111","name":"Builder","agent_kind":"claudeCode","kind":"exec"},"member":{"id":"m1","group_id":"g1","group_name":"Team","profile_id":"p9","handle":"bot-111","name":"Builder","agent_kind":"claudeCode","work_dir":"/workspace/app","enabled":true}}""",
                )
                "member_enabled", "member_reset", "member_delete", "profile_delete" -> Json.parse("""{"ok":true}""")
                "member_update" -> Json.parse(
                    """{"member":{"id":"m1","group_id":"g1","group_name":"Team","profile_id":"p1","handle":"bot-111","name":"Builder","agent_kind":"claudeCode","work_dir":"/workspace/app","enabled":true},"endpoint_changed":false}""",
                )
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

        vm.openContacts()
        settle()
        assertEquals(1, vm.state.memberMgmt.profiles.size)
        assertEquals(1, vm.state.memberMgmt.members.size)

        // Open EditProfile, attempt handle immutability preservation, duplicate & confirm editor switches to p2.
        val orig = vm.state.memberMgmt.profiles.first()
        vm.memberActions.openEditProfile(orig, Screen.Contacts)
        settle()
        vm.memberActions.updateDraft { it.copy(originalHandle = "tampered", name = "Edited") }
        assertEquals("bot-111", vm.state.memberMgmt.editor?.originalHandle)

        vm.memberActions.duplicateProfile(orig.id, switchEditor = true)
        settle()
        assertEquals("p2", vm.state.memberMgmt.editor?.profileId)
        assertEquals("bot-222", vm.state.memberMgmt.editor?.originalHandle)
        assertEquals("p2", vm.state.memberMgmt.selectedProfileId)

        // Save switches only p2, never p1.
        vm.memberActions.updateDraft { it.copy(name = "Builder Copy Edited") }
        vm.memberActions.saveEditor()
        settle()
        val saveCall = actionsSeen.last { it.first == "profile_save" }.second
        assertEquals("p2", saveCall["id"])

        // Copy member to another group leaves decoupling server-side.
        val m1 = vm.state.memberMgmt.members.first()
        vm.memberActions.copyMemberToGroup(m1, "g2")
        settle()
        assertNotNull(lastCopiedPayload)
        assertEquals("g1", lastCopiedPayload?.get("source_group_id"))
        assertEquals("g2", lastCopiedPayload?.get("target_group_id"))

        // Sync overwrite, unlink, promote, toggle enabled, reset.
        vm.memberActions.openEditProfile(orig, Screen.Contacts)
        settle()
        vm.memberActions.requestSyncConfirm(SyncConfirmAction.OverwriteLinked)
        vm.memberActions.confirmSync()
        settle()
        assertTrue(actionsSeen.any { it.first == "profile_sync" })

        vm.memberActions.unlinkAllProfileMembers("p1")
        settle()
        assertTrue(actionsSeen.any { it.first == "profile_unlink" })

        vm.memberActions.promoteMember(m1)
        settle()
        assertTrue(actionsSeen.any { it.first == "profile_promote" })

        vm.memberActions.toggleMemberEnabled(m1)
        settle()
        assertTrue(actionsSeen.any { it.first == "member_enabled" })

        vm.memberActions.confirmResetMember("g1", "m1", "")
        settle()
        assertTrue(actionsSeen.any { it.first == "member_reset" })

        // Non-401 error never clears saved pairing credentials.
        nextStatus = 503
        vm.memberActions.ensureDirectoryLoaded(force = true)
        settle()
        assertNotNull(sessions.saved)
        assertTrue(vm.state.memberMgmt.error.isNotEmpty())

        // 401 clears saved pairing credentials.
        nextStatus = 401
        vm.memberActions.ensureDirectoryLoaded(force = true)
        settle()
        assertNull(sessions.saved)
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
