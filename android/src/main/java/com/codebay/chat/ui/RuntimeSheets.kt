package com.codebay.chat.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.verticalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Loc
import com.codebay.chat.core.MemberConstants
import com.codebay.chat.core.MemberView
import com.codebay.chat.core.Route
import com.codebay.chat.core.RuntimeConfirm
import com.codebay.chat.core.RuntimeConfirmKind
import com.codebay.chat.core.RuntimeElicitFieldDto
import com.codebay.chat.core.RuntimeHelpers
import com.codebay.chat.core.RuntimePendingDto
import com.codebay.chat.core.RuntimeSheet
import com.codebay.chat.core.RuntimeTopicSummary

@Composable
private fun RuntimeIconButton(
    icon: String,
    testTag: String,
    tint: Color,
    enabled: Boolean = true,
    onClick: () -> Unit,
) {
    Box(
        modifier = Modifier
            .size(32.dp)
            .clip(CircleShape)
            .alpha(if (enabled) 1f else 0.4f)
            .tap(enabled = enabled, onClick = onClick)
            .testTag(testTag),
        contentAlignment = Alignment.Center,
    ) {
        UiIcon(icon, 16.dp, tint)
    }
}

@Composable
private fun RuntimePillButton(
    text: String,
    testTag: String,
    icon: String? = null,
    danger: Boolean = false,
    primary: Boolean = false,
    enabled: Boolean = true,
    onClick: () -> Unit,
) {
    val palette = LocalPalette.current
    val content = when {
        primary -> palette.onPrimary
        danger -> palette.red
        else -> palette.text
    }
    Row(
        modifier = Modifier
            .clip(RoundedCornerShape(10.dp))
            .background(
                when {
                    primary -> palette.primary
                    danger -> palette.redSoft
                    else -> palette.surface2
                },
            )
            .alpha(if (enabled) 1f else 0.5f)
            .tap(enabled = enabled, onClick = onClick)
            .testTag(testTag)
            .padding(horizontal = 11.dp, vertical = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        if (icon != null) UiIcon(icon, 14.dp, content)
        AppText(text, color = content, size = 12.5.sp, weight = FontWeight.Medium, maxLines = 1)
    }
}

@Composable
fun RuntimePendingBadge(count: Int, modifier: Modifier = Modifier) {
    if (count <= 0) return
    val palette = LocalPalette.current
    UnreadBadge(
        count = count,
        size = 18.dp,
        fontSize = 10.sp,
        background = palette.warning,
        contentColor = Color.White,
        fontWeight = FontWeight.Bold,
        modifier = modifier,
    )
}

@Composable
fun RuntimeAvatarBadge(state: ChatUiState, model: MemberView, avatarSize: Dp, runtimeRoute: Route? = null) {
    if (model.id.isEmpty()) return
    val palette = LocalPalette.current
    val runtime = RuntimeHelpers.avatarRuntime(state, model, runtimeRoute)
    val remoteDown = model.host.isNotEmpty() && (if (runtimeRoute != null) listOfNotNull(RuntimeHelpers.snapshot(state, runtimeRoute.groupId)) else state.runtime.snapshots.values).any { snapshot ->
        snapshot.remote.any { remote ->
            remote.host == model.host && (!remote.connected || remote.reconnecting)
        }
    }
    val stateName = runtime?.state.orEmpty()
    val queued = runtime?.queued ?: 0
    val color = when {
        stateName == "needs_input" -> palette.warning
        stateName == "running" -> palette.green
        stateName == "error" || stateName == "quota_exhausted" -> palette.red
        queued > 0 -> palette.primary
        remoteDown -> palette.text3
        else -> return
    }
    val error = RuntimeHelpers.isMemberError(runtime)
    val compactError = error && runtimeRoute != null
    val dotSize = when {
        compactError && avatarSize >= 28.dp -> 10.dp
        compactError -> 7.dp
        avatarSize >= 40.dp -> 16.dp
        avatarSize >= 28.dp -> 11.dp
        else -> 8.dp
    }
    Box(
        modifier = Modifier
            .size(dotSize)
            .clip(CircleShape)
            .background(color)
            .border(if (compactError) 1.5.dp else 2.dp, palette.chatBg, CircleShape)
            .testTag("avatar-runtime-${model.id}")
            .then(if (error) Modifier.semantics { contentDescription = Loc.t("异常", "Error") } else Modifier),
        contentAlignment = Alignment.Center,
    ) {
        if (!compactError && queued > 0 && avatarSize >= 40.dp) {
            AppText(
                if (queued > 99) "99" else queued.toString(),
                color = Color.White,
                size = 8.5.sp,
                weight = FontWeight.Bold,
                maxLines = 1,
            )
        }
    }
}

@Composable
private fun runtimeStatusColor(palette: Palette, runtime: com.codebay.chat.core.RuntimeMemberDto?): Color {
    val state = runtime?.state.orEmpty()
    return when {
        state == "running" -> palette.green
        state == "needs_input" -> palette.warning
        state == "error" || state == "quota_exhausted" -> palette.red
        (runtime?.queue?.size ?: 0) > 0 || (runtime?.queued ?: 0) > 0 -> palette.primary
        else -> palette.text3
    }
}

private data class RuntimeStatusVisual(val dotColor: Color, val label: String)

@Composable
private fun runtimeStatusVisual(palette: Palette, summary: RuntimeTopicSummary): RuntimeStatusVisual = when {
    summary.needsInput > 0 || summary.pending > 0 -> RuntimeStatusVisual(
        palette.warning,
        Loc.t("待响应", "Needs input") + " ${maxOf(summary.needsInput, summary.pending)}",
    )
    summary.paused -> RuntimeStatusVisual(palette.warning, Loc.t("已暂停接力", "Relay paused"))
    summary.errors > 0 -> RuntimeStatusVisual(palette.red, Loc.t("异常", "Error") + " ${summary.errors}")
    summary.running > 0 -> RuntimeStatusVisual(
        palette.green,
        Loc.t("运行中 · ${summary.running} 人", "Running · ${summary.running}"),
    )
    summary.queued > 0 -> RuntimeStatusVisual(palette.primary, Loc.t("排队中", "Queued") + " ${summary.queued}")
    summary.primaryOffline -> RuntimeStatusVisual(
        palette.red,
        Loc.t("远端断连", "Remote offline") + " · " + summary.offlineHosts.joinToString(", "),
    )
    else -> RuntimeStatusVisual(palette.text3, Loc.t("空闲", "Idle"))
}

@Composable
fun RuntimeStatusChip(
    label: String,
    dotColor: Color,
    description: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val palette = LocalPalette.current
    Row(
        modifier = modifier
            .height(36.dp)
            .widthIn(max = 124.dp)
            .clip(CircleShape)
            .background(palette.surface2.copy(alpha = if (palette.dark) 0.9f else 1f))
            .semantics {
                role = Role.Button
                contentDescription = description
            }
            .testTag("runtime-status")
            .tap(onClick = onClick)
            .padding(horizontal = 9.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        Box(Modifier.size(6.dp).clip(CircleShape).background(dotColor))
        AppText(
            label,
            color = palette.text2,
            size = 11.sp,
            weight = FontWeight.Medium,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.weight(1f, fill = false),
        )
        UiIcon("chevron-right", 11.dp, palette.text3.copy(alpha = 0.7f))
    }
}

@Composable
fun RuntimeStatusAccessory(state: ChatUiState, vm: ChatViewModel, groupId: String, topicId: String) {
    if (groupId.isEmpty()) return
    val palette = LocalPalette.current
    val actions = vm.runtimeActions
    val summary = RuntimeHelpers.topicSummary(state, groupId, topicId)
    LaunchedEffect(groupId, topicId) { actions.ensure(groupId) }
    val visual = runtimeStatusVisual(palette, summary)
    RuntimeStatusChip(
        label = visual.label,
        dotColor = visual.dotColor,
        description = Loc.t("运行控制：${visual.label}", "Runtime controls: ${visual.label}"),
        onClick = { actions.openActions(groupId, topicId) },
    )
}

/** Compact horizontally scrolling controls matching the night reference. */
@Composable
internal fun NightRuntimeRail(state: ChatUiState, vm: ChatViewModel, groupId: String, topicId: String, members: List<MemberView>) {
    if (groupId.isBlank()) return
    val p = LocalPalette.current
    val actions = vm.runtimeActions
    LaunchedEffect(groupId, topicId) { actions.ensure(groupId, topicId) }
    Column(Modifier.fillMaxWidth()) {
        Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(horizontal = 14.dp, vertical = 11.dp),
            verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(12.dp)) {
            NightRailChip(Loc.t("运行管理", "Runtime"), onClick = { actions.openActions(groupId, topicId) }, modifier = Modifier.testTag("night-runtime-actions"))
            val byMember = RuntimeHelpers.topicMembers(state, groupId, topicId)
            members.filter { it.enabled }.forEach { member ->
                val runtime = byMember[member.id]
                val label = RuntimeHelpers.stateLabel(runtime?.state.orEmpty())
                val pending = RuntimeHelpers.pendingForTopic(state, groupId, topicId).any { it.memberId == member.id }
                Row(Modifier.heightIn(min = 35.dp).clip(CircleShape).background(p.surface).border(1.dp, p.line, CircleShape)
                    .tap { actions.openMemberActions(groupId, topicId, member.id) }.padding(horizontal = 10.dp),
                    verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    Avatar("dm", member.key, 22.dp, state, modelOverride = member, runtimeRoute = Route(groupId, topicId))
                    AppText("${member.name} · ${if (pending) Loc.t("待审批", "Pending") else Loc.t(label.first, label.second)}", color = p.text, size = 12.sp, weight = FontWeight.SemiBold)
                }
            }
        }
        HLine()
    }
}

@Composable
fun RuntimeBar(state: ChatUiState, vm: ChatViewModel, groupId: String, topicId: String) {
    if (groupId.isEmpty()) return
    val summary = RuntimeHelpers.topicSummary(state, groupId, topicId)
    if (!summary.attentionRequired) return
    val palette = LocalPalette.current
    val actions = vm.runtimeActions
    val visual = runtimeStatusVisual(palette, summary)
    Box(Modifier.fillMaxWidth().testTag("runtime-bar").padding(top = 4.dp, bottom = 2.dp)) {
        ListCard {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .testTag("runtime-actions")
                    .tap { actions.openActions(groupId, topicId) }
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(9.dp),
            ) {
                Box(Modifier.size(8.dp).clip(CircleShape).background(visual.dotColor))
                Row(
                    modifier = Modifier.weight(1f),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    AppText(
                        visual.label,
                        color = palette.text2,
                        size = 13.5.sp,
                        weight = FontWeight.Medium,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.testTag("runtime-bar-status"),
                    )
                    if (summary.offlineHosts.isNotEmpty() && !summary.primaryOffline) {
                        AppText(
                            Loc.t("远端断连", "Offline") + " " + summary.offlineHosts.joinToString(","),
                            color = palette.red,
                            size = 11.sp,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.testTag("runtime-bar-offline"),
                        )
                    }
                }
                AppText(
                    if (summary.queued > 0) Loc.t("排队 ${summary.queued}", "Queued ${summary.queued}")
                    else Loc.t("运行控制", "Runtime"),
                    color = if (summary.queued > 0) palette.primary else palette.text3,
                    size = 13.sp,
                    maxLines = 1,
                )
                UiIcon("chevron-right", 15.dp, palette.text3.copy(alpha = 0.6f))
            }
        }
    }
}

