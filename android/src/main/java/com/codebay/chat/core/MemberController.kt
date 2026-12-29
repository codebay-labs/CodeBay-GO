package com.codebay.chat.core

import com.codebay.chat.HttpFailure
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope

class MemberController(private val vm: ChatViewModel) {
    private val repo = MemberRepository { action, args -> vm.callMemberRaw(action, args) }
    private var optionsSeq = 0

    private val mgmt: MemberManagementState get() = vm.state.memberMgmt

    private fun updateMgmt(transform: (MemberManagementState) -> MemberManagementState) {
        vm.updateMemberState { st -> st.copy(memberMgmt = transform(st.memberMgmt)) }
    }

    private fun errorMessage(err: Throwable, fallback: String): String = when (err) {
        is HttpFailure -> when (err.status) {
            400 -> Loc.t("请求参数无效或 @标识不可修改", "Invalid request or @handle is immutable")
            404 -> Loc.t("目标不存在或已被删除", "Target not found or deleted")
            413 -> Loc.t("内容超过 1MB 限制", "Payload exceeds 1MB limit")
            502, 503 -> Loc.t("电脑后台暂不可用，请重试", "Desktop service unavailable. Please retry.")
            504 -> Loc.t("操作超时，请重试", "Operation timed out. Please retry.")
            else -> fallback
        }
        is RouteWriteUncertainException -> Loc.t("网络中断，操作结果未知，请刷新确认", "Connection lost; outcome unknown. Refresh to verify.")
        else -> fallback
    }

    private fun handleFailure(gen: Int, err: Throwable, fallback: String, inlineEditor: Boolean = false) {
        if (gen != vm.currentMemberGeneration()) return
        if (err is HttpFailure && err.status == 401) {
            vm.onMemberUnauthorized()
            return
        }
        val msg = errorMessage(err, fallback)
        if (inlineEditor) {
            updateMgmt { m -> m.copy(busy = false, editor = m.editor?.copy(saving = false, error = msg)) }
        } else {
            updateMgmt { it.copy(busy = false, error = msg) }
            vm.showMemberToast(msg)
        }
    }

