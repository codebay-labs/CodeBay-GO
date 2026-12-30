package com.codebay.chat.core

/** Host hook that starts/stops a lightweight keep-alive service while syncing in the background. */
interface BackgroundSyncHost {
    fun setKeepAlive(active: Boolean, runningCount: Int)
}

/** Pure policy deciding when to keep syncing in the background and which poll cadence to use. */
object BackgroundSyncPolicy {
    const val FOREGROUND_ACTIVE_POLL_MS = 1200L
    const val FOREGROUND_IDLE_POLL_MS = 2500L
    const val BACKGROUND_ACTIVE_POLL_MS = 2500L
    const val BACKGROUND_GRACE_POLL_MS = 4000L
    const val BACKGROUND_SLEEP_POLL_MS = 5000L
    const val BACKGROUND_IDLE_GRACE_MS = 3 * 60_000L
    const val BACKGROUND_MAX_ACTIVE_MS = 30 * 60_000L

    fun runningWorkCount(state: ChatUiState): Int {
        val runningMembers = HashSet<String>()
        var snapshotMax = 0
        for (snapshot in state.runtime.snapshots.values) {
            if (snapshot.runningCount > snapshotMax) snapshotMax = snapshot.runningCount
            for ((topicId, topic) in snapshot.topics) {
                for ((memberId, member) in topic.members) {
                    if (member.state == "running") {
                        runningMembers.add("$topicId\u0000$memberId")
                    }
                }
            }
        }
        val runtimeRunning = maxOf(runningMembers.size, snapshotMax)
        var pageRunning = state.sending.size
        for (page in state.pages.values) {
            for (msg in page.list) {
                if (msg.status == "running") pageRunning += 1
            }
        }
        return maxOf(runtimeRunning, pageRunning)
    }

    fun hasActiveWork(state: ChatUiState): Boolean {
        if (runningWorkCount(state) > 0) return true
        if (state.pendingMessages.values.any { it.isNotEmpty() }) return true
        return state.runtime.snapshots.values.any { snap ->
            snap.pending.isNotEmpty() || snap.topics.values.any { topic ->
                topic.members.values.any { it.queued > 0 }
            }
        }
    }

    fun shouldSyncInBackground(
        active: Boolean,
        unpairing: Boolean,
        enabled: Boolean,
        backgroundSince: Long,
        lastActiveWorkAt: Long,
        hasActiveWork: Boolean,
        now: Long,
    ): Boolean {
        if (!active || unpairing || !enabled || backgroundSince <= 0L) return false
        if (now - backgroundSince >= BACKGROUND_MAX_ACTIVE_MS) return false
        if (hasActiveWork) return true
        val idleBase = maxOf(backgroundSince, lastActiveWorkAt)
        return now - idleBase < BACKGROUND_IDLE_GRACE_MS
    }

    fun pollIntervalMs(
        foreground: Boolean,
        backgroundSyncActive: Boolean,
        hasActiveWork: Boolean,
    ): Long = when {
        foreground && hasActiveWork -> FOREGROUND_ACTIVE_POLL_MS
        foreground -> FOREGROUND_IDLE_POLL_MS
        backgroundSyncActive && hasActiveWork -> BACKGROUND_ACTIVE_POLL_MS
        backgroundSyncActive -> BACKGROUND_GRACE_POLL_MS
        else -> BACKGROUND_SLEEP_POLL_MS
    }
}
