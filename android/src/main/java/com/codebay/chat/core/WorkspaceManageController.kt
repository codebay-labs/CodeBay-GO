package com.codebay.chat.core

import com.codebay.chat.HttpFailure

class WorkspaceManageController(private val vm: ChatViewModel) {
    private val repo = WorkspaceManageRepository { action, args -> vm.callMemberRaw(action, args) }
    private val memberRepo = MemberRepository { action, args -> vm.callMemberRaw(action, args) }
    private var searchSeq = 0
    private var artifactPreviewSeq = 0
    private var diffSeq = 0

    private val mgmt: WorkspaceManageState get() = vm.state.workspaceMgmt

    private fun update(transform: (WorkspaceManageState) -> WorkspaceManageState) {
        vm.updateMemberState { st -> st.copy(workspaceMgmt = transform(st.workspaceMgmt)) }
    }

    private fun errorMessage(err: Throwable, fallback: String): String = when (err) {
        is HttpFailure -> when (err.status) {
            400 -> Loc.t("请求参数无效或当前状态不支持该操作", "Invalid request or action unavailable")
            403 -> Loc.t("当前群聊已禁用该功能", "This feature is disabled in this group")
            404 -> Loc.t("目标不存在或已被删除", "Target not found or deleted")
            413 -> Loc.t("文件或内容超过大小限制", "Payload exceeds size limit")
            502, 503 -> Loc.t("电脑后台暂不可用，请重试", "Desktop service unavailable. Retry.")
            504 -> Loc.t("操作超时，请重试", "Operation timed out. Retry.")
            else -> fallback
        }
        is RouteWriteUncertainException -> Loc.t("网络中断，操作结果未知，请刷新确认", "Connection lost; outcome unknown. Refresh to verify.")
        else -> fallback
    }

    private fun fail(gen: Int, err: Throwable, fallback: String) {
        if (gen != vm.currentMemberGeneration()) return
        if (err is HttpFailure && err.status == 401) {
            vm.onMemberUnauthorized()
            return
        }
        val msg = errorMessage(err, fallback)
        update { it.copy(busy = false) }
        vm.showMemberToast(msg)
    }

    // ---------- Anchored search context ----------

    fun isAnchored(chatKey: String): Boolean = chatKey.isNotEmpty() && mgmt.anchoredChatKey == chatKey

    fun clearAnchor(chatKey: String? = null) {
        if (mgmt.anchoredChatKey.isEmpty()) return
        if (chatKey == null || mgmt.anchoredChatKey == chatKey) {
            update { it.copy(anchoredChatKey = "") }
        }
    }

    fun returnToLatestMessages() {
        val key = ChatHelpers.currentChatKey(vm.state)
        clearAnchor()
        vm.clearHighlight()
        if (key.isEmpty()) return
        vm.updateMemberState { st -> st.copy(pages = st.pages - key) }
        vm.loadMessages(older = false, force = true)
    }

    // ---------- Group management ----------

    fun openCreateGroup() {
        if (vm.guardMemberUnauthorized()) return
        val returnScreen = vm.state.screen
        val existingProjects = vm.state.memberMgmt.options?.workspaces?.map { it.name }?.filter { it.isNotBlank() }?.distinct().orEmpty()
        val firstProject = existingProjects.firstOrNull().orEmpty()
        val draft = GroupFormDraft(
            editing = false,
            returnScreen = returnScreen,
            projectKey = firstProject,
            maxAutoHops = WorkspaceConstants.DEFAULT_AUTO_HOPS,
            isolationMode = "auto",
            collabMode = "normal",
            projects = existingProjects,
        )
        update { it.copy(groupForm = draft, sheet = WorkspaceSheetState.None) }
        vm.updateMemberState { it.copy(screen = Screen.GroupSettings, overlay = Overlay.None) }
        if (existingProjects.isEmpty()) {
            val gen = vm.currentMemberGeneration()
            vm.launchMember {
                val loadedProjects = runCatching {
                    memberRepo.loadOptions().workspaces.map { it.name }.filter { it.isNotBlank() }.distinct()
                }.getOrDefault(emptyList())
                if (loadedProjects.isEmpty() || gen != vm.currentMemberGeneration()) return@launchMember
                update { st ->
                    val cur = st.groupForm ?: return@update st
                    if (cur.editing) return@update st
                    st.copy(
                        groupForm = cur.copy(
                            projects = loadedProjects,
                            projectKey = cur.projectKey.ifEmpty { loadedProjects.first() },
                        ),
                    )
                }
            }
        }
    }

