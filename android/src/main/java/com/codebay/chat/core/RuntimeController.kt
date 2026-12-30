package com.codebay.chat.core

import com.codebay.chat.HttpFailure
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.Job

/** Coordinates runtime snapshots, pending approvals/elicitations, queue and message actions. */
class RuntimeController(private val vm: ChatViewModel) {
    private val api = RuntimeApi { action, args -> vm.callRuntimeRaw(action, args) }
    private val inflightJobs = HashMap<String, Job>()
    private val inflightSeq = HashMap<String, Long>()
    private var reqSeq = 0L
    private var lastPollAt = 0L

    private val rt: RuntimeUiState get() = vm.state.runtime

    private fun update(transform: (RuntimeUiState) -> RuntimeUiState) {
        vm.updateRuntimeState(transform)
    }

    private fun errorMessage(err: Throwable, fallback: String): String = when (err) {
        is HttpFailure -> when (err.status) {
            400 -> Loc.t("操作无法完成，请刷新后重试", "Request rejected. Refresh and try again.")
            401 -> Loc.t("会话已失效，请重新扫码", "Session expired. Please scan again.")
            404 -> Loc.t("目标不存在或已被删除", "Target not found or deleted")
            413 -> Loc.t("内容超过 1MB 限制", "Payload exceeds 1MB limit")
            502, 503 -> Loc.t("电脑后台暂不可用，请重试", "Desktop service unavailable. Please retry.")
            504 -> Loc.t("操作超时，请重试", "Operation timed out. Please retry.")
            else -> fallback
        }
        is RouteWriteUncertainException -> Loc.t("网络中断，操作结果未知，请刷新确认", "Connection lost; outcome unknown. Refresh to verify.")
        else -> fallback
    }

    private fun handleFailure(gen: Int, err: Throwable, fallback: String, toast: Boolean = true) {
        if (gen != vm.currentRuntimeGeneration()) return
        if (err is HttpFailure && err.status == 401) {
            vm.onRuntimeUnauthorized()
            return
        }
        val msg = errorMessage(err, fallback)
        update { it.copy(busy = false) }
        if (toast) vm.showRuntimeToast(msg) else update { it.copy(error = msg) }
    }

    private data class Scope(val groupId: String, val topicId: String)

    private fun currentScope(): Scope? {
        val state = vm.state
        return when (state.screen) {
            Screen.Group -> {
                val gid = state.groupId
                if (gid.isEmpty()) null
                else Scope(gid, state.routes["group:$gid"]?.topicId.orEmpty())
            }
            Screen.TopicChat -> {
                val gid = state.groupId
                val tid = ChatHelpers.findTopic(state, state.topicId)?.first?.rawId.orEmpty()
                if (gid.isEmpty()) null else Scope(gid, tid)
            }
            Screen.DmChat -> {
                val key = ChatHelpers.memberKeyOf(state, state.dmKey)
                val gid = ChatHelpers.memberOf(state, key).dmId.orEmpty()
                val tid = state.routes["dm:$key"]?.topicId.orEmpty()
                if (gid.isEmpty()) null else Scope(gid, tid)
            }
            else -> null
        }
    }

    fun cancelInflight() {
        for (job in inflightJobs.values) {
            job.cancel()
        }
        inflightJobs.clear()
        inflightSeq.clear()
    }

    fun poll(force: Boolean = false, minIntervalMs: Long = 2500L) {
        val state = vm.state
        if (!state.active || state.unpairing) return
        val now = System.currentTimeMillis()
        if (!force) {
            if (inflightJobs.values.any { it.isActive }) return
            if (now - lastPollAt < minIntervalMs) return
        }
        lastPollAt = now
        val scope = currentScope()
        if (scope != null) {
            refresh(scope.groupId, silent = true, interruptStale = force)
            return
        }
        if (state.screen != Screen.Home && state.screen != Screen.Contacts) return
        refreshOverview(silent = true, interruptStale = force)
    }

