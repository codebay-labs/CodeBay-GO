package com.codebay.chat.ui

import android.Manifest
import android.content.Intent
import android.content.pm.PackageManager
import android.net.Uri
import android.provider.Settings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.ContextCompat
import com.codebay.chat.BuildConfig
import com.codebay.chat.R
import com.codebay.chat.core.ChatFormat
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Conversation
import com.codebay.chat.core.GroupDto
import com.codebay.chat.core.GroupTab
import com.codebay.chat.core.HomeFilter
import com.codebay.chat.core.Loc
import com.codebay.chat.core.MemberView
import com.codebay.chat.core.Overlay
import com.codebay.chat.core.Screen
import com.codebay.chat.core.ThemeMode
import com.codebay.chat.core.TopicView
import com.codebay.chat.core.Variant

@Composable
private fun InsetDivider(start: androidx.compose.ui.unit.Dp = 0.dp, end: androidx.compose.ui.unit.Dp = 0.dp) {
    Box(Modifier.fillMaxWidth().padding(start = start, end = end)) {
        HLine()
    }
}

@Composable
fun ConnectScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val compact = LocalConfiguration.current.screenHeightDp < 510
    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(palette.bg)
            .testTag("screen-connect")
            .padding(start = 24.dp, end = 24.dp, bottom = 30.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .padding(top = if (compact) 24.dp else 4.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.Center,
        ) {
            Image(
                painter = painterResource(R.drawable.brand),
                contentDescription = null,
                modifier = Modifier.size(86.dp),
            )
            AppText(
                "CodeBay",
                size = 28.sp,
                weight = FontWeight.Bold,
                letterSpacing = (-0.5f).sp,
                modifier = Modifier.padding(top = 24.dp),
            )
            AppText(
                Loc.t("群聊、话题与私聊，", "Groups, topics and chats") + "\n" + Loc.t("随身在线。", "on the go."),
                color = palette.text2,
                size = 15.5.sp,
                lineHeight = 24.sp,
                textAlign = TextAlign.Center,
                modifier = Modifier.padding(top = 10.dp),
            )
            if (!compact) {
                AppText(
                    if (state.pairedBefore) {
                        Loc.t("上次配对已失效，请在电脑端打开手机配对并重新扫码。", "Previous pairing expired. Open pairing on your computer and scan again.")
                    } else {
                        Loc.t("当前未配对。请在电脑端打开手机配对并扫码。", "Not paired. Open pairing on your computer and scan the code.")
                    },
                    color = palette.text3,
                    size = 13.sp,
                    lineHeight = 19.5.sp,
                    textAlign = TextAlign.Center,
                    modifier = Modifier.padding(top = 8.dp),
                )
            }
        }
        Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.CenterHorizontally) {
            PrimaryButton(
                Loc.t("扫码配对", "Scan to pair"),
                vm::openScan,
                modifier = Modifier.fillMaxWidth(),
                icon = "qr",
            )
            Row(
                modifier = Modifier.padding(top = 14.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                UiIcon("shield", 14.dp, palette.text3)
                AppText(
                    Loc.t("仅通过 Tailscale 安全连接 · 无需输入地址或令牌", "Tailscale only · No address or token needed"),
                    color = palette.text3,
                    size = 12.5.sp,
                )
            }
            if (!compact) {
                AppText(
                    Loc.t("二维码有效期 120 秒，失效可在电脑端刷新", "Code expires in 120s. Refresh it on your computer."),
                    color = palette.text3,
                    size = 12.sp,
                    modifier = Modifier.padding(top = 6.dp),
                )
            }
        }
    }
}

@Composable
fun ScanScreen(vm: ChatViewModel) {
    val context = LocalContext.current
    var granted by remember {
        mutableStateOf(
            ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) ==
                PackageManager.PERMISSION_GRANTED,
        )
    }
    val launcher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { ok ->
        if (ok) granted = true else vm.showDenied()
    }
    LaunchedEffect(Unit) {
        if (!granted) launcher.launch(Manifest.permission.CAMERA)
    }
    Box(Modifier.fillMaxSize().background(Color(0xFF0B0B0D))) {
        if (granted) {
            CameraScanner(
                onQr = vm::submitQr,
                onError = vm::showFailed,
                modifier = Modifier.fillMaxSize(),
            )
        }
        Column(Modifier.fillMaxSize()) {
            Row(
                modifier = Modifier.fillMaxWidth().height(52.dp).padding(horizontal = 20.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                RoundIconButton(
                    "xmark",
                    vm::openConnect,
                    tint = Color.White,
                    background = Color.White.copy(alpha = 0.14f),
                    size = 40.dp,
                    iconSize = 20.dp,
                )
                AppText(
                    Loc.t("扫码配对", "Scan to pair"),
                    color = Color.White,
                    size = 16.sp,
                    weight = FontWeight.SemiBold,
                    letterSpacing = 0.2.sp,
                )
                Spacer(Modifier.size(40.dp))
            }
            Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
                ScanReticle()
            }
            Column(
                modifier = Modifier.fillMaxWidth().padding(start = 26.dp, end = 26.dp, bottom = 34.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(16.dp))
                        .background(Color(0x9E12161E))
                        .border(1.dp, Color.White.copy(alpha = 0.12f), RoundedCornerShape(16.dp))
                        .padding(horizontal = 16.dp, vertical = 13.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                ) {
                    AppText(
                        Loc.t("将二维码放入框内", "Center the QR code in the frame"),
                        color = Color.White,
                        size = 14.5.sp,
                        weight = FontWeight.SemiBold,
                    )
                    AppText(
                        Loc.t("有效期 120 秒 · 过期请在电脑端刷新", "Valid for 120s · Refresh on your computer"),
                        color = Color.White.copy(alpha = 0.6f),
                        size = 12.sp,
                        modifier = Modifier.padding(top = 3.dp),
                    )
                }
            }
        }
    }
}

