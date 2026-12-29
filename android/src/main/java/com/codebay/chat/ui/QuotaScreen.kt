package com.codebay.chat.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableLongStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Loc
import com.codebay.chat.core.QuotaBalanceDto
import com.codebay.chat.core.QuotaConstants
import com.codebay.chat.core.QuotaHelpers
import com.codebay.chat.core.QuotaLevel
import com.codebay.chat.core.QuotaProviderDto
import com.codebay.chat.core.QuotaSnapshotDto
import com.codebay.chat.core.QuotaSourceDto
import com.codebay.chat.core.QuotaTokenSummaryDto
import com.codebay.chat.core.QuotaWindowDto
import kotlinx.coroutines.delay
import java.time.Instant
import java.time.ZoneId
import java.time.format.DateTimeFormatter

private fun quotaTone(level: QuotaLevel, dark: Boolean): Color = when (level) {
    QuotaLevel.Normal -> if (dark) Color(0xFF6FBAB1) else Color(0xFF5FA8A0)
    QuotaLevel.Warning -> if (dark) Color(0xFFE6B066) else Color(0xFFE2A651)
    QuotaLevel.Critical -> if (dark) Color(0xFFEE8B83) else Color(0xFFE57A72)
}

private fun formatQuotaTime(epochSec: Long): String {
    if (epochSec <= 0L) return ""
    val formatter = DateTimeFormatter.ofPattern("HH:mm:ss")
    return Instant.ofEpochSecond(epochSec).atZone(ZoneId.systemDefault()).format(formatter)
}

