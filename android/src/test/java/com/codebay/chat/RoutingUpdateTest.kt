package com.codebay.chat

import com.codebay.chat.core.ApkCertificateInfo
import com.codebay.chat.core.ApkInspector
import com.codebay.chat.core.ApkVerifier
import com.codebay.chat.core.BridgeTransport
import com.codebay.chat.core.ChatRepository
import com.codebay.chat.core.ChatTransport
import com.codebay.chat.core.DirectInfo
import com.codebay.chat.core.DirectRouting
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.LanService
import com.codebay.chat.core.Route
import com.codebay.chat.core.RouteMode
import com.codebay.chat.core.RoutePreference
import com.codebay.chat.core.RouteStatus
import com.codebay.chat.core.RouteWriteUncertainException
import com.codebay.chat.core.UpdateClient
import com.codebay.chat.core.UpdateConfig
import com.codebay.chat.core.UpdateErrorKind
import com.codebay.chat.core.UpdateException
import com.codebay.chat.core.UpdateHttpClient
import com.codebay.chat.core.UpdateInfo
import com.codebay.chat.core.UpdateManifestParser
import com.codebay.chat.core.UpdateProxy
import com.codebay.chat.core.UpdateProxyConfig
import com.codebay.chat.core.UpdateResponse
import java.io.File
import java.io.IOException
import java.nio.file.Files
import java.security.MessageDigest
import java.util.Base64
import kotlinx.coroutines.CompletableDeferred
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.async
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class RoutingUpdateTest {
    private val code = Base64.getUrlEncoder().withoutPadding().encodeToString(ByteArray(32) { it.toByte() })
    private val token = "a".repeat(64)
    private val deviceId = "device-12345678"
    private val otherDeviceId = "device-87654321"
    private val relay = "https://relay.example.com/r/$deviceId"
    private val relay2 = "https://relay2.example.com/r/$deviceId"
    private val fingerprint = "b".repeat(64)
    private val directEndpoint = "192.168.1.20:9443"

    private fun directJson(
        id: String = deviceId,
        direct: Boolean = true,
        port: Int = 9443,
        fp: String = fingerprint,
    ): String {
        if (!direct) return """{"v":1,"id":"$id","direct":false}"""
        return """{"v":1,"id":"$id","direct":true,"tls_port":$port,"tls_fingerprint":"$fp"}"""
    }

    private fun service(
        name: String = "CodeBay Go",
        endpoint: String = directEndpoint,
        id: String = deviceId,
        version: String = "1",
        fp: String = fingerprint,
    ) = LanService(name, endpoint, deviceId = id, version = version, fingerprint = fp)

    @Test
    fun manualRelayInviteValidatesAndNormalizes() {
        val fromServer = Bridge.manualInvite(" https://relay.example.com:8443/ ", deviceId, code, fingerprint)
        assertEquals("https://relay.example.com:8443/r/$deviceId", fromServer.endpoint)
        assertEquals(code, fromServer.code)

        val fromUrl = Bridge.manualInvite("https://relay.example.com:8443/r/$deviceId", "", code, fingerprint)
        assertEquals(fromServer.endpoint, fromUrl.endpoint)
        assertEquals(fingerprint, fromUrl.fingerprint)

        val bad = listOf(
            Triple("http://relay.example.com", deviceId, code),
            Triple("https://user:pass@relay.example.com", deviceId, code),
            Triple("https://relay.example.com/?x=1", deviceId, code),
            Triple("https://relay.example.com/#x", deviceId, code),
            Triple("https://relay.example.com/r/$deviceId?x=1", "", code),
            Triple("https://relay.example.com/r/$deviceId#frag", "", code),
            Triple("https://relay.example.com/r/../$deviceId", "", code),
            Triple("https://relay.example.com/r/$deviceId/extra", "", code),
            Triple("https://relay.example.com/r/$deviceId", "", code.dropLast(1)),
            Triple("https://relay.example.com", "bad/id", code),
        )
        for ((server, id, pairingCode) in bad) {
            assertThrows(
                "$server $id $pairingCode",
                IllegalArgumentException::class.java,
            ) { Bridge.manualInvite(server, id, pairingCode, fingerprint) }
        }
        for (badFingerprint in listOf("", "bad", fingerprint.dropLast(1), fingerprint.uppercase(), "a".repeat(63), "a".repeat(65))) {
            assertThrows(badFingerprint, IllegalArgumentException::class.java) {
                Bridge.manualInvite("https://relay.example.com", deviceId, code, badFingerprint)
            }
        }
    }

    @Test
    fun directRoutingMatchesIdentityFingerprintAndPrivatePort() {
        val info = DirectInfo(deviceId, true, 9443, fingerprint)
        assertTrue(DirectRouting.matches(service(), info))
        // A same-name device (or renamed/spoofed service) must not match by name.
        assertFalse(DirectRouting.matches(service(id = otherDeviceId), info))
        assertFalse(DirectRouting.matches(service(fp = "c".repeat(64)), info))
        assertFalse(DirectRouting.matches(service(version = "2"), info))
        assertFalse(DirectRouting.matches(service(version = ""), info))
        assertFalse(DirectRouting.matches(service(endpoint = "8.8.8.8:9443"), info))
        assertFalse(DirectRouting.matches(service(endpoint = "100.64.0.1:9443"), info))
        assertFalse(DirectRouting.matches(service(endpoint = "127.0.0.1:9443"), info))
        assertFalse(DirectRouting.matches(service(endpoint = "192.168.01.20:9443"), info))
        assertFalse(DirectRouting.matches(service(endpoint = "192.168.1.20:9444"), info))
        assertFalse(DirectRouting.matches(service(), info.copy(direct = false)))
        // Different service display names are fine when identity and pin match.
        assertTrue(DirectRouting.matches(service(name = "Office Mac"), info))

        assertTrue(DirectRouting.isPrivateIPv4Endpoint("10.0.0.5:8788"))
        assertTrue(DirectRouting.isPrivateIPv4Endpoint("172.16.0.1:8788"))
        assertTrue(DirectRouting.isPrivateIPv4Endpoint("172.31.255.1:8788"))
        assertTrue(DirectRouting.isPrivateIPv4Endpoint("192.168.1.1:8788"))
        assertTrue(DirectRouting.isPrivateIPv4Endpoint("169.254.1.1:8788"))
        assertFalse(DirectRouting.isPrivateIPv4Endpoint("172.32.0.1:8788"))
        assertFalse(DirectRouting.isPrivateIPv4Endpoint("127.0.0.1:8788"))
        assertFalse(DirectRouting.isPrivateIPv4Endpoint("10.0.0.1:0"))
        assertFalse(DirectRouting.isPrivateIPv4Endpoint("desktop.local:8788"))
    }

    @Test
    fun updateProxyMatchesDesktopOrderingAndValidation() {
        val builtin = listOf(
            "https://gh-proxy.org/",
            "https://hk.gh-proxy.org/",
            "https://edgeone.gh-proxy.org/",
            "https://ghfast.top/",
        )
        assertEquals(builtin + "", UpdateProxy.candidates(UpdateProxy.SOURCE_AUTO, ""))
        assertEquals(builtin + "", UpdateProxy.candidates("", ""))
        assertEquals(listOf(""), UpdateProxy.candidates(UpdateProxy.SOURCE_DIRECT, "https://ignored.example/"))
        assertEquals(
            listOf("https://proxy.example.com:8443/prefix/"),
            UpdateProxy.candidates(UpdateProxy.SOURCE_CUSTOM, " https://proxy.example.com:8443/prefix/// "),
        )
        assertEquals(listOf(""), UpdateProxy.candidates(UpdateProxy.SOURCE_CUSTOM, "   "))
        assertEquals(listOf(builtin[1]), UpdateProxy.candidates("hk-gh-proxy", ""))
        assertEquals(builtin + "", UpdateProxy.candidates("unknown", ""))
        for (bad in listOf(
            "http://proxy.example.com",
            "https://user:pass@proxy.example.com",
            "https://proxy.example.com/?x=1",
            "https://proxy.example.com/#frag",
            "not a url",
        )) {
            assertThrows(bad, IllegalArgumentException::class.java) {
                UpdateProxy.candidates(UpdateProxy.SOURCE_CUSTOM, bad)
            }
        }

        val gh = "https://github.com/codebay-labs/CodeBay-GO/releases/latest/download/android-update.json"
        assertEquals(
            "https://gh-proxy.org/$gh",
            UpdateProxy.rewriteUrl(gh, "https://gh-proxy.org/"),
        )
        assertEquals(gh, UpdateProxy.rewriteUrl(gh, ""))
        assertEquals(
            "https://example.com/a",
            UpdateProxy.rewriteUrl("https://example.com/a", "https://gh-proxy.org/"),
        )
        assertTrue(UpdateProxy.shouldFallback(404, "application/json"))
        assertTrue(UpdateProxy.shouldFallback(502, "text/html"))
        assertTrue(UpdateProxy.shouldFallback(200, "text/html; charset=utf-8"))
        assertTrue(UpdateProxy.shouldFallback(200, "application/xhtml+xml"))
        assertFalse(UpdateProxy.shouldFallback(200, "application/json"))
        assertFalse(UpdateProxy.shouldFallback(200, "application/octet-stream"))
    }

    @Test
    fun updateManifestParserRejectsMalformedManifests() {
        val sha = "d".repeat(64)
        val info = UpdateManifestParser.parse(
            """{"version":"2.6.44","version_code":20644,"apk":"CodeBay-2.6.44-android.apk","sha256":"$sha","notes":"修复问题"}""",
        )
        assertEquals("2.6.44", info.version)
        assertEquals(20644, info.versionCode)
        assertEquals("CodeBay-2.6.44-android.apk", info.apk)
        assertEquals(sha, info.sha256)
        assertEquals("修复问题", info.notes)

        val bad = listOf(
            "not json",
            """{"version":"2.6","version_code":20644,"apk":"CodeBay-2.6-android.apk","sha256":"$sha"}""",
            """{"version":"2.6.44","version_code":0,"apk":"CodeBay-2.6.44-android.apk","sha256":"$sha"}""",
            """{"version":"2.6.44","version_code":"20644","apk":"CodeBay-2.6.44-android.apk","sha256":"$sha"}""",
            """{"version":"2.6.44","version_code":20644,"apk":"../CodeBay-2.6.44-android.apk","sha256":"$sha"}""",
            """{"version":"2.6.44","version_code":20644,"apk":"other.apk","sha256":"$sha"}""",
            """{"version":"2.6.44","version_code":20644,"apk":"CodeBay-2.6.44-android.apk","sha256":"${sha.uppercase()}"}""",
            """{"version":"2.6.44","version_code":20644,"apk":"CodeBay-2.6.44-android.apk","sha256":"$sha","notes":"${"a".repeat(8001)}"}""",
        )
        for (value in bad) {
            val error = assertThrows(value, UpdateException::class.java) {
                UpdateManifestParser.parse(value)
            }
            assertEquals(UpdateErrorKind.ManifestInvalid, error.kind)
        }
    }

    private class FakeInspector(
        var archive: ApkCertificateInfo,
        var installed: ApkCertificateInfo?,
    ) : ApkInspector {
        override fun inspect(file: File): ApkCertificateInfo = archive
        override fun installed(packageName: String): ApkCertificateInfo? = installed
    }

    @Test
    fun apkVerifierRejectsDowngradeWrongPackageAndSignature() {
        val info = UpdateInfo("2.6.44", 20644, "CodeBay-2.6.44-android.apk", "d".repeat(64), "")
        val installed = ApkCertificateInfo("com.codebay.chat", 20643, "2.6.43", setOf("sigA"))
        val archive = ApkCertificateInfo("com.codebay.chat", 20644, "2.6.44", setOf("sigA"))
        val file = File("/tmp/unused.apk")
        ApkVerifier.verify(file, info, FakeInspector(archive, installed))

        val cases = listOf(
            Pair(
                archive.copy(packageName = "com.other.chat"),
                UpdateErrorKind.PackageInvalid,
            ),
            Pair(
                archive.copy(versionCode = 20645, versionName = "2.6.45"),
                UpdateErrorKind.PackageInvalid,
            ),
            Pair(
                archive.copy(signatureDigests = setOf("sigB")),
                UpdateErrorKind.SignatureInvalid,
            ),
        )
        for ((badArchive, kind) in cases) {
            val error = assertThrows(UpdateException::class.java) {
                ApkVerifier.verify(file, info, FakeInspector(badArchive, installed))
            }
            assertEquals(kind, error.kind)
        }
        val downgrade = assertThrows(UpdateException::class.java) {
            ApkVerifier.verify(
                file,
                info.copy(versionCode = 20642, version = "2.6.42"),
                FakeInspector(
                    archive.copy(versionCode = 20642, versionName = "2.6.42"),
                    installed,
                ),
            )
        }
        assertEquals(UpdateErrorKind.PackageInvalid, downgrade.kind)
        val noInstalled = assertThrows(UpdateException::class.java) {
            ApkVerifier.verify(file, info, FakeInspector(archive, null))
        }
        assertEquals(UpdateErrorKind.PackageInvalid, noInstalled.kind)
    }

    private class FakeUpdateHttp : UpdateHttpClient {
        val fetched = mutableListOf<String>()
        val downloaded = mutableListOf<String>()
        var fetch: (String) -> UpdateResponse = { throw IOException("offline") }
        var download: (String, File) -> UpdateResponse = { _, _ -> throw IOException("offline") }

        override fun fetchText(url: String, connectTimeoutMs: Int, readTimeoutMs: Int): UpdateResponse {
            fetched += url
            return fetch(url)
        }

        override fun downloadTo(
            url: String,
            destination: File,
            connectTimeoutMs: Int,
            readTimeoutMs: Int,
            onProgress: (Long, Long) -> Unit,
        ): UpdateResponse {
            downloaded += url
            return download(url, destination)
        }
    }

    private fun sha256(bytes: ByteArray): String =
        MessageDigest.getInstance("SHA-256").digest(bytes).joinToString("") { "%02x".format(it) }

    private fun manifest(
        version: String = "2.6.44",
        versionCode: Int = 20644,
        sha: String = "d".repeat(64),
    ): String =
        """{"version":"$version","version_code":$versionCode,"apk":"CodeBay-$version-android.apk","sha256":"$sha","notes":"notes"}"""

    @Test
    fun updateCheckFallsBackAcrossMirrorsAndRemembersPreferred() {
        val http = FakeUpdateHttp()
        val client = UpdateClient(http)
        val responses = mapOf(
            "https://gh-proxy.org/" to IOException("timeout"),
            "https://hk.gh-proxy.org/" to UpdateResponse(404, "application/json"),
            "https://edgeone.gh-proxy.org/" to UpdateResponse(200, "text/html; charset=utf-8", text = "<html>blocked</html>"),
            "https://ghfast.top/" to UpdateResponse(200, "application/json", text = manifest()),
        )
        http.fetch = { url ->
            val hit = responses.entries.first { url.startsWith(it.key) }
            val value = hit.value
            if (value is IOException) throw value
            value as UpdateResponse
        }
        val config = UpdateProxyConfig()
        val found = client.check(UpdateConfig.MANIFEST_URL, 20643, config)
        assertNotNull(found)
        assertEquals("2.6.44", found!!.version)
        assertEquals(
            listOf(
                "https://gh-proxy.org/${UpdateConfig.MANIFEST_URL}",
                "https://hk.gh-proxy.org/${UpdateConfig.MANIFEST_URL}",
                "https://edgeone.gh-proxy.org/${UpdateConfig.MANIFEST_URL}",
                "https://ghfast.top/${UpdateConfig.MANIFEST_URL}",
            ),
            http.fetched,
        )

        // A successful mirror is remembered and tried first on the next check.
        http.fetched.clear()
        assertNull(client.check(UpdateConfig.MANIFEST_URL, 20644, config))
        assertTrue(http.fetched.single().startsWith("https://ghfast.top/"))

        // Direct mode skips every mirror.
        http.fetched.clear()
        http.fetch = { UpdateResponse(200, "application/json", text = manifest()) }
        assertNotNull(client.check(UpdateConfig.MANIFEST_URL, 20643, UpdateProxyConfig(UpdateProxy.SOURCE_DIRECT)))
        assertEquals(UpdateConfig.MANIFEST_URL, http.fetched.single())

        // Offline and missing assets surface stable error kinds.
        val offline = FakeUpdateHttp()
        val offlineError = assertThrows(UpdateException::class.java) {
            UpdateClient(offline).check(UpdateConfig.MANIFEST_URL, 20643, config)
        }
        assertEquals(UpdateErrorKind.Network, offlineError.kind)

        val missing = FakeUpdateHttp()
        missing.fetch = { UpdateResponse(404, "application/json") }
        val missingError = assertThrows(UpdateException::class.java) {
            UpdateClient(missing).check(UpdateConfig.MANIFEST_URL, 20643, config)
        }
        assertEquals(UpdateErrorKind.NotFound, missingError.kind)

        val badManifest = FakeUpdateHttp()
        badManifest.fetch = { UpdateResponse(200, "application/json", text = "{}") }
        val badError = assertThrows(UpdateException::class.java) {
            UpdateClient(badManifest).check(UpdateConfig.MANIFEST_URL, 20643, config)
        }
        assertEquals(UpdateErrorKind.ManifestInvalid, badError.kind)
    }

    @Test
    fun updateDownloadVerifiesDigestSignatureAndCleansTemp() {
        val dir = Files.createTempDirectory("codebay-update-test").toFile()
        try {
            val bytes = "apk-bytes".toByteArray()
            val info = UpdateInfo(
                version = "2.6.44",
                versionCode = 20644,
                apk = "CodeBay-2.6.44-android.apk",
                sha256 = sha256(bytes),
                notes = "",
            )
            val http = FakeUpdateHttp()
            http.download = { url, destination ->
                if (url.startsWith("https://gh-proxy.org/")) {
                    UpdateResponse(404, "application/json")
                } else {
                    destination.writeBytes(bytes)
                    UpdateResponse(200, "application/octet-stream")
                }
            }
            val verified = mutableListOf<String>()
            val client = UpdateClient(http) { file, target ->
                assertEquals(info, target)
                verified += file.name
            }
            val destination = File(dir, info.apk)
            val result = client.download(info, destination, UpdateProxyConfig(), { _, _ -> })
            assertEquals(destination, result)
            assertEquals(info.sha256, sha256(destination.readBytes()))
            assertEquals(listOf(destination.name + ".part"), verified)
            assertEquals(
                listOf(
                    "https://gh-proxy.org/${UpdateConfig.apkUrl(info.apk)}",
                    "https://hk.gh-proxy.org/${UpdateConfig.apkUrl(info.apk)}",
                ),
                http.downloaded,
            )
            assertFalse(File(dir, destination.name + ".part").exists())

            // Corrupt bytes are rejected and temp is removed.
            val badHttp = FakeUpdateHttp()
            badHttp.download = { _, destination ->
                destination.writeBytes("corrupted".toByteArray())
                UpdateResponse(200, "application/octet-stream")
            }
            val badDestination = File(dir, "bad.apk")
            val checksum = assertThrows(UpdateException::class.java) {
                UpdateClient(badHttp).download(info, badDestination, UpdateProxyConfig(UpdateProxy.SOURCE_DIRECT), { _, _ -> })
            }
            assertEquals(UpdateErrorKind.Checksum, checksum.kind)
            assertFalse(badDestination.exists())
            assertFalse(File(dir, "bad.apk.part").exists())

            // Signature mismatch from package verification cleans temp and never renames.
            val sigHttp = FakeUpdateHttp()
            sigHttp.download = { _, destination ->
                destination.writeBytes(bytes)
                UpdateResponse(200, "application/octet-stream")
            }
            val sigDestination = File(dir, "sig.apk")
            val sigError = assertThrows(UpdateException::class.java) {
                UpdateClient(sigHttp, { _, _ ->
                    throw UpdateException(UpdateErrorKind.SignatureInvalid, "signature mismatch")
                }).download(info, sigDestination, UpdateProxyConfig(UpdateProxy.SOURCE_DIRECT), { _, _ -> })
            }
            assertEquals(UpdateErrorKind.SignatureInvalid, sigError.kind)
            assertFalse(sigDestination.exists())
            assertFalse(File(dir, "sig.apk.part").exists())

            // Cancellation removes temp files and reports Cancelled.
            val cancelHttp = FakeUpdateHttp()
            cancelHttp.download = { _, destination ->
                destination.writeBytes(bytes)
                throw UpdateException(UpdateErrorKind.Cancelled, "cancelled")
            }
            val cancelDestination = File(dir, "cancel.apk")
            val cancelled = assertThrows(UpdateException::class.java) {
                UpdateClient(cancelHttp).download(info, cancelDestination, UpdateProxyConfig(UpdateProxy.SOURCE_DIRECT), { _, _ -> })
            }
            assertEquals(UpdateErrorKind.Cancelled, cancelled.kind)
            assertFalse(cancelDestination.exists())
            assertFalse(File(dir, "cancel.apk.part").exists())

            // All mirrors missing the APK produce NotFound and no partial files.
            val missingHttp = FakeUpdateHttp()
            missingHttp.download = { _, _ -> UpdateResponse(404, "application/json") }
            val missingDestination = File(dir, "missing.apk")
            val missing = assertThrows(UpdateException::class.java) {
                UpdateClient(missingHttp).download(info, missingDestination, UpdateProxyConfig(), { _, _ -> })
            }
            assertEquals(UpdateErrorKind.NotFound, missing.kind)
            assertFalse(missingDestination.exists())
        } finally {
            dir.deleteRecursively()
        }
    }

    private class FakeTransport : ChatTransport {
        val calls = mutableListOf<Pair<String, String>>()
        var handler: suspend (Bridge, String, Map<String, Any?>) -> JValue = { _, _, _ ->
            throw AssertionError("unexpected call")
        }

        override suspend fun call(bridge: Bridge, action: String, args: Map<String, Any?>): JValue {
            calls += bridge.address to action
            return handler(bridge, action, args)
        }
    }

    private fun directReadyRepository(
        transport: FakeTransport,
        routes: MutableList<RouteStatus> = mutableListOf(),
    ): ChatRepository {
        val repo = ChatRepository(transport) { routes += it }
        repo.updatePairing(Bridge.restore(relay, token, fingerprint))
        return repo
    }

    @Test
    fun repositoryResolvesDirectInfoKeepsRelayPriorityAndFallsBackSafely() = runBlocking {
        val transport = FakeTransport()
        val routes = mutableListOf<RouteStatus>()
        val repo = directReadyRepository(transport, routes)
        val info = DirectInfo(deviceId, true, 9443, fingerprint)
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == relay && action == "direct" -> Json.parse(directJson())
                bridge.address == directEndpoint && action == "inbox" -> Json.parse("{}")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)
        assertEquals(info, repo.resolveDirectInfo())
        assertTrue(repo.probeDirect(service()))
        // Auto priority is Tailscale -> Relay -> LAN: a working relay is not preempted.
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)
        assertEquals("", repo.routeStatus().reason)
        assertFalse(routes.contains(RouteStatus(RouteMode.LanDirect, "")))
        assertEquals(0L, repo.nextProbeWaitMs())

        transport.calls.clear()
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == relay && action == "messages" ->
                    Json.parse("""{"messages":[{"id":6,"sender":"Dev","text":"relay"}],"has_more":false}""")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        val relayPage = repo.fetchPage(Route("g", "t"), 0, { true })
        assertEquals(listOf(6L), relayPage!!.messages.map { it.id })
        assertEquals(listOf(relay to "messages"), transport.calls)
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)

        // When the relay fails, the verified LAN direct route is used as fallback.
        transport.calls.clear()
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == relay && action == "messages" -> throw IOException("relay down")
                bridge.address == directEndpoint && action == "messages" ->
                    Json.parse("""{"messages":[{"id":7,"sender":"Dev","text":"hi"}],"has_more":false}""")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        val page = repo.fetchPage(Route("g", "t"), 0, { true })
        assertEquals(listOf(7L), page!!.messages.map { it.id })
        assertEquals(
            listOf(relay to "messages", directEndpoint to "messages"),
            transport.calls,
        )
        assertEquals(RouteMode.LanDirect, repo.routeStatus().mode)
        assertEquals("", repo.routeStatus().reason)

        // Direct read failure falls back to the relay once and schedules a reprobe.
        transport.calls.clear()
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == directEndpoint && action == "messages" -> throw IOException("direct down")
                bridge.address == relay && action == "messages" ->
                    Json.parse("""{"messages":[{"id":8,"sender":"Dev","text":"relay"}],"has_more":false}""")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        val fallbackPage = repo.fetchPage(Route("g", "t"), 0, { true })
        assertEquals(listOf(8L), fallbackPage!!.messages.map { it.id })
        assertEquals(
            listOf(directEndpoint to "messages", relay to "messages"),
            transport.calls,
        )
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)
        assertEquals("disconnected", repo.routeStatus().reason)
        assertTrue(repo.nextProbeWaitMs() > 0L)

        // A network change clears route fallback backoff.
        repo.onNetworkChanged()
        assertEquals(0L, repo.nextProbeWaitMs())
        assertEquals("", repo.routeStatus().reason)
    }

    @Test
    fun repositoryNeverRetriesUncertainWritesOnSwitch() = runBlocking {
        val transport = FakeTransport()
        val repo = directReadyRepository(transport)
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == relay && action == "direct" -> Json.parse(directJson())
                bridge.address == directEndpoint && action == "inbox" -> Json.parse("{}")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        repo.resolveDirectInfo()
        assertTrue(repo.probeDirect(service()))
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)

        // A relay read failure switches to the verified direct route.
        transport.calls.clear()
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == relay && action == "messages" -> throw IOException("relay down")
                bridge.address == directEndpoint && action == "messages" ->
                    Json.parse("""{"messages":[],"has_more":false}""")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        repo.fetchPage(Route("g", "t"), 0, { true })
        assertEquals(RouteMode.LanDirect, repo.routeStatus().mode)

        transport.calls.clear()
        transport.handler = { bridge, action, _ ->
            if (bridge.address == directEndpoint && action == "send") throw IOException("connection reset")
            throw AssertionError("write must not be replayed on ${bridge.address}")
        }
        assertThrows(RouteWriteUncertainException::class.java) {
            runBlocking { repo.send(Route("g", "t"), "hello") }
        }
        assertEquals(listOf(directEndpoint to "send"), transport.calls)
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)
        assertEquals("disconnected", repo.routeStatus().reason)
        assertTrue(repo.nextProbeWaitMs() > 0L)
    }

    @Test
    fun repositoryConfirmsRevocationThroughRelayOnLan401() = runBlocking {
        val transport = FakeTransport()
        val repo = directReadyRepository(transport)
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == relay && action == "direct" -> Json.parse(directJson())
                bridge.address == directEndpoint && action == "inbox" -> Json.parse("{}")
                bridge.address == relay && action == "messages" -> throw IOException("relay down")
                bridge.address == directEndpoint && action == "messages" ->
                    Json.parse("""{"messages":[],"has_more":false}""")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        repo.resolveDirectInfo()
        assertTrue(repo.probeDirect(service()))
        repo.fetchPage(Route("g", "t"), 0, { true })
        assertEquals(RouteMode.LanDirect, repo.routeStatus().mode)

        transport.calls.clear()
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == directEndpoint && action == "messages" -> throw HttpFailure(401)
                bridge.address == relay && action == "inbox" -> throw HttpFailure(401)
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        val failure = assertThrows(HttpFailure::class.java) {
            runBlocking { repo.fetchPage(Route("g", "t"), 0, { true }) }
        }
        assertEquals(401, failure.status)
        assertEquals(
            listOf(directEndpoint to "messages", relay to "inbox"),
            transport.calls,
        )
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)
        assertEquals("auth_rejected", repo.routeStatus().reason)

        // If the relay says the pairing is still valid, the read falls back instead of logging out.
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == relay && action == "direct" -> Json.parse(directJson())
                bridge.address == directEndpoint && action == "inbox" -> Json.parse("{}")
                bridge.address == relay && action == "messages" -> throw IOException("relay down")
                bridge.address == directEndpoint && action == "messages" ->
                    Json.parse("""{"messages":[],"has_more":false}""")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        repo.updatePairing(Bridge.restore(relay, token, fingerprint))
        repo.resolveDirectInfo()
        assertTrue(repo.probeDirect(service()))
        repo.fetchPage(Route("g", "t"), 0, { true })
        assertEquals(RouteMode.LanDirect, repo.routeStatus().mode)
        transport.calls.clear()
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == directEndpoint && action == "messages" -> throw HttpFailure(401)
                bridge.address == relay && action == "inbox" -> Json.parse("{}")
                bridge.address == relay && action == "messages" ->
                    Json.parse("""{"messages":[],"has_more":false}""")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        val page = repo.fetchPage(Route("g", "t"), 0, { true })
        assertTrue(page!!.messages.isEmpty())
        assertEquals(
            listOf(
                directEndpoint to "messages",
                relay to "inbox",
                relay to "messages",
            ),
            transport.calls,
        )
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)
        assertEquals("auth_rejected", repo.routeStatus().reason)
    }

    @Test
    fun repositoryAutoPriorityAndExplicitPreferenceAreNotHijackedByDirectProbe() = runBlocking {
        val transport = FakeTransport()
        val repo = ChatRepository(transport) { }
        val tailscale = "100.101.102.103:9443"
        val candidates = listOf(
            PairRoute(PairRouteKind.Lan, directEndpoint),
            PairRoute(PairRouteKind.Relay, relay),
            PairRoute(PairRouteKind.Tailscale, tailscale),
        )

        // Auto with Tailscale and Relay present starts on Tailscale and never probes LAN.
        repo.updatePairing(Bridge.restore(tailscale, token), candidates, RoutePreference.Auto, fingerprint)
        assertEquals(RouteMode.Tailscale, repo.routeStatus().mode)
        assertNull(repo.resolveDirectInfo())
        assertFalse(repo.probeDirect(service()))

        // Auto with Relay and LAN present stays on Relay while it works, even after a LAN probe.
        val relayLan = candidates.filter { it.kind != PairRouteKind.Tailscale }
        repo.updatePairing(Bridge.restore(relay, token, fingerprint), relayLan, RoutePreference.Auto, fingerprint)
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == relay && action == "direct" -> Json.parse(directJson())
                bridge.address == directEndpoint && action == "inbox" -> Json.parse("{}")
                bridge.address == relay && action == "messages" ->
                    Json.parse("""{"messages":[],"has_more":false}""")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        assertNotNull(repo.resolveDirectInfo())
        assertTrue(repo.probeDirect(service()))
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)
        transport.calls.clear()
        repo.fetchPage(Route("g", "t"), 0, { true })
        assertEquals(emptyList<Pair<String, String>>(), transport.calls.filter { it.first == directEndpoint })

        // Explicit Relay preference never resolves or probes direct and always uses relay.
        repo.updatePairing(Bridge.restore(relay, token, fingerprint), candidates, RoutePreference.Relay, fingerprint)
        transport.calls.clear()
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == relay && action == "messages" ->
                    Json.parse("""{"messages":[],"has_more":false}""")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        assertNull(repo.resolveDirectInfo())
        assertFalse(repo.probeDirect(service()))
        repo.fetchPage(Route("g", "t"), 0, { true })
        assertEquals(listOf(relay to "messages"), transport.calls)

        // Explicit LAN preference stays on LAN and never upgrades to mDNS direct.
        repo.updatePairing(Bridge.restore(tailscale, token), candidates, RoutePreference.Lan, fingerprint)
        assertEquals(RouteMode.Lan, repo.routeStatus().mode)
        transport.calls.clear()
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == directEndpoint && action == "messages" ->
                    Json.parse("""{"messages":[],"has_more":false}""")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        assertNull(repo.resolveDirectInfo())
        assertFalse(repo.probeDirect(service()))
        repo.fetchPage(Route("g", "t"), 0, { true })
        assertEquals(listOf(directEndpoint to "messages"), transport.calls)
    }

    @Test
    fun repositoryProbeBackoffAndLateCallbacksAreDropped() = runBlocking {
        val transport = FakeTransport()
        val repo = directReadyRepository(transport)
        transport.handler = { bridge, action, _ ->
            when {
                bridge.address == relay && action == "direct" -> Json.parse(directJson())
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        repo.resolveDirectInfo()

        // Unequal fingerprint never opens a pinned connection.
        transport.calls.clear()
        assertFalse(repo.probeDirect(service(fp = "c".repeat(64))))
        assertTrue(transport.calls.isEmpty())
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)

        // A failed probe backs off; repeated calls before the deadline do not dial again.
        transport.handler = { _, action, _ ->
            if (action == "inbox") throw IOException("refused") else throw AssertionError("unexpected $action")
        }
        assertFalse(repo.probeDirect(service()))
        assertFalse(repo.probeDirect(service()))
        assertEquals(1, transport.calls.size)
        assertEquals("probe_failed", repo.routeStatus().reason)
        assertTrue(repo.nextProbeWaitMs() > 0L)

        // A late direct-info response from an old pairing must not overwrite the new pairing.
        repo.updatePairing(Bridge.restore(relay, token, fingerprint))
        repo.onNetworkChanged()
        val gate = CompletableDeferred<Unit>()
        val release = CompletableDeferred<JValue>()
        transport.calls.clear()
        transport.handler = { bridge, action, _ ->
            if (bridge.address == relay && action == "direct") {
                gate.complete(Unit)
                release.await()
            } else {
                throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        val pending = async(Dispatchers.Default) { repo.resolveDirectInfo() }
        gate.await()
        repo.updatePairing(Bridge.restore(relay2, token, fingerprint))
        release.complete(Json.parse(directJson()))
        assertNull(pending.await())
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)
        assertNull(repo.currentDirectInfo())

        // 404 direct capability means unsupported desktop and keeps relay.
        transport.calls.clear()
        transport.handler = { _, action, _ ->
            if (action == "direct") throw HttpFailure(404) else throw AssertionError("unexpected $action")
        }
        repo.updatePairing(Bridge.restore(relay, token, fingerprint))
        assertNull(repo.resolveDirectInfo())
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)
        assertEquals("unsupported", repo.routeStatus().reason)
    }
}
