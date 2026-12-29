package com.codebay.chat.core

/** Maps quota actions to chatbridge HTTP paths with strict client-side validation. */
object QuotaBridgeActions {
    val WRITE_ACTIONS: Set<String> = setOf(
        "quota_source_save",
        "quota_source_delete",
        "quota_source_test",
    )

    private fun validField(value: String, maxBytes: Int, allowEmpty: Boolean): Boolean {
        val trimmed = value.trim()
        if (trimmed.isEmpty()) return allowEmpty
        if (trimmed.toByteArray(Charsets.UTF_8).size > maxBytes) return false
        return trimmed.none { it.isISOControl() }
    }

    private fun validBaseUrl(raw: String): Boolean {
        val trimmed = raw.trim().trimEnd('/')
        if (!validField(trimmed, QuotaConstants.MAX_URL_BYTES, false)) return false
        val lower = trimmed.lowercase()
        if (!lower.startsWith("http://") && !lower.startsWith("https://")) return false
        val authority = trimmed.substringAfter("://").substringBefore('/').substringBefore('?').substringBefore('#')
        return authority.isNotBlank()
    }

    private fun requireSourcePayload(args: Map<String, Any?>, isTest: Boolean): Map<String, Any?> {
        val id = (args["id"] as? String)?.trim().orEmpty()
        val name = (args["name"] as? String)?.trim().orEmpty()
        val protocol = (args["protocol"] as? String)?.trim().orEmpty().ifEmpty { QuotaConstants.KIND_NEWAPI }
        val baseUrl = (args["base_url"] as? String)?.trim()?.trimEnd('/').orEmpty()
        val userId = (args["user_id"] as? String)?.trim().orEmpty()
        val remoteHost = (args["remote_host"] as? String)?.trim().orEmpty()
        val currency = (args["currency"] as? String)?.trim().orEmpty().ifEmpty { "$" }
        val secret = (args["secret"] as? String)?.trim().orEmpty()
        val quotaPerUnit = (args["quota_per_unit"] as? Number)?.toDouble() ?: 0.0
        val replaceSecret = (args["replace_secret"] as? Boolean) ?: false
        val useStoredSecret = (args["use_stored_secret"] as? Boolean) ?: false

        require(validField(id, QuotaConstants.MAX_HOST_BYTES, true))
        require(validField(name, QuotaConstants.MAX_NAME_BYTES, false))
        require(validBaseUrl(baseUrl))
        require(protocol == QuotaConstants.KIND_NEWAPI || protocol == QuotaConstants.KIND_APIKEY)
        require(validField(userId, QuotaConstants.MAX_USER_BYTES, true))
        require(validField(remoteHost, QuotaConstants.MAX_HOST_BYTES, true))
        require(currency == "$" || currency == "¥")
        require(quotaPerUnit.isFinite() && quotaPerUnit >= 0.0)
        if (isTest) {
            require(secret.isNotEmpty() || (useStoredSecret && id.isNotEmpty()))
        } else {
            require(id.isNotEmpty() || secret.isNotEmpty())
        }

        val payload = LinkedHashMap<String, Any?>()
        if (id.isNotEmpty()) payload["id"] = id
        payload["name"] = name
        payload["protocol"] = protocol
        payload["base_url"] = baseUrl
        if (userId.isNotEmpty()) payload["user_id"] = userId
        if (quotaPerUnit > 0.0) payload["quota_per_unit"] = quotaPerUnit
        payload["currency"] = currency
        if (remoteHost.isNotEmpty()) payload["remote_host"] = remoteHost
        if (secret.isNotEmpty()) payload["secret"] = secret
        if (isTest) {
            if (useStoredSecret) payload["use_stored_secret"] = true
        } else if (replaceSecret) {
            payload["replace_secret"] = true
        }
        return payload
    }

