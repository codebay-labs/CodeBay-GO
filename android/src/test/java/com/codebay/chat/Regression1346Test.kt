package com.codebay.chat

import com.codebay.chat.core.DirectDiscoveryAction
import com.codebay.chat.core.DirectDiscoveryPolicy
import com.codebay.chat.core.DirectInfo
import com.codebay.chat.core.DirectProbeDecision
import com.codebay.chat.core.LanService
import com.codebay.chat.core.PairingSession
import com.codebay.chat.core.RouteMode
import com.codebay.chat.core.SavedSession
import com.codebay.chat.core.SessionCodec
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNull
import org.junit.Assert.assertThrows
import org.junit.Assert.assertTrue
import org.junit.Test

class Regression1346Test {
    private val token = "a".repeat(64)
    private val fingerprint = "b".repeat(64)
    private val relay = "https://relay.example.com/r/device-12345678"

    @Test
    fun sessionCodecPersistsFingerprintAndRejectsCorruption() {
        val lan = SavedSession("192.168.1.20:8788", token, fingerprint)
        assertEquals(lan, SessionCodec.decode(SessionCodec.encode(lan)))
        assertEquals("192.168.1.20:8788", Bridge.restore(lan.endpoint, token, fingerprint).address)
        assertThrows(IllegalArgumentException::class.java) { Bridge.restore("desktop.local:8788", token) }

        val relaySaved = SavedSession(relay, token, fingerprint)
        assertEquals(relaySaved, SessionCodec.decode(SessionCodec.encode(relaySaved)))
        assertEquals(relay, Bridge.restore(relay, token, fingerprint).address)

        // A legacy relay record without a fingerprint decodes but must not restore.
        val legacyRelay = """{"endpoint":"$relay","token":"$token"}"""
        val decodedRelay = SessionCodec.decode(legacyRelay)!!
        assertNull(decodedRelay.tlsFingerprint)
        assertTrue(Bridge.requiresFingerprint(decodedRelay.endpoint))
        assertThrows(IllegalArgumentException::class.java) {
            Bridge.restore(decodedRelay.endpoint, decodedRelay.token, decodedRelay.tlsFingerprint)
        }

        // A legacy LAN record without a fingerprint decodes but must not restore.
        val legacy = """{"endpoint":"192.168.1.20:8788","token":"$token"}"""
        val decoded = SessionCodec.decode(legacy)!!
        assertNull(decoded.tlsFingerprint)
        assertTrue(Bridge.requiresFingerprint(decoded.endpoint))
        assertThrows(IllegalArgumentException::class.java) {
            Bridge.restore(decoded.endpoint, decoded.token, decoded.tlsFingerprint)
        }

        val badPayloads = listOf(
            """{"endpoint":"192.168.1.20:8788","token":"$token","tls_fingerprint":null}""",
            """{"endpoint":"192.168.1.20:8788","token":"$token","tls_fingerprint":123}""",
            """{"endpoint":"192.168.1.20:8788","token":"$token","tls_fingerprint":"$fingerprint","x":"y"}""",
            """{"endpoint":"192.168.1.20:8788"}""",
            """{"endpoint":"192.168.1.20:8788","token":"$token","token":"$token"}""",
            """{"endpoint":"192.168.1.20:8788","token":"$token","extra":"x","tls_fingerprint":"$fingerprint"}""",
            """{"endpoint":1,"token":"$token"}""",
            "not json",
        )
        for (payload in badPayloads) {
            assertNull(payload, SessionCodec.decode(payload))
        }
    }

    @Test
    fun pairingCommitAppliesOnlyAfterSaveSucceeds() {
        val paired = Bridge.pinned("192.168.1.20:9443", token, fingerprint)
        var applied = false
        val saved = mutableListOf<SavedSession>()
        assertFalse(
            PairingSession.commit(
                paired = paired,
                save = { _, _, _ -> false },
                apply = { applied = true },
            ),
        )
        assertFalse(applied)

        assertTrue(
            PairingSession.commit(
                paired = paired,
                save = { endpoint, value, fp ->
                    saved += SavedSession(endpoint, value, fp)
                    true
                },
                apply = { applied = true },
            ),
        )
        assertTrue(applied)
        assertEquals(listOf(SavedSession("192.168.1.20:9443", token, fingerprint)), saved)
    }