    fun openEditGroup(groupId: String, returnScreen: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized() || groupId.isEmpty()) return
        val group = vm.state.groups.firstOrNull { it.id == groupId }
        val draft = GroupFormDraft(
            editing = true,
            groupId = groupId,
            returnScreen = if (returnScreen == Screen.GroupSettings) Screen.Group else returnScreen,
            name = group?.name.orEmpty(),
            avatar = group?.avatar.orEmpty(),
            pinned = group?.pinned ?: false,
            members = group?.members.orEmpty(),
            loading = true,
        )
        update { it.copy(groupForm = draft, sheet = WorkspaceSheetState.None) }
        vm.updateMemberState { it.copy(screen = Screen.GroupSettings, overlay = Overlay.None) }
        val gen = vm.currentMemberGeneration()
        vm.launchMember {
            try {
                val detail = repo.getGroupDetail(groupId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                update { st ->
                    val cur = st.groupForm ?: return@update st
                    if (cur.groupId != groupId) return@update st
                    st.copy(
                        groupForm = cur.copy(
                            name = detail.name,
                            projectKey = detail.projectKey,
                            avatar = detail.avatar,
                            pinned = detail.pinned,
                            leadMemberId = detail.leadMemberId,
                            maxAutoHops = detail.maxAutoHops.coerceIn(1, WorkspaceConstants.MAX_AUTO_HOPS),
                            isolationMode = detail.isolationMode,
                            collabMode = detail.collabMode,
                            instructions = detail.instructions,
                            members = detail.members,
                            projects = detail.projects,
                            loading = false,
                            error = "",
                        ),
                    )
                }
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                } else {
                    update { st ->
                        st.copy(groupForm = st.groupForm?.copy(loading = false, error = errorMessage(err, Loc.t("加载群设置失败", "Failed to load group settings"))))
                    }
                }
            }
        }
    }

    fun updateGroupForm(transform: (GroupFormDraft) -> GroupFormDraft) {
        update { st -> st.copy(groupForm = st.groupForm?.let(transform)) }
    }

    fun saveGroup() {
        val draft = mgmt.groupForm ?: return
        if (draft.saving) return
        val name = draft.name.trim()
        val projectKey = draft.projectKey.trim()
        if (name.isEmpty()) {
            updateGroupForm { it.copy(error = Loc.t("请输入群聊名称", "Enter a group name")) }
            return
        }
        if (projectKey.isEmpty()) {
            updateGroupForm { it.copy(error = Loc.t("请输入所属项目", "Enter a project name")) }
            return
        }
        val gen = vm.currentMemberGeneration()
        updateGroupForm { it.copy(saving = true, error = "") }
        vm.launchMember {
            try {
                val saved = if (draft.editing) repo.updateGroup(draft) else repo.createGroup(draft)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                update { it.copy(groupForm = null) }
                vm.showMemberToast(if (draft.editing) Loc.t("群设置已保存", "Group updated") else Loc.t("群聊已创建", "Group created"))
                if (draft.editing) {
                    vm.updateMemberState { st ->
                        st.copy(
                            screen = draft.returnScreen,
                            groups = st.groups.map { g -> if (g.id == saved.id) g.copy(name = saved.name, avatar = saved.avatar, pinned = saved.pinned) else g },
                            convs = sortConvs(st.convs.map { c -> if (c.type == "group" && c.channelId == saved.id) c.copy(title = saved.name, pinned = saved.pinned) else c }),
                        )
                    }
                } else {
                    vm.updateMemberState { st -> st.copy(screen = Screen.Home) }
                }
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                } else {
                    updateGroupForm { it.copy(saving = false, error = errorMessage(err, Loc.t("保存群聊失败", "Failed to save group"))) }
                }
            }
        }
    }

    fun togglePinGroup(groupId: String, currentPinned: Boolean) {
        if (vm.guardMemberUnauthorized() || groupId.isEmpty() || mgmt.busy) return
        val next = !currentPinned
        val gen = vm.currentMemberGeneration()
        update { it.copy(busy = true) }
        vm.updateMemberState { st ->
            st.copy(
                groups = st.groups.map { g -> if (g.id == groupId) g.copy(pinned = next) else g },
                convs = sortConvs(st.convs.map { c -> if (c.type != "topic" && c.channelId == groupId) c.copy(pinned = next) else c }),
            )
        }
        vm.launchMember {
            try {
                repo.setGroupPinned(groupId, next)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                update { it.copy(busy = false) }
                vm.showMemberToast(if (next) Loc.t("已置顶", "Pinned") else Loc.t("已取消置顶", "Unpinned"))
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration()) return@launchMember
                vm.updateMemberState { st ->
                    st.copy(
                        groups = st.groups.map { g -> if (g.id == groupId) g.copy(pinned = currentPinned) else g },
                        convs = sortConvs(st.convs.map { c -> if (c.type != "topic" && c.channelId == groupId) c.copy(pinned = currentPinned) else c }),
                    )
                }
                fail(gen, err, Loc.t("置顶操作失败", "Failed to update pin state"))
            }
        }
    }

    fun confirmDeleteGroup(groupId: String, name: String, isDm: Boolean = false) {
        if (vm.guardMemberUnauthorized() || groupId.isEmpty()) return
        vm.updateMemberState { it.copy(overlay = Overlay.None) }
        update { it.copy(sheet = WorkspaceSheetState.ConfirmDeleteGroup(groupId, name, isDm)) }
    }

    fun executeDeleteGroup(groupId: String, isDm: Boolean) {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        update { it.copy(busy = true, sheet = WorkspaceSheetState.None) }
        vm.launchMember {
            try {
                repo.deleteGroup(groupId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                update { it.copy(busy = false, groupForm = null, anchoredChatKey = "") }
                vm.updateMemberState { st ->
                    st.copy(
                        screen = Screen.Home,
                        overlay = Overlay.None,
                        groups = st.groups.filterNot { g -> g.id == groupId },
                        topics = st.topics - groupId,
                        convs = st.convs.filterNot { c -> c.channelId == groupId || c.groupId == groupId },
                    )
                }
                vm.showMemberToast(if (isDm) Loc.t("已删除私聊", "DM deleted") else Loc.t("已删除群聊", "Group deleted"))
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                fail(gen, err, if (isDm) Loc.t("删除私聊失败", "Failed to delete DM") else Loc.t("删除群聊失败", "Failed to delete group"))
            }
        }
    }

    // ---------- Topic creation & management ----------

    fun setNewTopicKind(kind: String) {
        update { it.copy(newTopicKind = WorkspaceConstants.normalizeTopicKind(kind)) }
    }

    fun setNewTopicDoneMeans(text: String) {
        val clipped = if (text.toByteArray(Charsets.UTF_8).size > WorkspaceConstants.MAX_DONE_MEANS_BYTES) {
            text.take(1000)
        } else text
        update { it.copy(newTopicDoneMeans = clipped) }
    }

    fun createTopic() {
        val title = vm.state.newTopicDraft.trim()
        val groupId = vm.state.newTopicGroup
        if (title.isEmpty() || groupId.isEmpty() || mgmt.busy) return
        if (title.toByteArray(Charsets.UTF_8).size > WorkspaceConstants.MAX_TITLE_BYTES) {
            vm.showMemberToast(Loc.t("标题过长，请缩短后重试", "Shorten the title and retry"))
            return
        }
        val kind = WorkspaceConstants.normalizeTopicKind(mgmt.newTopicKind)
        val doneMeans = mgmt.newTopicDoneMeans.trim()
        val gen = vm.currentMemberGeneration()
        update { it.copy(busy = true) }
        vm.launchMember {
            try {
                val item = repo.createTopicExtended(groupId, title, kind, doneMeans)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                val group = ChatHelpers.findGroup(vm.state, groupId) ?: throw ApiException("group")
                val ts = ChatHelpers.firstTimestamp(item.createdAt, item.updatedAt, System.currentTimeMillis())
                val topicKey = ChatKeys.topicKey(groupId, item.id)
                val topic = TopicView(
                    id = topicKey,
                    rawId = item.id,
                    groupId = groupId,
                    title = item.title.ifEmpty { title },
                    kind = item.kind,
                    status = item.status,
                    doneMeans = item.doneMeans.ifEmpty { doneMeans },
                    timestamp = ts,
                    createdAt = item.createdAt,
                    time = ChatHelpers.stamp(ts),
                )
                val topicList = sortTopics(listOf(topic) + (vm.state.topics[groupId] ?: emptyList()))
                val conv = Conversation(
                    type = "topic",
                    ref = topic.id,
                    title = topic.title,
                    preview = group.name,
                    groupId = groupId,
                    topicRaw = item.id,
                    doneMeans = topic.doneMeans,
                    timestamp = ts,
                    time = ChatHelpers.stamp(ts),
                    channelId = groupId,
                    status = item.status,
                    hiddenInAll = false,
                )
                update { it.copy(busy = false, newTopicDoneMeans = "") }
                vm.updateMemberState { st ->
                    st.copy(
                        topics = st.topics + (groupId to topicList),
                        convs = sortConvs(listOf(conv) + st.convs),
                        routes = st.routes + ("topic:${topic.id}" to Route(groupId, item.id)),
                    )
                }
                if (vm.state.screen == Screen.NewTopic && vm.state.newTopicGroup == groupId) {
                    vm.openTopicChat(topic.id)
                }
            } catch (err: Exception) {
                fail(gen, err, Loc.t("创建未确认，请刷新话题列表", "Creation unconfirmed. Refresh topics."))
            }
        }
    }

    fun openTopicSettings(groupId: String, topicId: String, returnScreen: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized() || groupId.isEmpty() || topicId.isEmpty()) return
        val local = vm.state.topics[groupId]?.firstOrNull { it.rawId == topicId || it.id == topicId }
        val rawId = local?.rawId ?: topicId
        val cachedVerify = mgmt.verifyOverrides[rawId]
        val draft = TopicFormDraft(
            groupId = groupId,
            topicId = rawId,
            returnScreen = if (returnScreen == Screen.TopicSettings) Screen.TopicChat else returnScreen,
            title = local?.title.orEmpty(),
            kind = local?.kind ?: "general",
            status = local?.status ?: "open",
            doneMeans = local?.doneMeans.orEmpty(),
            verify = cachedVerify ?: TopicVerifyDto(state = local?.verify.orEmpty()),
            loading = true,
        )
        update { it.copy(topicForm = draft, sheet = WorkspaceSheetState.None) }
        vm.updateMemberState { it.copy(screen = Screen.TopicSettings, overlay = Overlay.None) }
        val gen = vm.currentMemberGeneration()
        vm.launchMember {
            try {
                val detail = repo.getTopicDetail(groupId, rawId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                update { st ->
                    val cur = st.topicForm ?: return@update st
                    if (cur.topicId != rawId) return@update st
                    val override = st.verifyOverrides[rawId]
                    val mergedVerify = if (override != null && override.at >= detail.verify.at) override else detail.verify
                    st.copy(
                        topicForm = cur.copy(
                            title = detail.title,
                            kind = detail.kind,
                            status = detail.status,
                            isMain = detail.isMain,
                            doneMeans = detail.doneMeans,
                            readOnly = detail.readOnly,
                            verifyCommand = detail.verifyCommand,
                            verifyRemote = detail.verifyRemote,
                            verifyWorkDir = detail.verifyWorkDir,
                            canVerify = detail.canVerify,
                            verifyDisabledReason = detail.verifyDisabledReason,
                            verify = mergedVerify,
                            loading = false,
                            error = "",
                        ),
                    )
                }
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                } else {
                    updateTopicForm { it.copy(loading = false, error = errorMessage(err, Loc.t("加载话题设置失败", "Failed to load topic settings"))) }
                }
            }
        }
    }

    fun updateTopicForm(transform: (TopicFormDraft) -> TopicFormDraft) {
        update { st -> st.copy(topicForm = st.topicForm?.let(transform)) }
    }

    fun saveTopicSettings() {
        val draft = mgmt.topicForm ?: return
        if (draft.saving) return
        val title = draft.title.trim()
        if (title.isEmpty()) {
            updateTopicForm { it.copy(error = Loc.t("请输入话题标题", "Enter a topic title")) }
            return
        }
        val gen = vm.currentMemberGeneration()
        updateTopicForm { it.copy(saving = true, error = "") }
        vm.launchMember {
            try {
                val updated = repo.updateTopic(draft)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                update { it.copy(topicForm = null) }
                vm.updateMemberState { st ->
                    val list = st.topics[draft.groupId]?.map { t ->
                        if (t.rawId == updated.id) t.copy(title = updated.title, kind = updated.kind, doneMeans = updated.doneMeans, status = updated.status) else t
                    }
                    st.copy(
                        screen = draft.returnScreen,
                        topics = if (list != null) st.topics + (draft.groupId to list) else st.topics,
                        convs = st.convs.map { c ->
                            if (c.type == "topic" && c.topicRaw == updated.id) c.copy(title = updated.title, doneMeans = updated.doneMeans, status = updated.status) else c
                        },
                    )
                }
                vm.showMemberToast(Loc.t("话题设置已保存", "Topic updated"))
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration()) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                } else {
                    updateTopicForm { it.copy(saving = false, error = errorMessage(err, Loc.t("保存话题失败", "Failed to save topic"))) }
                }
            }
        }
    }

    fun runTopicVerify(groupId: String, topicId: String) {
        if (vm.guardMemberUnauthorized()) return
        val cur = mgmt.topicForm
        if (cur?.verifying == true) return
        val gen = vm.currentMemberGeneration()
        updateTopicForm { if (it.topicId == topicId) it.copy(verifying = true, error = "") else it }
        vm.launchMember {
            try {
                val result = repo.verifyTopic(groupId, topicId, 15)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                update { st ->
                    st.copy(
                        verifyOverrides = st.verifyOverrides + (topicId to result),
                        topicForm = st.topicForm?.let { tf ->
                            if (tf.topicId == topicId) tf.copy(verifying = false, verify = result) else tf
                        },
                    )
                }
                vm.updateMemberState { st ->
                    val list = st.topics[groupId]?.map { t ->
                        if (t.rawId == topicId) t.copy(verify = ChatKeys.verifyState(result.state)) else t
                    }
                    st.copy(
                        topics = if (list != null) st.topics + (groupId to list) else st.topics,
                        convs = st.convs.map { c ->
                            if (c.type == "topic" && c.topicRaw == topicId) c.copy(verify = ChatKeys.verifyState(result.state)) else c
                        },
                    )
                }
                val label = when (result.state) {
                    "pass" -> Loc.t("机器验收通过", "Verification passed")
                    "fail" -> Loc.t("机器验收未通过 (exit ${result.exitCode})", "Verification failed (exit ${result.exitCode})")
                    else -> Loc.t("验收超时或出错", "Verification error or timeout")
                }
                vm.showMemberToast(label)
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration()) return@launchMember
                updateTopicForm { if (it.topicId == topicId) it.copy(verifying = false, error = errorMessage(err, Loc.t("执行机器验收失败", "Verification failed"))) else it }
            }
        }
    }

    fun openClearTopic(groupId: String, topicId: String, title: String, isDm: Boolean = false) {
        if (vm.guardMemberUnauthorized() || groupId.isEmpty() || topicId.isEmpty()) return
        vm.updateMemberState { it.copy(overlay = Overlay.None) }
        update {
            it.copy(
                sheet = WorkspaceSheetState.ConfirmClearTopic(
                    groupId = groupId,
                    topicId = topicId,
                    title = title,
                    isDm = isDm,
                    backup = false,
                    archiveTitle = "",
                ),
            )
        }
    }

    fun updateClearSheet(transform: (WorkspaceSheetState.ConfirmClearTopic) -> WorkspaceSheetState.ConfirmClearTopic) {
        update { st ->
            val cur = st.sheet as? WorkspaceSheetState.ConfirmClearTopic ?: return@update st
            st.copy(sheet = transform(cur))
        }
    }

    fun executeClearTopic(sheet: WorkspaceSheetState.ConfirmClearTopic) {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        update { it.copy(busy = true, sheet = WorkspaceSheetState.None) }
        vm.launchMember {
            try {
                val res = repo.clearTopic(sheet.groupId, sheet.topicId, sheet.backup, sheet.archiveTitle)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                val chatKey = when {
                    sheet.isDm -> "dm:${ChatHelpers.memberKeyOf(vm.state, vm.state.dmKey)}"
                    else -> {
                        val tKey = ChatKeys.topicKey(sheet.groupId, sheet.topicId)
                        if (vm.state.routes.containsKey("topic:$tKey")) "topic:$tKey" else "group:${sheet.groupId}"
                    }
                }
                update { it.copy(busy = false, anchoredChatKey = if (it.anchoredChatKey == chatKey) "" else it.anchoredChatKey) }
                vm.updateMemberState { st ->
                    st.copy(pages = st.pages - chatKey, pendingMessages = st.pendingMessages - chatKey)
                }
                val toast = if (sheet.backup && res.archiveId.isNotEmpty()) {
                    Loc.t("已归档并清空消息", "Archived and cleared")
                } else {
                    Loc.t("已清空消息与会话", "Cleared messages and sessions")
                }
                vm.showMemberToast(toast)
                if (ChatHelpers.showingMessages(vm.state)) vm.loadMessages(older = false, force = true)
            } catch (err: Exception) {
                fail(gen, err, Loc.t("清空失败，请重试", "Failed to clear topic"))
            }
        }
    }

    fun confirmDeleteTopic(groupId: String, topicId: String, title: String) {
        if (vm.guardMemberUnauthorized() || groupId.isEmpty() || topicId.isEmpty()) return
        vm.updateMemberState { it.copy(overlay = Overlay.None) }
        update { it.copy(sheet = WorkspaceSheetState.ConfirmDeleteTopic(groupId, topicId, title)) }
    }

    fun executeDeleteTopic(groupId: String, topicId: String) {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        update { it.copy(busy = true, sheet = WorkspaceSheetState.None) }
        vm.launchMember {
            try {
                repo.deleteTopic(groupId, topicId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                val topicKey = ChatKeys.topicKey(groupId, topicId)
                update { it.copy(busy = false, topicForm = null, anchoredChatKey = if (it.anchoredChatKey == "topic:$topicKey") "" else it.anchoredChatKey) }
                vm.updateMemberState { st ->
                    st.copy(
                        topics = st.topics + (groupId to (st.topics[groupId].orEmpty().filterNot { t -> t.rawId == topicId })),
                        convs = st.convs.filterNot { c -> c.type == "topic" && c.topicRaw == topicId },
                        pages = st.pages - "topic:$topicKey",
                        routes = st.routes - "topic:$topicKey",
                        screen = if (st.screen == Screen.TopicChat || st.screen == Screen.TopicSettings) Screen.Group else st.screen,
                        groupId = groupId,
                        groupTab = GroupTab.Topics,
                    )
                }
                vm.showMemberToast(Loc.t("已删除话题", "Topic deleted"))
                vm.refreshMemberInbox()
            } catch (err: Exception) {
                fail(gen, err, Loc.t("删除话题失败", "Failed to delete topic"))
            }
        }
    }

    // ---------- DM management ----------

    fun confirmResetDm(dmKey: String) {
        if (vm.guardMemberUnauthorized()) return
        val resolved = ChatHelpers.memberKeyOf(vm.state, dmKey)
        val route = vm.state.routes["dm:$resolved"] ?: return
        val peer = ChatHelpers.memberOf(vm.state, resolved)
        vm.updateMemberState { it.copy(overlay = Overlay.None) }
        update { it.copy(sheet = WorkspaceSheetState.ConfirmResetDm(route.groupId, peer.id, route.topicId, peer.name)) }
    }

    fun executeResetDm(sheet: WorkspaceSheetState.ConfirmResetDm) {
        if (vm.guardMemberUnauthorized() || mgmt.busy) return
        val gen = vm.currentMemberGeneration()
        update { it.copy(busy = true, sheet = WorkspaceSheetState.None) }
        vm.launchMember {
            try {
                memberRepo.resetMember(sheet.groupId, sheet.memberId, sheet.topicId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                update { it.copy(busy = false) }
                vm.showMemberToast(Loc.t("私聊会话已重置", "DM session reset"))
            } catch (err: Exception) {
                fail(gen, err, Loc.t("重置会话失败", "Failed to reset session"))
            }
        }
    }

    fun editDmBotProfile(dmKey: String) {
        if (vm.guardMemberUnauthorized()) return
        val resolved = ChatHelpers.memberKeyOf(vm.state, dmKey)
        val peer = ChatHelpers.memberOf(vm.state, resolved)
        val route = vm.state.routes["dm:$resolved"]
        vm.updateMemberState { it.copy(overlay = Overlay.None) }
        val profile = vm.state.memberMgmt.profiles.firstOrNull { it.id == peer.profile && peer.profile.isNotEmpty() }
        if (profile != null) {
            vm.memberActions.openEditProfile(profile, returnScreen = Screen.DmChat)
            return
        }
        val member = vm.state.memberMgmt.members.firstOrNull {
            it.id == peer.id && (route == null || it.groupId == route.groupId)
        }
        if (member != null) {
            vm.memberActions.openEditMember(member, returnScreen = Screen.DmChat)
            return
        }
        val gen = vm.currentMemberGeneration()
        vm.launchMember {
            try {
                val profiles = memberRepo.listProfiles()
                val members = memberRepo.listMembers(route?.groupId.orEmpty())
                if (gen != vm.currentMemberGeneration()) return@launchMember
                val matchedProfile = profiles.firstOrNull { it.id == peer.profile && peer.profile.isNotEmpty() }
                if (matchedProfile != null) {
                    vm.memberActions.openEditProfile(matchedProfile, returnScreen = Screen.DmChat)
                    return@launchMember
                }
                val matchedMember = members.firstOrNull { it.id == peer.id }
                if (matchedMember != null) {
                    vm.memberActions.openEditMember(matchedMember, returnScreen = Screen.DmChat)
                } else {
                    vm.showMemberToast(Loc.t("未找到对应机器人档案", "Bot profile not found"))
                }
            } catch (err: Exception) {
                fail(gen, err, Loc.t("加载机器人档案失败", "Failed to load bot profile"))
            }
        }
    }

    // ---------- Message search & context jump ----------

    fun openSearch(groupId: String, topicId: String = "", returnScreen: Screen = vm.state.screen) {
        if (vm.guardMemberUnauthorized() || groupId.isEmpty()) return
        val search = MessageSearchState(
            groupId = groupId,
            topicId = topicId,
            scopeAllTopics = topicId.isEmpty(),
            returnScreen = if (returnScreen == Screen.MessageSearch) Screen.Group else returnScreen,
        )
        update { it.copy(search = search, sheet = WorkspaceSheetState.None) }
        vm.updateMemberState { it.copy(screen = Screen.MessageSearch, overlay = Overlay.None) }
    }

    fun setSearchQuery(query: String) {
        update { it.copy(search = it.search.copy(query = query, error = "")) }
    }

    fun setSearchScopeAll(allTopics: Boolean) {
        val cur = mgmt.search
        update { it.copy(search = it.search.copy(scopeAllTopics = allTopics)) }
        if (cur.submittedQuery.isNotEmpty()) submitSearch()
    }

    fun submitSearch() {
        val cur = mgmt.search
        val q = cur.query.trim()
        if (q.isEmpty() || cur.groupId.isEmpty()) return
        if (q.toByteArray(Charsets.UTF_8).size > WorkspaceConstants.MAX_QUERY_BYTES) {
            update { it.copy(search = it.search.copy(error = Loc.t("关键词过长", "Query is too long"))) }
            return
        }
        val scopeTopic = if (cur.scopeAllTopics) "" else cur.topicId
        val gen = vm.currentMemberGeneration()
        val seq = ++searchSeq
        update { it.copy(search = it.search.copy(searching = true, submittedQuery = q, error = "", disabled = false)) }
        vm.launchMember {
            try {
                val res = repo.search(cur.groupId, scopeTopic, q)
                if (gen != vm.currentMemberGeneration() || seq != searchSeq) return@launchMember
                update { it.copy(search = it.search.copy(searching = false, disabled = res.disabled, hits = res.hits, error = "")) }
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration() || seq != searchSeq) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                } else {
                    update { it.copy(search = it.search.copy(searching = false, error = errorMessage(err, Loc.t("搜索失败，请重试", "Search failed")))) }
                }
            }
        }
    }

    fun openSearchHit(hit: SearchHitDto) {
        if (vm.guardMemberUnauthorized()) return
        locateMessage(mgmt.search.groupId, hit)
    }

    fun locateMessage(groupId: String, hit: SearchHitDto) {
        if (vm.guardMemberUnauthorized() || groupId.isEmpty() || hit.topicId.isEmpty() || hit.messageId <= 0L) return
        val gen = vm.currentMemberGeneration()
        update { it.copy(busy = true) }
        vm.launchMember {
            try {
                val ctx = repo.messageContext(groupId, hit.topicId, hit.messageId)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                val group = vm.state.groups.firstOrNull { it.id == groupId }
                val isDm = group?.kind == "dm"
                val topicKey = ChatKeys.topicKey(groupId, hit.topicId)
                val targetKey: String
                val targetScreen: Screen
                when {
                    isDm -> {
                        val dmEntry = vm.state.routes.entries.firstOrNull { it.key.startsWith("dm:") && it.value.groupId == groupId }
                        val dmMemberKey = dmEntry?.key?.removePrefix("dm:") ?: vm.state.dmKey
                        targetKey = "dm:$dmMemberKey"
                        targetScreen = Screen.DmChat
                    }
                    vm.state.routes["group:$groupId"]?.topicId == hit.topicId -> {
                        targetKey = "group:$groupId"
                        targetScreen = Screen.Group
                    }
                    else -> {
                        targetKey = "topic:$topicKey"
                        targetScreen = Screen.TopicChat
                    }
                }
                val page = PageState(
                    loaded = true,
                    list = ctx.messages,
                    hasMore = ctx.hasMore,
                    busy = false,
                    again = false,
                )
                update { it.copy(busy = false, anchoredChatKey = if (ctx.hasNewer) targetKey else "") }
                vm.updateMemberState { st ->
                    val nextRoutes = if (targetScreen == Screen.TopicChat && !st.routes.containsKey(targetKey)) {
                        st.routes + (targetKey to Route(groupId, hit.topicId))
                    } else st.routes
                    st.copy(
                        groupId = groupId,
                        groupTab = if (targetScreen == Screen.Group) GroupTab.Messages else st.groupTab,
                        topicId = if (targetScreen == Screen.TopicChat) topicKey else st.topicId,
                        screen = targetScreen,
                        overlay = Overlay.None,
                        routes = nextRoutes,
                        pages = st.pages + (targetKey to page),
                    )
                }
                vm.jumpToMessage(hit.messageId)
                if (!ctx.targetFound) {
                    vm.showMemberToast(Loc.t("目标消息已被归档或删除", "Message archived or deleted"))
                }
            } catch (err: Exception) {
                fail(gen, err, Loc.t("定位消息失败，请重试", "Failed to load message context"))
            }
        }
    }

    // ---------- Shared outputs, upload & read-only diff ----------

    fun openWorkspaceOutputs(
        groupId: String,
        topicId: String,
        topicTitle: String,
        tab: WorkspaceOutputsTab = WorkspaceOutputsTab.Artifacts,
        returnScreen: Screen = vm.state.screen,
    ) {
        if (vm.guardMemberUnauthorized() || groupId.isEmpty() || topicId.isEmpty()) return
        val topicKey = ChatKeys.topicKey(groupId, topicId)
        update {
            it.copy(
                outputs = WorkspaceOutputsState(
                    groupId = groupId,
                    topicId = topicId,
                    topicKey = topicKey,
                    topicTitle = topicTitle,
                    returnScreen = if (returnScreen == Screen.WorkspaceOutputs || returnScreen == Screen.SnapshotDiff) Screen.TopicChat else returnScreen,
                    tab = tab,
                ),
                sheet = WorkspaceSheetState.None,
            )
        }
        vm.updateMemberState { it.copy(screen = Screen.WorkspaceOutputs, overlay = Overlay.None) }
        refreshOutputs(tab)
    }

    fun switchOutputsTab(tab: WorkspaceOutputsTab) {
        update { it.copy(outputs = it.outputs.copy(tab = tab, error = "")) }
        refreshOutputs(tab)
    }

    fun refreshOutputs(tab: WorkspaceOutputsTab = mgmt.outputs.tab) {
        val out = mgmt.outputs
        if (out.groupId.isEmpty() || out.topicId.isEmpty()) return
        val gen = vm.currentMemberGeneration()
        if (tab == WorkspaceOutputsTab.Artifacts) {
            update { it.copy(outputs = it.outputs.copy(loadingArtifacts = true, error = "")) }
            vm.launchMember {
                try {
                    val data = repo.artifacts(out.groupId, out.topicId)
                    if (gen != vm.currentMemberGeneration()) return@launchMember
                    update { it.copy(outputs = it.outputs.copy(loadingArtifacts = false, artifactsData = data, error = "")) }
                } catch (err: Exception) {
                    if (gen != vm.currentMemberGeneration()) return@launchMember
                    if (err is HttpFailure && err.status == 401) {
                        vm.onMemberUnauthorized()
                    } else {
                        update { it.copy(outputs = it.outputs.copy(loadingArtifacts = false, error = errorMessage(err, Loc.t("加载共享产物失败", "Failed to load artifacts")))) }
                    }
                }
            }
        } else {
            update { it.copy(outputs = it.outputs.copy(loadingSnapshots = true, error = "")) }
            vm.launchMember {
                try {
                    val list = repo.snapshots(out.groupId, out.topicId)
                    if (gen != vm.currentMemberGeneration()) return@launchMember
                    update { it.copy(outputs = it.outputs.copy(loadingSnapshots = false, snapshots = list, error = "")) }
                } catch (err: Exception) {
                    if (gen != vm.currentMemberGeneration()) return@launchMember
                    if (err is HttpFailure && err.status == 401) {
                        vm.onMemberUnauthorized()
                    } else {
                        update { it.copy(outputs = it.outputs.copy(loadingSnapshots = false, error = errorMessage(err, Loc.t("加载快照列表失败", "Failed to load snapshots")))) }
                    }
                }
            }
        }
    }

    fun openArtifactPreview(item: ArtifactItemDto) {
        if (vm.guardMemberUnauthorized()) return
        val out = mgmt.outputs
        if (out.groupId.isEmpty() || out.topicId.isEmpty()) return
        val preview = FilePreviewUi(
            loading = true,
            channelId = out.groupId,
            topicId = out.topicId,
            messageId = item.messageId,
            path = item.name,
            offset = 1,
            backScreen = Screen.WorkspaceOutputs,
            artifactId = item.id,
            artifactVersion = item.version,
        )
        vm.updateMemberState { it.copy(screen = Screen.FilePreview, preview = preview, highlightMessageId = 0L) }
        loadArtifactPreview(preview, append = false)
    }

    fun retryArtifactPreview() {
        val current = vm.state.preview
        if (current.artifactId <= 0L) return
        val next = current.copy(loading = true, error = "", offset = 1)
        vm.updateMemberState { it.copy(preview = next) }
        loadArtifactPreview(next, append = false)
    }

    fun loadMoreArtifactPreview() {
        val current = vm.state.preview
        if (current.artifactId <= 0L || current.loading || current.loadingMore || !current.hasMore || current.nextOffset <= 0) return
        val next = current.copy(loadingMore = true, offset = current.nextOffset)
        vm.updateMemberState { it.copy(preview = next) }
        loadArtifactPreview(next, append = true)
    }

    private fun loadArtifactPreview(preview: FilePreviewUi, append: Boolean) {
        val gen = vm.currentMemberGeneration()
        val seq = ++artifactPreviewSeq
        vm.launchMember {
            try {
                val dto = repo.readArtifact(
                    groupId = preview.channelId,
                    topicId = preview.topicId,
                    id = preview.artifactId,
                    version = preview.artifactVersion,
                    offset = preview.offset,
                )
                if (gen != vm.currentMemberGeneration() || seq != artifactPreviewSeq) return@launchMember
                val cur = vm.state.preview
                if (vm.state.screen != Screen.FilePreview || cur.artifactId != preview.artifactId) return@launchMember
                val content = if (append) {
                    when {
                        cur.content.isEmpty() -> dto.text
                        dto.text.isEmpty() -> cur.content
                        else -> cur.content + "\n" + dto.text
                    }
                } else dto.text
                vm.updateMemberState {
                    it.copy(
                        preview = cur.copy(
                            loading = false,
                            loadingMore = false,
                            error = "",
                            dto = dto,
                            content = content,
                            startLine = if (append) cur.startLine else dto.startLine.takeIf { l -> l > 0 } ?: 1,
                            hasMore = dto.hasMore,
                            nextOffset = dto.nextOffset,
                        ),
                    )
                }
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration() || seq != artifactPreviewSeq) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                    return@launchMember
                }
                val msg = errorMessage(err, Loc.t("无法预览该产物", "Could not preview artifact"))
                vm.updateMemberState { st ->
                    val cur = st.preview
                    if (st.screen != Screen.FilePreview || cur.artifactId != preview.artifactId) st
                    else if (append && cur.dto != null) st.copy(preview = cur.copy(loading = false, loadingMore = false))
                    else st.copy(preview = cur.copy(loading = false, loadingMore = false, error = msg))
                }
                if (append) vm.showMemberToast(msg)
            }
        }
    }

    fun uploadArtifactFile(rawName: String, data: ByteArray) {
        if (vm.guardMemberUnauthorized()) return
        val out = mgmt.outputs
        if (out.uploading || out.groupId.isEmpty() || out.topicId.isEmpty()) return
        if (data.isEmpty()) {
            vm.showMemberToast(Loc.t("文件为空，无法上传", "Cannot upload an empty file"))
            return
        }
        if (data.size > WorkspaceConstants.MAX_UPLOAD_BYTES) {
            vm.showMemberToast(Loc.t("文件超过 16 MiB 上限", "File exceeds 16 MiB limit"))
            return
        }
        val safeName = WorkspaceConstants.sanitizeUploadName(rawName)
        val gen = vm.currentMemberGeneration()
        update { it.copy(outputs = it.outputs.copy(uploading = true, error = "")) }
        vm.launchMember {
            try {
                repo.uploadArtifact(out.groupId, out.topicId, safeName, data)
                if (gen != vm.currentMemberGeneration()) return@launchMember
                update { it.copy(outputs = it.outputs.copy(uploading = false)) }
                vm.showMemberToast(Loc.t("已上传：$safeName", "Uploaded: $safeName"))
                refreshOutputs(WorkspaceOutputsTab.Artifacts)
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration()) return@launchMember
                update { it.copy(outputs = it.outputs.copy(uploading = false)) }
                fail(gen, err, Loc.t("上传文件失败", "Failed to upload file"))
            }
        }
    }

    fun openSnapshotDiff(item: SnapshotItemDto) {
        if (vm.guardMemberUnauthorized()) return
        val out = mgmt.outputs
        val next = SnapshotDiffState(
            groupId = out.groupId,
            topicId = out.topicId,
            messageId = item.messageId,
            memberName = item.memberName.ifEmpty { item.memberHandle },
            toCurrent = !item.hasAfter,
            loading = true,
        )
        update { it.copy(diff = next) }
        vm.updateMemberState { it.copy(screen = Screen.SnapshotDiff, overlay = Overlay.None) }
        loadSnapshotDiff(next)
    }

    fun toggleSnapshotDiffMode(toCurrent: Boolean) {
        val cur = mgmt.diff
        if (cur.toCurrent == toCurrent && cur.diff != null) return
        val next = cur.copy(toCurrent = toCurrent, loading = true, error = "")
        update { it.copy(diff = next) }
        loadSnapshotDiff(next)
    }

    fun toggleSnapshotDiffWrap() {
        update { it.copy(diff = it.diff.copy(wrap = !it.diff.wrap)) }
    }

    fun retrySnapshotDiff() {
        val next = mgmt.diff.copy(loading = true, error = "")
        update { it.copy(diff = next) }
        loadSnapshotDiff(next)
    }

    private fun loadSnapshotDiff(req: SnapshotDiffState) {
        val gen = vm.currentMemberGeneration()
        val seq = ++diffSeq
        vm.launchMember {
            try {
                val res = repo.snapshotDiff(req.groupId, req.topicId, req.messageId, req.toCurrent)
                if (gen != vm.currentMemberGeneration() || seq != diffSeq) return@launchMember
                update { it.copy(diff = it.diff.copy(loading = false, error = "", diff = res)) }
            } catch (err: Exception) {
                if (gen != vm.currentMemberGeneration() || seq != diffSeq) return@launchMember
                if (err is HttpFailure && err.status == 401) {
                    vm.onMemberUnauthorized()
                } else {
                    update { it.copy(diff = it.diff.copy(loading = false, error = errorMessage(err, Loc.t("加载 Diff 失败", "Failed to load diff")))) }
                }
            }
        }
    }

    // ---------- Back navigation ----------

    fun handleBack(): Boolean {
        if (mgmt.sheet != WorkspaceSheetState.None) {
            update { it.copy(sheet = WorkspaceSheetState.None) }
            return true
        }
        return when (vm.state.screen) {
            Screen.GroupSettings -> {
                val back = mgmt.groupForm?.returnScreen ?: Screen.Home
                update { it.copy(groupForm = null) }
                vm.updateMemberState { it.copy(screen = back, overlay = Overlay.None) }
                true
            }
            Screen.TopicSettings -> {
                val back = mgmt.topicForm?.returnScreen ?: Screen.TopicChat
                update { it.copy(topicForm = null) }
                vm.updateMemberState { it.copy(screen = back, overlay = Overlay.None) }
                true
            }
            Screen.MessageSearch -> {
                val back = mgmt.search.returnScreen
                vm.updateMemberState { it.copy(screen = back, overlay = Overlay.None) }
                true
            }
            Screen.SnapshotDiff -> {
                vm.updateMemberState { it.copy(screen = Screen.WorkspaceOutputs, overlay = Overlay.None) }
                true
            }
            Screen.WorkspaceOutputs -> {
                val back = mgmt.outputs.returnScreen
                vm.updateMemberState { it.copy(screen = back, overlay = Overlay.None) }
                true
            }
            else -> false
        }
    }
}
