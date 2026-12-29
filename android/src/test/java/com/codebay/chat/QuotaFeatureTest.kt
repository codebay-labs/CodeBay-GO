package com.codebay.chat

import android.content.SharedPreferences
import com.codebay.chat.core.ChatRepository
import com.codebay.chat.core.ChatTransport
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.JsonException
import com.codebay.chat.core.PairingOperations
import com.codebay.chat.core.QuotaApiParsing
import com.codebay.chat.core.QuotaBalanceDto
import com.codebay.chat.core.QuotaBridgeActions
import com.codebay.chat.core.QuotaConstants
import com.codebay.chat.core.QuotaController
import com.codebay.chat.core.QuotaHelpers
import com.codebay.chat.core.QuotaProviderDto
import com.codebay.chat.core.QuotaRepository
import com.codebay.chat.core.QuotaSourceDraft
import com.codebay.chat.core.QuotaTokenSummaryDto
import com.codebay.chat.core.QuotaWindowDto
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.Screen
import com.codebay.chat.core.SessionStore
import com.codebay.chat.core.UpdateHttpClient
import com.codebay.chat.core.UpdateResponse
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.runBlocking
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
class QuotaFeatureTest {
    private val token = "e".repeat(64)
    private val fp = "f".repeat(64)
    private val endpoint = "https://relay.example.com/r/device-99998888"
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
        val sessions = QStaticSessions(SavedSession(endpoint, token, fp))
        val vm = ChatViewModel(
            QEmptyPrefs(),
            sessions,
            null,
            null,
            null,
            null,
            QNoopUpdateHttp,
            transport,
            QNoopPairing,
            { it() },
            dispatcher,
            null,
        )
        settle()
        return vm
    }

    @Test
    fun jsonStringifyHandlesFiniteFloatsAndRejectsNonFinite() {
        assertEquals("500000.0", Json.stringify(500000.0))
        assertEquals("1.5", Json.stringify(1.5f))
        assertEquals("""{"quota_per_unit":500000.0}""", Json.stringify(mapOf("quota_per_unit" to 500000.0)))
        assertThrows(JsonException::class.java) { Json.stringify(Double.NaN) }
        assertThrows(JsonException::class.java) { Json.stringify(Double.POSITIVE_INFINITY) }
        assertThrows(JsonException::class.java) { Json.stringify(Float.NEGATIVE_INFINITY) }
    }

    @Test
    fun parseSnapshotCoversProvidersBalancesTokensAndSources() {
        val raw = Json.parse(
            """
            {
              "host": "",
              "hosts": ["", "dev-server"],
              "updated_at": 1700000100,
              "peak_percent": 74.5,
              "peak_known": true,
              "cached": true,
              "fresh": false,
              "cooldown_seconds": 3,
              "fetch_error": "",
              "providers": [
                {
                  "id": "claude",
                  "kind": "claudeCode",
                  "name": "Claude",
                  "plan": "Pro",
                  "status": "ok",
                  "windows": [{"label": "5h", "used_percent": 74.5, "reset_at": 1700003700}],
                  "tokens": {
                    "today": {"period": "today", "input_tokens": 1000, "output_tokens": 500, "messages": 0},
                    "7d": {"period": "7d", "input_tokens": 10000, "output_tokens": 4000, "messages": 12, "top_models": [{"model": "sonnet", "tokens": 14000, "cost_usd": 0.42}]}
                  }
                },
                {
                  "id": "agy",
                  "kind": "antigravity",
                  "name": "Antigravity",
                  "status": "ok",
                  "windows": [
                    {"label": "Core models · 5h", "used_percent": 0, "reset_at": 0},
                    {"label": "Core models · 7d", "used_percent": 0, "reset_at": 0}
                  ]
                },
                {
                  "id": "src-1",
                  "kind": "newapi_user",
                  "name": "Relay API",
                  "status": "ok",
                  "custom_id": "src-1",
                  "balance": {"remaining": 20.0, "used": 80.0, "total": 100.0, "currency": "$", "unlimited": false, "request_count": 42}
                }
              ],
              "sources": [
                {
                  "id": "src-1",
                  "name": "Relay API",
                  "protocol": "newapi_user",
                  "base_url": "https://api.example.com",
                  "user_id": "1001",
                  "quota_per_unit": 500000.0,
                  "currency": "$",
                  "remote_host": "",
                  "has_secret": true,
                  "secret": "should-be-ignored"
                }
              ]
            }
            """.trimIndent(),
        )
        val snap = QuotaApiParsing.parseSnapshot(raw)
        assertEquals(listOf("", "dev-server"), snap.hosts)
        assertEquals(3, snap.providers.size)
        assertEquals(74.5, snap.peakPercent, 0.001)
        assertTrue(snap.peakKnown)
        assertTrue(snap.cached)
        assertFalse(snap.fresh)
        assertEquals(3, snap.cooldownSeconds)
        assertEquals(1, snap.sources.size)
        val src = snap.sources[0]
        assertTrue(src.hasSecret)
        assertEquals(500000.0, src.quotaPerUnit, 0.001)
        assertEquals("https://api.example.com", src.baseUrl)
        // QuotaSourceDto has no secret property — ensure toString doesn't expose raw secret.
        assertFalse(src.toString().contains("should-be-ignored"))
    }

    @Test
    fun helpersCoverPeakGroupingPacePeriodAndValidation() {
        val providers = listOf(
            QuotaProviderDto(
                id = "err",
                kind = QuotaConstants.KIND_CLAUDE,
                name = "Errored",
                status = QuotaConstants.STATUS_ERROR,
                windows = listOf(QuotaWindowDto("5h", 99.0)),
            ),
            QuotaProviderDto(
                id = "unlim",
                kind = QuotaConstants.KIND_APIKEY,
                name = "Unlimited",
                status = QuotaConstants.STATUS_OK,
                balance = QuotaBalanceDto(remaining = 0.0, used = 50.0, total = 100.0, unlimited = true),
            ),
            QuotaProviderDto(
                id = "ok",
                kind = QuotaConstants.KIND_NEWAPI,
                name = "Metered",
                status = QuotaConstants.STATUS_OK,
                stale = true,
                balance = QuotaBalanceDto(remaining = 25.0, used = 75.0, total = 100.0, unlimited = false),
            ),
        )
        val (peak, known) = QuotaHelpers.quotaPeak(providers)
        assertTrue(known)
        assertEquals(75.0, peak, 0.001)

        val groups = QuotaHelpers.groupWindows(
            listOf(
                QuotaWindowDto("Alpha models · 5h", 0.0, 0L),
                QuotaWindowDto("Alpha models · 7d", 0.0, 0L),
                QuotaWindowDto("Beta models · 5h", 40.0, 1000L),
            ),
        )
        assertEquals(2, groups.size)
        assertEquals("Alpha", groups[0].name)
        assertTrue(groups[0].allIdle)
        assertEquals("Beta", groups[1].name)
        assertFalse(groups[1].allIdle)
        assertEquals("5h", groups[1].windows[0].label)

        // Pace clamped in [0, 1]
        val now = 1_700_000_000L
        assertEquals(0.5, QuotaHelpers.windowPace("5h", now + 9000L, now)!!, 0.001)
        assertEquals(1.0, QuotaHelpers.windowPace("7d", now - 10L, now)!!, 0.001)
        assertEquals(0.0, QuotaHelpers.windowPace("7d", now + 10L * 86400L, now)!!, 0.001)
        assertNull(QuotaHelpers.windowPace("custom", now + 3600L, now))

        // defaultTokenPeriod prefers latest period with messages > 0
        val tokens = linkedMapOf(
            "today" to QuotaTokenSummaryDto("today", messages = 0L),
            "7d" to QuotaTokenSummaryDto("7d", messages = 5L),
            "30d" to QuotaTokenSummaryDto("30d", messages = 20L),
        )
        assertEquals("7d", QuotaHelpers.defaultTokenPeriod(tokens))

        // Validation rules
        assertTrue(
            QuotaHelpers.validateSourceDraft(
                QuotaSourceDraft(name = "Relay", baseUrl = "https://api.example.com", secret = ""),
            ).isNotEmpty(),
        )
        assertEquals(
            "",
            QuotaHelpers.validateSourceDraft(
                QuotaSourceDraft(
                    id = "s1",
                    name = "Relay",
                    baseUrl = "https://api.example.com",
                    hasExistingSecret = true,
                    replaceSecret = false,
                    secret = "",
                ),
            ),
        )
        assertTrue(
            QuotaHelpers.validateSourceDraft(
                QuotaSourceDraft(
                    id = "s1",
                    name = "Relay",
                    baseUrl = "https://api.example.com",
                    hasExistingSecret = false,
                    secret = "",
                ),
            ).isNotEmpty(),
        )
        assertTrue(
            QuotaHelpers.validateSourceDraft(
                QuotaSourceDraft(
                    name = "Relay",
                    baseUrl = "ftp://api.example.com",
                    secret = "sk-test",
                ),
            ).isNotEmpty(),
        )
    }

    @Test
    fun bridgeActionsAndRepositoryDraftPayloads() {
        assertEquals(
            setOf("quota_source_save", "quota_source_delete", "quota_source_test"),
            QuotaBridgeActions.WRITE_ACTIONS,
        )
        assertFalse(QuotaBridgeActions.WRITE_ACTIONS.contains("quota"))
        assertTrue(ChatRepository.WRITE_ACTIONS.contains("quota_source_save"))
        assertTrue(ChatRepository.WRITE_ACTIONS.contains("quota_source_delete"))
        assertTrue(ChatRepository.WRITE_ACTIONS.contains("quota_source_test"))
        assertFalse(ChatRepository.WRITE_ACTIONS.contains("quota"))

        val seen = mutableListOf<Pair<String, Map<String, Any?>?>>()
        val req: (String, Map<String, Any?>?) -> JValue = { path, payload ->
            seen.add(path to payload)
            Json.parse("""{"ok":true}""")
        }
        val enc: (String) -> String = Bridge::encodeQuery

        assertNotNull(
            QuotaBridgeActions.dispatchOrNull(
                "quota",
                mapOf("host" to "dev server", "force" to true, "cached_only" to true),
                req,
                enc,
            ),
        )
        assertEquals("quota?host=dev%20server&force=1&cached_only=1", seen.last().first)
        assertNull(seen.last().second)

        assertNotNull(
            QuotaBridgeActions.dispatchOrNull(
                "quota_source_save",
                mapOf(
                    "name" to "Relay",
                    "protocol" to QuotaConstants.KIND_NEWAPI,
                    "base_url" to "https://api.example.com/",
                    "quota_per_unit" to 500000.0,
                    "currency" to "$",
                    "secret" to "sk-new",
                ),
                req,
                enc,
            ),
        )
        val saveCall = seen.last()
        assertEquals("quota/sources/save", saveCall.first)
        assertEquals(500000.0, saveCall.second?.get("quota_per_unit"))
        assertEquals("https://api.example.com", saveCall.second?.get("base_url"))
        assertEquals("""{"name":"Relay","protocol":"newapi_user","base_url":"https://api.example.com","quota_per_unit":500000.0,"currency":"$","secret":"sk-new"}""", Json.stringify(saveCall.second!!))

        assertNotNull(
            QuotaBridgeActions.dispatchOrNull("quota_source_delete", mapOf("id" to "src-1"), req, enc),
        )
        assertEquals("quota/sources/delete", seen.last().first)
        assertEquals(mapOf("id" to "src-1"), seen.last().second)

        assertNull(QuotaBridgeActions.dispatchOrNull("members", emptyMap(), req, enc))

        // QuotaRepository.testSource sends entered secret (not use_stored_secret) when editing a source with !hasExistingSecret.
        val capturedArgs = mutableListOf<Pair<String, Map<String, Any?>>>()
        val repo = QuotaRepository { action, args ->
            capturedArgs.add(action to args)
            Json.parse("""{"id":"src-1","kind":"newapi_user","name":"Relay","status":"ok"}""")
        }
        runBlocking {
            repo.testSource(
                QuotaSourceDraft(
                    id = "src-1",
                    name = "Relay",
                    baseUrl = "https://api.example.com",
                    quotaPerUnit = "500000",
                    hasExistingSecret = false,
                    replaceSecret = false,
                    secret = "sk-filled",
                ),
            )
        }
        val testCall = capturedArgs.last()
        assertEquals("quota_source_test", testCall.first)
        assertEquals("sk-filled", testCall.second["secret"])
        assertNull(testCall.second["use_stored_secret"])
    }

    @Test
    fun controllerCacheFirstCooldownHostSwitchSaveAndDelete() {
        var now = 1_000L
        var deleteShouldFail = false
        val quotaCalls = mutableListOf<Map<String, Any?>>()
        val transport = ChatTransport { _, action, args ->
            when (action) {
                "inbox" -> Json.parse("""{"groups":[],"topics":{},"previews":{}}""")
                "quota" -> {
                    quotaCalls.add(args)
                    val host = (args["host"] as? String).orEmpty()
                    val cachedOnly = (args["cached_only"] as? Boolean) == true
                    val force = (args["force"] as? Boolean) == true
                    val cd = if (host.isEmpty() && force) 5 else 0
                    Json.parse(
                        """
                        {
                          "host": "$host",
                          "hosts": ["", "dev-server"],
                          "updated_at": 1700000000,
                          "peak_percent": ${if (host.isEmpty()) 25.0 else 60.0},
                          "peak_known": true,
                          "cached": $cachedOnly,
                          "fresh": ${!cachedOnly},
                          "cooldown_seconds": $cd,
                          "providers": [
                            {"id":"p1","kind":"newapi_user","name":"Relay","status":"ok","custom_id":"src-1","balance":{"remaining":75.0,"used":25.0,"total":100.0,"currency":"$"}}
                          ],
                          "sources": [
                            {"id":"src-1","name":"Relay","protocol":"newapi_user","base_url":"https://api.example.com","currency":"$","has_secret":true}
                          ]
                        }
                        """.trimIndent(),
                    )
                }
                "quota_source_save" -> Json.parse(
                    """{"source":{"id":"src-2","name":"Backup","protocol":"api_key","base_url":"https://backup.example.com","currency":"$","has_secret":true}}""",
                )
                "quota_source_delete" -> {
                    if (deleteShouldFail) throw HttpFailure(502)
                    Json.parse("""{"ok":true}""")
                }
                else -> Json.parse("""{"ok":true}""")
            }
        }

        val vm = makeVm(transport)
        val controller = QuotaController(vm) { now }

        // Open reads cache first, then fetches live because cached.fresh is false.
        controller.open(Screen.Me)
        settle()
        assertEquals(Screen.Quota, vm.state.screen)
        assertEquals(2, quotaCalls.size)
        assertEquals(true, quotaCalls[0]["cached_only"])
        assertNull(quotaCalls[1]["cached_only"])

        // Force refresh sets a 5s cooldown and blocks an immediate second refresh.
        controller.refresh(force = true)
        settle()
        assertEquals(3, quotaCalls.size)
        controller.refresh(force = true)
        settle()
        assertEquals(3, quotaCalls.size)

        // Switching hosts clears cooldown so the other host refreshes cleanly.
        controller.selectHost("dev-server")
        settle()
        assertEquals(0L, vm.state.quota.cooldownUntilSec)
        assertEquals("dev-server", vm.state.quota.selectedHost)
        val beforeForceOther = quotaCalls.size
        controller.refresh(force = true)
        settle()
        assertEquals(beforeForceOther + 1, quotaCalls.size)

        // Saving a source clears cooldown and triggers a forced refresh even within cooldown window.
        controller.selectHost("")
        settle()
        controller.refresh(force = true)
        settle()
        assertTrue(vm.state.quota.cooldownUntilSec > now)
        val callsBeforeSave = quotaCalls.size
        controller.openAddSource()
        controller.updateDraft {
            it.copy(name = "Backup", protocol = QuotaConstants.KIND_APIKEY, baseUrl = "https://backup.example.com", secret = "sk-bak")
        }
        controller.saveDraft()
        settle()
        assertEquals(callsBeforeSave + 1, quotaCalls.size)
        assertEquals(true, quotaCalls.last()["force"])

        // Failed delete preserves existing source list.
        val src = vm.state.quota.snapshot!!.sources.first()
        deleteShouldFail = true
        controller.askDeleteSource(src)
        controller.confirmDeleteSource()
        settle()
        assertEquals(1, vm.state.quota.snapshot?.sources?.size)
        assertTrue(vm.state.quota.error.isNotEmpty())
    }
}

