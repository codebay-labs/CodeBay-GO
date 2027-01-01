package com.codebay.chat.core

import com.codebay.chat.*
import java.io.*
import java.net.InetSocketAddress
import java.net.Socket
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.Base64
import java.util.UUID
import java.util.concurrent.CompletableFuture
import java.util.concurrent.ConcurrentHashMap
import java.util.concurrent.ExecutionException
import java.util.concurrent.TimeUnit
import java.util.concurrent.TimeoutException
import java.util.concurrent.atomic.AtomicLong
import java.util.zip.GZIPInputStream
import kotlin.concurrent.thread

/** One pinned byte stream for either HTTP bodies or the inner WebSocket. */
internal class RpcPipe(val input: InputStream, val output: OutputStream, val owner: Closeable) : Closeable {
    override fun close() = owner.close()

    fun headers(expected: Int): Map<String, String> {
        val bytes = ByteArrayOutputStream()
        var tail = 0
        while (tail != 0x0d0a0d0a) {
            val b = input.read()
            if (b < 0 || bytes.size() >= 16384) throw IOException("invalid response headers")
            bytes.write(b)
            tail = (tail shl 8) or b
        }
        val lines = bytes.toString("ISO-8859-1").split("\r\n")
        val code = lines.first().split(' ').getOrNull(1)?.toIntOrNull() ?: throw IOException("invalid status")
        if (code != expected) throw HttpFailure(code)
        return lines.drop(1).filter { ':' in it }.associate {
            it.substringBefore(':').lowercase() to it.substringAfter(':').trim()
        }
    }

    companion object {
        fun open(bridge: Bridge, timeout: Int): RpcPipe {
            val address = bridge.address
            val pin = bridge.fingerprint()
            if (Bridge.isRelayEndpoint(address)) {
                val (host, port, path) = RelayE2ee.parseEndpoint(address)
                val ws = RelayWebSocket(host, port, path.trimEnd('/') + "/tunnel", bridge.connectTimeoutMs, timeout)
                try {
                    val tls = RelayTlsChannel(ws, host, port, requireNotNull(pin))
                    return RpcPipe(tls.inputStream(), object : OutputStream() {
                        override fun write(b: Int) = tls.write(byteArrayOf(b.toByte()))
                        override fun write(b: ByteArray) = tls.write(b)
                        override fun write(b: ByteArray, off: Int, len: Int) = tls.write(b, off, len)
                    }, tls)
                } catch (e: Exception) {
                    ws.close()
                    throw e
                }
            }
            require(Bridge.requiresFingerprint(address) == (pin != null))
            val host = address.substringBeforeLast(':')
            val port = address.substringAfterLast(':').toInt()
            val plain = Socket(java.net.Proxy.NO_PROXY)
            try {
                // Honor the short reachability budget configured for LAN
                // candidates; otherwise every unavailable private IP costs six seconds.
                plain.connect(InetSocketAddress(host, port), bridge.connectTimeoutMs)
                plain.soTimeout = maxOf(1000, bridge.connectTimeoutMs)
                val socket = pin?.let {
                    (PinnedTls.socketFactory(it).createSocket(plain, host, port, true) as javax.net.ssl.SSLSocket).apply {
                        soTimeout = maxOf(1000, bridge.connectTimeoutMs)
                        startHandshake()
                    }
                } ?: plain
                socket.soTimeout = timeout
                return RpcPipe(socket.getInputStream().buffered(), socket.getOutputStream(), socket)
            } catch (e: Exception) {
                plain.close()
                throw e
            }
        }
    }
}

// Only negotiated binary frames are gzip. Enforce the same limit after
// inflation as on regular JSON frames, before parsing any untrusted payload.
internal fun decodeRpcMessage(opcode: Int, bytes: ByteArray, gzipAllowed: Boolean): JValue.Obj {
    val raw = when (opcode) {
        1 -> bytes
        2 -> {
            if (!gzipAllowed) throw IOException("unexpected compressed RPC frame")
            val sink = ByteArrayOutputStream()
            GZIPInputStream(bytes.inputStream()).use { input ->
                val buf = ByteArray(8192)
                while (true) {
                    val n = input.read(buf)
                    if (n < 0) break
                    if (sink.size() + n > GeneratedRpc.maxFrame) throw IOException("inflated RPC exceeds frame limit")
                    sink.write(buf, 0, n)
                }
            }
            sink.toByteArray()
        }
        else -> throw IOException("unexpected RPC opcode")
    }
    if (raw.size > GeneratedRpc.maxFrame) throw IOException("RPC exceeds frame limit")
    return Json.parse(raw.toString(Charsets.UTF_8)) as JValue.Obj
}