@Composable
private fun ScanReticle() {
    val transition = rememberInfiniteTransition(label = "scan")
    val phase by transition.animateFloat(
        initialValue = 0.24f,
        targetValue = 0.76f,
        animationSpec = infiniteRepeatable(
            animation = tween(2800, easing = androidx.compose.animation.core.FastOutSlowInEasing),
            repeatMode = RepeatMode.Reverse,
        ),
        label = "line",
    )
    val compact = LocalConfiguration.current.screenHeightDp < 510
    val boxSize = if (compact) 200.dp else 240.dp
    Box(
        modifier = Modifier
            .size(boxSize)
            .clip(RoundedCornerShape(26.dp))
            .border(2.dp, Color.White.copy(alpha = 0.94f), RoundedCornerShape(26.dp))
            .drawBehind {
                val y = size.height * phase
                val inset = 14.dp.toPx()
                drawLine(
                    color = Color(0xFF78A5FF).copy(alpha = 0.95f),
                    start = Offset(inset, y),
                    end = Offset(size.width - inset, y),
                    strokeWidth = 1.5.dp.toPx(),
                )
            },
    )
}

@Composable
fun PairingScreen(vm: ChatViewModel) {
    val palette = LocalPalette.current
    val transition = rememberInfiniteTransition(label = "spinner")
    val angle by transition.animateFloat(
        initialValue = 0f,
        targetValue = 360f,
        animationSpec = infiniteRepeatable(animation = tween(1000), repeatMode = RepeatMode.Restart),
        label = "angle",
    )
    Column(Modifier.fillMaxSize().background(palette.bg).testTag("screen-pairing")) {
        Row(Modifier.fillMaxWidth().padding(start = 18.dp, end = 18.dp, top = 4.dp)) {
            GlassAction("xmark", onClick = vm::openConnect)
        }
        Column(
            modifier = Modifier.weight(1f).fillMaxWidth().padding(start = 30.dp, end = 30.dp, bottom = 44.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.Center,
        ) {
            Image(
                painter = painterResource(R.drawable.brand),
                contentDescription = null,
                modifier = Modifier.size(64.dp),
            )
            Canvas(Modifier.padding(top = 22.dp).size(26.dp)) {
                val stroke = 2.5.dp.toPx()
                drawArc(
                    color = palette.line,
                    startAngle = 0f,
                    sweepAngle = 360f,
                    useCenter = false,
                    style = androidx.compose.ui.graphics.drawscope.Stroke(stroke),
                )
                drawArc(
                    color = palette.primary,
                    startAngle = angle,
                    sweepAngle = 110f,
                    useCenter = false,
                    style = androidx.compose.ui.graphics.drawscope.Stroke(stroke),
                )
            }
            AppText(
                Loc.t("正在配对…", "Pairing…"),
                size = 21.sp,
                weight = FontWeight.SemiBold,
                modifier = Modifier.padding(top = 24.dp),
            )
            AppText(
                Loc.t("正在通过 Tailscale 建立安全连接，请稍候。", "Connecting securely over Tailscale. Please wait."),
                color = palette.text3,
                size = 14.sp,
                lineHeight = 22.sp,
                textAlign = TextAlign.Center,
                modifier = Modifier.padding(top = 9.dp),
            )
        }
        AppText(
            Loc.t("配对完成后将自动进入消息首页", "Your chats will open automatically"),
            color = palette.text3,
            size = 12.5.sp,
            textAlign = TextAlign.Center,
            modifier = Modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, bottom = 34.dp),
        )
    }
}

@Composable
fun DeniedScreen(vm: ChatViewModel) {
    val context = LocalContext.current
    Column(Modifier.fillMaxSize().background(Color(0xFF0B0B0D))) {
        Row(Modifier.fillMaxWidth().padding(start = 18.dp, end = 18.dp, top = 4.dp)) {
            RoundIconButton(
                "xmark",
                vm::openConnect,
                tint = Color.White,
                background = Color.White.copy(alpha = 0.10f),
                size = 40.dp,
                iconSize = 20.dp,
            )
        }
        Column(
            modifier = Modifier.weight(1f).fillMaxWidth().padding(start = 34.dp, end = 34.dp, bottom = 46.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.Center,
        ) {
            Box(
                Modifier.size(76.dp).clip(CircleShape).background(Color.White.copy(alpha = 0.08f)),
                contentAlignment = Alignment.Center,
            ) {
                UiIcon("camera-off", 30.dp, Color.White, strokeWidth = 1.6f)
            }
            AppText(
                Loc.t("需要相机权限", "Camera permission needed"),
                color = Color.White,
                size = 21.sp,
                weight = FontWeight.SemiBold,
                modifier = Modifier.padding(top = 24.dp),
            )
            AppText(
                Loc.t("请允许 CodeBay 使用相机，用于扫描电脑端配对二维码。", "Allow CodeBay to scan the pairing code on your computer."),
                color = Color.White.copy(alpha = 0.62f),
                size = 14.5.sp,
                lineHeight = 23.sp,
                textAlign = TextAlign.Center,
                modifier = Modifier.padding(top = 10.dp),
            )
            Box(
                modifier = Modifier
                    .padding(top = 28.dp)
                    .height(46.dp)
                    .clip(RoundedCornerShape(13.dp))
                    .background(Color.White.copy(alpha = 0.06f))
                    .border(1.dp, Color.White.copy(alpha = 0.32f), RoundedCornerShape(13.dp))
                    .tap {
                        context.startActivity(
                            Intent(
                                Settings.ACTION_APPLICATION_DETAILS_SETTINGS,
                                Uri.parse("package:${context.packageName}"),
                            ).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
                        )
                    }
                    .padding(horizontal = 26.dp),
                contentAlignment = Alignment.Center,
            ) {
                AppText(
                    Loc.t("打开系统设置", "Open settings"),
                    color = Color.White,
                    size = 15.sp,
                    weight = FontWeight.SemiBold,
                )
            }
            AppText(
                Loc.t("重试", "Retry"),
                color = Color.White.copy(alpha = 0.86f),
                size = 15.sp,
                weight = FontWeight.Medium,
                modifier = Modifier.padding(top = 8.dp).tap { vm.openScan() }.padding(horizontal = 14.dp, vertical = 8.dp),
            )
        }
        AppText(
            Loc.t("相机仅用于扫码，不会在后台使用", "The camera is only used while scanning."),
            color = Color.White.copy(alpha = 0.38f),
            size = 12.sp,
            textAlign = TextAlign.Center,
            modifier = Modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, bottom = 34.dp),
        )
    }
}

