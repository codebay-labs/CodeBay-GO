package com.codebay.chat

import com.codebay.chat.core.*
import java.io.IOException
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import kotlinx.coroutines.withTimeout
import org.junit.Assert.*
import org.junit.Test

class MeshRouterTest {
    private val a = SavedSession("100.64.0.10:8787", "a".repeat(64))
    private val b = SavedSession("100.64.0.11:8787", "b".repeat(64))
    private val session = a.copy(workspace = "space", replicas = listOf(b))

    @Test fun boundedMeshHistoryAdvertisesCapabilityAndCoverage() = runBlocking {
        val repo = ChatRepository(ChatTransport { _, action, args ->
            if (action == "mesh") {
                assertEquals("1", args["history_window"])
                Json.parse("""{"workspace":"space","node":1,"owner":0,"progress":{},"history_since":12345,"copies":0,"online":1}""")
            } else JValue.Null
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint,a.token), meshSession=session)
        repo.callRaw("inbox")
        assertEquals(12345L,repo.routeStatus().historySince)
        assertEquals(0,repo.routeStatus().copies)
    }

    @Test fun encryptedPayloadRoundTrip() {
        assertEquals(session, SessionCodec.decode(SessionCodec.encode(session)))
        assertEquals(a, SessionCodec.decode(SessionCodec.encode(a)))
        val invites = listOf(a, b).map {
            """{"type":"codebay.chat.pair","v":1,"endpoint":"${it.endpoint}","code":"${"A".repeat(43)}"}"""
        }
        assertEquals(invites, meshInvites("codebay://mesh#" + Json.stringify(invites)))
    }