private class QStaticSessions(private var value: SavedSession?) : SessionStore {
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

private class QEmptyPrefs : SharedPreferences {
    private val map = linkedMapOf<String, Any?>()
    override fun getAll(): MutableMap<String, *> = map
    override fun getString(key: String?, defValue: String?): String? = map[key] as? String ?: defValue
    override fun getStringSet(key: String?, defValues: MutableSet<String>?): MutableSet<String>? = defValues
    override fun getInt(key: String?, defValue: Int): Int = map[key] as? Int ?: defValue
    override fun getLong(key: String?, defValue: Long): Long = map[key] as? Long ?: defValue
    override fun getFloat(key: String?, defValue: Float): Float = map[key] as? Float ?: defValue
    override fun getBoolean(key: String?, defValue: Boolean): Boolean = map[key] as? Boolean ?: defValue
    override fun contains(key: String?): Boolean = map.containsKey(key)
    override fun edit(): SharedPreferences.Editor = object : SharedPreferences.Editor {
        override fun putString(key: String?, value: String?): SharedPreferences.Editor = apply { if (key != null) map[key] = value }
        override fun putStringSet(key: String?, values: MutableSet<String>?): SharedPreferences.Editor = this
        override fun putInt(key: String?, value: Int): SharedPreferences.Editor = apply { if (key != null) map[key] = value }
        override fun putLong(key: String?, value: Long): SharedPreferences.Editor = apply { if (key != null) map[key] = value }
        override fun putFloat(key: String?, value: Float): SharedPreferences.Editor = apply { if (key != null) map[key] = value }
        override fun putBoolean(key: String?, value: Boolean): SharedPreferences.Editor = apply { if (key != null) map[key] = value }
        override fun remove(key: String?): SharedPreferences.Editor = apply { if (key != null) map.remove(key) }
        override fun clear(): SharedPreferences.Editor = apply { map.clear() }
        override fun commit(): Boolean = true
        override fun apply() = Unit
    }
    override fun registerOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) = Unit
    override fun unregisterOnSharedPreferenceChangeListener(listener: SharedPreferences.OnSharedPreferenceChangeListener?) = Unit
}

private object QNoopUpdateHttp : UpdateHttpClient {
    override fun fetchText(url: String, connectTimeoutMs: Int, readTimeoutMs: Int): UpdateResponse = error("unused")
    override fun downloadTo(
        url: String,
        destination: java.io.File,
        connectTimeoutMs: Int,
        readTimeoutMs: Int,
        onProgress: (Long, Long) -> Unit,
    ): UpdateResponse = error("unused")
}

private object QNoopPairing : PairingOperations {
    override fun pairQr(qr: String, proof: PairingProof?): Bridge = error("unused")
    override fun pairLan(endpoint: String, password: String, fingerprint: String, proof: PairingProof?): Bridge = error("unused")
}
