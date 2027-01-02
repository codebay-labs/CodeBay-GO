package com.codebay.chat

import android.content.SharedPreferences
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.TurnPresentation
import com.codebay.chat.core.ToolWindows
import com.codebay.chat.core.ChatTransport
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Json
import com.codebay.chat.core.PairingOperations
import com.codebay.chat.core.RuntimeConfirmKind
import com.codebay.chat.core.RuntimeSheet
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.Screen
import com.codebay.chat.core.SessionStore
import com.codebay.chat.core.UpdateHttpClient
import com.codebay.chat.core.UpdateResponse
import java.io.File
import java.io.IOException
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.TestDispatcher
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.setMain
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class MobileUiLogicTest {
    private val token = "a".repeat(64)
    private val fp = "b".repeat(64)
    private val endpoint = "https://relay.example.com/r/device-12345678"
    private lateinit var dispatcher: TestDispatcher

    private val runtimeJson = """
        {
          "running_count": 1,
          "topics": {
            "t1": {
              "group_id": "g1",
              "paused": false,
              "members": {
                "m1": {
                  "state": "running",
                  "queued": 2,
                  "queue": [
                    {"id": "q1", "text": "first task", "images": 0},
                    {"id": "q2", "text": "second task", "images": 0}
                  ]
                }
              }
            }
          },
          "remote": [],
          "pending": [],
          "updated_at": 1700000200000
        }
    """.trimIndent()

    private val inboxJson = """
        {
          "groups": [
            {
              "id": "g1",
              "kind": "group",
              "name": "Engineering",
              "members": [
                {"id": "m1", "handle": "dev", "name": "Builder", "enabled": true}
              ]
            }
          ],
          "topics": {"g1": [{"id": "t1", "title": "Main", "is_main": true}]},
          "previews": {}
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

    private fun makeVm(
        updateHttp: UpdateHttpClient = NoUpdateHttp,
        prefs: UiEmptyPrefs = UiEmptyPrefs(),
        messageCall: ((String, Map<String, Any?>) -> String?)? = null,
    ): ChatViewModel {
        val vm = ChatViewModel(
            prefs,
            UiStaticSessions(SavedSession(endpoint, token, fp)),
            null,
            null,
            null,
            null,
            updateHttp,
            ChatTransport { _, action, args ->
                val supplied = messageCall?.invoke(action, args)
                if (supplied != null) Json.parse(supplied) else when (action) {
                    "inbox" -> Json.parse(inboxJson)
                    "runtime" -> Json.parse(runtimeJson)
                    else -> Json.parse("""{"ok":true}""")
                }
            },
            UiNoopPairing,
            { it() },
            dispatcher,
            null,
        )
        settle()
        return vm
    }

    @Test
    fun accountScreensKeepReturnHierarchyAndUpdateCheckTimestamp() {
        val vm = makeVm(ManifestUpdateHttp)
        vm.openMe()
        assertEquals(Screen.Me, vm.state.screen)
        vm.openConnectionSettings()
        assertEquals(Screen.ConnectionSettings, vm.state.screen)
        vm.openManualRelay()
        assertEquals(Screen.ManualRelay, vm.state.screen)
        assertTrue(vm.goBack())
        assertEquals(Screen.ConnectionSettings, vm.state.screen)
        assertTrue(vm.goBack())
        assertEquals(Screen.Me, vm.state.screen)

        vm.openAboutUpdate()
        assertEquals(Screen.AboutUpdate, vm.state.screen)
        vm.openUpdateProxy()
        assertEquals(Screen.UpdateProxy, vm.state.screen)
        assertTrue(vm.goBack())
        assertEquals(Screen.AboutUpdate, vm.state.screen)
        assertTrue(vm.goBack())
        assertEquals(Screen.Me, vm.state.screen)

        vm.checkUpdate(manual = true)
        settle()
        assertNotNull(vm.state.update.info)
        assertTrue(vm.state.update.lastCheckedAt > 0L)
        assertEquals(true, vm.state.backgroundSyncEnabled)
    }

    @Test
    fun runtimeMemberPanelQueueAndResetConfirmAreReachable() {
        val vm = makeVm()
        vm.openGroup("g1")
        settle()
        vm.runtimeActions.openActions("g1", "t1")
        assertEquals(RuntimeSheet.Actions, vm.state.runtime.sheet)
        vm.runtimeActions.openMemberActions("g1", "t1", "m1")
        assertEquals(RuntimeSheet.Member, vm.state.runtime.sheet)
        assertEquals("m1", vm.state.runtime.sheetMemberId)
        vm.runtimeActions.openQueue("g1", "t1", "m1")
        assertEquals(RuntimeSheet.Queue, vm.state.runtime.sheet)
        assertTrue(vm.goBack())
        assertEquals(RuntimeSheet.None, vm.state.runtime.sheet)

        vm.runtimeActions.openMemberActions("g1", "t1", "m1")
        vm.runtimeActions.requestResetMember("g1", "t1", "m1")
        assertEquals(RuntimeConfirmKind.ResetMember, vm.state.runtime.confirm?.kind)
        vm.runtimeActions.confirm()
        settle()
        assertEquals(null, vm.state.runtime.confirm)
    }

    @Test
    fun actualMessageFlowReplacesNarrationAndLoadsDetailsOnlyWhenRequested() {
        val prefs = UiEmptyPrefs()
        var row = """{"id":42,"kind":"member","status":"running","text":"First public update","tool_count":0}"""
        val toolCalls = mutableListOf<Map<String, Any?>>()
        val vm = makeVm(prefs = prefs) { action, args ->
            when (action) {
                "messages" -> """{"messages":[$row],"has_more":false}"""
                "tools" -> {
                    toolCalls += args.toMap()
                    if (args["before"] == null) """{"tools":[{"name":"second","status":"completed"},{"name":"third","status":"failed"}],"total":3,"start":1,"has_more":true}"""
                    else """{"tools":[{"name":"first","status":"completed"}],"total":3,"start":0,"has_more":false}"""
                }
                else -> null
            }
        }
        vm.openGroup("g1")
        settle()
        val key = ChatHelpers.currentChatKey(vm.state)
        fun latest() = vm.state.pages.getValue(key).list.single { it.id == 42L }
        fun refresh(next: String) {
            row = next
            vm.loadMessages(force = true)
            settle()
        }
        assertEquals(false, vm.state.showExecutionDetails)
        assertTrue(vm.state.openTools.isEmpty())
        assertEquals("First public update", TurnPresentation.visibleText(latest()))
        refresh("""{"id":42,"kind":"member","status":"running","text":"","progress_text":"First public update","tool_count":1}""")
        assertEquals("First public update", TurnPresentation.visibleText(latest()))
        refresh("""{"id":42,"kind":"member","status":"running","text":"Second update","progress_text":"First public update","tool_count":2}""")
        assertEquals("Second update", TurnPresentation.visibleText(latest()))
        refresh("""{"id":42,"kind":"member","status":"running","text":"","progress_text":"Second update","tool_count":3}""")
        assertEquals("Second update", TurnPresentation.visibleText(latest()))
        refresh("""{"id":42,"kind":"member","status":"done","text":"Final result","progress_text":"Second update","tool_count":3}""")
        assertEquals("Final result", TurnPresentation.visibleText(latest()))
        assertTrue(toolCalls.isEmpty())
        val toolKey = "$key:42"
        vm.toggleTool(toolKey, 42)
        settle()
        assertEquals(true, vm.state.openTools[toolKey])
        assertEquals(1, toolCalls.size)
        assertEquals(null, toolCalls.single()["before"])
        assertEquals(listOf(1, 2), latest().tools.map { it.seq })
        assertEquals(1, ToolWindows.nextLoadCursor(latest()))
        vm.loadOlderTools(42)
        settle()
        assertEquals(1, toolCalls.last()["before"])
        assertEquals(listOf(0, 1, 2), latest().tools.map { it.seq })
        assertEquals(null, ToolWindows.nextLoadCursor(latest()))
        assertEquals(1, TurnPresentation.failedTools(latest()).size)
        vm.toggleTool(toolKey, 42)
        settle()
        assertEquals(false, vm.state.openTools[toolKey])
        assertEquals(2, toolCalls.size)
        vm.setShowExecutionDetails(true)
        assertTrue(vm.state.showExecutionDetails)
        assertTrue(makeVm(prefs = prefs).state.showExecutionDetails)
    }

    private object ManifestUpdateHttp : UpdateHttpClient {
        override fun fetchText(url: String, connectTimeoutMs: Int, readTimeoutMs: Int): UpdateResponse =
            UpdateResponse(
                status = 200,
                contentType = "application/json",
                text = """{"version":"9.9.9","version_code":99999,"apk":"CodeBay-9.9.9-android.apk","sha256":"${"d".repeat(64)}","notes":"notes"}""",
            )

        override fun downloadTo(
            url: String,
            destination: File,
            connectTimeoutMs: Int,
            readTimeoutMs: Int,
            onProgress: (Long, Long) -> Unit,
        ): UpdateResponse = throw IOException("unused")
    }

    private object NoUpdateHttp : UpdateHttpClient {
        override fun fetchText(url: String, connectTimeoutMs: Int, readTimeoutMs: Int): UpdateResponse =
            throw IOException("unused")

        override fun downloadTo(
            url: String,
            destination: File,
            connectTimeoutMs: Int,
            readTimeoutMs: Int,
            onProgress: (Long, Long) -> Unit,
        ): UpdateResponse = throw IOException("unused")
    }

    private object UiNoopPairing : PairingOperations {
        override fun pairQr(qr: String, proof: PairingProof?): Bridge = error("unused")
        override fun pairLan(endpoint: String, password: String, fingerprint: String, proof: PairingProof?): Bridge = error("unused")
    }

    private class UiStaticSessions(private var saved: SavedSession?) : SessionStore {
        override fun load(): SavedSession? = saved
        override fun save(endpoint: String, token: String, tlsFingerprint: String?): Boolean {
            saved = SavedSession(endpoint, token, tlsFingerprint)
            return true
        }
        override fun saveSession(session: SavedSession): Boolean {
            saved = session
            return true
        }
        override fun clear() {
            saved = null
        }
    }

    private class UiEmptyPrefs : SharedPreferences {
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
