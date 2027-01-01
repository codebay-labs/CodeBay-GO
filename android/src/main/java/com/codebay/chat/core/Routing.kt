package com.codebay.chat.core

import com.codebay.chat.Bridge
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext

enum class RouteMode { None, Relay, Tailscale, Lan, LanDirect }

/** User-selectable transport preference; Verified LAN takes priority over remote transports. */
enum class RoutePreference(val wire: String) {
    Auto("auto"),
    Tailscale("tailscale"),
    Relay("relay"),
    Lan("lan");

    companion object {
        fun fromWire(value: String?): RoutePreference =
            entries.firstOrNull { it.wire == value } ?: Auto
    }
}

/** reason is a stable code localized by the UI. */
data class RouteStatus(val mode: RouteMode = RouteMode.None, val reason: String = "", val meshSize: Int = 0, val meshAddress: String = "", val online: Int = 0, val copies: Int = 0, val historySince: Long = 0)

data class DirectInfo(
    val id: String,
    val direct: Boolean,
    val tlsPort: Int,
    val tlsFingerprint: String,
)

data class UpdateUiState(
    val checking: Boolean = false,
    val downloading: Boolean = false,
    val progress: Float = 0f,
    val info: UpdateInfo? = null,
    val errorKind: String = "",
    val errorDetail: String = "",
    val ready: Boolean = false,
    val verifiedPath: String = "",
    val installing: Boolean = false,
    val lastCheckedAt: Long = 0L,
)

class RouteWriteUncertainException(cause: Throwable) :
    Exception("write outcome unknown", cause)

fun interface ChatTransport {
    suspend fun call(bridge: Bridge, action: String, args: Map<String, Any?>): JValue
}

interface KeyedTransport : ChatTransport {
    suspend fun callKeyed(bridge: Bridge, action: String, args: Map<String, Any?>, key: String): JValue
}

object BridgeTransport : KeyedTransport {
    override suspend fun callKeyed(bridge: Bridge, action: String, args: Map<String, Any?>, key: String): JValue =
        withContext(Dispatchers.IO) { bridge.call(action, args, key) }

    override suspend fun call(bridge: Bridge, action: String, args: Map<String, Any?>): JValue =
        // Bridge uses blocking sockets for both direct HTTP and relay WebSockets.
        withContext(Dispatchers.IO) { bridge.call(action, args) }
}

object DirectRouting {
    fun isPrivateIPv4Endpoint(endpoint: String): Boolean {
        val colon = endpoint.lastIndexOf(':')
        if (colon <= 0) return false
        val port = endpoint.substring(colon + 1).toIntOrNull() ?: return false
        if (port !in 1..65535) return false
        val host = endpoint.substring(0, colon)
        val parts = host.split('.')
        if (parts.size != 4) return false
        val nums = parts.map { part ->
            if (part.isEmpty() || part.length > 3 || part.any { it !in '0'..'9' }) return false
            if (part.length > 1 && part[0] == '0') return false
            val value = part.toIntOrNull() ?: return false
            if (value !in 0..255) return false
            value
        }
        return nums[0] == 10 ||
            (nums[0] == 172 && nums[1] in 16..31) ||
            (nums[0] == 192 && nums[1] == 168) ||
            (nums[0] == 169 && nums[1] == 254)
    }

    /** Service name is intentionally ignored; identity and certificate pin must match. */
    fun matches(service: LanService, info: DirectInfo): Boolean {
        if (!info.direct) return false
        if (service.deviceId != info.id) return false
        if (service.version != "1") return false
        if (service.fingerprint != info.tlsFingerprint) return false
        if (!isPrivateIPv4Endpoint(service.endpoint)) return false
        val port = service.endpoint.substringAfterLast(':').toIntOrNull() ?: return false
        return port == info.tlsPort
    }
}

enum class DirectDiscoveryAction { None, StopKeepServices, Restart }

sealed class DirectProbeDecision {
    data object None : DirectProbeDecision()
    data object Wait : DirectProbeDecision()
    data class Probe(val service: LanService) : DirectProbeDecision()
}

/** Pure route-transition decisions shared with focused unit tests. */
object DirectDiscoveryPolicy {
    fun afterRouteChange(
        previous: RouteMode,
        current: RouteMode,
        foreground: Boolean,
        hasBridge: Boolean,
    ): DirectDiscoveryAction = when {
        current == RouteMode.LanDirect -> DirectDiscoveryAction.StopKeepServices
        previous == RouteMode.LanDirect && foreground && hasBridge ->
            DirectDiscoveryAction.Restart
        else -> DirectDiscoveryAction.None
    }

    fun retryDelayMs(waitMs: Long): Long = waitMs.coerceAtLeast(1000L) + 150L

    fun decideProbe(
        services: List<LanService>,
        info: DirectInfo?,
        waitMs: Long,
    ): DirectProbeDecision {
        if (info == null || !info.direct) return DirectProbeDecision.None
        val match = services.firstOrNull { DirectRouting.matches(it, info) }
            ?: return DirectProbeDecision.None
        return if (waitMs > 0L) DirectProbeDecision.Wait
        else DirectProbeDecision.Probe(match)
    }
}
