package com.codebay.chat

import android.content.SharedPreferences
import com.codebay.chat.core.ChatTransport
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Overlay
import com.codebay.chat.core.PairingOperations
import com.codebay.chat.core.RoutePreference
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.Screen
import com.codebay.chat.core.SessionStore
import com.codebay.chat.core.UpdateHttpClient
import com.codebay.chat.core.UpdateResponse
import java.io.File
import java.io.IOException
import java.util.Base64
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
import org.junit.Assert.assertNotEquals
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class PairingLifecycleTest {
    private val oldToken = "c".repeat(64)
    private val fingerprint = "b".repeat(64)
    private val otherFingerprint = "d".repeat(64)
    private val relayOne = "https://relay.example.com/r/device-12345678"
    private val relayTwo = "https://relay.example.com/r/device-87654321"
    private val lanEndpoint = "192.168.1.20:9443"
    private val code = Base64.getUrlEncoder().withoutPadding()
        .encodeToString(ByteArray(32) { (it + 1).toByte() })

    private lateinit var dispatcher: TestDispatcher
    private var remoteUnpairCalls = 0

    @Before
    fun setUp() {
        remoteUnpairCalls = 0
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

    private fun qr(endpoint: String = relayOne, fp: String = fingerprint): String =
        """{"type":"codebay.chat.pair","v":2,"endpoint":"$endpoint","code":"$code","fingerprint":"$fp"}"""

    private fun qrV3(fp: String = fingerprint, relay: String = relayOne): String =
        """{"type":"codebay.chat.pair","v":3,"code":"$code","fingerprint":"$fp",""" +
            """"routes":{"t":"100.64.0.10:8787","r":"$relay","l":["$lanEndpoint"]}}"""

    private fun viewModel(
        sessions: FakeSessions,
        pairing: FakePairing = FakePairing(oldToken),
        transport: ChatTransport = OfflineTransport(),
        unpairRemote: (suspend () -> Unit)? = { remoteUnpairCalls++ },
    ): ChatViewModel {
        val vm = ChatViewModel(
            MemoryPrefs(),
            sessions,
            null,
            null,
            null,
            null,
            FakeUpdateHttp,
            transport,
            pairing,
            { block -> block() },
            dispatcher,
            unpairRemote,
        )
        settle()
        return vm
    }

    @Test
    fun lateUnauthorizedInboxCannotClearNewLinkPairing() {
        val oldRequest = CompletableDeferred<Unit>()
        val sessions = FakeSessions(SavedSession(relayOne, oldToken, fingerprint))
        val vm = viewModel(sessions, transport = ChatTransport { bridge, _, _ ->
            if (bridge.address == relayOne) {
                oldRequest.await()
                throw HttpFailure(401)
            }
            JValue.Obj(emptyList())
        })
        vm.openManualRelay()
        vm.submitQr("codebay://pair#" + Base64.getUrlEncoder().withoutPadding().encodeToString(qr(relayTwo).toByteArray()))
        settle()
        oldRequest.complete(Unit)
        settle()
        assertEquals(relayTwo, sessions.saved?.endpoint)
        assertTrue(vm.state.inboxLoaded)
        assertTrue(vm.state.active)
    }

    @Test
    fun scanNavigationRetainsSavedAuthorizationUntilMatchingRotation() {
        val sessions = FakeSessions(SavedSession(relayOne, oldToken, fingerprint))
        val pairing = FakePairing(oldToken)
        val vm = viewModel(sessions, pairing)
        assertEquals(Screen.Home, vm.state.screen)
        assertTrue(vm.state.active)
        assertEquals(relayOne, vm.state.computer)

        vm.openConfirm(true)
        assertEquals(Overlay.Confirm, vm.state.overlay)
        vm.unpair()
        settle()
        assertEquals(Screen.Scan, vm.state.screen)
        assertEquals(SavedSession(relayOne, oldToken, fingerprint), sessions.saved)
        assertEquals(0, remoteUnpairCalls)

        // Same pinned certificate on a new relay path is still the same desktop.
        vm.submitQr(qr(relayTwo, fingerprint))
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        assertTrue(vm.state.active)
        val call = pairing.calls.single()
        assertEquals("qr", call.kind)
        assertEquals(oldToken, call.proof?.token)
        assertEquals(oldToken, call.sentProof)
        assertEquals(relayTwo, sessions.saved?.endpoint)
        assertEquals(fingerprint, sessions.saved?.tlsFingerprint)
        assertNotEquals(oldToken, sessions.saved?.token)
        assertEquals(1, pairing.devices.size)
        assertEquals(oldToken, pairing.devices.single().active)
        assertEquals(sessions.saved?.token, pairing.devices.single().pending)
    }

    @Test
    fun leavingOrFailingRepairKeepsOldAuthorization() {
        val old = SavedSession(relayOne, oldToken, fingerprint)
        val sessions = FakeSessions(old)
        val pairing = FakePairing(oldToken)
        val vm = viewModel(sessions, pairing)

        vm.openConfirm(true)
        vm.unpair()
        settle()
        assertEquals(Screen.Scan, vm.state.screen)
        assertTrue(vm.goBack())
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        assertTrue(vm.state.active)
        assertEquals(relayOne, vm.state.computer)
        assertEquals(old, sessions.saved)

        vm.openConfirm(true)
        vm.unpair()
        settle()
        assertEquals(Screen.Scan, vm.state.screen)
        vm.openConnect()
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        assertTrue(vm.state.active)
        assertEquals(relayOne, vm.state.computer)
        assertEquals(old, sessions.saved)

        vm.openConfirm(true)
        vm.unpair()
        settle()
        pairing.failure = HttpFailure(503)
        vm.submitQr(qr(relayOne, fingerprint))
        settle()
        assertEquals(Screen.Failed, vm.state.screen)
        assertEquals(oldToken, pairing.calls.last().sentProof)
        assertEquals(old, sessions.saved)
        vm.openConnect()
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        assertTrue(vm.state.active)
        assertEquals(relayOne, vm.state.computer)

        pairing.failure = HttpFailure(502)
        vm.openScan()
        settle()
        vm.submitQr(qr(relayTwo, otherFingerprint))
        settle()
        val differentDesktop = pairing.calls.last()
        assertEquals(oldToken, differentDesktop.proof?.token)
        assertNull(differentDesktop.sentProof)
        assertEquals(Screen.Failed, vm.state.screen)
        assertEquals(old, sessions.saved)
        vm.openConnect()
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        assertTrue(vm.state.active)
        assertEquals(relayOne, vm.state.computer)
    }

    @Test
    fun manualRelayAndLanRetainThenRotateOnlyForSameDesktop() {
        val sessions = FakeSessions(SavedSession(relayOne, oldToken, fingerprint))
        val pairing = FakePairing(oldToken)
        val vm = viewModel(sessions, pairing)
        vm.openMe()
        vm.openManualRelay()
        settle()
        assertEquals(Screen.ManualRelay, vm.state.screen)

        val link = "codebay://pair#" + java.util.Base64.getUrlEncoder().withoutPadding().encodeToString(qr().toByteArray())
        vm.submitQr("invalid")
        assertTrue(vm.state.manualRelayError.isNotEmpty())
        assertTrue(pairing.calls.isEmpty())
        pairing.failure = HttpFailure(502)
        vm.submitQr(link)
        settle()
        assertEquals(Screen.ManualRelay, vm.state.screen)
        assertTrue(vm.state.manualRelayError.isNotEmpty())
        var call = pairing.calls.last()
        assertEquals("qr", call.kind)
        assertEquals(oldToken, call.proof?.token)
        assertEquals(oldToken, call.sentProof)
        assertEquals(SavedSession(relayOne, oldToken, fingerprint), sessions.saved)

        pairing.failure = null
        vm.submitQr(link)
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        val manualToken = sessions.saved?.token ?: error("missing rotated token")
        assertNotEquals(oldToken, manualToken)
        call = pairing.calls.last()
        assertEquals("qr", call.kind)
        assertEquals(oldToken, call.sentProof)

        vm.openConnect()
        settle()
        assertEquals(Screen.Connect, vm.state.screen)
        pairing.failure = HttpFailure(401)
        vm.pairLan(lanEndpoint, "password123", otherFingerprint)
        settle()
        call = pairing.calls.last()
        assertEquals("lan", call.kind)
        assertEquals(manualToken, call.proof?.token)
        assertNull(call.sentProof)
        assertTrue(vm.state.lanPairError.isNotEmpty())
        assertEquals(SavedSession(relayOne, manualToken, fingerprint), sessions.saved)

        vm.pairLan(lanEndpoint, "password123", fingerprint)
        settle()
        call = pairing.calls.last()
        assertEquals(manualToken, call.sentProof)
        assertEquals(Screen.Connect, vm.state.screen)
        assertEquals(SavedSession(relayOne, manualToken, fingerprint), sessions.saved)

        pairing.failure = null
        vm.pairLan(lanEndpoint, "password123", fingerprint)
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        assertTrue(vm.state.active)
        assertEquals(lanEndpoint, sessions.saved?.endpoint)
        assertEquals(fingerprint, sessions.saved?.tlsFingerprint)
        assertNotEquals(manualToken, sessions.saved?.token)
        assertEquals(manualToken, pairing.calls.last().sentProof)
    }

    @Test
    fun localSaveFailureKeepsOldAuthorization() {
        val old = SavedSession(relayOne, oldToken, fingerprint)
        val sessions = FakeSessions(old)
        val pairing = FakePairing(oldToken)
        val vm = viewModel(sessions, pairing)
        vm.openConfirm(true)
        vm.unpair()
        settle()
        sessions.saveResult = false
        vm.submitQr(qr(relayOne, fingerprint))
        settle()
        assertEquals(Screen.Scan, vm.state.screen)
        assertEquals(old, sessions.saved)
        assertEquals(oldToken, pairing.calls.single().sentProof)
        assertTrue(sessions.saves >= 1)
        assertEquals(1, pairing.devices.size)
        assertEquals(oldToken, pairing.devices.single().active)
        assertNotNull(pairing.devices.single().pending)

        vm.openConnect()
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        assertTrue(vm.state.active)
        assertEquals(relayOne, vm.state.computer)
        assertEquals(old, sessions.saved)

        sessions.saveResult = true
        vm.openScan()
        settle()
        vm.submitQr(qr(relayOne, fingerprint))
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        assertEquals(1, pairing.devices.size)
        assertEquals(oldToken, pairing.calls.last().sentProof)
        assertNotEquals(oldToken, sessions.saved?.token)
    }

    @Test
    fun serverRotationCommitsOnFirstAuthAndKeepsOldOnPromotionFailure() {
        val sessions = FakeSessions(SavedSession(relayOne, oldToken, fingerprint))
        val pairing = FakePairing(oldToken)
        val transport = ServerTransport(pairing)
        pairing.authError = HttpFailure(500)
        val vm = viewModel(sessions, pairing, transport)
        vm.openConfirm(true)
        vm.unpair()
        settle()
        assertEquals(Screen.Scan, vm.state.screen)
        vm.submitQr(qr(relayOne, fingerprint))
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        assertTrue(vm.state.active)
        val pending = sessions.saved?.token ?: error("missing rotated token")
        assertNotEquals(oldToken, pending)
        assertEquals(relayOne, sessions.saved?.endpoint)

        // Promotion returned 500: old stays active and the pending token is kept.
        assertEquals(1, pairing.devices.size)
        assertEquals(oldToken, pairing.devices.single().active)
        assertEquals(pending, pairing.devices.single().pending)

        pairing.authError = null
        assertEquals(FakeAuth.OK, pairing.authenticate(oldToken))
        vm.refreshAction()
        settle()
        assertEquals(pending, pairing.devices.single().active)
        assertNull(pairing.devices.single().pending)
        assertEquals(1, pairing.devices.size)
        assertEquals(FakeAuth.INVALID, pairing.authenticate(oldToken))
        assertEquals(FakeAuth.OK, pairing.authenticate(pending))
    }

    @Test
    fun lostPairingResponseKeepsOldAndRetryReplacesPendingWithoutExtraDevice() {
        val old = SavedSession(relayOne, oldToken, fingerprint)
        val sessions = FakeSessions(old)
        val pairing = FakePairing(oldToken)
        val transport = ServerTransport(pairing)
        val vm = viewModel(sessions, pairing, transport)
        vm.openConfirm(true)
        vm.unpair()
        settle()
        pairing.loseNextResponse = true
        vm.submitQr(qr(relayOne, fingerprint))
        settle()
        assertEquals(Screen.Failed, vm.state.screen)
        assertEquals(old, sessions.saved)
        assertEquals(1, pairing.devices.size)
        val lostToken = pairing.devices.single().pending
        assertNotNull(lostToken)
        assertEquals(oldToken, pairing.devices.single().active)
        assertEquals(oldToken, pairing.calls.single().sentProof)
        assertEquals(FakeAuth.OK, pairing.authenticate(oldToken))

        vm.openScan()
        settle()
        vm.submitQr(qr(relayOne, fingerprint))
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        val saved = sessions.saved?.token ?: error("missing rotated token")
        assertNotEquals(oldToken, saved)
        assertNotEquals(lostToken, saved)
        assertEquals(1, pairing.devices.size)
        assertEquals(saved, pairing.devices.single().active)
        assertNull(pairing.devices.single().pending)
        assertEquals(FakeAuth.INVALID, pairing.authenticate(oldToken))
        assertEquals(FakeAuth.INVALID, pairing.authenticate(lostToken ?: error("missing pending token")))
        assertEquals(FakeAuth.OK, pairing.authenticate(saved))
    }

    @Test
    fun savedPendingProofSurvivesLostSecondResponse() {
        val sessions = FakeSessions(SavedSession(relayOne, oldToken, fingerprint))
        val pairing = FakePairing(oldToken)
        val vm = viewModel(sessions, pairing, OfflineTransport())
        repeat(2) { attempt ->
            vm.openConfirm(true)
            vm.unpair()
            settle()
            pairing.loseNextResponse = attempt == 1
            vm.submitQr(qr(relayOne, fingerprint))
            settle()
        }
        val saved = requireNotNull(sessions.saved).token
        assertNotEquals(oldToken, saved)
        assertEquals(saved, pairing.calls.last().sentProof)
        assertEquals(saved, pairing.devices.single().active)
        assertEquals(FakeAuth.OK, pairing.authenticate(saved))
        assertEquals(FakeAuth.INVALID, pairing.authenticate(oldToken))
    }

    @Test
    fun savedPendingTokenPromotesAfterAppRestart() {
        val sessions = FakeSessions(SavedSession(relayOne, oldToken, fingerprint))
        val pairing = FakePairing(oldToken)
        val first = viewModel(sessions, pairing, OfflineTransport())
        first.openConfirm(true)
        first.unpair()
        settle()
        first.submitQr(qr(relayOne, fingerprint))
        settle()
        val pending = sessions.saved?.token ?: error("missing pending token")
        assertNotEquals(oldToken, pending)
        assertEquals(1, pairing.devices.size)
        assertEquals(oldToken, pairing.devices.single().active)
        assertEquals(pending, pairing.devices.single().pending)

        val restarted = viewModel(sessions, pairing, ServerTransport(pairing))
        settle()
        assertEquals(Screen.Home, restarted.state.screen)
        assertTrue(restarted.state.active)
        assertEquals(pending, sessions.saved?.token)
        assertEquals(1, pairing.devices.size)
        assertEquals(pending, pairing.devices.single().active)
        assertNull(pairing.devices.single().pending)
        assertEquals(FakeAuth.INVALID, pairing.authenticate(oldToken))
        assertEquals(FakeAuth.OK, pairing.authenticate(pending))
    }

    @Test
    fun explicitUnpairForgetAndUnauthorizedClearCredentials() {
        var sessions = FakeSessions(SavedSession(relayOne, oldToken, fingerprint))
        var vm = viewModel(sessions)
        vm.openConfirm(false)
        vm.unpair()
        settle()
        assertEquals(Screen.Connect, vm.state.screen)
        assertNull(sessions.saved)
        assertFalse(vm.state.pairedBefore)
        assertEquals(1, remoteUnpairCalls)

        sessions = FakeSessions(SavedSession(relayOne, oldToken, fingerprint))
        vm = viewModel(sessions, unpairRemote = { throw HttpFailure(503) })
        vm.openConfirm(false)
        vm.unpair()
        settle()
        assertTrue(vm.state.unpairFailed)
        assertEquals(Screen.Home, vm.state.screen)
        assertEquals(SavedSession(relayOne, oldToken, fingerprint), sessions.saved)

        sessions = FakeSessions(SavedSession(relayOne, oldToken, fingerprint))
        vm = viewModel(sessions, unpairRemote = { throw HttpFailure(401) })
        vm.openConfirm(false)
        vm.unpair()
        settle()
        assertNull(sessions.saved)
        assertEquals(Screen.Connect, vm.state.screen)

        sessions = FakeSessions(SavedSession(relayOne, oldToken, fingerprint))
        vm = viewModel(sessions)
        vm.forgetLocal()
        settle()
        assertNull(sessions.saved)
        assertEquals(Screen.Connect, vm.state.screen)
        assertFalse(vm.state.pairedBefore)

        sessions = FakeSessions(SavedSession(relayOne, oldToken, fingerprint))
        vm = viewModel(sessions, transport = UnauthorizedTransport())
        settle()
        assertNull(sessions.saved)
        assertEquals(Screen.Connect, vm.state.screen)
    }

    @Test
    fun multiRouteQrKeepsDesktopFingerprintRoutesAndPreferenceAcrossRestartAndRepair() {
        val sessions = FakeSessions()
        val pairing = FakePairing()
        val vm = viewModel(sessions, pairing)
        vm.openScan()
        settle()
        vm.submitQr(qrV3())
        settle()
        assertEquals(Screen.Home, vm.state.screen)
        assertTrue(vm.state.active)
        val saved = sessions.saved ?: error("missing saved session")
        assertEquals("100.64.0.10:8787", saved.endpoint)
        assertNull(saved.tlsFingerprint)
        assertEquals(fingerprint, saved.desktopFingerprintValue())
        assertEquals(
            listOf(PairRouteKind.Tailscale, PairRouteKind.Relay, PairRouteKind.Lan),
            saved.routes.map { it.kind },
        )
        assertEquals(RoutePreference.Auto, saved.routePreference)

        // Switching route preference persists without re-pairing or another device.
        val pairCalls = pairing.calls.size
        vm.setRoutePreference(RoutePreference.Lan)
        settle()
        assertEquals(pairCalls, pairing.calls.size)
        val switched = sessions.saved ?: error("missing switched session")
        assertEquals(RoutePreference.Lan, switched.routePreference)
        assertEquals(fingerprint, switched.desktopFingerprintValue())
        assertEquals(saved.token, switched.token)

        // Restart restores the LAN route using the desktop fingerprint kept from the Tailscale pairing.
        val transport = RecordingTransport()
        val restored = viewModel(sessions, pairing, transport)
        settle()
        assertEquals(Screen.Home, restored.state.screen)
        assertTrue(restored.state.active)
        assertEquals(lanEndpoint, restored.state.computer)
        assertTrue(transport.addresses.isNotEmpty())
        assertTrue(transport.addresses.all { it == lanEndpoint })

        // Re-pairing the same desktop through another v3 QR rotates the existing device.
        val nextPairing = FakePairing(switched.token)
        val repairVm = viewModel(sessions, nextPairing, RecordingTransport())
        repairVm.openConfirm(true)
        repairVm.unpair()
        settle()
        repairVm.submitQr(qrV3(relay = relayTwo))
        settle()
        assertEquals(Screen.Home, repairVm.state.screen)
        assertEquals(switched.token, nextPairing.calls.single().sentProof)
        assertEquals(1, nextPairing.devices.size)
        assertEquals(switched.token, nextPairing.devices.single().active)
        assertNotNull(nextPairing.devices.single().pending)
    }

    @Test fun meshRestoredQueueDrainsOnlyUnclaimedToOwnerAndNeverReplaysAmbiguousSend() {
        val a = SavedSession("100.64.0.10:8787", oldToken, nodeId = 1)
        val b = SavedSession("100.64.0.11:8787", "a".repeat(64), nodeId = 2)
        val route = com.codebay.chat.core.Route("g", "t")
        val pending = com.codebay.chat.core.DeferredSend(-1, "group:g", route, "queued", 0, 100)
        val ambiguous = pending.copy(id = -2, text = "already dispatched", claimed = true)
        val sessions = FakeSessions(a.copy(workspace = "space", replicas = listOf(b), outbox = listOf(pending, ambiguous)))
        val writes = mutableListOf<String>()
        val vm = viewModel(sessions, transport = ChatTransport { bridge, action, args ->
            if (bridge.address == a.endpoint) throw IOException("offline")
            when (action) {
                "mesh" -> com.codebay.chat.core.Json.parse("""{"workspace":"space","node":2,"owner":2,"progress":{}}""")
                "inbox" -> com.codebay.chat.core.Json.parse("""{"groups":[{"id":"g","name":"Team"}],"topics":{"g":[{"id":"t","is_main":true}]}}""")
                "send" -> {
                    assertEquals("g", args["group_id"])
                    assertEquals("t", args["topic_id"])
                    assertTrue(sessions.saved!!.outbox.any { it.id == pending.id && it.claimed })
                    writes.add(args["text"] as String)
                    com.codebay.chat.core.Json.parse("""{"ok":true}""")
                }
                else -> JValue.Obj(emptyList())
            }
        })
        vm.onForegroundChanged(true)
        settle()
        assertEquals(listOf("queued"), writes)
        assertEquals(listOf(ambiguous), sessions.saved!!.outbox)
        assertTrue(vm.state.pendingMessages["group:g"]!!.any { it.status == "unconfirmed" })
        vm.onForegroundChanged(false)
        vm.onForegroundChanged(true)
        settle()
        assertEquals(listOf("queued"), writes)
    }

    @Test fun meshSendPersistsClaimBeforeDispatchAndDoesNotRestoreAmbiguousDraft() {
        val a = SavedSession("100.64.0.10:8787", oldToken, nodeId = 1)
        val b = SavedSession("100.64.0.11:8787", "a".repeat(64), nodeId = 2)
        val sessions = FakeSessions(a.copy(workspace = "space", replicas = listOf(b)))
        val writes = mutableListOf<String>()
        val vm = viewModel(sessions, transport = ChatTransport { bridge, action, args ->
            if (bridge.address == a.endpoint) throw IOException("offline")
            when (action) {
                "mesh" -> com.codebay.chat.core.Json.parse("""{"workspace":"space","node":2,"owner":2,"progress":{}}""")
                "inbox" -> com.codebay.chat.core.Json.parse("""{"groups":[{"id":"g","name":"Team"}],"topics":{"g":[{"id":"t","is_main":true}]}}""")
                "send" -> {
                    val entry = sessions.saved!!.outbox.single()
                    assertTrue(entry.claimed)
                    assertEquals(args["text"], entry.text)
                    writes.add(entry.text)
                    throw IOException("reply lost")
                }
                else -> JValue.Obj(emptyList())
            }
        })
        vm.onForegroundChanged(true)
        settle()
        vm.openGroup("g")
        vm.setDraft("group:g", "one message")
        vm.sendMessage()
        settle()
        assertEquals(listOf("one message"), writes)
        assertTrue(sessions.saved!!.outbox.single().claimed)
        assertTrue(vm.state.drafts["group:g"].isNullOrEmpty())
        val uncertain = vm.state.pendingMessages["group:g"]!!.single()
        assertEquals("unconfirmed", uncertain.status)
        vm.dismissUnconfirmedSend("group:g", uncertain.id)
        settle()
        assertTrue(sessions.saved!!.outbox.isEmpty())
        assertEquals(listOf("one message"), writes)
    }

    @Test fun deliveryStagesFetchExactChildrenAndKeepCollaborationScope() {
        var stageDone = false
        var shared = false
        val calls = mutableListOf<Map<String, Any?>>()
        val stageId = "stage-g-t-request"
        fun stage() = com.codebay.chat.core.Json.parse("""{"items":[{"id":"$stageId","stage_id":"$stageId","kind":"stage","channel_id":"g","topic_id":"t","request_message_id":10,"message_id":10,"title":"Implement dashboard","request_text":"Full original requirement","task_status":"in_progress","runtime_members":[{"member_id":"reviewer","name":"Reviewer","state":"running","message_id":12},{"member_id":"queued","state":"queued","queue_id":"opaque-q"}],"status":"${if (stageDone) "done" else "streaming"}","created_at":100,"turn_count":2,"file_count":3,"artifact_count":1,"test_count":2,"contributors":["Dev","Reviewer"],"hosts":["node-1","node-2"],"result_ids":["r1","r2"]}]}""")
        val rows = com.codebay.chat.core.Json.parse("""{"items":[{"id":"r1","stage_id":"$stageId","kind":"turn","channel_id":"g","topic_id":"t","message_id":11,"author":"Dev","node":"1","created_at":110,"title":"Implemented","status":"done","changes":[{"path":"main.go","operation":"modify","added":3}]},{"id":"r2","stage_id":"$stageId","kind":"turn","channel_id":"g","topic_id":"t","message_id":12,"request_message_id":10,"author":"Reviewer","node":"2","created_at":120,"title":"Review","status":"streaming","tests":[{"name":"go test","status":"running"}]}]}""")
        val sessions = FakeSessions(SavedSession("100.64.0.10:8787", oldToken))
        val vm = viewModel(sessions, transport = ChatTransport { _, action, args ->
            when (action) {
                "deliverables" -> {
                    calls.add(args); assertEquals("g", args["group_id"]); assertEquals("t", args["topic_id"])
                    when { args["stage_id"] == stageId -> rows; args["message_id"] == 12L -> (rows as JValue.Obj).let { root -> JValue.Obj(listOf("items" to JValue.Arr(listOf(root.arr("items").objs()[1])))) }; else -> stage() }
                }
                "message_context" -> { assertEquals("g", args["group_id"]); assertEquals("t", args["topic_id"]); assertEquals(10L, args["message_id"]); com.codebay.chat.core.Json.parse("""{"target_id":10,"target_found":true,"messages":[{"id":10,"kind":"user","text":"Full original requirement","status":"done"}]}""") }
                "artifact_upload" -> { assertEquals("g", args["group_id"]); assertEquals("t", args["topic_id"]); assertEquals("manual.txt", args["name"]); assertTrue("hello".toByteArray().contentEquals(args["data"] as ByteArray)); shared = true; com.codebay.chat.core.Json.parse("""{"ok":true}""") }
                "inbox" -> com.codebay.chat.core.Json.parse("""{"groups":[{"id":"g","name":"Team"}],"topics":{"g":[{"id":"t","is_main":true}]}}""")
                else -> JValue.Obj(emptyList())
            }
        })
        vm.deliveryActions.open("g", "t", "Dashboard", Screen.DmChat)
        settle()
        val initial = vm.state.delivery.items.single()
        assertEquals(2L, initial.turnCount); assertEquals(3L, initial.fileCount); assertEquals("streaming", initial.status)
        vm.deliveryActions.filter(author = "Reviewer", node = "node-2")
        assertEquals(listOf(initial), vm.state.delivery.visibleItems())
        vm.deliveryActions.detail(initial); settle()
        assertEquals(listOf("Dev", "Reviewer"), vm.state.delivery.stageItems.map { it.author })
        assertEquals(listOf(110L, 120L), vm.state.delivery.stageItems.map { it.createdAt })
        assertTrue(calls.any { it["stage_id"] == stageId }); assertTrue(calls.any { it["message_id"] == 10L })
        stageDone = true; vm.deliveryActions.refreshStage(keepExisting = true); settle()
        assertEquals("done", vm.state.delivery.selected!!.status)
        vm.deliveryActions.detail(vm.state.delivery.stageItems[1]); settle(); assertEquals("Reviewer", vm.state.delivery.selected!!.author)
        assertTrue(vm.goBack()); assertEquals(stageId, vm.state.delivery.selected!!.id)
        assertTrue(vm.goBack()); assertEquals(Screen.Deliverables, vm.state.screen)
        vm.deliveryActions.uploadArtifact("manual.txt", "hello".toByteArray()); settle(); assertTrue(shared)
        assertTrue(vm.goBack()); assertEquals(Screen.DmChat, vm.state.screen)
        vm.deliveryActions.openMessage("g", "t", 12, "Review", Screen.DmChat); settle()
        assertEquals("Reviewer", vm.state.delivery.selected!!.author); assertTrue(calls.any { it["message_id"] == 12L })
        assertTrue(vm.goBack()); assertEquals(Screen.DmChat, vm.state.screen)
        vm.deliveryActions.openRequest("g", "t", 12, "Current task", Screen.DmChat); settle()
        assertEquals(stageId, vm.state.delivery.selected!!.stageId)
        assertEquals("Full original requirement", vm.state.delivery.selected!!.requestText)
        assertEquals(12L, vm.state.delivery.selected!!.runtimeMembers.first().messageId)
        assertTrue(vm.goBack()); assertEquals(Screen.DmChat, vm.state.screen)
        vm.deliveryActions.openQueuedRequest("g", "t", "queued", "opaque-q", "Queued", Screen.DmChat); settle()
        assertEquals(stageId, vm.state.delivery.selected!!.stageId)
        vm.deliveryActions.locateOriginal(vm.state.delivery.selected!!); settle()
        assertTrue(vm.state.screen in setOf(Screen.Group, Screen.TopicChat))
        assertEquals(10L, vm.state.highlightMessageId)
    }

    @Test fun groupKnowledgeSearchKeepsScopeAndOpensExactSource() {
        val calls = mutableListOf<Map<String, Any?>>()
        val bytes = "<html>demo</html>".toByteArray()
        val digest = com.codebay.chat.core.sha256(bytes)
        val artifactRow = """{"id":"auto-demo","channel_id":"g","topic_id":"source","source_msg_id":11,"request_message_id":10,"stage_id":"stage-demo","source_topic_title":"Original demo","kind":"fact","title":"Demo","content":"Reusable demo","status":"active","created_by":"auto:artifact","automatic":true,"artifact":{"topic_id":"source","id":9,"message_id":11,"version":3,"name":"demo.html","kind":"file","mime":"text/html","digest":"$digest","size":${bytes.size},"source_only":true,"source_node":2,"local_available":false}}"""
        val sessions = FakeSessions(SavedSession("100.64.0.10:8787", oldToken))
        val vm = viewModel(sessions, transport = ChatTransport { _, action, args ->
            when (action) {
                "inbox" -> com.codebay.chat.core.Json.parse("""{"groups":[{"id":"g","kind":"group","name":"Team"},{"id":"dm","kind":"dm","name":"Private"}],"topics":{"g":[{"id":"source","title":"Original demo"},{"id":"destination","is_main":true}]}}""")
                "knowledge" -> {
                    calls.add(args)
                    assertEquals("g", args["group_id"]); assertFalse(args.containsKey("topic_id"))
                    com.codebay.chat.core.Json.parse("""{"items":[${if (args["include_history"] == true) artifactRow.replace("\"source_only\":true", "\"source_only\":false") else artifactRow}]}""")
                }
                "deliverable_artifact_blob" -> {
                    assertEquals("g", args["group_id"]); assertEquals("source", args["topic_id"]); assertEquals(9L, args["id"]); assertEquals(3, args["version"]); assertFalse(args.containsKey("_origin_node")); assertEquals(digest, args["hash"])
                    com.codebay.chat.core.Json.parse("""{"hash":"$digest","size":${bytes.size},"offset":0,"next_offset":${bytes.size},"done":true,"data":"${Base64.getEncoder().encodeToString(bytes)}"}""")
                }
                "deliverables" -> {
                    assertEquals("g", args["group_id"]); assertEquals("source", args["topic_id"])
                    if (args["stage_id"] == "stage-demo") com.codebay.chat.core.Json.parse("""{"items":[]}""") else {
                        assertEquals(10L, args["message_id"])
                        com.codebay.chat.core.Json.parse("""{"items":[{"id":"stage-demo","stage_id":"stage-demo","kind":"stage","channel_id":"g","topic_id":"source","request_message_id":10,"message_id":10,"status":"done"}]}""")
                    }
                }
                else -> JValue.Obj(emptyList())
            }
        })
        settle()
        vm.knowledgeActions.open("g", "Team", Screen.TopicChat); settle()
        assertEquals(Screen.GroupKnowledge, vm.state.screen)
        val initial = vm.state.knowledge.items.single()
        assertTrue(initial.automatic); assertEquals("source", initial.topicId); assertEquals("Original demo", initial.sourceTopicTitle)
        vm.knowledgeActions.query("Demo"); vm.knowledgeActions.refresh(); settle()
        assertEquals("Demo", calls.last()["q"])
        fun awaitPreview() {
            settle()
            val deadline = System.nanoTime() + 2_000_000_000L
            while (vm.state.delivery.preview?.loading == true && System.nanoTime() < deadline) { Thread.sleep(5); settle() }
        }
        vm.knowledgeActions.preview(vm.state.knowledge.items.single()); awaitPreview()
        assertEquals(Screen.DeliverablePreview, vm.state.screen)
        assertNull(vm.state.delivery.preview!!.bytes); assertTrue(vm.state.delivery.preview!!.error.isNotBlank())
        assertTrue(vm.goBack()); assertEquals(Screen.GroupKnowledge, vm.state.screen)
        vm.knowledgeActions.toggleHistory(); settle(); assertEquals(true, calls.last()["include_history"])
        vm.knowledgeActions.preview(vm.state.knowledge.items.single()); awaitPreview()
        assertEquals(Screen.DeliverablePreview, vm.state.screen)
        assertNotNull(vm.state.delivery.preview!!.error, vm.state.delivery.preview!!.bytes)
        assertTrue(vm.state.delivery.preview!!.bytes!!.contentEquals(bytes))
        assertTrue(vm.goBack()); assertEquals(Screen.GroupKnowledge, vm.state.screen)
        vm.knowledgeActions.source(vm.state.knowledge.items.single()); settle()
        assertEquals(Screen.DeliverableDetail, vm.state.screen); assertEquals("stage-demo", vm.state.delivery.selected!!.stageId)
        assertTrue(vm.goBack()); assertEquals(Screen.GroupKnowledge, vm.state.screen)
        assertTrue(vm.goBack()); assertEquals(Screen.TopicChat, vm.state.screen)
        vm.knowledgeActions.open("dm", "Private", Screen.DmChat); settle(); assertEquals(Screen.TopicChat, vm.state.screen)
        val wrong = com.codebay.chat.core.Json.parse("""{"items":[${artifactRow.replace("\"channel_id\":\"g\"", "\"channel_id\":\"other\"")}]}""")
        assertTrue(runCatching { com.codebay.chat.core.KnowledgeParsing.parse(wrong, "g") }.isFailure)
        val wrongTopic = com.codebay.chat.core.Json.parse("""{"items":[${artifactRow.replaceFirst("\"topic_id\":\"source\"", "\"topic_id\":\"other\"")}]}""")
        assertTrue(runCatching { com.codebay.chat.core.KnowledgeParsing.parse(wrongTopic, "g") }.isFailure)
    }

    private class FakeSessions(initial: SavedSession? = null) : SessionStore {
        var saved: SavedSession? = initial
        var saveResult = true
        var saves = 0

        override fun save(endpoint: String, token: String, tlsFingerprint: String?): Boolean =
            saveSession(SavedSession(endpoint, token, tlsFingerprint))

        override fun saveSession(session: SavedSession): Boolean {
            saves++
            if (!saveResult) return false
            saved = session
            return true
        }

        override fun load(): SavedSession? = saved

        override fun clear() {
            saved = null
        }
    }

    private enum class FakeAuth { OK, INVALID, ERROR }

    private class FakePairing(seedToken: String? = null) : PairingOperations {
        data class Device(var active: String, var pending: String? = null)

        val calls = mutableListOf<PairCall>()
        val devices = mutableListOf<Device>()
        var failure: Throwable? = null
        var loseNextResponse = false
        var authError: Throwable? = null
        private var issued = 0

        init {
            if (seedToken != null) devices += Device(seedToken)
        }

        private fun nextToken(): String = (++issued).toString(16).padStart(64, '0')

        private fun complete(
            kind: String,
            endpoint: String,
            fingerprint: String?,
            proof: PairingProof?,
            desktopFingerprint: String? = fingerprint,
        ): Bridge {
            val sent = Bridge.matchingProofToken(proof, endpoint, fingerprint, desktopFingerprint)
            calls += PairCall(kind, endpoint, fingerprint, proof, sent)
            failure?.let { throw it }
            val token = nextToken()
            val device = sent?.let { tokenSent ->
                devices.firstOrNull { it.active == tokenSent || it.pending == tokenSent }
            }
            if (device != null) {
                device.active = requireNotNull(sent)
                device.pending = token
            } else {
                devices += Device(token)
            }
            if (loseNextResponse) {
                loseNextResponse = false
                throw IOException("pairing response lost")
            }
            return Bridge.restore(endpoint, token, fingerprint)
        }

        fun authenticate(token: String): FakeAuth {
            authError?.let { return FakeAuth.ERROR }
            if (devices.any { it.active == token }) return FakeAuth.OK
            val device = devices.firstOrNull { it.pending == token } ?: return FakeAuth.INVALID
            device.active = token
            device.pending = null
            return FakeAuth.OK
        }

        override fun pairQr(qr: String, proof: PairingProof?): Bridge {
            val invite = Bridge.parseInvite(qr)
            val route = invite.routes.first()
            val routeFingerprint = if (Bridge.requiresFingerprint(route.endpoint)) invite.fingerprint else null
            return complete("qr", route.endpoint, routeFingerprint, proof, invite.fingerprint)
        }

        override fun pairLan(
            endpoint: String,
            password: String,
            fingerprint: String,
            proof: PairingProof?,
        ): Bridge = complete("lan", endpoint, fingerprint, proof)
    }

    private data class PairCall(
        val kind: String,
        val endpoint: String,
        val fingerprint: String?,
        val proof: PairingProof?,
        val sentProof: String?,
    )

    private class OfflineTransport : ChatTransport {
        override suspend fun call(bridge: Bridge, action: String, args: Map<String, Any?>): JValue =
            throw IOException("offline")
    }

    private class ServerTransport(private val pairing: FakePairing) : ChatTransport {
        override suspend fun call(bridge: Bridge, action: String, args: Map<String, Any?>): JValue {
            when (pairing.authenticate(bridge.credential().second)) {
                FakeAuth.ERROR -> throw pairing.authError ?: HttpFailure(500)
                FakeAuth.INVALID -> throw HttpFailure(401)
                FakeAuth.OK -> throw IOException("offline after auth")
            }
        }
    }

    private class UnauthorizedTransport : ChatTransport {
        override suspend fun call(bridge: Bridge, action: String, args: Map<String, Any?>): JValue =
            throw HttpFailure(401)
    }

    private class RecordingTransport : ChatTransport {
        val addresses = mutableListOf<String>()

        override suspend fun call(bridge: Bridge, action: String, args: Map<String, Any?>): JValue {
            addresses += bridge.address
            throw IOException("offline")
        }
    }

    private object FakeUpdateHttp : UpdateHttpClient {
        override fun fetchText(url: String, connectTimeoutMs: Int, readTimeoutMs: Int): UpdateResponse =
            UpdateResponse(404)

        override fun downloadTo(
            url: String,
            destination: File,
            connectTimeoutMs: Int,
            readTimeoutMs: Int,
            onProgress: (Long, Long) -> Unit,
        ): UpdateResponse = UpdateResponse(404)
    }

    private class MemoryPrefs : SharedPreferences {
        private val values = LinkedHashMap<String, Any>()

        override fun getAll(): MutableMap<String, *> = HashMap(values)

        override fun getString(key: String?, defValue: String?): String? =
            values[key] as? String ?: defValue

        override fun getStringSet(key: String?, defValues: MutableSet<String>?): MutableSet<String>? =
            @Suppress("UNCHECKED_CAST")
            (values[key] as? MutableSet<String>) ?: defValues

        override fun getInt(key: String?, defValue: Int): Int =
            values[key] as? Int ?: defValue

        override fun getLong(key: String?, defValue: Long): Long =
            values[key] as? Long ?: defValue

        override fun getFloat(key: String?, defValue: Float): Float =
            values[key] as? Float ?: defValue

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