    fun refreshOverview(silent: Boolean = true, interruptStale: Boolean = false) {
        if (vm.guardRuntimeUnauthorized()) return
        val key = "__overview__"
        val gen = vm.currentRuntimeGeneration()
        val existing = inflightJobs[key]
        if (existing?.isActive == true) {
            if (!interruptStale) return
            existing.cancel()
        }
        val seq = ++reqSeq
        inflightSeq[key] = seq
        if (!silent) update { it.copy(loading = true, error = "") }
        val job = vm.launchRuntime {
            try {
                val overview = api.snapshot()
                if (gen != vm.currentRuntimeGeneration() || inflightSeq[key] != seq) return@launchRuntime
                val state = vm.state
                val groupIds = LinkedHashSet<String>()
                for (group in state.groups) {
                    if (group.id.isNotEmpty()) groupIds.add(group.id)
                }
                for (conv in state.convs) {
                    if (conv.channelId.isNotEmpty()) groupIds.add(conv.channelId)
                }
                for (topic in overview.topics.values) {
                    if (topic.groupId.isNotEmpty()) groupIds.add(topic.groupId)
                }
                for (pending in overview.pending) {
                    if (pending.groupId.isNotEmpty()) groupIds.add(pending.groupId)
                }
                val next = LinkedHashMap<String, RuntimeSnapshotDto>(groupIds.size)
                for (gid in groupIds) {
                    val topics = overview.topics.filterValues { it.groupId == gid }
                    val pending = overview.pending.filter { it.groupId == gid }
                    val hosts = state.members.values
                        .filter { (it.group == gid || it.dmId == gid) && it.host.isNotEmpty() }
                        .map { it.host }
                        .toSet()
                    val remote = overview.remote.filter { hosts.contains(it.host) }
                    next[gid] = RuntimeSnapshotDto(
                        runningCount = overview.runningCount,
                        topics = topics,
                        remote = remote,
                        pending = pending,
                        updatedAt = overview.updatedAt,
                    )
                }
                update {
                    it.copy(
                        snapshots = next,
                        loading = false,
                        error = "",
                    )
                }
                vm.onRuntimeSnapshotUpdated()
            } catch (err: CancellationException) {
                throw err
            } catch (err: Exception) {
                if (gen != vm.currentRuntimeGeneration() || inflightSeq[key] != seq) return@launchRuntime
                if (err is HttpFailure && err.status == 401) {
                    vm.onRuntimeUnauthorized()
                    return@launchRuntime
                }
                if (err is HttpFailure && err.status == 400) {
                    val groups = vm.state.convs.map { it.channelId }.filter { it.isNotEmpty() }.distinct()
                    for (gid in groups) refresh(gid, silent = true)
                    return@launchRuntime
                }
                val msg = errorMessage(err, Loc.t("加载运行状态失败", "Failed to load runtime status"))
                if (!silent) {
                    update { it.copy(loading = false, error = msg) }
                    vm.showRuntimeToast(msg)
                } else if (vm.isForeground()) {
                    update { it.copy(loading = false, error = if (it.snapshots.isEmpty()) msg else it.error) }
                }
            } finally {
                if (inflightSeq[key] == seq) {
                    inflightJobs.remove(key)
                    inflightSeq.remove(key)
                }
            }
        }
        inflightJobs[key] = job
    }

    fun ensure(groupId: String, topicId: String = "") {
        if (groupId.isEmpty()) return
        val existing = rt.snapshots[groupId]
        if (existing == null) {
            refresh(groupId, silent = true)
        }
    }

