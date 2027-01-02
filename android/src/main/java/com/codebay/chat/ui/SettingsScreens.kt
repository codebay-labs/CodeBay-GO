package com.codebay.chat.ui

import android.content.Context
import android.content.Intent
import android.net.Uri
import android.provider.Settings
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.codebay.chat.BuildConfig
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Loc
import com.codebay.chat.core.RuntimeHelpers
import com.codebay.chat.core.QuotaHelpers
import com.codebay.chat.core.RoutePreference
import com.codebay.chat.core.Screen
import com.codebay.chat.core.ThemeMode
import com.codebay.chat.core.UpdateProxy
import com.codebay.chat.core.Variant
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId

private fun themeModeLabel(mode: ThemeMode): String = when (mode) {
    ThemeMode.System -> Loc.t("跟随系统", "System")
    ThemeMode.Light -> Loc.t("浅色", "Light")
    ThemeMode.Dark -> Loc.t("深色", "Dark")
}

private fun routePreferenceLabel(pref: RoutePreference): String = when (pref) {
    RoutePreference.Auto -> Loc.t("自动", "Auto")
    RoutePreference.Tailscale -> "Tailscale"
    RoutePreference.Relay -> Loc.t("中继", "Relay")
    RoutePreference.Lan -> Loc.t("局域网", "LAN")
}

private fun routePreferenceHint(pref: RoutePreference): String = when (pref) {
    RoutePreference.Auto -> Loc.t("优先使用局域网，也可自动回退", "Prefer LAN and fall back automatically")
    RoutePreference.Tailscale -> Loc.t("使用 Tailscale 线路", "Use the Tailscale route")
    RoutePreference.Relay -> Loc.t("使用中继线路", "Use the relay route")
    RoutePreference.Lan -> Loc.t("使用局域网线路", "Use the LAN route")
}

private fun formatLastChecked(epochMs: Long): String {
    if (epochMs <= 0L) return ""
    val zone = ZoneId.systemDefault()
    val time = Instant.ofEpochMilli(epochMs).atZone(zone)
    val clock = "%02d:%02d".format(time.hour, time.minute)
    return when (time.toLocalDate()) {
        LocalDate.now(zone) -> Loc.t("今天 $clock", "Today $clock")
        LocalDate.now(zone).minusDays(1) -> Loc.t("昨天 $clock", "Yesterday $clock")
        else -> "${time.monthValue}/${time.dayOfMonth} $clock"
    }
}