    internal fun dispatchOrNull(
        action: String,
        args: Map<String, Any?>,
        request: (String, Map<String, Any?>?) -> JValue,
        encodeQuery: (String) -> String,
    ): JValue? = when (action) {
        "quota" -> {
            val host = (args["host"] as? String)?.trim().orEmpty()
            require(validField(host, QuotaConstants.MAX_HOST_BYTES, true))
            val force = (args["force"] as? Boolean) ?: false
            val cachedOnly = (args["cached_only"] as? Boolean) ?: false
            val params = ArrayList<String>()
            if (host.isNotEmpty()) params.add("host=${encodeQuery(host)}")
            if (force) params.add("force=1")
            if (cachedOnly) params.add("cached_only=1")
            val suffix = if (params.isEmpty()) "" else "?${params.joinToString("&")}"
            request("quota$suffix", null)
        }
        "quota_source_save" -> request("quota/sources/save", requireSourcePayload(args, isTest = false))
        "quota_source_delete" -> {
            val id = (args["id"] as? String)?.trim().orEmpty()
            require(validField(id, QuotaConstants.MAX_HOST_BYTES, false))
            request("quota/sources/delete", linkedMapOf("id" to id))
        }
        "quota_source_test" -> request("quota/sources/test", requireSourcePayload(args, isTest = true))
        else -> null
    }
}

object QuotaApiParsing {
    private fun optDouble(obj: JValue.Obj, name: String, fallback: Double = 0.0): Double {
        val raw = (obj.get(name) as? JValue.Num)?.raw ?: return fallback
        return raw.toDoubleOrNull()?.takeIf { it.isFinite() } ?: fallback
    }

    private fun optObj(obj: JValue.Obj, name: String): JValue.Obj? = obj.get(name) as? JValue.Obj
    private fun optArr(obj: JValue.Obj, name: String): JValue.Arr? = obj.get(name) as? JValue.Arr

    fun parseWindow(obj: JValue.Obj): QuotaWindowDto = QuotaWindowDto(
        label = obj.optString("label").orEmpty(),
        usedPercent = optDouble(obj, "used_percent"),
        resetAt = obj.optLong("reset_at", 0L),
        detail = obj.optString("detail").orEmpty(),
    )

    fun parseBalance(obj: JValue.Obj): QuotaBalanceDto = QuotaBalanceDto(
        remaining = optDouble(obj, "remaining"),
        used = optDouble(obj, "used"),
        total = optDouble(obj, "total"),
        currency = obj.optString("currency").orEmpty().ifEmpty { "$" },
        unlimited = obj.optBool("unlimited", false),
        requestCount = obj.optLong("request_count", 0L),
        group = obj.optString("group").orEmpty(),
    )

    fun parseModelUsage(obj: JValue.Obj): QuotaModelUsageDto = QuotaModelUsageDto(
        model = obj.optString("model").orEmpty(),
        tokens = obj.optLong("tokens", 0L),
        costUsd = optDouble(obj, "cost_usd"),
    )

    fun parseTokenSummary(obj: JValue.Obj): QuotaTokenSummaryDto = QuotaTokenSummaryDto(
        period = obj.optString("period").orEmpty(),
        inputTokens = obj.optLong("input_tokens", 0L),
        outputTokens = obj.optLong("output_tokens", 0L),
        cacheReadTokens = obj.optLong("cache_read_tokens", 0L),
        totalCostUsd = optDouble(obj, "total_cost_usd"),
        messages = obj.optLong("messages", 0L),
        topModels = optArr(obj, "top_models")?.objs()?.map(::parseModelUsage).orEmpty(),
    )

    fun parseProvider(obj: JValue.Obj): QuotaProviderDto {
        val tokensMap = LinkedHashMap<String, QuotaTokenSummaryDto>()
        optObj(obj, "tokens")?.fields?.forEach { (key, value) ->
            if (value is JValue.Obj) tokensMap[key] = parseTokenSummary(value)
        }
        return QuotaProviderDto(
            id = obj.optString("id").orEmpty(),
            kind = obj.optString("kind").orEmpty(),
            name = obj.optString("name").orEmpty(),
            subtitle = obj.optString("subtitle").orEmpty(),
            plan = obj.optString("plan").orEmpty(),
            status = obj.optString("status").orEmpty().ifEmpty { QuotaConstants.STATUS_ERROR },
            error = obj.optString("error").orEmpty(),
            stale = obj.optBool("stale", false),
            updatedAt = obj.optLong("updated_at", 0L),
            windows = optArr(obj, "windows")?.objs()?.map(::parseWindow).orEmpty(),
            balance = optObj(obj, "balance")?.let(::parseBalance),
            tokens = tokensMap,
            loginHint = obj.optString("login_hint").orEmpty(),
            customId = obj.optString("custom_id").orEmpty(),
            host = obj.optString("host").orEmpty(),
        )
    }

