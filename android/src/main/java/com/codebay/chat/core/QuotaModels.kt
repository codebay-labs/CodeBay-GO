package com.codebay.chat.core

import kotlin.math.abs
import kotlin.math.roundToInt

/** Constants aligned with internal/quota/types.go and internal/app/quota_ui.go. */
object QuotaConstants {
    const val KIND_CLAUDE = "claudeCode"
    const val KIND_CODEX = "codex"
    const val KIND_AGY = "antigravity"
    const val KIND_OPENCODE = "openCode"
    const val KIND_NEWAPI = "newapi_user"
    const val KIND_APIKEY = "api_key"

    const val STATUS_OK = "ok"
    const val STATUS_NOT_CONFIGURED = "not_configured"
    const val STATUS_RATE_LIMITED = "rate_limited"
    const val STATUS_ERROR = "error"

    const val CRITICAL_PERCENT = 90.0
    const val WARNING_PERCENT = 70.0
    const val REFRESH_COOLDOWN_SECONDS = 5
    const val DEFAULT_QUOTA_PER_UNIT = 500000.0
    const val AGY_COLLAPSED_LIMIT = 4

    const val MAX_HOST_BYTES = 200
    const val MAX_NAME_BYTES = 120
    const val MAX_URL_BYTES = 1024
    const val MAX_USER_BYTES = 128
}

enum class QuotaLevel { Normal, Warning, Critical }

data class QuotaWindowDto(
    val label: String,
    val usedPercent: Double,
    val resetAt: Long = 0L,
    val detail: String = "",
)

data class QuotaBalanceDto(
    val remaining: Double = 0.0,
    val used: Double = 0.0,
    val total: Double = 0.0,
    val currency: String = "$",
    val unlimited: Boolean = false,
    val requestCount: Long = 0L,
    val group: String = "",
)

data class QuotaModelUsageDto(
    val model: String,
    val tokens: Long = 0L,
    val costUsd: Double = 0.0,
)

data class QuotaTokenSummaryDto(
    val period: String,
    val inputTokens: Long = 0L,
    val outputTokens: Long = 0L,
    val cacheReadTokens: Long = 0L,
    val totalCostUsd: Double = 0.0,
    val messages: Long = 0L,
    val topModels: List<QuotaModelUsageDto> = emptyList(),
)

data class QuotaProviderDto(
    val id: String,
    val kind: String,
    val name: String,
    val subtitle: String = "",
    val plan: String = "",
    val status: String,
    val error: String = "",
    val stale: Boolean = false,
    val updatedAt: Long = 0L,
    val windows: List<QuotaWindowDto> = emptyList(),
    val balance: QuotaBalanceDto? = null,
    val tokens: Map<String, QuotaTokenSummaryDto> = emptyMap(),
    val loginHint: String = "",
    val customId: String = "",
    val host: String = "",
)

data class QuotaSourceDto(
    val id: String,
    val name: String,
    val protocol: String,
    val baseUrl: String,
    val userId: String = "",
    val quotaPerUnit: Double = 0.0,
    val currency: String = "$",
    val remoteHost: String = "",
    val hasSecret: Boolean = false,
)

data class QuotaSnapshotDto(
    val host: String = "",
    val hosts: List<String> = listOf(""),
    val updatedAt: Long = 0L,
    val providers: List<QuotaProviderDto> = emptyList(),
    val sources: List<QuotaSourceDto> = emptyList(),
    val peakPercent: Double = 0.0,
    val peakKnown: Boolean = false,
    val cached: Boolean = false,
    val fresh: Boolean = false,
    val cooldownSeconds: Int = 0,
    val fetchError: String = "",
)

data class QuotaWindowGroup(
    val name: String,
    val windows: List<QuotaWindowDto>,
    val allIdle: Boolean,
)

data class QuotaSourceDraft(
    val id: String = "",
    val name: String = "",
    val protocol: String = QuotaConstants.KIND_NEWAPI,
    val baseUrl: String = "",
    val userId: String = "",
    val quotaPerUnit: String = "",
    val currency: String = "$",
    val remoteHost: String = "",
    val secret: String = "",
    val replaceSecret: Boolean = false,
    val hasExistingSecret: Boolean = false,
) {
    val isEdit: Boolean get() = id.isNotEmpty()
}

