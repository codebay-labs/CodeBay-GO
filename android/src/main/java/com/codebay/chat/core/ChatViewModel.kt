package com.codebay.chat.core

import android.content.SharedPreferences
import android.os.Handler
import android.os.Looper
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.setValue
import androidx.lifecycle.ViewModel
import androidx.lifecycle.ViewModelProvider
import androidx.lifecycle.viewModelScope
import com.codebay.chat.Bridge
import com.codebay.chat.BuildConfig
import com.codebay.chat.HttpFailure
import com.codebay.chat.PairingProof
import com.codebay.chat.PairRoute
import com.codebay.chat.PairRouteKind
import com.codebay.chat.RelayE2ee
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineDispatcher
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.File
import kotlin.math.min

internal interface PairingOperations {
    fun pairQr(qr: String, proof: PairingProof?): Bridge
    fun pairLan(endpoint: String, password: String, fingerprint: String, proof: PairingProof?): Bridge
}

private object BridgePairingOperations : PairingOperations {
    override fun pairQr(qr: String, proof: PairingProof?): Bridge = Bridge.pair(qr, proof)

    override fun pairLan(endpoint: String, password: String, fingerprint: String, proof: PairingProof?): Bridge =
        Bridge.pairLan(endpoint, password, fingerprint, proof)
}

internal fun sortConvs(list: List<Conversation>): List<Conversation> =
    list.sortedWith(
        compareByDescending<Conversation> { it.timestamp }
            .thenBy { it.title.lowercase() },
    )

internal fun sortTopics(list: List<TopicView>): List<TopicView> =
    list.sortedWith(
        compareByDescending<TopicView> { it.timestamp }
            .thenBy { it.title.lowercase() },
    )