    fun parseSource(obj: JValue.Obj): QuotaSourceDto = QuotaSourceDto(
        id = obj.optString("id").orEmpty(),
        name = obj.optString("name").orEmpty(),
        protocol = obj.optString("protocol").orEmpty().ifEmpty { QuotaConstants.KIND_NEWAPI },
        baseUrl = obj.optString("base_url").orEmpty(),
        userId = obj.optString("user_id").orEmpty(),
        quotaPerUnit = optDouble(obj, "quota_per_unit"),
        currency = obj.optString("currency").orEmpty().ifEmpty { "$" },
        remoteHost = obj.optString("remote_host").orEmpty(),
        hasSecret = obj.optBool("has_secret", false),
    )

    fun parseSnapshot(value: JValue): QuotaSnapshotDto {
        val obj = value as? JValue.Obj ?: throw JsonException("expected quota object")
        val hosts = optArr(obj, "hosts")?.strings()?.ifEmpty { listOf("") } ?: listOf("")
        return QuotaSnapshotDto(
            host = obj.optString("host").orEmpty(),
            hosts = if (hosts.contains("")) hosts else listOf("") + hosts,
            updatedAt = obj.optLong("updated_at", 0L),
            providers = optArr(obj, "providers")?.objs()?.map(::parseProvider).orEmpty(),
            sources = optArr(obj, "sources")?.objs()?.map(::parseSource).orEmpty(),
            peakPercent = optDouble(obj, "peak_percent"),
            peakKnown = obj.optBool("peak_known", false),
            cached = obj.optBool("cached", false),
            fresh = obj.optBool("fresh", false),
            cooldownSeconds = obj.optLong("cooldown_seconds", 0L).toInt().coerceAtLeast(0),
            fetchError = obj.optString("fetch_error").orEmpty(),
        )
    }
}

class QuotaRepository(private val callRaw: suspend (String, Map<String, Any?>) -> JValue) {
    suspend fun fetchQuota(host: String = "", force: Boolean = false, cachedOnly: Boolean = false): QuotaSnapshotDto {
        val args = LinkedHashMap<String, Any?>()
        if (host.isNotEmpty()) args["host"] = host
        if (force) args["force"] = true
        if (cachedOnly) args["cached_only"] = true
        return QuotaApiParsing.parseSnapshot(callRaw("quota", args))
    }

    suspend fun saveSource(draft: QuotaSourceDraft): QuotaSourceDto {
        val args = draftArgs(draft, isTest = false)
        val obj = callRaw("quota_source_save", args) as? JValue.Obj ?: throw JsonException("expected object")
        val sourceObj = obj.get("source") as? JValue.Obj ?: obj
        return QuotaApiParsing.parseSource(sourceObj)
    }

    suspend fun deleteSource(id: String) {
        callRaw("quota_source_delete", mapOf("id" to id))
    }

    suspend fun testSource(draft: QuotaSourceDraft): QuotaProviderDto {
        val args = draftArgs(draft, isTest = true)
        val obj = callRaw("quota_source_test", args) as? JValue.Obj ?: throw JsonException("expected object")
        return QuotaApiParsing.parseProvider(obj)
    }

    private fun draftArgs(draft: QuotaSourceDraft, isTest: Boolean): Map<String, Any?> {
        val args = LinkedHashMap<String, Any?>()
        if (draft.id.isNotEmpty()) args["id"] = draft.id.trim()
        args["name"] = draft.name.trim()
        args["protocol"] = draft.protocol.trim().ifEmpty { QuotaConstants.KIND_NEWAPI }
        args["base_url"] = draft.baseUrl.trim().trimEnd('/')
        val uid = draft.userId.trim()
        if (uid.isNotEmpty()) args["user_id"] = uid
        val qpu = draft.quotaPerUnit.trim().toDoubleOrNull()
        if (qpu != null && qpu > 0.0) args["quota_per_unit"] = qpu
        args["currency"] = draft.currency.trim().ifEmpty { "$" }
        val remoteHost = draft.remoteHost.trim()
        if (remoteHost.isNotEmpty()) args["remote_host"] = remoteHost
        val secret = draft.secret.trim()
        if (isTest) {
            if (secret.isNotEmpty() && (!draft.isEdit || draft.replaceSecret || !draft.hasExistingSecret)) {
                args["secret"] = secret
            } else if (draft.isEdit) {
                args["use_stored_secret"] = true
            }
        } else {
            if (!draft.isEdit || draft.replaceSecret || !draft.hasExistingSecret) {
                if (secret.isNotEmpty()) args["secret"] = secret
                if (draft.isEdit) args["replace_secret"] = true
            }
        }
        return args
    }
}
