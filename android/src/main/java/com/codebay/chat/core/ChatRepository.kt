package com.codebay.chat.core

import com.codebay.chat.Bridge
import com.codebay.chat.HttpFailure
import com.codebay.chat.PairRoute
import java.io.IOException
import kotlinx.coroutines.async
import kotlinx.coroutines.awaitAll
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

data class DmLookup(val group: GroupDto, val topic: TopicDto)
data class ChannelLoad(val inbox: InboxDto, val raw: String?)
data class PageLoad(val page: MessagePageDto, val rawMessages: List<JValue>?)

class ChatRepository private constructor(
    private val transport: ChatTransport?,
    private val legacy: (suspend (String, Map<String, Any?>) -> JValue)?,
    private val onRoute: (RouteStatus) -> Unit,
) {
    /** Legacy constructor used by pure-JVM repository tests. */
    constructor(call: suspend (String, Map<String, Any?>) -> JValue) : this(null, call, {})

    constructor(transport: ChatTransport, onRoute: (RouteStatus) -> Unit) :
        this(transport, null, onRoute)

    private data class Snapshot(
        val generation: Long,
        val primary: Bridge?,
        val direct: Bridge?,
        val mode: RouteMode,
    )

    private val lock = Any()
    internal val changes = kotlinx.coroutines.channels.Channel<Long>(kotlinx.coroutines.channels.Channel.CONFLATED)
    private var resync = false

    private fun observe(bridge: Bridge) {
        val epoch = generation
        bridge.rpc.invalidate = { reset ->
            synchronized(lock) {
                if (generation == epoch && (primary === bridge || direct === bridge)) {
                    resync = resync || reset
                    changes.trySend(epoch)
                }
            }
        }
    }

    internal fun takeReset(epoch: Long): Boolean? = synchronized(lock) {
        if (epoch != generation) null else resync.also { resync = false }
    }

    internal fun connected() = synchronized(lock) { (direct ?: primary)?.rpc?.connected == true }

    internal fun disconnect() = synchronized(lock) {
        for (route in candidates + listOfNotNull(direct)) {
            route.rpc.invalidate = null
            route.rpc.disconnect()
        }
    }

    private val probeMutex = Mutex()
    private var mesh: MeshRouter? = null
    private var meshSize = 0
    private var meshVersion: MeshVersion? = null
    private var generation = 0L
    private var primary: Bridge? = null
    private var candidates: List<Bridge> = emptyList()
    private var preference = RoutePreference.Auto
    private var direct: Bridge? = null
    private var directInfo: DirectInfo? = null
    private var mode = RouteMode.None
    private var reason = ""
    private var probeFailures = 0
    private var lanCandidateFailures = 0
    private var nextProbeAt = 0L

    /** Atomically installs a new logical pairing and drops any direct route. */
    fun updatePairing(
        bridge: Bridge,
        routes: List<PairRoute> = emptyList(),
        routePreference: RoutePreference = RoutePreference.Auto,
        desktopFingerprint: String? = null,
        meshSession: SavedSession? = null,
        progress: Map<String, Long> = emptyMap(),
        saveProgress: suspend (Map<String, Long>) -> Unit = {},
    ) {
        synchronized(lock) {
            val token = bridge.credential().second
            val fingerprint = desktopFingerprint ?: bridge.fingerprint()
            val built = ArrayList<Bridge>()
            val seen = HashSet<String>()
            for (route in routes) {
                if (!seen.add(route.endpoint)) continue
                val fp = if (Bridge.requiresFingerprint(route.endpoint)) fingerprint else null
                runCatching { Bridge.restore(route.endpoint, token, fp) }.getOrNull()?.let { built.add(it) }
            }
            if (built.none { it.address == bridge.address }) built.add(0, bridge)
            disconnect()
            resync = false
            generation += 1
            mesh?.close()
            mesh = null
            meshSize = 0
            meshVersion = null
            val workspace = meshSession?.workspace
            if (workspace != null && transport != null) {
                val nodes = listOf(built) + meshSession.replicas.map { saved ->
                    (saved.routes.map { it.endpoint } + saved.endpoint).distinct().map { endpoint ->
                        val fp = if (Bridge.requiresFingerprint(endpoint)) saved.desktopFingerprintValue() else null
                        Bridge.restore(endpoint, saved.token, fp)
                    }
                }
                meshSize = nodes.size
                val ids = listOf(meshSession.nodeId) + meshSession.replicas.map { it.nodeId }
                val expected = nodes.zip(ids).flatMap { (bridges, id) ->
                    if (id == null) emptyList() else bridges.map { it to id }
                }.toMap()
                mesh = MeshRouter(workspace, nodes, transport, progress, saveProgress, expected)
                candidates = nodes.flatten()
            } else candidates = built
            candidates.forEach(::observe)
            preference = routePreference
            direct = null
            directInfo = null
            probeFailures = 0
            lanCandidateFailures = 0
            nextProbeAt = 0L
            primary = chooseInitialLocked(built, bridge)
            mode = routeModeFor(primary!!.address)
            reason = if (preference != RoutePreference.Auto &&
                !matchesPreference(primary!!.address, preference)
            ) {
                "route_unavailable"
            } else {
                ""
            }
            publishLocked()
        }
    }

    fun routePreference(): RoutePreference = synchronized(lock) { preference }

    fun clearPairing() {
        synchronized(lock) {
            disconnect()
            resync = false
            generation += 1
            mesh?.close()
            mesh = null
            meshSize = 0
            meshVersion = null
            primary = null
            candidates = emptyList()
            preference = RoutePreference.Auto
            direct = null
            directInfo = null
            probeFailures = 0
            lanCandidateFailures = 0
            nextProbeAt = 0L
            mode = RouteMode.None
            reason = ""
            publishLocked()
        }
    }

    fun pairingGeneration(): Long = synchronized(lock) { generation }

    fun routeStatus(): RouteStatus = synchronized(lock) {
        RouteStatus(
            mode, reason, meshSize, if (meshSize > 0) primary?.address.orEmpty() else "",
            meshVersion?.online ?: 0, meshVersion?.copies ?: 0, meshVersion?.historySince ?: 0,
        )
    }

    // Any authenticated, known mesh node may advertise a newer signed directory.
    internal suspend fun meshDirectory(saved: SavedSession): JValue.Obj? {
        val client = transport ?: return null
        val known = listOf(saved) + saved.replicas
        val roots = synchronized(lock) {
            (listOfNotNull(direct, primary) + candidates).distinct().filter { route ->
                known.any { it.token == route.credential().second }
            }
        }
        var best: JValue.Obj? = null
        for (root in roots) {
            val source = known.first { it.token == root.credential().second }
            val candidate = try {
                client.call(root, "mesh", mapOf("history_window" to "1")) as? JValue.Obj ?: continue
            } catch (cancelled: kotlinx.coroutines.CancellationException) {
                throw cancelled
            } catch (_: Exception) {
                continue
            }
            val version = runCatching { MeshVersion.parse(candidate) }.getOrNull() ?: continue
            if (saved.workspace != null && version.workspace != saved.workspace) continue
            if (source.nodeId != null && version.node != source.nodeId) continue
            val revision = candidate.optLong("directory_version", 0L)
            if (revision > saved.directoryVersion && candidate.optBool("managed")) return candidate
            if (source === saved && version.node == 1L && revision >= saved.directoryVersion) best = candidate
        }
        return best
    }

    fun currentAddress(): String = synchronized(lock) { primary?.address ?: "" }

    fun currentDirectInfo(): DirectInfo? = synchronized(lock) { directInfo }

    fun resetNetworkBackoff() {
        synchronized(lock) {
            probeFailures = 0
            lanCandidateFailures = 0
            nextProbeAt = 0L
        }
    }

    /** Resets route selection after a network change and returns to the primary pairing endpoint. */
    fun onNetworkChanged() {
        synchronized(lock) {
            probeFailures = 0
            lanCandidateFailures = 0
            nextProbeAt = 0L
            directInfo = null
            direct?.rpc?.disconnect()
            direct = null
            candidates.forEach { it.rpc.disconnect() }
            if (candidates.isNotEmpty()) {
                primary = chooseInitialLocked(candidates, candidates.first())
                mode = routeModeFor(primary!!.address)
                reason = if (preference != RoutePreference.Auto &&
                    !matchesPreference(primary!!.address, preference)
                ) {
                    "route_unavailable"
                } else {
                    ""
                }
            }
            publishLocked()
        }
    }

    fun nextProbeWaitMs(): Long = synchronized(lock) {
        maxOf(0L, nextProbeAt - System.currentTimeMillis())
    }

    private fun classify(address: String): RouteMode = routeModeFor(address)

    private fun routeModeFor(address: String): RouteMode {
        if (address.startsWith("https://")) return RouteMode.Relay
        val host = address.substringBeforeLast(':')
        if (host.endsWith(".local")) return RouteMode.Lan
        val parts = host.split('.').mapNotNull { it.toIntOrNull() }
        if (parts.size == 4 && parts[0] == 100 && parts[1] in 64..127) return RouteMode.Tailscale
        return RouteMode.Lan
    }

    private fun matchesPreference(address: String, pref: RoutePreference): Boolean = when (pref) {
        RoutePreference.Auto -> true
        RoutePreference.Tailscale -> routeModeFor(address) == RouteMode.Tailscale
        RoutePreference.Relay -> routeModeFor(address) == RouteMode.Relay
        RoutePreference.Lan -> routeModeFor(address) == RouteMode.Lan
    }

    private fun chooseInitialLocked(list: List<Bridge>, fallback: Bridge): Bridge {
        if (preference == RoutePreference.Auto) {
            return list.firstOrNull { matchesPreference(it.address, RoutePreference.Tailscale) }
                ?: list.firstOrNull { matchesPreference(it.address, RoutePreference.Relay) }
                ?: list.firstOrNull { matchesPreference(it.address, RoutePreference.Lan) }
                ?: fallback
        }
        return list.firstOrNull { matchesPreference(it.address, preference) } ?: list.firstOrNull() ?: fallback
    }

    // Only use a confirmed LAN route for writes.
    private fun routeOrderLocked(write: Boolean): List<Bridge> {
        val current = primary ?: return emptyList()
        val ordered = listOf(current) + candidates.filter { it.address != current.address }
        val (local, remote) = ordered.partition { classify(it.address) == RouteMode.Lan }
        val allowed = remote.filter { matchesPreference(it.address, preference) }
        if (preference == RoutePreference.Lan || remote.isEmpty()) return local
        if (write || System.currentTimeMillis() < nextProbeAt) {
            return if (current in local) listOf(current) + allowed else allowed
        }
        return local + allowed
    }

    private fun publishLocked() {
        onRoute(routeStatus())
    }

    private suspend fun dispatch(action: String, args: Map<String, Any?>): JValue {
        val legacyCall = legacy
        if (legacyCall != null) return legacyCall(action, args)
        val client = transport ?: throw HttpFailure(401)
        val snapshot = synchronized(lock) {
            Snapshot(generation, primary, direct, mode)
        }
        val primaryBridge = snapshot.primary ?: throw HttpFailure(401)
        val write = action in WRITE_ACTIONS
        val key = if (write && action != "unpair" && client is KeyedTransport) java.util.UUID.randomUUID().toString() else null
        val router = synchronized(lock) {
            if (generation != snapshot.generation) throw IOException("pairing changed")
            mesh
        }
        if (router != null) {
            return router.call(action, args, write, key) { route, version ->
                synchronized(lock) {
                    if (generation == snapshot.generation) {
                        meshVersion = version
                        selectRoute(generation, route, "")
                        publishLocked()
                    }
                }
            }
        }
        if (((args["_origin_node"] as? Number)?.toLong() ?: 0L) > 0L) throw OriginUnavailableException()
        val directBridge = snapshot.direct
        if (snapshot.mode == RouteMode.LanDirect && directBridge != null) {
            try {
                return if (key != null && client is KeyedTransport) client.callKeyed(directBridge, action, args, key)
                else client.call(directBridge, action, args)
            } catch (failure: HttpFailure) {
                if (failure.status == 401) {
                    val revoked = confirmRevokedViaRelay(client, primaryBridge)
                    if (revoked == true) {
                        clearDirectLocked(snapshot.generation, "auth_rejected")
                        throw failure
                    }
                    clearDirectLocked(snapshot.generation, "auth_rejected")
                    if (write) throw RouteWriteUncertainException(failure)
                    return client.call(primaryBridge, action, args)
                }
                throw failure
            } catch (io: IOException) {
                clearDirectLocked(snapshot.generation, "disconnected")
                if (write && (key == null || com.codebay.chat.RelayE2ee.isPinFailure(io))) throw RouteWriteUncertainException(io)
                return callCandidates(client, snapshot.generation, action, args, write, key, "disconnected")
            }
        }
        return callCandidates(client, snapshot.generation, action, args, write, key)
    }

    // Only a keyed operation may cross routes after an ambiguous write.
    private suspend fun callCandidates(
        client: ChatTransport,
        expectedGeneration: Long,
        action: String,
        args: Map<String, Any?>,
        write: Boolean,
        key: String?,
        successReason: String = "",
    ): JValue {
        val order = synchronized(lock) {
            if (generation != expectedGeneration) {
                throw IOException("pairing changed")
            }
            routeOrderLocked(write)
        }
        if (order.isEmpty()) throw IOException("route unavailable")
        var last: Exception? = null
        for (bridge in order) {
            if (pairingGeneration() != expectedGeneration) throw IOException("pairing changed")
            try {
                val result = try {
                    if (key != null && client is KeyedTransport) client.callKeyed(bridge, action, args, key)
                    else client.call(bridge, action, args)
                } catch (io: IOException) {
                    if (write || !Bridge.isRelayEndpoint(bridge.address) ||
                        com.codebay.chat.RelayE2ee.isPinFailure(io)
                    ) throw io
                    kotlinx.coroutines.delay(1100)
                    if (pairingGeneration() != expectedGeneration) throw io
                    client.call(bridge, action, args)
                }
                selectRoute(expectedGeneration, bridge, successReason)
                return result
            } catch (failure: HttpFailure) {
                // 401/403 are deterministic auth rejections; never replay a write.
                if (failure.status == 401 || write) throw failure
                last = failure
            } catch (io: IOException) {
                if (classify(bridge.address) == RouteMode.Lan) {
                    synchronized(lock) {
                        if (generation == expectedGeneration) {
                            val backoff = minOf(300_000L, 30_000L shl minOf(lanCandidateFailures, 3))
                            lanCandidateFailures += 1
                            nextProbeAt = System.currentTimeMillis() + backoff
                            if (primary == bridge) {
                                candidates.firstOrNull {
                                    classify(it.address) != RouteMode.Lan && matchesPreference(it.address, preference)
                                }?.let { selectRoute(expectedGeneration, it, "disconnected") }
                            }
                        }
                    }
                }
                if (write && (key == null || bridge === order.last() || com.codebay.chat.RelayE2ee.isPinFailure(io))) throw RouteWriteUncertainException(io)
                last = io
            }
        }
        throw last ?: IOException("route unavailable")
    }

    private fun selectRoute(expectedGeneration: Long, bridge: Bridge, nextReason: String) {
        synchronized(lock) {
            if (generation != expectedGeneration || direct != null) return
            if (primary === bridge && reason.isEmpty()) return
            if (classify(bridge.address) == RouteMode.Lan) lanCandidateFailures = 0
            if (mesh != null && primary !== bridge) {
                resync = true
                changes.trySend(generation)
            }
            primary = bridge
            direct = null
            mode = routeModeFor(bridge.address)
            reason = nextReason
            publishLocked()
        }
    }

    private suspend fun confirmRevokedViaRelay(client: ChatTransport, primaryBridge: Bridge): Boolean? {
        return try {
            client.call(primaryBridge, "inbox", emptyMap())
            false
        } catch (failure: HttpFailure) {
            when (failure.status) {
                401 -> true
                else -> null
            }
        } catch (_: Exception) {
            null
        }
    }

    private fun clearDirectLocked(expectedGeneration: Long, nextReason: String) {
        synchronized(lock) {
            if (generation != expectedGeneration) return
            direct?.rpc?.disconnect()
            direct = null
            mode = primary?.let { classify(it.address) } ?: RouteMode.None
            reason = nextReason
            if (nextReason == "disconnected") {
                probeFailures = maxOf(probeFailures, 1)
                nextProbeAt = System.currentTimeMillis() + 2000L
            }
            publishLocked()
        }
    }

    /** Reads direct capability through the authenticated current route. */
    suspend fun resolveDirectInfo(): DirectInfo? {
        val (gen, bridge, pref) = synchronized(lock) {
            Triple(generation, primary, preference)
        }
        val current = bridge ?: return null
        if (classify(current.address) == RouteMode.Lan || pref == RoutePreference.Lan) return null
        val client = transport ?: return null
        val info = try {
            ApiParsing.parseDirectInfo(client.call(current, "direct", emptyMap()))
        } catch (failure: HttpFailure) {
            if (failure.status == 401) throw failure
            if (failure.status == 404) {
                synchronized(lock) {
                    if (generation != gen) return null
                    directInfo = null
                    if (mode == RouteMode.Relay) {
                        reason = "unsupported"
                        publishLocked()
                    }
                }
                return null
            }
            throw failure
        }
        synchronized(lock) {
            if (generation != gen || current != primary) return null
            val pin = candidates.firstNotNullOfOrNull { it.fingerprint() }
            if (info.direct && pin != null && info.tlsFingerprint != pin) return null
            directInfo = info
            if (mode == RouteMode.Relay && !info.direct) {
                reason = "unsupported"
                publishLocked()
            }
        }
        return info
    }

    /** Probes a discovered LAN service using its pinned certificate and read-only API. */
    suspend fun probeDirect(service: LanService): Boolean {
        val client = transport ?: return false
        probeMutex.withLock {
            val candidate = synchronized(lock) {
                if (preference == RoutePreference.Lan) return false
                if (direct?.address == service.endpoint) return true
                val info = directInfo ?: return false
                val currentPrimary = primary ?: return false
                if (!DirectRouting.matches(service, info)) return false
                if (System.currentTimeMillis() < nextProbeAt) return false
                Triple(generation, currentPrimary, info)
            }
            val gen = candidate.first
            val token = candidate.second.credential().second
            val info = candidate.third
            val pinned = try {
                Bridge.pinned(service.endpoint, token, info.tlsFingerprint, connectTimeoutMs = 2000, readTimeoutMs = 3000)
            } catch (_: Exception) {
                noteProbeFailure(gen)
                return false
            }
            val ok = try {
                ApiParsing.parseInbox(client.call(pinned, "inbox", emptyMap()))
                true
            } catch (_: Exception) {
                false
            }
            synchronized(lock) {
                if (generation != gen || primary != candidate.second || directInfo != info) {
                    pinned.rpc.disconnect()
                    return false
                }
                if (ok) {
                    direct?.rpc?.disconnect()
                    direct = pinned
                    observe(pinned)
                    probeFailures = 0
                    nextProbeAt = 0L
                    mode = RouteMode.LanDirect
                    reason = ""
                    publishLocked()
                    return true
                }
                pinned.rpc.disconnect()
                probeFailures += 1
                val shift = minOf(probeFailures - 1, 5)
                val delay = minOf(60_000L, 2000L shl shift)
                nextProbeAt = System.currentTimeMillis() + delay
                if (mode == RouteMode.Relay) reason = "probe_failed"
                publishLocked()
                return false
            }
        }
    }

    private fun noteProbeFailure(expectedGeneration: Long) {
        synchronized(lock) {
            if (generation != expectedGeneration) return
            probeFailures += 1
            val shift = minOf(probeFailures - 1, 5)
            nextProbeAt = System.currentTimeMillis() + minOf(60_000L, 2000L shl shift)
            if (mode == RouteMode.Relay) reason = "probe_failed"
            publishLocked()
        }
    }

    private suspend fun call(action: String, args: Map<String, Any?> = emptyMap()): JValue =
        dispatch(action, args)

    internal suspend fun callRaw(action: String, args: Map<String, Any?> = emptyMap()): JValue =
        call(action, args)

    suspend fun loadChannels(): InboxDto = loadChannelsWithRaw().inbox

    suspend fun loadChannelsWithRaw(): ChannelLoad {
        try {
            val response = call("inbox", emptyMap())
            return ChannelLoad(ApiParsing.parseInbox(response), Json.stringify(response))
        } catch (failure: HttpFailure) {
            if (failure.status != 404) throw failure
        }
        val groups = ApiParsing.parseGroups(call("groups", emptyMap()))
        val topics = mutableMapOf<String, List<TopicDto>>()
        for (chunk in groups.chunked(3)) {
            val rows = coroutineScope {
                chunk.map { group ->
                    async {
                        val response = call("topics", mapOf("group_id" to group.id))
                        group.id to ApiParsing.parseTopics(response)
                    }
                }.awaitAll()
            }
            rows.forEach { (groupId, list) -> topics[groupId] = list }
        }
        return ChannelLoad(
            InboxDto(
                selfAvatar = "",
                groups = groups,
                topics = topics,
                previews = emptyMap(),
            ),
            null,
        )
    }

    suspend fun fetchPage(
        route: Route,
        before: Long,
        isCurrent: () -> Boolean,
    ): MessagePageDto? = fetchPageWithRaw(route, before, isCurrent)?.page

    suspend fun fetchPageWithRaw(
        route: Route,
        before: Long,
        isCurrent: () -> Boolean,
    ): PageLoad? {
        val rows = mutableListOf<MessageDto>()
        var rawRows: MutableList<JValue>? = mutableListOf()
        var cursor = before
        var more = false
        while (true) {
            val args = linkedMapOf<String, Any?>(
                "group_id" to route.groupId,
                "topic_id" to route.topicId,
            )
            if (cursor > 0) args["before"] = cursor
            val response = call("messages", args)
            val batch = ApiParsing.parseMessagePage(response)
            if (rawRows != null) {
                if (batch.split || batch.nextPart.isNotEmpty()) {
                    rawRows = null
                } else {
                    val items = ((response as? JValue.Obj)?.get("messages") as? JValue.Arr)?.items.orEmpty()
                    rawRows.addAll(items.map(::cachedRow))
                }
            }
            val items = batch.messages.toMutableList()
            if (!isCurrent()) return null
            if (items.isEmpty()) {
                if (batch.split || batch.nextPart.isNotEmpty()) throw ApiException("empty batch")
                more = false
                break
            }
            if (cursor > 0 && items.any { it.id >= cursor }) throw ApiException("invalid cursor")
            if (batch.nextPart.isNotEmpty()) {
                if (items.size != 1) throw ApiException("invalid fragment")
                val row = items[0]
                val text = StringBuilder(row.text)
                var next = batch.nextPart
                val visited = HashSet<String>()
                while (next.isNotEmpty()) {
                    if (!visited.add(next)) throw ApiException("repeated continuation")
                    val partResponse = call(
                        "messages",
                        linkedMapOf(
                            "group_id" to route.groupId,
                            "topic_id" to route.topicId,
                            "part" to next,
                        ),
                    )
                    if (!isCurrent()) return null
                    val part = ApiParsing.parseMessagePart(partResponse)
                    if (part.id != row.id || part.text.isEmpty()) throw ApiException("message changed")
                    text.append(part.text)
                    next = part.nextPart
                }
                items[0] = row.copy(text = text.toString())
            }
            rows.addAll(0, items)
            cursor = items[0].id
            more = batch.hasMore
            if (!batch.split || !more) break
            if (rows.size >= 50) break
        }
        if (rows.size > 50) {
            val dropped = rows.size - 50
            rows.subList(0, dropped).clear()
            rawRows?.let { list ->
                if (list.size >= dropped) list.subList(0, dropped).clear()
            }
            more = true
        }
        return PageLoad(MessagePageDto(messages = rows.toList(), hasMore = more), rawRows)
    }

    private fun cachedRow(value: JValue): JValue =
        if (value is JValue.Obj) {
            JValue.Obj(value.fields.filter { it.first != "tools" && it.first != "images" })
        } else {
            value
        }

    // fetchTools loads one page of older tools before the absolute sequence cursor.
    suspend fun fetchTools(
        route: Route,
        messageId: Long,
        before: Int,
        isCurrent: () -> Boolean,
    ): MessageToolPageDto? {
        if (messageId <= 0L || before < 0) throw ApiException("invalid tool cursor")
        val args = linkedMapOf<String, Any?>(
            "group_id" to route.groupId,
            "topic_id" to route.topicId,
            "message_id" to messageId,
        )
        if (before > 0) args["before"] = before
        val page = ApiParsing.parseMessageTools(call("tools", args))
        if (!isCurrent()) return null
        if (page.start > page.total || page.start + page.tools.size > page.total) {
            throw ApiException("invalid tool page")
        }
        if (before > 0 && page.start >= before) throw ApiException("invalid tool cursor")
        return page
    }

    suspend fun send(route: Route, text: String, images: List<DraftImage> = emptyList(), replyTo: Long = 0L) {
        val args = linkedMapOf<String, Any?>(
            "group_id" to route.groupId,
            "topic_id" to route.topicId,
            "text" to text,
        )
        if (images.isNotEmpty()) {
            args["images"] = images.map {
                linkedMapOf("mime_type" to it.mimeType, "data" to it.data)
            }
        }
        if (replyTo > 0L) args["reply_to"] = replyTo
        ApiParsing.parseOk(
            call("send", args),
        )
    }

    suspend fun createTopic(groupId: String, title: String): TopicDto {
        val created = ApiParsing.parseTopicCreate(
            call("create", linkedMapOf("group_id" to groupId, "title" to title)),
        )
        return TopicDto(
            id = created.id,
            title = created.title.ifEmpty { title },
            kind = created.kind,
            status = created.status,
            createdAt = created.createdAt,
            updatedAt = created.updatedAt,
        )
    }

    suspend fun openDm(groupId: String, memberId: String): DmLookup {
        val dm = ApiParsing.parseDmCreate(
            call("dm", linkedMapOf("group_id" to groupId, "member_id" to memberId)),
        )
        val groups = ApiParsing.parseGroups(call("groups", emptyMap()))
        val group = groups.firstOrNull { it.id == dm.id && it.kind == "dm" }
            ?: throw ApiException("dm missing")
        val topics = ApiParsing.parseTopics(call("topics", mapOf("group_id" to dm.id)))
        val topic = topics.firstOrNull { it.isMain } ?: topics.firstOrNull()
            ?: throw ApiException("dm topic missing")
        if (group.members.isEmpty()) throw ApiException("dm member missing")
        return DmLookup(group, topic)
    }

    suspend fun unpair() {
        ApiParsing.parseOk(call("unpair", emptyMap()))
    }

    suspend fun setChannelHiddenInAll(groupId: String, hidden: Boolean) {
        ApiParsing.parseOk(
            call("hide_channel", linkedMapOf("group_id" to groupId, "hidden" to hidden)),
        )
    }

    suspend fun setTopicStatus(groupId: String, topicId: String, status: String) {
        ApiParsing.parseOk(
            call(
                "topic_status",
                linkedMapOf("group_id" to groupId, "topic_id" to topicId, "status" to status),
            ),
        )
    }

    suspend fun fetchFilePreview(
        groupId: String,
        topicId: String,
        messageId: Long,
        path: String,
        line: Int = 0,
        endLine: Int = 0,
        offset: Int = 0,
    ): FilePreviewDto {
        val args = linkedMapOf<String, Any?>(
            "group_id" to groupId,
            "message_id" to messageId,
            "path" to path,
        )
        if (topicId.isNotEmpty()) args["topic_id"] = topicId
        if (line > 0) args["line"] = line
        if (endLine > 0) args["end_line"] = endLine
        if (offset > 0) args["offset"] = offset
        return ApiParsing.parseFilePreview(call("file_preview", args))
    }

    internal companion object {
        val WRITE_ACTIONS = setOf("send", "create", "dm", "unpair", "hide_channel", "topic_status", "deliverable_milestone") +
            MemberBridgeActions.WRITE_ACTIONS +
            RuntimeBridgeActions.WRITE_ACTIONS +
            WorkspaceManageBridgeActions.WRITE_ACTIONS +
            QuotaBridgeActions.WRITE_ACTIONS
    }
}