@Composable
fun RuntimePendingCards(state: ChatUiState, vm: ChatViewModel, groupId: String, topicId: String) {
    val pending = RuntimeHelpers.pendingForTopic(state, groupId, topicId)
    if (pending.isEmpty()) return
    val palette = LocalPalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(palette.chatBg)
            .padding(horizontal = 10.dp, vertical = 6.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        pending.take(4).forEach { item -> RuntimePendingCard(state, vm, groupId, item) }
        if (pending.size > 4) {
            AppText(
                Loc.t("还有 ${pending.size - 4} 项待响应", "${pending.size - 4} more pending"),
                color = palette.text3,
                size = 11.5.sp,
            )
        }
    }
}

@Composable
internal fun RuntimePendingCard(state: ChatUiState, vm: ChatViewModel, groupId: String, item: RuntimePendingDto, beforeElicit: () -> Unit = {}, showStageLink: Boolean = true) {
    val palette = LocalPalette.current
    val actions = vm.runtimeActions
    val busy = state.runtime.busy || state.variant == com.codebay.chat.core.Variant.Unauthorized
    val memberName = state.members.values
        .firstOrNull { (it.group == groupId || it.dmId == groupId) && it.id == item.memberId }?.name
        ?: item.memberId
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(palette.surface)
            .border(1.dp, palette.hairline, RoundedCornerShape(14.dp))
            .padding(12.dp)
            .testTag("runtime-pending-${item.kind}-${item.requestId}"),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            val permission = item.kind == "permission"
            Box(
                Modifier
                    .clip(RoundedCornerShape(6.dp))
                    .background(if (permission) palette.warningSoft else palette.primarySoft)
                    .padding(horizontal = 6.dp, vertical = 2.dp),
            ) {
                AppText(
                    if (permission) Loc.t("权限审批", "Approval") else Loc.t("Agent 提问", "Agent question"),
                    color = if (permission) palette.warning else palette.primary,
                    size = 11.sp,
                    weight = FontWeight.SemiBold,
                )
            }
            AppText(
                memberName,
                color = palette.text2,
                size = 11.5.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
        }
        AppText(
            item.title.ifEmpty {
                if (item.kind == "permission") Loc.t("工具调用审批", "Tool approval")
                else Loc.t("需要你的回答", "Needs your answer")
            },
            color = palette.text,
            size = 14.sp,
            weight = FontWeight.SemiBold,
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
        )
        if (item.detail.isNotBlank()) {
            AppText(
                item.detail,
                color = palette.text2,
                size = 12.sp,
                maxLines = 4,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (item.locations.isNotEmpty()) {
            AppText(
                item.locations.take(2).joinToString("\n"),
                color = palette.text3,
                size = 11.sp,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
        }
        val activeId = RuntimeHelpers.memberRuntimeInTopic(state, item.groupId.ifBlank { groupId }, item.topicId, item.memberId)?.activeMsgId ?: 0
        if (showStageLink && activeId > 0) NightRailChip(Loc.t("查看任务成果", "View task results"), { beforeElicit(); vm.deliveryActions.openRequest(item.groupId.ifBlank { groupId }, item.topicId, activeId, memberName) }, Modifier.testTag("runtime-pending-stage-${item.requestId}"))
        if (item.kind == "permission") {
            Row(
                modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                val options = item.options.take(4)
                val primaryIndex = options.indexOfFirst {
                    it.kind.equals("allow_once", true) || it.id.equals("allow_once", true)
                }.takeIf { it >= 0 } ?: options.indexOfFirst {
                    it.kind.contains("allow", true) || it.name.contains("允许")
                }
                options.forEachIndexed { index, option ->
                    val danger = option.kind.contains("reject", true) ||
                        option.kind.contains("deny", true) || option.name.contains("拒绝")
                    val primary = index == primaryIndex && !danger
                    RuntimePillButton(
                        text = option.name.ifEmpty { option.id },
                        testTag = "runtime-approve-${item.requestId}-${option.id}",
                        danger = danger,
                        primary = primary,
                        enabled = !busy,
                    ) { actions.approve(item, option.id) }
                }
            }
        } else {
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                RuntimePillButton(
                    text = Loc.t("回答", "Answer"),
                    testTag = "runtime-elicit-open-${item.requestId}",
                    primary = true,
                    enabled = !busy,
                ) { beforeElicit(); actions.openElicit(item) }
                RuntimePillButton(
                    text = Loc.t("拒绝", "Decline"),
                    testTag = "runtime-elicit-decline-${item.requestId}",
                    danger = true,
                    enabled = !busy,
                ) { actions.answerElicit(item, "decline") }
            }
        }
    }
}

@Composable
fun RuntimeOverlayHost(state: ChatUiState, vm: ChatViewModel) {
    val rt = state.runtime
    if (rt.sheet == RuntimeSheet.None && rt.confirm == null) return
    Box(Modifier.fillMaxSize()) {
        when (rt.sheet) {
            RuntimeSheet.None -> Unit
            RuntimeSheet.Actions -> RuntimeActionsSheet(state, vm)
            RuntimeSheet.Member -> RuntimeMemberSheet(state, vm)
            RuntimeSheet.Queue -> RuntimeQueueSheet(state, vm)
            RuntimeSheet.Elicit -> RuntimeElicitSheet(state, vm)
            RuntimeSheet.Edit -> RuntimeEditSheet(state, vm)
        }
        rt.confirm?.let { confirm -> RuntimeConfirmDialog(confirm, state, vm) }
    }
}

@Composable
private fun RuntimeActionsSheet(state: ChatUiState, vm: ChatViewModel) {
    val rt = state.runtime
    val actions = vm.runtimeActions
    val palette = LocalPalette.current
    val groupId = rt.sheetGroupId
    val topicId = rt.sheetTopicId
    val group = ChatHelpers.findGroup(state, groupId)
    val topic = group?.let { g -> state.topics[g.id]?.firstOrNull { it.rawId == topicId } }
    val paused = RuntimeHelpers.topicPaused(state, groupId, topicId)
    val runtimeMembers = RuntimeHelpers.topicMembers(state, groupId, topicId)
    val members = group?.memberKeys?.mapNotNull { ChatHelpers.memberOf(state, it) }?.filter { it.enabled }.orEmpty()
        .ifEmpty { state.members.values.filter { it.group == groupId || it.dmId == groupId } }
    val subtitle = buildString {
        append(group?.name.orEmpty())
        if (!topic?.title.isNullOrEmpty()) append(" · ${topic?.title}")
    }
    val running = runtimeMembers.values.count { it.state == "running" }
    val needs = runtimeMembers.values.count { it.state == "needs_input" }
    val errors = runtimeMembers.values.count { it.state == "error" || it.state == "quota_exhausted" }
    val queued = runtimeMembers.values.sumOf { it.queue.size.coerceAtLeast(it.queued) }
    val pendingCount = RuntimeHelpers.pendingForTopic(state, groupId, topicId).size
    val active = running > 0 || needs > 0 || errors > 0 || queued > 0 || pendingCount > 0
    Column(Modifier.fillMaxSize().background(palette.bg).pointerInput(Unit) { detectTapGestures {} }.testTag("screen-runtime-actions")) {
        IosSettingsBar(Loc.t("运行管理", "Runtime"), actions::closeSheet)
        Column(Modifier.weight(1f).verticalScroll(rememberScrollState()).padding(top = 12.dp, bottom = 24.dp)) {
            if (subtitle.isNotEmpty()) AppText(subtitle, color = palette.text2, size = 12.sp, modifier = Modifier.padding(horizontal = 17.dp, vertical = 4.dp))
            ListCard {
                IosRow(title = if (paused) Loc.t("恢复接力", "Resume relay") else Loc.t("暂停接力", "Pause relay"), subtitle = if (paused) Loc.t("恢复自动协作", "Resume automatic collaboration") else Loc.t("暂停后保留队列中的任务", "Keep queued tasks while paused"), titleWeight = FontWeight.Bold, enabled = topicId.isNotEmpty() && !rt.busy, modifier = Modifier.testTag("runtime-pause"), onClick = { if (topicId.isNotEmpty()) actions.pauseTopic(groupId, topicId, !paused) })
                HLine()
                IosRow(title = Loc.t("中断当前话题生成", "Stop topic generation"), titleWeight = FontWeight.Bold, danger = active, enabled = active && !rt.busy && topicId.isNotEmpty(), modifier = Modifier.testTag("runtime-stop"), onClick = { actions.closeSheet(); actions.requestCancelTopic(groupId, topicId) })
            }
            SectionLabel(Loc.t("当前会话 · 成员状态", "Current chat · members"))
            ListCard {
                if (members.isEmpty()) AppText(Loc.t("暂无可控制的成员", "No members to control"), color = palette.text2, size = 13.sp, modifier = Modifier.padding(16.dp))
        members.forEachIndexed { index, member ->
            if (index > 0) HLine(modifier = Modifier.padding(start = 16.dp))
            val runtime = runtimeMembers[member.id]
            val statePair = RuntimeHelpers.stateLabel(runtime?.state.orEmpty())
            val queueSize = maxOf(runtime?.queue?.size ?: 0, runtime?.queued ?: 0)
            val detail = buildString {
                append(Loc.t(statePair.first, statePair.second))
                append(" · ${Loc.t("排队", "Queued")} $queueSize")
            }
            val displayName = MemberConstants.memberDisplayName(member.name, member.handle, member.key)
                .ifEmpty { Loc.t("未命名成员", "Unnamed member") }
            IosRow(
                title = displayName,
                subtitle = detail,
                titleWeight = FontWeight.Bold,
                leading = { Avatar("dm", member.key, 36.dp, state, modelOverride = member) },
                modifier = Modifier.testTag("runtime-member-${member.id}"),
                onClick = { actions.openMemberActions(groupId, topicId, member.id) },
            )
        }
            }
            SectionLabel(Loc.t("排队任务 · $queued", "Queued tasks · $queued"))
            if (queued == 0) AppText(Loc.t("暂无排队任务", "No queued tasks"), color = palette.text2, size = 13.sp, textAlign = androidx.compose.ui.text.style.TextAlign.Center, modifier = Modifier.fillMaxWidth().padding(vertical = 22.dp))
            else IosFootnote(Loc.t("点击成员查看并管理该成员的任务队列。", "Select a member to manage their queued tasks."))
        }
    }
}

@Composable
private fun RuntimeMemberSheet(state: ChatUiState, vm: ChatViewModel) {
    val rt = state.runtime
    val actions = vm.runtimeActions
    val palette = LocalPalette.current
    val groupId = rt.sheetGroupId
    val topicId = rt.sheetTopicId
    val memberId = rt.sheetMemberId
    val member = state.members.values.firstOrNull { (it.group == groupId || it.dmId == groupId) && it.id == memberId }
    val runtime = RuntimeHelpers.memberRuntimeInTopic(state, groupId, topicId, memberId)
    val displayName = (member?.let { MemberConstants.memberDisplayName(it.name, it.handle, it.id) } ?: memberId)
        .ifEmpty { Loc.t("未命名成员", "Unnamed member") }
    val subtitle = member?.handle?.trim()?.trimStart('@')?.takeIf { it.isNotEmpty() }?.let { "@$it" }
    val statePair = RuntimeHelpers.stateLabel(runtime?.state.orEmpty())
    val statusColor = runtimeStatusColor(palette, runtime)
    val queueSize = maxOf(runtime?.queue?.size ?: 0, runtime?.queued ?: 0)
    val stateName = runtime?.state.orEmpty()
    val canInterrupt = stateName == "running" || stateName == "needs_input"
    MgmtSheetContainer(
        title = displayName,
        subtitle = subtitle,
        onDismiss = actions::closeSheet,
    ) {
        IosInfoRow(
            Loc.t("当前状态", "Current status"),
            Loc.t(statePair.first, statePair.second),
            valueColor = statusColor,
        )
        if (queueSize > 0) {
            HLine(modifier = Modifier.padding(start = 16.dp))
            IosRow(
                title = Loc.t("排队任务", "Queued tasks"),
                value = Loc.t("$queueSize 项", "$queueSize"),
                modifier = Modifier.testTag("runtime-queue-$memberId"),
                onClick = { actions.openQueue(groupId, topicId, memberId) },
            )
        }
        if (canInterrupt && (runtime?.activeMsgId ?: 0L) > 0L) IosRow(title = Loc.t("当前任务与成果", "Current task and results"), modifier = Modifier.testTag("runtime-current-stage-$memberId"), onClick = { vm.deliveryActions.openRequest(groupId, topicId, runtime!!.activeMsgId, displayName) })
        if (canInterrupt) {
            HLine(modifier = Modifier.padding(start = 16.dp))
            IosRow(
                title = Loc.t("中断当前任务", "Stop current task"),
                danger = true,
                showChevron = false,
                enabled = !rt.busy,
                modifier = Modifier.testTag("runtime-cancel-member-$memberId"),
                onClick = {
                    actions.closeSheet()
                    actions.requestCancelMember(groupId, topicId, memberId)
                },
            )
        }
        HLine(modifier = Modifier.padding(start = 16.dp))
        IosRow(
            title = Loc.t("重置会话", "Reset session"),
            danger = true,
            showChevron = false,
            enabled = !rt.busy,
            modifier = Modifier.testTag("runtime-reset-member-$memberId"),
            onClick = {
                actions.closeSheet()
                actions.requestResetMember(groupId, topicId, memberId)
            },
        )
        if (!runtime?.lastError.isNullOrBlank()) {
            HLine(modifier = Modifier.padding(start = 16.dp))
            AppText(
                runtime.lastError,
                color = palette.red,
                size = 12.sp,
                lineHeight = 17.sp,
                modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 10.dp),
            )
        }
        IosFootnote(Loc.t("重置后，下次对话将开启新会话。", "After reset, the next message starts a new session."))
    }
}

