package com.codebay.chat.core

import com.codebay.chat.Bridge
import com.codebay.chat.PairRoute
import com.codebay.chat.PairRouteKind

data class SavedSession(
    val endpoint: String,
    val token: String,
    val tlsFingerprint: String? = null,
    val routes: List<PairRoute> = emptyList(),
    val routePreference: RoutePreference = RoutePreference.Auto,
    /** Desktop certificate fingerprint retained even when the active route is Tailscale. */
    val desktopFingerprint: String? = null,
    val workspace: String? = null,
    val replicas: List<SavedSession> = emptyList(),
    val outbox: List<DeferredSend> = emptyList(),
    val nodeId: Long? = null,
    val directoryVersion: Long = 0L,
) {
    fun desktopFingerprintValue(): String? = desktopFingerprint ?: tlsFingerprint
}

/** Persists the pairing session through encrypted device storage. */
interface SessionStore {
    fun save(endpoint: String, token: String, tlsFingerprint: String? = null): Boolean
    /** Stores the full session, including multi-route candidates and preference. */
    fun saveSession(session: SavedSession): Boolean =
        save(session.endpoint, session.token, session.tlsFingerprint)
    fun load(): SavedSession?
    /** Distinguishes "never paired" from stored data that could not be read. */
    fun loadForRestore(): SessionLoadResult {
        val session = load() ?: return SessionLoadResult.Empty
        return SessionLoadResult.Loaded(session)
    }
    fun clear()
}

sealed interface SessionLoadResult {
    data class Loaded(val session: SavedSession) : SessionLoadResult
    data object Empty : SessionLoadResult
    data object Corrupt : SessionLoadResult
}

/** Strict plaintext payload codec used inside the encrypted session store. */
object SessionCodec {
    private val keys = setOf(
        "endpoint", "token", "tls_fingerprint", "routes", "route_preference", "desktop_fingerprint", "workspace", "replicas", "outbox", "node_id", "directory_version",
    )

    private fun kindWire(kind: PairRouteKind): String = when (kind) {
        PairRouteKind.Tailscale -> "tailscale"
        PairRouteKind.Relay -> "relay"
        PairRouteKind.Lan -> "lan"
    }

    private fun kindFromWire(value: String?): PairRouteKind? = when (value) {
        "tailscale" -> PairRouteKind.Tailscale
        "relay" -> PairRouteKind.Relay
        "lan" -> PairRouteKind.Lan
        else -> null
    }

    fun encode(session: SavedSession): String {
        val fields = linkedMapOf<String, Any?>(
            "endpoint" to session.endpoint,
            "token" to session.token,
        )
        session.tlsFingerprint?.let { fields["tls_fingerprint"] = it }
        if (session.routes.isNotEmpty()) {
            fields["routes"] = session.routes.map {
                linkedMapOf<String, Any?>("kind" to kindWire(it.kind), "endpoint" to it.endpoint)
            }
        }
        if (session.routePreference != RoutePreference.Auto) {
            fields["route_preference"] = session.routePreference.wire
        }
        session.desktopFingerprint?.let { fields["desktop_fingerprint"] = it }
        session.nodeId?.let { fields["node_id"] = it }
        if (session.directoryVersion > 0L) fields["directory_version"] = session.directoryVersion
        if (session.workspace != null) {
            fields["workspace"] = session.workspace
            if (session.outbox.isNotEmpty()) fields["outbox"] = session.outbox.map { it.encode() }
            fields["replicas"] = session.replicas.map { encode(it) }
        }
        return Json.stringify(fields)
    }

    fun decode(plain: String): SavedSession? = decode(plain, true)