@Composable
fun QuotaScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val quota = state.quota
    val actions = vm.quotaActions
    var nowSec by remember { mutableLongStateOf(System.currentTimeMillis() / 1000L) }
    val cooldownLeft = (quota.cooldownUntilSec - nowSec).coerceAtLeast(0L)

    LaunchedEffect(quota.cooldownUntilSec, quota.snapshot?.updatedAt) {
        while (true) {
            nowSec = System.currentTimeMillis() / 1000L
            delay(if (quota.cooldownUntilSec > nowSec) 1000L else 15_000L)
        }
    }

    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(palette.grouped)
            .testTag("screen-quota"),
    ) {
        // Header bar
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .background(palette.surface)
                .padding(horizontal = 10.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Box(
                modifier = Modifier
                    .size(38.dp)
                    .clip(CircleShape)
                    .testTag("quota-back")
                    .tap(onClick = actions::close),
                contentAlignment = Alignment.Center,
            ) {
                UiIcon("chevron-left", 21.dp, palette.text)
            }
            Column(Modifier.weight(1f).padding(horizontal = 4.dp)) {
                AppText(
                    Loc.t("订阅与额度", "Quota"),
                    size = 18.sp,
                    weight = FontWeight.Bold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                val snap = quota.snapshot
                val subtitle = when {
                    quota.refreshing -> Loc.t("正在刷新…", "Refreshing…")
                    snap != null && snap.updatedAt > 0L -> {
                        val t = formatQuotaTime(snap.updatedAt)
                        if (snap.cached) Loc.t("更新于 $t · 缓存", "Updated $t · Cached")
                        else Loc.t("更新于 $t", "Updated $t")
                    }
                    else -> QuotaHelpers.hostLabel(quota.selectedHost)
                }
                AppText(subtitle, size = 11.5.sp, color = palette.text3, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            Box(
                modifier = Modifier
                    .size(38.dp)
                    .clip(CircleShape)
                    .testTag("quota-add-source")
                    .tap(onClick = actions::openAddSource),
                contentAlignment = Alignment.Center,
            ) {
                UiIcon("plus", 20.dp, palette.primary)
            }
            Box(
                modifier = Modifier
                    .height(36.dp)
                    .clip(RoundedCornerShape(18.dp))
                    .background(if (cooldownLeft > 0L) palette.surface2 else palette.primarySoft)
                    .testTag("quota-refresh")
                    .tap(enabled = !quota.refreshing && cooldownLeft <= 0L) { actions.refresh(force = true) }
                    .padding(horizontal = 12.dp),
                contentAlignment = Alignment.Center,
            ) {
                if (quota.refreshing) {
                    CircularProgressIndicator(
                        modifier = Modifier.size(15.dp),
                        strokeWidth = 2.dp,
                        color = palette.primary,
                    )
                } else if (cooldownLeft > 0L) {
                    AppText("${cooldownLeft}s", size = 12.5.sp, color = palette.text3, weight = FontWeight.SemiBold)
                } else {
                    UiIcon("refresh", 17.dp, palette.primary)
                }
            }
        }
        HLine()

        // Host switcher tabs
        if (quota.hosts.size > 1) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(palette.surface)
                    .horizontalScroll(rememberScrollState())
                    .padding(horizontal = 14.dp, vertical = 9.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                quota.hosts.forEach { host ->
                    val selected = host == quota.selectedHost
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(16.dp))
                            .background(if (selected) palette.primary else palette.surface2)
                            .testTag("quota-host-${host.ifEmpty { "local" }}")
                            .tap { actions.selectHost(host) }
                            .padding(horizontal = 13.dp, vertical = 6.dp),
                    ) {
                        AppText(
                            QuotaHelpers.hostLabel(host),
                            size = 12.5.sp,
                            weight = FontWeight.SemiBold,
                            color = if (selected) palette.onPrimary else palette.text2,
                            maxLines = 1,
                        )
                    }
                }
            }
            HLine()
        }

        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 12.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            val snap = quota.snapshot
            if (quota.loading && snap == null) {
                Box(Modifier.fillMaxWidth().padding(vertical = 48.dp), contentAlignment = Alignment.Center) {
                    Column(horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(10.dp)) {
                        CircularProgressIndicator(modifier = Modifier.size(26.dp), strokeWidth = 2.5.dp, color = palette.primary)
                        AppText(Loc.t("正在读取额度…", "Loading quota…"), color = palette.text3, size = 13.sp)
                    }
                }
            } else if (snap == null) {
                QuotaErrorCard(
                    text = quota.error.ifEmpty { Loc.t("暂时没有可用额度数据", "No quota data available yet") },
                    onRetry = { actions.refresh(force = true) },
                )
            } else {
                if (snap.fetchError.isNotEmpty()) {
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(palette.warningSoft)
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        UiIcon("alert", 15.dp, palette.warning)
                        AppText(
                            Loc.t("实时拉取失败，当前展示缓存：${snap.fetchError}", "Live fetch failed; showing cache: ${snap.fetchError}"),
                            size = 12.sp,
                            color = palette.warning,
                            modifier = Modifier.weight(1f),
                        )
                    }
                }

                QuotaPeakCard(snap)

                val sorted = remember(snap.providers) { QuotaHelpers.sortedProviders(snap.providers) }
                if (sorted.isEmpty()) {
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(16.dp))
                            .background(palette.surface)
                            .border(Dp.Hairline, palette.line, RoundedCornerShape(16.dp))
                            .padding(24.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        AppText(
                            Loc.t("当前主机未检测到订阅或自定义来源", "No providers or custom sources found on this host"),
                            color = palette.text3,
                            size = 13.sp,
                        )
                    }
                } else {
                    sorted.forEach { provider ->
                        QuotaProviderCard(
                            provider = provider,
                            nowSec = nowSec,
                            expanded = provider.id in quota.expandedProviders,
                            selectedPeriod = quota.tokenPeriods[provider.id]
                                ?: QuotaHelpers.defaultTokenPeriod(provider.tokens),
                            onToggleExpand = { actions.toggleProviderExpanded(provider.id) },
                            onSelectPeriod = { period -> actions.selectTokenPeriod(provider.id, period) },
                        )
                    }
                }

                QuotaCustomSourcesSection(
                    sources = snap.sources,
                    onAdd = actions::openAddSource,
                    onEdit = actions::openEditSource,
                    onDelete = actions::askDeleteSource,
                )
            }
            Spacer(Modifier.height(16.dp))
        }
    }
}