@Composable
private fun RuntimeQueueSheet(state: ChatUiState, vm: ChatViewModel) {
    val rt = state.runtime
    val actions = vm.runtimeActions
    val palette = LocalPalette.current
    val groupId = rt.sheetGroupId
    val topicId = rt.sheetTopicId
    val memberId = rt.sheetMemberId
    val member = state.members.values.firstOrNull { (it.group == groupId || it.dmId == groupId) && it.id == memberId }
    val runtime = RuntimeHelpers.memberRuntimeInTopic(state, groupId, topicId, memberId)
    val queue = runtime?.queue.orEmpty()
    MgmtSheetContainer(
        title = Loc.t("排队任务", "Queued tasks"),
        subtitle = member?.name ?: memberId,
        onDismiss = actions::closeSheet,
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            AppText(
                Loc.t("共 ${queue.size} 项", "${queue.size} queued"),
                color = palette.text2,
                size = 12.5.sp,
                modifier = Modifier.weight(1f),
                maxLines = 1,
            )
            if (queue.isNotEmpty()) {
                RuntimePillButton(
                    text = Loc.t("清空队列", "Clear queue"),
                    testTag = "runtime-queue-clear",
                    icon = "trash",
                    danger = true,
                    enabled = !rt.busy,
                ) {
                    actions.closeSheet()
                    actions.requestClearQueue(groupId, topicId, memberId)
                }
            }
        }
        if (queue.isEmpty()) {
            AppText(
                Loc.t("暂无排队任务", "No queued tasks"),
                color = palette.text3,
                size = 13.sp,
                modifier = Modifier.padding(horizontal = 18.dp, vertical = 14.dp),
            )
        }
        queue.forEachIndexed { index, item ->
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(horizontal = 18.dp, vertical = 8.dp)
                    .testTag("runtime-queue-item-${item.id}"),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                AppText(
                    item.text.ifEmpty { Loc.t("（仅图片）", "(images only)") },
                    color = palette.text,
                    size = 13.sp,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
                if (item.images > 0) {
                    AppText(
                        Loc.t("${item.images} 张图片", "${item.images} images"),
                        color = palette.text3,
                        size = 11.sp,
                    )
                }
                NightRailChip(Loc.t("查看任务成果", "View task results"), { vm.deliveryActions.openQueuedRequest(groupId, topicId, memberId, item.id, member?.name ?: memberId) }, Modifier.testTag("runtime-queued-stage-${item.id}"))
                Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                    if (index > 0) {
                        RuntimePillButton(
                            text = Loc.t("插队", "Move to front"),
                            testTag = "runtime-queue-promote-${item.id}",
                            icon = "arrow-up-send",
                            enabled = !rt.busy,
                        ) { actions.queueOp(groupId, topicId, memberId, "promote", item.id) }
                    }
                    RuntimePillButton(
                        text = Loc.t("移除", "Remove"),
                        testTag = "runtime-queue-remove-${item.id}",
                        icon = "trash",
                        danger = true,
                        enabled = !rt.busy,
                    ) { actions.queueOp(groupId, topicId, memberId, "remove", item.id) }
                }
            }
            HLine(modifier = Modifier.padding(horizontal = 18.dp))
        }
    }
}