sealed class QuotaSheetState {
    data object None : QuotaSheetState()
    data class EditSource(val draft: QuotaSourceDraft) : QuotaSheetState()
    data class ConfirmDelete(val source: QuotaSourceDto) : QuotaSheetState()
}

data class QuotaUiState(
    val returnScreen: Screen = Screen.Me,
    val selectedHost: String = "",
    val hosts: List<String> = listOf(""),
    val snapshot: QuotaSnapshotDto? = null,
    val loading: Boolean = false,
    val refreshing: Boolean = false,
    val busy: Boolean = false,
    val error: String = "",
    val cooldownUntilSec: Long = 0L,
    val expandedProviders: Set<String> = emptySet(),
    val tokenPeriods: Map<String, String> = emptyMap(),
    val sheet: QuotaSheetState = QuotaSheetState.None,
    val testing: Boolean = false,
    val testResult: QuotaProviderDto? = null,
    val testError: String = "",
)

object QuotaHelpers {
    fun hostLabel(host: String): String =
        if (host.isEmpty()) Loc.t("本机", "Local") else host

    fun quotaPeak(providers: List<QuotaProviderDto>): Pair<Double, Boolean> {
        var peak = 0.0
        var known = false
        for (p in providers) {
            if (p.status != QuotaConstants.STATUS_OK && !p.stale) continue
            for (w in p.windows) {
                val pct = w.usedPercent.coerceIn(0.0, 100.0)
                if (!known || pct > peak) peak = pct
                known = true
            }
            val b = p.balance
            if (b != null && b.total > 0.0 && !b.unlimited) {
                val pct = (b.used / b.total * 100.0).coerceIn(0.0, 100.0)
                if (!known || pct > peak) peak = pct
                known = true
            }
        }
        return peak to known
    }

    fun peakLevel(percent: Double): QuotaLevel = when {
        percent >= QuotaConstants.CRITICAL_PERCENT -> QuotaLevel.Critical
        percent >= QuotaConstants.WARNING_PERCENT -> QuotaLevel.Warning
        else -> QuotaLevel.Normal
    }

    fun cleanWindowGroupName(raw: String): String {
        val trimmed = raw.trim()
        return if (trimmed.endsWith(" models", ignoreCase = true)) {
            trimmed.dropLast(" models".length).trim()
        } else {
            trimmed
        }
    }

    fun windowLabel(raw: String): String {
        val cleaned = cleanWindowGroupName(raw)
        return when (cleaned.lowercase()) {
            "5h" -> Loc.t("5 小时", "5-hour")
            "7d" -> Loc.t("本周", "Weekly")
            "7d sonnet" -> Loc.t("本周 · Sonnet", "Weekly · Sonnet")
            "7d opus" -> Loc.t("本周 · Opus", "Weekly · Opus")
            else -> cleaned
        }
    }

    fun groupWindows(windows: List<QuotaWindowDto>): List<QuotaWindowGroup> {
        if (windows.isEmpty()) return emptyList()
        val ordered = LinkedHashMap<String, MutableList<QuotaWindowDto>>()
        for (w in windows) {
            val parts = w.label.split(" · ", limit = 2)
            val key = if (parts.size == 2) cleanWindowGroupName(parts[0]) else ""
            val label = if (parts.size == 2) parts[1].trim() else w.label
            val item = w.copy(label = label)
            ordered.getOrPut(key) { ArrayList() }.add(item)
        }
        return ordered.map { (name, items) ->
            QuotaWindowGroup(
                name = name,
                windows = items,
                allIdle = items.all { it.usedPercent <= 0.0 && it.resetAt <= 0L },
            )
        }
    }

    fun windowSpanSeconds(rawLabel: String): Long? {
        val lower = rawLabel.trim().lowercase()
        val token = lower.substringBefore(' ').substringBefore('·').trim()
        return when (token) {
            "5h" -> 5L * 3600L
            "7d" -> 7L * 86400L
            "30d" -> 30L * 86400L
            "1d", "24h" -> 86400L
            else -> {
                val h = Regex("^(\\d+)h$").matchEntire(token)?.groupValues?.get(1)?.toLongOrNull()
                val d = Regex("^(\\d+)d$").matchEntire(token)?.groupValues?.get(1)?.toLongOrNull()
                when {
                    h != null && h in 1..720 -> h * 3600L
                    d != null && d in 1..365 -> d * 86400L
                    else -> null
                }
            }
        }
    }

