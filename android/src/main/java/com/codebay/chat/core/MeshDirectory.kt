package com.codebay.chat.core

import com.codebay.chat.Bridge
import com.codebay.chat.PairRoute
import com.codebay.chat.PairRouteKind
import java.security.MessageDigest
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec

internal object MeshDirectory {
    // Match the scoped verifier installed over the existing SSH connection.
    fun bearer(primary: String, workspace: String, slot: Int): String {
        val key = MessageDigest.getInstance("SHA-256").digest(primary.toByteArray())
        val mac = Mac.getInstance("HmacSHA256")
        mac.init(SecretKeySpec(key, "HmacSHA256"))
        return mac.doFinal("codebay-mesh-v1/$workspace/$slot".toByteArray())
            .joinToString("") { "%02x".format(it) }
    }

    fun merge(saved: SavedSession, status: JValue.Obj): SavedSession? {
        if (!status.optBool("managed")) return null
        val source = status.long("node")
        val version = status.optLong("directory_version", 0L)
        if (version < saved.directoryVersion || (version == 0L && source != 1L)) return null
        if (saved.workspace == null && source != 1L) return null
        if (saved.nodeId != null && saved.nodeId != 1L) return null
        if (version > 0L && version == saved.directoryVersion) return null
        val workspace = status.string("workspace")
        require(workspace.isNotBlank() && workspace.length <= 128)
        if (saved.workspace != null && saved.workspace != workspace) return null
        val peers = (status.get("directory") as? JValue.Obj)?.fields ?: return null
        require(peers.size <= 16 && peers.map { it.first }.distinct().size == peers.size)
        if (version == 0L && peers.isEmpty()) return null
        val replicas = peers.sortedBy { it.first }.mapNotNull { (id, value) ->
            val node = id.toInt()
            require(node in 1..255)
            if (node == 1) return@mapNotNull null
            val token = bearer(saved.token, workspace, node)
            val obj = value as JValue.Obj
            val pin = obj.optString("fingerprint")
            val routes = buildList {
                obj.optString("tailscale")?.let { add(PairRoute(PairRouteKind.Tailscale, it)) }
                obj.optString("relay")?.let { add(PairRoute(PairRouteKind.Relay, it)) }
                (obj.get("lan") as? JValue.Arr)?.strings()?.forEach { add(PairRoute(PairRouteKind.Lan, it)) }
            }
            if (routes.isEmpty()) return@mapNotNull saved.replicas.find { it.token == token }?.copy(nodeId = node.toLong())
            require(routes.size <= 16 && routes.map { it.endpoint }.distinct().size == routes.size)
            for (route in routes) {
                require(Bridge.routeKind(route.endpoint) == route.kind)
                Bridge.restore(route.endpoint, token, if (Bridge.requiresFingerprint(route.endpoint)) pin else null)
            }
            val endpoint = routes.first().endpoint
            SavedSession(endpoint, token, if (Bridge.requiresFingerprint(endpoint)) pin else null,
                routes, desktopFingerprint = pin, nodeId = node.toLong())
        }
        require(replicas.size <= 15)
        val endpoints = (listOf(saved) + replicas).flatMap { (it.routes.map { r -> r.endpoint } + it.endpoint).distinct() }
        require(endpoints.distinct().size == endpoints.size)
        if (replicas.isEmpty() && saved.workspace == null) return null
        if (version == 0L && saved.replicas.any { old -> replicas.none { it.token == old.token } }) return null
        return saved.copy(workspace = workspace, replicas = replicas, routePreference = RoutePreference.Auto,
            nodeId = 1, directoryVersion = version)
            .takeIf { it != saved }
    }
}