@Composable
private fun RuntimeElicitSheet(state: ChatUiState, vm: ChatViewModel) {
    val rt = state.runtime
    val actions = vm.runtimeActions
    val palette = LocalPalette.current
    val pending = rt.elicitTarget ?: return
    val memberName = state.members.values
        .firstOrNull { (it.group == pending.groupId || it.dmId == pending.groupId) && it.id == pending.memberId }?.name
        ?: pending.memberId
    MgmtSheetContainer(
        title = Loc.t("Agent 提问", "Agent question"),
        subtitle = memberName,
        onDismiss = actions::closeSheet,
    ) {
        Column(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 10.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            AppText(
                pending.title.ifEmpty { Loc.t("请回答以下问题", "Please answer the questions below") },
                color = palette.text,
                size = 14.5.sp,
                weight = FontWeight.SemiBold,
            )
            if (pending.fields.isEmpty()) {
                val answer = rt.elicitValues["answer"].orEmpty()
                BasicTextField(
                    value = answer,
                    onValueChange = { actions.updateElicitValue("answer", it) },
                    singleLine = false,
                    textStyle = TextStyle(color = palette.text, fontSize = 13.5.sp),
                    cursorBrush = SolidColor(palette.primary),
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(11.dp))
                        .background(palette.surface2)
                        .padding(horizontal = 12.dp, vertical = 10.dp)
                        .testTag("runtime-elicit-input-answer"),
                    decorationBox = { inner ->
                        Box {
                            if (answer.isEmpty()) {
                                AppText(
                                    Loc.t("输入你的回复…", "Type your answer…"),
                                    color = palette.text3,
                                    size = 13.5.sp,
                                )
                            }
                            inner()
                        }
                    },
                )
            }
            pending.fields.forEach { field ->
                ElicitFieldInput(field, rt.elicitValues[field.name].orEmpty(), rt.elicitMulti[field.name].orEmpty(), actions::updateElicitValue, actions::toggleElicitOption)
            }
            if (rt.elicitError.isNotEmpty()) {
                AppText(
                    rt.elicitError,
                    color = palette.red,
                    size = 12.5.sp,
                    modifier = Modifier.testTag("runtime-elicit-error"),
                )
            }
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                RuntimePillButton(
                    text = if (rt.busy) Loc.t("提交中…", "Submitting…") else Loc.t("提交回答", "Submit"),
                    testTag = "runtime-elicit-submit",
                    primary = true,
                    enabled = !rt.busy,
                ) { actions.submitElicit() }
                RuntimePillButton(
                    text = Loc.t("拒绝", "Decline"),
                    testTag = "runtime-elicit-decline-sheet",
                    danger = true,
                    enabled = !rt.busy,
                ) { actions.answerElicit(pending, "decline") }
                RuntimePillButton(
                    text = Loc.t("取消", "Dismiss"),
                    testTag = "runtime-elicit-cancel-sheet",
                    enabled = !rt.busy,
                ) { actions.answerElicit(pending, "cancel") }
            }
        }
    }
}

