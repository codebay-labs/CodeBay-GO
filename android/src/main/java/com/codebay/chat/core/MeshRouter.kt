package com.codebay.chat.core

import com.codebay.chat.Bridge
import com.codebay.chat.HttpFailure
import com.codebay.chat.PairRouteKind
import java.io.IOException
import java.util.concurrent.ConcurrentHashMap
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.sync.Mutex
import kotlinx.coroutines.sync.withLock

internal data class MeshVersion(
    val workspace: String,
    val node: Long,
    val owner: Long,
    val progress: Map<String, Long>,
    val online: Int,
    val copies: Int,
    val historySince: Long = 0,
) {
    companion object {
        fun parse(raw: JValue): MeshVersion {
            val obj = raw as JValue.Obj
            return MeshVersion(
                obj.string("workspace").also { require(it.isNotBlank()) },
                obj.long("node").also { require(it in 1L..255L) },
                obj.long("owner").also { require(it in 0L..255L) },
                obj.obj("progress").fields.associate { (key, value) ->
                    require(key.toIntOrNull() in 1..255)
                    key to requireNotNull((value as JValue.Num).longOrNull()).also { require(it >= 0) }
                },
                obj.optLong("online", 1).toInt(),
                obj.optLong("copies", 1).toInt(),
                obj.optLong("history_since", 0).also { require(it >= 0) },
            )
        }
    }
}

internal fun meshInvites(link: String): List<String> {
    require(link.length <= 16384 && link.startsWith("codebay://mesh#"))
    val inputs = (Json.parse(link.substringAfter('#')) as JValue.Arr).strings()
    require(inputs.size in 2..16)
    require(inputs.map { Bridge.parseInvite(it).endpoint }.distinct().size == inputs.size)
    return inputs
}

// Every node has its own token and certificate. A failed write must never
// cross a node boundary, even when both routes support idempotency keys.
internal class OriginUnavailableException : IOException("origin node unavailable")