@Composable
private fun QuotaPeakCard(snap: QuotaSnapshotDto) {
    val palette = LocalPalette.current
    val peakPair = remember(snap.providers, snap.peakPercent, snap.peakKnown) {
        if (snap.peakKnown) snap.peakPercent to true else QuotaHelpers.quotaPeak(snap.providers)
    }
    val pct = peakPair.first.coerceIn(0.0, 100.0)
    val known = peakPair.second
    val tone = if (known) quotaTone(QuotaHelpers.peakLevel(pct), palette.dark) else palette.text3
    val okCount = snap.providers.count { it.status == QuotaConstants.STATUS_OK }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(18.dp))
            .background(palette.surface)
            .border(Dp.Hairline, palette.line, RoundedCornerShape(18.dp))
            .padding(16.dp)
            .testTag("quota-peak-card"),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(10.dp)) {
            Box(
                modifier = Modifier
                    .size(36.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(tone.copy(alpha = if (palette.dark) 0.22f else 0.14f)),
                contentAlignment = Alignment.Center,
            ) {
                UiIcon("gauge", 19.dp, tone)
            }
            Column(Modifier.weight(1f)) {
                AppText(Loc.t("峰值用量", "Peak usage"), size = 13.sp, color = palette.text2)
                AppText(
                    if (known) QuotaHelpers.formatPercent(pct) else Loc.t("暂无可用数据", "No usage data"),
                    size = if (known) 24.sp else 16.sp,
                    weight = FontWeight.Bold,
                    color = if (known) tone else palette.text3,
                )
            }
            Column(horizontalAlignment = Alignment.End, verticalArrangement = Arrangement.spacedBy(3.dp)) {
                AppText(
                    Loc.t("$okCount / ${snap.providers.size} 正常", "$okCount / ${snap.providers.size} OK"),
                    size = 12.sp,
                    color = palette.text2,
                    weight = FontWeight.Medium,
                )
                if (snap.cached) {
                    AppText(Loc.t("缓存快照", "Cached snapshot"), size = 11.sp, color = palette.text3)
                }
            }
        }
        if (known) {
            QuotaProgressBar(percent = pct, tone = tone, pace = null, height = 8.dp)
        }
    }
}

@Composable
private fun QuotaProgressBar(percent: Double, tone: Color, pace: Double?, height: Dp = 7.dp) {
    val palette = LocalPalette.current
    val frac = (percent / 100.0).coerceIn(0.0, 1.0).toFloat()
    BoxWithConstraints(
        modifier = Modifier
            .fillMaxWidth()
            .height(height)
            .clip(RoundedCornerShape(height))
            .background(palette.surface2),
    ) {
        if (frac > 0f) {
            Box(
                modifier = Modifier
                    .fillMaxHeight()
                    .fillMaxWidth(frac)
                    .clip(RoundedCornerShape(height))
                    .background(tone),
            )
        }
        if (pace != null && pace in 0.0..1.0) {
            val markerX = maxWidth * pace.toFloat()
            Box(
                modifier = Modifier
                    .offset(x = (markerX - 1.dp).coerceAtLeast(0.dp))
                    .width(2.dp)
                    .fillMaxHeight()
                    .background(palette.text.copy(alpha = 0.55f)),
            )
        }
    }
}

