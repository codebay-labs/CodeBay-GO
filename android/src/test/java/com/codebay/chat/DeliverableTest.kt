package com.codebay.chat

import com.codebay.chat.core.*
import kotlinx.coroutines.runBlocking
import org.junit.Assert.*
import org.junit.Test
import java.io.ByteArrayOutputStream
import java.util.Base64
import java.util.zip.ZipEntry
import java.util.zip.ZipOutputStream

class DeliverableTest {
    private fun item() = DeliveryItem("result", "g", "t", 10, "m", "Dev", "2", "project", "turn", "Change", "summary", "completed", 200, 1, emptyList(), emptyList(), emptyList(), "available", "complete")
    @Test fun scopeAndCursorAreStrict() = runBlocking {
        val json = """{"items":[{"id":"result","channel_id":"g","topic_id":"t","version":1,"created_at":10,"artifacts":[{"id":1,"version":2,"name":"demo.html","size":1,"mime":"text/html","digest":"${"a".repeat(64)}"}]}],"next_before":10,"next_id":"result"}"""
        val repo = DeliveryRepository { action, args -> assertEquals("deliverables", action); assertEquals("result", args["before_id"]); Json.parse(json) }
        val page = repo.list("g", "t", 10, "result")
        assertEquals("result", page.nextId); assertEquals(2, page.items.single().artifacts.single().version)
        assertThrows(IllegalArgumentException::class.java) { DeliveryParsing.page(Json.parse(json), "different", "t") }
        assertTrue(DeliveryParsing.page(Json.parse("""{"items":null,"next_before":0,"next_id":""}"""), "g", "t").items.isEmpty())
    }
    @Test fun chunkedDigestAndOffsetsCannotBeForged() = runBlocking {
        val data = ByteArray(200_000) { (it % 251).toByte() }; val hash = sha256(data); var calls = 0
        val repo = DeliveryRepository { _, args ->
            val offset = args["offset"] as Int; val end = minOf(offset + 128 * 1024, data.size); calls++
            Json.parse(Json.stringify(mapOf("hash" to hash, "size" to data.size, "offset" to offset, "next_offset" to end, "done" to (end == data.size), "data" to Base64.getEncoder().encodeToString(data.copyOfRange(offset, end)))))
        }
        assertArrayEquals(data, repo.blob(item(), hash)); assertEquals(2, calls)
        val forged = DeliveryRepository { _, _ -> Json.parse("""{"hash":"$hash","size":1,"offset":0,"next_offset":1,"done":true,"data":"YQ=="}""") }
        assertTrue(runCatching { forged.blob(item(), hash) }.isFailure)
    }
    @Test fun artifactDownloadUsesExactVersionAndDigest() = runBlocking {
        val content = "<html>immutable</html>".toByteArray(); val artifact = DeliveryArtifact(2, 4, "demo.html", "text/html", content.size.toLong(), sha256(content))
        val repo = DeliveryRepository { action, args -> assertEquals("deliverable_artifact_blob", action); assertEquals(4, args["version"]); assertEquals(2L, args["id"]); Json.parse(Json.stringify(mapOf("hash" to sha256(content), "size" to content.size, "offset" to 0, "next_offset" to content.size, "done" to true, "data" to Base64.getEncoder().encodeToString(content)))) }
        assertArrayEquals(content, repo.artifact(item(), artifact))
        assertTrue(runCatching { repo.artifact(item(), artifact.copy(digest = "0".repeat(64))) }.isFailure)
    }
    private fun zip(files: Map<String, ByteArray>): ByteArray = ByteArrayOutputStream().also { out -> ZipOutputStream(out).use { zip -> files.forEach { (path, data) -> zip.putNextEntry(ZipEntry(path).apply { method = ZipEntry.STORED; size = data.size.toLong(); compressedSize = size; crc = java.util.zip.CRC32().apply { update(data) }.value }); zip.write(data); zip.closeEntry() } } }.toByteArray()
    @Test fun htmlBundleIsInMemoryVerifiedAndRejectsTraversalAndExtraFiles() {
        val html = "<html>sample</html>".toByteArray(); val css = "body{color:green}".toByteArray()
        val files = mapOf("index.html" to html, "assets/site.css" to css)
        val manifest = Json.stringify(mapOf("version" to 1, "entry" to "index.html", "files" to files.map { (path, data) -> mapOf("path" to path, "size" to data.size, "sha256" to sha256(data), "mime" to if (path.endsWith("html")) "text/html" else "text/css") })).toByteArray()
        val bundle = DeliveryHtmlBundle.decode(zip(files + ("manifest.json" to manifest)))
        assertArrayEquals(css, bundle.files["assets/site.css"]?.bytes)
        assertTrue(runCatching { DeliveryHtmlBundle.decode(zip(files + ("manifest.json" to manifest) + ("../escape" to byteArrayOf(0)))) }.isFailure)
        assertTrue(runCatching { DeliveryHtmlBundle.decode(zip(files + ("manifest.json" to manifest) + ("extra.js" to byteArrayOf(0)))) }.isFailure)
        assertTrue(runCatching { DeliveryHtmlBundle.decode(zip(files + ("manifest.json" to manifest) + ("index.html" to "edited".toByteArray()))) }.isFailure)
        assertFalse(DeliveryHtmlBundle.validPath("/etc/passwd")); assertFalse(DeliveryHtmlBundle.validPath("a/%2e%2e/b")); assertFalse(DeliveryHtmlBundle.validPath(".env"))
    }
}
