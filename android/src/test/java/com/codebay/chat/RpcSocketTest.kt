package com.codebay.chat

import com.codebay.chat.core.*
import java.io.DataInputStream
import java.net.ServerSocket
import java.net.Socket
import java.security.MessageDigest
import java.util.Base64
import java.util.concurrent.CompletableFuture
import java.util.concurrent.TimeUnit
import org.junit.Assert.*
import org.junit.Test

class RpcSocketTest {
    @Test fun retryRetainsKeyAndResumesCursor() = exerciseSocket(false)
    @Test fun rejectedSubscriptionClosesBeforeWrite() = exerciseSocket(true)
    @Test fun negotiatedGzipResponse() = exerciseSocket(false, true)

    @Test fun lanRoutesKeepShortConnectBudget() {
        val lan = Bridge.restore("192.168.1.10:8788", "a".repeat(64), "f".repeat(64))
        val relay = Bridge.restore("https://relay.example.com/r/desktop-12345678", "a".repeat(64), "f".repeat(64))
        assertEquals(450, lan.connectTimeoutMs)
        assertEquals(6000, relay.connectTimeoutMs)
    }

    @Test fun gzipRejectsUnnegotiatedAndOversizedInflation() {
        fun compressed(size: Int): ByteArray = java.io.ByteArrayOutputStream().also { sink ->
            java.util.zip.GZIPOutputStream(sink).use { it.write(ByteArray(size) { 'a'.code.toByte() }) }
        }.toByteArray()
        assertThrows(java.io.IOException::class.java) { decodeRpcMessage(2, compressed(16), false) }
        assertThrows(java.io.IOException::class.java) { decodeRpcMessage(2, compressed(GeneratedRpc.maxFrame + 1), true) }
    }

    @Test fun generatedContractRejectsMissingRequiredInputBeforeConnecting() {
        val paired = Bridge.restore("100.64.0.1:8787", "a".repeat(64))
        val rpc = RpcSocket(paired) { error("invalid request must not connect") }
        assertThrows(JsonException::class.java) {
            GeneratedRpc.call(rpc, "messages", mapOf("text" to "sample"))
        }
    }