@Composable
private fun QuotaProviderCard(
    provider: QuotaProviderDto,
    nowSec: Long,
    expanded: Boolean,
    selectedPeriod: String,
    onToggleExpand: () -> Unit,
    onSelectPeriod: (String) -> Unit,
) {
    val palette = LocalPalette.current
    val statusColor = when {
        provider.status == QuotaConstants.STATUS_OK && provider.stale -> palette.warning
        provider.status == QuotaConstants.STATUS_OK -> quotaTone(QuotaLevel.Normal, palette.dark)
        provider.status == QuotaConstants.STATUS_RATE_LIMITED -> palette.warning
        provider.status == QuotaConstants.STATUS_ERROR -> palette.red
        else -> palette.text3
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(16.dp))
            .background(palette.surface)
            .border(Dp.Hairline, palette.line, RoundedCornerShape(16.dp))
            .padding(14.dp)
            .testTag("quota-provider-${provider.id}"),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        // Card header
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Column(Modifier.weight(1f)) {
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    AppText(
                        provider.name.ifEmpty { provider.kind },
                        size = 15.5.sp,
                        weight = FontWeight.SemiBold,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    if (provider.plan.isNotEmpty()) {
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(6.dp))
                                .background(palette.primarySoft)
                                .padding(horizontal = 6.dp, vertical = 2.dp),
                        ) {
                            AppText(provider.plan, size = 10.5.sp, color = palette.primary, weight = FontWeight.SemiBold)
                        }
                    }
                }
                val subParts = listOfNotNull(
                    provider.subtitle.takeIf { it.isNotEmpty() },
                    provider.host.takeIf { it.isNotEmpty() }?.let { QuotaHelpers.hostLabel(it) },
                )
                if (subParts.isNotEmpty()) {
                    AppText(
                        subParts.joinToString(" · "),
                        size = 11.5.sp,
                        color = palette.text3,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(10.dp))
                    .background(statusColor.copy(alpha = if (palette.dark) 0.2f else 0.12f))
                    .padding(horizontal = 8.dp, vertical = 3.dp),
            ) {
                AppText(
                    QuotaHelpers.statusLabel(provider.status, provider.stale),
                    size = 11.sp,
                    color = statusColor,
                    weight = FontWeight.SemiBold,
                )
            }
        }

        // Balance block
        provider.balance?.let { balance ->
            QuotaBalanceBlock(balance)
        }

        // Windows grouped
        if (provider.windows.isNotEmpty()) {
            val isAgy = provider.kind == QuotaConstants.KIND_AGY
            val shouldCollapse = isAgy && provider.windows.size > QuotaConstants.AGY_COLLAPSED_LIMIT && !expanded
            val shown = if (shouldCollapse) provider.windows.take(QuotaConstants.AGY_COLLAPSED_LIMIT) else provider.windows
            val groups = QuotaHelpers.groupWindows(shown)
            Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
                groups.forEach { group ->
                    if (group.name.isNotEmpty()) {
                        AppText(group.name, size = 11.5.sp, weight = FontWeight.SemiBold, color = palette.text2)
                    }
                    if (group.allIdle && group.windows.size > 1) {
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(8.dp))
                                .background(palette.surface2)
                                .padding(horizontal = 10.dp, vertical = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            AppText(
                                Loc.t("${group.windows.size} 个窗口均未使用（0%）", "${group.windows.size} windows idle (0%)"),
                                size = 12.sp,
                                color = palette.text3,
                            )
                        }
                    } else {
                        group.windows.forEach { window ->
                            QuotaWindowRow(window, nowSec)
                        }
                    }
                }
                if (isAgy && provider.windows.size > QuotaConstants.AGY_COLLAPSED_LIMIT) {
                    val hidden = provider.windows.size - QuotaConstants.AGY_COLLAPSED_LIMIT
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(8.dp))
                            .background(palette.surface2)
                            .testTag("quota-toggle-${provider.id}")
                            .tap(onClick = onToggleExpand)
                            .padding(vertical = 7.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        AppText(
                            if (expanded) Loc.t("收起模型窗口", "Show fewer")
                            else Loc.t("展开其余 $hidden 项", "Show $hidden more"),
                            size = 12.sp,
                            color = palette.primary,
                            weight = FontWeight.SemiBold,
                        )
                    }
                }
            }
        }

        // Token summary
        if (provider.tokens.isNotEmpty()) {
            val activePeriod = if (provider.tokens.containsKey(selectedPeriod)) {
                selectedPeriod
            } else {
                QuotaHelpers.defaultTokenPeriod(provider.tokens)
            }
            provider.tokens[activePeriod]?.let { summary ->
                QuotaTokenBlock(
                    periods = listOf("today", "7d", "30d").filter { provider.tokens.containsKey(it) }
                        .ifEmpty { provider.tokens.keys.toList() },
                    activePeriod = activePeriod,
                    summary = summary,
                    onSelectPeriod = onSelectPeriod,
                )
            }
        }

        // Hints & errors
        if (provider.status == QuotaConstants.STATUS_NOT_CONFIGURED && provider.loginHint.isNotEmpty()) {
            AppText(provider.loginHint, size = 12.sp, color = palette.text3)
        } else if (provider.error.isNotEmpty()) {
            AppText(provider.error, size = 12.sp, color = if (provider.status == QuotaConstants.STATUS_ERROR) palette.red else palette.warning)
        }
    }
}

