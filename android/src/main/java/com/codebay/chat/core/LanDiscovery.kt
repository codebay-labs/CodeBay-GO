package com.codebay.chat.core

import android.content.Context
import android.net.nsd.NsdManager
import android.net.nsd.NsdServiceInfo
import android.os.Handler
import android.os.Looper

/** Discovers desktops advertising _codebay-chat._tcp.local. on the current LAN. */
class LanDiscovery(context: Context) {
    private val nsd: NsdManager? =
        context.applicationContext.getSystemService(Context.NSD_SERVICE) as? NsdManager
    private var listener: NsdManager.DiscoveryListener? = null
    private var onUpdate: ((List<LanService>) -> Unit)? = null
    private val resolved = LinkedHashMap<String, LanService>()
    private val main = Handler(Looper.getMainLooper())
    private val pending = ArrayDeque<NsdServiceInfo>()
    private var resolving = false

    fun start(callback: (List<LanService>) -> Unit, onUnavailable: () -> Unit = {}): Boolean {
        val manager = nsd ?: return false
        if (listener != null) return true
        onUpdate = callback
        resolved.clear()
        pending.clear()
        resolving = false
        var current: NsdManager.DiscoveryListener? = null
        val discovery = object : NsdManager.DiscoveryListener {
            override fun onDiscoveryStarted(serviceType: String) = Unit

            override fun onServiceFound(service: NsdServiceInfo) {
                main.post {
                    if (current == null || listener !== current) return@post
                    pending.addLast(service)
                    resolveNext(manager, current)
                }
            }

            override fun onServiceLost(service: NsdServiceInfo) {
                main.post {
                    if (current == null || listener !== current) return@post
                    resolved.remove(service.serviceName)
                    onUpdate?.invoke(resolved.values.toList())
                }
            }

            override fun onDiscoveryStopped(serviceType: String) = Unit

            override fun onStartDiscoveryFailed(serviceType: String, errorCode: Int) {
                main.post {
                    stopInternal(manager, this)
                    onUnavailable()
                }
            }

            override fun onStopDiscoveryFailed(serviceType: String, errorCode: Int) = Unit
        }
        current = discovery
        listener = discovery
        val started = runCatching {
            manager.discoverServices(SERVICE_TYPE, NsdManager.PROTOCOL_DNS_SD, discovery)
        }.isSuccess
        if (!started) {
            current = null
            listener = null
            onUpdate = null
            return false
        }
        return true
    }

    private fun resolveNext(manager: NsdManager, current: NsdManager.DiscoveryListener?) {
        if (resolving || listener !== current) return
        val next = pending.removeFirstOrNull() ?: return
        resolving = true
        val started = runCatching {
            manager.resolveService(next, object : NsdManager.ResolveListener {
                override fun onResolveFailed(serviceInfo: NsdServiceInfo, errorCode: Int) {
                    main.post {
                        if (listener !== current) return@post
                        resolving = false
                        resolveNext(manager, current)
                    }
                }

                override fun onServiceResolved(serviceInfo: NsdServiceInfo) {
                    main.post {
                        if (listener !== current) return@post
                        val host = serviceInfo.host?.hostAddress
                        if (host != null && ':' !in host && serviceInfo.port in 1..65535) {
                            val name = serviceInfo.serviceName.ifBlank { "CodeBay" }
                            val attributes = runCatching { serviceInfo.attributes }.getOrNull().orEmpty()
                            fun txt(key: String): String =
                                attributes[key]?.toString(Charsets.UTF_8)?.trim().orEmpty()
                            resolved[serviceInfo.serviceName] = LanService(
                                name = name,
                                endpoint = "$host:${serviceInfo.port}",
                                deviceId = txt("id"),
                                version = txt("v"),
                                fingerprint = txt("fp").lowercase(),
                                passwordPairing = txt("password") != "false",
                            )
                            onUpdate?.invoke(resolved.values.toList())
                        }
                        resolving = false
                        resolveNext(manager, current)
                    }
                }
            })
        }.isSuccess
        if (!started) {
            resolving = false
            main.post { resolveNext(manager, current) }
        }
    }

    fun stop() {
        val manager = nsd ?: return
        val current = listener ?: return
        stopInternal(manager, current)
    }

    private fun stopInternal(manager: NsdManager, current: NsdManager.DiscoveryListener) {
        listener = null
        runCatching { manager.stopServiceDiscovery(current) }
        pending.clear()
        resolving = false
        val wasEmpty = resolved.isEmpty()
        resolved.clear()
        val callback = onUpdate
        onUpdate = null
        if (!wasEmpty) callback?.invoke(emptyList())
    }

    private companion object {
        const val SERVICE_TYPE = "_codebay-chat._tcp."
    }
}