@Composable
fun FailedScreen(vm: ChatViewModel) {
    val palette = LocalPalette.current
    Column(Modifier.fillMaxSize().background(palette.grouped)) {
        Row(Modifier.fillMaxWidth().padding(start = 18.dp, end = 18.dp, top = 4.dp)) {
            GlassAction("chevron-left", onClick = vm::openConnect)
        }
        Column(
            modifier = Modifier.weight(1f).fillMaxWidth().padding(start = 30.dp, end = 30.dp, bottom = 46.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.Center,
        ) {
            Box(
                Modifier
                    .size(76.dp)
                    .clip(CircleShape)
                    .background(palette.surface)
                    .border(1.dp, palette.line, CircleShape),
                contentAlignment = Alignment.Center,
            ) {
                UiIcon("alert", 30.dp, palette.warning, strokeWidth = 1.6f)
            }
            AppText(
                Loc.t("配对未完成", "Pairing failed"),
                size = 21.sp,
                weight = FontWeight.SemiBold,
                modifier = Modifier.padding(top = 24.dp),
            )
            AppText(
                Loc.t(
                    "二维码可能已失效、被使用，或无法连接到电脑。",
                    "The code may have expired or been used, or the computer is unreachable.",
                ),
                color = palette.text2,
                size = 14.5.sp,
                lineHeight = 23.sp,
                textAlign = TextAlign.Center,
                modifier = Modifier.padding(top = 10.dp),
            )
            AppText(
                Loc.t("请在电脑端刷新二维码后再试。", "Refresh the code on your computer and try again."),
                color = palette.text3,
                size = 13.sp,
                modifier = Modifier.padding(top = 7.dp),
            )
            Column(
                modifier = Modifier.fillMaxWidth().padding(top = 26.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
            ) {
                PrimaryButton(
                    Loc.t("重新扫码", "Scan again"),
                    vm::openScan,
                    modifier = Modifier.widthIn(max = 260.dp),
                    icon = "qr",
                    height = 50.dp,
                )
                AppText(
                    Loc.t("返回", "Back"),
                    color = palette.text2,
                    size = 15.sp,
                    weight = FontWeight.Medium,
                    modifier = Modifier.padding(top = 6.dp).tap { vm.openConnect() }.padding(horizontal = 12.dp, vertical = 8.dp),
                )
            }
        }
    }
}

// ---------- Home ----------

@Composable
fun HomeScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val unread = ChatHelpers.unreadTotal(state)
    val filtered = ChatHelpers.filteredConvs(state, state.homeQuery)
    Column(Modifier.fillMaxSize().testTag("screen-home")) {
        if (state.variant == Variant.Offline) {
            ChatBanner(Variant.Offline, state.pageError, vm::retryConnection, vm::openConnect)
        }
        Column(Modifier.fillMaxWidth().padding(start = 16.dp, end = 16.dp, top = 4.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth().heightIn(min = 48.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Row(Modifier.weight(1f), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    AppText(Loc.t("消息", "Chats"), size = 27.sp, weight = FontWeight.Bold, letterSpacing = (-0.4f).sp)
                    if (unread > 0) {
                        Box(
                            Modifier
                                .height(20.dp)
                                .widthIn(min = 22.dp)
                                .clip(RoundedCornerShape(10.dp))
                                .background(palette.primarySoft)
                                .padding(horizontal = 6.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            AppText("$unread", color = palette.primary, size = 12.sp, weight = FontWeight.Bold)
                        }
                    }
                    Row(
                        modifier = Modifier
                            .heightIn(min = 36.dp)
                            .clip(RoundedCornerShape(999.dp))
                            .tap { vm.openMe() }
                            .padding(horizontal = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                    ) {
                        Box(Modifier.size(7.dp).clip(CircleShape).background(if (state.variant == Variant.Offline) palette.warning else palette.green))
                        AppText(
                            if (state.variant == Variant.Offline) Loc.t("离线", "Offline") else Loc.t("电脑在线", "PC online"),
                            color = palette.text2,
                            size = 12.sp,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(2.dp)) {
                    GlassAction("refresh", onClick = vm::refreshAction, busy = state.showInboxRefresh && state.inboxLoaded)
                    GlassAction("plus") { vm.openOverlay(Overlay.Menu) }
                }
            }
            SearchBox(
                value = state.homeQuery,
                onValueChange = vm::setHomeQuery,
                placeholder = Loc.t("搜索群聊、成员、节点或话题", "Search groups, members, hosts or topics"),
                modifier = Modifier.padding(top = 10.dp),
                focusId = "home-search",
                vm = vm,
            )
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(top = 10.dp, bottom = 8.dp)
                    .horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                HomeFilter.entries.forEach { filter ->
                    val active = state.homeFilter == filter
                    Box(
                        modifier = Modifier
                            .height(38.dp)
                            .clip(CircleShape)
                            .tap { vm.setFilter(filter) }
                            .padding(horizontal = 14.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        AppText(
                            Loc.t(filter.zh, filter.en),
                            color = if (active) palette.text else palette.text2,
                            size = 15.sp,
                            weight = if (active) FontWeight.SemiBold else FontWeight.Medium,
                        )
                        if (active) {
                            Box(Modifier.align(Alignment.BottomCenter).size(29.dp, 3.dp).background(palette.text, CircleShape))
                        }
                    }
                }
            }
        }
        InsetDivider(16.dp, 16.dp)
        val pinned = state.convs.filter { it.pinned }
        if (pinned.isNotEmpty()) {
            Row(
                modifier = Modifier.fillMaxWidth().padding(start = 18.dp, end = 18.dp, top = 8.dp, bottom = 6.dp),
                horizontalArrangement = Arrangement.SpaceBetween,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                AppText(Loc.t("置顶会话", "Pinned chats"), color = palette.text3, size = 12.sp, weight = FontWeight.Medium)
                UiIcon("chevron-down", 13.dp, palette.text3)
            }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(start = 18.dp, end = 18.dp, top = 2.dp, bottom = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(15.dp),
            ) {
                pinned.forEach { conv ->
                    Column(
                        modifier = Modifier.width(58.dp).tap { openConversation(conv, vm) },
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Avatar(conv.type, conv.ref, 50.dp, state)
                        AppText(
                            shortTitle(conv.title),
                            color = palette.text2,
                            size = 11.sp,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            textAlign = TextAlign.Center,
                            modifier = Modifier.padding(top = 5.dp),
                        )
                    }
                }
            }
        }
        if (!state.inboxLoaded) {
            LoadingMessages(
                Modifier.weight(1f),
                if (state.variant == Variant.Offline) Loc.t("正在重新连接…", "Reconnecting…")
                else Loc.t("正在加载会话…", "Loading chats…"),
            )
        } else if (filtered.isEmpty()) {
            Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.TopCenter) {
                EmptyListCard(
                    Loc.t("没有找到匹配的会话", "No matching chats"),
                    Loc.t("换个关键词，或切换筛选条件试试。", "Try a different search or filter."),
                )
            }
        } else {
            LazyColumn(
                modifier = Modifier.weight(1f).fillMaxWidth(),
                contentPadding = PaddingValues(start = 8.dp, end = 8.dp, bottom = 4.dp),
            ) {
                itemsIndexed(filtered, key = { _, c -> "${c.type}:${c.ref}" }) { index, conv ->
                    Column {
                        if (index > 0) {
                            InsetDivider(start = 67.dp, end = 10.dp)
                        }
                        ConversationRow(conv, state, vm)
                    }
                }
            }
        }
    }
}

private fun shortTitle(title: String): String {
    val cps = title.codePoints().toArray()
    return if (cps.size > 5) {
        String(cps, 0, 5) + "…"
    } else title
}

private fun openConversation(conv: Conversation, vm: ChatViewModel) {
    when (conv.type) {
        "group" -> vm.openGroup(conv.ref)
        "topic" -> vm.openTopicChat(conv.ref)
        else -> vm.openDmChat(conv.ref)
    }
}

@Composable
private fun ConversationRow(conv: Conversation, state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .testTag("conv-${conv.type}-${conv.ref}")
            .tap { openConversation(conv, vm) }
            .padding(horizontal = 10.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        Avatar(conv.type, conv.ref, 46.dp, state)
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                AppText(
                    conv.title,
                    color = palette.text,
                    size = 15.5.sp,
                    weight = FontWeight.SemiBold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (conv.type == "dm") {
                    TagLabel(Loc.t("私聊", "DM"), "dm", Modifier.padding(start = 6.dp))
                    val member = ChatHelpers.memberOf(state, conv.ref)
                    if (member.host.isNotEmpty()) {
                        TagLabel(member.host, "host", Modifier.padding(start = 6.dp))
                    }
                } else if (conv.type == "topic") {
                    val topic = ChatHelpers.topicOf(state, conv.ref)
                    val style = ChatFormat.topicKind(topic?.kind.orEmpty(), topic?.title ?: conv.title)
                    TagLabel(Loc.t(style.zh, style.en), "topic", Modifier.padding(start = 6.dp))
                }
            }
            AppText(
                conv.preview,
                color = palette.text2,
                size = 13.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.padding(top = 2.dp),
            )
        }
        Column(
            modifier = Modifier.widthIn(min = 34.dp),
            horizontalAlignment = Alignment.End,
            verticalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            if (conv.time.isNotEmpty()) {
                AppText(conv.time, color = palette.text3, size = 11.sp, maxLines = 1)
            }
            when {
                conv.unread > 0 -> Box(
                    Modifier.heightIn(min = 18.dp).widthIn(min = 18.dp).background(palette.red, CircleShape).padding(horizontal = 4.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    AppText("${conv.unread}", color = Color.White, size = 10.5.sp, weight = FontWeight.SemiBold)
                }
                conv.verify.isNotEmpty() -> VerifyBadge(conv.verify)
                conv.pinned -> AppText(Loc.t("置顶", "Pinned"), color = palette.text3, size = 10.5.sp)
            }
        }
    }
}

// ---------- Contacts ----------

@Composable
fun ContactsScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val groups = ChatHelpers.contactGroups(state, state.contactQuery)
    val members = ChatHelpers.contactMembers(state, state.contactQuery)
    Column(Modifier.fillMaxSize().testTag("screen-contacts")) {
        if (state.variant == Variant.Offline) {
            ChatBanner(Variant.Offline, state.pageError, vm::retryConnection, vm::openConnect)
        }
        Column(Modifier.fillMaxWidth().padding(start = 18.dp, end = 18.dp, top = 4.dp)) {
            AppText(
                Loc.t("通讯录", "Contacts"),
                size = 27.sp,
                weight = FontWeight.Bold,
                letterSpacing = (-0.4f).sp,
                modifier = Modifier.padding(top = 4.dp),
            )
            SearchBox(
                value = state.contactQuery,
                onValueChange = vm::setContactQuery,
                placeholder = Loc.t("搜索群组、成员或节点", "Search groups, members or hosts"),
                modifier = Modifier.padding(top = 12.dp),
                focusId = "contact-search",
                vm = vm,
            )
        }
        if (!state.inboxLoaded) {
            LoadingMessages(
                Modifier.weight(1f),
                if (state.variant == Variant.Offline) Loc.t("正在重新连接…", "Reconnecting…")
                else Loc.t("正在加载会话…", "Loading chats…"),
            )
            return@Column
        }
        LazyColumn(
            modifier = Modifier.weight(1f).fillMaxWidth(),
            contentPadding = PaddingValues(bottom = 8.dp),
        ) {
            item {
                SectionLabel(Loc.t("群组", "Groups"), "${groups.size} ${Loc.t("个", "")}")
                ListCard {
                    if (groups.isEmpty()) {
                        Row(Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 13.dp)) {
                            AppText(Loc.t("没有匹配的群组", "No matching groups"), color = palette.text3, size = 12.sp)
                        }
                    } else {
                        groups.forEachIndexed { index, group ->
                            if (index > 0) InsetDivider(start = 68.dp)
                            Row(
                                modifier = Modifier.fillMaxWidth().tap { vm.openGroup(group.id) }.padding(horizontal = 12.dp, vertical = 11.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(11.dp),
                            ) {
                                Avatar("group", group.id, 46.dp, state)
                                Column(Modifier.weight(1f)) {
                                    AppText(
                                        group.name,
                                        color = palette.text,
                                        size = 15.sp,
                                        weight = FontWeight.SemiBold,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    AppText(
                                        "${group.memberKeys.size} ${Loc.t("位成员 · 点击进入群聊", "members · Open group")}",
                                        color = palette.text3,
                                        size = 12.sp,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                        modifier = Modifier.padding(top = 2.dp),
                                    )
                                }
                                UiIcon("chevron-right", 17.dp, palette.text3.copy(alpha = 0.7f))
                            }
                        }
                    }
                }
            }
            item {
                SectionLabel(Loc.t("Agent 成员", "Agent members"), "${members.size} ${Loc.t("位", "")}")
                ListCard {
                    if (members.isEmpty()) {
                        Row(Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 13.dp)) {
                            AppText(Loc.t("没有匹配的成员", "No matching members"), color = palette.text3, size = 12.sp)
                        }
                    } else {
                        members.forEachIndexed { index, member ->
                            if (index > 0) InsetDivider(start = 68.dp)
                            MemberRow(member, state, vm)
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun MemberRow(member: MemberView, state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .tap { vm.openDmChat(member.key) }
            .padding(horizontal = 12.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        Avatar("dm", member.key, 46.dp, state, modelOverride = member)
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                AppText(
                    member.name,
                    color = palette.text,
                    size = 15.sp,
                    weight = FontWeight.SemiBold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (member.host.isNotEmpty()) {
                    TagLabel(member.host, "host", Modifier.padding(start = 6.dp))
                }
            }
            AppText(
                "${ChatFormat.modelDisplay(member.model).ifEmpty { member.agent }} · @${member.handle}",
                color = palette.text3,
                size = 12.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                fontFamily = FontFamily.Monospace,
                modifier = Modifier.padding(top = 2.dp),
            )
        }
        UiIcon("message", 16.dp, palette.text3)
    }
}

// ---------- Me ----------

@Composable
fun MeScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    Column(Modifier.fillMaxSize().testTag("screen-me")) {
        if (state.variant == Variant.Offline) {
            ChatBanner(Variant.Offline, state.pageError, vm::retryConnection, vm::openConnect)
        }
        Column(Modifier.fillMaxWidth().padding(start = 18.dp, end = 18.dp, top = 4.dp)) {
            AppText(
                Loc.t("我的", "Me"),
                size = 27.sp,
                weight = FontWeight.Bold,
                letterSpacing = (-0.4f).sp,
                modifier = Modifier.padding(top = 4.dp),
            )
        }
        Column(Modifier.weight(1f).fillMaxWidth().verticalScroll(rememberScrollState()).padding(bottom = 8.dp)) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 12.dp, end = 12.dp, top = 16.dp)
                    .clip(RoundedCornerShape(20.dp))
                    .background(palette.surface)
                    .border(Dp.Hairline, palette.line, RoundedCornerShape(20.dp))
                    .padding(16.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(13.dp),
            ) {
                Avatar("self", "", 58.dp, state)
                Column(Modifier.weight(1f)) {
                    AppText("CodeBay", size = 18.sp, weight = FontWeight.Bold, letterSpacing = (-0.2f).sp)
                    Row(
                        modifier = Modifier.padding(top = 5.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        Box(
                            Modifier
                                .size(7.dp)
                                .clip(CircleShape)
                                .background(if (state.variant == Variant.Offline) palette.warning else palette.green),
                        )
                        AppText(
                            if (state.variant == Variant.Offline) {
                                Loc.t("已配对 · 暂时离线，正在重连", "Paired · Reconnecting")
                            } else {
                                Loc.t("已配对 · 无需重新扫码", "Paired · No scan needed")
                            },
                            color = palette.text2,
                            size = 12.5.sp,
                        )
                    }
                    AppText(
                        Loc.t(
                            "凭据已加密保存。电脑或手机重启后会自动重连。取消配对或更换监听地址后需重新扫码。",
                            "Credentials are encrypted on this device. Reconnects automatically after a restart. Scan again after unpairing or changing the listening address.",
                        ),
                        color = palette.text3,
                        size = 11.5.sp,
                        lineHeight = 17.sp,
                        modifier = Modifier.padding(top = 5.dp),
                    )
                }
            }
            SectionLabel(Loc.t("外观", "Appearance"))
            ThemePicker(state.themeMode, vm::setThemeMode)
            SectionLabel(Loc.t("连接", "Connection"), Loc.t("本机配对会话", "Local session"))
            ListCard {
                InfoRow(Loc.t("配对电脑", "Paired computer"), state.computer)
                InsetDivider(start = 14.dp)
                InfoRow(
                    Loc.t("连接状态", "Status"),
                    if (state.variant == Variant.Offline) Loc.t("离线", "Offline")
                    else "Tailscale " + Loc.t("已连接", "connected"),
                    dot = true,
                )
                InsetDivider(start = 14.dp)
                InfoRow(
                    Loc.t("凭据保存", "Credentials"),
                    Loc.t("系统密钥库加密保存", "Encrypted in system keystore"),
                )
            }
            SectionLabel(Loc.t("操作", "Actions"))
            ListCard {
                ActionRow("qr", Loc.t("重新配对", "Pair again"), false) { vm.openConfirm(true) }
                InsetDivider(start = 14.dp)
                ActionRow("logout", Loc.t("取消配对", "Unpair"), true) { vm.openConfirm(false) }
            }
            SectionLabel(Loc.t("关于", "About"))
            ListCard {
                InfoRow(Loc.t("版本", "Version"), BuildConfig.VERSION_NAME)
            }
            AppText(
                Loc.t("所有群聊、话题与私聊数据均实时同步自已连接的电脑端。", "Chats and topics sync from your computer."),
                color = palette.text3,
                size = 11.5.sp,
                lineHeight = 18.sp,
                textAlign = TextAlign.Center,
                modifier = Modifier.fillMaxWidth().padding(start = 22.dp, end = 22.dp, top = 16.dp, bottom = 8.dp),
            )
        }
    }
}

@Composable
private fun InfoRow(key: String, value: String, dot: Boolean = false) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        AppText(key, color = palette.text, size = 14.5.sp, weight = FontWeight.Medium)
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            if (dot) {
                Box(Modifier.size(7.dp).clip(CircleShape).background(palette.green))
            }
            AppText(value, color = palette.text3, size = 13.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
private fun ActionRow(icon: String, label: String, danger: Boolean, onClick: () -> Unit) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier.fillMaxWidth().tap { onClick() }.padding(horizontal = 14.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        UiIcon(icon, 18.dp, if (danger) palette.red else palette.text)
        AppText(label, color = if (danger) palette.red else palette.text, size = 14.5.sp, weight = FontWeight.Medium, modifier = Modifier.weight(1f))
        UiIcon("chevron-right", 16.dp, palette.text3.copy(alpha = 0.7f))
    }
}

// ---------- Chat screens ----------

@Composable
fun GroupScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val group = ChatHelpers.findGroup(state, state.groupId)
    if (group == null) {
        Column(Modifier.fillMaxSize().background(palette.chatBg).testTag("screen-group")) {
            if (state.variant == Variant.Offline) {
                ChatBanner(Variant.Offline, state.pageError, vm::retryConnection, vm::openConnect)
            }
            LoadingMessages(Modifier.weight(1f), Loc.t("正在加载群聊…", "Loading group…"))
        }
        return
    }
    val tabMessages = state.groupTab == GroupTab.Messages
    Column(Modifier.fillMaxSize().background(palette.chatBg).testTag("screen-group")) {
        if (!tabMessages && state.variant == Variant.Offline) {
            ChatBanner(Variant.Offline, state.pageError, vm::retryConnection, vm::openConnect)
        }
        val hosts = group.memberKeys.map { ChatHelpers.memberOf(state, it).host }.filter { it.isNotEmpty() }.distinct().joinToString(" / ")
        NavBar(
            title = group.name,
            subtitle = "${group.memberKeys.size} ${Loc.t("位成员 · ", "members · ")}$hosts",
            onBack = vm::openHome,
            onMenu = { vm.openOverlay(Overlay.GroupInfo) },
        )
        val topicCount = state.topics[group.id]?.size ?: 0
        SegTabs(if (tabMessages) "messages" else "topics", topicCount) { key ->
            vm.switchGroupTab(if (key == "messages") GroupTab.Messages else GroupTab.Topics)
        }
        if (!tabMessages) {
            GroupTopics(state, vm, group, Modifier.weight(1f))
        } else {
            val key = "group:${group.id}"
            val route = state.routes[key]
            ChatBanner(state.variant, state.pageError, vm::retryConnection, vm::openConnect)
            if (route != null) {
                MessageArea(state, vm, route, key, "group", Modifier.weight(1f))
                Composer(state, vm, key, "group", group)
            } else {
                LoadingMessages(
                    Modifier.weight(1f),
                    if (state.variant == Variant.Offline) Loc.t("正在重新连接…", "Reconnecting…")
                    else Loc.t("正在加载消息…", "Loading messages…"),
                )
            }
        }
    }
}

@Composable
private fun GroupTopics(
    state: ChatUiState,
    vm: ChatViewModel,
    group: GroupDto,
    modifier: Modifier = Modifier,
) {
    val palette = LocalPalette.current
    if (!state.inboxLoaded) {
        LoadingMessages(modifier, Loc.t("正在加载话题…", "Loading topics…"))
        return
    }
    val topics = state.topics[group.id] ?: emptyList()
    LazyColumn(
        modifier = modifier.fillMaxWidth().background(palette.chatBg),
        contentPadding = PaddingValues(start = 12.dp, end = 12.dp, top = 12.dp, bottom = 24.dp),
        verticalArrangement = Arrangement.spacedBy(9.dp),
    ) {
        item(key = "new-topic") {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(14.dp))
                    .dashedBorder(palette.hairline, 14.dp)
                    .tap { vm.goNewTopic() }
                    .padding(horizontal = 12.dp, vertical = 11.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(11.dp),
            ) {
                Box(
                    Modifier.size(40.dp).clip(RoundedCornerShape(11.dp)).background(palette.primary),
                    contentAlignment = Alignment.Center,
                ) {
                    UiIcon("plus", 20.dp, Color.White, strokeWidth = 2f)
                }
                Column(Modifier.weight(1f)) {
                    AppText(Loc.t("新建话题", "New topic"), color = palette.text, size = 14.5.sp, weight = FontWeight.SemiBold)
                    AppText(
                        Loc.t("发起一个新的群内讨论", "Start a group discussion"),
                        color = palette.text3,
                        size = 12.sp,
                        modifier = Modifier.padding(top = 2.dp),
                    )
                }
                UiIcon("chevron-right", 17.dp, palette.text3.copy(alpha = 0.7f))
            }
        }
        items(topics, key = { it.id }) { topic ->
            TopicCard(topic, state, palette, vm)
        }
        if (topics.isEmpty()) {
            item(key = "empty") {
                EmptyListCard(
                    Loc.t("还没有话题", "No topics yet"),
                    Loc.t("点击上方「新建话题」，发起群内第一个讨论。", "Tap New topic above to start a discussion."),
                )
            }
        }
        item(key = "foot") {
            Row(
                modifier = Modifier.fillMaxWidth().padding(top = 10.dp),
                horizontalArrangement = Arrangement.Center,
                verticalAlignment = Alignment.CenterVertically,
            ) {
                UiIcon("lock", 12.dp, palette.text3)
                Spacer(Modifier.width(6.dp))
                AppText(Loc.t("仅显示当前群聊的话题", "Only topics from this group are shown"), color = palette.text3, size = 11.5.sp)
            }
        }
    }
}

@Composable
private fun TopicCard(topic: TopicView, state: ChatUiState, palette: Palette, vm: ChatViewModel) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(18.dp))
            .background(palette.surface)
            .border(Dp.Hairline, palette.line, RoundedCornerShape(18.dp))
            .tap { vm.openTopicChat(topic.id) }
            .padding(horizontal = 12.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        Avatar("topic", topic.id, 40.dp, state)
        Column(Modifier.weight(1f)) {
            AppText(
                topic.title,
                color = palette.text,
                size = 14.5.sp,
                weight = FontWeight.SemiBold,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            AppText(
                topic.preview.ifEmpty { Loc.t("群内话题 · 点击进入讨论", "Group topic · Join discussion") },
                color = palette.text3,
                size = 12.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.padding(top = 2.dp),
            )
        }
        Column(horizontalAlignment = Alignment.End, verticalArrangement = Arrangement.spacedBy(4.dp)) {
            if (topic.time.isNotEmpty()) {
                AppText(topic.time, color = palette.text3, size = 11.sp)
            }
            when {
                topic.unread > 0 -> Box(
                    Modifier.heightIn(min = 18.dp).widthIn(min = 18.dp).background(palette.red, CircleShape).padding(horizontal = 4.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    AppText("${topic.unread}", color = Color.White, size = 10.5.sp, weight = FontWeight.SemiBold)
                }
                topic.verify.isNotEmpty() -> VerifyBadge(topic.verify)
            }
        }
    }
}

@Composable
private fun Modifier.dashedBorder(color: Color, radius: androidx.compose.ui.unit.Dp): Modifier =
    drawBehind {
        val stroke = 1.dp.toPx()
        drawRoundRect(
            color = color,
            topLeft = Offset(stroke / 2f, stroke / 2f),
            size = Size(size.width - stroke, size.height - stroke),
            cornerRadius = CornerRadius(radius.toPx(), radius.toPx()),
            style = androidx.compose.ui.graphics.drawscope.Stroke(
                width = stroke,
                pathEffect = PathEffect.dashPathEffect(floatArrayOf(8.dp.toPx(), 6.dp.toPx())),
            ),
        )
    }

@Composable
fun TopicChatScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val found = ChatHelpers.findTopic(state, state.topicId)
    val topic = found?.first
    val group = found?.second
    Column(Modifier.fillMaxSize().background(palette.chatBg).testTag("screen-topic-chat")) {
        NavBar(
            title = topic?.title?.ifEmpty { Loc.t("话题", "Topic") } ?: Loc.t("话题", "Topic"),
            subtitle = "${group?.name ?: ""} · ${Loc.t("话题", "Topic")}",
            onBack = { vm.goBack() },
            onMenu = { vm.openOverlay(Overlay.GroupInfo) },
        )
        if (topic != null && (topic.doneMeans.isNotEmpty() || topic.verify.isNotEmpty())) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(palette.surface)
                    .padding(horizontal = 14.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                AppText(
                    topic.doneMeans.ifEmpty { Loc.t("群内独立话题", "Group topic") },
                    color = palette.text2,
                    size = 12.sp,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f),
                )
                if (topic.verify.isNotEmpty()) {
                    VerifyBadge(topic.verify)
                }
            }
            HLine()
        }
        val key = "topic:${state.topicId}"
        val route = state.routes[key]
        ChatBanner(state.variant, state.pageError, vm::retryConnection, vm::openConnect)
        if (route != null && group != null) {
            MessageArea(state, vm, route, key, "group", Modifier.weight(1f))
            Composer(state, vm, key, "group", group)
        } else {
            LoadingMessages(
                Modifier.weight(1f),
                if (state.variant == Variant.Offline) Loc.t("正在重新连接…", "Reconnecting…")
                else Loc.t("正在加载消息…", "Loading messages…"),
            )
        }
    }
}

@Composable
fun DmChatScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val key = ChatHelpers.memberKeyOf(state, state.dmKey)
    val peer = ChatHelpers.memberOf(state, key)
    Column(Modifier.fillMaxSize().background(palette.chatBg).testTag("screen-dm-chat")) {
        NavBar(
            title = peer.name,
            subtitle = "${peer.host} · ${peer.model}",
            onBack = vm::openHome,
            onMenu = { vm.openOverlay(Overlay.DmInfo) },
        )
        val chatKey = "dm:$key"
        val route = state.routes[chatKey]
        ChatBanner(state.variant, state.pageError, vm::retryConnection, vm::openConnect)
        if (route != null) {
            MessageArea(state, vm, route, chatKey, "dm", Modifier.weight(1f))
            Composer(state, vm, chatKey, "dm", null)
        } else {
            LoadingMessages(
                Modifier.weight(1f),
                if (state.variant == Variant.Offline) Loc.t("正在重新连接…", "Reconnecting…")
                else Loc.t("正在加载消息…", "Loading messages…"),
            )
        }
    }
}

@Composable
fun NewTopicScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val group = ChatHelpers.findGroup(state, state.newTopicGroup)
    val draft = state.newTopicDraft
    val codePoints = draft.codePoints().toArray()
    val count = codePoints.size
    val empty = draft.trim().isEmpty()
    Column(Modifier.fillMaxSize().background(palette.grouped).testTag("screen-new-topic")) {
        if (state.variant == Variant.Offline) {
            ChatBanner(Variant.Offline, state.pageError, vm::retryConnection, vm::openConnect)
        }
        Row(
            modifier = Modifier.fillMaxWidth().height(56.dp).background(palette.bg).padding(horizontal = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            AppText(
                Loc.t("取消", "Cancel"),
                color = palette.text2,
                size = 14.5.sp,
                weight = FontWeight.Medium,
                modifier = Modifier.tap { vm.goBack() }.padding(horizontal = 8.dp, vertical = 8.dp),
            )
            AppText(Loc.t("新建话题", "New topic"), size = 16.sp, weight = FontWeight.SemiBold)
            AppText(
                Loc.t("创建", "Create"),
                color = if (empty) palette.text3.copy(alpha = 0.55f) else palette.primary,
                size = 14.5.sp,
                weight = FontWeight.SemiBold,
                modifier = Modifier.tap(enabled = !empty) { vm.createTopic() }.padding(horizontal = 8.dp, vertical = 8.dp),
            )
        }
        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(start = 14.dp, end = 14.dp, top = 16.dp, bottom = 24.dp),
        ) {
            if (group != null) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(16.dp))
                        .background(palette.surface)
                        .border(Dp.Hairline, palette.line, RoundedCornerShape(16.dp))
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Avatar("group", group.id, 32.dp, state)
                    Column {
                        AppText(group.name, color = palette.text, size = 14.sp, weight = FontWeight.SemiBold)
                        AppText(
                            Loc.t("发布到当前群聊 · 所有成员可见", "Visible to everyone in this group"),
                            color = palette.text3,
                            size = 11.5.sp,
                            modifier = Modifier.padding(top = 2.dp),
                        )
                    }
                }
                Spacer(Modifier.height(12.dp))
            }
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(18.dp))
                    .background(palette.surface)
                    .border(1.dp, palette.line, RoundedCornerShape(18.dp))
                    .padding(start = 14.dp, end = 14.dp, top = 12.dp, bottom = 9.dp),
            ) {
                BasicTextField(
                    value = draft,
                    onValueChange = { raw ->
                        val cps = raw.codePoints().toArray()
                        vm.setNewTopicDraft(if (cps.size > 200) String(cps, 0, 200) else raw)
                    },
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 88.dp)
                        .testTag("topic-input")
                        .onFocusChanged { vm.onInputFocus("topic-input", it.isFocused) },
                    textStyle = TextStyle(color = palette.text, fontSize = 16.sp, lineHeight = 24.sp),
                    cursorBrush = SolidColor(palette.primary),
                    maxLines = 5,
                    keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Text, imeAction = ImeAction.Done),
                    keyboardActions = KeyboardActions(onDone = { if (!empty) vm.createTopic() }),
                    decorationBox = { inner ->
                        Box {
                            if (draft.isEmpty()) {
                                AppText(
                                    Loc.t("输入话题标题，例如：接口评审", "Topic title, e.g. API review"),
                                    color = palette.text3,
                                    size = 16.sp,
                                )
                            }
                            inner()
                        }
                    },
                )
                Row(
                    modifier = Modifier.fillMaxWidth().padding(top = 6.dp),
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    AppText(Loc.t("话题标题", "Topic title"), color = palette.text3, size = 11.5.sp)
                    AppText("$count / 200", color = palette.text3, size = 11.5.sp)
                }
            }
            AppText(
                Loc.t(
                    "创建后会自动进入该话题，你可以直接发送第一条消息。最多 200 个字。",
                    "Up to 200 characters. The topic opens as soon as you create it.",
                ),
                color = palette.text3,
                size = 12.sp,
                lineHeight = 19.sp,
                modifier = Modifier.padding(start = 4.dp, end = 4.dp, top = 10.dp),
            )
        }
    }
}