class ChatViewModel internal constructor(
    private val prefs: SharedPreferences,
    private val sessions: SessionStore,
    private val cache: CacheStore?,
    private val lan: LanDiscovery?,
    private val updateDir: File?,
    private val apkInspector: ApkInspector?,
    private val updateHttp: UpdateHttpClient,
    private val transport: ChatTransport,
    private val pairing: PairingOperations,
    private val mainPost: ((() -> Unit) -> Unit)?,
    private val ioDispatcher: CoroutineDispatcher,
    private val unpairRemote: (suspend () -> Unit)?,
    private val backgroundSyncHost: BackgroundSyncHost? = null,
    private val clock: () -> Long = System::currentTimeMillis,
) : ViewModel() {
    constructor(
        prefs: SharedPreferences,
        sessions: SessionStore,
        cache: CacheStore? = null,
        lan: LanDiscovery? = null,
        updateDir: File? = null,
        apkInspector: ApkInspector? = null,
        backgroundSyncHost: BackgroundSyncHost? = null,
        updateHttp: UpdateHttpClient = HttpUpdateClient(),
    ) : this(
        prefs,
        sessions,
        cache,
        lan,
        updateDir,
        apkInspector,
        updateHttp,
        BridgeTransport,
        BridgePairingOperations,
        null,
        Dispatchers.IO,
        null,
        backgroundSyncHost,
    )

    class Factory(
        private val prefs: SharedPreferences,
        private val sessions: SessionStore,
        private val cache: CacheStore? = null,
        private val lan: LanDiscovery? = null,
        private val updateDir: File? = null,
        private val apkInspector: ApkInspector? = null,
        private val backgroundSyncHost: BackgroundSyncHost? = null,
    ) : ViewModelProvider.Factory {
        @Suppress("UNCHECKED_CAST")
        override fun <T : ViewModel> create(modelClass: Class<T>): T =
            ChatViewModel(prefs, sessions, cache, lan, updateDir, apkInspector, backgroundSyncHost) as T
    }

    @Volatile
    private var bridge: Bridge? = null
    private var savedRoutes: List<PairRoute> = emptyList()
    private var routePreference = RoutePreference.Auto
    private var desktopFingerprint: String? = null
    private var generation = 0
    private var outbox: MeshOutbox? = null
    private var draining: Job? = null
    private var previewSeq = 0L
    private var highlightJob: Job? = null
    private var refreshJob: Job? = null
    private var refreshSeq = 0L
    private val messageLoadJobs = HashMap<String, Job>()
    private val messageLoadSeq = HashMap<String, Long>()
    private var pollLoopJob: Job? = null
    private var refreshing = false
    private var creating = false
    private var opening = false
    private var foreground = false
    private var hadForeground = false
    private var backgroundSince = 0L
    private var lastActiveWorkAt = 0L
    private var backgroundKeepAliveActive = false
    private var backgroundKeepAliveRunning = -1
    private var delayMs = 0L
    private var retryAt = 0L
    private var ticks = 0
    private var toastSeq = 0L
    private var localMessageSeq = 0L
    private val focusedInputs = HashSet<String>()
    private var cacheEndpoint = ""
    private var cachedInboxRaw: String? = null
    private val cachedPageRaw = LinkedHashMap<String, String>()
    private val cacheDispatcher = ioDispatcher.limitedParallelism(1)
    private val mainHandler by lazy { Handler(Looper.getMainLooper()) }
    private fun postMain(block: () -> Unit) {
        val post = mainPost
        if (post != null) post(block) else mainHandler.post(block)
    }
    private var pairedDiscoveryActive = false
    private var directProbeRunning = false
    private var directProbingKey = ""
    private var knownLanServices: List<LanService> = emptyList()
    private var directRetryJob: Job? = null
    private var updateJob: Job? = null
    private var downloadJob: Job? = null
    private var updateOp = 0
    @Volatile
    private var downloadCancelled = false
    private val updateClient by lazy {
        UpdateClient(updateHttp) { file, info ->
            val inspector = apkInspector
            if (inspector != null) ApkVerifier.verify(file, info, inspector)
        }
    }
    private val initialUpdateProxy = UpdateProxyConfig(
        source = prefs.getString("updateSource", UpdateProxy.SOURCE_AUTO) ?: UpdateProxy.SOURCE_AUTO,
        customProxy = prefs.getString("updateCustomProxy", "") ?: "",
    )

    private val repository = ChatRepository(transport) { status ->
        postMain {
            val previous = state.route
            if (previous == status) return@postMain
            state = state.copy(route = status, computer = status.meshAddress.ifEmpty { state.computer })
            when (
                DirectDiscoveryPolicy.afterRouteChange(
                    previous.mode,
                    status.mode,
                    foreground,
                    bridge != null,
                )
            ) {
                DirectDiscoveryAction.StopKeepServices ->
                    stopPairedDiscovery(keepServices = true)
                DirectDiscoveryAction.Restart -> startPairedDiscovery()
                DirectDiscoveryAction.None -> Unit
            }
        }
    }

    var state by mutableStateOf(
        ChatUiState(
            themeMode = ThemeMode.fromKey(prefs.getString("theme", "system")),
            pairedBefore = prefs.getBoolean("pairedBefore", false),
            updateProxy = initialUpdateProxy,
            update = UpdateUiState(lastCheckedAt = prefs.getLong("updateLastCheckedAt", 0L)),
            backgroundSyncEnabled = prefs.getBoolean("backgroundSync", true),
            showExecutionDetails = prefs.getBoolean("showExecutionDetails", false),
        ),
    )
        private set

    val runtimeActions: RuntimeController by lazy { RuntimeController(this) }

    init {
        restoreSession()
        if (transport === BridgeTransport) viewModelScope.launch {
            for (epoch in repository.changes) {
                delay(350)
                val reset = repository.takeReset(epoch) ?: continue
                if (!state.active || state.unpairing || (!foreground && !shouldBackgroundSync())) continue
                if (reset) {
                    if (state.screen == Screen.Quota) quotaActions.refresh(force = false)
                    refresh(interruptStale = true)
                    if (ChatHelpers.showingMessages(state)) loadMessages(force = true, interruptStale = true)
                    runtimeActions.poll(force = true)
                } else {
                    runtimeActions.poll(minIntervalMs = 0)
                    if (ChatHelpers.showingMessages(state)) loadMessages()
                    else if (canPollListPage()) refresh()
                }
            }
        }
        restartPollLoop()
    }

    private fun loadMeshProgress(key: String): Map<String, Long> = runCatching {
        val raw = Json.parse(prefs.getString(key, "{}") ?: "{}") as JValue.Obj
        raw.fields.associate { it.first to raw.long(it.first) }
    }.getOrDefault(emptyMap())

    private suspend fun persistMeshProgress(key: String, value: Map<String, Long>): Map<String, Long> =
        withContext(ioDispatcher) {
            synchronized(prefs) {
                val merged = loadMeshProgress(key).toMutableMap()
                value.forEach { (node, seq) -> merged[node] = maxOf(merged[node] ?: 0, seq) }
                check(prefs.edit().putString(key, Json.stringify(merged)).commit())
                merged
            }
        }

    private var directoryJob: Job? = null
    private var directoryCheckedAt = 0L

    private fun discoverMesh() {
        if (state.unpairing || !state.active || !foreground ||
            directoryJob?.isActive == true || draining?.isActive == true || state.sending.isNotEmpty()) return
        val root = bridge ?: return
        val epoch = generation
        val token = root.credential().second
        val now = System.currentTimeMillis()
        if (now - directoryCheckedAt < 3000L) return
        directoryCheckedAt = now
        directoryJob = viewModelScope.launch {
            val saved = withContext(ioDispatcher) { sessions.load() } ?: return@launch
            val status = runCatching { repository.meshDirectory(saved) }.getOrNull() ?: return@launch
            if (epoch != generation || state.unpairing || state.sending.isNotEmpty() || draining?.isActive == true) return@launch
            if (epoch != generation || state.unpairing || saved.token != token) return@launch
            val next = runCatching { MeshDirectory.merge(saved, status) }.getOrNull() ?: return@launch
            val parsed = runCatching { MeshVersion.parse(status) }.getOrNull() ?: return@launch
            if (draining?.isActive == true || state.sending.isNotEmpty()) return@launch
            val progressKey = "mesh-progress-" + next.workspace
            val progress = runCatching { persistMeshProgress(progressKey, parsed.progress) }.getOrNull() ?: return@launch
            if (epoch != generation || state.unpairing || state.sending.isNotEmpty() || draining?.isActive == true) return@launch
            // Compare the encrypted snapshot before replacing it; never overwrite a concurrent outbox update.
            if (!synchronized(sessions) { sessions.load() == saved && sessions.saveSession(next) }) return@launch
            stopPairedDiscovery()
            outbox = MeshOutbox(sessions, next)
            cacheEndpoint = "mesh-${next.workspace}"
            persistCache()
            routePreference = RoutePreference.Auto
            repository.updatePairing(root, savedRoutes, routePreference, desktopFingerprint, next, progress) {
                persistMeshProgress(progressKey, it)
            }
            state = state.copy(route = repository.routeStatus(), routePreference = routePreference)
            refresh(interruptStale = true)
        }
    }

    private fun restartPollLoop() {
        pollLoopJob?.cancel()
        pollLoopJob = viewModelScope.launch {
            while (isActive) {
                if (transport === BridgeTransport) {
                    // A disconnected route needs a fresh snapshot to reopen the subscription.
                    delay(15000)
                    discoverMesh()
                    if (state.active && foreground && !state.unpairing) deliveryActions.poll()
                    if (state.active && !state.unpairing && foreground && state.route.meshSize > 0) {
                        drainOutbox()
                        refresh()
                    } else if (state.active && !repository.connected() && (foreground || shouldBackgroundSync())) {
                        triggerImmediateSync(interruptStale = false)
                    }
                    if (!foreground) updateBackgroundKeepAlive()
                } else {
                    delay(nextPollIntervalMs())
                    poll()
                }
            }
        }
    }

    override fun onCleared() {
        pollLoopJob?.cancel()
        pollLoopJob = null
        repository.disconnect()
        cancelSyncRequests()
        syncKeepAlive(false, 0)
        super.onCleared()
    }

    private fun routesForSaved(saved: SavedSession): List<PairRoute> {
        if (saved.routes.isNotEmpty()) return saved.routes
        val kind = runCatching { Bridge.routeKind(saved.endpoint) }.getOrNull() ?: return emptyList()
        return listOf(PairRoute(kind, saved.endpoint))
    }

    private fun bridgeForSaved(saved: SavedSession, routes: List<PairRoute>): Bridge? {
        val ordered = when (saved.routePreference) {
            RoutePreference.Tailscale -> routes.filter { it.kind == PairRouteKind.Tailscale } + routes.filter { it.kind != PairRouteKind.Tailscale }
            RoutePreference.Relay -> routes.filter { it.kind == PairRouteKind.Relay } + routes.filter { it.kind != PairRouteKind.Relay }
            RoutePreference.Lan -> routes.filter { it.kind == PairRouteKind.Lan } + routes.filter { it.kind != PairRouteKind.Lan }
            RoutePreference.Auto -> listOf(PairRouteKind.Tailscale, PairRouteKind.Relay, PairRouteKind.Lan)
                .flatMap { kind -> routes.filter { it.kind == kind } }
        }
        val candidates = (ordered + routes + listOf(PairRoute(Bridge.routeKind(saved.endpoint), saved.endpoint))).distinct()
        for (route in candidates) {
            val fp = if (Bridge.requiresFingerprint(route.endpoint)) saved.desktopFingerprintValue() else null
            runCatching { Bridge.restore(route.endpoint, saved.token, fp) }.getOrNull()?.let { return it }
        }
        return runCatching { Bridge.restore(saved.endpoint, saved.token, saved.tlsFingerprint) }.getOrNull()
    }

    private fun applyRestored(saved: SavedSession, restored: Bridge, routes: List<PairRoute>) {
        bridge = restored
        outbox = if (saved.workspace != null) MeshOutbox(sessions, saved) else null
        if (saved.outbox.isNotEmpty()) {
            localMessageSeq = minOf(localMessageSeq, saved.outbox.minOf { it.id })
            state = state.copy(pendingMessages = saved.outbox.groupBy({ it.key }, { it.message() }))
        }
        savedRoutes = routes
        routePreference = saved.routePreference
        desktopFingerprint = saved.desktopFingerprintValue()
        val progressKey = "mesh-progress-" + saved.workspace
        val floor = if (saved.workspace == null) emptyMap() else loadMeshProgress(progressKey)
        repository.updatePairing(restored, routes, saved.routePreference, desktopFingerprint, saved, floor) {
            persistMeshProgress(progressKey, it)
        }
        cacheEndpoint = saved.workspace?.let { "mesh-$it" } ?: restored.address
        restoreCache(cacheEndpoint)
        prefs.edit().putBoolean("pairedBefore", true).apply()
        state = state.copy(
            screen = Screen.Home,
            overlay = Overlay.None,
            variant = Variant.Normal,
            active = true,
            computer = repository.currentAddress().ifEmpty { restored.address },
            pairedBefore = true,
            restoreNotice = "",
            repair = false,
            unpairing = false,
            unpairFailed = false,
            route = repository.routeStatus(),
            routePreference = saved.routePreference,
        )
        refresh()
    }

    private fun restoreSession() {
        val saved = when (val loaded = sessions.loadForRestore()) {
            SessionLoadResult.Empty -> return
            SessionLoadResult.Corrupt -> {
                sessions.clear()
                prefs.edit().putBoolean("pairedBefore", true).apply()
                state = state.copy(
                    pairedBefore = true,
                    restoreNotice = Loc.t(
                        "配对信息已损坏，已禁止连接。请重新配对。",
                        "Saved pairing data is damaged. Connections are blocked; pair again.",
                    ),
                )
                return
            }
            is SessionLoadResult.Loaded -> loaded.session
        }
        val savedRoutesForRestore = routesForSaved(saved)
        val restored = bridgeForSaved(saved, savedRoutesForRestore)
        if (restored == null) {
            val wasPinned = Bridge.requiresFingerprint(saved.endpoint)
            val wasRelay = Bridge.isRelayEndpoint(saved.endpoint)
            sessions.clear()
            viewModelScope.launch(cacheDispatcher) {
                runCatching { cache?.clear(saved.endpoint) }
            }
            prefs.edit().putBoolean("pairedBefore", true).apply()
            val notice = when {
                wasRelay -> Loc.t(
                    "中继配对缺少安全证书指纹或指纹已损坏，已禁止明文连接。请重新配对。",
                    "This relay pairing is missing or has a damaged certificate fingerprint. Plaintext connections are blocked; pair again.",
                )
                wasPinned -> Loc.t(
                    "局域网配对缺少安全证书指纹或指纹已损坏，已禁止明文连接。请重新配对。",
                    "This LAN pairing is missing or has a damaged certificate fingerprint. Plaintext connections are blocked; pair again.",
                )
                else -> Loc.t(
                    "配对信息已失效，请在电脑端打开手机配对并重新配对。",
                    "The saved pairing is no longer valid. Open phone pairing on your computer and pair again.",
                )
            }
            state = state.copy(
                pairedBefore = true,
                restoreNotice = notice,
            )
            return
        }
        applyRestored(saved, restored, savedRoutesForRestore)
    }

    private fun now(): Long = clock()

    private fun cancelSyncRequests() {
        refreshJob?.cancel()
        refreshJob = null
        refreshSeq++
        refreshing = false
        for (job in messageLoadJobs.values) {
            job.cancel()
        }
        messageLoadJobs.clear()
        messageLoadSeq.clear()
        runtimeActions.cancelInflight()
    }

    private fun recordActiveWorkIfNeeded() {
        if (BackgroundSyncPolicy.hasActiveWork(state)) {
            lastActiveWorkAt = now()
        }
    }

    private fun shouldBackgroundSync(nowMs: Long = now()): Boolean =
        BackgroundSyncPolicy.shouldSyncInBackground(
            active = state.active,
            unpairing = state.unpairing,
            enabled = state.backgroundSyncEnabled,
            backgroundSince = backgroundSince,
            lastActiveWorkAt = lastActiveWorkAt,
            hasActiveWork = BackgroundSyncPolicy.hasActiveWork(state),
            now = nowMs,
        )

    private fun nextPollIntervalMs(): Long {
        val hasWork = BackgroundSyncPolicy.hasActiveWork(state)
        val bgSync = !foreground && shouldBackgroundSync()
        return BackgroundSyncPolicy.pollIntervalMs(foreground, bgSync, hasWork)
    }

    private fun syncKeepAlive(active: Boolean, runningCount: Int = 0) {
        val normalizedCount = if (active) runningCount.coerceAtLeast(0) else 0
        if (backgroundKeepAliveActive == active && backgroundKeepAliveRunning == normalizedCount) return
        backgroundKeepAliveActive = active
        backgroundKeepAliveRunning = normalizedCount
        backgroundSyncHost?.setKeepAlive(active, normalizedCount)
    }

    private fun updateBackgroundKeepAlive() {
        if (foreground || !shouldBackgroundSync()) {
            syncKeepAlive(false, 0)
        } else {
            syncKeepAlive(true, BackgroundSyncPolicy.runningWorkCount(state))
        }
    }

    fun setBackgroundSyncEnabled(enabled: Boolean) {
        prefs.edit().putBoolean("backgroundSync", enabled).apply()
        state = state.copy(backgroundSyncEnabled = enabled)
        if (!enabled) {
            syncKeepAlive(false, 0)
        } else if (!foreground) {
            updateBackgroundKeepAlive()
        }
    }

    fun onPrepareBackground() {
        if (!state.active || state.unpairing || !state.backgroundSyncEnabled) return
        recordActiveWorkIfNeeded()
        if (backgroundSince <= 0L) {
            val ts = now()
            if (BackgroundSyncPolicy.hasActiveWork(state)) {
                lastActiveWorkAt = ts
            }
        }
        syncKeepAlive(true, BackgroundSyncPolicy.runningWorkCount(state))
    }

    fun onResumed() {
        if (foreground) {
            syncKeepAlive(false, 0)
        }
    }

    internal fun onRuntimeSnapshotUpdated() {
        recordActiveWorkIfNeeded()
        if (!foreground) {
            updateBackgroundKeepAlive()
        }
    }

    private fun toast(text: String) {
        state = state.copy(toast = ToastMessage(++toastSeq, text))
    }

    fun clearToast(id: Long) {
        if (state.toast?.id == id) state = state.copy(toast = null)
    }

    fun onForegroundChanged(active: Boolean) {
        val wasForeground = foreground
        foreground = active
        if (active) {
            hadForeground = true
            backgroundSince = 0L
            ticks = 0
            delayMs = 0L
            retryAt = 0L
            syncKeepAlive(false, 0)
            if (ChatHelpers.showingMessages(state)) {
                applyPreviewForKey(ChatHelpers.currentChatKey(state))
            }
            triggerImmediateSync(interruptStale = true)
            if (!wasForeground) restartPollLoop()
            startPairedDiscovery()
            maybeAutoCheckUpdate()
        } else {
            if (wasForeground || (hadForeground && backgroundSince == 0L)) {
                val ts = now()
                backgroundSince = ts
                if (BackgroundSyncPolicy.hasActiveWork(state)) {
                    lastActiveWorkAt = ts
                }
            }
            stopPairedDiscovery()
            updateBackgroundKeepAlive()
        }
    }

    fun onInputFocus(id: String, focused: Boolean) {
        if (focused) focusedInputs.add(id) else focusedInputs.remove(id)
    }

    fun setThemeMode(mode: ThemeMode) {
        prefs.edit().putString("theme", mode.key).apply()
        state = state.copy(themeMode = mode)
    }

    fun setShowExecutionDetails(enabled: Boolean) {
        prefs.edit().putBoolean("showExecutionDetails", enabled).apply()
        state = state.copy(showExecutionDetails = enabled)
    }

    private fun resetSession(screen: Screen) {
        generation++
        bridge = null
        directoryJob?.cancel()
        directoryCheckedAt = 0L
        draining?.cancel()
        outbox = null
        repository.clearPairing()
        stopPairedDiscovery()
        lan?.stop()
        updateJob?.cancel()
        downloadJob?.cancel()
        updateOp++
        downloadCancelled = true
        cancelSyncRequests()
        syncKeepAlive(false, 0)
        backgroundSince = 0L
        lastActiveWorkAt = 0L
        creating = false
        opening = false
        delayMs = 0L
        retryAt = 0L
        ticks = 0
        focusedInputs.clear()
        val theme = state.themeMode
        val paired = state.pairedBefore
        state = ChatUiState(
            screen = screen,
            themeMode = theme,
            pairedBefore = paired,
            updateProxy = state.updateProxy,
            showExecutionDetails = state.showExecutionDetails,
        )
    }

    private fun openScreen(screen: Screen) {
        if (screen == Screen.Connect || screen == Screen.Scan) {
            resetSession(screen)
            return
        }
        state = state.copy(screen = screen, overlay = Overlay.None, highlightMessageId = 0L)
        if (ChatHelpers.showingMessages(state)) loadMessages()
    }

    fun openConnect() {
        if (isPairingAttemptScreen(state.screen) && resumeSavedPairing()) return
        openScreen(Screen.Connect)
    }

    private fun isPairingAttemptScreen(screen: Screen): Boolean =
        screen == Screen.Scan || screen == Screen.Pairing ||
            screen == Screen.Denied || screen == Screen.Failed

    fun openScan() = openScreen(Screen.Scan)

    private fun resumeSavedPairing(): Boolean {
        val saved = runCatching { sessions.load() }.getOrNull() ?: return false
        val routes = routesForSaved(saved)
        val restored = bridgeForSaved(saved, routes) ?: return false
        generation++
        stopPairedDiscovery()
        applyRestored(saved, restored, routes)
        return true
    }

    fun startLanDiscovery() {
        if (state.screen != Screen.Connect) return
        val discovery = lan ?: return
        if (state.lanScanning) return
        val gen = generation
        state = state.copy(lanScanning = true, lanServices = emptyList(), lanPairError = "")
        val started = discovery.start(
            callback = { services ->
                postMain {
                    if (gen == generation && state.screen == Screen.Connect && state.lanScanning) {
                        state = state.copy(lanServices = services.filter { it.passwordPairing })
                    }
                }
            },
            onUnavailable = {
                postMain {
                    if (gen == generation && state.screen == Screen.Connect) {
                        state = state.copy(lanScanning = false)
                    }
                }
            },
        )
        if (!started) {
            state = state.copy(lanScanning = false)
            return
        }
    }

    fun stopLanDiscovery() {
        lan?.stop()
        if (state.lanScanning || state.lanServices.isNotEmpty()) {
            state = state.copy(lanScanning = false, lanServices = emptyList())
        }
    }

    fun clearLanPairError() {
        if (state.lanPairError.isNotEmpty()) state = state.copy(lanPairError = "")
    }

    fun openManualRelay() {
        val returnScreen = if (bridge != null) {
            when (state.screen) {
                Screen.ConnectionSettings, Screen.Me -> state.screen
                else -> Screen.Me
            }
        } else {
            Screen.Connect
        }
        state = state.copy(
            screen = Screen.ManualRelay,
            overlay = Overlay.None,
            manualRelayReturn = returnScreen,
            manualRelayBusy = false,
            manualRelayError = "",
        )
    }

    fun clearManualRelayError() {
        if (state.manualRelayError.isNotEmpty()) state = state.copy(manualRelayError = "")
    }

    private fun loadPairingProof(): PairingProof? {
        val saved = runCatching { sessions.load() }.getOrNull() ?: return null
        return PairingProof(saved.token, saved.endpoint, saved.desktopFingerprintValue())
    }

    fun onNetworkChanged(available: Boolean = true) {
        repository.onNetworkChanged()
        if (bridge == null) return
        if (available && (foreground || shouldBackgroundSync())) {
            delayMs = 0L
            retryAt = 0L
            triggerImmediateSync(interruptStale = foreground)
        }
        if (!foreground) return
        stopPairedDiscovery()
        startPairedDiscovery()
    }

    private fun startPairedDiscovery() {
        if (repository.routeStatus().meshSize > 0) return
        if (!foreground) return
        val current = bridge ?: return
        val activeAddress = repository.currentAddress().ifEmpty { current.address }
        if (Bridge.routeKind(activeAddress) == PairRouteKind.Lan) return
        if (state.screen == Screen.Connect || state.screen == Screen.Scan ||
            state.screen == Screen.Pairing || state.screen == Screen.ManualRelay
        ) {
            return
        }
        if (pairedDiscoveryActive) return
        val gen = generation
        viewModelScope.launch {
            val resolved = withContext(ioDispatcher) {
                runCatching { repository.resolveDirectInfo() }.getOrNull()
            }
            val info = resolved ?: repository.currentDirectInfo()
            if (gen != generation || !foreground || bridge == null || info?.direct != true) return@launch
            if (pairedDiscoveryActive) return@launch
            val discovery = lan ?: return@launch
            pairedDiscoveryActive = true
            val started = discovery.start(
                callback = { services ->
                    postMain {
                        if (gen != generation || !pairedDiscoveryActive || !foreground) return@postMain
                        knownLanServices = services
                        handleDirectServices(services)
                    }
                },
                onUnavailable = {
                    postMain {
                        if (gen == generation) pairedDiscoveryActive = false
                    }
                },
            )
            if (!started) {
                pairedDiscoveryActive = false
                return@launch
            }
            // Feed retained services immediately so a fallback still retries
            // on backoff even when mDNS emits no new service events.
            if (knownLanServices.isNotEmpty()) handleDirectServices(knownLanServices)
        }
    }

    private fun stopPairedDiscovery(keepServices: Boolean = false) {
        directRetryJob?.cancel()
        directRetryJob = null
        if (pairedDiscoveryActive) {
            pairedDiscoveryActive = false
            lan?.stop()
        }
        if (!keepServices) knownLanServices = emptyList()
        directProbingKey = ""
    }

    private fun handleDirectServices(services: List<LanService>) {
        if (directProbeRunning) return
        val decision = DirectDiscoveryPolicy.decideProbe(
            services,
            repository.currentDirectInfo(),
            repository.nextProbeWaitMs(),
        )
        val match = when (decision) {
            DirectProbeDecision.None -> return
            DirectProbeDecision.Wait -> {
                scheduleDirectRetry()
                return
            }
            is DirectProbeDecision.Probe -> decision.service
        }
        directProbeRunning = true
        directProbingKey = match.endpoint
        val gen = generation
        directRetryJob?.cancel()
        viewModelScope.launch {
            val ok = withContext(ioDispatcher) {
                runCatching { repository.probeDirect(match) }.getOrDefault(false)
            }
            directProbeRunning = false
            if (gen != generation || !foreground || !pairedDiscoveryActive || bridge == null) return@launch
            if (!ok) scheduleDirectRetry()
        }
    }

    private fun scheduleDirectRetry() {
        if (!foreground || !pairedDiscoveryActive || bridge == null) return
        val wait = DirectDiscoveryPolicy.retryDelayMs(repository.nextProbeWaitMs())
        directRetryJob?.cancel()
        directRetryJob = viewModelScope.launch {
            delay(wait)
            if (!foreground || !pairedDiscoveryActive || bridge == null) return@launch
            val info = repository.currentDirectInfo() ?: return@launch
            when (val decision = DirectDiscoveryPolicy.decideProbe(
                knownLanServices,
                info,
                repository.nextProbeWaitMs(),
            )) {
                is DirectProbeDecision.Probe -> {
                    directProbeRunning = false
                    handleDirectServices(listOf(decision.service))
                }
                DirectProbeDecision.Wait -> scheduleDirectRetry()
                DirectProbeDecision.None -> Unit
            }
        }
    }

    fun pairLan(endpoint: String, password: String, fingerprint: String = "") {
        if (state.lanPairing) return
        if (password.length !in 8..128) {
            state = state.copy(lanPairError = Loc.t("密码需为 8–128 位", "Password must be 8–128 characters"))
            return
        }
        if (fingerprint.isBlank()) {
            state = state.copy(
                lanPairError = Loc.t(
                    "该电脑未提供安全证书，请更新电脑端后重试，或使用扫码/中继配对",
                    "This computer has no secure certificate. Update it and retry, or use QR/relay pairing.",
                ),
            )
            return
        }
        val gen = generation
        state = state.copy(lanPairing = true, lanPairError = "")
        viewModelScope.launch {
            val result = withContext(ioDispatcher) {
                val proof = loadPairingProof()
                runCatching {
                    pairing.pairLan(
                        endpoint,
                        password,
                        fingerprint,
                        proof,
                    )
                }
            }
            if (gen != generation) return@launch
            val paired = result.getOrNull()
            if (paired == null) {
                val failure = result.exceptionOrNull()
                val message = when {
                    failure is HttpFailure && failure.status == 401 ->
                        Loc.t("局域网密码错误", "Wrong LAN password")
                    failure is HttpFailure && failure.status == 429 ->
                        Loc.t("尝试次数过多，请稍后再试", "Too many attempts. Try again later")
                    failure is RouteWriteUncertainException ->
                        Loc.t(
                            "配对结果未确认，请先在电脑端查看已配对设备后再重试",
                            "Pairing result unconfirmed; check the paired devices on your computer before retrying",
                        )
                    else -> Loc.t("无法连接局域网电脑", "Cannot reach the computer on this network")
                }
                state = state.copy(lanPairing = false, lanPairError = message)
                return@launch
            }
            if (!adoptPaired(paired, clearOldCache = true, routes = listOf(PairRoute(PairRouteKind.Lan, endpoint)))) {
                state = state.copy(
                    lanPairing = false,
                    lanPairError = Loc.t("无法保存配对信息，请重试", "Could not save the pairing. Please try again."),
                )
                return@launch
            }
            lan?.stop()
            state = state.copy(
                lanPairing = false,
                lanScanning = false,
                lanServices = emptyList(),
                lanPairError = "",
            )
            openScreen(Screen.Home)
            refresh()
            startPairedDiscovery()
        }
    }

    fun showDenied() {
        if (state.screen == Screen.Scan) state = state.copy(screen = Screen.Denied)
    }

    fun showFailed() {
        if (state.screen == Screen.Scan) state = state.copy(screen = Screen.Failed)
    }

    private fun guardUnauthorized(): Boolean {
        if (state.variant == Variant.Unauthorized) {
            openConnect()
            return true
        }
        return false
    }

    fun openHome() {
        workspaceActions.clearAnchor()
        if (!guardUnauthorized()) openScreen(Screen.Home)
    }

    fun openContacts() {
        if (!guardUnauthorized()) {
            openScreen(Screen.Contacts)
            memberActions.ensureDirectoryLoaded()
        }
    }

    fun openMe() {
        if (!guardUnauthorized()) openScreen(Screen.Me)
    }

    private var settingsParent = Screen.Me

    fun openConnectionSettings() {
        if (!guardUnauthorized()) {
            settingsParent = if (state.screen == Screen.AppSettings) Screen.AppSettings else Screen.Me
            openScreen(Screen.ConnectionSettings)
        }
    }

    fun openAboutUpdate() {
        if (!guardUnauthorized()) {
            settingsParent = if (state.screen == Screen.AppSettings) Screen.AppSettings else Screen.Me
            openScreen(Screen.AboutUpdate)
        }
    }

    fun openSettings() {
        if (!guardUnauthorized()) openScreen(Screen.AppSettings)
    }

    private fun submitMesh(link: String, pasted: Boolean) {
        if (state.manualRelayBusy) return
        val epoch = generation
        state = if (pasted) state.copy(manualRelayBusy = true, manualRelayError = "")
        else state.copy(screen = Screen.Pairing, overlay = Overlay.None)
        viewModelScope.launch {
            val observed = mutableMapOf<String, Long>()
            val paired = withContext(ioDispatcher) {
                val opened = mutableListOf<Bridge>()
                try {
                    val ids = mutableSetOf<Long>()
                    var workspace: String? = null
                    val nodes = meshInvites(link).map { payload ->
                        val invite = Bridge.parseInvite(payload)
                        val client = pairing.pairQr(payload, null)
                        opened.add(client)
                        val status = MeshVersion.parse(transport.call(client, "mesh", mapOf("history_window" to "1")))
                        require(ids.add(status.node))
                        require(workspace == null || workspace == status.workspace)
                        workspace = status.workspace
                        for ((node, seq) in status.progress) observed[node] = maxOf(observed[node] ?: 0, seq)
                        SavedSession(
                            client.address, client.credential().second, client.fingerprint(),
                            invite.routes, desktopFingerprint = invite.fingerprint, nodeId = status.node,
                        )
                    }
                    nodes.first().copy(workspace = workspace, replicas = nodes.drop(1)) to opened
                } catch (failure: Exception) {
                    for (client in opened) runCatching { transport.call(client, "unpair", emptyMap()) }
                    if (failure is kotlinx.coroutines.CancellationException) throw failure
                    null
                } finally {
                    opened.forEach { it.rpc.disconnect() }
                }
            }
            val progressSaved = paired != null && runCatching { persistMeshProgress("mesh-progress-" + paired.first.workspace, observed) }.isSuccess
            val stale = generation != epoch || state.screen != if (pasted) Screen.ManualRelay else Screen.Pairing
            if (stale || paired == null || !progressSaved || !sessions.saveSession(paired.first)) {
                paired?.second?.let { clients ->
                    viewModelScope.launch(ioDispatcher) {
                        clients.forEach { runCatching { transport.call(it, "unpair", emptyMap()) } }
                    }
                }
                if (stale) return@launch
                val message = Loc.t("组网配对失败，请检查各节点并重新生成邀请", "Check all nodes and generate a new mesh invitation.")
                if (pasted) state = state.copy(manualRelayBusy = false, manualRelayError = message)
                else {
                    state = state.copy(screen = Screen.Failed)
                    toast(message)
                }
                return@launch
            }
            resetSession(Screen.Home)
            cachedInboxRaw = null
            cachedPageRaw.clear()
            state = state.copy(manualRelayBusy = false, manualRelayError = "", pages = emptyMap())
            applyRestored(paired.first, paired.second.first(), routesForSaved(paired.first))
        }
    }

    fun submitQr(qr: String) {
        val pasted = state.screen == Screen.ManualRelay
        if (state.screen != Screen.Scan && !pasted) return
        if (qr.startsWith("codebay://mesh#")) return submitMesh(qr, pasted)
        val invite = runCatching { Bridge.parseInvite(qr) }.getOrNull()
        if (pasted && (invite == null || !qr.startsWith("codebay://pair#"))) {
            state = state.copy(manualRelayError = Loc.t("请粘贴电脑端复制的完整配对链接", "Paste the complete pairing link from your computer"))
            return
        }
        if (pasted && state.manualRelayBusy) return
        val parsedRoutes = invite?.routes.orEmpty()
        val gen = generation
        state = if (pasted) state.copy(manualRelayBusy = true, manualRelayError = "")
        else state.copy(screen = Screen.Pairing, overlay = Overlay.None)
        viewModelScope.launch {
            val result = withContext(ioDispatcher) {
                val proof = loadPairingProof()
                runCatching { pairing.pairQr(qr, proof) }
            }
            if (gen != generation || (pasted && state.screen != Screen.ManualRelay)) return@launch
            val paired = result.getOrNull()
            val failure = result.exceptionOrNull()
            if (paired == null || !adoptPaired(paired, clearOldCache = true, routes = parsedRoutes, desktopFingerprint = invite?.fingerprint)) {
                val message = when {
                    paired != null -> Loc.t("无法保存配对信息，请重试", "Could not save pairing. Please retry.")
                    failure != null && RelayE2ee.isPinFailure(failure) ->
                        Loc.t("证书指纹不匹配，请检查电脑端链接", "Certificate mismatch. Check the link on your computer.")
                    failure is RouteWriteUncertainException ->
                        Loc.t("配对结果未确认，请先检查电脑端设备列表", "Pairing unconfirmed. Check the computer's device list first.")
                    failure is HttpFailure && failure.status == 429 ->
                        Loc.t("尝试次数过多，请稍后再试", "Too many attempts. Try again later.")
                    failure is HttpFailure && failure.status in 400..404 ->
                        Loc.t("配对码已失效，请刷新二维码", "Pairing code invalid. Refresh the QR code.")
                    else -> Loc.t("无法连接电脑，请检查所选线路和网络", "Cannot reach your computer. Check the selected mode and network.")
                }
                if (pasted) state = state.copy(manualRelayBusy = false, manualRelayError = message)
                else {
                    state = state.copy(screen = if (paired == null) Screen.Failed else Screen.Scan)
                    toast(message)
                }
                return@launch
            }
            state = state.copy(manualRelayBusy = false, manualRelayError = "")
            openScreen(Screen.Home)
            refresh()
            startPairedDiscovery()
        }
    }

    /** Switches the phone's transport preference without re-pairing or losing auth. */
    fun setRoutePreference(preference: RoutePreference) {
        if (repository.routeStatus().meshSize > 0) return
        val current = bridge ?: return
        val routes = savedRoutes
        val credential = current.credential()
        val desktop = desktopFingerprint ?: current.fingerprint()
        val session = SavedSession(
            credential.first,
            credential.second,
            current.fingerprint(),
            if (routes.size > 1) routes else emptyList(),
            preference,
            desktop?.takeIf { it != current.fingerprint() },
        )
        if (!sessions.saveSession(session)) {
            toast(Loc.t("无法保存线路偏好，请重试", "Could not save the route preference. Please try again."))
            return
        }
        routePreference = preference
        desktopFingerprint = desktop
        repository.updatePairing(current, routes, preference, desktop)
        state = state.copy(
            route = repository.routeStatus(),
            routePreference = preference,
            computer = repository.currentAddress().ifEmpty { current.address },
        )
        if (!foreground) return
        stopPairedDiscovery()
        startPairedDiscovery()
    }

    private fun adoptPaired(
        paired: Bridge,
        clearOldCache: Boolean = false,
        routes: List<PairRoute> = emptyList(),
        preference: RoutePreference = RoutePreference.Auto,
        desktopFingerprint: String? = null,
    ): Boolean {
        val oldEndpoint = cacheEndpoint.ifEmpty { bridge?.address ?: "" }
        val adoptedRoutes = routes.ifEmpty {
            runCatching { listOf(PairRoute(Bridge.routeKind(paired.address), paired.address)) }.getOrDefault(emptyList())
        }
        val desktop = desktopFingerprint ?: paired.fingerprint()
        return PairingSession.commitSession(
            paired = paired,
            routes = adoptedRoutes,
            preference = preference,
            desktopFingerprint = desktop,
            save = { session -> sessions.saveSession(session) },
            apply = {
                generation++
                // Outstanding jobs belong to the old pairing and cannot finish the new refresh.
                refreshing = false
                opening = false
                creating = false
                stopPairedDiscovery()
                bridge = paired
                directoryJob?.cancel()
                directoryCheckedAt = 0L
                draining?.cancel()
                outbox = null
                savedRoutes = adoptedRoutes
                routePreference = preference
                this.desktopFingerprint = desktop
                repository.updatePairing(paired, adoptedRoutes, preference, desktop)
                prefs.edit().putBoolean("pairedBefore", true).apply()
                val sameEndpoint = oldEndpoint == paired.address
                if (!sameEndpoint) {
                    cachedInboxRaw = null
                    cachedPageRaw.clear()
                    cacheEndpoint = paired.address
                    if (clearOldCache && oldEndpoint.isNotEmpty()) {
                        val store = cache
                        if (store != null) {
                            viewModelScope.launch(cacheDispatcher) {
                                runCatching { store.clear(oldEndpoint) }
                            }
                        }
                    }
                } else {
                    cacheEndpoint = paired.address
                }
                state = state.copy(
                    pairedBefore = true,
                    computer = repository.currentAddress().ifEmpty { paired.address },
                    active = true,
                    route = repository.routeStatus(),
                    routePreference = preference,
                    restoreNotice = "",
                )
            },
        )
    }

    private fun restoreCache(endpoint: String) {
        val store = cache ?: return
        val text = store.read(endpoint) ?: return
        val root = runCatching { Json.parse(text) }.getOrNull() as? JValue.Obj ?: return
        val rawPages = LinkedHashMap<String, String>()
        val pages = LinkedHashMap<String, PageState>()
        val pagesObj = root.get("pages") as? JValue.Obj
        if (pagesObj != null) {
            for ((key, value) in pagesObj.fields) {
                val raw = (value as? JValue.Str)?.value ?: continue
                val list = runCatching {
                    ApiParsing.parseStoredMessages(Json.parse(raw))
                }.getOrNull() ?: continue
                if (list.isEmpty()) continue
                rawPages[key] = raw
                pages[key] = PageState(
                    loaded = true,
                    list = list.sortedBy { it.id },
                    hasMore = true,
                )
            }
        }
        cachedPageRaw.clear()
        cachedPageRaw.putAll(rawPages)
        cachedInboxRaw = root.optString("inbox")
        if (pages.isNotEmpty()) state = state.copy(pages = state.pages + pages)
        val inboxRaw = cachedInboxRaw ?: return
        val inbox = runCatching { ApiParsing.parseInbox(Json.parse(inboxRaw)) }.getOrNull() ?: return
        applyIndex(inbox)
    }

    private fun persistCache() {
        val store = cache ?: return
        val endpoint = cacheEndpoint
        if (endpoint.isEmpty()) return
        val root = linkedMapOf<String, Any?>()
        cachedInboxRaw?.let { root["inbox"] = it }
        root["pages"] = LinkedHashMap(cachedPageRaw)
        val payload = runCatching { Json.stringify(root) }.getOrNull() ?: return
        viewModelScope.launch(cacheDispatcher) {
            runCatching { store.write(endpoint, payload) }
        }
    }

    private fun clearCache() {
        val endpoint = cacheEndpoint
        cachedInboxRaw = null
        cachedPageRaw.clear()
        cacheEndpoint = ""
        val store = cache ?: return
        viewModelScope.launch(cacheDispatcher) {
            runCatching { store.clear(endpoint.ifEmpty { null }) }
        }
    }

    fun openUpdateProxy() {
        if (!guardUnauthorized()) {
            val returnScreen = if (state.screen == Screen.AboutUpdate) Screen.AboutUpdate else Screen.Me
            state = state.copy(
                screen = Screen.UpdateProxy,
                overlay = Overlay.None,
                updateProxyReturn = returnScreen,
            )
        }
    }

    fun setUpdateProxy(source: String, customProxy: String): Boolean {
        val normalizedCustom = if (source == UpdateProxy.SOURCE_CUSTOM) {
            try {
                UpdateProxy.normalize(customProxy)
            } catch (_: Exception) {
                return false
            }
        } else {
            customProxy.trim()
        }
        prefs.edit()
            .putString("updateSource", source)
            .putString("updateCustomProxy", normalizedCustom)
            .apply()
        state = state.copy(updateProxy = UpdateProxyConfig(source, normalizedCustom))
        return true
    }

    private fun maybeAutoCheckUpdate() {
        if (!foreground) return
        if (state.update.checking || state.update.downloading) return
        if (state.update.info != null) return
        val last = prefs.getLong("updateLastCheckedAt", 0L)
        if (now() - last < UPDATE_CHECK_INTERVAL_MS) return
        checkUpdate(manual = false)
    }

    fun checkUpdate(manual: Boolean = true) {
        if (state.update.checking || state.update.downloading) return
        val op = ++updateOp
        downloadCancelled = false
        val config = state.updateProxy
        val currentVersionCode = BuildConfig.VERSION_CODE
        state = state.copy(
            update = state.update.copy(
                checking = true,
                errorKind = "",
                errorDetail = "",
                ready = false,
                verifiedPath = "",
                installing = false,
            ),
        )
        updateJob?.cancel()
        updateJob = viewModelScope.launch {
            val result = withContext(ioDispatcher) {
                runCatching { updateClient.check(UpdateConfig.MANIFEST_URL, currentVersionCode, config) }
            }
            prefs.edit().putLong("updateLastCheckedAt", now()).apply()
            if (op != updateOp) return@launch
            val checkedAt = now()
            state = state.copy(update = state.update.copy(lastCheckedAt = checkedAt))
            result.fold(
                onSuccess = { info ->
                    state = state.copy(
                        update = state.update.copy(
                            checking = false,
                            info = info,
                            errorKind = "",
                            errorDetail = "",
                            ready = false,
                            verifiedPath = "",
                        ),
                    )
                    if (info == null && manual) {
                        toast(Loc.t("已是最新版本", "You're up to date"))
                    }
                },
                onFailure = { failure ->
                    val (kind, detail) = updateFailure(failure)
                    state = state.copy(
                        update = state.update.copy(
                            checking = false,
                            errorKind = kind,
                            errorDetail = detail,
                        ),
                    )
                },
            )
        }
    }

    fun downloadUpdate() {
        val info = state.update.info ?: return
        if (state.update.downloading) return
        val dir = updateDir
        if (dir == null) {
            state = state.copy(
                update = state.update.copy(
                    errorKind = "download",
                    errorDetail = "download directory unavailable",
                ),
            )
            return
        }
        val op = ++updateOp
        downloadCancelled = false
        val config = state.updateProxy
        val destination = File(dir, info.apk)
        state = state.copy(
            update = state.update.copy(
                downloading = true,
                progress = 0f,
                ready = false,
                verifiedPath = "",
                installing = false,
                errorKind = "",
                errorDetail = "",
            ),
        )
        downloadJob?.cancel()
        downloadJob = viewModelScope.launch {
            val result = withContext(ioDispatcher) {
                runCatching {
                    dir.mkdirs()
                    dir.listFiles()?.forEach { file ->
                        if (file.name.endsWith(".part")) file.delete()
                    }
                    updateClient.download(
                        info = info,
                        destination = destination,
                        config = config,
                        onProgress = { read, total ->
                            postMain {
                                if (op == updateOp && state.update.downloading) {
                                    val progress = if (total > 0L) {
                                        (read.toFloat() / total.toFloat()).coerceIn(0f, 1f)
                                    } else {
                                        -1f
                                    }
                                    state = state.copy(
                                        update = state.update.copy(progress = progress),
                                    )
                                }
                            }
                        },
                        isCancelled = { downloadCancelled || op != updateOp },
                    )
                }
            }
            if (op != updateOp) return@launch
            val downloaded = result.getOrNull()
            if (downloaded != null) {
                state = state.copy(
                    update = state.update.copy(
                        downloading = false,
                        progress = 1f,
                        ready = true,
                        verifiedPath = downloaded.absolutePath,
                        installing = false,
                        errorKind = "",
                        errorDetail = "",
                    ),
                )
            } else {
                val (kind, detail) = updateFailure(result.exceptionOrNull())
                if (kind == "cancelled") {
                    state = state.copy(
                        update = state.update.copy(
                            downloading = false,
                            progress = 0f,
                            ready = false,
                            verifiedPath = "",
                        ),
                    )
                } else {
                    state = state.copy(
                        update = state.update.copy(
                            downloading = false,
                            progress = 0f,
                            ready = false,
                            verifiedPath = "",
                            errorKind = kind,
                            errorDetail = detail,
                        ),
                    )
                }
            }
        }
    }

    fun cancelUpdate() {
        if (!state.update.downloading) return
        updateOp++
        downloadCancelled = true
        downloadJob?.cancel()
        val info = state.update.info
        val dir = updateDir
        if (info != null && dir != null) {
            File(dir, info.apk + ".part").delete()
        }
        state = state.copy(
            update = state.update.copy(
                downloading = false,
                progress = 0f,
                ready = false,
                verifiedPath = "",
                errorKind = "",
                errorDetail = "",
            ),
        )
    }

    fun setUpdateInstalling(installing: Boolean) {
        if (state.update.installing != installing || (installing && state.update.errorKind.isNotEmpty())) {
            state = state.copy(
                update = state.update.copy(
                    installing = installing,
                    errorKind = if (installing) "" else state.update.errorKind,
                    errorDetail = if (installing) "" else state.update.errorDetail,
                ),
            )
        }
    }

    fun reportUpdateInstallFailed() {
        state = state.copy(
            update = state.update.copy(
                installing = false,
                errorKind = "packageinvalid",
                errorDetail = "install_failed",
            ),
        )
    }

    private fun updateFailure(failure: Throwable?): Pair<String, String> {
        if (failure is UpdateException) {
            return failure.kind.name.lowercase() to (failure.message ?: "")
        }
        return "network" to (failure?.message ?: "")
    }

    private fun pageFingerprint(): String {
        val s = state
        return "${s.screen}|${ChatHelpers.currentChatKey(s)}|${
            if (s.screen == Screen.Group) s.groupTab else s.homeFilter
        }"
    }

    private fun refresh(manual: Boolean = false, interruptStale: Boolean = false) {
        if (!state.active) return
        if (manual || !state.inboxLoaded) state = state.copy(showInboxRefresh = true)
        if (refreshing) {
            if (!interruptStale) return
            refreshJob?.cancel()
            refreshJob = null
            refreshing = false
        }
        val gen = generation
        val seq = ++refreshSeq
        val fingerprint = pageFingerprint()
        refreshing = true
        refreshJob = viewModelScope.launch {
            try {
                val load = repository.loadChannelsWithRaw()
                val inbox = load.inbox
                if (gen != generation || refreshSeq != seq || creating || opening) return@launch
                // The first index is shared by all tabs, even if a search started in flight.
                if (state.inboxLoaded && pageFingerprint() != fingerprint) return@launch
                if (state.inboxLoaded && !state.showInboxRefresh && state.variant == Variant.Normal && focusedInputs.isNotEmpty()) return@launch
                applyIndex(inbox)
                discoverMesh()
                drainOutbox()
                if (gen != generation || refreshSeq != seq) return@launch
                if (load.raw != null && load.raw != cachedInboxRaw) {
                    cachedInboxRaw = load.raw
                    persistCache()
                }
                if (state.screen == Screen.Group && state.groupTab == GroupTab.Messages &&
                    !state.routes.containsKey("group:${state.groupId}")
                ) {
                    state = state.copy(groupTab = GroupTab.Topics)
                }
                val key = ChatHelpers.currentChatKey(state)
                val missingRoute = key.isNotEmpty() && !state.routes.containsKey(key) &&
                    !(state.screen == Screen.Group && state.topics.containsKey(state.groupId))
                val missingTopic = state.screen == Screen.NewTopic &&
                    !state.topics.containsKey(state.newTopicGroup)
                if (missingRoute || missingTopic) {
                    state = state.copy(screen = Screen.Home, overlay = Overlay.None)
                }
                recordActiveWorkIfNeeded()
                delayMs = 0L
                retryAt = 0L
                state = state.copy(pageError = 0, variant = Variant.Normal)
                if (!foreground) {
                    updateBackgroundKeepAlive()
                }
                if (ChatHelpers.showingMessages(state)) loadMessages()
            } catch (err: CancellationException) {
                throw err
            } catch (failure: HttpFailure) {
                if (gen != generation || refreshSeq != seq) return@launch
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                    return@launch
                }
                if (foreground && (!state.inboxLoaded || pageFingerprint() == fingerprint)) {
                    backoff()
                    state = state.copy(variant = Variant.Offline)
                }
            } catch (_: Exception) {
                if (gen == generation && refreshSeq == seq && foreground && (!state.inboxLoaded || pageFingerprint() == fingerprint)) {
                    backoff()
                    state = state.copy(variant = Variant.Offline)
                }
            } finally {
                if (gen == generation && refreshSeq == seq) {
                    refreshJob = null
                    refreshing = false
                    if (state.showInboxRefresh) state = state.copy(showInboxRefresh = false)
                }
            }
        }
    }

    private fun applyIndex(inbox: InboxDto) {
        val members = mutableMapOf<String, MemberView>()
        val groups = mutableListOf<GroupDto>()
        val topics = mutableMapOf<String, List<TopicView>>()
        val routes = mutableMapOf<String, Route>()
        val convs = mutableListOf<Conversation>()

        fun registerMember(member: MemberDto, group: GroupDto): MemberView {
            val key = ChatKeys.memberKey(group.id, member)
            members[key]?.let { return it }
            val view = MemberView(
                key = key,
                profile = member.profileId,
                group = group.id,
                id = member.id,
                avatar = member.avatar,
                agent = member.agentKind,
                name = member.name.ifEmpty { member.handle },
                handle = member.handle,
                host = member.remote.ifEmpty { Loc.t("本机", "Local") },
                model = ChatFormat.modelDisplay(member.model).ifEmpty { member.agentKind.ifEmpty { "Agent" } },
                color = "c${1 + (members.size % 5)}",
                enabled = member.enabled,
            )
            members[key] = view
            return view
        }

        for ((group, groupTopics) in inbox.groups.map { it to (inbox.topics[it.id] ?: emptyList()) }) {
            val memberViews = group.members.map { registerMember(it, group) }
            val dm = group.kind == "dm"
            if (dm && memberViews.isEmpty()) continue
            val main = groupTopics.firstOrNull { it.isMain } ?: if (dm) groupTopics.firstOrNull() else null
            val type = if (dm) "dm" else "group"
            val peer = memberViews.firstOrNull()
            val ref = if (dm) peer!!.key else group.id
            if (dm) {
                members[ref] = members.getValue(ref).copy(dmId = group.id)
            } else {
                groups.add(group.copy(memberKeys = memberViews.map { it.key }))
            }
            if (main != null) routes["$type:$ref"] = Route(group.id, main.id)
            val fallback = ChatHelpers.firstTimestamp(
                main?.createdAt ?: 0L,
                group.createdAt,
                group.updatedAt,
            )
            convs.add(
                Conversation(
                    type = type,
                    ref = ref,
                    pinned = group.pinned,
                    title = if (dm) peer!!.name else group.name,
                    preview = if (dm) peer!!.model else memberViews.joinToString("、") { it.name },
                    host = memberViews.joinToString(" ") { it.host },
                    timestamp = fallback,
                    time = ChatHelpers.stamp(fallback),
                    channelId = group.id,
                    status = "open",
                    hiddenInAll = group.hiddenInAll,
                ),
            )
            if (dm) continue
            val topicList = groupTopics.filter { !it.isMain }.map { topic ->
                val topicFallback = ChatHelpers.firstTimestamp(topic.createdAt, topic.updatedAt)
                TopicView(
                    id = ChatKeys.topicKey(group.id, topic.id),
                    rawId = topic.id,
                    groupId = group.id,
                    title = topic.title,
                    kind = topic.kind,
                    status = topic.status,
                    doneMeans = topic.doneMeans,
                    parent = topic.parentMsgId,
                    verify = ChatKeys.verifyState(topic.verifyState),
                    timestamp = topicFallback,
                    createdAt = topic.createdAt,
                    time = ChatHelpers.stamp(topicFallback),
                )
            }
            topics[group.id] = topicList
            for (topic in topicList) {
                routes["topic:${topic.id}"] = Route(group.id, topic.rawId)
                convs.add(
                    Conversation(
                        type = "topic",
                        ref = topic.id,
                        title = topic.title,
                        preview = group.name,
                        groupId = group.id,
                        topicRaw = topic.rawId,
                        doneMeans = topic.doneMeans,
                        parent = topic.parent,
                        verify = topic.verify,
                        timestamp = topic.timestamp,
                        time = topic.time,
                        channelId = group.id,
                        status = topic.status,
                        hiddenInAll = false,
                    ),
                )
            }
        }

        val working = state.copy(
            groups = groups,
            members = members,
            topics = topics,
            routes = routes,
            convs = convs,
            previews = inbox.previews,
            selfAvatar = inbox.selfAvatar,
        )
        val seen = state.seen.toMutableMap()
        val updatedTopics = topics.mapValues { it.value.toMutableList() }.toMutableMap()
        val updatedConvs = convs.map { conv ->
            val key = "${conv.type}:${conv.ref}"
            val route = routes[key]
            val latest = route?.let { inbox.previews[it.topicId] }
            val cached = state.pages[key]?.list?.lastOrNull()
            val preview = when {
                cached != null && (latest == null || cached.id >= latest.id) ->
                    PreviewDto(cached.id, cached.text, cached.createdAt)
                else -> latest
            }
            if (!seen.containsKey(key)) seen[key] = preview?.id ?: 0L
            if (preview == null) return@map conv
            if (key == ChatHelpers.currentChatKey(working) && ChatHelpers.showingMessages(working) && foreground) {
                seen[key] = preview.id
            }
            val unread = if (preview.id > (seen[key] ?: 0L)) 1 else 0
            val timestamp = if (preview.createdAt > 0L) preview.createdAt else conv.timestamp
            val time = ChatHelpers.stamp(timestamp)
            if (conv.type == "topic") {
                val list = updatedTopics[conv.groupId]
                val index = list?.indexOfFirst { it.id == conv.ref } ?: -1
                if (list != null && index >= 0) {
                    list[index] = list[index].copy(
                        preview = preview.text,
                        time = time,
                        unread = unread,
                        timestamp = timestamp,
                    )
                }
            }
            conv.copy(
                unread = unread,
                preview = preview.text,
                timestamp = timestamp,
                time = time,
            )
        }
        val sortedConvs = sortConvs(updatedConvs)
        val sortedTopics = updatedTopics.mapValues { sortTopics(it.value) }

        state = state.copy(
            groups = groups,
            members = members,
            inboxLoaded = true,
            memberList = ChatHelpers.rebuildDirectory(members),
            topics = sortedTopics,
            convs = sortedConvs,
            routes = routes,
            previews = inbox.previews,
            selfAvatar = inbox.selfAvatar,
            seen = seen,
        )
        if (state.active && !ChatHelpers.showingMessages(state)) {
            runtimeActions.refreshOverview(silent = true)
        }
    }

    private fun latestPreview(key: String): PreviewDto? {
        val route = state.routes[key] ?: return null
        val latest = state.previews[route.topicId]
        val cached = state.pages[key]?.list?.lastOrNull()
        return when {
            cached != null && (latest == null || cached.id >= latest.id) ->
                PreviewDto(cached.id, cached.text, cached.createdAt)
            else -> latest
        }
    }

    private fun applyPreviewForKey(key: String) {
        val conv = state.convs.firstOrNull { "${it.type}:${it.ref}" == key } ?: return
        val preview = latestPreview(key)
        val seen = state.seen.toMutableMap()
        if (!seen.containsKey(key)) seen[key] = preview?.id ?: 0L
        if (preview == null) {
            state = state.copy(seen = seen)
            return
        }
        if (key == ChatHelpers.currentChatKey(state) && ChatHelpers.showingMessages(state) && foreground) {
            seen[key] = preview.id
        }
        val unread = if (preview.id > (seen[key] ?: 0L)) 1 else 0
        val timestamp = if (preview.createdAt > 0L) preview.createdAt else conv.timestamp
        val time = ChatHelpers.stamp(timestamp)
        var updatedTopics = state.topics
        if (conv.type == "topic") {
            val list = state.topics[conv.groupId]?.toMutableList()
            val index = list?.indexOfFirst { it.id == conv.ref } ?: -1
            if (list != null && index >= 0) {
                list[index] = list[index].copy(
                    preview = preview.text,
                    time = time,
                    unread = unread,
                    timestamp = timestamp,
                )
                updatedTopics = state.topics + (conv.groupId to sortTopics(list))
            }
        }
        val updatedConvs = sortConvs(
            state.convs.map {
                if (it === conv) {
                    it.copy(
                        unread = unread,
                        preview = preview.text,
                        timestamp = timestamp,
                        time = time,
                    )
                } else it
            },
        )
        state = state.copy(
            seen = seen,
            convs = updatedConvs,
            topics = updatedTopics,
        )
    }

    private fun bumpConversationPreview(key: String, text: String, at: Long) {
        val conv = state.convs.firstOrNull { "${it.type}:${it.ref}" == key } ?: return
        val previewText = text.trim().ifEmpty { conv.preview }
        val time = ChatHelpers.stamp(at)
        var updatedTopics = state.topics
        if (conv.type == "topic") {
            val list = state.topics[conv.groupId]?.toMutableList()
            val index = list?.indexOfFirst { it.id == conv.ref } ?: -1
            if (list != null && index >= 0) {
                list[index] = list[index].copy(preview = previewText, timestamp = at, time = time)
                updatedTopics = state.topics + (conv.groupId to sortTopics(list))
            }
        }
        state = state.copy(
            topics = updatedTopics,
            convs = sortConvs(
                state.convs.map {
                    if ("${it.type}:${it.ref}" == key) {
                        it.copy(preview = previewText, timestamp = at, time = time)
                    } else it
                },
            ),
        )
    }

    private fun markChannelVisible(channelId: String) {
        if (channelId.isEmpty()) return
        state = state.copy(
            groups = state.groups.map {
                if (it.id == channelId && it.hiddenInAll) it.copy(hiddenInAll = false) else it
            },
            convs = state.convs.map {
                if (it.type != "topic" && it.channelId == channelId && it.hiddenInAll) {
                    it.copy(hiddenInAll = false)
                } else it
            },
        )
    }

    private fun setChannelHiddenLocal(channelId: String, hidden: Boolean) {
        state = state.copy(
            groups = state.groups.map { if (it.id == channelId) it.copy(hiddenInAll = hidden) else it },
            convs = state.convs.map {
                if (it.type != "topic" && it.channelId == channelId) it.copy(hiddenInAll = hidden) else it
            },
        )
    }

    private fun rollbackChannelHidden(channelId: String, previous: Boolean, expected: Boolean) {
        val current = state.groups.firstOrNull { it.id == channelId }?.hiddenInAll
            ?: state.convs.firstOrNull { it.type != "topic" && it.channelId == channelId }?.hiddenInAll
            ?: return
        if (current != expected) return
        setChannelHiddenLocal(channelId, previous)
    }

    fun hideChannelInAll(conv: Conversation) = setChannelHiddenInAll(conv, true)

    fun setChannelHiddenInAll(conv: Conversation, hidden: Boolean) {
        if (conv.type != "group" && conv.type != "dm") return
        val channelId = conv.channelId.ifEmpty { if (conv.type == "group") conv.ref else "" }
        if (channelId.isEmpty()) return
        val current = state.convs.firstOrNull { it.type == conv.type && it.ref == conv.ref } ?: conv
        val previous = state.groups.firstOrNull { it.id == channelId }?.hiddenInAll ?: current.hiddenInAll
        if (previous == hidden) return
        setChannelHiddenLocal(channelId, hidden)
        val gen = generation
        viewModelScope.launch {
            try {
                repository.setChannelHiddenInAll(channelId, hidden)
            } catch (failure: HttpFailure) {
                if (gen != generation) return@launch
                rollbackChannelHidden(channelId, previous, hidden)
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                } else if (failure.status == 404) {
                    toast(Loc.t("请先更新电脑端", "Update desktop app first"))
                } else {
                    toast(Loc.t("隐藏失败，请重试", "Hide failed. Try again."))
                }
            } catch (_: Exception) {
                if (gen != generation) return@launch
                rollbackChannelHidden(channelId, previous, hidden)
                toast(Loc.t("隐藏失败，请重试", "Hide failed. Try again."))
            }
        }
    }

    private fun setTopicStatusLocal(groupId: String, topicRawId: String, topicKey: String, status: String) {
        val list = state.topics[groupId] ?: return
        val updatedList = list.map {
            if (it.id == topicKey || it.rawId == topicRawId) it.copy(status = status) else it
        }
        state = state.copy(
            topics = state.topics + (groupId to updatedList),
            convs = state.convs.map {
                if (it.type == "topic" &&
                    (it.ref == topicKey || (it.channelId == groupId && it.topicRaw == topicRawId))
                ) {
                    it.copy(status = status)
                } else it
            },
        )
    }

    private fun rollbackTopicStatus(
        groupId: String,
        topicRawId: String,
        topicKey: String,
        previous: String,
        expected: String,
    ) {
        val current = state.topics[groupId]
            ?.firstOrNull { it.id == topicKey || it.rawId == topicRawId }
            ?.status ?: return
        if (current != expected) return
        setTopicStatusLocal(groupId, topicRawId, topicKey, previous)
    }

    fun setTopicStatus(groupId: String, topicRawId: String, topicKey: String, status: String) {
        if (status != "open" && status != "resolved") return
        val list = state.topics[groupId] ?: return
        val topic = list.firstOrNull { it.id == topicKey || it.rawId == topicRawId } ?: return
        if (topic.status == status) return
        val key = topic.id
        val previous = topic.status
        setTopicStatusLocal(groupId, topicRawId, key, status)
        val gen = generation
        viewModelScope.launch {
            try {
                repository.setTopicStatus(groupId, topic.rawId, status)
            } catch (failure: HttpFailure) {
                if (gen != generation) return@launch
                rollbackTopicStatus(groupId, topicRawId, key, previous, status)
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                } else if (failure.status == 404) {
                    toast(Loc.t("请先更新电脑端", "Update desktop app first"))
                } else {
                    toast(Loc.t("操作失败，请重试", "Action failed. Try again."))
                }
            } catch (_: Exception) {
                if (gen != generation) return@launch
                rollbackTopicStatus(groupId, topicRawId, key, previous, status)
                toast(Loc.t("操作失败，请重试", "Action failed. Try again."))
            }
        }
    }

    private fun backoff() {
        delayMs = min(16000L, (if (delayMs == 0L) 1250L else delayMs) * 2)
        retryAt = now() + delayMs
    }

    private fun handleUnauthorized(showingMessages: Boolean) {
        sessions.clear()
        repository.clearPairing()
        stopPairedDiscovery()
        clearCache()
        cancelSyncRequests()
        syncKeepAlive(false, 0)
        backgroundSince = 0L
        lastActiveWorkAt = 0L
        if (showingMessages) {
            generation++
            bridge = null
            state = state.copy(
                active = false,
                variant = Variant.Unauthorized,
                overlay = Overlay.None,
                runtime = state.runtime.copy(sheet = RuntimeSheet.None, confirm = null, busy = false),
                quota = QuotaUiState(),
            )
        } else {
            resetSession(Screen.Connect)
            toast(Loc.t("会话已失效，请重新扫码", "Session expired. Please scan again."))
        }
    }

    fun loadMessages(older: Boolean = false, force: Boolean = false, interruptStale: Boolean = false) {
        val key = ChatHelpers.currentChatKey(state)
        if (!state.active || !ChatHelpers.showingMessages(state)) return
        if (!older && !force && workspaceActions.isAnchored(key)) return
        val route = state.routes[key]
        if (route == null) {
            refresh(manual = true, interruptStale = interruptStale)
            return
        }
        val page = state.pages[key] ?: PageState()
        if (page.busy) {
            if (interruptStale && !older) {
                messageLoadJobs.remove(key)?.cancel()
            } else {
                if (force) {
                    state = state.copy(pages = state.pages + (key to page.copy(again = true)))
                }
                return
            }
        }
        val seq = (messageLoadSeq[key] ?: 0L) + 1L
        messageLoadSeq[key] = seq
        state = state.copy(pages = state.pages + (key to page.copy(busy = true)))
        val gen = generation
        val job = viewModelScope.launch {
            try {
                val before = if (older && (state.pages[key]?.list?.isNotEmpty() == true)) {
                    state.pages.getValue(key).list.first().id
                } else 0L
                val isCurrent = {
                    gen == generation &&
                        ChatHelpers.currentChatKey(state) == key &&
                        messageLoadSeq[key] == seq
                }
                var load = repository.fetchPageWithRaw(route, before, isCurrent) ?: return@launch
                var data: MessagePageDto = load.page
                var rawList: MutableList<JValue>? = load.rawMessages?.toMutableList()
                if (!isCurrent()) return@launch
                val incoming = data.messages.toMutableList()
                val currentPage = state.pages[key] ?: PageState()
                val boundary = currentPage.list.lastOrNull()?.id
                if (!older && boundary != null && incoming.isNotEmpty()) {
                    var cursor = incoming.minOf { it.id }
                    while (data.hasMore && cursor > boundary) {
                        if ((!foreground && !shouldBackgroundSync()) || !isCurrent()) {
                            return@launch
                        }
                        load = repository.fetchPageWithRaw(route, cursor, isCurrent) ?: return@launch
                        data = load.page
                        val nextRaw = load.rawMessages
                        rawList = if (rawList == null || nextRaw == null) null else (rawList + nextRaw).toMutableList()
                        if (data.messages.isEmpty()) break
                        val next = data.messages.minOf { it.id }
                        if (next >= cursor) throw ApiException("invalid pagination cursor")
                        incoming.addAll(data.messages)
                        cursor = next
                    }
                }
                val floor = incoming.minOfOrNull { it.id } ?: Long.MAX_VALUE
                val keep = when {
                    older -> currentPage.list
                    data.hasMore -> currentPage.list.filter { it.id < floor }
                    else -> emptyList()
                }
                val merged = LinkedHashMap<Long, MessageDto>()
                keep.forEach { merged[it.id] = it }
                val existingById = currentPage.list.associateBy { it.id }
                incoming.forEach { message ->
                    val old = merged[message.id] ?: existingById[message.id]
                    merged[message.id] = if (old != null) ToolWindows.reconcile(old, message) else message
                }
                val sorted = merged.values.sortedBy { it.id }
                val knownIds = state.pages[key]?.list?.map { it.id }?.toSet().orEmpty()
                val freshServer = if (older) emptyList() else sorted.filter { it.id !in knownIds }
                val pendingAfter = reconcilePending(state.pendingMessages[key].orEmpty(), freshServer)
                val more = if (older || keep.isEmpty()) {
                    data.hasMore && incoming.isNotEmpty()
                } else {
                    currentPage.hasMore
                }
                state = state.copy(
                    pages = state.pages + (key to currentPage.copy(list = sorted, hasMore = more, loaded = true)),
                    pendingMessages = if (pendingAfter.isEmpty()) {
                        state.pendingMessages - key
                    } else {
                        state.pendingMessages + (key to pendingAfter)
                    },
                )
                applyPreviewForKey(key)
                recordActiveWorkIfNeeded()
                if (!foreground) {
                    updateBackgroundKeepAlive()
                }
                if (!older && rawList != null && rawList.isNotEmpty()) {
                    val raw = Json.stringify(rawList)
                    if (cachedPageRaw[key] != raw) {
                        cachedPageRaw[key] = raw
                        persistCache()
                    }
                }
                if (key == ChatHelpers.currentChatKey(state)) {
                    delayMs = 0L
                    retryAt = 0L
                    if (state.variant == Variant.Offline) {
                        state = state.copy(variant = Variant.Normal, pageError = 0)
                    }
                }
            } catch (err: CancellationException) {
                throw err
            } catch (failure: HttpFailure) {
                if (gen != generation || messageLoadSeq[key] != seq) return@launch
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                    return@launch
                }
                if (foreground && key == ChatHelpers.currentChatKey(state)) {
                    state = state.copy(pageError = failure.status)
                    backoff()
                    if (state.variant != Variant.Offline) {
                        state = state.copy(variant = Variant.Offline)
                    }
                }
            } catch (_: Exception) {
                if (gen == generation && messageLoadSeq[key] == seq && foreground && key == ChatHelpers.currentChatKey(state)) {
                    state = state.copy(pageError = 0)
                    backoff()
                    if (state.variant != Variant.Offline) {
                        state = state.copy(variant = Variant.Offline)
                    }
                }
            } finally {
                if (gen == generation && messageLoadSeq[key] == seq) {
                    messageLoadJobs.remove(key)
                    val latest = state.pages[key]
                    if (latest != null) {
                        val again = latest.again
                        state = state.copy(
                            pages = state.pages + (key to latest.copy(busy = false, again = false)),
                        )
                        if (again && key == ChatHelpers.currentChatKey(state)) {
                            loadMessages(false, true)
                        }
                    }
                }
            }
        }
        messageLoadJobs[key] = job
    }

    private fun drainOutbox() {
        val queue = outbox ?: return
        if (!foreground || state.unpairing || draining?.isActive == true || queue.entries.isEmpty()) return
        val epoch = generation
        draining = viewModelScope.launch {
            for (item in queue.entries) {
                if (epoch != generation || !foreground || state.unpairing) break
                if (item.claimed) continue
                // A queued send keeps the original destination even before the inbox has loaded.
                // Never send if the same local conversation key now resolves to another route.
                val currentRoute = state.routes[item.key]
                if (currentRoute != null && currentRoute != item.route) continue
                if (!withContext(ioDispatcher) { queue.claim(item) } || generation != epoch) break
                val status = try {
                    repository.send(item.route, item.text, emptyList(), item.reply)
                    if (withContext(ioDispatcher) { queue.remove(item) }) "sent" else "unconfirmed"
                } catch (_: OwnerUnavailable) {
                    withContext(ioDispatcher) { queue.release(item) }
                    break
                } catch (cancelled: CancellationException) {
                    throw cancelled
                } catch (_: Exception) {
                    "unconfirmed"
                }
                if (epoch != generation) break
                val remaining = state.pendingMessages[item.key].orEmpty().map {
                    if (it.id == item.id) it.copy(status = status) else it
                }
                state = state.copy(pendingMessages = state.pendingMessages + (item.key to remaining))
                if (status == "unconfirmed") break
                if (ChatHelpers.currentChatKey(state) == item.key) loadMessages(false, true)
            }
        }
    }

    fun sendMessage() {
        val key = ChatHelpers.currentChatKey(state)
        val route = state.routes[key]
        if (!state.active || route == null || state.sending.contains(key)) return
        workspaceActions.clearAnchor(key)
        val text = (state.drafts[key] ?: "").replace('\u00a0', ' ').trim()
        val images = state.draftImages[key].orEmpty()
        if (text.isEmpty() && images.isEmpty()) return
        if (text.isNotEmpty() && (text.codePointCount(0, text.length) > 16000 ||
                text.toByteArray(Charsets.UTF_8).size > 16384)
        ) {
            toast(Loc.t("消息过长，请分段发送", "Message too long. Split it into parts."))
            return
        }
        val draft = state.drafts[key] ?: ""
        val quote = state.quotes[key]
        val gen = generation
        val localId = --localMessageSeq
        val pending = MessageDto(
            id = localId,
            kind = "user",
            text = text,
            status = "sending",
            createdAt = System.currentTimeMillis(),
            images = images.map { MessageImageDto(it.mimeType, it.data) },
            triggerId = quote?.id ?: 0L,
        )
        state = state.copy(
            sending = state.sending + key,
            pendingMessages = state.pendingMessages + (key to (state.pendingMessages[key].orEmpty() + pending)),
            drafts = state.drafts - key,
            draftImages = state.draftImages - key,
            quotes = state.quotes - key,
        )
        fun restoreDraft() {
            val currentDraft = state.drafts[key] ?: ""
            val currentImages = state.draftImages[key].orEmpty()
            val pendingLeft = state.pendingMessages[key].orEmpty().filterNot { it.id == localId }
            state = state.copy(
                pendingMessages = if (pendingLeft.isEmpty()) {
                    state.pendingMessages - key
                } else {
                    state.pendingMessages + (key to pendingLeft)
                },
                drafts = if (currentDraft.isEmpty()) state.drafts + (key to draft) else state.drafts,
                draftImages = if (currentImages.isEmpty()) state.draftImages + (key to images) else state.draftImages,
                quotes = if (quote != null && state.quotes[key] == null) {
                    state.quotes + (key to quote)
                } else {
                    state.quotes
                },
            )
        }
        val meshQueue = outbox
        val entry = DeferredSend(localId, key, route, text, quote?.id ?: 0L, pending.createdAt)
        viewModelScope.launch {
            var claimed = false
            fun markUnconfirmed() {
                state = state.copy(
                    pendingMessages = state.pendingMessages + (key to state.pendingMessages[key].orEmpty().map {
                        if (it.id == localId) it.copy(status = "unconfirmed") else it
                    }),
                    failedKey = key,
                )
            }
            try {
                if (outbox?.entries?.any { it.key == key && !it.claimed } == true) throw OwnerUnavailable()
                if (meshQueue != null && images.isEmpty()) {
                    // A crash after dispatch must leave a durable, never-auto-replayed record.
                    claimed = withContext(ioDispatcher) { meshQueue.enqueue(entry.copy(claimed = true)) }
                    if (generation != gen) return@launch
                    if (!claimed) {
                        restoreDraft()
                        toast(Loc.t("发送队列不可用，草稿已保留", "Send queue unavailable. Draft kept."))
                        return@launch
                    }
                }
                repository.send(route, text, images, quote?.id ?: 0L)
                val committed = !claimed || withContext(ioDispatcher) { meshQueue!!.remove(entry) }
                if (gen != generation) return@launch
                if (!committed) {
                    markUnconfirmed()
                    return@launch
                }
                val pendingSent = state.pendingMessages[key].orEmpty().map {
                    if (it.id == localId) it.copy(status = "sent") else it
                }
                if (pendingSent.isNotEmpty()) {
                    state = state.copy(pendingMessages = state.pendingMessages + (key to pendingSent))
                }
                val sentAt = now()
                bumpConversationPreview(key, text, sentAt)
                if (key.startsWith("dm:") || key.startsWith("group:")) {
                    markChannelVisible(route.groupId)
                }
                if (ChatHelpers.currentChatKey(state) == key) loadMessages(false, true)
            } catch (_: OwnerUnavailable) {
                if (gen != generation) return@launch
                val saved = images.isEmpty() && meshQueue != null && withContext(ioDispatcher) {
                    if (claimed) meshQueue.release(entry) else meshQueue.enqueue(entry)
                }
                if (gen != generation) return@launch
                if (saved) {
                    val updated = state.pendingMessages[key].orEmpty().map { if (it.id == localId) entry.message() else it }
                    state = state.copy(pendingMessages = state.pendingMessages + (key to updated))
                    toast(Loc.t("已保存，执行节点上线后自动发送", "Saved. Will send when the execution node reconnects."))
                } else {
                    if (claimed) markUnconfirmed() else restoreDraft()
                    toast(Loc.t("执行节点离线，消息未发送", "Execution node offline. Message not sent."))
                }
            } catch (_: RouteWriteUncertainException) {
                if (gen == generation) {
                    if (meshQueue == null) restoreDraft() else markUnconfirmed()
                    state = state.copy(failedKey = key)
                    toast(
                        Loc.t(
                            "线路切换，发送结果未确认，请检查后再重试",
                            "Connection switched. Send result unconfirmed; check before retrying.",
                        ),
                    )
                }
            } catch (cancelled: CancellationException) {
                throw cancelled
            } catch (failure: HttpFailure) {
                if (gen != generation) return@launch
                if (claimed && failure.status in listOf(401, 403)) withContext(ioDispatcher) { meshQueue!!.remove(entry) }
                if (failure.status == 401) {
                    if (gen == generation) restoreDraft()
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                    return@launch
                }
                if (gen == generation) {
                    if (meshQueue != null && failure.status !in listOf(401, 403)) markUnconfirmed() else restoreDraft()
                    state = state.copy(failedKey = key)
                    toast(Loc.t("发送未确认，请检查会话", "Send unconfirmed. Check the conversation."))
                }
            } catch (_: Exception) {
                if (gen == generation) {
                    if (meshQueue != null) markUnconfirmed() else restoreDraft()
                    state = state.copy(failedKey = key)
                    toast(Loc.t("发送未确认，请检查会话", "Send unconfirmed. Check the conversation."))
                }
            } finally {
                if (gen == generation) {
                    state = state.copy(sending = state.sending - key)
                }
            }
        }
    }

    fun dismissUnconfirmedSend(key: String, id: Long) {
        if (state.pendingMessages[key].orEmpty().none { it.id == id && it.status == "unconfirmed" }) return
        val epoch = generation
        val queue = outbox
        val item = queue?.entries?.find { it.id == id && it.key == key }
        viewModelScope.launch {
            if (item != null && !withContext(ioDispatcher) { queue.remove(item) }) return@launch
            if (epoch != generation) return@launch
            val left = state.pendingMessages[key].orEmpty().filterNot { it.id == id }
            state = state.copy(pendingMessages = state.pendingMessages + (key to left),
                failedKey = if (state.failedKey == key && left.none { it.status == "unconfirmed" }) "" else state.failedKey)
        }
    }

    private fun reconcilePending(pending: List<MessageDto>, server: List<MessageDto>): List<MessageDto> {
        if (pending.isEmpty()) return pending
        val available = server.filter { it.kind == "user" }.toMutableList()
        val remaining = mutableListOf<MessageDto>()
        for (item in pending) {
            if (item.status == "deferred" || item.status == "unconfirmed") {
                remaining += item
                continue
            }
            val match = available.indexOfFirst { message ->
                message.text == item.text &&
                    message.images.size == item.images.size &&
                    message.triggerId == item.triggerId
            }
            if (match >= 0) available.removeAt(match) else remaining += item
        }
        return remaining
    }

    fun createTopic() {
        val title = state.newTopicDraft.trim()
        val groupId = state.newTopicGroup
        if (title.isEmpty() || creating) return
        if (title.toByteArray(Charsets.UTF_8).size > 512) {
            toast(Loc.t("标题过长，请缩短后重试", "Shorten the title and retry"))
            return
        }
        creating = true
        val gen = generation
        viewModelScope.launch {
            try {
                val item = repository.createTopic(groupId, title)
                if (gen != generation) return@launch
                val group = ChatHelpers.findGroup(state, groupId) ?: throw ApiException("group")
                val topicTime = ChatHelpers.firstTimestamp(item.createdAt, item.updatedAt, now())
                val topic = TopicView(
                    id = ChatKeys.topicKey(groupId, item.id),
                    rawId = item.id,
                    groupId = groupId,
                    title = item.title,
                    kind = item.kind,
                    status = item.status,
                    timestamp = topicTime,
                    createdAt = item.createdAt,
                    time = ChatHelpers.stamp(topicTime),
                )
                val topicList = sortTopics(listOf(topic) + (state.topics[groupId] ?: emptyList()))
                val conv = Conversation(
                    type = "topic",
                    ref = topic.id,
                    title = topic.title,
                    preview = group.name,
                    groupId = groupId,
                    topicRaw = item.id,
                    timestamp = topicTime,
                    time = ChatHelpers.stamp(topicTime),
                    channelId = groupId,
                    status = item.status,
                    hiddenInAll = false,
                )
                state = state.copy(
                    topics = state.topics + (groupId to topicList),
                    convs = sortConvs(listOf(conv) + state.convs),
                    routes = state.routes + ("topic:${topic.id}" to Route(groupId, item.id)),
                )
                if (state.screen == Screen.NewTopic && state.newTopicGroup == groupId) {
                    openTopicChat(topic.id)
                }
            } catch (failure: HttpFailure) {
                if (gen != generation) return@launch
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                } else if (gen == generation) {
                    toast(Loc.t("创建未确认，请刷新话题列表", "Creation unconfirmed. Refresh topics."))
                }
            } catch (_: Exception) {
                if (gen == generation) {
                    toast(Loc.t("创建未确认，请刷新话题列表", "Creation unconfirmed. Refresh topics."))
                }
            } finally {
                if (gen == generation) creating = false
            }
        }
    }

    fun openDM(memberKey: String) {
        val member = state.members[memberKey]
        if (member == null || member.id.isEmpty()) {
            toast(Loc.t("请更新电脑端后再试", "Update the desktop app first"))
            return
        }
        if (opening) return
        opening = true
        val gen = generation
        val page = state.screen
        val origin = state.overlay
        viewModelScope.launch {
            try {
                val lookup = repository.openDm(member.group, member.id)
                if (gen != generation) return@launch
                val group = lookup.group
                val peerDto = group.members.first()
                val key = ChatKeys.memberKey(group.id, peerDto)
                val existing = state.members[key]
                val peer = (existing ?: MemberView(
                    key = key,
                    profile = peerDto.profileId,
                    group = group.id,
                    id = peerDto.id,
                    avatar = peerDto.avatar,
                    agent = peerDto.agentKind,
                    name = peerDto.name.ifEmpty { peerDto.handle },
                    handle = peerDto.handle,
                    host = peerDto.remote.ifEmpty { Loc.t("本机", "Local") },
                    model = ChatFormat.modelDisplay(peerDto.model).ifEmpty { peerDto.agentKind.ifEmpty { "Agent" } },
                    color = "c${1 + (state.members.size % 5)}",
                    enabled = peerDto.enabled,
                )).copy(dmId = group.id)
                val members = state.members + (key to peer)
                var convs = state.convs
                if (convs.none { it.type == "dm" && it.ref == key }) {
                    val fallback = ChatHelpers.firstTimestamp(
                        lookup.topic.createdAt,
                        group.createdAt,
                        group.updatedAt,
                    )
                    convs = listOf(
                        Conversation(
                            type = "dm",
                            ref = key,
                            title = peer.name,
                            host = peer.host,
                            preview = peer.model,
                            timestamp = fallback,
                            time = ChatHelpers.stamp(fallback),
                            channelId = group.id,
                            status = "open",
                            hiddenInAll = group.hiddenInAll,
                        ),
                    ) + convs
                }
                convs = sortConvs(convs)
                state = state.copy(
                    members = members,
                    memberList = ChatHelpers.rebuildDirectory(members),
                    routes = state.routes + ("dm:$key" to Route(group.id, lookup.topic.id)),
                    convs = convs,
                )
                if (state.screen == page && state.overlay == origin) openDmChat(key)
            } catch (failure: HttpFailure) {
                if (gen != generation) return@launch
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                } else if (gen == generation) {
                    toast(Loc.t("无法开启私聊，请检查成员和连接", "Cannot open chat. Check member and connection."))
                }
            } catch (_: Exception) {
                if (gen == generation) {
                    toast(Loc.t("无法开启私聊，请检查成员和连接", "Cannot open chat. Check member and connection."))
                }
            } finally {
                if (gen == generation) opening = false
            }
        }
    }

    fun openGroup(groupId: String) {
        if (guardUnauthorized()) return
        workspaceActions.clearAnchor()
        val id = groupId.ifEmpty { state.groupId }
        val tab = if (state.routes.containsKey("group:$id")) GroupTab.Messages else GroupTab.Topics
        state = state.copy(groupId = id, groupTab = tab, screen = Screen.Group, overlay = Overlay.None, highlightMessageId = 0L)
        if (ChatHelpers.showingMessages(state)) loadMessages()
    }

    fun openGroupTopics(groupId: String? = null) {
        if (guardUnauthorized()) return
        val id = groupId ?: state.groupId
        state = state.copy(groupId = id, groupTab = GroupTab.Topics, screen = Screen.Group, overlay = Overlay.None, highlightMessageId = 0L)
    }

    fun openTopicChat(topicKey: String) {
        if (guardUnauthorized()) return
        workspaceActions.clearAnchor()
        val found = ChatHelpers.findTopic(state, topicKey) ?: return
        val group = found.second ?: return
        val fromHome = when (state.screen) {
            Screen.Home -> true
            Screen.TopicChat -> state.topicFromHome
            else -> false
        }
        state = state.copy(
            topicId = topicKey,
            groupId = group.id,
            screen = Screen.TopicChat,
            topicFromHome = fromHome,
            overlay = Overlay.None,
            highlightMessageId = 0L,
        )
        if (ChatHelpers.showingMessages(state)) loadMessages()
    }

    fun openDmChat(memberKey: String) {
        if (guardUnauthorized()) return
        workspaceActions.clearAnchor()
        val key = ChatHelpers.memberKeyOf(state, memberKey)
        if (state.members[key]?.enabled == false) {
            toast(Loc.t("该成员已停用", "This member is disabled"))
            return
        }
        if (!state.routes.containsKey("dm:$key")) {
            openDM(key)
            return
        }
        state = state.copy(dmKey = key, screen = Screen.DmChat, overlay = Overlay.None, highlightMessageId = 0L)
        if (ChatHelpers.showingMessages(state)) loadMessages()
    }

    fun openNewTopic(groupId: String?) {
        if (guardUnauthorized()) return
        if (groupId.isNullOrEmpty()) {
            toast(Loc.t("请先在电脑创建群聊", "Create a group on your computer first"))
            return
        }
        state = state.copy(
            newTopicGroup = groupId,
            newTopicDraft = "",
            screen = Screen.NewTopic,
            overlay = Overlay.None,
            highlightMessageId = 0L,
        )
    }

    fun goNewTopic() {
        if (guardUnauthorized()) return
        if (state.screen != Screen.Home) {
            openNewTopic(state.groupId)
        } else if (state.groups.size > 1) {
            state = state.copy(overlay = Overlay.Groups)
        } else {
            openNewTopic(state.groups.firstOrNull()?.id)
        }
    }

    fun openOverlay(overlay: Overlay) {
        if (guardUnauthorized()) return
        state = state.copy(overlay = overlay)
        if (overlay == Overlay.GroupInfo) memberActions.ensureDirectoryLoaded()
    }

    // Keep one runtime control flow; the group-info menu replaces the old
    // duplicate status cards without changing runtime authorization.
    fun openGroupRuntimeControls(groupId: String) {
        if (guardUnauthorized() || state.screen != Screen.Group) return
        if (state.groups.none { it.id == groupId } || state.groupId != groupId) return
        closeOverlay()
        runtimeActions.openActions(groupId, state.routes["group:$groupId"]?.topicId.orEmpty())
    }

    fun closeOverlay() {
        state = state.copy(overlay = Overlay.None)
    }

    fun openConfirm(repair: Boolean) {
        state = state.copy(repair = repair, unpairFailed = false, overlay = Overlay.Confirm)
    }

    fun openDmPicker() {
        if (state.memberList.none { it.enabled }) {
            toast(Loc.t("暂无可私聊的启用成员", "No enabled members yet"))
        }
        openOverlay(Overlay.DmPicker)
    }

    fun switchGroupTab(tab: GroupTab) {
        if (guardUnauthorized()) return
        if (tab == GroupTab.Messages && !state.routes.containsKey(ChatHelpers.currentChatKey(state))) {
            toast(Loc.t("该群暂无主话题", "No main topic in this group"))
            return
        }
        state = state.copy(groupTab = tab)
        if (ChatHelpers.showingMessages(state)) loadMessages()
    }

    fun unpair() {
        if (state.unpairing) return
        if (state.repair) {
            // Re-pairing keeps the saved authorization so the desktop can rotate it
            // in place. The server copy is only replaced after a matching pairing succeeds.
            state = state.copy(overlay = Overlay.None, unpairing = false, unpairFailed = false)
            openScreen(Screen.Scan)
            return
        }
        val gen = generation
        state = state.copy(unpairing = true)
        viewModelScope.launch {
            try {
                val remote = unpairRemote
                if (remote != null) remote() else repository.unpair()
                if (gen != generation) return@launch
                sessions.clear()
                clearCache()
                prefs.edit().remove("pairedBefore").apply()
                state = state.copy(pairedBefore = false, quota = QuotaUiState())
                openScreen(Screen.Connect)
                toast(Loc.t("已取消配对", "Unpaired"))
            } catch (failure: HttpFailure) {
                if (gen != generation) return@launch
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                } else if (gen == generation) {
                    state = state.copy(unpairing = false, unpairFailed = true)
                }
            } catch (_: Exception) {
                if (gen == generation) {
                    state = state.copy(unpairing = false, unpairFailed = true)
                }
            }
        }
    }

    fun forgetLocal() {
        sessions.clear()
        clearCache()
        prefs.edit().remove("pairedBefore").apply()
        state = state.copy(pairedBefore = false)
        openScreen(Screen.Connect)
    }

    fun toggleTool(toolKey: String, messageId: Long = 0L) {
        if (guardUnauthorized()) return
        val current = state.openTools[toolKey] ?: state.showExecutionDetails
        state = state.copy(openTools = state.openTools + (toolKey to !current))
        if (!current && messageId > 0L) {
            val message = state.pages[ChatHelpers.currentChatKey(state)]?.list?.firstOrNull { it.id == messageId }
            if (message != null && ToolWindows.nextLoadCursor(message) == 0) loadOlderTools(messageId)
        }
    }

    fun loadOlderTools(messageId: Long) {
        if (!state.active || messageId <= 0L) return
        val key = ChatHelpers.currentChatKey(state)
        val route = state.routes[key] ?: return
        val loadKey = "$key:$messageId"
        if (state.loadingTools.contains(loadKey)) return
        val currentPage = state.pages[key] ?: return
        val message = currentPage.list.firstOrNull { it.id == messageId } ?: return
        val before = ToolWindows.nextLoadCursor(message) ?: return
        state = state.copy(loadingTools = state.loadingTools + loadKey)
        val gen = generation
        viewModelScope.launch {
            try {
                val isCurrent = { gen == generation && ChatHelpers.currentChatKey(state) == key }
                val page = repository.fetchTools(route, messageId, before, isCurrent) ?: return@launch
                if (gen != generation || ChatHelpers.currentChatKey(state) != key) return@launch
                val latestPage = state.pages[key] ?: return@launch
                val updated = latestPage.list.map { item ->
                    if (item.id != messageId) {
                        item
                    } else {
                        ToolWindows.applyPage(item, page, latest = before == 0)
                    }
                }
                state = state.copy(pages = state.pages + (key to latestPage.copy(list = updated)))
            } catch (failure: HttpFailure) {
                if (gen != generation) return@launch
                if (failure.status == 401) {
                    handleUnauthorized(ChatHelpers.showingMessages(state))
                    return@launch
                }
                if (gen == generation) toast(Loc.t("加载更早工具记录失败", "Failed to load earlier tool calls"))
            } catch (_: Exception) {
                if (gen == generation) toast(Loc.t("加载更早工具记录失败", "Failed to load earlier tool calls"))
            } finally {
                if (gen == generation && state.loadingTools.contains(loadKey)) {
                    state = state.copy(loadingTools = state.loadingTools - loadKey)
                }
            }
        }
    }

    fun setFilter(filter: HomeFilter) {
        state = state.copy(homeFilter = filter)
    }

    fun setHomeQuery(query: String) {
        state = state.copy(homeQuery = query)
    }

    fun setContactQuery(query: String) {
        state = state.copy(contactQuery = query)
    }

    fun setDraft(key: String, text: String) {
        if (key.isEmpty()) return
        state = state.copy(drafts = if (text.isEmpty()) state.drafts - key else state.drafts + (key to text))
    }

    fun setNewTopicDraft(text: String) {
        state = state.copy(newTopicDraft = text)
    }

    fun insertMention(handle: String) {
        val key = ChatHelpers.currentChatKey(state)
        if (key.isEmpty()) return
        val route = state.routes[key]
        val members = route?.let { ChatHelpers.membersOf(state, it.groupId) }.orEmpty()
        val member = members.firstOrNull { it.handle == handle || it.key == handle || it.name == handle }
        if (member != null && !member.enabled) {
            toast(Loc.t("该成员已停用", "This member is disabled"))
            return
        }
        if (member != null) {
            val current = state.drafts[key] ?: ""
            if (MentionLogic.isMentioned(current, member, members)) return
            val next = MentionLogic.insert(current, member, members)
            state = state.copy(drafts = if (next.isEmpty()) state.drafts - key else state.drafts + (key to next))
            return
        }
        val current = state.drafts[key] ?: ""
        val next = if (current.isEmpty() || current.endsWith(" ") || current.endsWith("\n")) {
            "$current@$handle "
        } else {
            "$current @$handle "
        }
        state = state.copy(drafts = state.drafts + (key to next))
    }

    fun toggleMention(memberKey: String) {
        val key = ChatHelpers.currentChatKey(state)
        if (key.isEmpty()) return
        val route = state.routes[key] ?: return
        val members = ChatHelpers.membersOf(state, route.groupId).filter { it.enabled }
        val member = members.firstOrNull { it.key == memberKey || it.handle == memberKey } ?: return
        val current = state.drafts[key] ?: ""
        val next = MentionLogic.toggle(current, member, members)
        state = state.copy(drafts = if (next.isEmpty()) state.drafts - key else state.drafts + (key to next))
    }

    fun addDraftImage(image: DraftImage) {
        val key = ChatHelpers.currentChatKey(state)
        if (key.isEmpty()) return
        val current = state.draftImages[key].orEmpty()
        if (current.size >= 4) {
            toast(Loc.t("最多添加 4 张图片", "Up to 4 images"))
            return
        }
        val mime = image.mimeType.lowercase()
        if (mime !in setOf("image/png", "image/jpeg", "image/webp", "image/gif")) {
            toast(Loc.t("图片读取失败或超过大小限制", "Could not read image or image too large"))
            return
        }
        val bytes = runCatching { java.util.Base64.getDecoder().decode(image.data) }.getOrNull()
        if (bytes == null || bytes.isEmpty()) {
            toast(Loc.t("图片读取失败或超过大小限制", "Could not read image or image too large"))
            return
        }
        val existing = current.sumOf {
            runCatching { java.util.Base64.getDecoder().decode(it.data).size }.getOrDefault(0)
        }
        if (existing + bytes.size > 2 * 1024 * 1024) {
            toast(Loc.t("图片总大小超过限制", "Images are too large in total"))
            return
        }
        state = state.copy(draftImages = state.draftImages + (key to (current + image)))
    }

    fun removeDraftImage(key: String, index: Int) {
        val current = state.draftImages[key].orEmpty()
        if (index !in current.indices) return
        val next = current.toMutableList().also { it.removeAt(index) }
        state = state.copy(
            draftImages = if (next.isEmpty()) state.draftImages - key else state.draftImages + (key to next),
        )
    }

    fun quoteMessage(message: MessageDto) {
        val key = ChatHelpers.currentChatKey(state)
        val route = state.routes[key] ?: return
        val members = ChatHelpers.membersOf(state, route.groupId)
        val sender = members.firstOrNull { it.id == message.senderId }
            ?: members.firstOrNull { it.name == message.sender || it.handle == message.sender }
        val author = when (message.kind) {
            "user" -> Loc.t("你", "You")
            "member" -> sender?.name ?: message.sender.ifEmpty { Loc.t("成员", "Member") }
            else -> message.sender
        }
        val preview = ChatFormat.quotePreview(message.text, message.images.isNotEmpty())
        state = state.copy(quotes = state.quotes + (key to QuoteTarget(message.id, author, preview)))
        if (message.kind == "member" && sender != null && sender.enabled && state.screen != Screen.DmChat) {
            val draft = state.drafts[key] ?: ""
            if (!MentionLogic.isMentioned(draft, sender, members)) {
                val next = MentionLogic.insert(draft, sender, members)
                state = state.copy(drafts = state.drafts + (key to next))
            }
        }
    }

    fun clearQuote() {
        val key = ChatHelpers.currentChatKey(state)
        if (key.isEmpty() || !state.quotes.containsKey(key)) return
        state = state.copy(quotes = state.quotes - key)
    }

    private fun startFilePreview(
        channelId: String,
        topicId: String,
        messageId: Long,
        path: String,
        line: Int,
        endLine: Int,
        back: Screen,
    ) {
        if (channelId.isEmpty() || messageId <= 0L || path.isBlank()) {
            toast(Loc.t("无法预览该文件", "Could not preview this file"))
            return
        }
        val safeBack = when (back) {
            Screen.Group, Screen.TopicChat, Screen.DmChat, Screen.Home -> back
            else -> Screen.Home
        }
        val preview = FilePreviewUi(
            loading = true,
            channelId = channelId,
            topicId = topicId,
            messageId = messageId,
            path = path,
            line = line.coerceAtLeast(0),
            endLine = endLine.coerceAtLeast(0),
            offset = 0,
            backScreen = safeBack,
        )
        state = state.copy(screen = Screen.FilePreview, preview = preview, highlightMessageId = 0L)
        loadFilePreview(preview, append = false)
    }

    fun openFilePreview(path: String, line: Int = 0, endLine: Int = 0, messageId: Long = 0L) {
        if (guardUnauthorized()) return
        if (messageId <= 0L) {
            toast(Loc.t("消息发送后可预览文件", "Preview is available after the message is sent"))
            return
        }
        val route = state.routes[ChatHelpers.currentChatKey(state)]
        if (route == null) {
            toast(Loc.t("无法预览该文件", "Could not preview this file"))
            return
        }
        startFilePreview(route.groupId, route.topicId, messageId, path, line, endLine, state.screen)
    }

    fun openPreviewRelative(rawPath: String, line: Int = 0, endLine: Int = 0) {
        if (guardUnauthorized()) return
        val current = state.preview
        if (state.screen != Screen.FilePreview || current.channelId.isEmpty()) {
            toast(Loc.t("无法预览该文件", "Could not preview this file"))
            return
        }
        val basePath = current.dto?.path?.takeIf { it.isNotBlank() } ?: current.path
        val resolved = LinkParser.resolveRelative(basePath, rawPath)
        startFilePreview(
            current.channelId,
            current.topicId,
            current.messageId,
            resolved,
            line,
            endLine,
            current.backScreen,
        )
    }

    fun retryFilePreview() {
        if (guardUnauthorized()) return
        val current = state.preview
        if (state.screen != Screen.FilePreview || current.channelId.isEmpty()) return
        if (current.artifactId > 0L) {
            workspaceActions.retryArtifactPreview()
            return
        }
        state = state.copy(preview = current.copy(loading = true, error = "", offset = 0))
        loadFilePreview(state.preview, append = false)
    }

    fun loadMoreFilePreview() {
        if (guardUnauthorized()) return
        val current = state.preview
        if (state.screen != Screen.FilePreview || current.loading || current.loadingMore || !current.hasMore) return
        if (current.artifactId > 0L) {
            workspaceActions.loadMoreArtifactPreview()
            return
        }
        val offset = current.nextOffset
        if (offset <= 0) return
        val next = current.copy(loadingMore = true, offset = offset)
        state = state.copy(preview = next)
        loadFilePreview(next, append = true)
    }

    private fun loadFilePreview(preview: FilePreviewUi, append: Boolean) {
        val gen = generation
        val seq = ++previewSeq
        viewModelScope.launch {
            try {
                val dto = repository.fetchFilePreview(
                    groupId = preview.channelId,
                    topicId = preview.topicId,
                    messageId = preview.messageId,
                    path = preview.path,
                    line = preview.line,
                    endLine = preview.endLine,
                    offset = preview.offset,
                )
                if (gen != generation || seq != previewSeq) return@launch
                val current = state.preview
                if (state.screen != Screen.FilePreview || current.path != preview.path ||
                    current.channelId != preview.channelId || current.messageId != preview.messageId
                ) {
                    return@launch
                }
                val content = if (append) {
                    val fresh = dto.text
                    when {
                        current.content.isEmpty() -> fresh
                        fresh.isEmpty() -> current.content
                        else -> current.content + "\n" + fresh
                    }
                } else {
                    dto.text
                }
                state = state.copy(
                    preview = current.copy(
                        loading = false,
                        loadingMore = false,
                        error = "",
                        dto = dto,
                        content = content,
                        startLine = if (append) current.startLine else dto.startLine.takeIf { it > 0 } ?: 1,
                        hasMore = dto.hasMore,
                        nextOffset = dto.nextOffset,
                    ),
                )
            } catch (failure: HttpFailure) {
                if (gen != generation || seq != previewSeq) return@launch
                if (failure.status == 401) {
                    handleUnauthorized(false)
                    return@launch
                }
                val message = if (failure.status == 404) {
                    Loc.t("文件不存在或不可访问", "File not found or not accessible")
                } else {
                    Loc.t("无法预览该文件", "Could not preview this file")
                }
                failFilePreview(preview, append, message)
            } catch (_: Exception) {
                if (gen != generation || seq != previewSeq) return@launch
                failFilePreview(preview, append, Loc.t("无法预览该文件", "Could not preview this file"))
            }
        }
    }

    private fun failFilePreview(preview: FilePreviewUi, append: Boolean, message: String) {
        val current = state.preview
        if (state.screen != Screen.FilePreview || current.path != preview.path ||
            current.channelId != preview.channelId || current.messageId != preview.messageId
        ) {
            return
        }
        if (append && current.dto != null) {
            state = state.copy(preview = current.copy(loading = false, loadingMore = false))
            toast(message)
            return
        }
        state = state.copy(preview = current.copy(loading = false, loadingMore = false, error = message))
    }

    fun jumpToMessage(id: Long) {
        if (id <= 0L) return
        val seq = state.highlightSeq + 1
        state = state.copy(highlightMessageId = id, highlightSeq = seq)
        highlightJob?.cancel()
        highlightJob = viewModelScope.launch {
            delay(2700L)
            if (state.highlightSeq == seq) clearHighlight()
        }
    }

    fun clearHighlight() {
        highlightJob?.cancel()
        highlightJob = null
        if (state.highlightMessageId != 0L) state = state.copy(highlightMessageId = 0L)
    }

    fun notify(text: String) {
        toast(text)
    }

    fun refreshAction() {
        if (guardUnauthorized()) return
        if (state.overlay != Overlay.None) state = state.copy(overlay = Overlay.None)
        refresh(manual = true)
    }

    fun retryConnection() {
        if (guardUnauthorized()) return
        if (ChatHelpers.showingMessages(state)) loadMessages(false, true) else refresh(manual = true)
    }

    fun goBack(): Boolean {
        val current = state
        if (current.unpairing || current.manualRelayBusy) return true
        if (runtimeActions.handleBack()) return true
        if (memberActions.handleBack()) return true
        if (deliveryActions.back()) return true
        if (knowledgeActions.back()) return true
        if (workspaceActions.handleBack()) return true
        if (quotaActions.handleBack()) return true
        if (current.overlay != Overlay.None) {
            state = current.copy(overlay = Overlay.None)
            return true
        }
        if (current.screen == Screen.Connect || current.screen == Screen.Home) return false
        if (!current.active) {
            if (isPairingAttemptScreen(current.screen) && resumeSavedPairing()) return true
            openScreen(Screen.Connect)
            return true
        }
        if (current.screen == Screen.TopicChat) {
            if (current.topicFromHome) openScreen(Screen.Home) else openGroupTopics(current.groupId)
            return true
        }
        if (current.screen == Screen.AppSettings) {
            state = current.copy(screen = Screen.Me, overlay = Overlay.None)
            return true
        }
        if (current.screen == Screen.ConnectionSettings || current.screen == Screen.AboutUpdate) {
            state = current.copy(screen = settingsParent, overlay = Overlay.None)
            return true
        }
        if (current.screen == Screen.ManualRelay) {
            val back = if (bridge != null) current.manualRelayReturn else Screen.Connect
            state = current.copy(screen = back, overlay = Overlay.None, manualRelayError = "")
            return true
        }
        if (current.screen == Screen.UpdateProxy) {
            state = current.copy(screen = current.updateProxyReturn, overlay = Overlay.None)
            return true
        }
        if (current.screen == Screen.NewTopic) {
            openGroupTopics(current.newTopicGroup)
            return true
        }
        if (current.screen == Screen.FilePreview) {
            val back = current.preview.backScreen
            previewSeq++
            state = current.copy(
                screen = if (back == Screen.Group || back == Screen.TopicChat || back == Screen.DmChat || back == Screen.WorkspaceOutputs) back else Screen.Home,
                preview = FilePreviewUi(),
                highlightMessageId = 0L,
            )
            return true
        }
        openScreen(Screen.Home)
        return true
    }

    private fun canPollListPage(): Boolean =
        state.overlay == Overlay.None &&
            state.screen != Screen.NewTopic &&
            state.screen != Screen.FilePreview &&
            state.screen != Screen.MemberEditor &&
            state.screen != Screen.GroupSettings &&
            state.screen != Screen.TopicSettings &&
            state.screen != Screen.MessageSearch &&
            state.screen !in setOf(Screen.Deliverables, Screen.DeliverableDetail, Screen.DeliverablePreview, Screen.GroupKnowledge) &&
            state.screen != Screen.WorkspaceOutputs &&
            state.screen != Screen.SnapshotDiff &&
            state.screen != Screen.Quota &&
            state.memberMgmt.sheet == MemberSheetState.None &&
            state.runtime.sheet == RuntimeSheet.None &&
            state.workspaceMgmt.sheet == WorkspaceSheetState.None &&
            state.quota.sheet == QuotaSheetState.None &&
            focusedInputs.isEmpty()

    private fun triggerImmediateSync(interruptStale: Boolean) {
        if (!state.active || state.unpairing || creating || opening) return
        val hasWork = BackgroundSyncPolicy.hasActiveWork(state)
        val minInterval = if (foreground && hasWork) {
            BackgroundSyncPolicy.FOREGROUND_ACTIVE_POLL_MS
        } else {
            BackgroundSyncPolicy.FOREGROUND_IDLE_POLL_MS
        }
        runtimeActions.poll(force = interruptStale, minIntervalMs = minInterval)
        if (ChatHelpers.showingMessages(state)) {
            loadMessages(older = false, force = false, interruptStale = interruptStale)
        } else if (canPollListPage()) {
            refresh(manual = false, interruptStale = interruptStale)
        }
    }

    private fun poll() {
        if (!state.active || state.unpairing || creating || opening) return
        recordActiveWorkIfNeeded()
        if (!foreground) {
            if (!shouldBackgroundSync()) {
                updateBackgroundKeepAlive()
                return
            }
            updateBackgroundKeepAlive()
        }
        if (foreground && now() < retryAt) return
        val hasWork = BackgroundSyncPolicy.hasActiveWork(state)
        val minInterval = if (foreground && hasWork) {
            BackgroundSyncPolicy.FOREGROUND_ACTIVE_POLL_MS
        } else {
            BackgroundSyncPolicy.FOREGROUND_IDLE_POLL_MS
        }
        runtimeActions.poll(force = false, minIntervalMs = minInterval)
        val showing = ChatHelpers.showingMessages(state)
        if (showing) {
            loadMessages()
        } else if (canPollListPage()) {
            val shouldRefresh = if (!foreground) {
                ++ticks % 2 == 0
            } else {
                state.variant == Variant.Offline || ++ticks % 6 == 0
            }
            if (shouldRefresh) refresh()
        }
    }

    val memberActions: MemberController by lazy { MemberController(this) }
    val workspaceActions: WorkspaceManageController by lazy { WorkspaceManageController(this) }
    val knowledgeActions: KnowledgeController by lazy { KnowledgeController(this) }
    val deliveryActions: DeliveryController by lazy { DeliveryController(this) }
    val quotaActions: QuotaController by lazy { QuotaController(this) }

    internal fun isForeground(): Boolean = foreground

    internal fun currentRuntimeGeneration(): Int = generation

    internal fun guardRuntimeUnauthorized(): Boolean = guardUnauthorized()

    internal fun onRuntimeUnauthorized() = handleUnauthorized(ChatHelpers.showingMessages(state))

    internal fun showRuntimeToast(text: String) = toast(text)

    internal fun updateRuntimeState(transform: (RuntimeUiState) -> RuntimeUiState) {
        state = state.copy(runtime = transform(state.runtime))
    }

    internal fun launchRuntime(block: suspend () -> Unit): Job =
        viewModelScope.launch { block() }

    internal suspend fun callRuntimeRaw(action: String, args: Map<String, Any?>): JValue =
        repository.callRaw(action, args)

    internal fun refreshRuntimeMessages() {
        if (ChatHelpers.showingMessages(state)) loadMessages(false, true)
    }

    internal fun latestMessageId(groupId: String, topicId: String): Long {
        var maxId = 0L
        for ((key, route) in state.routes) {
            if (route.groupId != groupId || route.topicId != topicId) continue
            val pageMax = state.pages[key]?.list?.maxOfOrNull { it.id } ?: 0L
            if (pageMax > maxId) maxId = pageMax
        }
        return maxId
    }

    internal fun currentMemberGeneration(): Int = generation

    internal fun guardMemberUnauthorized(): Boolean = guardUnauthorized()

    internal fun onMemberUnauthorized() = handleUnauthorized(ChatHelpers.showingMessages(state))

    internal fun showMemberToast(text: String) = toast(text)

    internal fun updateMemberState(transform: (ChatUiState) -> ChatUiState) {
        state = transform(state)
    }

    internal fun launchMember(block: suspend () -> Unit) {
        viewModelScope.launch { block() }
    }

    internal suspend fun callMemberRaw(action: String, args: Map<String, Any?>): JValue =
        repository.callRaw(action, args)

    internal fun refreshMemberInbox() = refresh(manual = true)

    internal fun installAndOpenDmLookup(lookup: DmLookup) {
        val group = lookup.group
        val peerDto = group.members.first()
        val key = ChatKeys.memberKey(group.id, peerDto)
        val existing = state.members[key]
        val peer = (existing ?: MemberView(
            key = key,
            profile = peerDto.profileId,
            group = group.id,
            id = peerDto.id,
            avatar = peerDto.avatar,
            agent = peerDto.agentKind,
            name = peerDto.name.ifEmpty { peerDto.handle },
            handle = peerDto.handle,
            host = peerDto.remote.ifEmpty { Loc.t("本机", "Local") },
            model = ChatFormat.modelDisplay(peerDto.model).ifEmpty { peerDto.agentKind.ifEmpty { "Agent" } },
            color = "c${1 + (state.members.size % 5)}",
            enabled = peerDto.enabled,
        )).copy(dmId = group.id)
        val members = state.members + (key to peer)
        var convs = state.convs
        if (convs.none { it.type == "dm" && it.ref == key }) {
            val fallback = ChatHelpers.firstTimestamp(lookup.topic.createdAt, group.createdAt, group.updatedAt)
            convs = listOf(
                Conversation(
                    type = "dm",
                    ref = key,
                    title = peer.name,
                    host = peer.host,
                    preview = peer.model,
                    timestamp = fallback,
                    time = ChatHelpers.stamp(fallback),
                    channelId = group.id,
                    status = "open",
                    hiddenInAll = group.hiddenInAll,
                ),
            ) + convs
        }
        state = state.copy(
            members = members,
            memberList = ChatHelpers.rebuildDirectory(members),
            routes = state.routes + ("dm:$key" to Route(group.id, lookup.topic.id)),
            convs = sortConvs(convs),
        )
        openDmChat(key)
    }

    private companion object {
        const val UPDATE_CHECK_INTERVAL_MS = 24L * 60L * 60L * 1000L
    }
}