internal class MeshRouter(
    private val workspace: String,
    private val routes: List<List<Bridge>>,
    private val transport: ChatTransport,
    initial: Map<String, Long>,
    private val persist: suspend (Map<String, Long>) -> Unit,
    private val nodeIds: Map<Bridge, Long> = emptyMap(),
) {
    private class StaleReplica : IOException()
    private val mutex = Mutex()
    @Volatile private var floor = initial
    @Volatile private var active: Bridge? = null
    private val retryAt = ConcurrentHashMap<Bridge, Long>()
    @Volatile private var closed = false
    private val order = routes.flatten().sortedBy { Bridge.routeKind(it.address) != PairRouteKind.Lan }

    fun close() {
        closed = true
        order.forEach { it.rpc.disconnect() }
    }

    private suspend fun version(bridge: Bridge, group: String?, enforceFloor: Boolean = true): MeshVersion {
        val args = if (group.isNullOrEmpty()) mapOf("history_window" to "1") else mapOf("group_id" to group, "history_window" to "1")
        val version = MeshVersion.parse(transport.call(bridge, "mesh", args))
        retryAt.remove(bridge)
        if (version.workspace != workspace || (nodeIds[bridge]?.let { it != version.node } == true) || (enforceFloor && floor.any { (k, v) -> (version.progress[k] ?: 0L) < v })) {
            throw StaleReplica()
        }
        return version
    }

    // A file or immutable result does not advance the conversation cursor.
    // Independent read requests must not wait behind inbox/history synchronization,
    // nor discard a successful file because an unrelated topic was updated.
    private suspend fun content(
        action: String,
        args: Map<String, Any?>,
        write: Boolean,
    ): JValue {
        val origin = (args["_origin_node"] as? Number)?.toLong()
        val isFile = action == "file_preview"
        require(!write && (origin == null || !isFile && origin in 1L..255L))
        val request = args - "_origin_node"
        val group = if (isFile) args["group_id"] as? String else null
        val now = System.currentTimeMillis()
        val candidates = (listOfNotNull(active) + order).distinct().sortedBy { (retryAt[it] ?: 0L) > now }
        val remaining = candidates.toMutableList()
        var preferredOwner: Long? = null
        var allUnauthorized = true
        var allMissing = true
        while (remaining.isNotEmpty()) {
            val ownerIndex = preferredOwner?.let { owner -> remaining.indexOfFirst { nodeIds[it] == owner } } ?: -1
            val candidate = remaining.removeAt(if (ownerIndex >= 0) ownerIndex else 0)
            if (closed) throw IOException("pairing changed")
            if (origin != null && nodeIds[candidate]?.let { it != origin } == true) continue
            var dispatched = false
            var verified: MeshVersion? = null
            try {
                // Immutable exact-version reads can bypass the workspace floor.
                // Live preview still requires a current replica and backend owner/root checks.
                val before = version(candidate, group, enforceFloor = isFile)
                verified = before
                if (origin != null && before.node != origin) continue
                allUnauthorized = false
                dispatched = true
                val result = transport.call(candidate, action, request)
                if (closed) throw IOException("pairing changed")
                val after = version(candidate, null, enforceFloor = false)
                if (closed || after.node != before.node || (isFile &&
                    before.progress.any { (k, v) -> (after.progress[k] ?: 0L) < v })) {
                    allUnauthorized = false
                    allMissing = false
                    continue
                }
                return result
            } catch (cancelled: CancellationException) { throw cancelled }
            catch (failure: HttpFailure) {
                if (failure.status != 401) allUnauthorized = false
                if (!dispatched || failure.status != 404) allMissing = false
                // A verified replica rejecting a live read because it is not
                // the owner need not be retried through its other endpoints.
                // Prefer the owner while retaining immutable replica fallback.
                val checked = verified
                if (isFile && dispatched && failure.status == 409 && checked != null &&
                    checked.owner > 0 && checked.owner != checked.node) {
                    preferredOwner = checked.owner
                    remaining.removeAll { nodeIds[it] == checked.node }
                }
            } catch (_: Exception) {
                allUnauthorized = false
                allMissing = false
            }
        }
        if (closed) throw IOException("pairing changed")
        if (origin != null) throw OriginUnavailableException()
        if (isFile && candidates.isNotEmpty()) {
            if (allUnauthorized) throw HttpFailure(401)
            if (allMissing) throw HttpFailure(404)
        }
        throw IOException(if (isFile) "file preview unavailable" else "immutable content unavailable")
    }

    suspend fun call(
        action: String,
        args: Map<String, Any?>,
        write: Boolean,
        key: String?,
        selected: (Bridge, MeshVersion) -> Unit,
    ): JValue {
        if (action == "file_preview" || action == "deliverable_blob" || action == "deliverable_artifact_blob") {
            return content(action, args, write)
        }
        return routedCall(action, args, write, key, selected)
    }

    private suspend fun routedCall(
        action: String,
        args: Map<String, Any?>,
        write: Boolean,
        key: String?,
        selected: (Bridge, MeshVersion) -> Unit,
    ): JValue = mutex.withLock {
        if (closed) throw IOException("pairing changed")
        if (action == "unpair") {
            var result: JValue = Json.parse("""{"ok":true}""")
            var pending = false
            for (node in routes) {
                var removed = false
                for (route in node) {
                    try {
                        result = transport.call(route, action, args)
                    } catch (failure: HttpFailure) {
                        if (failure.status != 401) continue
                    } catch (_: IOException) {
                        continue
                    }
                    removed = true
                    break
                }
                if (!removed) pending = true
            }
            if (pending) throw IOException("revocation pending")
            return@withLock result
        }
        val group = args["group_id"] as? String
        var unavailable = false
        var denied = false
        var allUnauthorized = true
        val needsOwner = write || action == "runtime"
        for (candidate in (listOfNotNull(active) + order).distinct()) {
            if (closed) throw IOException("pairing changed")
            if ((retryAt[candidate] ?: 0) > System.currentTimeMillis()) {
                unavailable = true
                allUnauthorized = false
                continue
            }
            val before = try {
                version(candidate, if (needsOwner) group else null)
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (_: StaleReplica) {
                unavailable = true
                allUnauthorized = false
                continue
            } catch (_: IOException) {
                unavailable = true
                allUnauthorized = false
                retryAt[candidate] = System.currentTimeMillis() + 4000L
                continue
            } catch (failure: HttpFailure) {
                if (failure.status == 401 || failure.status == 403) denied = true
                if (failure.status != 401) allUnauthorized = false
                if (failure.status !in listOf(401, 403)) unavailable = true
                continue
            } catch (_: JsonException) {
                allUnauthorized = false
                continue
            } catch (_: IllegalArgumentException) {
                allUnauthorized = false
                continue
            } catch (_: ClassCastException) {
                allUnauthorized = false
                continue
            }
            allUnauthorized = false
            if (needsOwner && ((before.owner != 0L && before.owner != before.node) ||
                    (action == "send" && !group.isNullOrEmpty() && before.owner == 0L))) {
                unavailable = true
                continue
            }
            if (closed) throw IOException("pairing changed")
            val result = try {
                if (key != null && transport is KeyedTransport) transport.callKeyed(candidate, action, args, key)
                else transport.call(candidate, action, args)
            } catch (failure: IOException) {
                if (write) throw RouteWriteUncertainException(failure)
                continue
            } catch (failure: HttpFailure) {
                if (failure.status == 401 || failure.status == 403) {
                    // One node rejecting a request does not revoke the whole mesh session.
                    // Return a deterministic denial and keep the other independent grants.
                    if (write) throw HttpFailure(403)
                    denied = true
                    continue
                }
                if (write) throw RouteWriteUncertainException(failure)
                continue
            }
            val after = try {
                version(candidate, null)
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (failure: Exception) {
                if (write) throw RouteWriteUncertainException(failure)
                continue
            }
            if (closed) throw IOException("pairing changed")
            // Cursor cannot move backwards, including when a peer omits a zero-valued slot.
            if (before.progress.any { (k, v) -> (after.progress[k] ?: 0L) < v }) {
                if (write) throw RouteWriteUncertainException(IOException("node version regressed"))
                continue
            }
            // If a replica changes while a read is in flight, do not label its older payload
            // with the later cursor. The next poll can obtain a consistent snapshot.
            if (!write && before.progress != after.progress) continue
            val next = floor + after.progress
            if (floor != next) {
                try {
                    persist(next)
                } catch (cancelled: CancellationException) {
                    throw cancelled
                } catch (failure: Exception) {
                    if (write) throw RouteWriteUncertainException(failure)
                    throw IOException("mesh cursor could not be saved", failure)
                }
                floor = next
            }
            active = candidate
            selected(candidate, after)
            return@withLock result
        }
        if (allUnauthorized && order.isNotEmpty()) throw HttpFailure(401)
        if (unavailable && !denied && action == "send") throw OwnerUnavailable()
        throw IOException("no current mesh replica")
    }
}
