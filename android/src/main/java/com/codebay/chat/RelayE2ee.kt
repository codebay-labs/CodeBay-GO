package com.codebay.chat

import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import java.io.ByteArrayOutputStream
import java.io.Closeable
import java.io.EOFException
import java.io.IOException
import java.io.InputStream
import java.io.OutputStream
import java.net.InetSocketAddress
import java.net.Socket
import java.net.URI
import java.nio.ByteBuffer
import java.security.MessageDigest
import java.security.SecureRandom
import java.security.cert.CertificateException
import java.util.Base64
import javax.net.ssl.SSLContext
import javax.net.ssl.SSLEngine
import javax.net.ssl.SSLEngineResult
import javax.net.ssl.SSLException
import javax.net.ssl.SSLSocket
import javax.net.ssl.SSLSocketFactory

/** Builds one masked FIN client frame; RFC 6455 requires the MASK bit for every client frame. */
internal fun encodeClientFrame(opcode: Int, payload: ByteArray, mask: ByteArray): ByteArray {
    require(mask.size == 4)
    val out = ByteArrayOutputStream(payload.size + 14)
    out.write(0x80 or (opcode and 0x0f))
    when {
        payload.size <= 125 -> out.write(0x80 or payload.size)
        payload.size <= 0xffff -> {
            out.write(0x80 or 126)
            out.write((payload.size shr 8) and 0xff)
            out.write(payload.size and 0xff)
        }
        else -> {
            out.write(0x80 or 127)
            var len = payload.size.toLong()
            val bytes = ByteArray(8)
            for (i in 7 downTo 0) {
                bytes[i] = (len and 0xff).toByte()
                len = len shr 8
            }
            out.write(bytes)
        }
    }
    out.write(mask)
    val masked = ByteArray(payload.size)
    for (i in payload.indices) {
        masked[i] = (payload[i].toInt() xor mask[i and 3].toInt()).toByte()
    }
    out.write(masked)
    return out.toByteArray()
}

internal const val RELAY_WS_MAX_MESSAGE_BYTES = 262144

internal data class RelayServerFrame(
    val fin: Boolean,
    val opcode: Int,
    val payload: ByteArray,
)

private fun readRelayExact(input: InputStream, n: Int): ByteArray {
    val out = ByteArray(n)
    var read = 0
    while (read < n) {
        val got = input.read(out, read, n - read)
        if (got < 0) throw EOFException("relay websocket closed")
        read += got
    }
    return out
}

internal fun readRelayServerFrame(input: InputStream, limit: Int = RELAY_WS_MAX_MESSAGE_BYTES): RelayServerFrame {
    val b0 = input.read()
    if (b0 < 0) throw EOFException("relay websocket closed")
    val b1 = input.read()
    if (b1 < 0) throw EOFException("relay websocket closed")
    val fin = (b0 and 0x80) != 0
    val rsv = b0 and 0x70
    val opcode = b0 and 0x0f
    if (rsv != 0) throw IOException("relay websocket reserved bits")
    if (opcode in 0x3..0x7 || opcode >= 0xB) throw IOException("relay websocket reserved opcode")
    if ((b1 and 0x80) != 0) throw IOException("relay websocket server frame masked")
    var len = (b1 and 0x7f).toLong()
    if (len == 126L) {
        val ext = readRelayExact(input, 2)
        len = ((ext[0].toInt() and 0xff) shl 8 or (ext[1].toInt() and 0xff)).toLong()
    } else if (len == 127L) {
        val ext = readRelayExact(input, 8)
        var value = 0L
        for (b in ext) {
            if (value > Long.MAX_VALUE shr 8) throw IOException("relay websocket frame too large")
            value = (value shl 8) or (b.toInt() and 0xff).toLong()
        }
        len = value
    }
    if (opcode >= 0x8) {
        if (!fin) throw IOException("relay websocket fragmented control frame")
        if (len > 125L) throw IOException("relay websocket control frame too large")
    }
    if (len < 0 || len > limit) throw IOException("relay websocket frame too large")
    return RelayServerFrame(fin, opcode, readRelayExact(input, len.toInt()))
}

