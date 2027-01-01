package com.codebay.chat

import com.codebay.chat.core.JValue
import com.codebay.chat.core.Json
import java.io.ByteArrayOutputStream
import java.net.HttpURLConnection
import java.net.Proxy
import java.net.URL
import java.util.Base64
import javax.net.ssl.HostnameVerifier
import javax.net.ssl.HttpsURLConnection

class HttpFailure(val status: Int) : Exception()

enum class PairRouteKind { Tailscale, Relay, Lan }

data class PairRoute(val kind: PairRouteKind, val endpoint: String)

data class PairingInvite(
    val endpoint: String,
    val code: String,
    val fingerprint: String? = null,
    val routes: List<PairRoute> = emptyList(),
)

/** Previously held desktop authorization, sent only to the same verified desktop. */
data class PairingProof(
    val token: String,
    val endpoint: String,
    val tlsFingerprint: String? = null,
)

/** Credentials stay in process memory; persistence is encrypted by the caller. */
class Bridge private constructor(
    val address: String,
    private val token: String,
    private val tlsFingerprint: String? = null,
    internal val connectTimeoutMs: Int = 6000,
    private val readTimeoutMs: Int = 20000,
) {
    companion object {
        private val pairFieldsV1 = setOf("type", "v", "endpoint", "code")
        private val pairFieldsV2 = setOf("type", "v", "endpoint", "code", "fingerprint")
        private val pairFieldsV3 = setOf("type", "v", "code", "fingerprint", "routes")
        private val routeFields = setOf("t", "r", "l")
        private val tokenPattern = Regex("[a-f0-9]{64}")
        private val fingerprintPattern = Regex("[a-f0-9]{64}")
        private val deviceIdPattern = Regex("[A-Za-z0-9_-]{8,64}")
        private val codePattern = Regex("[A-Za-z0-9_-]{43}")
        private val relayPattern = Regex(
            "https://([A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?)(?::([0-9]{1,5}))?/r/([A-Za-z0-9_-]{8,64})",
        )
        private val relayServerPattern = Regex(
            "https://([A-Za-z0-9](?:[A-Za-z0-9.-]{0,251}[A-Za-z0-9])?)(?::([0-9]{1,5}))?/?",
        )
        private val localHostPattern = Regex(
            "(?i)(?:[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\\.)*[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?\\.local",
        )

        private fun parseIPv4(host: String): IntArray? {
            val parts = host.split('.')
            if (parts.size != 4) return null
            val numbers = IntArray(4)
            for ((index, part) in parts.withIndex()) {
                if (part.isEmpty() || part.length > 3 || part.any { it !in '0'..'9' }) return null
                if (part.length > 1 && part[0] == '0') return null
                val value = part.toIntOrNull() ?: return null
                if (value !in 0..255) return null
                numbers[index] = value
            }
            return numbers
        }

        private fun splitHostPort(endpoint: String): Pair<String, Int>? {
            if (endpoint.isEmpty() || endpoint.any { it.isWhitespace() || it.isISOControl() }) return null
            if (endpoint.any { it == '/' || it == '@' || it == '?' || it == '#' }) return null
            val index = endpoint.lastIndexOf(':')
            if (index <= 0 || endpoint.indexOf(':') != index) return null
            val host = endpoint.substring(0, index)
            val portText = endpoint.substring(index + 1)
            if (portText.isEmpty() || portText.length > 5 || portText.any { it !in '0'..'9' }) return null
            val port = portText.toIntOrNull() ?: return null
            if (port !in 1..65535 || port.toString() != portText) return null
            return host to port
        }

        private fun isTailscale(ip: IntArray): Boolean = ip[0] == 100 && ip[1] in 64..127

        private fun isLanIPv4(ip: IntArray): Boolean =
            ip[0] == 10 ||
                (ip[0] == 172 && ip[1] in 16..31) ||
                (ip[0] == 192 && ip[1] == 168) ||
                (ip[0] == 169 && ip[1] == 254)

        private fun isLanHost(host: String): Boolean {
            if (host.endsWith(".local")) return localHostPattern.matches(host)
            return parseIPv4(host)?.let(::isLanIPv4) == true
        }

        /** LAN and relay endpoints must always use TLS with a persisted certificate fingerprint. */
        fun requiresFingerprint(endpoint: String): Boolean {
            if (endpoint.startsWith("https://")) return true
            val host = splitHostPort(endpoint)?.first ?: return false
            return isLanHost(host)
        }

        fun isRelayEndpoint(endpoint: String): Boolean = endpoint.startsWith("https://")

        private fun validateRelayUrl(endpoint: String) {
            val match = relayPattern.matchEntire(endpoint) ?: throw IllegalArgumentException("endpoint")
            val host = match.groupValues[1]
            val port = match.groupValues[2]
            require(host.split('.').all { it.isNotEmpty() && it.length <= 63 })
            if (port.isNotEmpty()) {
                val value = port.toIntOrNull() ?: throw IllegalArgumentException("endpoint")
                require(value in 1..65535 && value.toString() == port)
            }
        }

        private fun validateRelayServer(server: String) {
            val match = relayServerPattern.matchEntire(server) ?: throw IllegalArgumentException("endpoint")
            val host = match.groupValues[1]
            val port = match.groupValues[2]
            require(host.split('.').all { it.isNotEmpty() && it.length <= 63 })
            if (port.isNotEmpty()) {
                val value = port.toIntOrNull() ?: throw IllegalArgumentException("endpoint")
                require(value in 1..65535 && value.toString() == port)
            }
        }

        /** Builds `https://server/r/<deviceId>` from a relay server root and device id. */
        fun composeRelayEndpoint(server: String, deviceId: String): String {
            val normalized = server.trim().trimEnd('/')
            validateRelayServer(normalized)
            require(deviceId.matches(deviceIdPattern))
            return "$normalized/r/$deviceId"
        }

        /** Validates and normalizes a manually entered relay target. */
        fun manualInvite(
            relayInput: String,
            deviceId: String,
            code: String,
            fingerprint: String,
        ): PairingInvite {
            val raw = relayInput.trim()
            val endpoint = if (raw.contains("/r/")) {
                validateRelayUrl(raw)
                raw
            } else {
                composeRelayEndpoint(raw, deviceId.trim())
            }
            require(fingerprint.matches(fingerprintPattern))
            validatePairingCode(code)
            return PairingInvite(endpoint, code, fingerprint)
        }

        private fun validatePairingCode(code: String) {
            require(code.matches(codePattern))
            val bytes = Base64.getUrlDecoder().decode(code)
            require(bytes.size == 32 && Base64.getUrlEncoder().withoutPadding().encodeToString(bytes) == code)
        }

        private fun validateEndpoint(endpoint: String) {
            val (host, _) = splitHostPort(endpoint) ?: throw IllegalArgumentException("endpoint")
            val ip = parseIPv4(host) ?: throw IllegalArgumentException("endpoint")
            require(isTailscale(ip))
        }

        private fun validatePairEndpoint(endpoint: String) {
            if (endpoint.startsWith("https://")) {
                validateRelayUrl(endpoint)
            } else {
                validateEndpoint(endpoint)
            }
        }

        private fun validateStoredEndpoint(endpoint: String) {
            if (endpoint.startsWith("https://")) {
                validateRelayUrl(endpoint)
                return
            }
            val (host, _) = splitHostPort(endpoint) ?: throw IllegalArgumentException("endpoint")
            if (host.endsWith(".local")) {
                require(localHostPattern.matches(host))
                return
            }
            val ip = parseIPv4(host) ?: throw IllegalArgumentException("endpoint")
            require(isTailscale(ip) || isLanIPv4(ip))
        }

        private fun validateLanEndpoint(endpoint: String) {
            val (host, _) = splitHostPort(endpoint) ?: throw IllegalArgumentException("endpoint")
            if (host.endsWith(".local")) {
                require(localHostPattern.matches(host))
                return
            }
            val ip = parseIPv4(host) ?: throw IllegalArgumentException("endpoint")
            require(isLanIPv4(ip) || isTailscale(ip))
        }

        private fun validateLanRoute(endpoint: String) {
            val (host, _) = splitHostPort(endpoint) ?: throw IllegalArgumentException("endpoint")
            val ip = parseIPv4(host) ?: throw IllegalArgumentException("endpoint")
            require(isLanIPv4(ip))
        }

        fun parseInvite(qr: String): PairingInvite {
            val prefix = "codebay://pair#"
            val payload = if (qr.startsWith(prefix)) {
                require(qr.length <= 700)
                val data = Base64.getUrlDecoder().decode(qr.removePrefix(prefix))
                data.decodeToString(throwOnInvalidSequence = true)
            } else qr
            require(payload.toByteArray(Charsets.UTF_8).size <= 512)
            val root = try {
                Json.parse(payload)
            } catch (_: Exception) {
                throw IllegalArgumentException("invite")
            } as? JValue.Obj ?: throw IllegalArgumentException("invite")
            val fields = root.fields.map { it.first }.toSet()
            require(root.string("type") == "codebay.chat.pair")
            val version = (root.get("v") as? JValue.Num)?.raw
            val code = root.string("code")
            validatePairingCode(code)
            return when (version) {
                "1" -> {
                    require(root.fields.size == 4 && fields == pairFieldsV1)
                    val endpoint = root.string("endpoint")
                    validateEndpoint(endpoint) // legacy plain QR is Tailscale-only
                    PairingInvite(endpoint, code, null, listOf(PairRoute(PairRouteKind.Tailscale, endpoint)))
                }
                "2" -> {
                    require(root.fields.size == 5 && fields == pairFieldsV2)
                    val endpoint = root.string("endpoint")
                    validateRelayUrl(endpoint)
                    val fingerprint = root.string("fingerprint")
                    require(fingerprint.matches(fingerprintPattern))
                    PairingInvite(endpoint, code, fingerprint, listOf(PairRoute(PairRouteKind.Relay, endpoint)))
                }
                "3" -> {
                    require(root.fields.size == 5 && fields == pairFieldsV3)
                    val fingerprint = root.string("fingerprint")
                    require(fingerprint.matches(fingerprintPattern))
                    val routesObj = root.get("routes") as? JValue.Obj ?: throw IllegalArgumentException("invite")
                    val routeNames = routesObj.fields.map { it.first }.toSet()
                    require(routeNames.isNotEmpty() && routeNames.all { it in routeFields })
                    val routes = ArrayList<PairRoute>()
                    if ("t" in routeNames) {
                        val endpoint = routesObj.string("t")
                        validateEndpoint(endpoint)
                        routes.add(PairRoute(PairRouteKind.Tailscale, endpoint))
                    }
                    if ("r" in routeNames) {
                        val endpoint = routesObj.string("r")
                        validateRelayUrl(endpoint)
                        routes.add(PairRoute(PairRouteKind.Relay, endpoint))
                    }
                    if ("l" in routeNames) {
                        val list = routesObj.get("l") as? JValue.Arr ?: throw IllegalArgumentException("invite")
                        require(list.items.size in 1..8)
                        val seen = HashSet<String>()
                        for (item in list.items) {
                            val endpoint = (item as? JValue.Str)?.value ?: throw IllegalArgumentException("invite")
                            validateLanRoute(endpoint)
                            require(seen.add(endpoint))
                            routes.add(PairRoute(PairRouteKind.Lan, endpoint))
                        }
                    }
                    require(routes.isNotEmpty())
                    PairingInvite(routes.first().endpoint, code, fingerprint, routes)
                }
                else -> throw IllegalArgumentException("invite")
            }
        }

        fun pair(qr: String, proof: PairingProof? = null): Bridge {
            val invite = parseInvite(qr)
            val routes = if (invite.routes.isNotEmpty()) {
                invite.routes
            } else {
                listOf(PairRoute(routeKind(invite.endpoint), invite.endpoint))
            }
            var lastFailure: Throwable = IllegalArgumentException("endpoint")
            for (route in routes.sortedBy { it.kind != PairRouteKind.Lan }) {
                val fp = if (requiresFingerprint(route.endpoint)) invite.fingerprint else null
                val client = try {
                    Bridge(route.endpoint, invite.code, fp, connectTimeoutMs = 4000, readTimeoutMs = 10000)
                } catch (e: IllegalArgumentException) {
                    lastFailure = e
                    continue
                }
                if (!probeReachable(client)) {
                    lastFailure = IllegalArgumentException("route unreachable")
                    continue
                }
                val response = try {
                    requestPair(
                        client,
                        "pair",
                        emptyMap(),
                        matchingProofToken(proof, route.endpoint, fp, invite.fingerprint),
                    )
                } catch (e: HttpFailure) {
                    // Definitive rejection before the code is consumed: try the next route.
                    if (e.status == 401 || e.status == 403 || e.status == 404 || e.status == 400) {
                        lastFailure = e
                        continue
                    }
                    throw e
                } catch (e: java.io.IOException) {
                    throw com.codebay.chat.core.RouteWriteUncertainException(e)
                }
                val token = parsePairResponse(response)
                return Bridge(route.endpoint, token, fp)
            }
            throw lastFailure
        }

        fun routeKind(endpoint: String): PairRouteKind {
            if (endpoint.startsWith("https://")) return PairRouteKind.Relay
            val host = splitHostPort(endpoint)?.first ?: throw IllegalArgumentException("endpoint")
            parseIPv4(host)?.let { ip ->
                if (isTailscale(ip)) return PairRouteKind.Tailscale
            }
            return PairRouteKind.Lan
        }

        /**
         * Read-only reachability probe that never presents a pairing code as a
         * credential and never consumes it. Any authenticated-route rejection
         * (401/403/404) proves that a server is listening at the endpoint.
         */
        private fun probeReachable(client: Bridge): Boolean {
            val local = routeKind(client.address) == PairRouteKind.Lan
            val unauth = Bridge(client.address, "", client.tlsFingerprint, if (local) 850 else 4000, if (local) 2000 else 10000)
            return try {
                unauth.call("direct", emptyMap())
                true
            } catch (e: HttpFailure) {
                e.status in 200..499
            } catch (_: Exception) {
                false
            }
        }

        internal fun matchingProofToken(
            proof: PairingProof?,
            endpoint: String,
            fingerprint: String?,
            desktopFingerprint: String? = fingerprint,
        ): String? {
            if (proof == null || !proof.token.matches(tokenPattern)) return null
            if (fingerprint != null) {
                val matches = proof.tlsFingerprint == fingerprint ||
                    (desktopFingerprint != null && proof.tlsFingerprint == desktopFingerprint)
                return proof.token.takeIf { matches }
            }
            // A Tailscale route is not TLS-pinned; only send a proof to the stored endpoint.
            val matches = proof.endpoint == endpoint &&
                (desktopFingerprint == null ||
                    proof.tlsFingerprint == null ||
                    proof.tlsFingerprint == desktopFingerprint)
            return proof.token.takeIf { matches }
        }

        private fun requestPair(
            client: Bridge,
            path: String,
            payload: Map<String, Any?>,
            proofToken: String?,
        ): JValue {
            if (proofToken == null) return client.request(path, payload)
            val withProof = LinkedHashMap<String, Any?>(payload)
            withProof["previous_token"] = proofToken
            return try {
                client.request(path, withProof)
            } catch (e: HttpFailure) {
                // Older desktop daemons reject the proof field; retry as a normal
                // new pairing so old clients keep working.
                if (e.status == 400) client.request(path, payload) else throw e
            }
        }

        fun restore(endpoint: String, token: String, tlsFingerprint: String? = null): Bridge {
            validateStoredEndpoint(endpoint)
            require(token.matches(tokenPattern))
            if (requiresFingerprint(endpoint)) {
                require(tlsFingerprint != null && tlsFingerprint.matches(fingerprintPattern))
            } else {
                require(tlsFingerprint == null)
            }
            return if (routeKind(endpoint) == PairRouteKind.Lan) {
                Bridge(endpoint, token, tlsFingerprint, connectTimeoutMs = 450)
            } else Bridge(endpoint, token, tlsFingerprint)
        }

        fun pairLan(
            endpoint: String,
            password: String,
            fingerprint: String? = null,
            proof: PairingProof? = null,
        ): Bridge {
            validateLanEndpoint(endpoint)
            require(password.length in 8..128)
            val fp = fingerprint ?: throw IllegalArgumentException("fingerprint")
            require(fp.matches(fingerprintPattern))
            val client = pinned(endpoint, "", fp, connectTimeoutMs = 4000, readTimeoutMs = 10000)
            val response = try {
                if (!probeReachable(client)) throw IllegalArgumentException("endpoint")
                requestPair(
                    client,
                    "lan/pair",
                    mapOf("password" to password),
                    matchingProofToken(proof, endpoint, fp),
                )
            } catch (e: HttpFailure) {
                throw e
            } catch (e: java.io.IOException) {
                throw com.codebay.chat.core.RouteWriteUncertainException(e)
            }
            val token = parsePairResponse(response)
            return Bridge(endpoint, token, fp)
        }

        /** Pinned transport for a discovered LAN endpoint; only private IPv4 or .local targets are allowed. */
        fun pinned(
            endpoint: String,
            token: String,
            fingerprint: String,
            connectTimeoutMs: Int = 2000,
            readTimeoutMs: Int = 3000,
        ): Bridge {
            val (host, _) = splitHostPort(endpoint) ?: throw IllegalArgumentException("endpoint")
            require(isLanHost(host))
            require(token.isEmpty() || token.matches(tokenPattern))
            require(fingerprint.matches(fingerprintPattern))
            return Bridge(endpoint, token, fingerprint, connectTimeoutMs, readTimeoutMs)
        }

        internal fun parsePairResponse(response: JValue): String {
            val root = response as? JValue.Obj ?: throw IllegalArgumentException("response")
            require(root.fields.size == 1 && root.get("token") != null)
            val token = root.string("token")
            require(token.matches(tokenPattern))
            return token
        }

        internal fun encodeQuery(value: String): String {
            val bytes = value.toByteArray(Charsets.UTF_8)
            val out = StringBuilder(bytes.size)
            for (byte in bytes) {
                val unsigned = byte.toInt() and 0xff
                val ch = unsigned.toChar()
                if (ch in 'A'..'Z' || ch in 'a'..'z' || ch in '0'..'9' ||
                    ch == '-' || ch == '.' || ch == '_' || ch == '~'
                ) {
                    out.append(ch)
                } else {
                    out.append('%')
                    out.append(unsigned.toString(16).uppercase().padStart(2, '0'))
                }
            }
            return out.toString()
        }
    }

    internal fun credential(): Pair<String, String> = address to token

    internal fun fingerprint(): String? = tlsFingerprint

    private fun checkedId(args: Map<String, Any?>, key: String): String {
        val value = args[key] as? String ?: throw IllegalArgumentException("id")
        val bytes = value.toByteArray(Charsets.UTF_8)
        require(bytes.size in 1..200 && value.none { it.isISOControl() })
        return encodeQuery(value)
    }

    fun call(action: String, args: Map<String, Any?> = emptyMap()): JValue = call(action, args, null)

    internal fun call(action: String, args: Map<String, Any?>, key: String?): JValue {
        fun request(path: String, payload: Map<String, Any?>? = null) = this.request(path, payload, key)
        val response = when (action) {
            "unpair" -> request("unpair", emptyMap())
            "dm" -> {
                val group = args["group_id"] as? String ?: throw IllegalArgumentException("group")
                val member = args["member_id"] as? String ?: throw IllegalArgumentException("member")
                checkedId(args, "group_id")
                checkedId(args, "member_id")
                request("dm", linkedMapOf("group_id" to group, "member_id" to member))
            }
            "mesh" -> {
                val query = mutableListOf<String>()
                if (args.containsKey("group_id")) query.add("group_id=" + checkedId(args, "group_id"))
                if (args["history_window"] == "1") query.add("history_window=1")
                request("mesh" + if (query.isEmpty()) "" else "?" + query.joinToString("&"))
            }
            "knowledge" -> {
                val group = checkedId(args, "group_id")
                val query = args["q"] as? String ?: ""
                val limit = (args["limit"] as? Number)?.toInt() ?: 40
                require(query.toByteArray().size <= 256 && limit in 1..100)
                request("workspace/knowledge?group_id=$group&q=${encodeQuery(query)}&limit=$limit&include_history=${args["include_history"] == true}")
            }
            "deliverables" -> {
                val query = mutableListOf("group_id=" + checkedId(args, "group_id"))
                if ((args["topic_id"] as? String).orEmpty().isNotEmpty()) query.add("topic_id=" + checkedId(args, "topic_id"))
                if ((args["stage_id"] as? String).orEmpty().isNotEmpty()) query.add("stage_id=" + checkedId(args, "stage_id"))
                val message = (args["message_id"] as? Number)?.toLong() ?: 0L
                if (message > 0) query.add("message_id=$message")
                val view = args["view"] as? String ?: ""
                require(view in setOf("", "turns"))
                if (view.isNotEmpty()) query.add("view=$view")
                val before = (args["before"] as? Number)?.toLong() ?: 0L
                val limit = (args["limit"] as? Number)?.toInt() ?: 30
                require(before >= 0 && limit in 1..100)
                if (before > 0) { query.add("before=$before"); if ((args["before_id"] as? String).orEmpty().isNotEmpty()) query.add("before_id=" + checkedId(args, "before_id")) }
                query.add("limit=$limit")
                request("workspace/deliverables?" + query.joinToString("&"))
            }
            "deliverable_blob" -> {
                val group = checkedId(args, "group_id"); val topic = checkedId(args, "topic_id")
                val id = checkedId(args, "deliverable_id"); val hash = args["hash"] as? String ?: error("hash")
                val offset = (args["offset"] as? Number)?.toInt() ?: 0
                val limit = (args["limit"] as? Number)?.toInt() ?: 131072
                require(com.codebay.chat.core.validDigest(hash) && offset >= 0 && limit in 1..131072)
                request("workspace/deliverable/blob?group_id=$group&topic_id=$topic&deliverable_id=$id&hash=$hash&offset=$offset&limit=$limit")
            }
            "deliverable_milestone" -> {
                checkedId(args, "group_id"); checkedId(args, "topic_id")
                val title = args["title"] as? String ?: error("title")
                val summary = args["summary"] as? String ?: ""
                val ids = args["result_ids"] as? List<*> ?: error("result ids")
                require(title.isNotBlank() && title.toByteArray().size <= 512 && summary.toByteArray().size <= 16384 && ids.size in 1..100 && ids.all { it is String && it.isNotBlank() && it.length <= 200 })
                request("workspace/deliverables/milestone", args)
            }
            "deliverable_artifact_blob" -> {
                val group = checkedId(args, "group_id"); val topic = checkedId(args, "topic_id")
                val id = (args["id"] as? Number)?.toLong() ?: 0
                val version = (args["version"] as? Number)?.toInt() ?: 0
                val hash = args["hash"] as? String ?: error("hash")
                val offset = (args["offset"] as? Number)?.toInt() ?: 0
                val limit = (args["limit"] as? Number)?.toInt() ?: 131072
                require(id > 0 && version > 0 && com.codebay.chat.core.validDigest(hash) && offset >= 0 && limit in 1..131072)
                request("workspace/deliverable/artifact/blob?group_id=$group&topic_id=$topic&id=$id&version=$version&hash=$hash&offset=$offset&limit=$limit")
            }
            "inbox" -> request("inbox")
            "groups" -> request("groups")
            "direct" -> request("direct")
            "topics" -> request("topics?group_id=" + checkedId(args, "group_id"))
            "messages" -> {
                val group = checkedId(args, "group_id")
                val topic = checkedId(args, "topic_id")
                val before = (args["before"] as? Number)?.toLong() ?: 0L
                val suffix = when {
                    args.containsKey("part") -> "&part=" + checkedId(args, "part")
                    before > 0 -> "&before=$before"
                    else -> ""
                }
                request("messages?group_id=$group&topic_id=$topic$suffix")
            }
            "tools" -> {
                val group = checkedId(args, "group_id")
                val topic = checkedId(args, "topic_id")
                val messageId = (args["message_id"] as? Number)?.toLong() ?: 0L
                require(messageId > 0L)
                val before = (args["before"] as? Number)?.toInt() ?: 0
                require(before >= 0)
                val suffix = if (before > 0) "&before=$before" else ""
                request("tools?group_id=$group&topic_id=$topic&message_id=$messageId$suffix")
            }
            "file_preview" -> {
                val group = checkedId(args, "group_id")
                val messageId = (args["message_id"] as? Number)?.toLong() ?: 0L
                require(messageId > 0L)
                val path = args["path"] as? String ?: throw IllegalArgumentException("path")
                require(path.isNotEmpty() && path.none { it.isISOControl() })
                require(path.toByteArray(Charsets.UTF_8).size <= 2048)
                val line = ((args["line"] as? Number)?.toInt() ?: 0).also { require(it >= 0) }
                val endLine = ((args["end_line"] as? Number)?.toInt() ?: 0).also { require(it >= 0) }
                val offset = ((args["offset"] as? Number)?.toInt() ?: 0).also { require(it >= 0) }
                if (line > 0 && endLine > 0) require(endLine >= line)
                val topicValue = args["topic_id"] as? String ?: ""
                val topicQuery = if (topicValue.isEmpty()) "" else "&topic_id=" + checkedId(args, "topic_id")
                var suffix = ""
                if (line > 0) suffix += "&line=$line"
                if (endLine > 0) suffix += "&end_line=$endLine"
                if (offset > 0) suffix += "&offset=$offset"
                request(
                    "file/preview?channel_id=$group$topicQuery&message_id=$messageId" +
                        "&path=${encodeQuery(path)}$suffix",
                )
            }
            "create", "send" -> {
                val group = args["group_id"] as? String ?: throw IllegalArgumentException("group")
                val raw = args[if (action == "send") "text" else "title"] as? String
                    ?: throw IllegalArgumentException("text")
                if (action == "send") {
                    val images = validateSendImages(args["images"])
                    val replyTo = (args["reply_to"] as? Number)?.toLong() ?: 0L
                    require(replyTo >= 0L)
                    val text = raw.trim()
                    require((text.isNotEmpty() || images.isNotEmpty()) && '\u0000' !in text)
                    require(text.codePointCount(0, text.length) <= 16000)
                    require(text.toByteArray(Charsets.UTF_8).size <= 16384)
                    val topic = args["topic_id"] as? String ?: throw IllegalArgumentException("topic")
                    val payload = linkedMapOf<String, Any?>(
                        "group_id" to group,
                        "topic_id" to topic,
                        "text" to text,
                    )
                    if (replyTo > 0L) payload["reply_to"] = replyTo
                    if (images.isNotEmpty()) payload["images"] = images
                    // Validate ids exactly like the read paths before sending.
                    payload["group_id"] = args["group_id"]
                    payload["topic_id"] = args["topic_id"]
                    checkedId(payload, "group_id")
                    checkedId(payload, "topic_id")
                    request("messages", payload)
                } else {
                    val text = raw.trim()
                    require(text.isNotEmpty() && '\u0000' !in text)
                    require(text.codePointCount(0, text.length) <= 200)
                    require(text.toByteArray(Charsets.UTF_8).size <= 512)
                    val payload = linkedMapOf<String, Any?>(
                        "group_id" to group,
                        "title" to text,
                    )
                    checkedId(payload, "group_id")
                    request("topics", payload)
                }
            }
            "hide_channel" -> {
                val group = args["group_id"] as? String ?: throw IllegalArgumentException("group")
                val hidden = args["hidden"] as? Boolean ?: throw IllegalArgumentException("hidden")
                checkedId(args, "group_id")
                request("channel/hide", linkedMapOf("group_id" to group, "hidden" to hidden))
            }
            "topic_status" -> {
                val group = args["group_id"] as? String ?: throw IllegalArgumentException("group")
                val topic = args["topic_id"] as? String ?: throw IllegalArgumentException("topic")
                val status = args["status"] as? String ?: throw IllegalArgumentException("status")
                require(status == "open" || status == "resolved")
                checkedId(args, "group_id")
                checkedId(args, "topic_id")
                request(
                    "topics/status",
                    linkedMapOf("group_id" to group, "topic_id" to topic, "status" to status),
                )
            }
            else -> {
                com.codebay.chat.core.QuotaBridgeActions.dispatchOrNull(
                    action,
                    args,
                    ::request,
                    ::encodeQuery,
                ) ?: com.codebay.chat.core.WorkspaceManageBridgeActions.dispatchOrNull(
                    action,
                    args,
                    ::request,
                    ::encodeQuery,
                ) ?: if (action in com.codebay.chat.core.RuntimeBridgeActions.WRITE_ACTIONS || action == "runtime") {
                    com.codebay.chat.core.RuntimeBridgeActions.dispatch(action, args, ::request, ::encodeQuery)
                } else {
                    com.codebay.chat.core.MemberBridgeActions.dispatch(action, args, ::request, ::encodeQuery)
                }
            }
        }
        return response
    }

    private fun validateSendImages(raw: Any?): List<Map<String, String>> {
        if (raw == null) return emptyList()
        val list = raw as? List<*> ?: throw IllegalArgumentException("images")
        require(list.size <= 4)
        var total = 0
        val out = ArrayList<Map<String, String>>(list.size)
        for (item in list) {
            val row = item as? Map<*, *> ?: throw IllegalArgumentException("images")
            val mime = (row["mime_type"] as? String)?.trim()?.lowercase()
                ?: throw IllegalArgumentException("images")
            require(mime in setOf("image/png", "image/jpeg", "image/webp", "image/gif"))
            val data = row["data"] as? String ?: throw IllegalArgumentException("images")
            val decoded = try {
                Base64.getDecoder().decode(data)
            } catch (_: Exception) {
                throw IllegalArgumentException("images")
            }
            require(decoded.isNotEmpty() && Base64.getEncoder().encodeToString(decoded) == data)
            total += decoded.size
            require(total <= 2 * 1024 * 1024)
            out.add(linkedMapOf("mime_type" to mime, "data" to data))
        }
        return out
    }

    internal val rpc = com.codebay.chat.core.RpcSocket(this)

    private fun request(path: String, payload: Map<String, Any?>? = null, key: String? = null): JValue {
        if (path.startsWith("workspace/artifact/read?")) return rpc.preview(path.substringAfter('?'))
        if (path == "workspace/artifact/upload") return rpc.upload(requireNotNull(payload), key)
        if (path !in setOf("pair", "lan/pair", "direct", "unpair")) {
            return com.codebay.chat.core.GeneratedRpc.call(rpc, path, payload, key)
        }
        if (isRelayEndpoint(address)) {
            val fp = tlsFingerprint
            require(fp != null && fp.matches(fingerprintPattern))
            return RelayE2ee.requestJson(address, fp, token, path, payload, connectTimeoutMs, readTimeoutMs)
        }
        val lanEndpoint = requiresFingerprint(address)
        if (lanEndpoint) {
            require(tlsFingerprint != null && tlsFingerprint.matches(Regex("[a-f0-9]{64}")))
        } else {
            require(tlsFingerprint == null)
        }
        val base = when {
            tlsFingerprint != null -> "https://$address/v1/$path"
            else -> "http://$address/v1/$path"
        }
        val rawConnection = URL(base).openConnection(Proxy.NO_PROXY)
        val conn = if (tlsFingerprint != null) {
            (rawConnection as HttpsURLConnection).apply {
                sslSocketFactory = PinnedTls.socketFactory(tlsFingerprint)
                hostnameVerifier = HostnameVerifier { _, _ -> true }
            }
        } else {
            rawConnection as HttpURLConnection
        }
        try {
            conn.instanceFollowRedirects = false
            conn.useCaches = false
            conn.connectTimeout = connectTimeoutMs
            conn.readTimeout = readTimeoutMs
            conn.setRequestProperty("Authorization", "Bearer $token")
            conn.setRequestProperty("Accept", "application/json")
            if (payload != null) {
                val data = Json.stringify(payload).toByteArray(Charsets.UTF_8)
                conn.requestMethod = "POST"
                conn.doOutput = true
                conn.setFixedLengthStreamingMode(data.size)
                conn.setRequestProperty("Content-Type", "application/json")
                conn.outputStream.use { it.write(data) }
            }
            val status = conn.responseCode
            if (status !in 200..299) throw HttpFailure(status)
            if (path == "pair" || path == "lan/pair") {
                require(status == 200)
                val cacheControl = conn.getHeaderField("Cache-Control")
                require(cacheControl != null && cacheControl.split(',').any {
                    it.trim().equals("no-store", ignoreCase = true)
                })
            }
            val out = ByteArrayOutputStream()
            conn.inputStream.use { input ->
                val buffer = ByteArray(8192)
                while (true) {
                    val len = input.read(buffer)
                    if (len < 0) break
                    require(out.size() + len <= 1048576)
                    out.write(buffer, 0, len)
                }
            }
            val text = out.toString("UTF-8")
            return Json.parse(text)
        } finally {
            conn.disconnect()
        }
    }
}