@Composable
private fun ConnectionSummaryCard(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val offline = state.variant == Variant.Offline
    val syncText = if (state.backgroundSyncEnabled) {
        Loc.t("后台同步已开启", "Background sync on")
    } else {
        Loc.t("后台同步已关闭", "Background sync off")
    }
    val summary = "${routeName(state.route, state.computer)} · $syncText"
    val avatarBrush = Brush.linearGradient(listOf(palette.primarySoft, palette.primary))
    Box(
        Modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp, vertical = 6.dp)
            .clip(RoundedCornerShape(20.dp))
            .background(palette.surface)
            .border(Dp.Hairline, palette.hairline, RoundedCornerShape(20.dp))
            .testTag("me-connection-summary")
            .tap { vm.openConnectionSettings() }
            .padding(horizontal = 14.dp, vertical = 14.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Box(
                Modifier.size(46.dp).clip(CircleShape).background(avatarBrush),
                contentAlignment = Alignment.Center,
            ) {
                UiIcon("system", 23.dp, palette.onPrimary, strokeWidth = 1.8f)
            }
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                AppText(
                    Loc.t("工作电脑", "Work computer"),
                    color = palette.text,
                    size = 17.sp,
                    weight = FontWeight.SemiBold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                AppText(
                    summary,
                    color = palette.text2,
                    size = 12.5.sp,
                    lineHeight = 17.sp,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                if (state.computer.isNotBlank()) {
                    AppText(
                        state.computer,
                        color = palette.text3,
                        size = 11.5.sp,
                        fontFamily = FontFamily.Monospace,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            }
            AppText(
                if (offline) Loc.t("离线", "Offline") else Loc.t("已连接", "Connected"),
                color = if (offline) palette.warning else palette.green,
                size = 13.5.sp,
                weight = FontWeight.SemiBold,
                maxLines = 1,
            )
        }
    }
}

@Composable
fun MeScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    var showApprovals by remember { mutableStateOf(false) }
    BackHandler(enabled = showApprovals) { showApprovals = false }
    var showAppearance by remember { mutableStateOf(false) }
    BackHandler(enabled = showAppearance) { showAppearance = false }
    val update = state.update
    Column(Modifier.fillMaxSize().testTag("screen-me")) {
        if (state.variant == Variant.Offline) {
            ChatBanner(Variant.Offline, state.pageError, vm::retryConnection, vm::openConnect)
        }
        Row(Modifier.fillMaxWidth().heightIn(min = 70.dp).padding(horizontal = 17.dp), verticalAlignment = Alignment.CenterVertically) {
            AppText(Loc.t("我的", "Me"), size = 27.sp, weight = FontWeight.Bold, letterSpacing = (-1).sp, modifier = Modifier.weight(1f))
            GlassNavButton("gear", vm::openSettings, filled = true, contentDescription = Loc.t("设置", "Settings"), modifier = Modifier.testTag("me-open-settings"))
        }
        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(bottom = 12.dp),
        ) {
            Column(Modifier.fillMaxWidth().padding(top = 22.dp, bottom = 24.dp), horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.spacedBy(7.dp)) {
                Avatar("self", "self", 84.dp, state)
                AppText(Loc.t("我的工作区", "My workspace"), size = 22.sp, weight = FontWeight.Bold)
                if (state.computer.isNotBlank()) AppText(state.computer, size = 13.sp, color = palette.text2)
            }
            ListCard {
                IosRow(title = Loc.t("连接与配对", "Connection & pairing"), subtitle = "${state.computer.ifBlank { routeName(state.route, state.computer) }} · ${if (state.variant == Variant.Offline) Loc.t("离线", "Offline") else Loc.t("在线", "Online")}", modifier = Modifier.testTag("me-open-connection"), onClick = vm::openConnectionSettings, titleWeight = FontWeight.Bold)
                HLine()
                val pending = RuntimeHelpers.totalPending(state)
                IosRow(title = Loc.t("工具与审批", "Tools & approvals"), subtitle = Loc.t("查看待执行申请", "Review pending requests"), value = if (pending > 0) Loc.t("$pending 待处理", "$pending pending") else "", titleWeight = FontWeight.Bold, onClick = { showApprovals = true })
                HLine()
                val snap = state.quota.snapshot
                val summary = if (snap?.peakKnown == true) Loc.t("本机 · 峰值 ${QuotaHelpers.formatPercent(snap.peakPercent)}", "Local · Peak ${QuotaHelpers.formatPercent(snap.peakPercent)}") else Loc.t("查看额度", "View quota")
                IosRow(title = Loc.t("订阅与额度", "Quota"), subtitle = summary, modifier = Modifier.testTag("me-open-quota"), titleWeight = FontWeight.Bold, onClick = { vm.quotaActions.open(Screen.Me) })
            }
            SectionLabel(Loc.t("设置", "Settings"))
            ListCard {
                IosRow(title = Loc.t("外观", "Appearance"), value = themeModeLabel(state.themeMode), modifier = Modifier.testTag("me-open-appearance"), onClick = { showAppearance = true })
                HLine()
                val hasUpdate = update.info != null
                IosRow(title = Loc.t("关于与更新", "About & updates"), value = if (hasUpdate) Loc.t("有新版本", "Update available") else BuildConfig.VERSION_NAME, valueColor = if (hasUpdate) palette.primary else palette.text3, modifier = Modifier.testTag("me-open-about"), onClick = vm::openAboutUpdate)
            }
            IosFootnote(Loc.t("消息、话题和私聊与已配对的电脑同步。", "Chats, topics and DMs sync with your paired computer."))
        }
    }
    if (showApprovals) NightApprovalCenter(state, vm) { showApprovals = false }
    if (showAppearance) {
        IosSheet(
            title = Loc.t("外观", "Appearance"),
            onDismiss = { showAppearance = false },
        ) {
            Column(
                modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                ThemePicker(state.themeMode, vm::setThemeMode)
                IosFootnote(Loc.t("跟随系统会随设备的深浅色外观自动切换。", "System follows your device appearance."))
            }
        }
    }
}