/** Reads one complete binary message, reassembling fragments and answering control frames. */
internal fun readRelayBinaryMessage(
    input: InputStream,
    sendControl: (Int, ByteArray) -> Unit,
): ByteArray {
    var fragments: ByteArrayOutputStream? = null
    while (true) {
        val frame = readRelayServerFrame(input)
        when (frame.opcode) {
            0x9 -> sendControl(0xA, frame.payload)
            0xA -> {}
            0x8 -> {
                runCatching { sendControl(0x8, frame.payload.copyOfRange(0, minOf(2, frame.payload.size))) }
                throw EOFException("relay websocket closed")
            }
            0x2 -> {
                if (fragments != null) throw IOException("unexpected data frame during fragmented message")
                if (frame.fin) return frame.payload
                fragments = ByteArrayOutputStream().apply { write(frame.payload) }
            }
            0x0 -> {
                val acc = fragments ?: throw IOException("unexpected relay websocket continuation frame")
                if (acc.size() + frame.payload.size > RELAY_WS_MAX_MESSAGE_BYTES) {
                    throw IOException("relay websocket message too large")
                }
                acc.write(frame.payload)
                if (frame.fin) return acc.toByteArray()
            }
            0x1 -> throw IOException("unexpected relay websocket text frame")
            else -> throw IOException("unexpected relay websocket opcode")
        }
    }
}

internal interface RelayRecords : Closeable {
    fun sendBinary(data: ByteArray)
    fun readBinary(): ByteArray
}

/** Minimal masked RFC 6455 WebSocket client used as the relay's opaque byte pipe. */
internal class RelayWebSocket(
    private val host: String,
    private val port: Int,
    private val path: String,
    connectTimeoutMs: Int,
    readTimeoutMs: Int,
) : RelayRecords {
    private val socket: SSLSocket
    private val input: InputStream
    private val output: OutputStream
    private val random = SecureRandom()
    private val writeLock = Any()
    private var closed = false

    init {
        val plain = Socket()
        try {
            plain.tcpNoDelay = true
            plain.connect(InetSocketAddress(host, port), connectTimeoutMs)
            plain.soTimeout = readTimeoutMs
            val factory = SSLSocketFactory.getDefault() as SSLSocketFactory
            socket = factory.createSocket(plain, host, port, true) as SSLSocket
            socket.sslParameters = socket.sslParameters.also {
                it.endpointIdentificationAlgorithm = "HTTPS"
            }
            socket.soTimeout = readTimeoutMs
            socket.startHandshake()
            input = socket.inputStream
            output = socket.outputStream
        } catch (e: Exception) {
            runCatching { plain.close() }
            throw e
        }
        try {
            handshake()
        } catch (e: Exception) {
            runCatching { socket.close() }
            throw e
        }
    }

    private fun handshake() {
        val keyBytes = ByteArray(16)
        random.nextBytes(keyBytes)
        val key = Base64.getEncoder().encodeToString(keyBytes)
        val hostHeader = if (port == 443) host else "$host:$port"
        val request = buildString {
            append("GET ").append(path).append(" HTTP/1.1\r\n")
            append("Host: ").append(hostHeader).append("\r\n")
            append("Upgrade: websocket\r\n")
            append("Connection: Upgrade\r\n")
            append("Sec-WebSocket-Key: ").append(key).append("\r\n")
            append("Sec-WebSocket-Version: 13\r\n\r\n")
        }
        output.write(request.toByteArray(Charsets.US_ASCII))
        output.flush()
        val status = readHttpLine().orEmpty()
        val parts = status.split(' ')
        if (parts.size < 2 || !parts[0].startsWith("HTTP/") || parts[1] != "101") {
            throw IOException("relay websocket upgrade rejected")
        }
        val headers = linkedMapOf<String, String>()
        var total = 0
        while (true) {
            val line = readHttpLine() ?: throw IOException("relay websocket handshake truncated")
            if (line.isEmpty()) break
            total += line.length
            if (total > 65536) throw IOException("relay websocket headers too large")
            val idx = line.indexOf(':')
            if (idx <= 0) throw IOException("relay websocket header malformed")
            val name = line.substring(0, idx).trim().lowercase()
            val value = line.substring(idx + 1).trim()
            headers[name] = headers[name]?.let { "$it, $value" } ?: value
        }
        val accept = MessageDigest.getInstance("SHA-1")
            .digest((key + WS_GUID).toByteArray(Charsets.US_ASCII))
        val expected = Base64.getEncoder().encodeToString(accept)
        if (!headers["sec-websocket-accept"].contentEquals(expected) ||
            !headers["upgrade"].equals("websocket", ignoreCase = true) ||
            !headers["connection"].orEmpty().split(',').any { it.trim().equals("upgrade", ignoreCase = true) }
        ) {
            throw IOException("relay websocket handshake invalid")
        }
    }

    private fun readHttpLine(): String? {
        val out = ByteArrayOutputStream()
        while (true) {
            val b = input.read()
            if (b < 0) return if (out.size() == 0) null else throw EOFException("truncated websocket handshake")
            if (out.size() >= 8192) throw IOException("websocket handshake line too long")
            if (b == '\n'.code) {
                val bytes = out.toByteArray()
                val len = if (bytes.isNotEmpty() && bytes[bytes.size - 1] == '\r'.code.toByte()) bytes.size - 1 else bytes.size
                return String(bytes, 0, len, Charsets.ISO_8859_1)
            }
            out.write(b)
        }
    }

    fun sendText(text: String) = sendFrame(0x1, text.toByteArray(Charsets.UTF_8))

    override fun sendBinary(data: ByteArray) = sendFrame(0x2, data)

    private fun sendFrame(opcode: Int, payload: ByteArray) {
        synchronized(writeLock) {
            if (closed) throw EOFException("relay websocket closed")
            val mask = ByteArray(4)
            random.nextBytes(mask)
            output.write(encodeClientFrame(opcode, payload, mask))
            output.flush()
        }
    }

    override fun readBinary(): ByteArray = readRelayBinaryMessage(input) { opcode, payload ->
        sendFrame(opcode, payload)
    }

    override fun close() {
        synchronized(writeLock) {
            if (closed) return
            closed = true
        }
        runCatching { sendClose() }
        runCatching { socket.close() }
    }

    private fun sendClose() {
        val payload = byteArrayOf(0x03, 0xe8.toByte())
        val mask = ByteArray(4)
        random.nextBytes(mask)
        output.write(encodeClientFrame(0x8, payload, mask))
        output.flush()
    }

    companion object {
        private const val WS_GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"
    }
}

