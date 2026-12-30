package com.codebay.chat

import com.codebay.chat.ui.decodeQr
import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import com.codebay.chat.core.ChatRepository
import com.codebay.chat.core.ChatTransport
import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import com.codebay.chat.core.Route
import com.codebay.chat.core.RouteMode
import com.codebay.chat.core.RoutePreference
import com.codebay.chat.core.RouteStatus
import com.codebay.chat.core.RouteWriteUncertainException
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.SessionCodec
import java.io.IOException
import java.util.Base64
import kotlinx.coroutines.runBlocking
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class MultiRouteTest {
    private val code = Base64.getUrlEncoder().withoutPadding()
        .encodeToString(ByteArray(32) { (it + 1).toByte() })
    private val token = "a".repeat(64)
    private val fingerprint = "b".repeat(64)
    private val otherFingerprint = "d".repeat(64)
    private val tailscale = "100.64.0.10:8787"
    private val relay = "https://relay.example.com/r/device-12345678"
    private val lanOne = "192.168.1.20:9443"
    private val lanTwo = "10.0.0.8:9443"

    private fun qrV3(routes: String, fp: String = fingerprint): String =
        """{"type":"codebay.chat.pair","v":3,"code":"$code","fingerprint":"$fp","routes":$routes}"""

    @Test
    fun v3InviteParsesAllRoutesAndRejectsUnsafeOrExtendedPayloads() {
        val invite = Bridge.parseInvite(
            qrV3("""{"t":"$tailscale","r":"$relay","l":["$lanOne","$lanTwo"]}"""),
        )
        assertEquals(fingerprint, invite.fingerprint)
        assertEquals(tailscale, invite.endpoint)
        assertEquals(
            listOf(
                PairRoute(PairRouteKind.Tailscale, tailscale),
                PairRoute(PairRouteKind.Relay, relay),
                PairRoute(PairRouteKind.Lan, lanOne),
                PairRoute(PairRouteKind.Lan, lanTwo),
            ),
            invite.routes,
        )

        val bad = listOf(
            qrV3("""{"l":["$lanOne"]}""", ""),
            qrV3("""{}"""),
            qrV3("""{"x":"$tailscale"}"""),
            qrV3("""{"t":"100.64.0.10"}"""),
            qrV3("""{"t":"$lanOne"}"""),
            qrV3("""{"r":"http://relay.example.com/r/device-12345678"}"""),
            qrV3("""{"l":["127.0.0.1:9443"]}"""),
            qrV3("""{"l":["100.64.0.10:9443"]}"""),
            qrV3("""{"l":["8.8.8.8:9443"]}"""),
            qrV3("""{"l":["$lanOne","$lanOne"]}"""),
            qrV3("""{"l":[]}"""),
            """{"type":"codebay.chat.pair","v":3,"code":"$code","fingerprint":"$fingerprint","routes":{"t":"$tailscale"},"extra":1}""",
            """{"type":"codebay.chat.pair","v":3,"v":3,"code":"$code","fingerprint":"$fingerprint","routes":{"t":"$tailscale"}}""",
        )
        for (payload in bad) {
            assertThrows(payload, IllegalArgumentException::class.java) { Bridge.parseInvite(payload) }
        }
    }

    @Test
    fun matchingProofUsesDesktopFingerprintAcrossTailscaleAndPinnedRoutes() {
        // Proof saved from a v3 Tailscale session carries the desktop fingerprint, not a TLS route pin.
        val proof = PairingProof(token, tailscale, fingerprint)
        assertEquals(token, Bridge.matchingProofToken(proof, tailscale, null, fingerprint))
        assertEquals(token, Bridge.matchingProofToken(proof, relay, fingerprint, fingerprint))
        assertEquals(token, Bridge.matchingProofToken(proof, lanOne, fingerprint, fingerprint))
        assertNull(Bridge.matchingProofToken(proof, relay, otherFingerprint, otherFingerprint))
        assertNull(Bridge.matchingProofToken(proof, "100.64.0.11:8787", null, fingerprint))

        // Legacy Tailscale session without a fingerprint still matches only the same endpoint.
        val legacy = PairingProof(token, tailscale, null)
        assertEquals(token, Bridge.matchingProofToken(legacy, tailscale, null, fingerprint))
        assertEquals(token, Bridge.matchingProofToken(legacy, tailscale, null))
        assertNull(Bridge.matchingProofToken(legacy, "100.64.0.11:8787", null))
        assertNull(Bridge.matchingProofToken(legacy, relay, fingerprint, fingerprint))
    }

    @Test
    fun sessionCodecPersistsRoutesPreferenceAndDesktopFingerprint() {
        val session = SavedSession(
            endpoint = tailscale,
            token = token,
            tlsFingerprint = null,
            routes = listOf(
                PairRoute(PairRouteKind.Tailscale, tailscale),
                PairRoute(PairRouteKind.Relay, relay),
                PairRoute(PairRouteKind.Lan, lanOne),
            ),
            routePreference = RoutePreference.Lan,
            desktopFingerprint = fingerprint,
        )
        val encoded = SessionCodec.encode(session)
        assertEquals(session, SessionCodec.decode(encoded))
        assertEquals(fingerprint, SessionCodec.decode(encoded)?.desktopFingerprintValue())
        assertNull(SessionCodec.decode("""{"endpoint":"$lanOne","token":"$token"}""")?.desktopFingerprintValue())

        val encodedRoutes = (0..16).map {
            PairRoute(PairRouteKind.Lan, "192.168.1.${it + 2}:9443")
        }
        assertNull(
            SessionCodec.decode(
                SessionCodec.encode(session.copy(routes = encodedRoutes)),
            ),
        )
    }

    @Test
    fun linkRoundTripUsesQrValidation() {
        val qr = qrV3("""{"r":"$relay","l":["$lanOne"]}""")
        val link = "codebay://pair#" + Base64.getUrlEncoder().withoutPadding().encodeToString(qr.toByteArray())
        assertEquals(Bridge.parseInvite(qr), Bridge.parseInvite(link))
        assertThrows(IllegalArgumentException::class.java) { Bridge.parseInvite(link + "?extra") }
    }

    @Test
    fun denseQrDecodesFromPaddedLandscapeCameraFrame() {
        val payload = qrV3("""{"r":"$relay","l":["$lanOne","$lanTwo"]}""")
        val matrix = QRCodeWriter().encode(payload, BarcodeFormat.QR_CODE, 320, 320)
        val stride = 1312
        val frame = ByteArray(stride * 960) { 0xff.toByte() }
        for (y in 0 until 320) for (x in 0 until 320) {
            if (matrix[x, y]) frame[(320 + x) * stride + 799 - y] = 0
        }
        assertEquals(payload, decodeQr(frame, stride, 1280, 960))
    }

    private class FakeTransport : ChatTransport {
        val calls = mutableListOf<Pair<String, String>>()
        var handler: suspend (Bridge, String) -> JValue = { _, _ -> throw AssertionError("unexpected call") }

        override suspend fun call(bridge: Bridge, action: String, args: Map<String, Any?>): JValue {
            calls += bridge.address to action
            return handler(bridge, action)
        }
    }

    @Test
    fun relayRecoversOneInterruptedReadAndNeverRetriesSend() = runBlocking {
        val transport = FakeTransport()
        val repo = ChatRepository(transport) {}
        repo.updatePairing(Bridge.restore(relay, token, fingerprint))
        transport.handler = { _, action ->
            if (transport.calls.size == 1 || action == "send") throw IOException("reset")
            Json.parse("""{"messages":[],"has_more":false}""")
        }
        repo.fetchPage(Route("g", "t"), 0, { true })
        assertThrows(RouteWriteUncertainException::class.java) {
            runBlocking { repo.send(Route("g", "t"), "hello") }
        }
        assertEquals(listOf("messages", "messages", "send"), transport.calls.map { it.second })
    }

    @Test
    fun repositoryFailsOverReadsAndHonorsExplicitPreferenceWithoutReplayingWrites() = runBlocking {
        val transport = FakeTransport()
        val routes = mutableListOf<RouteStatus>()
        val repo = ChatRepository(transport) { routes += it }
        val candidates = listOf(
            PairRoute(PairRouteKind.Tailscale, tailscale),
            PairRoute(PairRouteKind.Relay, relay),
            PairRoute(PairRouteKind.Lan, lanOne),
        )
        repo.updatePairing(Bridge.restore(tailscale, token), candidates, RoutePreference.Auto, fingerprint)
        assertEquals(RouteMode.Tailscale, repo.routeStatus().mode)

        // Auto read fails over from Tailscale to the relay without a new pairing.
        transport.handler = { bridge, action ->
            when {
                bridge.address == lanOne -> throw IOException("LAN down")
                bridge.address == tailscale -> throw IOException("tailscale down")
                bridge.address == relay && action == "messages" ->
                    Json.parse("""{"messages":[{"id":7,"sender":"Dev","text":"hi"}],"has_more":false}""")
                else -> throw AssertionError("unexpected $action ${bridge.address}")
            }
        }
        val page = repo.fetchPage(Route("g", "t"), 0, { true })
        assertEquals(listOf(7L), page?.messages?.map { it.id })
        assertEquals(
            listOf(lanOne to "messages", tailscale to "messages", relay to "messages"),
            transport.calls,
        )
        assertEquals(RouteMode.Relay, repo.routeStatus().mode)

        // Explicit LAN preference probes only LAN, uses the stored desktop fingerprint and persists.
        repo.updatePairing(Bridge.restore(tailscale, token), candidates, RoutePreference.Lan, fingerprint)
        assertEquals(RouteMode.Lan, repo.routeStatus().mode)
        assertEquals(lanOne, repo.currentAddress())

        // An uncertain write on the selected route is never replayed on another route.
        transport.calls.clear()
        transport.handler = { bridge, action ->
            if (bridge.address == lanOne && action == "send") throw IOException("reset")
            throw AssertionError("write replayed on $bridge $action")
        }
        assertThrows(RouteWriteUncertainException::class.java) {
            runBlocking { repo.send(Route("g", "t"), "hello", emptyList(), 0L) }
        }
        assertEquals(listOf(lanOne to "send"), transport.calls)

        // Explicit preference without a matching candidate reports route unavailable and makes no calls.
        transport.calls.clear()
        repo.updatePairing(
            Bridge.restore(tailscale, token),
            listOf(PairRoute(PairRouteKind.Tailscale, tailscale)),
            RoutePreference.Relay,
            fingerprint,
        )
        assertEquals(RouteStatus(RouteMode.Tailscale, "route_unavailable"), repo.routeStatus())
        assertThrows(IOException::class.java) {
            runBlocking { repo.fetchPage(Route("g", "t"), 0, { true }) }
        }
        assertTrue(transport.calls.isEmpty())
    }

    @Test fun keyedWriteSurvivesLostReplyAcrossRoutes() = runBlocking {
        val persisted = mutableSetOf<String>()
        val attempts = mutableListOf<String>()
        val transport = object : com.codebay.chat.core.KeyedTransport {
            override suspend fun call(bridge: Bridge, action: String, args: Map<String, Any?>): JValue =
                error("write without key")
            override suspend fun callKeyed(bridge: Bridge, action: String, args: Map<String, Any?>, key: String): JValue {
                assertEquals("send", action)
                attempts.add(bridge.address)
                persisted.add(key)
                if (bridge.address == tailscale) throw IOException("reply lost")
                return Json.parse("""{"ok":true}""")
            }
        }
        val repo = ChatRepository(transport) {}
        repo.updatePairing(Bridge.restore(tailscale, token),
            listOf(PairRoute(PairRouteKind.Tailscale, tailscale), PairRoute(PairRouteKind.Relay, relay)),
            RoutePreference.Auto, fingerprint)
        repo.send(Route("g", "t"), "hello")
        assertEquals(listOf(tailscale, relay), attempts)
        assertEquals(1, persisted.size)
        repo.send(Route("g", "t"), "hello")
        assertEquals(2, persisted.size)
    }
}