/** Real application preferences; only settings backed by the native app are exposed. */
@Composable
fun AppSettingsScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    var themeOpen by remember { mutableStateOf(false) }
    BackHandler(enabled = themeOpen) { themeOpen = false }
    Column(Modifier.fillMaxSize().background(palette.bg).testTag("screen-app-settings")) {
        IosSettingsBar(Loc.t("设置", "Settings"), vm::goBack)
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(bottom = 24.dp)) {
            SectionLabel(Loc.t("消息与同步", "Messaging & sync"))
            ListCard {
                IosRow(title = Loc.t("后台保持同步", "Background sync"), subtitle = Loc.t("切换应用时继续同步会话", "Keep chats synced in background"), titleWeight = FontWeight.Bold, showChevron = false, trailing = { IosSwitch(checked = state.backgroundSyncEnabled, onCheckedChange = vm::setBackgroundSyncEnabled, modifier = Modifier.testTag("settings-background-sync")) })
                HLine()
                IosRow(
                    title = Loc.t("默认展开执行过程", "Expand execution details by default"),
                    subtitle = Loc.t("关闭后仅显示助手回复；仍可逐条查看执行记录", "When off, show assistant replies; individual logs remain accessible"),
                    titleWeight = FontWeight.Bold,
                    showChevron = false,
                    trailing = {
                        IosSwitch(checked = state.showExecutionDetails, onCheckedChange = vm::setShowExecutionDetails, modifier = Modifier.testTag("settings-execution-details"))
                    },
                )
                HLine()
                IosRow(title = Loc.t("连接与配对", "Connection & pairing"), subtitle = state.computer.ifBlank { routeName(state.route, state.computer) }, titleWeight = FontWeight.Bold, onClick = vm::openConnectionSettings)
            }
            SectionLabel(Loc.t("外观", "Appearance"))
            ListCard {
                IosRow(title = Loc.t("主题模式", "Theme mode"), subtitle = themeModeLabel(state.themeMode), titleWeight = FontWeight.Bold, modifier = Modifier.testTag("settings-theme"), onClick = { themeOpen = true })
            }
            if (themeOpen) {
                Column(Modifier.fillMaxWidth().padding(horizontal = 17.dp, vertical = 10.dp)) {
                    ThemePicker(state.themeMode, vm::setThemeMode)
                    IosFootnote(Loc.t("跟随系统会随设备外观自动切换。", "System follows device appearance."))
                }
            }
            Spacer(Modifier.height(12.dp))
            ListCard {
                IosRow(title = Loc.t("关于与更新", "About & updates"), subtitle = "v${BuildConfig.VERSION_NAME}", value = if (state.update.info != null) Loc.t("新版本", "Update") else "", titleWeight = FontWeight.Bold, onClick = vm::openAboutUpdate)
            }
            IosFootnote(Loc.t("Agent 的模型与审批权限由已连接的电脑管理。", "Agent models and approval permissions are managed by the paired computer."))
        }
    }
}