/**
 * Blocking TLS 1.3 client over a RelayWebSocket stream. The SSLEngine is
 * pinned to the desktop's SPKI fingerprint and cannot negotiate older TLS.
 */
internal class RelayTlsChannel(
    private val ws: RelayRecords,
    host: String,
    port: Int,
    fingerprint: String,
) : Closeable {
    // Record creation and emission share one lock. Never hold it across a read.
    private val wrapLock = Any()
    private val readLock = Any()
    private var closed = false
    private val engine: SSLEngine
    private var incomingBuf = ByteArray(65536)
    private var incomingLen = 0
    private var appBuf: ByteBuffer
    private var plain = ByteArray(65536)
    private var plainStart = 0
    private var plainEnd = 0
    private var eof = false

    init {
        val context: SSLContext = PinnedTls.sslContext(fingerprint)
        engine = context.createSSLEngine(host, port)
        engine.useClientMode = true
        if (!engine.supportedProtocols.contains("TLSv1.3")) {
            throw SSLException("TLS 1.3 is required for relay connections")
        }
        engine.enabledProtocols = arrayOf("TLSv1.3")
        appBuf = ByteBuffer.allocate(maxOf(engine.session.applicationBufferSize, 32768) + 32768)
        engine.beginHandshake()
        handshake()
    }

    private fun runTasks() {
        while (engine.handshakeStatus == SSLEngineResult.HandshakeStatus.NEED_TASK) {
            val task = engine.delegatedTask
            if (task == null) break
            task.run()
        }
    }

    private fun appendIncoming(data: ByteArray) {
        if (incomingLen + data.size > MAX_INCOMING) throw IOException("relay stream buffer overflow")
        if (incomingLen + data.size > incomingBuf.size) {
            var next = incomingBuf.size * 2
            while (next < incomingLen + data.size) next *= 2
            val bigger = ByteArray(next)
            System.arraycopy(incomingBuf, 0, bigger, 0, incomingLen)
            incomingBuf = bigger
        }
        System.arraycopy(data, 0, incomingBuf, incomingLen, data.size)
        incomingLen += data.size
    }

    private fun unwrapOnce(): SSLEngineResult.Status {
        appBuf.clear()
        val buf = ByteBuffer.wrap(incomingBuf, 0, incomingLen)
        val result = engine.unwrap(buf, appBuf)
        val consumed = buf.position()
        if (consumed > 0) {
            System.arraycopy(incomingBuf, consumed, incomingBuf, 0, incomingLen - consumed)
            incomingLen -= consumed
        }
        appBuf.flip()
        if (appBuf.hasRemaining()) {
            val n = appBuf.remaining()
            ensurePlain(n)
            appBuf.get(plain, plainEnd, n)
            plainEnd += n
        }
        runTasks()
        return result.status
    }

    private fun unwrapNeedsData(): SSLEngineResult.Status {
        while (true) {
            if (incomingLen == 0) appendIncoming(ws.readBinary())
            val status = unwrapOnce()
            if (status == SSLEngineResult.Status.BUFFER_UNDERFLOW) {
                if (incomingLen == 0) continue
                appendIncoming(ws.readBinary())
                continue
            }
            if (status == SSLEngineResult.Status.BUFFER_OVERFLOW) {
                appBuf = ByteBuffer.allocate(appBuf.capacity() * 2)
                continue
            }
            return status
        }
    }

    private fun ensurePlain(extra: Int) {
        if (plainEnd + extra <= plain.size) return
        val remaining = plainEnd - plainStart
        if (plainStart > 0 && remaining + extra <= plain.size) {
            System.arraycopy(plain, plainStart, plain, 0, remaining)
            plainStart = 0
            plainEnd = remaining
            return
        }
        var next = plain.size * 2
        while (next < remaining + extra) next *= 2
        val bigger = ByteArray(next)
        System.arraycopy(plain, plainStart, bigger, 0, remaining)
        plain = bigger
        plainStart = 0
        plainEnd = remaining
    }

    private fun wrapHandshake(): Unit = synchronized(wrapLock) {
        val empty = ByteBuffer.allocate(0)
        while (true) {
            val out = ByteBuffer.allocate(maxOf(engine.session.packetBufferSize * 2, 32768))
            val result = engine.wrap(empty, out)
            out.flip()
            if (out.hasRemaining()) {
                val bytes = ByteArray(out.remaining())
                out.get(bytes)
                ws.sendBinary(bytes)
            }
            if (result.status == SSLEngineResult.Status.BUFFER_OVERFLOW) continue
            if (result.status == SSLEngineResult.Status.CLOSED) throw EOFException("TLS closed")
            runTasks()
            return
        }
    }

    private fun handshake() {
        var iterations = 0
        while (true) {
            if (++iterations > 100000) throw SSLException("TLS handshake stalled")
            when (engine.handshakeStatus) {
                SSLEngineResult.HandshakeStatus.NEED_WRAP -> wrapHandshake()
                SSLEngineResult.HandshakeStatus.NEED_UNWRAP -> unwrapNeedsData()
                SSLEngineResult.HandshakeStatus.NEED_TASK -> runTasks()
                SSLEngineResult.HandshakeStatus.FINISHED,
                SSLEngineResult.HandshakeStatus.NOT_HANDSHAKING -> return
                else -> throw SSLException("TLS handshake failed")
            }
        }
    }

    private fun pumpPlain() {
        while (plainStart >= plainEnd && !eof) {
            when (engine.handshakeStatus) {
                SSLEngineResult.HandshakeStatus.NEED_TASK -> runTasks()
                SSLEngineResult.HandshakeStatus.NEED_WRAP -> wrapHandshake()
                else -> {}
            }
            try {
                val status = unwrapNeedsData()
                if (status == SSLEngineResult.Status.CLOSED) {
                    eof = true
                    return
                }
                if (engine.handshakeStatus == SSLEngineResult.HandshakeStatus.NEED_WRAP) {
                    wrapHandshake()
                }
            } catch (_: EOFException) {
                eof = true
                return
            }
        }
    }

    fun read(dst: ByteArray, offset: Int, length: Int): Int = synchronized(readLock) {
        if (length == 0) return 0
        pumpPlain()
        val available = plainEnd - plainStart
        if (available <= 0) return -1
        val n = minOf(length, available)
        System.arraycopy(plain, plainStart, dst, offset, n)
        plainStart += n
        return n
    }

    fun readByte(): Int {
        val one = ByteArray(1)
        val n = read(one, 0, 1)
        return if (n <= 0) -1 else one[0].toInt() and 0xff
    }

    fun write(data: ByteArray, start: Int = 0, length: Int = data.size - start) = synchronized(wrapLock) {
        require(start >= 0 && length >= 0 && start <= data.size - length)
        if (closed) throw EOFException("TLS closed")
        var offset = start
        val end = start + length
        while (offset < end) {
            val size = minOf(end - offset, 16384)
            val pbuf = ByteBuffer.wrap(data, offset, size)
            while (pbuf.hasRemaining()) {
                val out = ByteBuffer.allocate(maxOf(engine.session.packetBufferSize * 2, 32768))
                val result = engine.wrap(pbuf, out)
                out.flip()
                if (out.hasRemaining()) {
                    val bytes = ByteArray(out.remaining())
                    out.get(bytes)
                    ws.sendBinary(bytes)
                }
                when (result.status) {
                    SSLEngineResult.Status.OK -> {}
                    SSLEngineResult.Status.BUFFER_OVERFLOW -> continue
                    SSLEngineResult.Status.CLOSED -> throw EOFException("TLS closed")
                    SSLEngineResult.Status.BUFFER_UNDERFLOW -> throw SSLException("TLS wrap underflow")
                }
                runTasks()
                if (engine.handshakeStatus == SSLEngineResult.HandshakeStatus.NEED_WRAP) wrapHandshake()
            }
            offset += size
        }
    }

    override fun close() {
        synchronized(wrapLock) {
            if (closed) return
            closed = true
            runCatching {
                engine.closeOutbound()
                wrapHandshake()
            }
        }
        runCatching { ws.close() }
    }

    companion object {
        private const val MAX_INCOMING = 262144
    }
}