    @Test
    fun pairingProofOnlyGoesToSameVerifiedDesktop() {
        val token = "c".repeat(64)
        val relayProof = PairingProof(token, relay, fingerprint)
        assertEquals(token, Bridge.matchingProofToken(relayProof, relay, fingerprint))
        assertNull(Bridge.matchingProofToken(relayProof, relay, "d".repeat(64)))
        // The certificate pin proves it is the same desktop even if the relay path changed.
        assertEquals(
            token,
            Bridge.matchingProofToken(relayProof, "https://relay.example.com/r/other-12345678", fingerprint),
        )
        val tailscale = PairingProof(token, "100.64.0.10:8787", null)
        assertEquals(token, Bridge.matchingProofToken(tailscale, "100.64.0.10:8787", null))
        assertNull(Bridge.matchingProofToken(tailscale, "100.64.0.11:8787", null))
        assertNull(Bridge.matchingProofToken(tailscale, "100.64.0.10:8787", fingerprint))
        // A LAN address change is the same desktop when the pinned certificate matches.
        val lan = PairingProof(token, "192.168.1.20:9443", fingerprint)
        assertEquals(token, Bridge.matchingProofToken(lan, "192.168.1.99:9443", fingerprint))
        assertNull(Bridge.matchingProofToken(lan, "192.168.1.99:9443", "d".repeat(64)))
        assertNull(Bridge.matchingProofToken(PairingProof("bad", relay, fingerprint), relay, fingerprint))
        assertNull(Bridge.matchingProofToken(null, relay, fingerprint))
    }

    @Test
    fun fallbackRestartsDiscoveryAndRetriesCachedServicesOnBackoff() {
        assertEquals(
            DirectDiscoveryAction.StopKeepServices,
            DirectDiscoveryPolicy.afterRouteChange(RouteMode.Relay, RouteMode.LanDirect, true, true),
        )
        assertEquals(
            DirectDiscoveryAction.Restart,
            DirectDiscoveryPolicy.afterRouteChange(RouteMode.LanDirect, RouteMode.Relay, true, true),
        )
        assertEquals(
            DirectDiscoveryAction.None,
            DirectDiscoveryPolicy.afterRouteChange(RouteMode.LanDirect, RouteMode.Relay, false, true),
        )
        assertEquals(
            DirectDiscoveryAction.None,
            DirectDiscoveryPolicy.afterRouteChange(RouteMode.LanDirect, RouteMode.Relay, true, false),
        )
        assertEquals(
            DirectDiscoveryAction.None,
            DirectDiscoveryPolicy.afterRouteChange(RouteMode.Relay, RouteMode.Relay, true, true),
        )

        val info = DirectInfo("device-12345678", true, 9443, fingerprint)
        val service = LanService(
            "CodeBay Go",
            "192.168.1.20:9443",
            deviceId = info.id,
            version = "1",
            fingerprint = fingerprint,
        )
        // With no new mDNS event, retained services still schedule a backoff retry.
        assertEquals(
            DirectProbeDecision.Wait,
            DirectDiscoveryPolicy.decideProbe(listOf(service), info, waitMs = 2000),
        )
        assertEquals(
            DirectProbeDecision.Probe(service),
            DirectDiscoveryPolicy.decideProbe(listOf(service), info, waitMs = 0),
        )
        assertEquals(
            DirectProbeDecision.None,
            DirectDiscoveryPolicy.decideProbe(listOf(service), info.copy(direct = false), waitMs = 0),
        )
        assertEquals(
            DirectProbeDecision.None,
            DirectDiscoveryPolicy.decideProbe(emptyList(), info, waitMs = 0),
        )
        assertEquals(1150L, DirectDiscoveryPolicy.retryDelayMs(0))
        assertEquals(2650L, DirectDiscoveryPolicy.retryDelayMs(2500))
    }
}