    fun windowPace(rawLabel: String, resetAt: Long, nowSec: Long): Double? {
        if (resetAt <= 0L || nowSec <= 0L) return null
        val span = windowSpanSeconds(rawLabel) ?: return null
        if (span <= 0L) return null
        val remaining = (resetAt - nowSec).toDouble()
        return (1.0 - remaining / span.toDouble()).coerceIn(0.0, 1.0)
    }

    fun formatReset(resetAt: Long, nowSec: Long): String {
        if (resetAt <= 0L) return ""
        val diff = resetAt - nowSec
        if (diff <= 0L) return Loc.t("即将重置", "Resetting soon")
        val days = diff / 86400L
        val hours = (diff % 86400L) / 3600L
        val minutes = (diff % 3600L) / 60L
        return when {
            days > 0 -> Loc.t("${days}天${hours}小时后重置", "Resets in ${days}d ${hours}h")
            hours > 0 -> Loc.t("${hours}小时${minutes}分钟后重置", "Resets in ${hours}h ${minutes}m")
            minutes > 0 -> Loc.t("${minutes}分钟后重置", "Resets in ${minutes}m")
            else -> Loc.t("1分钟内重置", "Resets in <1m")
        }
    }

    fun formatPercent(value: Double): String {
        val clamped = value.coerceIn(0.0, 100.0)
        return if (abs(clamped - clamped.roundToInt()) < 0.05) {
            "${clamped.roundToInt()}%"
        } else {
            String.format("%.1f%%", clamped)
        }
    }

    fun formatCurrency(amount: Double, currency: String): String {
        val symbol = if (currency == "¥") "¥" else "$"
        val absVal = abs(amount)
        val formatted = when {
            absVal >= 1000.0 -> String.format("%,.0f", amount)
            absVal >= 100.0 -> String.format("%.1f", amount)
            else -> String.format("%.2f", amount)
        }
        return if (amount < 0) "-$symbol${formatted.removePrefix("-")}" else "$symbol$formatted"
    }

    fun formatTokens(tokens: Long): String {
        val absVal = abs(tokens)
        return when {
            absVal >= 1_000_000_000L -> String.format("%.2fB", tokens / 1_000_000_000.0)
            absVal >= 1_000_000L -> String.format("%.2fM", tokens / 1_000_000.0)
            absVal >= 1_000L -> String.format("%.1fK", tokens / 1_000.0)
            else -> tokens.toString()
        }
    }

    fun defaultTokenPeriod(tokens: Map<String, QuotaTokenSummaryDto>): String {
        val order = listOf("today", "7d", "30d")
        for (p in order) {
            if ((tokens[p]?.messages ?: 0L) > 0L) return p
        }
        return order.firstOrNull { tokens.containsKey(it) } ?: tokens.keys.firstOrNull().orEmpty()
    }

    fun tokenPeriodLabel(period: String): String = when (period) {
        "today" -> Loc.t("今日", "Today")
        "7d" -> Loc.t("7 天", "7d")
        "30d" -> Loc.t("30 天", "30d")
        else -> period
    }

    fun protocolLabel(protocol: String): String = when (protocol) {
        QuotaConstants.KIND_NEWAPI -> Loc.t("New API / One API", "New API / One API")
        QuotaConstants.KIND_APIKEY -> Loc.t("通用 API Key", "API Key")
        else -> protocol
    }

    fun statusLabel(status: String, stale: Boolean): String = when {
        status == QuotaConstants.STATUS_OK && stale -> Loc.t("缓存数据", "Cached")
        status == QuotaConstants.STATUS_OK -> Loc.t("正常", "OK")
        status == QuotaConstants.STATUS_RATE_LIMITED -> Loc.t("已限流", "Rate limited")
        status == QuotaConstants.STATUS_NOT_CONFIGURED -> Loc.t("未配置", "Not configured")
        status == QuotaConstants.STATUS_ERROR -> Loc.t("异常", "Error")
        else -> status
    }