    @Test fun offlineSwitchRejectsStaleAndForeignNodes() = runBlocking {
        var online = true
        var version = 3
        var space = "space"
        val used = mutableListOf<String>()
        val repo = ChatRepository(ChatTransport { bridge, action, _ ->
            val first = bridge.address == a.endpoint
            if (first && !online) throw IOException("offline")
            assertEquals(if (first) a.token else b.token, bridge.credential().second)
            if (action == "mesh") {
                Json.parse("""{"workspace":"$space","node":${if (first) 1 else 2},"owner":0,"progress":{"1":${if (first) 4 else version}}}""")
            } else {
                used.add(bridge.address)
                JValue.Null
            }
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = session)
        repo.callRaw("inbox")
        online = false
        assertTrue(runCatching { repo.callRaw("inbox") }.exceptionOrNull() is IOException)
        version = 4
        space = "other"
        assertTrue(runCatching { repo.callRaw("inbox") }.exceptionOrNull() is IOException)
        space = "space"
        repo.callRaw("inbox")
        assertEquals(listOf(a.endpoint, b.endpoint), used)
        assertEquals(b.endpoint, repo.currentAddress())
    }

    @Test fun onlyOwnerExecutesEvenWhenReplyIsLost() = runBlocking {
        val writes = mutableListOf<String>()
        val repo = ChatRepository(ChatTransport { bridge, action, _ ->
            if (action == "mesh") {
                Json.parse("""{"workspace":"space","node":${if (bridge.address == a.endpoint) 1 else 2},"owner":2,"progress":{}}""")
            } else {
                writes.add(bridge.address)
                throw IOException("lost reply")
            }
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = session)
        val failure = runCatching { repo.callRaw("send", mapOf("group_id" to "group")) }.exceptionOrNull()
        assertTrue(failure is RouteWriteUncertainException)
        assertEquals(listOf(b.endpoint), writes)
    }

    @Test fun claimedOutboxCannotBeReplayedAfterRestart() {
        val store = object : SessionStore {
            var data: SavedSession? = session
            override fun load() = data
            override fun clear() { data = null }
            override fun save(endpoint: String, token: String, tlsFingerprint: String?) = false
            override fun saveSession(session: SavedSession): Boolean {
                data = SessionCodec.decode(SessionCodec.encode(session))
                return data != null
            }
        }
        val queue = MeshOutbox(store, session)
        val item = DeferredSend(-1, "chat", Route("group", "topic"), "pending", 0, 100)
        assertTrue(queue.enqueue(item))
        assertTrue(queue.claim(item))
        val restored = MeshOutbox(store, requireNotNull(store.load()))
        assertFalse(restored.claim(restored.entries.first()))
        assertTrue(queue.release(item))
        assertTrue(queue.claim(item))
        store.clear()
        assertFalse(queue.release(item))
        assertNull(store.load())
    }

    @Test fun ownerOfflineNeverSendsToReplica() = runBlocking {
        val repo = ChatRepository(ChatTransport { bridge, action, _ ->
            assertEquals("mesh", action)
            if (bridge.address == a.endpoint) throw IOException("offline")
            Json.parse("""{"workspace":"space","node":2,"owner":1,"progress":{}}""")
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = session)
        val failure = runCatching { repo.callRaw("send", mapOf("group_id" to "group")) }.exceptionOrNull()
        assertTrue(failure is OwnerUnavailable)
    }

    @Test fun automaticDirectoryPinsEachPeerAndKeepsTheOriginalPairing() {
        val status = Json.parse("""{"managed":true,"workspace":"space","node":1,"directory":{"2":{"tailscale":"100.64.0.11:8787","lan":["192.168.1.20:8788"],"fingerprint":"${"f".repeat(64)}"}}}""") as JValue.Obj
        val joined = requireNotNull(MeshDirectory.merge(a, status))
        assertEquals(a.token, joined.token)
        assertEquals("325c99fe387dfaeddcf49571833666f51985f47e4d55d33b14caad15dc505f09", joined.replicas.single().token)
        assertEquals("f".repeat(64), joined.replicas.single().desktopFingerprintValue())
        assertEquals(joined, SessionCodec.decode(SessionCodec.encode(joined)))
        assertNull(MeshDirectory.merge(joined, status))
        assertNull(MeshDirectory.merge(joined.copy(workspace = "other"), status))
        val invalid = Json.parse("""{"managed":true,"workspace":"space","node":1,"directory":{"2":{"lan":["192.168.1.20:8788"]}}}""") as JValue.Obj
        assertTrue(runCatching { MeshDirectory.merge(a, invalid) }.isFailure)
    }

    @Test fun fullyOfflineAndUnknownOwnerAreRetryableOnlyBeforeSend() = runBlocking {
        var mode = "offline"
        var writes = 0
        val repo = ChatRepository(ChatTransport { _, action, _ ->
            if (action != "mesh") { writes++; error("must not dispatch") }
            when (mode) {
                "offline" -> throw IOException("offline")
                "denied" -> throw HttpFailure(401)
                else -> Json.parse("""{"workspace":"space","node":1,"owner":0,"progress":{}}""")
            }
        }) {}
        fun install() = repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = session)
        suspend fun sendFailure() = runCatching { repo.callRaw("send", mapOf("group_id" to "group")) }.exceptionOrNull()
        install()
        assertTrue(sendFailure() is OwnerUnavailable)
        mode = "unknown"
        install()
        assertTrue(sendFailure() is OwnerUnavailable)
        mode = "denied"
        install()
        assertEquals(401, (sendFailure() as HttpFailure).status)
        assertEquals(0, writes)
    }

    @Test fun nodeIdentityAndLateVersionsAreCheckedBeforeAndAfterRead() = runBlocking {
        val bound = session.copy(nodeId = 1, replicas = listOf(b.copy(nodeId = 2)))
        var primaryStatus = 0
        var foreign = true
        val writes = mutableListOf<String>()
        val floors = mutableListOf<Map<String, Long>>()
        val repo = ChatRepository(ChatTransport { bridge, action, _ ->
            val first = bridge.address == a.endpoint
            if (action == "mesh") {
                val node = if (first) 1 else if (foreign) 1 else 2
                val progress = if (first && ++primaryStatus == 2) 3 else 4
                Json.parse("""{"workspace":"space","node":$node,"owner":0,"progress":{"1":$progress}}""")
            } else { writes.add(bridge.address); JValue.Null }
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = bound, progress = mapOf("1" to 4), saveProgress = { floors.add(it) })
        assertTrue(runCatching { repo.callRaw("inbox") }.isFailure)
        assertEquals(listOf(a.endpoint), writes)
        assertTrue(floors.isEmpty())
        foreign = false
        primaryStatus = 1
        repo.callRaw("inbox")
        assertEquals(b.endpoint, repo.currentAddress())
        assertEquals(listOf(a.endpoint, b.endpoint), writes)
    }

    @Test fun directoryComesFromOnlinePeerAndNeverRollsBackOrLosesQueue() = runBlocking {
        val pending = DeferredSend(-7, "chat", Route("group", "topic"), "pending", 0, 100)
        val base = session.copy(nodeId = 1, directoryVersion = 4, replicas = listOf(b.copy(nodeId = 2)), outbox = listOf(pending))
        fun status(revision: Int, peerRoutes: String) = Json.parse("""{"managed":true,"workspace":"space","node":2,"owner":0,"progress":{},"directory_version":$revision,"directory":$peerRoutes}""") as JValue.Obj
        val directory = """{"2":{"tailscale":"100.64.0.11:8787"},"3":{"tailscale":"100.64.0.12:8787"}}"""
        val repo = ChatRepository(ChatTransport { bridge, _, _ ->
            if (bridge.address == a.endpoint) throw IOException("offline")
            status(5, directory)
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = base)
        val updated = requireNotNull(MeshDirectory.merge(base, requireNotNull(repo.meshDirectory(base))))
        assertEquals(5L, updated.directoryVersion)
        assertEquals(listOf(2L, 3L), updated.replicas.map { it.nodeId })
        assertEquals(base.outbox, updated.outbox)
        assertEquals(updated, SessionCodec.decode(SessionCodec.encode(updated)))
        assertNull(MeshDirectory.merge(updated, status(3, "{}")))
        assertNull(MeshDirectory.merge(updated, status(5, "{}")))
        val revoked = requireNotNull(MeshDirectory.merge(updated, status(6, "{}")))
        assertTrue(revoked.replicas.isEmpty())
        assertEquals(a.token, revoked.token)
    }

    @Test fun unpairRequiresEveryRegisteredNodeToConfirmOrRejectAuthorization() = runBlocking {
        var secondOnline = false
        var firstRevoked = false
        val calls = mutableListOf<String>()
        val repo = ChatRepository(ChatTransport { bridge, action, _ ->
            assertEquals("unpair", action)
            calls.add(bridge.address)
            if (bridge.address == a.endpoint) {
                if (firstRevoked) throw HttpFailure(401)
                firstRevoked = true
            } else if (!secondOnline) throw IOException("offline")
            Json.parse("""{"ok":true}""")
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = session)
        assertTrue(runCatching { repo.callRaw("unpair") }.isFailure)
        secondOnline = true
        assertEquals(true, (repo.callRaw("unpair") as JValue.Obj).bool("ok"))
        assertEquals(listOf(a.endpoint, b.endpoint, a.endpoint, b.endpoint), calls)
    }

    @Test fun duplicateEndpointDirectoryCannotReplaceExistingPairing() {
        val conflict = Json.parse("""{"managed":true,"workspace":"space","node":1,"directory_version":1,"directory":{"2":{"tailscale":"100.64.0.10:8787"}}}""") as JValue.Obj
        assertTrue(runCatching { MeshDirectory.merge(a, conflict) }.isFailure)
    }

    @Test fun singleNodeLateAuthorizationDenialDoesNotRevokeWorkspaceOrReplayWrite() = runBlocking {
        val writes = mutableListOf<String>()
        val repo = ChatRepository(ChatTransport { bridge, action, _ ->
            val node = if (bridge.address == a.endpoint) 1 else 2
            if (action == "mesh") Json.parse("""{"workspace":"space","node":$node,"owner":1,"progress":{}}""")
            else if (action == "send") { writes.add(bridge.address); throw HttpFailure(401) }
            else JValue.Null
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = session)
        val failure = runCatching { repo.callRaw("send", mapOf("group_id" to "group")) }.exceptionOrNull()
        assertEquals(403, (failure as HttpFailure).status)
        assertEquals(listOf(a.endpoint), writes)
        repo.callRaw("inbox")
        assertEquals(2, repo.routeStatus().meshSize)
    }

    @Test fun sourceOnlyReadNeverSubstitutesAnotherNodeOrAdvancesFloor() = runBlocking {
        var originOnline = true
        val requests = mutableListOf<String>(); val progress = mutableListOf<Map<String, Long>>()
        val bound = session.copy(nodeId = 1, replicas = listOf(b.copy(nodeId = 2)))
        val repo = ChatRepository(ChatTransport { bridge, action, args ->
            val origin = bridge.address == b.endpoint
            if (origin && !originOnline) throw IOException("offline")
            if (action == "mesh") Json.parse("""{"workspace":"space","node":${if (origin) 2 else 1},"owner":1,"progress":{"1":${if (origin) 2 else 10}}}""")
            else { assertFalse(args.containsKey("_origin_node")); requests.add(bridge.address); JValue.Str("exact bytes") }
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = bound, progress = mapOf("1" to 10), saveProgress = { progress.add(it) })
        assertEquals(JValue.Str("exact bytes"), repo.callRaw("deliverable_artifact_blob", mapOf("_origin_node" to 2L)))
        assertEquals(listOf(b.endpoint), requests); assertTrue(progress.isEmpty()); assertEquals(a.endpoint, repo.currentAddress())
        originOnline = false
        assertTrue(runCatching { repo.callRaw("deliverable_artifact_blob", mapOf("_origin_node" to 2L)) }.exceptionOrNull() is OriginUnavailableException)
        assertEquals(listOf(b.endpoint), requests)
    }

    @Test fun immutableFilePreviewMayReadReplicaWhileOwnerOffline() = runBlocking {
        val repo = ChatRepository(ChatTransport { bridge, action, _ ->
            if (bridge.address == a.endpoint) throw IOException("offline")
            if (action == "mesh") Json.parse("""{"workspace":"space","node":2,"owner":1,"progress":{}}""")
            else Json.parse("""{"immutable":true,"text":"saved"}""")
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = session)
        val response = repo.callRaw("file_preview", mapOf("group_id" to "g")) as JValue.Obj
        assertTrue(response.bool("immutable"))
    }
    @Test fun successfulFilePreviewSurvivesUnrelatedMeshProgress() = runBlocking {
        var frontier = 10
        val repo = ChatRepository(ChatTransport { bridge, action, _ ->
            val node = if (bridge.address == a.endpoint) 1 else 2
            if (action == "mesh") Json.parse("""{"workspace":"space","node":$node,"owner":1,"progress":{"1":$frontier}}""")
            else if (action == "file_preview" && node == 1) {
                frontier++
                Json.parse("""{"path":"go.mod","text":"module example","source":"live"}""")
            } else throw HttpFailure(409)
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = session, progress = mapOf("1" to 10))
        val preview = repo.callRaw("file_preview", mapOf("group_id" to "g")) as JValue.Obj
        assertEquals("module example", preview.string("text"))
    }

    @Test fun filePreviewDoesNotWaitForUnrelatedInboxRequest() = runBlocking {
        val inboxStarted = CompletableDeferred<Unit>()
        val releaseInbox = CompletableDeferred<Unit>()
        val repo = ChatRepository(ChatTransport { _, action, _ ->
            when (action) {
                "mesh" -> Json.parse("""{"workspace":"space","node":1,"owner":1,"progress":{}}""")
                "inbox" -> { inboxStarted.complete(Unit); releaseInbox.await(); JValue.Null }
                "file_preview" -> JValue.Str("file")
                else -> error(action)
            }
        }) {}
        repo.updatePairing(Bridge.restore(a.endpoint, a.token), meshSession = session)
        val inbox = async { repo.callRaw("inbox") }
        inboxStarted.await()
        try {
            assertEquals(JValue.Str("file"), withTimeout(500) { repo.callRaw("file_preview", mapOf("group_id" to "g")) })
        } finally {
            releaseInbox.complete(Unit)
            inbox.await()
        }
    }

    @Test fun previewFallsBackToOwnerWithoutChangingTimelineRoute() = runBlocking {
        val reads = mutableListOf<Long>()
        val bound = session.copy(nodeId = 1, replicas = listOf(b.copy(nodeId = 2)))
        val repo = ChatRepository(ChatTransport { bridge, action, _ ->
            val node = if (bridge.address == b.endpoint) 2L else 1L
            when (action) {
                "mesh" -> Json.parse("""{"workspace":"space","node":$node,"owner":2,"progress":{"1":10}}""")
                "inbox" -> JValue.Null
                "file_preview" -> {
                    reads.add(node)
                    if (node != 2L) throw HttpFailure(409)
                    JValue.Str("owner-file")
                }
                else -> error(action)
            }
        }) {}
        repo.updatePairing(
            Bridge.restore(a.endpoint, a.token),
            routes = listOf(PairRoute(PairRouteKind.Tailscale, a.endpoint), PairRoute(PairRouteKind.Tailscale, "100.64.0.12:8787")),
            meshSession = bound,
        )
        repo.callRaw("inbox")
        assertEquals(JValue.Str("owner-file"), repo.callRaw("file_preview", mapOf("group_id" to "g")))
        assertEquals(listOf(1L, 2L), reads)
        assertEquals(a.endpoint, repo.currentAddress())
    }

}