    fun ensureDirectoryLoaded(force: Boolean = false) {
        if (vm.guardMemberUnauthorized() || !vm.state.active) return
        if (!force && (mgmt.loaded || mgmt.loading)) return
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(loading = true, error = "") }
        vm.launchMember {
            try {
                val (profiles, members) = coroutineScope {
                    val p = async { repo.listProfiles() }
                    val m = async { repo.listMembers() }
                    p.await() to m.await()
                }
                if (gen != vm.currentMemberGeneration()) return@launchMember
                updateMgmt {
                    it.copy(
                        loaded = true,
                        loading = false,
                        error = "",
                        profiles = profiles,
                        members = members,
                    )
                }
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                } else {
                    updateMgmt {
                        it.copy(
                            loading = false,
                            error = errorMessage(err, Loc.t("加载成员与档案失败", "Failed to load members and profiles")),
                        )
                    }
                }
            }
        }
    }

    fun toggleStandaloneExpanded() {
        updateMgmt { it.copy(standaloneExpanded = !it.standaloneExpanded) }
    }

    fun toggleProfileSkills() {
        updateMgmt { it.copy(profileSkillsExpanded = !it.profileSkillsExpanded) }
    }

    fun openProfileDetail(profileId: String) {
        if (vm.guardMemberUnauthorized()) return
        updateMgmt {
            it.copy(
                selectedProfileId = profileId,
                profileSkillsExpanded = false,
                sheet = MemberSheetState.None,
            )
        }
        vm.updateMemberState { it.copy(screen = Screen.ProfileDetail, overlay = Overlay.None) }
        ensureDirectoryLoaded()
    }

    fun openCreateProfile() {
        if (vm.guardMemberUnauthorized()) return
        val returnScreen = if (vm.state.screen == Screen.MemberEditor) mgmt.editor?.returnScreen ?: Screen.Contacts else vm.state.screen
        val draft = MemberDraft(
            mode = MemberEditorMode.CreateProfile,
            returnScreen = returnScreen,
            agentKind = "claudeCode",
            kind = "exec",
            skillMode = "auto",
            enabled = true,
        )
        openEditor(draft)
    }

    fun openEditProfile(profile: ProfileDto, returnScreen: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized()) return
        val actualReturn = if (returnScreen == Screen.MemberEditor) mgmt.editor?.returnScreen ?: Screen.ProfileDetail else returnScreen
        openEditor(MemberDraft.fromProfile(profile, MemberEditorMode.EditProfile, actualReturn))
    }

    fun openAddMember(groupId: String, returnScreen: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized()) return
        val actualReturn = if (returnScreen == Screen.MemberEditor) mgmt.editor?.returnScreen ?: Screen.Group else returnScreen
        val draft = MemberDraft(
            mode = MemberEditorMode.AddMember,
            returnScreen = actualReturn,
            groupId = groupId,
            agentKind = "claudeCode",
            kind = "exec",
            skillMode = "auto",
            enabled = true,
        )
        openEditor(draft)
    }

    private fun fallbackWorkDir(remote: String): String {
        val host = remote.trim()
        mgmt.options?.workspaces?.firstOrNull { it.remote.trim() == host && it.path.isNotBlank() }?.let { return it.path }
        mgmt.members.firstOrNull { it.remote.trim() == host && it.workDir.isNotBlank() }?.let { return it.workDir }
        return ""
    }

    fun openAddMemberFromProfile(groupId: String, profile: ProfileDto, returnScreen: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized()) return
        val actualReturn = if (returnScreen == Screen.MemberEditor) mgmt.editor?.returnScreen ?: Screen.Group else returnScreen
        val draft = MemberDraft.addFromProfile(groupId, profile, fallbackWorkDir(profile.remote), actualReturn)
        openEditor(draft)
    }

    fun openReuseMember(targetGroupId: String, source: MemberDetailDto, returnScreen: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized()) return
        val actualReturn = if (returnScreen == Screen.MemberEditor) mgmt.editor?.returnScreen ?: Screen.Group else returnScreen
        openEditor(MemberDraft.reuseFromMember(targetGroupId, source, actualReturn))
    }

    fun openEditMember(member: MemberDetailDto, returnScreen: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized()) return
        val actualReturn = if (returnScreen == Screen.MemberEditor) mgmt.editor?.returnScreen ?: Screen.Group else returnScreen
        openEditor(MemberDraft.fromMember(member, actualReturn))
    }

    private fun openEditor(draft: MemberDraft) {
        updateMgmt { it.copy(editor = draft, sheet = MemberSheetState.None, error = "") }
        vm.updateMemberState { it.copy(screen = Screen.MemberEditor, overlay = Overlay.None) }
        ensureDirectoryLoaded()
        loadOptions(draft.remote, draft.agentKind, draft.workDir, draft.model, refresh = false)
    }

    fun closeEditor() {
        val back = mgmt.editor?.returnScreen ?: Screen.Contacts
        updateMgmt { it.copy(editor = null, sheet = MemberSheetState.None) }
        vm.updateMemberState { it.copy(screen = back, overlay = Overlay.None) }
    }

    fun updateDraft(transform: (MemberDraft) -> MemberDraft) {
        val prev = mgmt.editor ?: return
        val next = transform(prev).let { candidate ->
            // Immutable handle cannot be edited in place.
            candidate.copy(originalHandle = prev.originalHandle, dirty = true, error = "")
        }
        val recalculated = if (!next.mode.isProfileOnly && next.mode.isEditing && next.profileId.isNotEmpty()) {
            val prof = mgmt.profileById(next.profileId)
            if (prof != null) next.copy(overrides = SyncPreviewBuilder.computeOverrides(next, prof)) else next
        } else next
        updateMgmt { it.copy(editor = recalculated) }
        val envChanged = prev.remote.trim() != recalculated.remote.trim() ||
            prev.agentKind.trim() != recalculated.agentKind.trim() ||
            prev.workDir.trim() != recalculated.workDir.trim()
        if (envChanged) {
            loadOptions(recalculated.remote, recalculated.agentKind, recalculated.workDir, recalculated.model, refresh = false)
        }
    }

    fun setEditorTab(tab: MemberEditorTab) {
        val cur = mgmt.editor ?: return
        updateMgmt { it.copy(editor = cur.copy(tab = tab)) }
    }

    fun toggleEditorAdvanced() {
        val cur = mgmt.editor ?: return
        updateMgmt { it.copy(editor = cur.copy(advancedOpen = !cur.advancedOpen)) }
    }

    fun setAvatarLoading(loading: Boolean) {
        val cur = mgmt.editor ?: return
        updateMgmt { it.copy(editor = cur.copy(loadingAvatar = loading)) }
    }

    fun selectRoleKind(roleKey: String) {
        val cur = mgmt.editor ?: return
        val builtin = MemberConstants.builtinRoles.firstOrNull { it.key == roleKey }
        val opts = mgmt.options
        updateDraft { d ->
            var updated = d.copy(roleKind = roleKey, customRoleInput = "")
            if (builtin != null) {
                updated = updated.copy(kind = builtin.suggestedKind)
                if (!d.mode.isEditing && d.model.isBlank() && opts != null) {
                    val (mVal, tVal) = MemberConstants.matchDefaultForRole(roleKey, opts.models, opts.thoughts)
                    if (mVal.isNotEmpty()) {
                        updated = updated.copy(model = mVal)
                        if (d.thoughtLevel.isBlank() && tVal.isNotEmpty()) {
                            val perModelThoughts = opts.modelThoughts[mVal] ?: opts.thoughts
                            val (_, picked) = MemberConstants.matchDefaultForRole(roleKey, emptyList(), perModelThoughts)
                            updated = updated.copy(thoughtLevel = picked.ifEmpty { tVal })
                        }
                    }
                }
            }
            updated
        }
    }

    fun loadOptions(
        remote: String,
        agentKind: String,
        workDir: String,
        model: String = "",
        refresh: Boolean = false,
    ) {
        if (vm.guardMemberUnauthorized() || !vm.state.active) return
        val seq = ++optionsSeq
        val key = "${remote.trim()}|${agentKind.trim()}|${workDir.trim()}"
        val gen = vm.currentMemberGeneration()
        updateMgmt {
            it.copy(
                optionsKey = key,
                optionsLoading = !refresh,
                optionsRefreshing = refresh,
                optionsError = "",
            )
        }
        vm.launchMember {
            try {
                val res = repo.loadOptions(remote, agentKind, workDir, model, refresh)
                if (gen != vm.currentMemberGeneration() || seq != optionsSeq) return@launchMember
                val curEditor = mgmt.editor
                updateMgmt { it.copy(options = res, optionsLoading = false, optionsRefreshing = false, optionsError = res.refreshError) }
                if (refresh && res.refreshError.isNotEmpty()) {
                    vm.showMemberToast(res.refreshError)
                } else if (refresh && res.refreshed) {
                    vm.showMemberToast(Loc.t("已刷新模型与权限选项", "Refreshed model and permission options"))
                }
                if (curEditor != null && res.remote.isEmpty() && res.engines.any { it.installed }) {
                    val curInstalled = res.engines.any { it.kind == curEditor.agentKind && it.installed }
                    if (!curInstalled && !curEditor.mode.isEditing) {
                        val fallback = res.engines.first { it.installed }.kind
                        updateMgmt { st ->
                            st.copy(
                                editor = st.editor?.copy(
                                    agentKind = fallback,
                                    model = "",
                                    thoughtLevel = "",
                                    permissionMode = "",
                                ),
                            )
                        }
                    }
                }
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration() || seq != optionsSeq) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                } else {
                    updateMgmt {
                        it.copy(
                            optionsLoading = false,
                            optionsRefreshing = false,
                            optionsError = errorMessage(err, Loc.t("加载选项失败", "Failed to load options")),
                        )
                    }
                }
            }
        }
    }

    fun refreshOptions() {
        val d = mgmt.editor ?: return
        loadOptions(d.remote, d.agentKind, d.workDir, d.model, refresh = true)
    }

    fun resetEditor() {
        val d = mgmt.editor ?: return
        val restored = when (d.mode) {
            MemberEditorMode.EditProfile -> mgmt.profileById(d.profileId)?.let {
                MemberDraft.fromProfile(it, MemberEditorMode.EditProfile, d.returnScreen)
            }
            MemberEditorMode.EditMember -> mgmt.memberById(d.memberId, d.groupId)?.let {
                MemberDraft.fromMember(it, d.returnScreen)
            }
            MemberEditorMode.CreateProfile -> MemberDraft(
                mode = MemberEditorMode.CreateProfile,
                returnScreen = d.returnScreen,
            )
            MemberEditorMode.AddMember -> MemberDraft(
                mode = MemberEditorMode.AddMember,
                returnScreen = d.returnScreen,
                groupId = d.groupId,
            )
        } ?: return
        updateMgmt { it.copy(editor = restored) }
    }

    fun saveEditor() {
        val draft = mgmt.editor ?: return
        if (draft.saving || draft.loadingAvatar) return
        if (draft.mode.isProfileOnly) {
            if (draft.name.trim().isEmpty()) {
                updateMgmt { it.copy(editor = draft.copy(tab = MemberEditorTab.Identity, error = Loc.t("请填写机器人名称", "Bot name is required"))) }
                return
            }
        } else {
            if (draft.workDir.trim().isEmpty()) {
                updateMgmt { it.copy(editor = draft.copy(tab = MemberEditorTab.Environment, error = Loc.t("请填写项目目录", "Project directory is required"))) }
                return
            }
        }
        if (draft.agentKind.trim().isEmpty()) {
            updateMgmt { it.copy(editor = draft.copy(tab = MemberEditorTab.Environment, error = Loc.t("请选择执行引擎", "Select an agent engine"))) }
            return
        }
        val opts = mgmt.options
        val biliUnchanged = draft.originalBillionContext && draft.originalRemote.trim() == draft.remote.trim()
        if (draft.billionContext && !biliUnchanged && opts != null && opts.remote.trim() == draft.remote.trim() && !opts.bili.unknown && !opts.bili.effectiveReady) {
            updateMgmt {
                it.copy(
                    editor = draft.copy(
                        tab = MemberEditorTab.Environment,
                        error = Loc.t("请先在电脑机器设置中选择内置引擎或安装 billion-context", "Select built-in engine or install billion-context on desktop first"),
                    ),
                )
            }
            return
        }
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(editor = draft.copy(saving = true, error = "")) }
        vm.launchMember {
            try {
                when (draft.mode) {
                    MemberEditorMode.CreateProfile, MemberEditorMode.EditProfile -> {
                        val saved = repo.saveProfile(draft)
                        if (gen != vm.currentMemberGeneration()) return@launchMember
                        updateMgmt {
                            it.copy(
                                selectedProfileId = saved.id,
                                editor = null,
                                sheet = MemberSheetState.None,
                            )
                        }
                        vm.updateMemberState { it.copy(screen = draft.returnScreen, overlay = Overlay.None) }
                        vm.showMemberToast(
                            if (draft.mode == MemberEditorMode.CreateProfile) Loc.t("已创建档案「${saved.name}」", "Created profile \"${saved.name}\"")
                            else Loc.t("已保存档案「${saved.name}」", "Saved profile \"${saved.name}\""),
                        )
                    }
                    MemberEditorMode.AddMember -> {
                        val created = repo.addMember(draft)
                        if (gen != vm.currentMemberGeneration()) return@launchMember
                        updateMgmt { it.copy(editor = null, sheet = MemberSheetState.None) }
                        vm.updateMemberState { it.copy(screen = draft.returnScreen, overlay = Overlay.None) }
                        vm.showMemberToast(Loc.t("已添加成员 @${created.handle}", "Added @${created.handle}"))
                    }
                    MemberEditorMode.EditMember -> {
                        val res = repo.updateMember(draft)
                        if (gen != vm.currentMemberGeneration()) return@launchMember
                        updateMgmt { it.copy(editor = null, sheet = MemberSheetState.None) }
                        vm.updateMemberState { it.copy(screen = draft.returnScreen, overlay = Overlay.None) }
                        vm.showMemberToast(
                            if (res.endpointChanged) Loc.t("已保存，环境变更已重置会话", "Saved; session reset after environment change")
                            else Loc.t("已保存成员配置", "Saved member settings"),
                        )
                    }
                }
                ensureDirectoryLoaded(force = true)
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("保存失败，请重试", "Save failed. Please retry."), inlineEditor = true)
            }
        }
    }

    fun duplicateProfile(profileId: String, switchEditor: Boolean) {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(busy = true) }
        vm.launchMember {
            try {
                val suffix = Loc.t("（副本）", " (Copy)")
                val copy = repo.duplicateProfile(profileId, suffix)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                updateMgmt { st ->
                    val nextEditor = if (switchEditor && st.editor != null) {
                        MemberDraft.fromProfile(copy, MemberEditorMode.EditProfile, st.editor.returnScreen).copy(
                            reuseNotice = Loc.t(
                                "已切换到新档案副本「${copy.name}」，当前编辑不会影响原档案。",
                                "Switched to duplicated profile \"${copy.name}\"; edits will not affect the original.",
                            ),
                        )
                    } else st.editor
                    st.copy(
                        busy = false,
                        selectedProfileId = copy.id,
                        editor = nextEditor,
                        profiles = st.profiles + copy,
                    )
                }
                vm.showMemberToast(Loc.t("已复制为新档案「${copy.name}」并切换", "Duplicated to \"${copy.name}\""))
                ensureDirectoryLoaded(force = true)
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("复制档案失败", "Failed to duplicate profile"), inlineEditor = switchEditor)
            }
        }
    }

    fun joinProfileToGroup(profileId: String, targetGroupId: String) {
        val profile = mgmt.profileById(profileId) ?: return
        val workDir = profile.workDir.ifEmpty { fallbackWorkDir(profile.remote) }
        if (workDir.isEmpty()) {
            updateMgmt { it.copy(sheet = MemberSheetState.None) }
            openAddMemberFromProfile(targetGroupId, profile)
            vm.showMemberToast(Loc.t("请先填写项目目录", "Set a project directory first"))
            return
        }
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(busy = true, sheet = MemberSheetState.None) }
        vm.launchMember {
            try {
                val draft = MemberDraft.addFromProfile(targetGroupId, profile, workDir, vm.state.screen)
                val created = repo.addMember(draft)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                updateMgmt { it.copy(busy = false) }
                vm.showMemberToast(Loc.t("已加入群聊（@${created.handle}）", "Joined group (@${created.handle})"))
                ensureDirectoryLoaded(force = true)
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("加入群聊失败", "Failed to join group"))
            }
        }
    }

    fun copyMemberToGroup(source: MemberDetailDto, targetGroupId: String) {
        if (targetGroupId == source.groupId) {
            updateMgmt { it.copy(sheet = MemberSheetState.None) }
            openReuseMember(targetGroupId, source)
            return
        }
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(busy = true, sheet = MemberSheetState.None) }
        vm.launchMember {
            try {
                val created = repo.copyMember(source.groupId, source.id, targetGroupId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                updateMgmt { it.copy(busy = false) }
                vm.showMemberToast(Loc.t("已独立复制为 @${created.handle}", "Copied independently as @${created.handle}"))
                ensureDirectoryLoaded(force = true)
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("复制成员失败", "Failed to copy member"))
            }
        }
    }

    fun promoteMember(member: MemberDetailDto, fromEditor: Boolean = false) {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(busy = true, sheet = MemberSheetState.None) }
        vm.launchMember {
            try {
                val res = repo.promoteMember(member.groupId, member.id, member.label())
                if (gen != vm.currentMemberGeneration()) return@launchMember
                updateMgmt { st ->
                    val nextEditor = if (fromEditor && st.editor?.memberId == member.id) {
                        st.editor.copy(profileId = res.member.profileId, overrides = res.member.profileOverrides)
                    } else st.editor
                    st.copy(busy = false, editor = nextEditor)
                }
                vm.showMemberToast(Loc.t("已保存全局档案「${res.profile.name}」", "Saved global profile \"${res.profile.name}\""))
                ensureDirectoryLoaded(force = true)
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("存为全局档案失败", "Failed to save as profile"), inlineEditor = fromEditor)
            }
        }
    }

    fun toggleMemberEnabled(member: MemberDetailDto) {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val next = !member.enabled
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(busy = true, sheet = MemberSheetState.None) }
        vm.launchMember {
            try {
                repo.setMemberEnabled(member.groupId, member.id, next)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                updateMgmt { st ->
                    st.copy(
                        busy = false,
                        members = st.members.map { if (it.id == member.id) it.copy(enabled = next) else it },
                    )
                }
                vm.showMemberToast(if (next) Loc.t("已启用 ${member.label()}", "Enabled ${member.label()}") else Loc.t("已停用 ${member.label()}", "Disabled ${member.label()}"))
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("切换启用状态失败", "Failed to toggle enabled state"))
            }
        }
    }

    fun confirmResetMember(groupId: String, memberId: String, profileId: String, topicId: String = "") {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(busy = true, sheet = MemberSheetState.None) }
        vm.launchMember {
            try {
                if (profileId.isNotEmpty()) repo.resetProfileDm(profileId)
                else repo.resetMember(groupId, memberId, topicId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                updateMgmt { it.copy(busy = false) }
                vm.showMemberToast(Loc.t("已重置会话", "Session reset"))
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("重置会话失败", "Failed to reset session"))
            }
        }
    }

    fun deleteMember(groupId: String, memberId: String, fromEditor: Boolean = false) {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(busy = true, sheet = MemberSheetState.None) }
        vm.launchMember {
            try {
                repo.deleteMember(groupId, memberId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                val back = if (fromEditor) mgmt.editor?.returnScreen ?: Screen.Group else vm.state.screen
                updateMgmt {
                    it.copy(
                        busy = false,
                        editor = if (fromEditor) null else it.editor,
                        members = it.members.filterNot { m -> m.id == memberId },
                    )
                }
                if (fromEditor) vm.updateMemberState { it.copy(screen = back, overlay = Overlay.None) }
                vm.showMemberToast(Loc.t("已移除成员", "Member removed"))
                ensureDirectoryLoaded(force = true)
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("移除成员失败", "Failed to remove member"), inlineEditor = fromEditor)
            }
        }
    }

    fun deleteProfile(profileId: String, fromEditor: Boolean = false) {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(busy = true, sheet = MemberSheetState.None) }
        vm.launchMember {
            try {
                repo.deleteProfile(profileId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                updateMgmt {
                    it.copy(
                        busy = false,
                        editor = if (fromEditor) null else it.editor,
                        selectedProfileId = if (it.selectedProfileId == profileId) "" else it.selectedProfileId,
                        profiles = it.profiles.filterNot { p -> p.id == profileId },
                    )
                }
                vm.updateMemberState { it.copy(screen = Screen.Contacts, overlay = Overlay.None) }
                vm.showMemberToast(Loc.t("已删除档案（群内成员已保留独立副本）", "Profile deleted; group members kept independent copies"))
                ensureDirectoryLoaded(force = true)
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("删除档案失败", "Failed to delete profile"), inlineEditor = fromEditor)
            }
        }
    }

    fun unlinkAllProfileMembers(profileId: String) {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(busy = true, sheet = MemberSheetState.None) }
        vm.launchMember {
            try {
                val count = repo.unlinkProfile(profileId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                updateMgmt { it.copy(busy = false) }
                vm.showMemberToast(Loc.t("已解除 $count 个成员的档案关联", "Unlinked $count members"))
                ensureDirectoryLoaded(force = true)
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("解除关联失败", "Failed to unlink members"), inlineEditor = true)
            }
        }
    }

    fun requestSyncConfirm(action: SyncConfirmAction) {
        val draft = mgmt.editor ?: return
        val profile = mgmt.profileById(draft.profileId) ?: run {
            vm.showMemberToast(Loc.t("未找到关联的全局档案", "Linked global profile not found"))
            return
        }
        if (action == SyncConfirmAction.OverwriteLinked && draft.name.trim().isEmpty()) {
            updateMgmt { it.copy(editor = draft.copy(tab = MemberEditorTab.Identity, error = Loc.t("请填写机器人名称", "Bot name is required"))) }
            return
        }
        val preview = SyncPreviewBuilder.buildPreview(action, draft, profile, mgmt.members)
        updateMgmt { it.copy(sheet = MemberSheetState.SyncConfirm(preview)) }
    }

    fun confirmSync() {
        val sheet = mgmt.sheet as? MemberSheetState.SyncConfirm ?: return
        val draft = mgmt.editor ?: return
        val profile = mgmt.profileById(draft.profileId) ?: return
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(busy = true, sheet = MemberSheetState.None) }
        vm.launchMember {
            try {
                when (sheet.preview.action) {
                    SyncConfirmAction.OverwriteLinked -> {
                        val res = repo.syncProfile(draft)
                        if (gen != vm.currentMemberGeneration()) return@launchMember
                        updateMgmt { it.copy(busy = false) }
                        vm.showMemberToast(Loc.t("已覆盖 ${res.count} 个关联成员", "Overwrote ${res.count} linked members"))
                    }
                    SyncConfirmAction.PushProfile -> {
                        val mergedDraft = MemberDraft.fromProfile(profile, MemberEditorMode.EditProfile, draft.returnScreen).copy(
                            name = draft.name.trim().ifEmpty { profile.name },
                            avatar = draft.avatar,
                            agentKind = draft.agentKind,
                            model = draft.model,
                            thoughtLevel = draft.thoughtLevel,
                            permissionMode = draft.permissionMode,
                            kind = draft.kind,
                            roleKind = draft.roleKind,
                            remote = draft.remote,
                            workDir = draft.workDir,
                            role = draft.role,
                            persona = draft.persona,
                            skillMode = draft.skillMode,
                            skills = draft.skills,
                            autoApprove = draft.autoApprove,
                            compactPercent = draft.compactPercent,
                            billionContext = draft.billionContext,
                        )
                        val saved = repo.saveProfile(mergedDraft)
                        val memberResetDraft = draft.copy(
                            name = saved.name,
                            avatar = saved.avatar,
                            agentKind = saved.agentKind,
                            model = saved.model,
                            thoughtLevel = saved.thoughtLevel,
                            permissionMode = saved.permissionMode,
                            kind = saved.kind,
                            roleKind = saved.roleKind,
                            remote = saved.remote,
                            workDir = saved.workDir.ifEmpty { draft.workDir },
                            role = saved.role,
                            persona = saved.persona,
                            skillMode = saved.skillMode,
                            skills = saved.skills,
                            autoApprove = saved.autoApprove,
                            compactPercent = saved.compactPercent,
                            billionContext = saved.billionContext,
                            overrides = emptySet(),
                        )
                        val updated = repo.updateMember(memberResetDraft).member
                        if (gen != vm.currentMemberGeneration()) return@launchMember
                        updateMgmt {
                            it.copy(
                                busy = false,
                                editor = MemberDraft.fromMember(updated, draft.returnScreen),
                            )
                        }
                        vm.showMemberToast(Loc.t("已写回全局档案「${saved.name}」", "Saved to global profile \"${saved.name}\""))
                    }
                    SyncConfirmAction.FollowProfile -> {
                        val restored = draft.copy(
                            name = profile.name,
                            avatar = profile.avatar,
                            agentKind = profile.agentKind,
                            model = profile.model,
                            thoughtLevel = profile.thoughtLevel,
                            permissionMode = profile.permissionMode,
                            kind = profile.kind,
                            roleKind = profile.roleKind,
                            remote = profile.remote,
                            workDir = profile.workDir.ifEmpty { draft.workDir },
                            role = profile.role,
                            persona = profile.persona,
                            skillMode = profile.skillMode,
                            skills = profile.skills,
                            autoApprove = profile.autoApprove,
                            compactPercent = profile.compactPercent,
                            billionContext = profile.billionContext,
                            overrides = emptySet(),
                        )
                        val updated = repo.updateMember(restored).member
                        if (gen != vm.currentMemberGeneration()) return@launchMember
                        updateMgmt {
                            it.copy(
                                busy = false,
                                editor = MemberDraft.fromMember(updated, draft.returnScreen),
                            )
                        }
                        vm.showMemberToast(Loc.t("已恢复跟随全局档案", "Following global profile again"))
                    }
                }
                ensureDirectoryLoaded(force = true)
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("同步操作失败", "Sync failed"), inlineEditor = true)
            }
        }
    }

    fun openDmByProfile(profileId: String) {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        updateMgmt { it.copy(busy = true, sheet = MemberSheetState.None) }
        vm.launchMember {
            try {
                val lookup = repo.openDmByProfile(profileId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                updateMgmt { it.copy(busy = false) }
                vm.installAndOpenDmLookup(lookup)
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("无法开启私聊，请检查连接", "Cannot open chat. Check connection."))
            }
        }
    }

    fun openSheet(sheet: MemberSheetState) {
        if (vm.guardMemberUnauthorized()) return
        updateMgmt { it.copy(sheet = sheet) }
        if (sheet is MemberSheetState.PickProfileToAdd || sheet is MemberSheetState.PickMemberToReuse || sheet is MemberSheetState.JoinGroupPicker) {
            ensureDirectoryLoaded()
        }
    }

    fun closeSheet() {
        updateMgmt { it.copy(sheet = MemberSheetState.None) }
    }

    fun openGroup(groupId: String) {
        closeSheet()
        vm.openGroup(groupId)
    }

    fun handleBack(): Boolean {
        if (mgmt.sheet != MemberSheetState.None) {
            closeSheet()
            return true
        }
        if (vm.state.screen == Screen.MemberEditor) {
            closeEditor()
            return true
        }
        if (vm.state.screen == Screen.ProfileDetail) {
            vm.updateMemberState { it.copy(screen = Screen.Contacts, overlay = Overlay.None) }
            return true
        }
        return false
    }
}
