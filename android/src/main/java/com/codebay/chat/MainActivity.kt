package com.codebay.chat

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.enableEdgeToEdge
import androidx.activity.compose.setContent
import androidx.lifecycle.ViewModelProvider
import com.codebay.chat.core.AndroidApkInspector
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.FileCacheStore
import com.codebay.chat.core.LanDiscovery
import com.codebay.chat.ui.AppAssets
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
        setContent {
            ChatApp(vm, this)
        }
    }
}