@Composable
private fun QuotaBalanceBlock(balance: QuotaBalanceDto) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(palette.surface2)
            .padding(10.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceBetween, modifier = Modifier.fillMaxWidth()) {
            AppText(Loc.t("账户余额", "Balance"), size = 12.sp, color = palette.text2)
            val text = if (balance.unlimited) {
                Loc.t("不限额度", "Unlimited")
            } else {
                QuotaHelpers.formatCurrency(balance.remaining, balance.currency)
            }
            AppText(text, size = 15.sp, weight = FontWeight.Bold, color = palette.text)
        }
        if (!balance.unlimited && balance.total > 0.0) {
            val pct = (balance.used / balance.total * 100.0).coerceIn(0.0, 100.0)
            QuotaProgressBar(pct, quotaTone(QuotaHelpers.peakLevel(pct), palette.dark), pace = null)
            AppText(
                Loc.t(
                    "已用 ${QuotaHelpers.formatCurrency(balance.used, balance.currency)} / 总额 ${QuotaHelpers.formatCurrency(balance.total, balance.currency)}",
                    "Used ${QuotaHelpers.formatCurrency(balance.used, balance.currency)} / ${QuotaHelpers.formatCurrency(balance.total, balance.currency)}",
                ),
                size = 11.5.sp,
                color = palette.text3,
            )
        }
        val meta = buildList {
            if (balance.requestCount > 0L) add(Loc.t("${balance.requestCount} 次请求", "${balance.requestCount} requests"))
            if (balance.group.isNotEmpty()) add(balance.group)
        }
        if (meta.isNotEmpty()) {
            AppText(meta.joinToString(" · "), size = 11.sp, color = palette.text3)
        }
    }
}

@Composable
private fun QuotaWindowRow(window: QuotaWindowDto, nowSec: Long) {
    val palette = LocalPalette.current
    val pct = window.usedPercent.coerceIn(0.0, 100.0)
    val tone = quotaTone(QuotaHelpers.peakLevel(pct), palette.dark)
    val pace = QuotaHelpers.windowPace(window.label, window.resetAt, nowSec)
    val resetText = QuotaHelpers.formatReset(window.resetAt, nowSec)

    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Row(modifier = Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
            AppText(
                QuotaHelpers.windowLabel(window.label),
                size = 12.5.sp,
                color = palette.text,
                modifier = Modifier.weight(1f),
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            AppText(QuotaHelpers.formatPercent(pct), size = 12.5.sp, weight = FontWeight.SemiBold, color = tone)
        }
        QuotaProgressBar(percent = pct, tone = tone, pace = pace)
        if (resetText.isNotEmpty() || window.detail.isNotEmpty()) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                if (resetText.isNotEmpty()) {
                    UiIcon("clock", 11.dp, palette.text3)
                    AppText(resetText, size = 11.sp, color = palette.text3)
                }
                if (window.detail.isNotEmpty()) {
                    AppText(window.detail, size = 11.sp, color = palette.text3, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
            }
        }
    }
}