    fun refresh(groupId: String, topicId: String = "", silent: Boolean = false, interruptStale: Boolean = false) {
        if (groupId.isEmpty() || vm.guardRuntimeUnauthorized()) return
        val key = "$groupId|$topicId"
        val gen = vm.currentRuntimeGeneration()
        val existing = inflightJobs[key]
        if (existing?.isActive == true) {
            if (!interruptStale) return
            existing.cancel()
        }
        val seq = ++reqSeq
        inflightSeq[key] = seq
        if (!silent) update { it.copy(loading = true, error = "") }
        val job = vm.launchRuntime {
            try {
                val snapshot = api.snapshot(groupId, topicId)
                if (gen != vm.currentRuntimeGeneration() || inflightSeq[key] != seq) return@launchRuntime
                update {
                    it.copy(
                        snapshots = it.snapshots + (groupId to snapshot),
                        loading = false,
                        error = "",
                    )
                }
                vm.onRuntimeSnapshotUpdated()
            } catch (err: CancellationException) {
                throw err
            } catch (err: Exception) {
                if (gen != vm.currentRuntimeGeneration() || inflightSeq[key] != seq) return@launchRuntime
                if (err is HttpFailure && err.status == 401) {
                    vm.onRuntimeUnauthorized()
                    return@launchRuntime
                }
                val msg = errorMessage(err, Loc.t("加载运行状态失败", "Failed to load runtime status"))
                if (!silent) {
                    update { it.copy(loading = false, error = msg) }
                    vm.showRuntimeToast(msg)
                } else if (vm.isForeground()) {
                    update { it.copy(loading = false, error = if (it.snapshots.isEmpty()) msg else it.error) }
                }
            } finally {
                if (inflightSeq[key] == seq) {
                    inflightJobs.remove(key)
                    inflightSeq.remove(key)
                }
            }
        }
        inflightJobs[key] = job
    }

    fun handleBack(): Boolean {
        val current = rt
        if (current.confirm != null) {
            update { it.copy(confirm = null) }
            return true
        }
        if (current.sheet != RuntimeSheet.None) {
            closeSheet()
            return true
        }
        return false
    }

    fun closeSheet() {
        update {
            it.copy(
                sheet = RuntimeSheet.None,
                sheetGroupId = "",
                sheetTopicId = "",
                sheetMemberId = "",
                editTargetId = 0L,
                editGroupId = "",
                editTopicId = "",
                editOriginal = "",
                editText = "",
                editHasImages = false,
                editConfirmedThrough = 0L,
                editError = "",
                elicitTarget = null,
                elicitValues = emptyMap(),
                elicitMulti = emptyMap(),
                elicitError = "",
                busy = false,
            )
        }
    }

    fun dismissConfirm() {
        if (rt.busy) return
        update { it.copy(confirm = null) }
    }

    fun openActions(groupId: String, topicId: String) {
        update {
            it.copy(
                sheet = RuntimeSheet.Actions,
                sheetGroupId = groupId,
                sheetTopicId = topicId,
                sheetMemberId = "",
                busy = false,
            )
        }
        refresh(groupId, silent = true)
    }

    fun openMemberActions(groupId: String, topicId: String, memberId: String) {
        if (groupId.isEmpty() || topicId.isEmpty() || memberId.isEmpty()) return
        update {
            it.copy(
                sheet = RuntimeSheet.Member,
                sheetGroupId = groupId,
                sheetTopicId = topicId,
                sheetMemberId = memberId,
                editTargetId = 0L,
                elicitTarget = null,
                busy = false,
            )
        }
        refresh(groupId, silent = true)
    }

    fun openQueue(groupId: String, topicId: String, memberId: String) {
        update {
            it.copy(
                sheet = RuntimeSheet.Queue,
                sheetGroupId = groupId,
                sheetTopicId = topicId,
                sheetMemberId = memberId,
                editTargetId = 0L,
                elicitTarget = null,
                busy = false,
            )
        }
        refresh(groupId, silent = true)
    }