    fun sortedProviders(providers: List<QuotaProviderDto>): List<QuotaProviderDto> {
        fun rank(p: QuotaProviderDto): Int = when {
            p.status == QuotaConstants.STATUS_OK && (p.windows.isNotEmpty() || p.balance != null || p.tokens.isNotEmpty()) -> 0
            p.status == QuotaConstants.STATUS_OK -> 1
            p.status == QuotaConstants.STATUS_RATE_LIMITED -> 2
            p.status == QuotaConstants.STATUS_ERROR -> 3
            else -> 4
        }
        return providers.sortedWith(compareBy({ rank(it) }, { it.customId.isNotEmpty() }, { it.name.lowercase() }))
    }

    fun validateSourceDraft(draft: QuotaSourceDraft): String {
        val name = draft.name.trim()
        val baseUrl = draft.baseUrl.trim().trimEnd('/')
        val userId = draft.userId.trim()
        val remoteHost = draft.remoteHost.trim()
        val secret = draft.secret.trim()
        val proto = draft.protocol.trim().ifEmpty { QuotaConstants.KIND_NEWAPI }
        val currency = draft.currency.trim().ifEmpty { "$" }

        if (name.isEmpty() || name.toByteArray(Charsets.UTF_8).size > QuotaConstants.MAX_NAME_BYTES || name.any { it.isISOControl() }) {
            return Loc.t("请输入有效名称（1–120 字节）", "Enter a valid name (1–120 bytes)")
        }
        if (proto != QuotaConstants.KIND_NEWAPI && proto != QuotaConstants.KIND_APIKEY) {
            return Loc.t("协议不受支持", "Unsupported protocol")
        }
        if (baseUrl.isEmpty() || baseUrl.toByteArray(Charsets.UTF_8).size > QuotaConstants.MAX_URL_BYTES || baseUrl.any { it.isISOControl() }) {
            return Loc.t("请输入有效的服务地址", "Enter a valid base URL")
        }
        val lower = baseUrl.lowercase()
        if (!lower.startsWith("http://") && !lower.startsWith("https://")) {
            return Loc.t("地址需以 http:// 或 https:// 开头", "URL must start with http:// or https://")
        }
        val afterScheme = baseUrl.substringAfter("://").substringBefore('/').substringBefore('?').substringBefore('#')
        if (afterScheme.isBlank()) {
            return Loc.t("地址缺少主机名", "URL is missing host")
        }
        if (userId.toByteArray(Charsets.UTF_8).size > QuotaConstants.MAX_USER_BYTES || userId.any { it.isISOControl() }) {
            return Loc.t("用户 ID 格式无效", "Invalid user ID")
        }
        if (remoteHost.toByteArray(Charsets.UTF_8).size > QuotaConstants.MAX_HOST_BYTES || remoteHost.any { it.isISOControl() }) {
            return Loc.t("远端主机名无效", "Invalid remote host")
        }
        if (currency != "$" && currency != "¥") {
            return Loc.t("货币仅支持 $ 或 ¥", "Currency must be $ or ¥")
        }
        val qpuRaw = draft.quotaPerUnit.trim()
        if (qpuRaw.isNotEmpty()) {
            val qpu = qpuRaw.toDoubleOrNull()
            if (qpu == null || !qpu.isFinite() || qpu < 0.0) {
                return Loc.t("换算系数需为非负数字", "Quota per unit must be a non-negative number")
            }
        }
        if ((!draft.isEdit || !draft.hasExistingSecret) && secret.isEmpty()) {
            return Loc.t("请填写 Token 或 API Key", "Token or API key is required")
        }
        if (draft.isEdit && draft.replaceSecret && secret.isEmpty()) {
            return Loc.t("已开启替换密钥，请输入新密钥", "Enter the new secret or disable secret replacement")
        }
        return ""
    }

    fun sourceToDraft(src: QuotaSourceDto): QuotaSourceDraft = QuotaSourceDraft(
        id = src.id,
        name = src.name,
        protocol = src.protocol.ifEmpty { QuotaConstants.KIND_NEWAPI },
        baseUrl = src.baseUrl,
        userId = src.userId,
        quotaPerUnit = if (src.quotaPerUnit > 0.0) {
            if (abs(src.quotaPerUnit - src.quotaPerUnit.roundToInt()) < 0.001) {
                src.quotaPerUnit.roundToInt().toString()
            } else {
                src.quotaPerUnit.toString()
            }
        } else "",
        currency = if (src.currency == "¥") "¥" else "$",
        remoteHost = src.remoteHost,
        secret = "",
        replaceSecret = false,
        hasExistingSecret = src.hasSecret,
    )
}
