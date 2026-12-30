package com.codebay.chat

import java.io.*
import java.net.*
import java.nio.file.Files
import java.security.KeyStore
import java.security.MessageDigest
import java.util.concurrent.*
import javax.net.ssl.*
import org.junit.Assert.*
import org.junit.Test

class RelayDuplexTest {
    @Test fun concurrentReadWriteAndCloseKeepRecordsOrdered() {
        // Generate a throwaway identity with the same JDK running the JVM tests.
        val dir = Files.createTempDirectory("relay-test").toFile()
        val pool = Executors.newFixedThreadPool(5)
        try {
            val file = File(dir, "server.p12")
            val pass = java.util.UUID.randomUUID().toString()
            val tool = File(System.getProperty("java.home"), "bin/keytool")
            val proc = ProcessBuilder(tool.path, "-genkeypair", "-alias", "server", "-keyalg", "EC",
                "-dname", "CN=localhost", "-storetype", "PKCS12", "-keystore", file.path,
                "-storepass", pass, "-validity", "1").redirectErrorStream(true).start()
            assertTrue(proc.waitFor(20, TimeUnit.SECONDS))
            assertEquals(proc.inputStream.bufferedReader().readText(), 0, proc.exitValue())
            val store = KeyStore.getInstance("PKCS12")
            file.inputStream().use { store.load(it, pass.toCharArray()) }
            val pin = MessageDigest.getInstance("SHA-256").digest(store.getCertificate("server").publicKey.encoded)
                .joinToString("") { "%02x".format(it) }
            val km = KeyManagerFactory.getInstance(KeyManagerFactory.getDefaultAlgorithm())
            km.init(store, pass.toCharArray())
            val context = SSLContext.getInstance("TLSv1.3")
            context.init(km.keyManagers, null, null)
            context.serverSocketFactory.createServerSocket(0, 1, InetAddress.getLoopbackAddress()).use { listener ->
                listener.soTimeout = 8000
                val peer = pool.submit<Int> {
                    listener.accept().use { socket ->
                        socket.soTimeout = 8000
                        val input = socket.getInputStream()
                        val output = socket.getOutputStream()
                        val buf = ByteArray(4096)
                        var count = 0
                        while (true) {
                            val n = input.read(buf)
                            if (n < 0) break
                            count += n
                            output.write(buf, 0, n)
                        }
                        count
                    }
                }
                Socket(listener.inetAddress, listener.localPort).use { socket ->
                    socket.soTimeout = 8000
                    val records = object : RelayRecords {
                        override fun sendBinary(data: ByteArray) = socket.getOutputStream().write(data)
                        override fun readBinary(): ByteArray {
                            val buf = ByteArray(32768)
                            val n = socket.getInputStream().read(buf)
                            if (n < 0) throw EOFException()
                            return buf.copyOf(n)
                        }
                        override fun close() = socket.close()
                    }
                    val channel = RelayTlsChannel(records, "localhost", listener.localPort, pin)
                    val read = pool.submit<Int> {
                        val buf = ByteArray(1024)
                        var total = 0
                        while (total < 128 * 1024) {
                            val n = channel.read(buf, 0, buf.size)
                            if (n < 0) break
                            assertTrue(buf.take(n).all { it == 7.toByte() })
                            total += n
                        }
                        total
                    }
                    val writers = List(2) { pool.submit {
                        val data = ByteArray(1026) { 7 }
                        data[0] = 0
                        data[1025] = 0
                        repeat(64) { channel.write(data, 1, 1024) }
                    } }
                    writers.forEach { it.get(10, TimeUnit.SECONDS) }
                    assertEquals(128 * 1024, read.get(10, TimeUnit.SECONDS))
                    val waiting = pool.submit { runCatching { channel.readByte() } }
                    val closes = List(2) { pool.submit { channel.close() } }
                    closes.forEach { it.get(5, TimeUnit.SECONDS) }
                    waiting.get(5, TimeUnit.SECONDS)
                    assertEquals(128 * 1024, peer.get(5, TimeUnit.SECONDS))
                }
            }
        } finally {
            pool.shutdownNow()
            dir.deleteRecursively()
        }
    }
}
