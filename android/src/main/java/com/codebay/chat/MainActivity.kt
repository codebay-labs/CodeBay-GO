package com.codebay.chat

import android.os.Build
import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.enableEdgeToEdge
import androidx.activity.compose.setContent
import androidx.lifecycle.ViewModelProvider
import androidx.core.view.WindowCompat
import com.codebay.chat.core.AndroidApkInspector
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.FileCacheStore
import com.codebay.chat.core.LanDiscovery
import com.codebay.chat.ui.AppAssets
import com.codebay.chat.ui.BrandStartup
import com.codebay.chat.ui.ChatApp
import java.io.File

class MainActivity : ComponentActivity() {
    private val vm: ChatViewModel by lazy {
        ViewModelProvider(
            this,
            ChatViewModel.Factory(
                getSharedPreferences("appearance", MODE_PRIVATE),
                KeystoreSessionStore(applicationContext),
                FileCacheStore(applicationContext),
                LanDiscovery(applicationContext),
                File(applicationContext.cacheDir, "updates"),
                AndroidApkInspector(applicationContext),
                AndroidBackgroundSyncHost(applicationContext),
            ),
        )[ChatViewModel::class.java]
    }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        AppAssets.init(applicationContext)
        enableEdgeToEdge()
        // The branded splash uses the Night dark surface; ChatApp restores
        // the selected theme and system bars immediately after local startup.
        WindowCompat.getInsetsController(window, window.decorView).apply {
            isAppearanceLightStatusBars = false
            isAppearanceLightNavigationBars = false
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) {
            // The launcher shows the new adaptive icon; hand off to the
            // full branded composition as soon as the system allows drawing.
            splashScreen.setOnExitAnimationListener { it.remove() }
        }
        setContent {
            BrandStartup(initialize = { vm }) { ready ->
                ChatApp(ready, this)
            }
        }
    }
}