private const val MAX_RESPONSE_BYTES = 1048576

internal class RelayHttpResponse(
    val status: Int,
    val headers: Map<String, String>,
    val body: ByteArray,
)

internal fun RelayTlsChannel.inputStream(): InputStream = object : InputStream() {
    override fun read() = readByte()
    override fun read(b: ByteArray, off: Int, len: Int) = this@inputStream.read(b, off, len)
}.buffered()

private class RelayHttpReader(private val channel: InputStream) {
    fun readLine(max: Int = 16384): String? {
        val out = ByteArrayOutputStream()
        while (true) {
            val b = channel.read()
            if (b < 0) return if (out.size() == 0) null else throw EOFException("HTTP response truncated")
            if (out.size() >= max) throw IOException("HTTP header line too long")
            if (b == '\n'.code) {
                val bytes = out.toByteArray()
                val len = if (bytes.isNotEmpty() && bytes[bytes.size - 1] == '\r'.code.toByte()) bytes.size - 1 else bytes.size
                return String(bytes, 0, len, Charsets.ISO_8859_1)
            }
            out.write(b)
        }
    }

    fun readFully(n: Int, sink: ByteArrayOutputStream) {
        val buf = ByteArray(minOf(8192, maxOf(n, 1)))
        var remaining = n
        while (remaining > 0) {
            val got = channel.read(buf, 0, minOf(buf.size, remaining))
            if (got <= 0) throw EOFException("HTTP response body truncated")
            if (sink.size() + got > MAX_RESPONSE_BYTES) throw IOException("HTTP response too large")
            sink.write(buf, 0, got)
            remaining -= got
        }
    }

