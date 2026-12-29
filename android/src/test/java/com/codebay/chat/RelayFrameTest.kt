package com.codebay.chat

import org.junit.Assert.assertArrayEquals
import org.junit.Assert.assertEquals
import org.junit.Assert.assertTrue
import org.junit.Test

class RelayFrameTest {
    private val mask = byteArrayOf(0x11, 0x22, 0x33, 0x44.toByte())

    private fun assertMaskedRoundTrip(opcode: Int, payload: ByteArray, headerLen: Int) {
        val frame = encodeClientFrame(opcode, payload, mask)
        assertEquals(0x80 or opcode, frame[0].toInt() and 0xff)
        // Go relay's WebSocket parser rejects any client frame without MASK.
        assertEquals(0x80, frame[1].toInt() and 0x80)
        assertArrayEquals(mask, frame.copyOfRange(headerLen - 4, headerLen))
        val body = frame.copyOfRange(headerLen, frame.size)
        assertEquals(payload.size, body.size)
        val decoded = ByteArray(body.size) { i -> (body[i].toInt() xor mask[i and 3].toInt()).toByte() }
        assertArrayEquals(payload, decoded)
    }

    @Test
    fun clientFramesSetMaskBitForAllLengthEncodings() {
        for (size in listOf(0, 1, 125)) {
            val payload = ByteArray(size) { it.toByte() }
            val frame = encodeClientFrame(0x2, payload, mask)
            assertEquals(size, frame[1].toInt() and 0x7f)
            assertMaskedRoundTrip(0x2, payload, 6)
        }
        for (size in listOf(126, 65535)) {
            val payload = ByteArray(size) { it.toByte() }
            val frame = encodeClientFrame(0x2, payload, mask)
            assertEquals(126, frame[1].toInt() and 0x7f)
            assertMaskedRoundTrip(0x2, payload, 8)
        }
        val large = ByteArray(65536) { it.toByte() }
        val frame = encodeClientFrame(0x2, large, mask)
        assertEquals(127, frame[1].toInt() and 0x7f)
        assertMaskedRoundTrip(0x2, large, 14)
    }

    @Test
    fun closeFrameIsMaskedToo() {
        val payload = byteArrayOf(0x03, 0xe8.toByte())
        val frame = encodeClientFrame(0x8, payload, mask)
        assertTrue(frame[1].toInt() and 0x80 != 0)
        assertMaskedRoundTrip(0x8, payload, 6)
    }
}

class RelayMessageTest {
    private fun serverFrame(fin: Boolean, opcode: Int, payload: ByteArray): ByteArray {
        val out = java.io.ByteArrayOutputStream()
        out.write((if (fin) 0x80 else 0) or opcode)
        when {
            payload.size <= 125 -> out.write(payload.size)
            payload.size <= 0xffff -> {
                out.write(126)
                out.write((payload.size shr 8) and 0xff)
                out.write(payload.size and 0xff)
            }
            else -> {
                out.write(127)
                var len = payload.size.toLong()
                val ext = ByteArray(8)
                for (i in 7 downTo 0) {
                    ext[i] = (len and 0xff).toByte()
                    len = len shr 8
                }
                out.write(ext)
            }
        }
        out.write(payload)
        return out.toByteArray()
    }

    private fun read(bytes: ByteArray): Pair<ByteArray, List<Pair<Int, ByteArray>>> {
        val controls = mutableListOf<Pair<Int, ByteArray>>()
        val input = java.io.ByteArrayInputStream(bytes)
        val message = readRelayBinaryMessage(input) { opcode, payload ->
            controls.add(opcode to payload)
        }
        return message to controls
    }

    @Test
    fun reassemblesFragmentsWithInterleavedControlFrames() {
        val bytes = java.io.ByteArrayOutputStream()
        bytes.write(serverFrame(false, 0x2, "ab".toByteArray()))
        bytes.write(serverFrame(true, 0x9, "ping".toByteArray()))
        bytes.write(serverFrame(false, 0x0, "cd".toByteArray()))
        bytes.write(serverFrame(true, 0xA, "pong".toByteArray()))
        bytes.write(serverFrame(true, 0x0, "ef".toByteArray()))
        val (message, controls) = read(bytes.toByteArray())
        org.junit.Assert.assertEquals("abcdef", String(message))
        org.junit.Assert.assertEquals(1, controls.size)
        org.junit.Assert.assertEquals(0xA, controls[0].first)
        org.junit.Assert.assertEquals("ping", String(controls[0].second))
    }

    @Test
    fun rejectsInvalidControlAndContinuationFrames() {
        val cases = listOf(
            serverFrame(false, 0x9, "x".toByteArray()),
            serverFrame(true, 0x9, ByteArray(126)),
            serverFrame(true, 0x0, "x".toByteArray()),
        )
        for (bytes in cases) {
            var failed = false
            try {
                read(bytes)
            } catch (_: java.io.IOException) {
                failed = true
            }
            org.junit.Assert.assertTrue("invalid frame was accepted", failed)
        }
        // A masked server frame is rejected too.
        val masked = byteArrayOf(0x82.toByte(), 0x81.toByte(), 1, 2, 3, 4, 0x41)
        var failed = false
        try {
            read(masked)
        } catch (_: java.io.IOException) {
            failed = true
        }
        org.junit.Assert.assertTrue("masked server frame was accepted", failed)
    }

    @Test
    fun closedMessageRespondsWithCloseThenThrows() {
        val controls = mutableListOf<Pair<Int, ByteArray>>()
        val input = java.io.ByteArrayInputStream(serverFrame(true, 0x8, byteArrayOf(0x03, 0xe8.toByte(), 0x09)))
        var eof = false
        try {
            readRelayBinaryMessage(input) { opcode, payload -> controls.add(opcode to payload) }
        } catch (_: java.io.EOFException) {
            eof = true
        }
        org.junit.Assert.assertTrue(eof)
        org.junit.Assert.assertEquals(1, controls.size)
        org.junit.Assert.assertEquals(0x8, controls[0].first)
        org.junit.Assert.assertArrayEquals(byteArrayOf(0x03, 0xe8.toByte()), controls[0].second)
    }

    @Test
    fun largeServerBinaryFrameIsRead() {
        val payload = ByteArray(140000) { (it % 251).toByte() }
        val (message, controls) = read(serverFrame(true, 0x2, payload))
        org.junit.Assert.assertArrayEquals(payload, message)
        org.junit.Assert.assertTrue(controls.isEmpty())
    }
}
