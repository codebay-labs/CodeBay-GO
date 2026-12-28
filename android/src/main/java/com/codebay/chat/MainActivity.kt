package com.codebay.chat

import android.os.Bundle
import androidx.activity.ComponentActivity
import androidx.activity.enableEdgeToEdge
import androidx.activity.compose.setContent
import androidx.lifecycle.ViewModelProvider
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.ui.AppAssets
import com.codebay.chat.ui.ChatApp

class MainActivity : ComponentActivity() {
    private val vm: ChatViewModel by lazy {
        ViewModelProvider(
            this,
            ChatViewModel.Factory(
                getSharedPreferences("appearance", MODE_PRIVATE),
                KeystoreSessionStore(applicationContext),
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