@Composable
private fun QuotaTokenBlock(
    periods: List<String>,
    activePeriod: String,
    summary: QuotaTokenSummaryDto,
    onSelectPeriod: (String) -> Unit,
) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(palette.surface2)
            .padding(10.dp),
        verticalArrangement = Arrangement.spacedBy(7.dp),
    ) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceBetween, modifier = Modifier.fillMaxWidth()) {
            AppText(Loc.t("Token 用量", "Token usage"), size = 12.sp, color = palette.text2, weight = FontWeight.Medium)
            Row(horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                periods.forEach { period ->
                    val selected = period == activePeriod
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .background(if (selected) palette.primary else palette.surface)
                            .tap { onSelectPeriod(period) }
                            .padding(horizontal = 8.dp, vertical = 3.dp),
                    ) {
                        AppText(
                            QuotaHelpers.tokenPeriodLabel(period),
                            size = 11.sp,
                            color = if (selected) palette.onPrimary else palette.text2,
                            weight = FontWeight.SemiBold,
                        )
                    }
                }
            }
        }
        Row(modifier = Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
            TokenStatItem(Loc.t("输入", "In"), QuotaHelpers.formatTokens(summary.inputTokens))
            TokenStatItem(Loc.t("输出", "Out"), QuotaHelpers.formatTokens(summary.outputTokens))
            TokenStatItem(Loc.t("缓存", "Cache"), QuotaHelpers.formatTokens(summary.cacheReadTokens))
            TokenStatItem(Loc.t("费用", "Cost"), QuotaHelpers.formatCurrency(summary.totalCostUsd, "$"))
        }
        if (summary.topModels.isNotEmpty()) {
            val topText = summary.topModels.take(3).joinToString(" · ") {
                "${it.model} (${QuotaHelpers.formatTokens(it.tokens)})"
            }
            AppText(topText, size = 11.sp, color = palette.text3, maxLines = 2, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun TokenStatItem(label: String, value: String) {
    val palette = LocalPalette.current
    Column(horizontalAlignment = Alignment.Start) {
        AppText(label, size = 10.5.sp, color = palette.text3)
        AppText(value, size = 12.5.sp, weight = FontWeight.SemiBold, color = palette.text)
    }
}

@Composable
private fun QuotaCustomSourcesSection(
    sources: List<QuotaSourceDto>,
    onAdd: () -> Unit,
    onEdit: (QuotaSourceDto) -> Unit,
    onDelete: (QuotaSourceDto) -> Unit,
) {
    val palette = LocalPalette.current
    Column(verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 4.dp, vertical = 2.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            AppText(Loc.t("自定义额度来源", "Custom sources"), size = 12.5.sp, weight = FontWeight.SemiBold, color = palette.text2)
            AppText(
                Loc.t("+ 添加", "+ Add"),
                size = 12.5.sp,
                weight = FontWeight.SemiBold,
                color = palette.primary,
                modifier = Modifier.tap(onClick = onAdd),
            )
        }
        if (sources.isEmpty()) {
            Box(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .background(palette.surface)
                    .border(Dp.Hairline, palette.line, RoundedCornerShape(14.dp))
                    .padding(14.dp),
            ) {
                AppText(
                    Loc.t("尚未配置自定义 New API / API Key 来源", "No custom New API / API Key sources configured"),
                    size = 12.5.sp,
                    color = palette.text3,
                )
            }
        } else {
            ListCard {
                sources.forEachIndexed { idx, src ->
                    if (idx > 0) HLine(modifier = Modifier.padding(start = 14.dp))
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .padding(horizontal = 14.dp, vertical = 12.dp)
                            .testTag("quota-source-${src.id}"),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        Column(Modifier.weight(1f)) {
                            AppText(src.name, size = 14.sp, weight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            AppText(
                                "${QuotaHelpers.protocolLabel(src.protocol)} · ${src.baseUrl}",
                                size = 11.5.sp,
                                color = palette.text3,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                            )
                            val tags = buildList {
                                if (src.remoteHost.isNotEmpty()) add(src.remoteHost)
                                add(if (src.hasSecret) Loc.t("密钥已保存", "Secret saved") else Loc.t("未设密钥", "No secret"))
                            }
                            AppText(tags.joinToString(" · "), size = 11.sp, color = palette.text3)
                        }
                        Box(
                            modifier = Modifier
                                .size(34.dp)
                                .clip(CircleShape)
                                .background(palette.surface2)
                                .testTag("quota-source-edit-${src.id}")
                                .tap { onEdit(src) },
                            contentAlignment = Alignment.Center,
                        ) {
                            UiIcon("edit", 15.dp, palette.text2)
                        }
                        Box(
                            modifier = Modifier
                                .size(34.dp)
                                .clip(CircleShape)
                                .background(palette.redSoft)
                                .testTag("quota-source-delete-${src.id}")
                                .tap { onDelete(src) },
                            contentAlignment = Alignment.Center,
                        ) {
                            UiIcon("trash", 15.dp, palette.red)
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun QuotaErrorCard(text: String, onRetry: () -> Unit) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(16.dp))
            .background(palette.surface)
            .border(Dp.Hairline, palette.line, RoundedCornerShape(16.dp))
            .padding(20.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        UiIcon("alert", 26.dp, palette.warning)
        AppText(text, size = 13.sp, color = palette.text2)
        Box(
            modifier = Modifier
                .clip(RoundedCornerShape(10.dp))
                .background(palette.primary)
                .tap(onClick = onRetry)
                .padding(horizontal = 18.dp, vertical = 9.dp),
        ) {
            AppText(Loc.t("重试", "Retry"), size = 13.5.sp, weight = FontWeight.SemiBold, color = palette.onPrimary)
        }
    }
}