@Composable
fun ConnectionSettingsScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    var showRouteSheet by remember { mutableStateOf(false) }
    BackHandler(enabled = showRouteSheet) { showRouteSheet = false }
    val offline = state.variant == Variant.Offline
    Column(
        Modifier
            .fillMaxSize()
            .background(palette.grouped)
            .testTag("screen-connection-settings"),
    ) {
        IosSettingsBar(Loc.t("连接与配对", "Connection & pairing"), vm::goBack)
        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(top = 12.dp, bottom = 28.dp),
        ) {
            ListCard {
                Column(Modifier.fillMaxWidth().padding(17.dp), verticalArrangement = Arrangement.spacedBy(18.dp)) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                        Box(Modifier.size(9.dp).clip(CircleShape).background(if (offline) palette.warning else palette.green))
                        AppText(if (offline) Loc.t("离线", "Offline") else Loc.t("已连接", "Connected"), color = if (offline) palette.warning else palette.green, size = 12.sp)
                    }
                    AppText(state.computer.ifBlank { Loc.t("工作电脑", "Work computer") }, size = 22.sp, weight = FontWeight.Bold)
                    AppText("${Loc.t("当前线路", "Current route")}    ${routeName(state.route, state.computer)}", size = 14.sp, color = palette.text)
                }
            }
            Spacer(Modifier.height(12.dp))
            ListCard {
                if (state.route.reason.isNotBlank()) {
                    HLine(modifier = Modifier.padding(start = 16.dp))
                    Column(
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 10.dp),
                        verticalArrangement = Arrangement.spacedBy(3.dp),
                    ) {
                        AppText(
                            Loc.t("线路说明", "Route note"),
                            color = palette.text2,
                            size = 12.5.sp,
                            weight = FontWeight.Medium,
                        )
                        AppText(
                            routeReasonLabel(state.route.reason),
                            color = palette.text3,
                            size = 12.sp,
                            lineHeight = 17.sp,
                        )
                    }
                }
                if (state.route.meshSize > 0) {
                    val count = state.route.meshSize
                    val online = state.route.online
                    val copies = state.route.copies
                    AppText(
                        if (offline || copies == 0) Loc.t("设备与同步 · 已配对 $count 个节点", "Sync · $count paired nodes")
                        else Loc.t("设备与同步 · $online 台在线，$copies 份完整历史副本", "Sync · $online online, $copies full-history copies"),
                        modifier = Modifier.padding(16.dp), size = 14.sp, color = palette.text,
                    )
                    if (state.route.historySince > 0) {
                        AppText(
                            Loc.t("当前节点仅保留近期历史；更早消息请连接完整历史节点。", "This node stores recent history. Connect to a full-history node for older messages."),
                            modifier = Modifier.padding(horizontal = 16.dp), size = 12.sp, color = palette.text3,
                        )
                    }
                } else IosRow(
                    title = Loc.t("线路偏好", "Route preference"),
                    subtitle = routePreferenceLabel(state.routePreference),
                    titleWeight = FontWeight.Bold,
                    modifier = Modifier.testTag("connection-route-pref"),
                    onClick = { showRouteSheet = true },
                )
                HLine(modifier = Modifier.padding(start = 16.dp))
                Row(
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 11.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                        AppText(
                            Loc.t("后台保持同步", "Background sync"),
                            color = palette.text,
                            size = 15.sp,
                            weight = FontWeight.Medium,
                        )
                        AppText(
                            Loc.t(
                                "切到其他应用时继续同步运行中的会话，切回即看最新结果",
                                "Keep active chats synced in the background for instant resume",
                            ),
                            color = palette.text3,
                            size = 12.sp,
                            lineHeight = 17.sp,
                        )
                    }
                    IosSwitch(
                        checked = state.backgroundSyncEnabled,
                        onCheckedChange = vm::setBackgroundSyncEnabled,
                        modifier = Modifier.testTag("me-background-sync-toggle"),
                    )
                }
            }
            IosFootnote(Loc.t("自动模式优先使用局域网，也可手动选择线路。", "Auto prefers LAN, and you can pick a route manually."))
            SectionLabel(Loc.t("配对管理", "Pairing"))
            ListCard {
                IosRow(
                    title = Loc.t("粘贴配对链接", "Paste pairing link"),
                    modifier = Modifier.testTag("connection-paste-link"),
                    onClick = vm::openManualRelay,
                )
                HLine(modifier = Modifier.padding(start = 16.dp))
                IosRow(
                    title = Loc.t("重新配对", "Pair again"),
                    subtitle = Loc.t("扫码、粘贴链接或局域网连接", "Scan, paste a link or connect over LAN"),
                    titleWeight = FontWeight.Bold,
                    modifier = Modifier.testTag("connection-repair"),
                    onClick = { vm.openConfirm(true) },
                )
            }
            IosFootnote(Loc.t("配对凭据已加密保存在系统密钥库中。", "Pairing credentials are encrypted in the system keystore."))
            Spacer(Modifier.height(12.dp))
            Box(Modifier.fillMaxWidth().padding(horizontal = 17.dp).heightIn(min = 46.dp).clip(CircleShape).background(palette.redSoft).testTag("connection-unpair").tap { vm.openConfirm(false) }, contentAlignment = Alignment.Center) {
                AppText(Loc.t("取消配对", "Unpair"), color = palette.red, weight = FontWeight.Bold, size = 15.sp)
            }
            IosFootnote(Loc.t("取消后，需要重新配对才能继续同步。", "After unpairing, pair again to resume syncing."))
        }
    }
    if (showRouteSheet) {
        IosSheet(
            title = Loc.t("线路偏好", "Route preference"),
            onDismiss = { showRouteSheet = false },
        ) {
            Column(Modifier.fillMaxWidth()) {
                RoutePreference.entries.forEachIndexed { index, pref ->
                    if (index > 0) HLine(modifier = Modifier.padding(start = 16.dp))
                    IosRow(
                        title = routePreferenceLabel(pref),
                        subtitle = routePreferenceHint(pref),
                        selected = state.routePreference == pref,
                        showChevron = false,
                        modifier = Modifier.testTag("route-pref-${pref.wire}"),
                        onClick = {
                            vm.setRoutePreference(pref)
                            showRouteSheet = false
                        },
                    )
                }
            }
        }
    }
}