@Composable
private fun ElicitFieldInput(
    field: RuntimeElicitFieldDto,
    value: String,
    multiSelected: Set<String>,
    onValue: (String, String) -> Unit,
    onToggle: (String, String, Boolean) -> Unit,
) {
    val palette = LocalPalette.current
    Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
        AppText(
            field.title + if (field.required) " *" else "",
            color = palette.text,
            size = 13.sp,
            weight = FontWeight.Medium,
        )
        if (field.description.isNotBlank()) {
            AppText(field.description, color = palette.text3, size = 11.5.sp)
        }
        if (field.options.isNotEmpty()) {
            Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                field.options.forEachIndexed { index, option ->
                    val selected = if (field.multi) multiSelected.contains(option) else value == option
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .background(if (selected) palette.primarySoft else palette.surface2)
                            .tap {
                                if (field.multi) onToggle(field.name, option, true)
                                else onValue(field.name, option)
                            }
                            .testTag("runtime-elicit-${field.name}-$index")
                            .padding(horizontal = 11.dp, vertical = 9.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(8.dp),
                    ) {
                        Box(
                            Modifier
                                .size(16.dp)
                                .clip(CircleShape)
                                .background(if (selected) palette.primary else palette.surface)
                                .border(1.dp, if (selected) palette.primary else palette.hairline, CircleShape),
                            contentAlignment = Alignment.Center,
                        ) {
                            if (selected) UiIcon("check", 11.dp, palette.onPrimary)
                        }
                        val optionLabel = if (field.type == "boolean") {
                            when (option) {
                                "true" -> Loc.t("是", "Yes")
                                "false" -> Loc.t("否", "No")
                                else -> option
                            }
                        } else {
                            option
                        }
                        AppText(
                            optionLabel,
                            color = if (selected) palette.text else palette.text2,
                            size = 13.sp,
                            weight = if (selected) FontWeight.SemiBold else FontWeight.Normal,
                        )
                    }
                }
            }
        } else {
            BasicTextField(
                value = value,
                onValueChange = { onValue(field.name, it) },
                singleLine = false,
                textStyle = TextStyle(color = palette.text, fontSize = 13.5.sp),
                cursorBrush = SolidColor(palette.primary),
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(11.dp))
                    .background(palette.surface2)
                    .padding(horizontal = 12.dp, vertical = 10.dp)
                    .testTag("runtime-elicit-input-${field.name}"),
                decorationBox = { inner ->
                    Box {
                        if (value.isEmpty()) {
                            AppText(
                                Loc.t("请输入回答", "Type your answer"),
                                color = palette.text3,
                                size = 13.5.sp,
                            )
                        }
                        inner()
                    }
                },
            )
        }
    }
}