    private fun decode(plain: String, allowMesh: Boolean): SavedSession? {
        val root = try {
            Json.parse(plain)
        } catch (_: Exception) {
            return null
        } as? JValue.Obj ?: return null
        val names = root.fields.map { it.first }
        if (names.size !in 2..keys.size || names.toSet().size != names.size) return null
        if (!names.all { it in keys } || "endpoint" !in names || "token" !in names) return null
        val endpoint = root.optString("endpoint") ?: return null
        val token = root.optString("token") ?: return null
        val fingerprint = if ("tls_fingerprint" in names) {
            (root.get("tls_fingerprint") as? JValue.Str)?.value ?: return null
        } else {
            null
        }
        val routes = if ("routes" in names) {
            val arr = root.get("routes") as? JValue.Arr ?: return null
            if (arr.items.size > 16) return null
            val out = ArrayList<PairRoute>()
            for (item in arr.items) {
                val obj = item as? JValue.Obj ?: return null
                if (obj.fields.size != 2) return null
                val kind = kindFromWire(obj.optString("kind")) ?: return null
                val ep = obj.optString("endpoint") ?: return null
                if (ep.isEmpty() || ep.length > 512) return null
                out.add(PairRoute(kind, ep))
            }
            out
        } else {
            emptyList()
        }
        val preference = if ("route_preference" in names) {
            val wire = root.optString("route_preference") ?: return null
            if (RoutePreference.entries.none { it.wire == wire }) return null
            RoutePreference.fromWire(wire)
        } else {
            RoutePreference.Auto
        }
        val desktopFingerprint = if ("desktop_fingerprint" in names) {
            (root.get("desktop_fingerprint") as? JValue.Str)?.value ?: return null
        } else {
            null
        }
        val workspace = root.optString("workspace")
        val replicas = if ("workspace" in names || "replicas" in names) {
            if (!allowMesh || workspace.isNullOrBlank()) return null
            val items = (root.get("replicas") as? JValue.Arr)?.items ?: return null
            if (items.size > 15) return null
            items.map { decode((it as? JValue.Str)?.value ?: return null, false) ?: return null }
        } else emptyList()
        val outbox = if ("outbox" in names) {
            if (workspace == null) return null
            val items = runCatching { root.arr("outbox").objs().map(DeferredSend::decode) }.getOrNull() ?: return null
            if (items.size > 32 || items.map { it.id }.distinct().size != items.size ||
                items.any { it.id >= 0 || it.route.groupId.isBlank() || it.route.topicId.isBlank() ||
                    it.key.isBlank() || it.text.isBlank() || it.text.toByteArray().size > 16384 }) return null
            items
        } else emptyList()
        val nodeId = if ("node_id" in names) root.optLong("node_id", -1L).takeIf { it in 1L..255L } ?: return null else null
        val directoryVersion = root.optLong("directory_version", 0L)
        if (directoryVersion < 0L || (directoryVersion > 0L && workspace == null)) return null
        val nodes = listOfNotNull(nodeId) + replicas.mapNotNull { it.nodeId }
        if (nodes.distinct().size != nodes.size) return null
        if (replicas.any { it.token == token } || replicas.map { it.token }.distinct().size != replicas.size) return null
        val endpoints = (routes.map { it.endpoint } + endpoint).distinct() +
            replicas.flatMap { (it.routes.map { r -> r.endpoint } + it.endpoint).distinct() }
        if (endpoints.distinct().size != endpoints.size) return null
        return SavedSession(endpoint, token, fingerprint, routes, preference, desktopFingerprint, workspace, replicas, outbox, nodeId, directoryVersion)
    }
}

/**
 * Commits a new pairing only after its encrypted session (including the LAN
 * certificate fingerprint) has been saved successfully.
 */
object PairingSession {
    fun commit(
        paired: Bridge,
        save: (endpoint: String, token: String, tlsFingerprint: String?) -> Boolean,
        apply: (Bridge) -> Unit,
    ): Boolean {
        val credential = paired.credential()
        if (!save(credential.first, credential.second, paired.fingerprint())) return false
        apply(paired)
        return true
    }

    fun commitSession(
        paired: Bridge,
        routes: List<PairRoute>,
        preference: RoutePreference,
        desktopFingerprint: String? = null,
        save: (SavedSession) -> Boolean,
        apply: (Bridge) -> Unit,
    ): Boolean {
        val credential = paired.credential()
        val persistedRoutes = if (routes.size > 1) routes else emptyList()
        val routeFingerprint = paired.fingerprint()
        val persistedDesktop = desktopFingerprint?.takeIf { it != routeFingerprint }
        val session = SavedSession(
            credential.first,
            credential.second,
            routeFingerprint,
            persistedRoutes,
            preference,
            persistedDesktop,
        )
        if (!save(session)) return false
        apply(paired)
        return true
    }
}