internal fun startUpdateInstall(context: Context, vm: ChatViewModel, update: com.codebay.chat.core.UpdateUiState) {
    val path = update.verifiedPath
    if (path.isEmpty()) return
    if (!context.packageManager.canRequestPackageInstalls()) {
        vm.setUpdateInstalling(true)
        val started = runCatching {
            context.startActivity(
                Intent(
                    Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES,
                    Uri.parse("package:${context.packageName}"),
                ),
            )
        }.isSuccess
        if (!started) vm.reportUpdateInstallFailed()
    } else if (installUpdateApk(context, path)) {
        vm.setUpdateInstalling(false)
    } else {
        vm.reportUpdateInstallFailed()
    }
}

@Composable
internal fun UpdateInstallEffect(vm: ChatViewModel, update: com.codebay.chat.core.UpdateUiState) {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    DisposableEffect(lifecycleOwner, update.installing, update.verifiedPath) {
        var launched = false
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_RESUME && update.installing &&
                update.verifiedPath.isNotEmpty() && !launched
            ) {
                if (context.packageManager.canRequestPackageInstalls()) {
                    launched = true
                    startUpdateInstall(context, vm, update)
                }
            }
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        onDispose { lifecycleOwner.lifecycle.removeObserver(observer) }
    }
}

@Composable
fun AboutUpdateScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val context = LocalContext.current
    val update = state.update
    val info = update.info
    val error = updateErrorMessage(update.errorKind, update.errorDetail)
    val lastLine = if (update.lastCheckedAt > 0L) {
        Loc.t(
            "上次检查 · ${formatLastChecked(update.lastCheckedAt)}",
            "Last checked · ${formatLastChecked(update.lastCheckedAt)}",
        )
    } else {
        Loc.t("尚未检查更新", "Not checked yet")
    }
    val heroTitle: String
    val heroSubtitle: String
    when {
        info != null -> {
            heroTitle = Loc.t("发现新版本", "Update available")
            heroSubtitle = Loc.t(
                "当前版本 ${BuildConfig.VERSION_NAME}  →  新版本 ${info.version}",
                "Current ${BuildConfig.VERSION_NAME}  →  New ${info.version}",
            ) + "\n" + lastLine
        }
        update.checking -> {
            heroTitle = Loc.t("正在检查更新…", "Checking for updates…")
            heroSubtitle = Loc.t(
                "当前版本 ${BuildConfig.VERSION_NAME}",
                "Current version ${BuildConfig.VERSION_NAME}",
            ) + "\n" + lastLine
        }
        else -> {
            heroTitle = Loc.t("当前版本 ${BuildConfig.VERSION_NAME}", "Current version ${BuildConfig.VERSION_NAME}")
            heroSubtitle = lastLine
        }
    }
    Column(
        Modifier
            .fillMaxSize()
            .background(palette.grouped)
            .testTag("screen-about-update"),
    ) {
        IosSettingsBar(Loc.t("关于与更新", "About & updates"), vm::goBack)
        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(bottom = 28.dp),
        ) {
            IosHero(
                icon = "info",
                title = heroTitle,
                subtitle = heroSubtitle,
                modifier = Modifier.testTag("update-hero"),
            )
            ListCard {
                IosInfoRow(
                    Loc.t("更新渠道", "Release channel"),
                    Loc.t("稳定版", "Stable"),
                    valueColor = palette.text2,
                )
                HLine(modifier = Modifier.padding(start = 16.dp))
                IosRow(
                    title = Loc.t("更新下载代理", "Download proxy"),
                    value = UpdateProxy.label(state.updateProxy.source, state.updateProxy.customProxy),
                    modifier = Modifier.testTag("update-proxy-row"),
                    onClick = vm::openUpdateProxy,
                )
                if (update.downloading) {
                    HLine(modifier = Modifier.padding(start = 16.dp))
                    val percent = if (update.progress >= 0f) {
                        "${(update.progress * 100f).toInt().coerceIn(0, 100)}%"
                    } else {
                        Loc.t("准备中…", "Preparing…")
                    }
                    Column(
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
                        verticalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        AppText(
                            Loc.t("正在下载 $percent", "Downloading $percent"),
                            color = palette.text2,
                            size = 13.sp,
                        )
                        Box(
                            Modifier.fillMaxWidth().height(5.dp).clip(CircleShape).background(palette.surface2),
                        ) {
                            if (update.progress > 0f) {
                                Box(
                                    Modifier
                                        .fillMaxWidth(update.progress.coerceIn(0f, 1f))
                                        .height(5.dp)
                                        .clip(CircleShape)
                                        .background(palette.primary),
                                )
                            }
                        }
                    }
                }
                if (error.isNotBlank()) {
                    HLine(modifier = Modifier.padding(start = 16.dp))
                    AppText(
                        error,
                        color = palette.red,
                        size = 12.5.sp,
                        lineHeight = 18.sp,
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
                    )
                }
                if (update.installing) {
                    HLine(modifier = Modifier.padding(start = 16.dp))
                    AppText(
                        Loc.t("等待系统安装确认…", "Waiting for system install confirmation…"),
                        color = palette.text3,
                        size = 12.5.sp,
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
                    )
                }
            }
            Column(
                modifier = Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 14.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                when {
                    update.downloading -> {
                        IosActionButton(
                            Loc.t("取消下载", "Cancel download"),
                            vm::cancelUpdate,
                            modifier = Modifier.testTag("update-cancel-download"),
                            secondary = true,
                        )
                    }
                    update.ready -> {
                        IosActionButton(
                            when {
                                error.isNotBlank() -> Loc.t("重试安装", "Retry install")
                                update.installing -> Loc.t("继续安装", "Continue install")
                                else -> Loc.t("安装更新", "Install update")
                            },
                            { startUpdateInstall(context, vm, update) },
                            modifier = Modifier.testTag("update-primary"),
                        )
                    }
                    info != null -> {
                        IosActionButton(
                            if (update.errorKind.isNotEmpty()) Loc.t("重试下载", "Retry download")
                            else Loc.t("下载更新", "Download update"),
                            vm::downloadUpdate,
                            modifier = Modifier.testTag("update-primary"),
                            enabled = !update.checking,
                        )
                    }
                    else -> {
                        IosActionButton(
                            when {
                                update.checking -> Loc.t("检查中…", "Checking…")
                                update.errorKind.isNotEmpty() -> Loc.t("重试检查", "Retry check")
                                else -> Loc.t("检查更新", "Check for updates")
                            },
                            { vm.checkUpdate(true) },
                            modifier = Modifier.testTag("update-primary"),
                            enabled = !update.checking,
                        )
                    }
                }
                if (!update.downloading && (info != null || update.ready)) {
                    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                        AppText(
                            when {
                                update.checking -> Loc.t("检查中…", "Checking…")
                                update.errorKind.isNotEmpty() -> Loc.t("重试检查", "Retry check")
                                else -> Loc.t("检查更新", "Check for updates")
                            },
                            color = if (update.checking) palette.text3 else palette.primary,
                            size = 14.sp,
                            weight = FontWeight.Medium,
                            textAlign = TextAlign.Center,
                            modifier = Modifier
                                .testTag("update-check-manual")
                                .tap(enabled = !update.checking) { vm.checkUpdate(true) }
                                .padding(horizontal = 14.dp, vertical = 8.dp),
                        )
                    }
                }
            }
            IosFootnote(Loc.t("应用会自动检查稳定版更新。", "The app checks for stable updates automatically."))
            if (info != null && info.notes.isNotBlank()) {
                SectionLabel(Loc.t("本次更新", "What's new"))
                ListCard {
                    AppText(
                        info.notes.trim(),
                        color = palette.text,
                        size = 14.sp,
                        lineHeight = 21.sp,
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 13.dp),
                    )
                }
            }
        }
    }
}
