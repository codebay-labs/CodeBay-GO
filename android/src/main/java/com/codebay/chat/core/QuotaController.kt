package com.codebay.chat.core

import com.codebay.chat.HttpFailure

/** Coordinates quota snapshots, host switching, refresh cooldowns, and custom sources CRUD. */
class QuotaController(
    private val vm: ChatViewModel,
    private val nowSeconds: () -> Long = { System.currentTimeMillis() / 1000L },
) {
    private val repo = QuotaRepository { action, args -> vm.callMemberRaw(action, args) }
    private var fetchSeq = 0
    private var testSeq = 0

    private val quota: QuotaUiState get() = vm.state.quota

    private fun update(transform: (QuotaUiState) -> QuotaUiState) {
        vm.updateMemberState { st -> st.copy(quota = transform(st.quota)) }
    }

    private fun errorMessage(err: Throwable, fallback: String): String = when (err) {
        is HttpFailure -> when (err.status) {
            400 -> Loc.t("请求参数无效，请检查输入后重试", "Invalid request. Check inputs and retry.")
            401 -> Loc.t("会话已失效，请重新扫码", "Session expired. Please scan again.")
            404 -> Loc.t("目标不存在或已被删除", "Target not found or deleted")
            413 -> Loc.t("响应或请求超过大小限制", "Payload exceeds size limit")
            502, 503 -> Loc.t("电脑后台暂不可用，请重试", "Desktop service unavailable. Retry.")
            504 -> Loc.t("查询超时，请重试", "Request timed out. Retry.")
            else -> fallback
        }
        is RouteWriteUncertainException -> Loc.t("网络中断，操作结果未知，请刷新确认", "Connection lost; outcome unknown. Refresh to verify.")
        else -> fallback
    }

    private fun handleFailure(gen: Int, err: Throwable, fallback: String, toast: Boolean) {
        if (gen != vm.currentMemberGeneration()) return
        if (err is HttpFailure && err.status == 401) {
            vm.onMemberUnauthorized()
            return
        }
        val msg = errorMessage(err, fallback)
        update { it.copy(loading = false, refreshing = false, busy = false, testing = false, error = msg) }
        if (toast) vm.showMemberToast(msg)
    }

    fun open(from: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized()) return
        val returnScreen = if (from == Screen.Quota) quota.returnScreen else from
        update { it.copy(returnScreen = returnScreen, error = "", sheet = QuotaSheetState.None) }
        vm.updateMemberState { it.copy(screen = Screen.Quota, overlay = Overlay.None) }
        loadHost(quota.selectedHost, forceInitialRefresh = true)
    }

    fun close() {
        val target = quota.returnScreen
        update { it.copy(sheet = QuotaSheetState.None, testing = false, testResult = null, testError = "") }
        vm.updateMemberState {
            it.copy(
                screen = if (target == Screen.Quota) Screen.Me else target,
                overlay = Overlay.None,
            )
        }
    }

    fun handleBack(): Boolean {
        if (quota.sheet != QuotaSheetState.None) {
            closeSheet()
            return true
        }
        if (vm.state.screen == Screen.Quota) {
            close()
            return true
        }
        return false
    }

    fun reset() {
        fetchSeq++
        testSeq++
        update { QuotaUiState() }
    }

    fun selectHost(host: String) {
        if (host == quota.selectedHost && quota.snapshot?.host == host) return
        update { it.copy(selectedHost = host, error = "", cooldownUntilSec = 0L) }
        loadHost(host, forceInitialRefresh = true)
    }

    private fun loadHost(host: String, forceInitialRefresh: Boolean) {
        val gen = vm.currentMemberGeneration()
        val seq = ++fetchSeq
        update { it.copy(loading = it.snapshot == null || it.snapshot.host != host, error = "") }
        vm.launchMember {
            try {
                val cached = repo.fetchQuota(host = host, force = false, cachedOnly = true)
                if (gen != vm.currentMemberGeneration() || seq != fetchSeq) return@launchMember
                applySnapshot(cached, clearLoading = true)
                if (forceInitialRefresh && !cached.fresh && cached.cooldownSeconds <= 0) {
                    refreshInternal(host = host, force = false, expectedSeq = seq, expectedGen = gen)
                }
            } catch (err: Throwable) {
                if (gen != vm.currentMemberGeneration() || seq != fetchSeq) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                    return@launchMember
                }
                if (forceInitialRefresh) {
                    refreshInternal(host = host, force = false, expectedSeq = seq, expectedGen = gen)
                } else {
                    handleFailure(gen, err, Loc.t("读取额度失败", "Failed to load quota"), toast = false)
                }
            }
        }
    }

    fun refresh(force: Boolean = true) {
        val now = nowSeconds()
        if (force && quota.cooldownUntilSec > now) {
            val left = (quota.cooldownUntilSec - now).toInt()
            vm.showMemberToast(Loc.t("刷新过快，请 ${left} 秒后重试", "Too fast. Try again in ${left}s."))
            return
        }
        val gen = vm.currentMemberGeneration()
        val seq = ++fetchSeq
        val host = quota.selectedHost
        vm.launchMember {
            refreshInternal(host = host, force = force, expectedSeq = seq, expectedGen = gen)
        }
    }

    private suspend fun refreshInternal(host: String, force: Boolean, expectedSeq: Int, expectedGen: Int) {
        update { it.copy(refreshing = true, error = "") }
        try {
            val snap = repo.fetchQuota(host = host, force = force, cachedOnly = false)
            if (expectedGen != vm.currentMemberGeneration() || expectedSeq != fetchSeq) return
            applySnapshot(snap, clearLoading = true)
            if (snap.fetchError.isNotEmpty() && force) {
                vm.showMemberToast(Loc.t("已回退至缓存：${snap.fetchError}", "Showing cached data: ${snap.fetchError}"))
            }
        } catch (err: Throwable) {
            if (expectedGen != vm.currentMemberGeneration() || expectedSeq != fetchSeq) return
            handleFailure(expectedGen, err, Loc.t("刷新额度失败，请稍后重试", "Failed to refresh quota"), toast = force)
        }
    }

    private fun applySnapshot(snap: QuotaSnapshotDto, clearLoading: Boolean) {
        val now = nowSeconds()
        val cooldownUntil = if (snap.cooldownSeconds > 0) now + snap.cooldownSeconds.toLong() else 0L
        val hosts = if (snap.hosts.isNotEmpty()) snap.hosts else listOf("")
        update { st ->
            st.copy(
                hosts = hosts,
                selectedHost = if (hosts.contains(st.selectedHost)) st.selectedHost else snap.host,
                snapshot = snap,
                loading = if (clearLoading) false else st.loading,
                refreshing = false,
                error = "",
                cooldownUntilSec = maxOf(st.cooldownUntilSec, cooldownUntil).let { if (it > now) it else 0L },
            )
        }
    }

    fun toggleProviderExpanded(providerId: String) {
        update { st ->
            val next = if (providerId in st.expandedProviders) {
                st.expandedProviders - providerId
            } else {
                st.expandedProviders + providerId
            }
            st.copy(expandedProviders = next)
        }
    }

    fun selectTokenPeriod(providerId: String, period: String) {
        update { st ->
            st.copy(tokenPeriods = st.tokenPeriods + (providerId to period))
        }
    }

    // ---------- Custom sources CRUD ----------

    fun openAddSource() {
        val defaultHost = quota.selectedHost
        testSeq++
        update {
            it.copy(
                sheet = QuotaSheetState.EditSource(QuotaSourceDraft(remoteHost = defaultHost)),
                testing = false,
                testResult = null,
                testError = "",
            )
        }
    }

    fun openEditSource(source: QuotaSourceDto) {
        testSeq++
        update {
            it.copy(
                sheet = QuotaSheetState.EditSource(QuotaHelpers.sourceToDraft(source)),
                testing = false,
                testResult = null,
                testError = "",
            )
        }
    }

    fun updateDraft(transform: (QuotaSourceDraft) -> QuotaSourceDraft) {
        update { st ->
            val sheet = st.sheet as? QuotaSheetState.EditSource ?: return@update st
            st.copy(sheet = sheet.copy(draft = transform(sheet.draft)), testError = "")
        }
    }

    fun testDraft() {
        val sheet = quota.sheet as? QuotaSheetState.EditSource ?: return
        val draft = sheet.draft
        val invalid = QuotaHelpers.validateSourceDraft(draft)
        if (invalid.isNotEmpty()) {
            update { it.copy(testError = invalid, testResult = null) }
            return
        }
        val gen = vm.currentMemberGeneration()
        val seq = ++testSeq
        update { it.copy(testing = true, testError = "", testResult = null) }
        vm.launchMember {
            try {
                val snap = repo.testSource(draft)
                if (gen != vm.currentMemberGeneration() || seq != testSeq) return@launchMember
                update { it.copy(testing = false, testResult = snap, testError = if (snap.status == QuotaConstants.STATUS_ERROR) snap.error else "") }
            } catch (err: Throwable) {
                if (gen != vm.currentMemberGeneration() || seq != testSeq) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                    return@launchMember
                }
                update { it.copy(testing = false, testError = errorMessage(err, Loc.t("测试连接失败", "Connection test failed"))) }
            }
        }
    }

    fun saveDraft() {
        val sheet = quota.sheet as? QuotaSheetState.EditSource ?: return
        val draft = sheet.draft
        val invalid = QuotaHelpers.validateSourceDraft(draft)
        if (invalid.isNotEmpty()) {
            update { it.copy(testError = invalid) }
            return
        }
        val gen = vm.currentMemberGeneration()
        update { it.copy(busy = true, testError = "") }
        vm.launchMember {
            try {
                repo.saveSource(draft)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                testSeq++
                update { it.copy(busy = false, sheet = QuotaSheetState.None, testResult = null, testError = "", cooldownUntilSec = 0L) }
                vm.showMemberToast(Loc.t("来源已保存", "Source saved"))
                refresh(force = true)
            } catch (err: Throwable) {
                if (gen != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                    return@launchMember
                }
                update { it.copy(busy = false, testError = errorMessage(err, Loc.t("保存失败，请重试", "Failed to save source"))) }
            }
        }
    }

    fun askDeleteSource(source: QuotaSourceDto) {
        testSeq++
        update { it.copy(sheet = QuotaSheetState.ConfirmDelete(source), testing = false, testResult = null, testError = "") }
    }

    fun confirmDeleteSource() {
        val sheet = quota.sheet as? QuotaSheetState.ConfirmDelete ?: return
        val gen = vm.currentMemberGeneration()
        update { it.copy(busy = true) }
        vm.launchMember {
            try {
                repo.deleteSource(sheet.source.id)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                update { st ->
                    val nextSources = st.snapshot?.sources?.filterNot { it.id == sheet.source.id }.orEmpty()
                    val nextProviders = st.snapshot?.providers?.filterNot { it.customId == sheet.source.id }.orEmpty()
                    val peak = QuotaHelpers.quotaPeak(nextProviders)
                    st.copy(
                        busy = false,
                        sheet = QuotaSheetState.None,
                        snapshot = st.snapshot?.copy(
                            sources = nextSources,
                            providers = nextProviders,
                            peakPercent = peak.first,
                            peakKnown = peak.second,
                        ),
                    )
                }
                vm.showMemberToast(Loc.t("来源已删除", "Source deleted"))
            } catch (err: Throwable) {
                handleFailure(gen, err, Loc.t("删除失败，请重试", "Failed to delete source"), toast = true)
            }
        }
    }

    fun closeSheet() {
        if (quota.busy) return
        testSeq++
        update { it.copy(sheet = QuotaSheetState.None, testing = false, testResult = null, testError = "") }
    }
}
