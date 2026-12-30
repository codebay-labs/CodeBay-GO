package com.codebay.chat

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import androidx.core.app.NotificationCompat
import androidx.core.app.ServiceCompat
import androidx.core.content.ContextCompat
import com.codebay.chat.core.BackgroundSyncHost
import com.codebay.chat.core.Loc

/** Lightweight dataSync foreground service that keeps polling active while backgrounded. */
class BackgroundSyncService : Service() {
    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        activeInstance = this
        ensureChannel()
        if (!startForegroundCompat(desiredRunningCount)) {
            desiredActive = false
            stopSelf()
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        ensureChannel()
        if (!startForegroundCompat(desiredRunningCount)) {
            desiredActive = false
            stopSelf()
            return START_NOT_STICKY
        }
        if (!desiredActive) {
            stopGracefully()
        }
        return START_NOT_STICKY
    }

    override fun onTimeout(startId: Int, fgsType: Int) {
        desiredActive = false
        desiredRunningCount = 0
        onSystemTimeout?.invoke()
        stopGracefully()
    }

    override fun onTaskRemoved(rootIntent: Intent?) {
        desiredActive = false
        desiredRunningCount = 0
        stopGracefully()
        super.onTaskRemoved(rootIntent)
    }

    override fun onDestroy() {
        if (activeInstance === this) activeInstance = null
        super.onDestroy()
    }

    private fun startForegroundCompat(runningCount: Int): Boolean = runCatching {
        val type = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            ServiceInfo.FOREGROUND_SERVICE_TYPE_DATA_SYNC
        } else {
            0
        }
        ServiceCompat.startForeground(this, NOTIF_ID, buildNotification(runningCount), type)
    }.isSuccess

    fun updateNotification(runningCount: Int) {
        runCatching {
            val manager = getSystemService(NotificationManager::class.java) ?: return
            manager.notify(NOTIF_ID, buildNotification(runningCount))
        }
    }

    fun stopGracefully() {
        runCatching { ServiceCompat.stopForeground(this, ServiceCompat.STOP_FOREGROUND_REMOVE) }
        stopSelf()
    }

    private fun ensureChannel() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val manager = getSystemService(NotificationManager::class.java) ?: return
        if (manager.getNotificationChannel(CHANNEL_ID) != null) return
        val channel = NotificationChannel(
            CHANNEL_ID,
            Loc.t("后台同步", "Background sync"),
            NotificationManager.IMPORTANCE_LOW,
        ).apply {
            setShowBadge(false)
            enableVibration(false)
            setSound(null, null)
            description = Loc.t(
                "切到其他应用时保持运行中的会话同步",
                "Keep active chats synced while in the background",
            )
        }
        manager.createNotificationChannel(channel)
    }

    private fun buildNotification(runningCount: Int): Notification {
        val launchIntent = Intent(this, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        val pendingIntent = PendingIntent.getActivity(
            this,
            0,
            launchIntent,
            PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT,
        )
        val text = if (runningCount > 0) {
            Loc.t(
                "正在后台同步 · $runningCount 个成员运行中",
                "Syncing in background · $runningCount running",
            )
        } else {
            Loc.t("正在后台保持会话同步", "Keeping chats synced in background")
        }
        return NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(android.R.drawable.stat_notify_sync)
            .setContentTitle("CodeBay")
            .setContentText(text)
            .setOngoing(true)
            .setSilent(true)
            .setOnlyAlertOnce(true)
            .setCategory(NotificationCompat.CATEGORY_SERVICE)
            .setPriority(NotificationCompat.PRIORITY_LOW)
            .setContentIntent(pendingIntent)
            .build()
    }

    companion object {
        const val CHANNEL_ID = "codebay_background_sync"
        const val NOTIF_ID = 4102

        @Volatile
        var desiredActive: Boolean = false

        @Volatile
        var desiredRunningCount: Int = 0

        @Volatile
        var activeInstance: BackgroundSyncService? = null

        @Volatile
        var onSystemTimeout: (() -> Unit)? = null
    }
}

class AndroidBackgroundSyncHost(context: Context) : BackgroundSyncHost {
    private val appContext = context.applicationContext

    override fun setKeepAlive(active: Boolean, runningCount: Int) {
        if (active) {
            val existing = BackgroundSyncService.activeInstance
            if (BackgroundSyncService.desiredActive && existing != null) {
                if (runningCount != BackgroundSyncService.desiredRunningCount) {
                    BackgroundSyncService.desiredRunningCount = runningCount
                    existing.updateNotification(runningCount)
                }
                return
            }
            BackgroundSyncService.desiredActive = true
            BackgroundSyncService.desiredRunningCount = runningCount
            val started = runCatching {
                ContextCompat.startForegroundService(
                    appContext,
                    Intent(appContext, BackgroundSyncService::class.java),
                )
            }.isSuccess
            if (!started) {
                BackgroundSyncService.desiredActive = false
                BackgroundSyncService.desiredRunningCount = 0
            }
        } else {
            BackgroundSyncService.desiredActive = false
            BackgroundSyncService.desiredRunningCount = 0
            BackgroundSyncService.activeInstance?.stopGracefully()
        }
    }
}