    fun readAvailable(buf: ByteArray): Int = channel.read(buf, 0, buf.size)
}

internal object RelayE2ee {

    fun parseEndpoint(endpoint: String): Triple<String, Int, String> {
        val uri = URI(endpoint)
        require(uri.scheme.equals("https", ignoreCase = true))
        val host = uri.host ?: throw IllegalArgumentException("endpoint")
        val port = if (uri.port > 0) uri.port else 443
        val basePath = uri.rawPath ?: throw IllegalArgumentException("endpoint")
        return Triple(host, port, basePath)
    }

    fun execute(
        endpoint: String,
        fingerprint: String,
        token: String,
        path: String,
        payload: Map<String, Any?>?,
        connectTimeoutMs: Int,
        readTimeoutMs: Int,
    ): RelayHttpResponse {
        require(!path.contains('\r') && !path.contains('\n'))
        val (host, port, basePath) = parseEndpoint(endpoint)
        val ws = RelayWebSocket(host, port, basePath.trimEnd('/') + "/tunnel", connectTimeoutMs, readTimeoutMs)
        var channel: RelayTlsChannel? = null
        try {
            channel = RelayTlsChannel(ws, host, port, fingerprint)
            val body = payload?.let { Json.stringify(it).toByteArray(Charsets.UTF_8) }
            val method = if (body != null) "POST" else "GET"
            val head = buildString {
                append(method).append(" /v1/").append(path).append(" HTTP/1.1\r\n")
                append("Host: codebay.local\r\n")
                append("Authorization: Bearer ").append(token).append("\r\n")
                append("Accept: application/json\r\n")
                if (body != null) {
                    append("Content-Type: application/json\r\n")
                    append("Content-Length: ").append(body.size).append("\r\n")
                }
                append("Connection: close\r\n\r\n")
            }
            channel.write(head.toByteArray(Charsets.US_ASCII))
            if (body != null) channel.write(body)
            return readResponse(channel.inputStream())
        } finally {
            runCatching { channel?.close() }
            if (channel == null) runCatching { ws.close() }
        }
    }

