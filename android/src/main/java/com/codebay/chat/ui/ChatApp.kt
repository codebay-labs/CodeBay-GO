package com.codebay.chat.ui

import android.app.Activity
import android.content.Context
import android.graphics.drawable.ColorDrawable
import android.net.ConnectivityManager
import android.net.Network
import android.os.Handler
import android.os.Looper
import androidx.activity.ComponentActivity
import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalView
import androidx.lifecycle.Lifecycle
import androidx.lifecycle.LifecycleEventObserver
import androidx.lifecycle.compose.LocalLifecycleOwner
import androidx.core.view.WindowCompat
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Screen
import com.codebay.chat.core.ThemeMode
import com.codebay.chat.core.Variant

@Composable
fun ChatApp(vm: ChatViewModel, activity: ComponentActivity) {
    val state = vm.state
    val dark = state.themeMode.isDark(isSystemInDarkTheme())
    val palette = if (dark) DarkPalette else LightPalette
    val darkSystemBars = dark || state.screen == Screen.Scan
    val view = LocalView.current
    val lifecycleOwner = LocalLifecycleOwner.current

    SideEffect {
        WindowCompat.setDecorFitsSystemWindows(activity.window, false)
        val controller = WindowCompat.getInsetsController(activity.window, view)
        controller.isAppearanceLightStatusBars = !darkSystemBars
        controller.isAppearanceLightNavigationBars = !darkSystemBars
        val background = if (state.screen == Screen.Scan) {
            Color(0xFF0B0B0D)
        } else {
            palette.bg
        }
        activity.window.setBackgroundDrawable(ColorDrawable(background.toArgb()))
    }

    DisposableEffect(lifecycleOwner) {
        val observer = LifecycleEventObserver { _, event ->
            when (event) {
                Lifecycle.Event.ON_START -> vm.onForegroundChanged(true)
                Lifecycle.Event.ON_RESUME -> vm.onResumed()
                Lifecycle.Event.ON_PAUSE -> vm.onPrepareBackground()
                Lifecycle.Event.ON_STOP -> vm.onForegroundChanged(false)
                else -> Unit
            }
        }
        lifecycleOwner.lifecycle.addObserver(observer)
        if (lifecycleOwner.lifecycle.currentState.isAtLeast(Lifecycle.State.STARTED)) {
            vm.onForegroundChanged(true)
        }
        onDispose {
            lifecycleOwner.lifecycle.removeObserver(observer)
            vm.onForegroundChanged(false)
        }
    }

    DisposableEffect(activity) {
        val manager = activity.applicationContext.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager
        val main = Handler(Looper.getMainLooper())
        val callback = object : ConnectivityManager.NetworkCallback() {
            override fun onAvailable(network: Network) {
                main.post { vm.onNetworkChanged(true) }
            }

            override fun onLost(network: Network) {
                main.post { vm.onNetworkChanged(false) }
            }
        }
        val registered = manager?.let {
            runCatching { it.registerDefaultNetworkCallback(callback) }.isSuccess
        } ?: false
        onDispose {
            if (registered) {
                runCatching { manager?.unregisterNetworkCallback(callback) }
            }
        }
    }

    BackHandler(enabled = true) {
        if (!vm.goBack()) activity.moveTaskToBack(true)
    }

    UpdateInstallEffect(vm, state.update)

    CodeBayTheme(state.themeMode) {
        Box(
            modifier = Modifier
                .fillMaxSize()
                .background(
                    if (state.screen == Screen.Scan) Color(0xFF0B0B0D)
                    else palette.bg,
                )
                .windowInsetsPadding(WindowInsets.safeDrawing),
        ) {
            when (state.screen) {
                Screen.Connect -> ConnectScreen(state, vm)
                Screen.Scan -> ScanScreen(vm)
                Screen.Pairing -> PairingScreen(vm)
                Screen.Denied -> DeniedScreen(vm)
                Screen.Failed -> FailedScreen(vm)
                Screen.Home, Screen.Contacts, Screen.Me -> Column(Modifier.fillMaxSize()) {
                    Box(Modifier.weight(1f)) {
                        when (state.screen) {
                            Screen.Home -> HomeScreen(state, vm)
                            Screen.Contacts -> ContactsScreen(state, vm)
                            else -> MeScreen(state, vm)
                        }
                    }
                    TabBar(state, vm)
                }
                Screen.Group -> GroupScreen(state, vm)
                Screen.TopicChat -> TopicChatScreen(state, vm)
                Screen.DmChat -> DmChatScreen(state, vm)
                Screen.NewTopic -> NewTopicScreen(state, vm)
                Screen.FilePreview -> FilePreviewScreen(state, vm)
                Screen.AppSettings -> AppSettingsScreen(state, vm)
                Screen.ConnectionSettings -> ConnectionSettingsScreen(state, vm)
                Screen.AboutUpdate -> AboutUpdateScreen(state, vm)
                Screen.ManualRelay -> ManualRelayScreen(state, vm)
                Screen.UpdateProxy -> UpdateProxyScreen(state, vm)
                Screen.ProfileDetail -> ProfileDetailScreen(state, vm)
                Screen.MemberEditor -> MemberEditorScreen(state, vm)
                Screen.GroupSettings -> GroupSettingsScreen(state, vm)
                Screen.TopicSettings -> TopicSettingsScreen(state, vm)
                Screen.MessageSearch -> MessageSearchScreen(state, vm)
                Screen.WorkspaceOutputs -> WorkspaceOutputsScreen(state, vm)
                Screen.SnapshotDiff -> SnapshotDiffScreen(state, vm)
                Screen.Quota -> QuotaScreen(state, vm)
                Screen.Deliverables -> DeliverablesScreen(state, vm)
                Screen.GroupKnowledge -> GroupKnowledgeScreen(state, vm)
                Screen.DeliverableDetail -> DeliverableDetailScreen(state, vm)
                Screen.DeliverablePreview -> DeliverablePreviewScreen(state, vm)
            }
            OverlayHost(state, vm)
            MemberManagementOverlayHost(state, vm)
            RuntimeOverlayHost(state, vm)
            WorkspaceManageOverlayHost(state, vm)
            QuotaOverlayHost(state, vm)
            ToastHost(state, vm)
        }
    }
}
