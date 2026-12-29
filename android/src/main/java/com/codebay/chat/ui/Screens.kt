package com.codebay.chat.ui

import android.Manifest
import android.content.Context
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
import androidx.compose.foundation.clickable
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
import androidx.compose.runtime.DisposableEffect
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
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.core.content.ContextCompat
import androidx.core.content.FileProvider
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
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
import com.codebay.chat.core.LanService
import com.codebay.chat.core.Loc
import com.codebay.chat.core.MemberView
import com.codebay.chat.core.Overlay
import com.codebay.chat.core.RouteMode
import com.codebay.chat.core.RoutePreference
import com.codebay.chat.core.RouteStatus
import com.codebay.chat.core.RuntimeHelpers
import com.codebay.chat.core.Screen
import com.codebay.chat.core.ThemeMode
import com.codebay.chat.core.TopicView
import com.codebay.chat.core.UpdateProxy
import com.codebay.chat.core.UpdateProxyConfig
import com.codebay.chat.core.UpdateUiState
import com.codebay.chat.core.Variant
import java.io.File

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
    var lanTarget by remember { mutableStateOf<LanService?>(null) }
    var lanPassword by remember { mutableStateOf("") }
    LaunchedEffect(Unit) { vm.startLanDiscovery() }
    DisposableEffect(Unit) {
        onDispose { vm.stopLanDiscovery() }
    }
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
            if (!compact || state.restoreNotice.isNotEmpty()) {
                AppText(
                    if (state.restoreNotice.isNotEmpty()) {
                        state.restoreNotice
                    } else if (state.pairedBefore) {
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
            lanTarget?.let { target ->
                Column(
                    modifier = Modifier
                        .fillMaxWidth()
                        .padding(top = 12.dp)
                        .clip(RoundedCornerShape(16.dp))
                        .background(palette.surface)
                        .border(Dp.Hairline, palette.line, RoundedCornerShape(16.dp))
                        .padding(12.dp)
                        .testTag("lan-pair-card"),
                    verticalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    AppText(
                        target.name,
                        size = 14.sp,
                        weight = FontWeight.SemiBold,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    AppText(target.endpoint, color = palette.text3, size = 11.5.sp)
                    BasicTextField(
                        value = lanPassword,
                        onValueChange = {
                            if (it.length <= 128) {
                                lanPassword = it
                                vm.clearLanPairError()
                            }
                        },
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(12.dp))
                            .background(palette.surface2)
                            .padding(horizontal = 12.dp, vertical = 10.dp)
                            .testTag("lan-password"),
                        textStyle = TextStyle(color = palette.text, fontSize = 15.sp),
                        cursorBrush = SolidColor(palette.primary),
                        singleLine = true,
                        visualTransformation = PasswordVisualTransformation(),
                        keyboardOptions = KeyboardOptions(
                            keyboardType = KeyboardType.Password,
                            imeAction = ImeAction.Done,
                        ),
                        keyboardActions = KeyboardActions(onDone = {
                            if (!state.lanPairing && lanPassword.length in 8..128) {
                                vm.pairLan(target.endpoint, lanPassword, target.fingerprint)
                            }
                        }),
                        decorationBox = { inner ->
                            Box {
                                if (lanPassword.isEmpty()) {
                                    AppText(
                                        Loc.t("局域网配对密码", "LAN pairing password"),
                                        color = palette.text3,
                                        size = 15.sp,
                                    )
                                }
                                inner()
                            }
                        },
                    )
                    if (state.lanPairError.isNotEmpty()) {
                        AppText(state.lanPairError, color = palette.red, size = 12.sp)
                    }
                    Row(
                        modifier = Modifier.fillMaxWidth(),
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        PrimaryButton(
                            Loc.t("取消", "Cancel"),
                            {
                                lanTarget = null
                                lanPassword = ""
                                vm.clearLanPairError()
                            },
                            modifier = Modifier.weight(1f),
                            enabled = !state.lanPairing,
                            height = 40.dp,
                        )
                        PrimaryButton(
                            if (state.lanPairing) Loc.t("连接中…", "Connecting…") else Loc.t("连接", "Connect"),
                            { vm.pairLan(target.endpoint, lanPassword, target.fingerprint) },
                            modifier = Modifier.weight(1f),
                            enabled = !state.lanPairing && lanPassword.length in 8..128,
                            height = 40.dp,
                        )
                    }
                }
            }
            if (lanTarget == null && (state.lanScanning || state.lanServices.isNotEmpty())) {
                Column(
                    modifier = Modifier.fillMaxWidth().padding(top = 12.dp),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                ) {
                    AppText(
                        if (state.lanServices.isEmpty()) {
                            Loc.t("正在查找同一局域网的电脑…", "Looking for computers on this network…")
                        } else {
                            Loc.t("同一局域网，免扫码配对", "On this network · no scan needed")
                        },
                        color = palette.text3,
                        size = 12.5.sp,
                    )
                    state.lanServices.take(if (compact) 1 else 3).forEach { service ->
                        Row(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(14.dp))
                                .background(palette.surface)
                                .border(Dp.Hairline, palette.line, RoundedCornerShape(14.dp))
                                .tap {
                                    lanTarget = service
                                    lanPassword = ""
                                    vm.clearLanPairError()
                                }
                                .padding(horizontal = 12.dp, vertical = 10.dp),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(10.dp),
                        ) {
                            UiIcon("shield", 17.dp, palette.primary)
                            Column(Modifier.weight(1f)) {
                                AppText(
                                    service.name,
                                    size = 14.sp,
                                    weight = FontWeight.Medium,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                                AppText(
                                    service.endpoint,
                                    color = palette.text3,
                                    size = 11.5.sp,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                            UiIcon("chevron-right", 16.dp, palette.text3)
                        }
                    }
                }
            }
        }
        Column(Modifier.fillMaxWidth(), horizontalAlignment = Alignment.CenterHorizontally) {
            PrimaryButton(
                Loc.t("扫码配对", "Scan to pair"),
                vm::openScan,
                modifier = Modifier.fillMaxWidth(),
                icon = "qr",
            )
            AppText(
                Loc.t("粘贴配对链接", "Paste pairing link"),
                color = palette.primary,
                size = 13.5.sp,
                weight = FontWeight.SemiBold,
                modifier = Modifier
                    .padding(top = 8.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .tap { vm.openManualRelay() }
                    .padding(horizontal = 10.dp, vertical = 6.dp)
                    .testTag("manual-relay-entry"),
            )
            Row(
                modifier = Modifier.padding(top = 14.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                UiIcon("shield", 14.dp, palette.text3)
                AppText(
                    Loc.t("支持 Tailscale、中继与局域网连接", "Tailscale, relay and LAN supported"),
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
                Loc.t("正在检查局域网并连接电脑…", "Checking local connectivity and connecting…"),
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
    val pendingTotal = RuntimeHelpers.totalPending(state)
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
                        UnreadBadge(
                            count = unread,
                            size = 20.dp,
                            fontSize = 12.sp,
                            background = palette.primarySoft,
                            contentColor = palette.primary,
                            fontWeight = FontWeight.Bold,
                            modifier = Modifier.testTag("unread-badge-total"),
                        )
                    }
                    if (pendingTotal > 0) {
                        RuntimePendingBadge(pendingTotal, Modifier.testTag("runtime-pending-home"))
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
        val topicTab = state.homeFilter == HomeFilter.Topic
        val openTopics = if (topicTab) filtered.filter { it.type == "topic" && it.status != "resolved" } else emptyList()
        val resolvedTopics = if (topicTab) filtered.filter { it.type == "topic" && it.status == "resolved" } else emptyList()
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
                if (topicTab) {
                    if (openTopics.isNotEmpty()) {
                        item(key = "home-section-open") {
                            HomeSectionHeader(
                                Loc.t("进行中 (${openTopics.size})", "In progress (${openTopics.size})"),
                                "home-section-open-title",
                            )
                        }
                        itemsIndexed(openTopics, key = { _, c -> "${c.type}:${c.ref}" }) { index, conv ->
                            Column {
                                if (index > 0) InsetDivider(start = 67.dp, end = 10.dp)
                                ConversationRow(conv, state, vm, ConvAction.Resolve)
                            }
                        }
                    }
                    if (resolvedTopics.isNotEmpty()) {
                        item(key = "home-section-resolved") {
                            HomeSectionHeader(
                                Loc.t("已完成 (${resolvedTopics.size})", "Completed (${resolvedTopics.size})"),
                                "home-section-resolved-title",
                            )
                        }
                        itemsIndexed(resolvedTopics, key = { _, c -> "${c.type}:${c.ref}" }) { index, conv ->
                            Column {
                                if (index > 0) InsetDivider(start = 67.dp, end = 10.dp)
                                ConversationRow(conv, state, vm, ConvAction.Reopen)
                            }
                        }
                    }
                } else {
                    itemsIndexed(filtered, key = { _, c -> "${c.type}:${c.ref}" }) { index, conv ->
                        val action = when {
                            state.homeFilter != HomeFilter.All -> ConvAction.None
                            conv.type != "topic" -> if (conv.hiddenInAll) ConvAction.Unhide else ConvAction.Hide
                            conv.status == "resolved" -> ConvAction.Reopen
                            else -> ConvAction.Resolve
                        }
                        Column {
                            if (index > 0) {
                                InsetDivider(start = 67.dp, end = 10.dp)
                            }
                            ConversationRow(conv, state, vm, action)
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun HomeSectionHeader(text: String, tag: String) {
    val palette = LocalPalette.current
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 10.dp, top = 10.dp, bottom = 4.dp)
            .testTag(tag),
    ) {
        AppText(text, color = palette.text3, size = 12.sp, weight = FontWeight.Medium)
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

private enum class ConvAction { None, Hide, Unhide, Resolve, Reopen }

@Composable
private fun ConversationRow(
    conv: Conversation,
    state: ChatUiState,
    vm: ChatViewModel,
    action: ConvAction = ConvAction.None,
) {
    val palette = LocalPalette.current
    val topicView = if (conv.type == "topic") ChatHelpers.topicOf(state, conv.ref) else null
    val resolved = conv.type == "topic" && conv.status == "resolved"
    val pendingCount = RuntimeHelpers.pendingForConv(state, conv).size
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
                    color = if (resolved) palette.text3 else palette.text,
                    size = 15.5.sp,
                    weight = if (resolved) FontWeight.Medium else FontWeight.SemiBold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (resolved) {
                    TagLabel(Loc.t("已完成", "Done"), "done", Modifier.padding(start = 6.dp))
                }
                if (conv.type != "topic" && conv.hiddenInAll) {
                    TagLabel(Loc.t("已隐藏", "Hidden"), "done", Modifier.padding(start = 6.dp))
                }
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
            if (pendingCount > 0) {
                RuntimePendingBadge(
                    pendingCount,
                    Modifier.testTag("runtime-pending-conv-${conv.type}-${conv.ref}"),
                )
            }
            when {
                conv.unread > 0 -> UnreadBadge(
                    count = conv.unread,
                    size = 18.dp,
                    fontSize = 11.sp,
                    background = palette.red,
                    contentColor = Color.White,
                    modifier = Modifier.testTag("unread-badge-conv-${conv.ref}"),
                )
                conv.verify.isNotEmpty() -> VerifyBadge(conv.verify)
                conv.pinned -> AppText(Loc.t("置顶", "Pinned"), color = palette.text3, size = 10.5.sp)
            }
        }
        if (action != ConvAction.None) {
            val tag = when (action) {
                ConvAction.Hide -> "conv-hide-${conv.type}-${conv.ref}"
                ConvAction.Unhide -> "conv-unhide-${conv.type}-${conv.ref}"
                ConvAction.Resolve -> "conv-resolve-${conv.ref}"
                ConvAction.Reopen -> "conv-reopen-${conv.ref}"
                ConvAction.None -> ""
            }
            val icon = when (action) {
                ConvAction.Reopen, ConvAction.Unhide -> "rotate-back"
                else -> "check"
            }
            val tint = if (action == ConvAction.Reopen || action == ConvAction.Unhide) palette.text3 else palette.text2
            Box(
                modifier = Modifier
                    .size(30.dp)
                    .clip(CircleShape)
                    .background(palette.surface2)
                    .testTag(tag)
                    .tap {
                        when (action) {
                            ConvAction.Hide -> vm.setChannelHiddenInAll(conv, true)
                            ConvAction.Unhide -> vm.setChannelHiddenInAll(conv, false)
                            ConvAction.Resolve -> {
                                if (topicView != null) {
                                    vm.setTopicStatus(topicView.groupId, topicView.rawId, topicView.id, "resolved")
                                } else {
                                    vm.setTopicStatus(conv.channelId, conv.topicRaw, conv.ref, "resolved")
                                }
                            }
                            ConvAction.Reopen -> {
                                if (topicView != null) {
                                    vm.setTopicStatus(topicView.groupId, topicView.rawId, topicView.id, "open")
                                } else {
                                    vm.setTopicStatus(conv.channelId, conv.topicRaw, conv.ref, "open")
                                }
                            }
                            ConvAction.None -> Unit
                        }
                    },
                contentAlignment = Alignment.Center,
            ) {
                UiIcon(icon, if (icon == "check") 15.dp else 14.dp, tint)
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
            Row(
                modifier = Modifier.fillMaxWidth().padding(top = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                AppText(
                    Loc.t("通讯录", "Contacts"),
                    size = 27.sp,
                    weight = FontWeight.Bold,
                    letterSpacing = (-0.4f).sp,
                    modifier = Modifier.weight(1f),
                )
                RoundIconButton(
                    icon = "plus",
                    onClick = { vm.memberActions.openCreateProfile() },
                    tint = palette.primary,
                    background = palette.primarySoft,
                    size = 34.dp,
                    iconSize = 19.dp,
                    modifier = Modifier.testTag("contacts-add-profile"),
                )
            }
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
            contactsManagementItems(state, groups, vm)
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
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    val update = state.update
    DisposableEffect(lifecycleOwner, update.installing, update.verifiedPath) {
        var launched = false
        val observer = LifecycleEventObserver { _, event ->
            if (event == Lifecycle.Event.ON_RESUME && update.installing &&
                update.verifiedPath.isNotEmpty() && !launched
            ) {
                if (context.packageManager.canRequestPackageInstalls()) {
                    launched = true
                    if (installUpdateApk(context, update.verifiedPath)) {
                        vm.setUpdateInstalling(false)
                    } else {
                        vm.reportUpdateInstallFailed()
                    }
                }
            }
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        onDispose { lifecycleOwner.lifecycle.removeObserver(observer) }
    }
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
            SectionLabel(Loc.t("工具", "Tools"))
            ListCard {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .testTag("me-open-quota")
                        .tap { vm.quotaActions.open(Screen.Me) }
                        .padding(horizontal = 14.dp, vertical = 13.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(11.dp),
                ) {
                    Box(
                        modifier = Modifier
                            .size(32.dp)
                            .clip(RoundedCornerShape(9.dp))
                            .background(palette.primarySoft),
                        contentAlignment = Alignment.Center,
                    ) {
                        UiIcon("gauge", 17.dp, palette.primary)
                    }
                    Column(Modifier.weight(1f)) {
                        AppText(Loc.t("订阅与额度", "Quota"), size = 14.5.sp, weight = FontWeight.Medium)
                        val peakHint = state.quota.snapshot?.let { snap ->
                            if (snap.peakKnown) {
                                Loc.t("峰值用量 ${com.codebay.chat.core.QuotaHelpers.formatPercent(snap.peakPercent)}", "Peak usage ${com.codebay.chat.core.QuotaHelpers.formatPercent(snap.peakPercent)}")
                            } else {
                                Loc.t("查看各订阅与自定义来源额度", "View providers and custom sources")
                            }
                        } ?: Loc.t("查看各订阅与自定义来源额度", "View providers and custom sources")
                        AppText(peakHint, size = 12.sp, color = palette.text3)
                    }
                    UiIcon("chevron-right", 16.dp, palette.text3)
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
                    routeLabel(state.route, state.computer, state.variant == Variant.Offline),
                    dotColor = if (state.variant == Variant.Offline) palette.warning else palette.green,
                )
                if (state.route.reason.isNotBlank()) {
                    InsetDivider(start = 14.dp)
                    Column(
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 12.dp),
                        verticalArrangement = Arrangement.spacedBy(3.dp),
                    ) {
                        AppText(
                            Loc.t("线路说明", "Route note"),
                            color = palette.text,
                            size = 14.5.sp,
                            weight = FontWeight.Medium,
                        )
                        AppText(
                            routeReasonLabel(state.route.reason),
                            color = palette.text3,
                            size = 12.5.sp,
                            lineHeight = 18.sp,
                        )
                    }
                }
                InsetDivider(start = 14.dp)
                InfoRow(
                    Loc.t("凭据保存", "Credentials"),
                    Loc.t("系统密钥库加密保存", "Encrypted in system keystore"),
                )
            }
            SectionLabel(Loc.t("线路选择", "Route"), Loc.t("局域网可用时优先直连", "LAN takes priority when reachable"))
            ListCard {
                Row(
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 12.dp),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    for (pref in RoutePreference.entries) {
                        val label = when (pref) {
                            RoutePreference.Auto -> Loc.t("自动", "Auto")
                            RoutePreference.Tailscale -> "Tailscale"
                            RoutePreference.Relay -> Loc.t("中继", "Relay")
                            RoutePreference.Lan -> Loc.t("局域网", "LAN")
                        }
                        val selected = state.routePreference == pref
                        Box(
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(10.dp))
                                .background(if (selected) palette.text else palette.surface2)
                                .clickable { vm.setRoutePreference(pref) }
                                .padding(vertical = 9.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            AppText(
                                label,
                                color = if (selected) palette.bg else palette.text2,
                                size = 12.5.sp,
                                weight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                                maxLines = 1,
                            )
                        }
                    }
                }
            }
            SectionLabel(Loc.t("操作", "Actions"))
            ListCard {
                ActionRow("shield", Loc.t("粘贴配对链接", "Paste pairing link"), false) { vm.openManualRelay() }
                InsetDivider(start = 14.dp)
                ActionRow("refresh", Loc.t("更新代理", "Update proxy"), false) { vm.openUpdateProxy() }
                InsetDivider(start = 14.dp)
                ActionRow("qr", Loc.t("重新配对", "Pair again"), false) { vm.openConfirm(true) }
                InsetDivider(start = 14.dp)
                ActionRow("logout", Loc.t("取消配对", "Unpair"), true) { vm.openConfirm(false) }
            }
            SectionLabel(Loc.t("应用更新", "App updates"), Loc.t("自动检查稳定版本", "Stable releases"))
            ListCard {
                UpdateSection(
                    update = state.update,
                    proxy = state.updateProxy,
                    vm = vm,
                    context = context,
                )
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

private fun connectionLabel(address: String): String {
    if (address.startsWith("https://")) return Loc.t("中继已连接", "Relay connected")
    val host = address.substringBefore(':')
    val lan = host.endsWith(".local") ||
        host.startsWith("10.") ||
        host.startsWith("192.168.") ||
        (host.startsWith("172.") && host.split('.').getOrNull(1)?.toIntOrNull()?.let { it in 16..31 } == true)
    return if (lan) Loc.t("局域网已连接", "LAN connected") else "Tailscale " + Loc.t("已连接", "Connected")
}

@Composable
private fun InfoRow(key: String, value: String, dotColor: Color? = null) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        AppText(key, color = palette.text, size = 14.5.sp, weight = FontWeight.Medium)
        Spacer(Modifier.width(12.dp))
        Row(modifier = Modifier.weight(1f, fill = false), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            if (dotColor != null) {
                Box(Modifier.size(7.dp).clip(CircleShape).background(dotColor))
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
        val enabledMembers = group.memberKeys.map { ChatHelpers.memberOf(state, it) }.filter { it.enabled }
        val enabledCount = enabledMembers.size
        val hosts = enabledMembers.map { it.host }.filter { it.isNotEmpty() }.distinct().joinToString(" / ")
        val groupSubtitle = if (hosts.isEmpty()) {
            "$enabledCount ${Loc.t("位成员", "members")}"
        } else {
            "$enabledCount ${Loc.t("位成员 · ", "members · ")}$hosts"
        }
        NavBar(
            title = group.name,
            subtitle = groupSubtitle,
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
            GroupChatQuickStrip(state, group, vm)
            SearchContextBanner(state, vm)
            ChatBanner(state.variant, state.pageError, vm::retryConnection, vm::openConnect)
            RuntimeBar(state, vm, group.id, route?.topicId.orEmpty())
            if (route != null) {
                MessageArea(state, vm, route, key, "group", Modifier.weight(1f))
                RuntimePendingCards(state, vm, group.id, route.topicId)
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
    val sorted = topics.sortedWith(
        compareByDescending<TopicView> { it.timestamp }.thenBy { it.title.lowercase() },
    )
    val openTopics = sorted.filter { it.status != "resolved" }
    val resolvedTopics = sorted.filter { it.status == "resolved" }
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
        if (openTopics.isNotEmpty()) {
            item(key = "group-topics-open") {
                Box(Modifier.fillMaxWidth().padding(start = 4.dp, top = 6.dp, bottom = 2.dp).testTag("group-topics-open-title")) {
                    AppText(
                        Loc.t("进行中 (${openTopics.size})", "In progress (${openTopics.size})"),
                        color = palette.text3,
                        size = 12.sp,
                        weight = FontWeight.Medium,
                    )
                }
            }
            items(openTopics, key = { it.id }) { topic ->
                TopicCard(topic, state, palette, vm)
            }
        }
        if (resolvedTopics.isNotEmpty()) {
            item(key = "group-topics-resolved") {
                Box(Modifier.fillMaxWidth().padding(start = 4.dp, top = 6.dp, bottom = 2.dp).testTag("group-topics-resolved-title")) {
                    AppText(
                        Loc.t("已完成 (${resolvedTopics.size})", "Completed (${resolvedTopics.size})"),
                        color = palette.text3,
                        size = 12.sp,
                        weight = FontWeight.Medium,
                    )
                }
            }
            items(resolvedTopics, key = { it.id }) { topic ->
                TopicCard(topic, state, palette, vm)
            }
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
    val resolved = topic.status == "resolved"
    val pendingCount = RuntimeHelpers.pendingForTopic(state, topic.groupId, topic.rawId).size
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
            Row(verticalAlignment = Alignment.CenterVertically) {
                AppText(
                    topic.title,
                    color = if (resolved) palette.text3 else palette.text,
                    size = 14.5.sp,
                    weight = if (resolved) FontWeight.Medium else FontWeight.SemiBold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (resolved) {
                    TagLabel(Loc.t("已完成", "Done"), "done", Modifier.padding(start = 6.dp))
                }
            }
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
            if (pendingCount > 0) {
                RuntimePendingBadge(
                    pendingCount,
                    Modifier.testTag("runtime-pending-topic-${topic.id}"),
                )
            }
            when {
                topic.unread > 0 -> UnreadBadge(
                    count = topic.unread,
                    size = 18.dp,
                    fontSize = 11.sp,
                    background = palette.red,
                    contentColor = Color.White,
                    modifier = Modifier.testTag("unread-badge-topic-${topic.id}"),
                )
                topic.verify.isNotEmpty() -> VerifyBadge(topic.verify)
            }
        }
        Box(
            modifier = Modifier
                .size(30.dp)
                .clip(CircleShape)
                .background(palette.surface2)
                .testTag("topic-toggle-${topic.id}")
                .tap {
                    vm.setTopicStatus(
                        topic.groupId,
                        topic.rawId,
                        topic.id,
                        if (resolved) "open" else "resolved",
                    )
                },
            contentAlignment = Alignment.Center,
        ) {
            UiIcon(
                if (resolved) "rotate-back" else "check",
                if (resolved) 14.dp else 15.dp,
                if (resolved) palette.text3 else palette.text2,
            )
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
        val runtimeGroupId = group?.id.orEmpty()
        val runtimeTopicId = topic?.rawId ?: state.topicId
        TopicChatQuickStrip(state, topic, group, vm)
        SearchContextBanner(state, vm)
        ChatBanner(state.variant, state.pageError, vm::retryConnection, vm::openConnect)
        RuntimeBar(state, vm, runtimeGroupId, runtimeTopicId)
        if (route != null && group != null) {
            MessageArea(state, vm, route, key, "group", Modifier.weight(1f))
            RuntimePendingCards(state, vm, runtimeGroupId, runtimeTopicId)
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
        val runtimeGroupId = peer.dmId.orEmpty()
        val runtimeTopicId = route?.topicId.orEmpty()
        SearchContextBanner(state, vm)
        ChatBanner(state.variant, state.pageError, vm::retryConnection, vm::openConnect)
        RuntimeBar(state, vm, runtimeGroupId, runtimeTopicId)
        if (route != null) {
            MessageArea(state, vm, route, chatKey, "dm", Modifier.weight(1f))
            RuntimePendingCards(state, vm, runtimeGroupId, runtimeTopicId)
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
                modifier = Modifier.tap(enabled = !empty) { vm.workspaceActions.createTopic() }.padding(horizontal = 8.dp, vertical = 8.dp),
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
                    keyboardActions = KeyboardActions(onDone = { if (!empty) vm.workspaceActions.createTopic() }),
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
            NewTopicOptionsSection(state, vm)
        }
    }
}

private fun routeLabel(route: RouteStatus, address: String, offline: Boolean): String {
    val name = when (route.mode) {
        RouteMode.LanDirect -> Loc.t("局域网直连", "LAN direct")
        RouteMode.Lan -> Loc.t("局域网", "LAN")
        RouteMode.Tailscale -> "Tailscale"
        RouteMode.Relay -> Loc.t("中继", "Relay")
        RouteMode.None -> return if (offline) Loc.t("离线", "Offline") else connectionLabel(address)
    }
    return if (offline) Loc.t("离线 · $name", "Offline · $name")
    else Loc.t("$name 已连接", "$name connected")
}

private fun routeReasonLabel(reason: String): String = when (reason) {
    "unsupported" -> Loc.t(
        "当前电脑版本不支持局域网直连，继续使用当前线路。",
        "This desktop version does not support direct LAN yet; staying on the current route.",
    )
    "probe_failed" -> Loc.t(
        "局域网直连探测失败，稍后自动重试，已保留当前线路。",
        "Direct LAN probe failed. Retrying automatically; the current route stays active.",
    )
    "route_unavailable" -> Loc.t(
        "所选线路当前不可用，请切换回自动或另一个线路。",
        "The selected route is unavailable; switch back to Auto or another route.",
    )
    "disconnected" -> Loc.t(
        "局域网连接中断，已回退到中继或原线路。",
        "Direct LAN connection dropped; fell back to the relay or previous route.",
    )
    "auth_rejected" -> Loc.t(
        "局域网直连认证未通过，已保留原线路。",
        "Direct LAN authentication was rejected; staying on the previous route.",
    )
    else -> Loc.t("已回退到可用线路。", "Fell back to an available route.")
}

private fun installUpdateApk(context: Context, path: String): Boolean {
    val file = File(path)
    if (!file.isFile) return false
    return runCatching {
        val uri = FileProvider.getUriForFile(context, "${context.packageName}.updateprovider", file)
        val intent = Intent(Intent.ACTION_VIEW)
            .setDataAndType(uri, "application/vnd.android.package-archive")
            .addFlags(Intent.FLAG_GRANT_READ_URI_PERMISSION or Intent.FLAG_ACTIVITY_NEW_TASK)
        context.startActivity(intent)
        true
    }.getOrDefault(false)
}

private fun updateErrorMessage(kind: String, detail: String): String = when (kind) {
    "" -> ""
    "network" -> Loc.t(
        "网络不可用或检查更新失败，请检查网络后重试。",
        "Network unavailable or update check failed. Check your connection and retry.",
    )
    "notfound" -> Loc.t(
        "未找到更新清单，请稍后重试。",
        "Update manifest not found. Try again later.",
    )
    "manifestinvalid" -> Loc.t(
        "更新清单格式无效。",
        "Invalid update manifest.",
    )
    "checksum" -> Loc.t(
        "安装包校验失败，请重试。",
        "APK checksum verification failed. Try again.",
    )
    "packageinvalid" -> if (detail == "install_failed") {
        Loc.t(
            "无法启动系统安装程序，请确认允许安装未知应用后重试。",
            "Cannot start the system installer. Allow installing unknown apps and retry.",
        )
    } else {
        Loc.t(
            "更新包与当前应用不匹配或版本无效，已拒绝安装。",
            "The update package does not match this app or its version is invalid; installation was refused.",
        )
    }
    "signatureinvalid" -> Loc.t(
        "安装包签名与当前应用不一致，无法覆盖安装。调试版与正式版不能互相更新，请使用相同签名的安装包。",
        "Signature mismatch: this update is signed with a different key from the installed app. Debug and release builds cannot update each other. Install a build with the same signature.",
    )
    "download" -> Loc.t(
        "下载失败，请检查网络后重试。",
        "Download failed. Check your connection and retry.",
    )
    "cancelled" -> ""
    else -> Loc.t("更新失败，请重试。", "Update failed. Try again.")
}

@Composable
private fun UpdateSection(
    update: UpdateUiState,
    proxy: UpdateProxyConfig,
    vm: ChatViewModel,
    context: Context,
) {
    val palette = LocalPalette.current
    val info = update.info
    val error = updateErrorMessage(update.errorKind, update.errorDetail)
    Column(
        modifier = Modifier.fillMaxWidth().padding(14.dp).testTag("update-section"),
        verticalArrangement = Arrangement.spacedBy(9.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.SpaceBetween,
        ) {
            AppText(Loc.t("当前版本", "Current version"), color = palette.text3, size = 12.5.sp)
            AppText(BuildConfig.VERSION_NAME, color = palette.text2, size = 13.sp, weight = FontWeight.Medium)
        }
        AppText(
            Loc.t("更新代理：", "Update proxy: ") + UpdateProxy.label(proxy.source, proxy.customProxy),
            color = palette.text3,
            size = 12.sp,
            lineHeight = 17.sp,
        )
        if (update.checking) {
            AppText(Loc.t("正在检查更新…", "Checking for updates…"), color = palette.text2, size = 13.sp)
        }
        if (info != null) {
            HLine()
            AppText(
                Loc.t("发现新版本 ", "New version ") + info.version,
                color = palette.text,
                size = 15.sp,
                weight = FontWeight.SemiBold,
            )
            if (info.notes.isNotBlank()) {
                AppText(
                    info.notes.trim(),
                    color = palette.text2,
                    size = 13.sp,
                    lineHeight = 19.sp,
                    maxLines = 8,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (error.isNotBlank()) {
            AppText(error, color = palette.red, size = 12.5.sp, lineHeight = 18.sp)
        }
        if (update.installing) {
            AppText(
                Loc.t("等待系统安装确认…", "Waiting for system install confirmation…"),
                color = palette.text3,
                size = 12.5.sp,
            )
        }
        if (update.downloading) {
            val percent = if (update.progress >= 0f) {
                "${(update.progress * 100f).toInt().coerceIn(0, 100)}%"
            } else {
                Loc.t("准备中…", "Preparing…")
            }
            AppText(
                Loc.t("正在下载 ", "Downloading ") + percent,
                color = palette.text2,
                size = 13.sp,
            )
            if (update.progress >= 0f) {
                Box(
                    Modifier.fillMaxWidth().height(4.dp).clip(CircleShape).background(palette.surface2),
                ) {
                    if (update.progress > 0f) {
                        Box(
                            Modifier
                                .fillMaxWidth(update.progress.coerceIn(0f, 1f))
                                .height(4.dp)
                                .clip(CircleShape)
                                .background(palette.primary),
                        )
                    }
                }
            }
            PrimaryButton(
                Loc.t("取消下载", "Cancel download"),
                vm::cancelUpdate,
                modifier = Modifier.fillMaxWidth(),
                height = 40.dp,
            )
        } else {
            if (update.ready) {
                PrimaryButton(
                    if (update.installing) Loc.t("继续安装", "Continue install") else Loc.t("安装更新", "Install update"),
                    {
                        val path = update.verifiedPath
                        if (path.isNotEmpty()) {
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
                    },
                    modifier = Modifier.fillMaxWidth(),
                    height = 40.dp,
                )
            } else if (info != null) {
                PrimaryButton(
                    if (update.errorKind.isNotEmpty()) Loc.t("重试下载", "Retry download") else Loc.t("下载更新", "Download update"),
                    vm::downloadUpdate,
                    modifier = Modifier.fillMaxWidth(),
                    enabled = !update.checking,
                    height = 40.dp,
                )
            }
            PrimaryButton(
                when {
                    update.checking -> Loc.t("检查中…", "Checking…")
                    info == null && update.errorKind.isNotEmpty() -> Loc.t("重试检查", "Retry check")
                    else -> Loc.t("检查更新", "Check for updates")
                },
                { vm.checkUpdate(true) },
                modifier = Modifier.fillMaxWidth(),
                enabled = !update.checking,
                height = 40.dp,
            )
        }
    }
}

@Composable
private fun RelayTextField(
    label: String,
    value: String,
    placeholder: String,
    tag: String,
    onValueChange: (String) -> Unit,
    enabled: Boolean,
    keyboardType: KeyboardType = KeyboardType.Text,
    maxLength: Int = 512,
) {
    val palette = LocalPalette.current
    Column(modifier = Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(6.dp)) {
        AppText(label, color = palette.text2, size = 12.5.sp, weight = FontWeight.Medium)
        BasicTextField(
            value = value,
            onValueChange = { raw ->
                if (raw.length <= maxLength) onValueChange(raw)
            },
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(12.dp))
                .background(if (enabled) palette.surface2 else palette.surface)
                .padding(horizontal = 12.dp, vertical = 11.dp)
                .testTag(tag),
            enabled = enabled,
            textStyle = TextStyle(
                color = if (enabled) palette.text else palette.text3,
                fontSize = 14.5.sp,
            ),
            cursorBrush = SolidColor(palette.primary),
            singleLine = true,
            keyboardOptions = KeyboardOptions(keyboardType = keyboardType, imeAction = ImeAction.Next),
            decorationBox = { inner ->
                Box {
                    if (value.isEmpty()) {
                        AppText(
                            placeholder,
                            color = palette.text3,
                            size = 14.5.sp,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    inner()
                }
            },
        )
    }
}

@Composable
private fun FormHeader(title: String, onBack: () -> Unit) {
    val palette = LocalPalette.current
    Box(
        Modifier.fillMaxWidth().height(56.dp).background(palette.bg),
    ) {
        AppText(
            Loc.t("取消", "Cancel"),
            color = palette.text2,
            size = 14.5.sp,
            weight = FontWeight.Medium,
            modifier = Modifier
                .align(Alignment.CenterStart)
                .tap { onBack() }
                .padding(horizontal = 18.dp, vertical = 8.dp),
        )
        AppText(
            title,
            size = 16.sp,
            weight = FontWeight.SemiBold,
            modifier = Modifier.align(Alignment.Center),
        )
    }
}

@Composable
fun ManualRelayScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    var link by remember { mutableStateOf("") }
    Column(
        Modifier.fillMaxSize().background(palette.grouped).testTag("screen-manual-relay"),
    ) {
        FormHeader(Loc.t("粘贴配对链接", "Paste pairing link"), vm::goBack)
        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(start = 14.dp, end = 14.dp, top = 16.dp, bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(16.dp))
                    .background(palette.surface)
                    .border(Dp.Hairline, palette.line, RoundedCornerShape(16.dp))
                    .padding(14.dp),
                verticalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                AppText(
                    Loc.t("在电脑端打开手机配对", "Open phone pairing on your computer"),
                    size = 14.5.sp,
                    weight = FontWeight.SemiBold,
                )
                AppText(
                    Loc.t(
                        "选择局域网、Tailscale 或中继，按提示配置后点击“复制配对链接”。保持配对面板打开，将链接粘贴到下方。",
                        "Choose LAN, Tailscale or relay, follow the setup instructions and copy the pairing link. Keep the panel open and paste the link below.",
                    ),
                    color = palette.text3,
                    size = 12.5.sp,
                    lineHeight = 19.sp,
                )
            }
            RelayTextField(
                label = Loc.t("配对链接", "Pairing link"),
                value = link,
                placeholder = "codebay://pair#…",
                tag = "pairing-link",
                onValueChange = {
                    link = it
                    vm.clearManualRelayError()
                },
                enabled = !state.manualRelayBusy,
                maxLength = 768,
                keyboardType = KeyboardType.Uri,
            )
            if (state.manualRelayError.isNotEmpty()) {
                AppText(
                    state.manualRelayError,
                    color = palette.red,
                    size = 12.5.sp,
                    lineHeight = 18.sp,
                    modifier = Modifier.testTag("manual-relay-error"),
                )
            }
            PrimaryButton(
                if (state.manualRelayBusy) Loc.t("连接中…", "Connecting…") else Loc.t("连接并配对", "Pair & connect"),
                { vm.submitQr(link.trim()) },
                modifier = Modifier.fillMaxWidth(),
                enabled = !state.manualRelayBusy && link.isNotBlank(),
                height = 44.dp,
            )
            AppText(
                Loc.t(
                    "链接仅可使用一次，请勿转发。只粘贴自己电脑生成的链接，无需输入服务器密钥。",
                    "Keep this one-time link private. Only paste links from your own computer. No server key is needed.",
                ),
                color = palette.text3,
                size = 11.5.sp,
                lineHeight = 18.sp,
                modifier = Modifier.padding(horizontal = 4.dp),
            )
        }
    }
}

@Composable
private fun ProxyOption(
    label: String,
    subtitle: String,
    selected: Boolean,
    tag: String,
    onSelect: () -> Unit,
) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .tap { onSelect() }
            .padding(horizontal = 14.dp, vertical = 12.dp)
            .testTag(tag),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(
            Modifier
                .size(18.dp)
                .clip(CircleShape)
                .border(1.5.dp, if (selected) palette.primary else palette.line, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            if (selected) {
                Box(Modifier.size(10.dp).clip(CircleShape).background(palette.primary))
            }
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            AppText(label, color = palette.text, size = 14.5.sp, weight = FontWeight.Medium)
            if (subtitle.isNotEmpty()) {
                AppText(subtitle, color = palette.text3, size = 11.5.sp, lineHeight = 16.sp)
            }
        }
    }
}

@Composable
fun UpdateProxyScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    var source by remember { mutableStateOf(state.updateProxy.source) }
    var custom by remember { mutableStateOf(state.updateProxy.customProxy) }
    var error by remember { mutableStateOf("") }
    Column(
        Modifier.fillMaxSize().background(palette.grouped).testTag("screen-update-proxy"),
    ) {
        FormHeader(Loc.t("更新代理", "Update proxy"), vm::goBack)
        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(start = 14.dp, end = 14.dp, top = 16.dp, bottom = 24.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            AppText(
                Loc.t(
                    "版本查询和安装包下载都会使用所选代理。自动模式按内置镜像顺序尝试，失败后直连 GitHub。",
                    "Both version checks and APK downloads use the selected proxy. Auto tries built-in mirrors in order, then connects to GitHub directly.",
                ),
                color = palette.text3,
                size = 12.5.sp,
                lineHeight = 19.sp,
                modifier = Modifier.padding(horizontal = 4.dp),
            )
            ListCard {
                ProxyOption(
                    label = Loc.t("自动", "Auto"),
                    subtitle = Loc.t("内置镜像优先，最后直连", "Built-in mirrors first, then direct"),
                    selected = source == UpdateProxy.SOURCE_AUTO,
                    tag = "proxy-auto",
                ) {
                    source = UpdateProxy.SOURCE_AUTO
                    error = ""
                }
                InsetDivider(start = 14.dp)
                ProxyOption(
                    label = Loc.t("直连", "Direct"),
                    subtitle = Loc.t("不经过任何代理", "No proxy"),
                    selected = source == UpdateProxy.SOURCE_DIRECT,
                    tag = "proxy-direct",
                ) {
                    source = UpdateProxy.SOURCE_DIRECT
                    error = ""
                }
                UpdateProxy.builtin.forEach { mirror ->
                    InsetDivider(start = 14.dp)
                    ProxyOption(
                        label = mirror.label,
                        subtitle = mirror.base,
                        selected = source == mirror.id,
                        tag = "proxy-${mirror.id}",
                    ) {
                        source = mirror.id
                        error = ""
                    }
                }
                InsetDivider(start = 14.dp)
                ProxyOption(
                    label = Loc.t("自定义 HTTPS 前缀", "Custom HTTPS prefix"),
                    subtitle = Loc.t("例如 https://mirror.example.com/", "e.g. https://mirror.example.com/"),
                    selected = source == UpdateProxy.SOURCE_CUSTOM,
                    tag = "proxy-custom",
                ) {
                    source = UpdateProxy.SOURCE_CUSTOM
                    error = ""
                }
            }
            if (source == UpdateProxy.SOURCE_CUSTOM) {
                RelayTextField(
                    label = Loc.t("自定义代理地址", "Custom proxy address"),
                    value = custom,
                    placeholder = "https://mirror.example.com/",
                    tag = "proxy-custom-input",
                    onValueChange = {
                        custom = it
                        error = ""
                    },
                    enabled = true,
                    keyboardType = KeyboardType.Uri,
                )
            }
            if (error.isNotEmpty()) {
                AppText(
                    error,
                    color = palette.red,
                    size = 12.5.sp,
                    lineHeight = 18.sp,
                    modifier = Modifier.testTag("proxy-error"),
                )
            }
            PrimaryButton(
                Loc.t("保存", "Save"),
                {
                    if (vm.setUpdateProxy(source, custom)) {
                        vm.goBack()
                    } else {
                        error = Loc.t(
                            "请输入有效的 HTTPS 代理地址，不能包含查询参数、片段或用户信息。",
                            "Enter a valid HTTPS proxy address without query, fragment or user info.",
                        )
                    }
                },
                modifier = Modifier.fillMaxWidth(),
                height = 44.dp,
            )
        }
    }
}
