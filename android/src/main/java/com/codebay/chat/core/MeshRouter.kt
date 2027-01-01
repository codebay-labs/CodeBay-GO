package com.codebay.chat.core

import com.codebay.chat.Bridge
import com.codebay.chat.HttpFailure
import com.codebay.chat.PairRouteKind
import java.io.IOException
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
    private var floor = initial
    private var active: Bridge? = null
    private val retryAt = mutableMapOf<Bridge, Long>()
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

    suspend fun call(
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
        val origin = (args["_origin_node"] as? Number)?.toLong()
        if (action in setOf("deliverable_blob", "deliverable_artifact_blob")) {
            require(!write && (origin == null || origin in 1L..255L))
            val request = args - "_origin_node"
            for (candidate in (listOfNotNull(active) + order).distinct()) {
                if (closed) throw IOException("pairing changed")
                if (origin != null && nodeIds[candidate]?.let { it != origin } == true) continue
                try {
                    // An immutable exact-version read may be served on an origin which is behind on unrelated topics.
                    // Never advance the workspace cursor or select this route from an origin-only request.
                    val verified = version(candidate, null, false)
                    if (origin != null && verified.node != origin) continue
                    val result = transport.call(candidate, action, request)
                    if (closed || version(candidate, null, false).node != verified.node) continue
                    return@withLock result
                } catch (cancelled: CancellationException) { throw cancelled }
                catch (_: Exception) { continue }
            }
            if (origin != null) throw OriginUnavailableException()
            throw IOException("immutable content unavailable")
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