@Composable
private fun RuntimeEditSheet(state: ChatUiState, vm: ChatViewModel) {
    val rt = state.runtime
    val actions = vm.runtimeActions
    val palette = LocalPalette.current
    MgmtSheetContainer(
        title = Loc.t("编辑并重跑", "Edit & rerun"),
        onDismiss = actions::closeSheet,
    ) {
    Column(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(9.dp),
    ) {
        AppText(
            Loc.t("修改后将重新发送并覆盖后续回复", "Sending replaces this request and reruns following replies"),
            color = palette.text3,
            size = 12.sp,
        )
        if (rt.editOriginal.isNotBlank()) {
            Column(
                Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(11.dp))
                    .background(palette.surface2)
                    .padding(horizontal = 11.dp, vertical = 8.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                AppText(
                    Loc.t("原消息", "Original"),
                    color = palette.text3,
                    size = 10.5.sp,
                    weight = FontWeight.Medium,
                )
                AppText(
                    rt.editOriginal,
                    color = palette.text2,
                    size = 12.5.sp,
                    maxLines = 3,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        BasicTextField(
            value = rt.editText,
            onValueChange = actions::updateEditText,
            singleLine = false,
            textStyle = TextStyle(color = palette.text, fontSize = 14.sp),
            cursorBrush = SolidColor(palette.primary),
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(11.dp))
                .background(palette.surface2)
                .padding(horizontal = 12.dp, vertical = 10.dp)
                .testTag("runtime-edit-input"),
            decorationBox = { inner ->
                Box {
                    if (rt.editText.isEmpty()) {
                        AppText(
                            Loc.t("输入要重新运行的消息", "Type the message to rerun"),
                            color = palette.text3,
                            size = 14.sp,
                        )
                    }
                    inner()
                }
            },
        )
        if (rt.editHasImages) {
            AppText(
                Loc.t("将保留原消息中的图片", "Existing images will be kept"),
                color = palette.text3,
                size = 11.5.sp,
            )
        }
        if (rt.editError.isNotEmpty()) {
            AppText(
                rt.editError,
                color = palette.red,
                size = 12.5.sp,
                modifier = Modifier.testTag("runtime-edit-error"),
            )
        }
        Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.End) {
            RuntimePillButton(
                text = if (rt.busy) Loc.t("处理中…", "Working…") else Loc.t("保存并重新运行", "Save & rerun"),
                testTag = "runtime-edit-submit",
                primary = true,
                enabled = !rt.busy,
            ) { actions.submitEdit() }
        }
    }
    }
}

@Composable
private fun RuntimeConfirmDialog(confirm: RuntimeConfirm, state: ChatUiState, vm: ChatViewModel) {
    val rt = state.runtime
    val actions = vm.runtimeActions
    val (title, detail, confirmText) = when (confirm.kind) {
        RuntimeConfirmKind.DeleteMessage -> Triple(
            Loc.t("删除消息？", "Delete message?"),
            Loc.t("删除后无法恢复。", "This message cannot be restored after deletion."),
            Loc.t("删除", "Delete"),
        )
        RuntimeConfirmKind.CancelTopic -> Triple(
            Loc.t("中断话题生成？", "Stop topic generation?"),
            Loc.t("将停止当前话题内所有成员的生成。", "Stops generation for every member in this topic."),
            Loc.t("中断", "Stop"),
        )
        RuntimeConfirmKind.CancelMember -> Triple(
            Loc.t("中断成员生成？", "Stop member generation?"),
            Loc.t("将停止该成员在当前话题的生成。", "Stops this member in the current topic."),
            Loc.t("中断", "Stop"),
        )
        RuntimeConfirmKind.ResetMember -> Triple(
            Loc.t("重置成员会话？", "Reset member session?"),
            Loc.t("将清空该成员在当前话题的会话上下文。", "Clears this member's session context in the current topic."),
            Loc.t("重置", "Reset"),
        )
        RuntimeConfirmKind.ClearQueue -> Triple(
            Loc.t("清空排队任务？", "Clear queued tasks?"),
            Loc.t("将移除该成员在当前话题的全部排队任务。", "Removes every queued task for this member in the current topic."),
            Loc.t("清空", "Clear"),
        )
    }
    Box(Modifier.fillMaxSize().testTag("runtime-confirm")) {
        MgmtConfirmDialog(
            title = title,
            detail = detail,
            confirmText = confirmText,
            busy = rt.busy,
            onDismiss = actions::dismissConfirm,
            onConfirm = actions::confirm,
        )
    }
}