    internal fun readResponse(input: InputStream): RelayHttpResponse {
        val reader = RelayHttpReader(input)
        val statusLine = reader.readLine() ?: throw EOFException("HTTP response missing")
        val parts = statusLine.split(' ')
        if (parts.size < 2 || !parts[0].startsWith("HTTP/")) throw IOException("HTTP response malformed")
        val status = parts[1].toIntOrNull() ?: throw IOException("HTTP status malformed")
        if (status !in 100..599) throw IOException("HTTP status malformed")
        val headers = linkedMapOf<String, String>()
        var total = 0
        while (true) {
            val line = reader.readLine() ?: throw EOFException("HTTP headers truncated")
            if (line.isEmpty()) break
            total += line.length
            if (total > 65536) throw IOException("HTTP headers too large")
            val idx = line.indexOf(':')
            if (idx <= 0) throw IOException("HTTP header malformed")
            val name = line.substring(0, idx).trim().lowercase()
            val value = line.substring(idx + 1).trim()
            headers[name] = headers[name]?.let { "$it, $value" } ?: value
        }
        val sink = ByteArrayOutputStream()
        val transfer = headers["transfer-encoding"].orEmpty().lowercase()
        if (transfer.split(',').any { it.trim() == "chunked" }) {
            while (true) {
                val line = reader.readLine() ?: throw EOFException("chunked body truncated")
                val sizeText = line.substringBefore(';').trim()
                if (sizeText.isEmpty() || sizeText.any { it !in '0'..'9' && it !in 'a'..'f' && it !in 'A'..'F' }) {
                    throw IOException("chunk size malformed")
                }
                val size = sizeText.toLongOrNull(16) ?: throw IOException("chunk size malformed")
                if (size < 0 || size > MAX_RESPONSE_BYTES) throw IOException("chunk too large")
                if (size == 0L) {
                    while (true) {
                        val trailer = reader.readLine() ?: throw EOFException("truncated trailer")
                        if (trailer.isEmpty()) break
                    }
                    break
                }
                reader.readFully(size.toInt(), sink)
                if (reader.readLine() != "") throw IOException("chunk terminator missing")
            }
        } else if (headers.containsKey("content-length")) {
            val raw = headers["content-length"]!!.trim()
            if (raw.isEmpty() || raw.any { it !in '0'..'9' }) throw IOException("content length malformed")
            val length = raw.toIntOrNull() ?: throw IOException("content length too large")
            if (length > MAX_RESPONSE_BYTES) throw IOException("HTTP response too large")
            reader.readFully(length, sink)
        } else if (status != 204 && status != 304) {
            val buf = ByteArray(8192)
            while (true) {
                val got = reader.readAvailable(buf)
                if (got < 0) break
                if (sink.size() + got > MAX_RESPONSE_BYTES) throw IOException("HTTP response too large")
                sink.write(buf, 0, got)
            }
        }
        return RelayHttpResponse(status, headers, sink.toByteArray())
    }

    fun requestJson(
        endpoint: String,
        fingerprint: String,
        token: String,
        path: String,
        payload: Map<String, Any?>?,
        connectTimeoutMs: Int,
        readTimeoutMs: Int,
    ): JValue {
        val response = execute(endpoint, fingerprint, token, path, payload, connectTimeoutMs, readTimeoutMs)
        if (response.status !in 200..299) throw HttpFailure(response.status)
        if (path == "pair") {
            if (response.status != 200) throw HttpFailure(response.status)
            val cacheControl = response.headers["cache-control"].orEmpty()
            if (!cacheControl.split(',').any { it.trim().equals("no-store", ignoreCase = true) }) {
                throw IOException("pair response is cacheable")
            }
        }
        val text = String(response.body, Charsets.UTF_8)
        return Json.parse(text)
    }

    fun isPinFailure(error: Throwable): Boolean {
        var current: Throwable? = error
        var depth = 0
        while (current != null && depth < 8) {
            if (current is CertificateException ||
                current.message?.contains("fingerprint mismatch", ignoreCase = true) == true
            ) {
                return true
            }
            current = current.cause
            depth++
        }
        return false
    }
}