internal class RpcSocket(
    private val bridge: Bridge,
    private val blobConnect: () -> RpcPipe = { RpcPipe.open(bridge, 90000) },
    private val connect: () -> RpcPipe = { RpcPipe.open(bridge, 75000) },
) {
    private val random = SecureRandom()
    private val ids = AtomicLong()
    private val lock = Any()
    @Volatile private var current: Session? = null
    @Volatile var invalidate: ((Boolean) -> Unit)? = null
    @Volatile private var instance = ""
    @Volatile private var seq = 0L

    private inner class Session(val pipe: RpcPipe) {
        val subscribed = CompletableFuture<Unit>()
        val pending = ConcurrentHashMap<Long, CompletableFuture<JValue.Obj>>()

        @Synchronized fun send(op: Int, bytes: ByteArray) {
            if (bytes.size > GeneratedRpc.maxFrame) throw HttpFailure(413)
            pipe.output.write(encodeClientFrame(op, bytes, ByteArray(4).also(random::nextBytes)))
        }

        fun start() {
            val key = Base64.getEncoder().encodeToString(ByteArray(16).also(random::nextBytes))
            val head = "GET /v2/rpc HTTP/1.1\r\nHost: ${host()}\r\nAuthorization: Bearer ${bridge.credential().second}\r\n" +
                "Upgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: $key\r\nX-CodeBay-RPC-Encoding: gzip\r\n\r\n"
            pipe.output.write(head.toByteArray())
            val headers = pipe.headers(101)
            val gzipAllowed = headers["x-codebay-rpc-encoding"] == "gzip"
            val accept = MessageDigest.getInstance("SHA-1").digest((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").toByteArray())
            if (headers["sec-websocket-accept"] != Base64.getEncoder().encodeToString(accept) ||
                !headers["upgrade"].equals("websocket", true)) throw IOException("invalid upgrade")
            send(1, Json.stringify(mapOf("id" to -1, "method" to "events.subscribe",
                "params" to if (instance.isEmpty()) emptyMap() else mapOf("instance_id" to instance, "since_seq" to seq))).toByteArray())
            thread(isDaemon = true, name = "mobile-events") {
                try {
                    val buf = ByteArrayOutputStream()
                    var fragmented = false
                    var messageOpcode = 1
                    while (current === this) {
                        val f = readRelayServerFrame(pipe.input, GeneratedRpc.maxFrame)
                        when (f.opcode) {
                            9 -> { send(10, f.payload); continue }
                            10 -> continue
                            8 -> break
                            0 -> if (!fragmented) throw IOException("unexpected continuation")
                            1, 2 -> {
                                if (fragmented) throw IOException("unexpected frame")
                                messageOpcode = f.opcode
                            }
                            else -> throw IOException("unexpected frame")
                        }
                        if (buf.size() + f.payload.size > GeneratedRpc.maxFrame) throw IOException("frame too large")
                        buf.write(f.payload)
                        fragmented = !f.fin
                        if (fragmented) continue
                        val msg = decodeRpcMessage(messageOpcode, buf.toByteArray(), gzipAllowed)
                        buf.reset()
                        if (current !== this) break
                        val id = msg.optLong("id")
                        if (id > 0) {
                            pending.remove(id)?.complete(msg)
                            continue
                        }
                        if (id == -1L && msg.get("error") != null) {
                            val failure = HttpFailure(if (msg.obj("error").string("code") == "unauthorized") 401 else 403)
                            subscribed.completeExceptionally(failure)
                            break
                        }
                        val event = msg.get("result") as? JValue.Obj ?: msg
                        if (event.optString("event") == "auth.scope_revoked") break
                        val gap = event.optString("event") == "resync_required"
                        val cursor = if (gap) event.obj("payload") else event
                        instance = cursor.optString("instance_id") ?: instance
                        seq = cursor.optLong("head_seq", cursor.optLong("seq", seq))
                        if (id == -1L) subscribed.complete(Unit)
                        val reset = gap || cursor.optBool("resync_required")
                        if (id != -1L || reset || (event.get("events") as? JValue.Arr)?.items?.isNotEmpty() == true) {
                            invalidate?.invoke(reset)
                        }
                    }
                } catch (_: Exception) {
                    // The route owner schedules recovery, including pin verification.
                } finally {
                    stop()
                }
            }
        }

        fun stop() {
            val active = synchronized(lock) {
                if (current !== this) false else { current = null; true }
            }
            if (!active) return
            subscribed.completeExceptionally(IOException("disconnected"))
            pending.values.forEach { it.completeExceptionally(IOException("disconnected")) }
            runCatching { pipe.close() }
            if (!subscribed.isCompletedExceptionally) invalidate?.invoke(true)
        }
    }

    private fun host() = if (Bridge.isRelayEndpoint(bridge.address)) "codebay.local" else bridge.address
    private fun session(): Session = synchronized(lock) {
        current ?: Session(connect()).also {
            current = it
            try { it.start() } catch (e: Exception) {
                current = null
                it.pipe.close()
                throw e
            }
        }
    }

    val connected: Boolean get() = current?.subscribed?.let { it.isDone && !it.isCompletedExceptionally } == true

    fun disconnect() {
        val old = current ?: return
        thread(isDaemon = true) { old.stop() }
    }

    fun call(method: String, params: Map<String, Any?>, write: Boolean, key: String? = null): JValue {
        val id = ids.incrementAndGet()
        val body = linkedMapOf<String, Any?>("id" to id, "method" to method, "params" to params)
        if (write) body["idempotency_key"] = key ?: UUID.randomUUID().toString()
        val data = Json.stringify(body).toByteArray()
        for (attempt in 0..1) {
            val s = session()
            val response = CompletableFuture<JValue.Obj>()
            s.pending[id] = response
            try {
                s.subscribed.get(10, TimeUnit.SECONDS)
                if (current !== s) throw IOException("closed")
                s.send(1, data)
                val reply = response.get(25, TimeUnit.SECONDS)
                val error = reply.get("error") as? JValue.Obj
                if (error != null) throw HttpFailure(when (error.string("code")) {
                    "unauthorized" -> 401
                    "forbidden_scope", "local_only" -> 403
                    "not_found" -> 404
                    "conflict", "in_progress", "idempotency_conflict" -> 409
                    "payload_too_large" -> 413
                    "busy" -> 429
                    "invalid_params" -> 400
                    else -> 503
                })
                return reply.get("result") ?: JValue.Null
            } catch (e: Exception) {
                if (e is ExecutionException && e.cause is HttpFailure) throw e.cause as HttpFailure
                if (e !is ExecutionException && e !is TimeoutException && e !is IOException) throw e
                s.stop()
                if (!write || attempt != 0 || RelayE2ee.isPinFailure(e)) throw IOException(e)
            } finally {
                s.pending.remove(id)
            }
        }
        throw IOException("disconnected")
    }

    fun preview(query: String): JValue {
        require(query.none { it.isISOControl() })
        blobConnect().use {
            val head = "GET /v2/blob?preview=1&$query HTTP/1.1\r\nHost: ${host()}\r\n" +
                "Authorization: Bearer ${bridge.credential().second}\r\nConnection: close\r\n\r\n"
            it.output.write(head.toByteArray())
            return blobResponse(it)
        }
    }

    private fun blobResponse(pipe: RpcPipe): JValue {
        val response = RelayE2ee.readResponse(pipe.input)
        if (response.status != 200) throw HttpFailure(response.status)
        return Json.parse(String(response.body, Charsets.UTF_8))
    }

    fun upload(body: Map<String, Any?>, key: String? = null): JValue {
        val name = Bridge.encodeQuery(body["name"] as String)
        val topic = Bridge.encodeQuery(body["topic_id"] as String)
        val group = Bridge.encodeQuery(body["group_id"] as String)
        val data = body["data"] as ByteArray
        require(data.size in 1..(16 shl 20))
        val stableKey = key ?: UUID.randomUUID().toString()
        require(stableKey.matches(Regex("[a-zA-Z0-9._:-]{1,256}")))
        val head = "POST /v2/blob?group_id=$group&topic_id=$topic&name=$name HTTP/1.1\r\nHost: ${host()}\r\n" +
            "Authorization: Bearer ${bridge.credential().second}\r\nIdempotency-Key: $stableKey\r\n" +
            "Content-Type: application/octet-stream\r\nContent-Length: ${data.size}\r\nConnection: close\r\n\r\n"
        fun attempt(): JValue = blobConnect().use {
            it.output.write(head.toByteArray())
            it.output.write(data)
            (blobResponse(it) as JValue.Obj).obj("result")
        }
        return try { attempt() } catch (e: IOException) {
            if (RelayE2ee.isPinFailure(e)) throw e
            attempt()
        }
    }
}
