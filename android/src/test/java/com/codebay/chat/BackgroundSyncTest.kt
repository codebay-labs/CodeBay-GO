package com.codebay.chat

import android.content.SharedPreferences
import com.codebay.chat.core.BackgroundSyncHost
import com.codebay.chat.core.BackgroundSyncPolicy
import com.codebay.chat.core.ChatTransport
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.MessageDto
import com.codebay.chat.core.PageState
import com.codebay.chat.core.RuntimeMemberDto
import com.codebay.chat.core.RuntimePendingDto
import com.codebay.chat.core.RuntimeSnapshotDto
import com.codebay.chat.core.RuntimeTopicDto
import com.codebay.chat.core.RuntimeUiState
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.Screen
import com.codebay.chat.core.SessionLoadResult
import com.codebay.chat.core.SessionStore
import com.codebay.chat.core.UpdateHttpClient
import com.codebay.chat.core.UpdateResponse
import com.codebay.chat.core.Variant
import java.io.File
import java.io.IOException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.StandardTestDispatcher
import kotlinx.coroutines.test.resetMain
import kotlinx.coroutines.test.setMain
import org.junit.After
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class BackgroundSyncTest {
    private val dispatcher = StandardTestDispatcher()
    private val endpoint = "https://relay.example.com/r/device-12345678"
    private val token = "a".repeat(64)
    private val fingerprint = "b".repeat(64)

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

    private fun advance(ms: Long) {
        dispatcher.scheduler.advanceTimeBy(ms)
        dispatcher.scheduler.runCurrent()
    }

    private class MemoryPrefs : SharedPreferences {
        val values = linkedMapOf<String, Any?>()
        override fun getAll(): MutableMap<String, *> = values
        override fun getString(key: String?, defValue: String?): String? = values[key] as? String ?: defValue
        override fun getStringSet(key: String?, defValues: MutableSet<String>?): MutableSet<String>? = defValues
        override fun getInt(key: String?, defValue: Int): Int = values[key] as? Int ?: defValue
        override fun getLong(key: String?, defValue: Long): Long = values[key] as? Long ?: defValue
        override fun getFloat(key: String?, defValue: Float): Float = values[key] as? Float ?: defValue
        override fun getBoolean(key: String?, defValue: Boolean): Boolean = values[key] as? Boolean ?: defValue
        override fun contains(key: String?): Boolean = values.containsKey(key)
        override fun edit(): SharedPreferences.Editor = EditorImpl(values)
        override fun registerOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) = Unit
        override fun unregisterOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) = Unit

        private class EditorImpl(private val target: MutableMap<String, Any?>) : SharedPreferences.Editor {
            private val pending = linkedMapOf<String, Any?>()
            override fun putString(key: String?, value: String?): SharedPreferences.Editor = apply { if (key != null) pending[key] = value }
            override fun putStringSet(key: String?, values: MutableSet<String>?): SharedPreferences.Editor = this
            override fun putInt(key: String?, value: Int): SharedPreferences.Editor = apply { if (key != null) pending[key] = value }
            override fun putLong(key: String?, value: Long): SharedPreferences.Editor = apply { if (key != null) pending[key] = value }
            override fun putFloat(key: String?, value: Float): SharedPreferences.Editor = apply { if (key != null) pending[key] = value }
            override fun putBoolean(key: String?, value: Boolean): SharedPreferences.Editor = apply { if (key != null) pending[key] = value }
            override fun remove(key: String?): SharedPreferences.Editor = apply { if (key != null) pending[key] = null }
            override fun clear(): SharedPreferences.Editor = apply { target.clear() }
            override fun commit(): Boolean { apply(); return true }
            override fun apply() {
                for ((k, v) in pending) {
                    if (v == null) target.remove(k) else target[k] = v
                }
                pending.clear()
            }
        }
    }

    private class FakeSessions(var saved: SavedSession?) : SessionStore {
        override fun load(): SavedSession? = saved
        override fun loadForRestore(): SessionLoadResult =
            saved?.let { SessionLoadResult.Loaded(it) } ?: SessionLoadResult.Empty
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

    private object NoUpdateHttp : UpdateHttpClient {
        override fun fetchText(url: String, connectTimeoutMs: Int, readTimeoutMs: Int): UpdateResponse =
            UpdateResponse(404, "")
        override fun downloadTo(
            url: String,
            destination: File,
            connectTimeoutMs: Int,
            readTimeoutMs: Int,
            onProgress: (Long, Long) -> Unit,
        ): UpdateResponse = throw IOException("unused")
    }

    private object NoPairing : com.codebay.chat.core.PairingOperations {
        override fun pairQr(qr: String, proof: PairingProof?): Bridge = throw IOException("unused")
        override fun pairLan(endpoint: String, password: String, fingerprint: String, proof: PairingProof?): Bridge =
            throw IOException("unused")
    }

    private class FakeKeepAliveHost : BackgroundSyncHost {
        val events = mutableListOf<Pair<Boolean, Int>>()
        var active: Boolean = false
        var runningCount: Int = 0
        override fun setKeepAlive(active: Boolean, runningCount: Int) {
            this.active = active
            this.runningCount = runningCount
            events += active to runningCount
        }
    }

    private fun inboxJson(previewId: Long = 1L, previewText: String = "Initial"): String = """
        {
          "self_avatar": "",
          "groups": [
            {
              "id": "g1",
              "kind": "group",
              "name": "Engineering",
              "members": [
                {"id": "m1", "handle": "dev", "name": "Dev", "enabled": true}
              ]
            }
          ],
          "topics": {
            "g1": [
              {"id": "t-main", "title": "Main", "is_main": true, "status": "open", "created_at": 100, "updated_at": 100},
              {"id": "t-old", "title": "Old", "is_main": false, "status": "open", "created_at": 90, "updated_at": 90}
            ]
          },
          "previews": {
            "t-main": {"id": $previewId, "text": "$previewText", "created_at": ${1000L + previewId}}
          }
        }
    """.trimIndent()

    private fun messagesJson(vararg items: Triple<Long, String, String>): String {
        val body = items.joinToString(",") { (id, text, status) ->
            """{"id":$id,"sender":"Dev","kind":"agent","text":"$text","status":"$status","created_at":${1000L + id}}"""
        }
        return """{"messages":[$body],"has_more":false}"""
    }

    private fun runtimeJson(memberState: String, runningCount: Int = if (memberState == "running") 1 else 0): String = """
        {
          "running_count": $runningCount,
          "topics": {
            "t-main": {
              "group_id": "g1",
              "paused": false,
              "members": {
                "m1": {"state": "$memberState", "queued": 0}
              }
            }
          },
          "remote": [],
          "pending": [],
          "updated_at": 1000
        }
    """.trimIndent()

    private fun createVm(
        transport: ChatTransport,
        host: FakeKeepAliveHost = FakeKeepAliveHost(),
        prefs: MemoryPrefs = MemoryPrefs(),
        clock: () -> Long,
    ): ChatViewModel {
        val vm = ChatViewModel(
            prefs,
            FakeSessions(SavedSession(endpoint, token, fingerprint)),
            null,
            null,
            null,
            null,
            NoUpdateHttp,
            transport,
            NoPairing,
            { it() },
            dispatcher,
            null,
            host,
            clock,
        )
        settle()
        return vm
    }

    @Test
    fun policyTracksActiveWorkGraceWindowAndHardCap() {
        val runningState = ChatUiState(
            runtime = RuntimeUiState(
                snapshots = mapOf(
                    "g1" to RuntimeSnapshotDto(
                        runningCount = 1,
                        topics = mapOf(
                            "t-main" to RuntimeTopicDto(
                                groupId = "g1",
                                members = mapOf("m1" to RuntimeMemberDto(state = "running")),
                            ),
                        ),
                    ),
                ),
            ),
            pages = mapOf(
                "group:g1" to PageState(
                    loaded = true,
                    list = listOf(MessageDto(id = 1, status = "running")),
                ),
            ),
        )
        assertEquals(1, BackgroundSyncPolicy.runningWorkCount(runningState))
        assertTrue(BackgroundSyncPolicy.hasActiveWork(runningState))

        val pendingState = ChatUiState(
            runtime = RuntimeUiState(
                snapshots = mapOf(
                    "g1" to RuntimeSnapshotDto(
                        pending = listOf(
                            RuntimePendingDto(
                                groupId = "g1",
                                topicId = "t-main",
                                memberId = "m1",
                                kind = "permission",
                                requestId = 10L,
                            ),
                        ),
                    ),
                ),
            ),
        )
        assertTrue(BackgroundSyncPolicy.hasActiveWork(pendingState))

        val bgStart = 10_000L
        assertFalse(
            BackgroundSyncPolicy.shouldSyncInBackground(
                active = true,
                unpairing = false,
                enabled = true,
                backgroundSince = 0L,
                lastActiveWorkAt = 0L,
                hasActiveWork = true,
                now = bgStart,
            ),
        )
        assertFalse(
            BackgroundSyncPolicy.shouldSyncInBackground(
                active = true,
                unpairing = false,
                enabled = false,
                backgroundSince = bgStart,
                lastActiveWorkAt = bgStart,
                hasActiveWork = true,
                now = bgStart + 1_000L,
            ),
        )
        assertTrue(
            BackgroundSyncPolicy.shouldSyncInBackground(
                active = true,
                unpairing = false,
                enabled = true,
                backgroundSince = bgStart,
                lastActiveWorkAt = bgStart,
                hasActiveWork = false,
                now = bgStart + BackgroundSyncPolicy.BACKGROUND_IDLE_GRACE_MS - 1L,
            ),
        )
        assertFalse(
            BackgroundSyncPolicy.shouldSyncInBackground(
                active = true,
                unpairing = false,
                enabled = true,
                backgroundSince = bgStart,
                lastActiveWorkAt = bgStart,
                hasActiveWork = false,
                now = bgStart + BackgroundSyncPolicy.BACKGROUND_IDLE_GRACE_MS,
            ),
        )
        assertTrue(
            BackgroundSyncPolicy.shouldSyncInBackground(
                active = true,
                unpairing = false,
                enabled = true,
                backgroundSince = bgStart,
                lastActiveWorkAt = bgStart,
                hasActiveWork = true,
                now = bgStart + BackgroundSyncPolicy.BACKGROUND_IDLE_GRACE_MS + 60_000L,
            ),
        )
        assertFalse(
            BackgroundSyncPolicy.shouldSyncInBackground(
                active = true,
                unpairing = false,
                enabled = true,
                backgroundSince = bgStart,
                lastActiveWorkAt = bgStart,
                hasActiveWork = true,
                now = bgStart + BackgroundSyncPolicy.BACKGROUND_MAX_ACTIVE_MS,
            ),
        )

        assertEquals(BackgroundSyncPolicy.FOREGROUND_ACTIVE_POLL_MS, BackgroundSyncPolicy.pollIntervalMs(true, false, true))
        assertEquals(BackgroundSyncPolicy.FOREGROUND_IDLE_POLL_MS, BackgroundSyncPolicy.pollIntervalMs(true, false, false))
        assertEquals(BackgroundSyncPolicy.BACKGROUND_ACTIVE_POLL_MS, BackgroundSyncPolicy.pollIntervalMs(false, true, true))
        assertEquals(BackgroundSyncPolicy.BACKGROUND_GRACE_POLL_MS, BackgroundSyncPolicy.pollIntervalMs(false, true, false))
        assertEquals(BackgroundSyncPolicy.BACKGROUND_SLEEP_POLL_MS, BackgroundSyncPolicy.pollIntervalMs(false, false, false))
    }

    @Test
    fun backgroundSyncKeepsUpdatingChatWithoutMarkingReadOrOffline() {
        var nowMs = 1_000L
        var step = 0
        var failMessages = false
        val host = FakeKeepAliveHost()
        val transport = ChatTransport { _, action, _ ->
            when (action) {
                "inbox" -> Json.parse(inboxJson(previewId = 1L, previewText = "Start"))
                "runtime" -> Json.parse(runtimeJson(if (step >= 2) "idle" else "running"))
                "messages" -> {
                    if (failMessages) throw IOException("transient background failure")
                    step += 1
                    when (step) {
                        1 -> Json.parse(messagesJson(Triple(1L, "Start", "running")))
                        2 -> Json.parse(
                            messagesJson(
                                Triple(1L, "Start", "done"),
                                Triple(2L, "Streaming in bg", "running"),
                            ),
                        )
                        else -> Json.parse(
                            messagesJson(
                                Triple(1L, "Start", "done"),
                                Triple(2L, "Finished in bg", "done"),
                            ),
                        )
                    }
                }
                else -> Json.parse("""{"ok":true}""")
            }
        }
        val vm = createVm(transport, host = host, clock = { nowMs })
        vm.onForegroundChanged(true)
        vm.openGroup("g1")
        settle()
        assertEquals(listOf(1L), vm.state.pages["group:g1"]?.list?.map { it.id })
        assertEquals(1L, vm.state.seen["group:g1"])

        // Enter background while work is running: keep-alive turns on and polls keep fetching.
        vm.onPrepareBackground()
        vm.onForegroundChanged(false)
        assertTrue(host.active)
        assertEquals(1, host.runningCount)

        nowMs += BackgroundSyncPolicy.BACKGROUND_ACTIVE_POLL_MS
        advance(BackgroundSyncPolicy.BACKGROUND_ACTIVE_POLL_MS)
        assertEquals(listOf(1L, 2L), vm.state.pages["group:g1"]?.list?.map { it.id })
        assertEquals("Streaming in bg", vm.state.pages["group:g1"]?.list?.lastOrNull()?.text)
        // Messages pulled in background must not advance seen until user returns to foreground.
        assertEquals(1L, vm.state.seen["group:g1"])

        // Transient IO errors in background must not flip foreground UI to Offline.
        failMessages = true
        nowMs += BackgroundSyncPolicy.BACKGROUND_ACTIVE_POLL_MS
        advance(BackgroundSyncPolicy.BACKGROUND_ACTIVE_POLL_MS)
        assertEquals(Variant.Normal, vm.state.variant)

        // Recovery in background pulls the completed result.
        failMessages = false
        nowMs += BackgroundSyncPolicy.BACKGROUND_ACTIVE_POLL_MS
        advance(BackgroundSyncPolicy.BACKGROUND_ACTIVE_POLL_MS)
        assertEquals("Finished in bg", vm.state.pages["group:g1"]?.list?.lastOrNull()?.text)
        assertEquals(1L, vm.state.seen["group:g1"])

        // Returning to foreground stops keep-alive and marks the latest message read immediately.
        vm.onForegroundChanged(true)
        settle()
        assertFalse(host.active)
        assertEquals(2L, vm.state.seen["group:g1"])
    }

    @Test
    fun resumeInterruptsStaleInflightMessageAndRuntimeRequests() {
        var nowMs = 1_000L
        var msgCall = 0
        var runtimeCall = 0
        val staleMsgGate = CompletableDeferred<Unit>()
        val staleRuntimeGate = CompletableDeferred<Unit>()
        val transport = ChatTransport { _, action, _ ->
            when (action) {
                "inbox" -> Json.parse(inboxJson(previewId = 1L, previewText = "Hello"))
                "runtime" -> {
                    runtimeCall += 1
                    if (runtimeCall == 1) {
                        staleRuntimeGate.await()
                        Json.parse(runtimeJson("running", 1))
                    } else {
                        Json.parse(runtimeJson("idle", 0))
                    }
                }
                "messages" -> {
                    msgCall += 1
                    if (msgCall == 1) {
                        staleMsgGate.await()
                        Json.parse(messagesJson(Triple(1L, "Stale", "running")))
                    } else {
                        Json.parse(
                            messagesJson(
                                Triple(1L, "Hello", "done"),
                                Triple(2L, "Fresh after resume", "done"),
                            ),
                        )
                    }
                }
                else -> Json.parse("""{"ok":true}""")
            }
        }
        val vm = createVm(transport, clock = { nowMs })
        vm.onForegroundChanged(true)
        vm.openGroup("g1")
        settle()
        assertTrue(vm.state.pages["group:g1"]?.busy == true)

        // Go background with stale in-flight requests, then come back to foreground.
        vm.onForegroundChanged(false)
        nowMs += 500L
        vm.onForegroundChanged(true)
        settle()

        // New requests ran immediately without waiting for stale ones to time out.
        assertTrue("expected fresh messages request, got $msgCall", msgCall >= 2)
        assertTrue("expected fresh runtime request, got $runtimeCall", runtimeCall >= 2)
        assertEquals("Fresh after resume", vm.state.pages["group:g1"]?.list?.lastOrNull()?.text)
        assertEquals("idle", vm.state.runtime.snapshots["g1"]?.topics?.get("t-main")?.members?.get("m1")?.state)
        assertFalse(vm.state.pages["group:g1"]?.busy == true)

        // Even if the stale requests complete late, they must not overwrite fresh state.
        staleMsgGate.complete(Unit)
        staleRuntimeGate.complete(Unit)
        settle()
        assertEquals("Fresh after resume", vm.state.pages["group:g1"]?.list?.lastOrNull()?.text)
        assertEquals("idle", vm.state.runtime.snapshots["g1"]?.topics?.get("t-main")?.members?.get("m1")?.state)
    }

    @Test
    fun resumeOnHomeRefreshesInboxImmediatelyWithoutWaitingSixTicks() {
        var nowMs = 1_000L
        var inboxCalls = 0
        val transport = ChatTransport { _, action, _ ->
            when (action) {
                "inbox" -> {
                    inboxCalls += 1
                    Json.parse(inboxJson(previewId = inboxCalls.toLong(), previewText = "Inbox #$inboxCalls"))
                }
                "runtime" -> Json.parse(runtimeJson("idle", 0))
                else -> Json.parse("""{"ok":true}""")
            }
        }
        val vm = createVm(transport, clock = { nowMs })
        assertEquals(Screen.Home, vm.state.screen)
        val initialCalls = inboxCalls
        vm.onForegroundChanged(true)
        settle()
        assertEquals(initialCalls + 1, inboxCalls)

        vm.onForegroundChanged(false)
        nowMs += 1_000L
        vm.onForegroundChanged(true)
        settle()
        assertEquals(initialCalls + 2, inboxCalls)
        assertEquals("Inbox #${initialCalls + 2}", vm.state.convs.firstOrNull { it.type == "group" }?.preview)
    }

    @Test
    fun resumeRespectsSearchAnchorAndHostLifecycle() {
        var nowMs = 1_000L
        var msgCalls = 0
        val host = FakeKeepAliveHost()
        val transport = ChatTransport { _, action, _ ->
            when (action) {
                "inbox" -> Json.parse(inboxJson(previewId = 1L, previewText = "Main"))
                "runtime" -> Json.parse(runtimeJson("idle", 0))
                "workspace_search" -> Json.parse(
                    """{"query":"needle","hits":[{"topic_id":"t-old","topic_title":"Old","message_id":42,"sender":"Dev","snippet":"found needle here"}]}""",
                )
                "message_context" -> Json.parse(
                    """{"target_id":42,"target_found":true,"has_more":true,"has_newer":true,"messages":[{"id":41,"sender":"You","kind":"user","text":"before","status":"done"},{"id":42,"sender":"Dev","kind":"member","text":"found needle here","status":"done"}]}""",
                )
                "messages" -> {
                    msgCalls += 1
                    Json.parse(messagesJson(Triple(500L, "Latest", "done")))
                }
                else -> Json.parse("""{"ok":true}""")
            }
        }
        val vm = createVm(transport, host = host, clock = { nowMs })
        vm.onForegroundChanged(true)
        settle()

        // Transient ON_PAUSE -> ON_RESUME without ON_STOP stops pre-started keep-alive.
        vm.onPrepareBackground()
        assertTrue(host.active)
        vm.onResumed()
        assertFalse(host.active)

        // Anchor on a search result and ensure resume does not force-fetch the tail.
        vm.workspaceActions.openSearch("g1", "t-old", Screen.Group)
        vm.workspaceActions.setSearchQuery("needle")
        vm.workspaceActions.submitSearch()
        settle()
        vm.workspaceActions.openSearchHit(vm.state.workspaceMgmt.search.hits.first())
        settle()
        assertTrue(vm.workspaceActions.isAnchored("topic:${vm.state.topicId}"))
        val beforeResumeCalls = msgCalls

        vm.onPrepareBackground()
        vm.onForegroundChanged(false)
        assertTrue(host.active)
        vm.onForegroundChanged(true)
        settle()
        assertFalse(host.active)
        assertEquals(beforeResumeCalls, msgCalls)

        // Disabling background sync immediately stops keep-alive and prevents restart.
        vm.onPrepareBackground()
        vm.onForegroundChanged(false)
        assertTrue(host.active)
        vm.setBackgroundSyncEnabled(false)
        assertFalse(host.active)
        assertFalse(vm.state.backgroundSyncEnabled)

        // Re-enable, enter background while idle, and confirm keep-alive stops after 3 min grace.
        vm.setBackgroundSyncEnabled(true)
        assertTrue(host.active)
        nowMs += BackgroundSyncPolicy.BACKGROUND_IDLE_GRACE_MS + 1000L
        advance(BackgroundSyncPolicy.BACKGROUND_GRACE_POLL_MS)
        assertFalse(host.active)
    }

    @Test
    fun networkRecoveryClearsBackoffAndTriggersSync() {
        var nowMs = 1_000L
        var failMessages = false
        var msgCalls = 0
        val transport = ChatTransport { _, action, _ ->
            when (action) {
                "inbox" -> Json.parse(inboxJson(previewId = 1L, previewText = "Hello"))
                "runtime" -> Json.parse(runtimeJson("idle", 0))
                "messages" -> {
                    msgCalls += 1
                    if (failMessages) throw IOException("offline")
                    Json.parse(messagesJson(Triple(1L, "Recovered #$msgCalls", "done")))
                }
                else -> Json.parse("""{"ok":true}""")
            }
        }
        val vm = createVm(transport, clock = { nowMs })
        vm.onForegroundChanged(true)
        vm.openGroup("g1")
        settle()
        assertEquals(Variant.Normal, vm.state.variant)

        // Trigger a foreground failure (including relay's single read retry delay) so backoff is set.
        failMessages = true
        nowMs += 2500L
        advance(2500L)
        advance(1200L)
        assertEquals(Variant.Offline, vm.state.variant)
        val callsDuringOffline = msgCalls

        // Network recovery clears backoff and immediately fetches fresh data.
        failMessages = false
        vm.onNetworkChanged(true)
        settle()
        assertTrue("expected recovery fetch, got $msgCalls vs $callsDuringOffline", msgCalls >= callsDuringOffline + 1)
        assertEquals(Variant.Normal, vm.state.variant)
        assertTrue(vm.state.pages["group:g1"]?.list?.lastOrNull()?.text?.startsWith("Recovered #") == true)
    }
}