    fun approve(pending: RuntimePendingDto, optionId: String) {
        if (vm.guardRuntimeUnauthorized() || rt.busy) return
        if (pending.groupId.isEmpty() || pending.topicId.isEmpty() || pending.memberId.isEmpty() || pending.requestId <= 0L || optionId.isEmpty()) return
        val gen = vm.currentRuntimeGeneration()
        update { it.copy(busy = true) }
        vm.launchRuntime {
            try {
                api.approve(pending.groupId, pending.topicId, pending.memberId, pending.requestId, optionId)
                if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                update { it.copy(busy = false) }
                vm.showRuntimeToast(Loc.t("已提交审批", "Approval submitted"))
                refresh(pending.groupId, silent = true)
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("提交审批失败", "Failed to submit approval"))
                if (gen == vm.currentRuntimeGeneration()) refresh(pending.groupId, silent = true)
            }
        }
    }

    fun openElicit(pending: RuntimePendingDto) {
        val values = LinkedHashMap<String, String>()
        if (pending.fields.isEmpty()) {
            values["answer"] = ""
        } else {
            for (field in pending.fields) values[field.name] = ""
        }
        update {
            it.copy(
                sheet = RuntimeSheet.Elicit,
                sheetGroupId = pending.groupId,
                sheetTopicId = pending.topicId,
                sheetMemberId = pending.memberId,
                elicitTarget = pending,
                elicitValues = values,
                elicitMulti = emptyMap(),
                elicitError = "",
                busy = false,
            )
        }
    }

    fun updateElicitValue(field: String, value: String) {
        if (value.codePointCount(0, value.length) > 8000) return
        update { it.copy(elicitValues = it.elicitValues + (field to value), elicitError = "") }
    }

    fun toggleElicitOption(field: String, option: String, multi: Boolean) {
        update { current ->
            if (!multi) {
                current.copy(elicitValues = current.elicitValues + (field to option), elicitError = "")
            } else {
                val selected = current.elicitMulti[field].orEmpty()
                val next = if (selected.contains(option)) selected - option else selected + option
                current.copy(elicitMulti = current.elicitMulti + (field to next), elicitError = "")
            }
        }
    }

    private fun buildElicitContent(pending: RuntimePendingDto): Pair<Map<String, Any?>?, String> {
        val content = LinkedHashMap<String, Any?>()
        val current = rt
        if (pending.fields.isEmpty()) {
            val answer = current.elicitValues["answer"].orEmpty().trim()
            if (answer.isEmpty()) {
                return null to Loc.t("请输入回答内容", "Enter your answer")
            }
            content["answer"] = answer
            return content to ""
        }
        for (field in pending.fields) {
            if (field.options.isNotEmpty()) {
                if (field.multi) {
                    val picked = current.elicitMulti[field.name].orEmpty()
                    if (field.required && picked.isEmpty()) {
                        return null to Loc.t("请选择「${field.title}」", "Select \"${field.title}\"")
                    }
                    if (picked.isNotEmpty()) {
                        val ordered = field.options.filter { picked.contains(it) }
                        content[field.name] = ordered.ifEmpty { picked.toList() }
                    }
                } else {
                    val value = current.elicitValues[field.name].orEmpty()
                    if (field.required && value.isBlank()) {
                        return null to Loc.t("请选择「${field.title}」", "Select \"${field.title}\"")
                    }
                    if (value.isNotEmpty()) {
                        content[field.name] = if (field.type == "boolean") value == "true" else value
                    }
                }
            } else {
                val value = current.elicitValues[field.name].orEmpty()
                if (field.required && value.isBlank()) {
                    return null to Loc.t("请填写「${field.title}」", "Fill in \"${field.title}\"")
                }
                if (value.isNotEmpty() || field.required) content[field.name] = value
            }
        }
        return content to ""
    }

    fun submitElicit() {
        if (vm.guardRuntimeUnauthorized() || rt.busy) return
        val pending = rt.elicitTarget ?: return
        val (content, error) = buildElicitContent(pending)
        if (content == null) {
            update { it.copy(elicitError = error) }
            return
        }
        elicit(pending, "accept", content, closeOnSuccess = true)
    }

    fun answerElicit(pending: RuntimePendingDto, action: String) {
        if (action != "decline" && action != "cancel") return
        if (vm.guardRuntimeUnauthorized() || rt.busy) return
        elicit(pending, action, emptyMap(), closeOnSuccess = rt.elicitTarget?.requestId == pending.requestId)
    }

    private fun elicit(
        pending: RuntimePendingDto,
        action: String,
        content: Map<String, Any?>,
        closeOnSuccess: Boolean,
    ) {
        val gen = vm.currentRuntimeGeneration()
        update { it.copy(busy = true, elicitError = "") }
        vm.launchRuntime {
            try {
                api.elicit(pending.groupId, pending.topicId, pending.memberId, pending.requestId, action, content)
                if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                update { current ->
                    if (closeOnSuccess) {
                        current.copy(
                            busy = false,
                            sheet = if (current.sheet == RuntimeSheet.Elicit) RuntimeSheet.None else current.sheet,
                            elicitTarget = null,
                            elicitValues = emptyMap(),
                            elicitMulti = emptyMap(),
                            elicitError = "",
                        )
                    } else {
                        current.copy(busy = false)
                    }
                }
                vm.showRuntimeToast(
                    when (action) {
                        "accept" -> Loc.t("已提交回答", "Response submitted")
                        "decline" -> Loc.t("已拒绝提问", "Question declined")
                        else -> Loc.t("已取消提问", "Question dismissed")
                    },
                )
                refresh(pending.groupId, silent = true)
            } catch (err: Exception) {
                if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                if (err is HttpFailure && err.status == 401) {
                    vm.onRuntimeUnauthorized()
                    return@launchRuntime
                }
                val msg = errorMessage(err, Loc.t("提交回答失败", "Failed to submit response"))
                if (closeOnSuccess && rt.sheet == RuntimeSheet.Elicit) {
                    update { it.copy(busy = false, elicitError = msg) }
                } else {
                    update { it.copy(busy = false) }
                    vm.showRuntimeToast(msg)
                }
                refresh(pending.groupId, silent = true)
            }
        }
    }

    fun pauseTopic(groupId: String, topicId: String, paused: Boolean) {
        if (vm.guardRuntimeUnauthorized() || rt.busy) return
        if (groupId.isEmpty() || topicId.isEmpty()) return
        val gen = vm.currentRuntimeGeneration()
        update { it.copy(busy = true) }
        vm.launchRuntime {
            try {
                api.pause(groupId, topicId, paused)
                if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                update { it.copy(busy = false) }
                vm.showRuntimeToast(
                    if (paused) Loc.t("已暂停自动接力", "Relay paused")
                    else Loc.t("已恢复自动接力", "Relay resumed"),
                )
                refresh(groupId, silent = true)
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("切换暂停状态失败", "Failed to change pause state"))
                if (gen == vm.currentRuntimeGeneration()) refresh(groupId, silent = true)
            }
        }
    }

    fun requestConfirm(confirm: RuntimeConfirm) {
        if (rt.busy) return
        update { it.copy(confirm = confirm) }
    }

    fun requestCancelTopic(groupId: String, topicId: String) {
        if (groupId.isEmpty() || topicId.isEmpty()) return
        requestConfirm(RuntimeConfirm(RuntimeConfirmKind.CancelTopic, groupId, topicId))
    }

    fun requestCancelMember(groupId: String, topicId: String, memberId: String) {
        if (groupId.isEmpty() || topicId.isEmpty() || memberId.isEmpty()) return
        requestConfirm(RuntimeConfirm(RuntimeConfirmKind.CancelMember, groupId, topicId, memberId = memberId))
    }

    fun requestResetMember(groupId: String, topicId: String, memberId: String) {
        if (groupId.isEmpty() || topicId.isEmpty() || memberId.isEmpty()) return
        requestConfirm(RuntimeConfirm(RuntimeConfirmKind.ResetMember, groupId, topicId, memberId = memberId))
    }

    fun requestClearQueue(groupId: String, topicId: String, memberId: String) {
        if (groupId.isEmpty() || topicId.isEmpty() || memberId.isEmpty()) return
        requestConfirm(RuntimeConfirm(RuntimeConfirmKind.ClearQueue, groupId, topicId, memberId = memberId))
    }

    fun requestDelete(groupId: String, topicId: String, messageId: Long) {
        if (groupId.isEmpty() || topicId.isEmpty() || messageId <= 0L) return
        requestConfirm(
            RuntimeConfirm(RuntimeConfirmKind.DeleteMessage, groupId, topicId, messageId = messageId),
        )
    }

    fun confirm() {
        val pending = rt.confirm ?: return
        if (vm.guardRuntimeUnauthorized() || rt.busy) return
        val gen = vm.currentRuntimeGeneration()
        update { it.copy(busy = true) }
        vm.launchRuntime {
            try {
                when (pending.kind) {
                    RuntimeConfirmKind.DeleteMessage -> {
                        api.delete(pending.groupId, pending.topicId, pending.messageId)
                        if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                        doneConfirm(gen)
                        vm.showRuntimeToast(Loc.t("已删除消息", "Message deleted"))
                        vm.refreshRuntimeMessages()
                    }
                    RuntimeConfirmKind.CancelTopic -> {
                        api.cancelTopic(pending.groupId, pending.topicId)
                        if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                        doneConfirm(gen)
                        vm.showRuntimeToast(Loc.t("已中断话题生成", "Topic generation stopped"))
                        vm.refreshRuntimeMessages()
                        refresh(pending.groupId, silent = true)
                    }
                    RuntimeConfirmKind.CancelMember -> {
                        api.cancelMember(pending.groupId, pending.topicId, pending.memberId)
                        if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                        doneConfirm(gen)
                        vm.showRuntimeToast(Loc.t("已中断成员生成", "Member generation stopped"))
                        vm.refreshRuntimeMessages()
                        refresh(pending.groupId, silent = true)
                    }
                    RuntimeConfirmKind.ResetMember -> {
                        api.resetMember(pending.groupId, pending.topicId, pending.memberId)
                        if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                        doneConfirm(gen)
                        vm.showRuntimeToast(Loc.t("已重置成员会话", "Member session reset"))
                        refresh(pending.groupId, silent = true)
                    }
                    RuntimeConfirmKind.ClearQueue -> {
                        api.queue(pending.groupId, pending.topicId, pending.memberId, "clear")
                        if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                        doneConfirm(gen)
                        vm.showRuntimeToast(Loc.t("已清空排队任务", "Queue cleared"))
                        refresh(pending.groupId, silent = true)
                    }
                }
            } catch (err: Exception) {
                if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                if (err is HttpFailure && err.status == 401) {
                    vm.onRuntimeUnauthorized()
                    return@launchRuntime
                }
                val fallback = when (pending.kind) {
                    RuntimeConfirmKind.DeleteMessage -> Loc.t("删除消息失败", "Failed to delete message")
                    RuntimeConfirmKind.CancelTopic -> Loc.t("中断话题失败", "Failed to stop topic")
                    RuntimeConfirmKind.CancelMember -> Loc.t("中断成员失败", "Failed to stop member")
                    RuntimeConfirmKind.ResetMember -> Loc.t("重置会话失败", "Failed to reset session")
                    RuntimeConfirmKind.ClearQueue -> Loc.t("清空队列失败", "Failed to clear queue")
                }
                update { it.copy(busy = false, confirm = null) }
                vm.showRuntimeToast(errorMessage(err, fallback))
                if (pending.kind != RuntimeConfirmKind.DeleteMessage) {
                    refresh(pending.groupId, silent = true)
                }
            }
        }
    }

    private fun doneConfirm(gen: Int) {
        if (gen != vm.currentRuntimeGeneration()) return
        update { it.copy(busy = false, confirm = null) }
    }

    fun queueOp(groupId: String, topicId: String, memberId: String, op: String, itemId: String = "") {
        if (vm.guardRuntimeUnauthorized() || rt.busy) return
        if (groupId.isEmpty() || topicId.isEmpty() || memberId.isEmpty()) return
        if ((op == "promote" || op == "remove") && itemId.isEmpty()) return
        if (op != "promote" && op != "remove") return
        val gen = vm.currentRuntimeGeneration()
        update { it.copy(busy = true) }
        vm.launchRuntime {
            try {
                api.queue(groupId, topicId, memberId, op, itemId)
                if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                update { it.copy(busy = false) }
                vm.showRuntimeToast(
                    if (op == "promote") Loc.t("已插队", "Moved to front")
                    else Loc.t("已移除排队任务", "Queued task removed"),
                )
                refresh(groupId, silent = true)
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("队列操作失败", "Queue operation failed"))
                if (gen == vm.currentRuntimeGeneration()) refresh(groupId, silent = true)
            }
        }
    }

    fun resend(groupId: String, topicId: String, messageId: Long) {
        if (vm.guardRuntimeUnauthorized() || rt.busy) return
        if (groupId.isEmpty() || topicId.isEmpty() || messageId <= 0L) return
        val gen = vm.currentRuntimeGeneration()
        update { it.copy(busy = true) }
        vm.launchRuntime {
            try {
                api.resend(groupId, topicId, messageId)
                if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                update { it.copy(busy = false) }
                vm.showRuntimeToast(Loc.t("已重新发送", "Message resent"))
                vm.refreshRuntimeMessages()
                refresh(groupId, silent = true)
            } catch (err: Exception) {
                handleFailure(gen, err, Loc.t("重发失败", "Failed to resend"))
                if (gen == vm.currentRuntimeGeneration()) refresh(groupId, silent = true)
            }
        }
    }

    fun openEdit(groupId: String, topicId: String, message: MessageDto) {
        if (groupId.isEmpty() || topicId.isEmpty() || message.id <= 0L || !message.editable) return
        update {
            it.copy(
                sheet = RuntimeSheet.Edit,
                sheetMemberId = "",
                editTargetId = message.id,
                editGroupId = groupId,
                editTopicId = topicId,
                editOriginal = message.text,
                editText = message.text,
                editHasImages = message.images.isNotEmpty(),
                editConfirmedThrough = vm.latestMessageId(groupId, topicId),
                editError = "",
                elicitTarget = null,
                busy = false,
            )
        }
    }

    fun updateEditText(text: String) {
        if (text.codePointCount(0, text.length) > 16000) return
        if ('\u0000' in text) return
        update { it.copy(editText = text, editError = "") }
    }

    fun submitEdit() {
        val current = rt
        if (vm.guardRuntimeUnauthorized() || current.busy) return
        if (current.editTargetId <= 0L || current.editGroupId.isEmpty() || current.editTopicId.isEmpty()) return
        val text = current.editText
        if (text.trim().isEmpty() && !current.editHasImages) {
            update { it.copy(editError = Loc.t("请输入消息内容", "Enter a message")) }
            return
        }
        if (text.toByteArray(Charsets.UTF_8).size > 16384) {
            update { it.copy(editError = Loc.t("消息内容过长", "Message is too long")) }
            return
        }
        val gen = vm.currentRuntimeGeneration()
        update { it.copy(busy = true, editError = "") }
        vm.launchRuntime {
            try {
                api.edit(
                    current.editGroupId,
                    current.editTopicId,
                    current.editTargetId,
                    current.editOriginal,
                    text,
                    confirmedThrough = current.editConfirmedThrough,
                )
                if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                update { it.copy(busy = false) }
                closeSheet()
                vm.showRuntimeToast(Loc.t("已编辑并重新运行", "Edited and rerun"))
                vm.refreshRuntimeMessages()
                refresh(current.editGroupId, silent = true)
            } catch (err: Exception) {
                if (gen != vm.currentRuntimeGeneration()) return@launchRuntime
                if (err is HttpFailure && err.status == 401) {
                    vm.onRuntimeUnauthorized()
                    return@launchRuntime
                }
                val msg = errorMessage(err, Loc.t("编辑重跑失败", "Failed to edit and rerun"))
                update { it.copy(busy = false, editError = msg) }
            }
        }
    }
}