    private fun exerciseSocket(reject: Boolean, compressed: Boolean = false) {
        ServerSocket(0, 2, java.net.InetAddress.getLoopbackAddress()).use { listener ->
            listener.soTimeout = 5000
            val paired = Bridge.restore("100.64.0.1:8787", "a".repeat(64))
            val rpc = RpcSocket(paired) {
                val socket = Socket(listener.inetAddress, listener.localPort)
                socket.soTimeout = 5000
                RpcPipe(socket.getInputStream(), socket.getOutputStream(), socket)
            }
            val keys = mutableListOf<String>()
            val resets = java.util.concurrent.atomic.AtomicInteger()
            rpc.invalidate = { if (it) resets.incrementAndGet() }
            val server = CompletableFuture.runAsync {
                repeat(if (reject) 1 else 2) { attempt ->
                    listener.accept().use { socket ->
                        socket.soTimeout = 5000
                        val input = DataInputStream(socket.getInputStream())
                        val out = socket.getOutputStream()
                        val headers = StringBuilder()
                        while (!headers.endsWith("\r\n\r\n")) headers.append(input.readUnsignedByte().toChar())
                        assertTrue(headers.startsWith("GET /v2/rpc HTTP/1.1"))
                        if (compressed) assertTrue(headers.contains("X-CodeBay-RPC-Encoding: gzip"))
                        val key = headers.toString().substringAfter("Sec-WebSocket-Key: ").substringBefore("\r")
                        val hash = MessageDigest.getInstance("SHA-1").digest((key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11").toByteArray())
                        val accept = Base64.getEncoder().encodeToString(hash)
                        val encoding = if (compressed) "X-CodeBay-RPC-Encoding: gzip\r\n" else ""
                        out.write("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: $accept\r\n$encoding\r\n".toByteArray())
                        fun receive(): JValue.Obj {
                            assertEquals(129, input.readUnsignedByte())
                            val b = input.readUnsignedByte()
                            assertTrue(b >= 128)
                            val n = if (b == 254) input.readUnsignedShort() else b and 127
                            val mask = ByteArray(4).also(input::readFully)
                            val bytes = ByteArray(n) { (input.readUnsignedByte() xor mask[it % 4].toInt()).toByte() }
                            return Json.parse(String(bytes)) as JValue.Obj
                        }
                        fun send(text: String, gzip: Boolean = false) {
                            val data = if (!gzip) text.toByteArray() else java.io.ByteArrayOutputStream().also { sink ->
                                java.util.zip.GZIPOutputStream(sink).use { it.write(text.toByteArray()) }
                            }.toByteArray()
                            require(data.size < 126)
                            out.write(byteArrayOf((if (gzip) 130 else 129).toByte(), data.size.toByte()) + data)
                        }
                        val sub = receive()
                        assertEquals("events.subscribe", sub.string("method"))
                        if (attempt == 0) {
                            assertNull(sub.obj("params").get("since_seq"))
                            assertNull(sub.obj("params").get("instance_id"))
                        }
                        if (attempt == 1) {
                            assertEquals("one", sub.obj("params").string("instance_id"))
                            assertEquals(8L, sub.obj("params").long("since_seq"))
                        }
                        if (reject) {
                            send("""{"id":-1,"error":{"code":"forbidden_scope"}}""")
                            assertEquals(-1, input.read())
                            return@use
                        }
                        send("""{"id":-1,"result":{"instance_id":"one","seq":7,"resync_required":false}}""")
                        send("""{"event":"resync_required","seq":0,"payload":{"instance_id":"one","head_seq":8,"resync_required":true}}""")
                        val msg = receive()
                        assertEquals("mobile.messages.send", msg.string("method"))
                        keys.add(msg.string("idempotency_key"))
                        if (attempt == 1) send("""{"id":${msg.long("id")},"result":{"ok":true}}""", compressed)
                    }
                }
            }
            try {
                if (reject) {
                    val failure = assertThrows(HttpFailure::class.java) {
                        GeneratedRpc.call(rpc, "messages", mapOf("group_id" to "g1", "topic_id" to "t1", "text" to "sample"))
                    }
                    assertEquals(403, failure.status)
                    server.get(6, TimeUnit.SECONDS)
                    assertFalse(rpc.connected)
                    return
                }
                val result = GeneratedRpc.call(rpc, "messages", mapOf("group_id" to "g1", "topic_id" to "t1", "text" to "sample")) as JValue.Obj
                assertTrue(result.bool("ok"))
                server.get(6, TimeUnit.SECONDS)
                assertEquals(2, keys.size)
                assertEquals(keys.first(), keys.last())
                assertTrue(resets.get() >= 2)
            } finally {
                rpc.disconnect()
            }
        }
    }

    @Test fun blobReadsChunkedAndRetriesTruncatedResponseWithSameKey() {
        val requests = mutableListOf<java.io.ByteArrayOutputStream>()
        val replies = ArrayDeque(listOf(
            "HTTP/1.1 200 OK\r\nContent-Length: 80\r\n\r\n{",
            "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n16\r\n{\"result\":{\"ok\":true}}\r\n0\r\n\r\n",
            "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\n{\"kind\":\"text\"}",
            "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n\r\n",
        ))
        val rpc = RpcSocket(Bridge.restore("100.64.0.1:8787", "a".repeat(64)), blobConnect = {
            val out = java.io.ByteArrayOutputStream()
            requests.add(out)
            RpcPipe(replies.removeFirst().byteInputStream(), out, java.io.Closeable {})
        })
        val result = rpc.upload(mapOf("name" to "example.bin","group_id" to "g","topic_id" to "t","data" to byteArrayOf(1)))
        assertTrue((result as JValue.Obj).bool("ok"))
        assertEquals(2, requests.size)
        assertEquals(requests[0].toString(), requests[1].toString())
        assertTrue(requests[0].toString().contains("Idempotency-Key: "))
        assertEquals("text", (rpc.preview("id=1") as JValue.Obj).string("kind"))
        assertTrue(rpc.preview("id=2") is JValue.Obj)
    }
}
