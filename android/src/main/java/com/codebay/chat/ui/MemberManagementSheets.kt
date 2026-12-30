package com.codebay.chat.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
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
import androidx.compose.foundation.lazy.LazyListScope
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.ChatFormat
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatKeys
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.GroupDto
import com.codebay.chat.core.Loc
import com.codebay.chat.core.MemberConstants
import com.codebay.chat.core.MemberDetailDto
import com.codebay.chat.core.MemberDto
import com.codebay.chat.core.MemberSheetState
import com.codebay.chat.core.MemberView
import com.codebay.chat.core.ProfileDto
import com.codebay.chat.core.SyncConfirmAction

/**
 * Upgraded Contacts lists: Groups + Bot Profiles (tap body for ProfileDetail,
 * right icon for quick DM) + collapsible Standalone group members.
 */
fun LazyListScope.contactsManagementItems(
    state: ChatUiState,
    groups: List<GroupDto>,
    vm: ChatViewModel,
) {
    val mgmt = state.memberMgmt
    val actions = vm.memberActions
    val query = state.contactQuery.trim().lowercase()

    val filteredProfiles = mgmt.profiles.filter { p ->
        if (query.isEmpty()) true
        else "${p.name} ${p.handle} ${p.remote} ${p.agentKind} ${p.model} ${p.role}".lowercase().contains(query)
    }
    val filteredStandalone = mgmt.standaloneMembers().filter { m ->
        if (query.isEmpty()) true
        else "${m.name} ${m.handle} ${m.groupName} ${m.remote} ${m.agentKind} ${m.model}".lowercase().contains(query)
    }

    item {
        val palette = LocalPalette.current
        SectionLabel(Loc.t("群组", "Groups"), "${groups.size} ${Loc.t("个", "")}")
        ListCard {
            if (groups.isEmpty()) {
                Row(Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 13.dp)) {
                    AppText(Loc.t("没有匹配的群组", "No matching groups"), color = palette.text3, size = 12.sp)
                }
            } else {
                groups.forEachIndexed { index, group ->
                    if (index > 0) HLine(modifier = Modifier.padding(start = 68.dp))
                    Row(
                        modifier = Modifier.fillMaxWidth().tap { vm.openGroup(group.id) }.padding(horizontal = 12.dp, vertical = 11.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(11.dp),
                    ) {
                        Avatar("group", group.id, 46.dp, state)
                        Column(Modifier.weight(1f)) {
                            AppText(group.name, color = palette.text, size = 15.sp, weight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
                            AppText(
                                "${group.memberKeys.count { ChatHelpers.memberOf(state, it).enabled }} ${Loc.t("位成员 · 点击进入群聊", "members · Open group")}",
                                color = palette.text3,
                                size = 12.sp,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.padding(top = 2.dp),
                            )
                        }
                        UiIcon("chevron-right", 17.dp, palette.text3.copy(alpha = 0.7f))
                    }
                }
            }
        }
    }

    item {
        val palette = LocalPalette.current
        SectionLabel(Loc.t("机器人档案", "Bot profiles"), "${filteredProfiles.size} ${Loc.t("位", "")}")
        ListCard {
            if (!mgmt.loaded && mgmt.loading) {
                Row(Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 13.dp)) {
                    AppText(Loc.t("正在加载机器人档案…", "Loading bot profiles…"), color = palette.text3, size = 12.sp)
                }
            } else if (filteredProfiles.isEmpty()) {
                val fallback = ChatHelpers.contactMembers(state, state.contactQuery)
                if (mgmt.error.isNotEmpty() && fallback.isNotEmpty()) {
                    fallback.forEachIndexed { idx, mem ->
                        if (idx > 0) HLine(modifier = Modifier.padding(start = 68.dp))
                        ContactsFallbackMemberRow(mem, state, vm)
                    }
                } else {
                    Row(Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 13.dp)) {
                        AppText(
                            if (mgmt.error.isNotEmpty()) mgmt.error else Loc.t("暂无机器人档案，点右上角 + 新建", "No bot profiles yet. Tap + to create."),
                            color = if (mgmt.error.isNotEmpty()) palette.warning else palette.text3,
                            size = 12.sp,
                        )
                    }
                }
            } else {
                filteredProfiles.forEachIndexed { idx, profile ->
                    if (idx > 0) HLine(modifier = Modifier.padding(start = 68.dp))
                    val linkCount = mgmt.linkedMembersOfProfile(profile.id).count { !it.isDm() }
                    ContactsProfileRow(profile, linkCount, state, vm)
                }
            }
        }
    }

    if (filteredStandalone.isNotEmpty()) {
        item {
            val palette = LocalPalette.current
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .tap { actions.toggleStandaloneExpanded() }
                    .padding(start = 18.dp, end = 18.dp, top = 16.dp, bottom = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                AppText(
                    Loc.t("独立群成员", "Standalone members"),
                    color = palette.text3,
                    size = 12.sp,
                    weight = FontWeight.SemiBold,
                    modifier = Modifier.weight(1f),
                )
                AppText("${filteredStandalone.size}", color = palette.text3, size = 12.sp, modifier = Modifier.padding(end = 4.dp))
                UiIcon(if (mgmt.standaloneExpanded) "chevron-down" else "chevron-right", 14.dp, palette.text3)
            }
            if (mgmt.standaloneExpanded) {
                ListCard {
                    filteredStandalone.forEachIndexed { idx, mem ->
                        if (idx > 0) HLine(modifier = Modifier.padding(start = 68.dp))
                        ContactsStandaloneRow(mem, state, vm)
                    }
                }
            }
        }
    }
}

@Composable
private fun ContactsProfileRow(profile: ProfileDto, groupCount: Int, state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val model = MemberView(
        key = "prof:${profile.id}",
        profile = profile.id,
        avatar = profile.avatar,
        agent = profile.agentKind,
        name = profile.name,
        handle = profile.handle,
        host = MemberConstants.envLabel(profile.remote),
        model = profile.model,
    )
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag("profile-row-${profile.id}")
            .tap { vm.memberActions.openProfileDetail(profile.id) }
            .padding(start = 12.dp, end = 8.dp, top = 10.dp, bottom = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        Avatar("dm", model.key, 46.dp, state, modelOverride = model)
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                AppText(
                    profile.name,
                    color = palette.text,
                    size = 15.sp,
                    weight = FontWeight.SemiBold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                TagLabel(MemberConstants.envLabel(profile.remote), "host", Modifier.padding(start = 6.dp))
            }
            val sub = buildString {
                append(ChatFormat.modelDisplay(profile.model).ifEmpty { MemberConstants.engineName(profile.agentKind) })
                if (profile.handle.isNotEmpty()) append(" · @").append(profile.handle)
                if (groupCount > 0) append(Loc.t(" · ${groupCount}群", " · ${groupCount}g"))
            }
            AppText(
                sub,
                color = palette.text3,
                size = 12.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                fontFamily = FontFamily.Monospace,
                modifier = Modifier.padding(top = 2.dp),
            )
        }
        RoundIconButton(
            icon = "message",
            onClick = { vm.memberActions.openDmByProfile(profile.id) },
            tint = palette.primary,
            background = palette.primarySoft,
            size = 36.dp,
            iconSize = 17.dp,
        )
    }
}

@Composable
private fun ContactsStandaloneRow(member: MemberDetailDto, state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val model = MemberView(
        key = "${member.groupId}:${member.id}",
        group = member.groupId,
        id = member.id,
        avatar = member.avatar,
        agent = member.agentKind,
        name = member.label(),
        handle = member.handle,
        host = MemberConstants.envLabel(member.remote),
        model = member.model,
    )
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .alpha(if (member.enabled) 1f else 0.55f)
            .tap { vm.memberActions.openSheet(MemberSheetState.MemberQuickActions(member.id, member.groupId)) }
            .padding(horizontal = 12.dp, vertical = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        Avatar("dm", model.key, 42.dp, state, modelOverride = model)
        Column(Modifier.weight(1f)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                AppText(member.label(), color = palette.text, size = 14.5.sp, weight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (!member.enabled) TagLabel(Loc.t("已停用", "Off"), "host")
            }
            AppText(
                "#${member.groupName} · ${MemberConstants.engineName(member.agentKind)} · @${member.handle}",
                color = palette.text3,
                size = 11.5.sp,
                fontFamily = FontFamily.Monospace,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        UiIcon("ellipsis", 16.dp, palette.text3)
    }
}

@Composable
private fun ContactsFallbackMemberRow(member: MemberView, state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier.fillMaxWidth().tap { vm.openDmChat(member.key) }.padding(horizontal = 12.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(11.dp),
    ) {
        Avatar("dm", member.key, 46.dp, state, modelOverride = member)
        Column(Modifier.weight(1f)) {
            AppText(member.name, color = palette.text, size = 15.sp, weight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
            AppText("${ChatFormat.modelDisplay(member.model).ifEmpty { member.agent }} · @${member.handle}", color = palette.text3, size = 12.sp, fontFamily = FontFamily.Monospace)
        }
        UiIcon("message", 16.dp, palette.text3)
    }
}

/** Upgraded member grid inside GroupInfoSheet with + Add Member and quick actions. */
@Composable
fun GroupMembersManagementSection(state: ChatUiState, group: GroupDto, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val mgmt = state.memberMgmt
    val details = mgmt.membersOfGroup(group.id)

    Row(
        modifier = Modifier.fillMaxWidth().padding(start = 18.dp, end = 18.dp, top = 12.dp, bottom = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        AppText(Loc.t("群成员", "Members"), color = palette.text3, size = 12.sp, weight = FontWeight.SemiBold, modifier = Modifier.weight(1f))
        AppText(
            Loc.t("+ 添加成员", "+ Add member"),
            color = palette.primary,
            size = 12.5.sp,
            weight = FontWeight.SemiBold,
            modifier = Modifier.testTag("group-add-member").tap {
                vm.memberActions.openSheet(MemberSheetState.AddMemberMode(group.id))
            },
        )
    }

    Column(Modifier.fillMaxWidth().padding(start = 14.dp, end = 14.dp, bottom = 4.dp)) {
        if (details.isNotEmpty()) {
            details.chunked(4).forEach { row ->
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    row.forEach { mem ->
                        val memberKey = ChatKeys.memberKey(
                            mem.groupId,
                            MemberDto(id = mem.id, profileId = mem.profileId, handle = mem.handle, remote = mem.remote, enabled = mem.enabled),
                        )
                        val preview = MemberView(
                            key = memberKey,
                            profile = mem.profileId,
                            group = mem.groupId,
                            id = mem.id,
                            avatar = mem.avatar,
                            agent = mem.agentKind,
                            name = mem.label(),
                            handle = mem.handle,
                            host = MemberConstants.envLabel(mem.remote),
                            model = mem.model,
                            enabled = mem.enabled,
                        )
                        Column(
                            modifier = Modifier
                                .weight(1f)
                                .testTag("group-member-$memberKey")
                                .tap {
                                    vm.memberActions.openSheet(MemberSheetState.MemberQuickActions(mem.id, mem.groupId))
                                }
                                .padding(vertical = 6.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                        ) {
                            Box {
                                Avatar(
                                    "dm",
                                    preview.key,
                                    44.dp,
                                    state,
                                    modelOverride = preview,
                                    modifier = Modifier.alpha(if (mem.enabled) 1f else 0.4f),
                                )
                                if (mem.profileId.isNotEmpty()) {
                                    Box(
                                        modifier = Modifier
                                            .align(Alignment.BottomEnd)
                                            .size(14.dp)
                                            .clip(RoundedCornerShape(7.dp))
                                            .background(palette.primary)
                                            .border(1.dp, palette.surface, RoundedCornerShape(7.dp)),
                                        contentAlignment = Alignment.Center,
                                    ) {
                                        UiIcon("link", 8.dp, palette.onPrimary)
                                    }
                                }
                            }
                            AppText(
                                mem.label(),
                                color = if (mem.enabled) palette.text2 else palette.text3,
                                size = 11.sp,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                textAlign = TextAlign.Center,
                                modifier = Modifier.padding(top = 6.dp),
                            )
                            if (!mem.enabled) {
                                AppText(
                                    Loc.t("已停用", "Disabled"),
                                    color = palette.text3,
                                    size = 9.5.sp,
                                    maxLines = 1,
                                    modifier = Modifier.padding(top = 1.dp).testTag("member-disabled-$memberKey"),
                                )
                            }
                        }
                    }
                    repeat(4 - row.size) { Spacer(Modifier.weight(1f)) }
                }
            }
        } else {
            group.memberKeys.chunked(4).forEach { row ->
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    row.forEach { key ->
                        val member = ChatHelpers.memberOf(state, key)
                        Column(
                            modifier = Modifier
                                .weight(1f)
                                .testTag("group-member-${member.key}")
                                .tap(enabled = member.enabled) { vm.openDmChat(key) }
                                .padding(vertical = 6.dp),
                            horizontalAlignment = Alignment.CenterHorizontally,
                        ) {
                            Avatar(
                                "dm",
                                key,
                                44.dp,
                                state,
                                modelOverride = member,
                                modifier = Modifier.alpha(if (member.enabled) 1f else 0.4f),
                            )
                            AppText(
                                member.name,
                                color = if (member.enabled) palette.text2 else palette.text3,
                                size = 11.sp,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                textAlign = TextAlign.Center,
                                modifier = Modifier.padding(top = 6.dp),
                            )
                            if (!member.enabled) {
                                AppText(
                                    Loc.t("已停用", "Disabled"),
                                    color = palette.text3,
                                    size = 9.5.sp,
                                    maxLines = 1,
                                    modifier = Modifier.padding(top = 1.dp).testTag("member-disabled-${member.key}"),
                                )
                            }
                        }
                    }
                    repeat(4 - row.size) { Spacer(Modifier.weight(1f)) }
                }
            }
        }
    }
}

/** Global host rendered above screens & OverlayHost in ChatApp. */
@Composable
fun MemberManagementOverlayHost(state: ChatUiState, vm: ChatViewModel) {
    val mgmt = state.memberMgmt
    val actions = vm.memberActions
    when (val sheet = mgmt.sheet) {
        MemberSheetState.None -> Unit
        is MemberSheetState.SyncConfirm -> SyncConfirmSheet(
            preview = sheet.preview,
            busy = mgmt.busy,
            onDismiss = actions::closeSheet,
            onConfirm = actions::confirmSync,
        )
        is MemberSheetState.AddMemberMode -> MgmtSheetContainer(
            title = Loc.t("添加成员", "Add member"),
            subtitle = Loc.t("选择添加方式", "Choose how to add"),
            onDismiss = actions::closeSheet,
        ) {
            MgmtSheetRow(Loc.t("从全局档案加入（关联同步）", "From global profile (linked)"), "link") {
                actions.openSheet(MemberSheetState.PickProfileToAdd(sheet.groupId))
            }
            MgmtSheetRow(Loc.t("复用已有群成员（独立复制）", "Reuse existing member (copy)"), "copy") {
                actions.openSheet(MemberSheetState.PickMemberToReuse(sheet.groupId))
            }
            MgmtSheetRow(Loc.t("新建独立成员", "Create independent member"), "plus") {
                actions.openAddMember(sheet.groupId)
            }
        }
        is MemberSheetState.PickProfileToAdd -> MgmtSheetContainer(
            title = Loc.t("选择全局档案", "Choose profile"),
            subtitle = Loc.t("加入后将与档案关联同步", "Joins linked to the profile"),
            onDismiss = actions::closeSheet,
        ) {
            if (mgmt.profiles.isEmpty()) {
                MgmtEmptyHint(Loc.t("暂无全局档案", "No global profiles"))
            } else {
                mgmt.profiles.forEach { prof ->
                    MgmtEntityRow(
                        title = prof.name,
                        subtitle = "${MemberConstants.envLabel(prof.remote)} · ${MemberConstants.engineName(prof.agentKind)}",
                    ) { actions.openAddMemberFromProfile(sheet.groupId, prof) }
                }
            }
        }
        is MemberSheetState.PickMemberToReuse -> MgmtSheetContainer(
            title = Loc.t("复用已有群成员", "Reuse existing member"),
            subtitle = Loc.t("复制为独立成员，不关联原档案", "Copied independently without profile link"),
            onDismiss = actions::closeSheet,
        ) {
            val candidates = mgmt.members.filterNot { it.isDm() }
            if (candidates.isEmpty()) {
                MgmtEmptyHint(Loc.t("暂无可复用成员", "No members to reuse"))
            } else {
                candidates.forEach { mem ->
                    MgmtEntityRow(
                        title = "${mem.label()} (@${mem.handle})",
                        subtitle = "#${mem.groupName} · ${MemberConstants.engineName(mem.agentKind)}",
                    ) { actions.openReuseMember(sheet.groupId, mem) }
                }
            }
        }
        is MemberSheetState.MemberQuickActions -> {
            val mem = mgmt.memberById(sheet.memberId, sheet.groupId) ?: return
            MgmtSheetContainer(
                title = mem.label(),
                subtitle = "@${mem.handle} · ${MemberConstants.envLabel(mem.remote)} · ${MemberConstants.engineName(mem.agentKind)}",
                onDismiss = actions::closeSheet,
            ) {
                if (mem.enabled) {
                    MgmtSheetRow(Loc.t("发私聊", "Send DM"), "message") {
                        if (mem.profileId.isNotEmpty()) actions.openDmByProfile(mem.profileId)
                        else {
                            actions.closeSheet()
                            vm.openDM(ChatKeys.memberKey(mem.groupId, MemberDto(id = mem.id, handle = mem.handle, remote = mem.remote, enabled = mem.enabled)))
                        }
                    }
                }
                MgmtSheetRow(Loc.t("编辑成员", "Edit member"), "pencil") {
                    actions.openEditMember(mem)
                }
                MgmtSheetRow(
                    if (mem.enabled) Loc.t("停用成员", "Disable member") else Loc.t("启用成员", "Enable member"),
                    if (mem.enabled) "pause" else "play",
                ) { actions.toggleMemberEnabled(mem) }
                MgmtSheetRow(Loc.t("复制到本群或其他群…", "Copy to group…"), "copy") {
                    actions.openSheet(MemberSheetState.CopyMemberToGroup(mem.id, mem.groupId))
                }
                if (mem.profileId.isEmpty()) {
                    MgmtSheetRow(Loc.t("存为全局档案", "Save as global profile"), "link") {
                        actions.promoteMember(mem)
                    }
                }
                MgmtSheetRow(Loc.t("重置会话", "Reset session"), "rotate-back") {
                    actions.openSheet(MemberSheetState.ResetMemberConfirm(mem.groupId, mem.id, "", mem.label()))
                }
                if (!mem.isDm()) {
                    MgmtSheetRow(Loc.t("移除成员", "Remove member"), "trash", danger = true) {
                        actions.openSheet(MemberSheetState.DeleteMemberConfirm(mem.id, mem.groupId, mem.label()))
                    }
                }
            }
        }
        is MemberSheetState.CopyMemberToGroup -> {
            val src = mgmt.memberById(sheet.sourceMemberId, sheet.sourceGroupId) ?: return
            MgmtSheetContainer(
                title = Loc.t("复制「${src.label()}」到…", "Copy \"${src.label()}\" to…"),
                subtitle = Loc.t("副本配置与会话完全独立", "Copy has independent settings and sessions"),
                onDismiss = actions::closeSheet,
            ) {
                state.groups.filterNot { it.kind == "dm" }.forEach { grp ->
                    val label = if (grp.id == src.groupId) Loc.t("当前群聊副本（#${grp.name}）", "Duplicate in #${grp.name}")
                    else "#${grp.name}"
                    MgmtEntityRow(label, Loc.t("独立复制，不关联原档案", "Independent copy")) {
                        actions.copyMemberToGroup(src, grp.id)
                    }
                }
            }
        }
        is MemberSheetState.JoinGroupPicker -> {
            val prof = mgmt.profileById(sheet.profileId) ?: return
            val joined = mgmt.linkedMembersOfProfile(prof.id).map { it.groupId }.toSet()
            MgmtSheetContainer(
                title = Loc.t("将「${prof.name}」加入群聊", "Add \"${prof.name}\" to a group"),
                subtitle = Loc.t("关联当前全局档案", "Links to this global profile"),
                onDismiss = actions::closeSheet,
            ) {
                state.groups.filterNot { it.kind == "dm" }.forEach { grp ->
                    val already = grp.id in joined
                    MgmtEntityRow(
                        title = "#${grp.name}",
                        subtitle = if (already) Loc.t("已加入", "Joined") else Loc.t("点击加入", "Tap to join"),
                        enabled = !already,
                    ) { actions.joinProfileToGroup(prof.id, grp.id) }
                }
            }
        }
        is MemberSheetState.DeleteProfileConfirm -> MgmtConfirmDialog(
            title = Loc.t("删除机器人档案？", "Delete bot profile?"),
            detail = Loc.t(
                "确认删除「${sheet.profileName}」？已加入群聊的成员将保留独立配置副本。",
                "Delete \"${sheet.profileName}\"? Members in groups keep their own independent copies.",
            ),
            confirmText = Loc.t("删除", "Delete"),
            busy = mgmt.busy,
            onDismiss = actions::closeSheet,
            onConfirm = { actions.deleteProfile(sheet.profileId) },
        )
        is MemberSheetState.DeleteMemberConfirm -> MgmtConfirmDialog(
            title = Loc.t("移除成员？", "Remove member?"),
            detail = Loc.t(
                "确认将「${sheet.memberName}」移出群聊？",
                "Remove \"${sheet.memberName}\" from this group?",
            ),
            confirmText = Loc.t("移除", "Remove"),
            busy = mgmt.busy,
            onDismiss = actions::closeSheet,
            onConfirm = { actions.deleteMember(sheet.groupId, sheet.memberId) },
        )
        is MemberSheetState.ResetMemberConfirm -> MgmtConfirmDialog(
            title = Loc.t("重置会话？", "Reset session?"),
            detail = Loc.t(
                "将清空「${sheet.label}」的当前会话上下文，下次对话从空白开始。",
                "Clears the current session context for \"${sheet.label}\".",
            ),
            confirmText = Loc.t("重置", "Reset"),
            busy = mgmt.busy,
            onDismiss = actions::closeSheet,
            onConfirm = { actions.confirmResetMember(sheet.groupId, sheet.memberId, sheet.profileId) },
        )
        is MemberSheetState.ManageProfileLinks -> {
            val profile = mgmt.profileById(sheet.profileId) ?: return
            val linked = mgmt.linkedMembersOfProfile(sheet.profileId)
            val groupCount = linked.count { !it.isDm() }
            val hasDm = linked.any { it.isDm() }
            val linkSummary = when {
                groupCount > 0 && hasDm -> Loc.t("已关联 $groupCount 个群聊及私聊", "Linked to $groupCount groups & chats")
                hasDm -> Loc.t("已关联私聊", "Linked to DM")
                groupCount > 0 -> Loc.t("已关联 $groupCount 个群聊", "Linked to $groupCount groups")
                else -> Loc.t("尚未关联群聊或私聊", "Not linked to any chat yet")
            }
            val overrideKeys = com.codebay.chat.core.SyncPreviewBuilder.profileOverrideKeys(sheet.profileId, mgmt.members)
            val overrideLabels = com.codebay.chat.core.MemberConstants.syncFieldLabels(overrideKeys)
            MgmtSheetContainer(
                title = Loc.t("管理关联", "Manage links"),
                onDismiss = actions::closeSheet,
            ) {
                IosSheetGroupLabel(linkSummary)
                IosInfoRow(
                    Loc.t("单独设置的字段", "Overridden fields"),
                    overrideLabels.joinToString(Loc.t("、", ", ")).ifEmpty { Loc.t("无", "None") },
                )
                if (linked.isNotEmpty()) {
                    HLine(modifier = Modifier.padding(start = 16.dp))
                    IosRow(
                        title = Loc.t("覆盖关联成员", "Overwrite linked members"),
                        modifier = Modifier.testTag("manage-overwrite-linked"),
                        onClick = { actions.requestSyncConfirm(SyncConfirmAction.OverwriteLinked) },
                    )
                    HLine(modifier = Modifier.padding(start = 16.dp))
                    IosRow(
                        title = Loc.t("解除全部关联", "Unlink all"),
                        danger = true,
                        showChevron = false,
                        modifier = Modifier.testTag("manage-unlink-all"),
                        onClick = {
                            actions.openSheet(
                                MemberSheetState.UnlinkAllConfirm(
                                    sheet.profileId,
                                    profile.name,
                                    linked.size,
                                ),
                            )
                        },
                    )
                    IosFootnote(
                        Loc.t(
                            "解除后，成员将不再跟随档案更新。",
                            "Unlinked members will stop following profile updates.",
                        ),
                    )
                }
            }
        }
        is MemberSheetState.ManageMemberLinks -> {
            val editor = mgmt.editor
            MgmtSheetContainer(
                title = Loc.t("管理关联", "Manage links"),
                subtitle = sheet.label.ifBlank { null },
                onDismiss = actions::closeSheet,
            ) {
                if (editor != null && editor.overrides.isNotEmpty()) {
                    IosRow(
                        title = Loc.t("恢复跟随档案", "Follow profile"),
                        modifier = Modifier.testTag("manage-member-follow"),
                        onClick = { actions.requestSyncConfirm(SyncConfirmAction.FollowProfile) },
                    )
                    HLine(modifier = Modifier.padding(start = 16.dp))
                }
                IosRow(
                    title = Loc.t("写回全局档案", "Save to profile"),
                    modifier = Modifier.testTag("manage-member-push"),
                    onClick = { actions.requestSyncConfirm(SyncConfirmAction.PushProfile) },
                )
                HLine(modifier = Modifier.padding(start = 16.dp))
                IosRow(
                    title = Loc.t("断开关联", "Unlink"),
                    danger = true,
                    showChevron = false,
                    modifier = Modifier.testTag("manage-member-unlink"),
                    onClick = {
                        actions.updateDraft { it.copy(profileId = "", overrides = emptySet()) }
                        actions.closeSheet()
                    },
                )
                IosFootnote(
                    Loc.t(
                        "断开后，成员将保留当前配置并独立维护。",
                        "The member keeps its current settings and is maintained independently.",
                    ),
                )
            }
        }
        is MemberSheetState.UnlinkAllConfirm -> MgmtConfirmDialog(
            title = Loc.t("解除全部关联？", "Unlink all?"),
            detail = Loc.t(
                "将解除「${sheet.profileName}」与 ${sheet.count} 个成员的关联；成员配置与会话保持不变。",
                "Unlink \"${sheet.profileName}\" from ${sheet.count} members. Their settings and sessions stay unchanged.",
            ),
            confirmText = Loc.t("解除全部", "Unlink all"),
            busy = mgmt.busy,
            onDismiss = { actions.openSheet(MemberSheetState.ManageProfileLinks(sheet.profileId)) },
            onConfirm = { actions.unlinkAllProfileMembers(sheet.profileId) },
        )
    }
}

@Composable
internal fun MgmtSheetContainer(
    title: String,
    subtitle: String? = null,
    onDismiss: () -> Unit,
    content: @Composable () -> Unit,
) {
    IosSheet(
        title = title,
        subtitle = subtitle,
        onDismiss = onDismiss,
        maxHeightFraction = 0.82f,
    ) {
        Column(Modifier.fillMaxWidth().padding(vertical = 4.dp)) {
            content()
        }
    }
}

@Composable
internal fun MgmtSheetRow(text: String, icon: String, danger: Boolean = false, onClick: () -> Unit) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .tap(onClick = onClick)
            .padding(horizontal = 18.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        UiIcon(icon, 18.dp, if (danger) palette.red else palette.text)
        AppText(text, color = if (danger) palette.red else palette.text, size = 14.5.sp, weight = FontWeight.Medium)
    }
}

@Composable
private fun MgmtEntityRow(title: String, subtitle: String, enabled: Boolean = true, onClick: () -> Unit) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .alpha(if (enabled) 1f else 0.5f)
            .tap(enabled = enabled, onClick = onClick)
            .padding(horizontal = 18.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        Column(Modifier.weight(1f)) {
            AppText(title, color = palette.text, size = 14.sp, weight = FontWeight.Medium)
            AppText(subtitle, color = palette.text3, size = 12.sp)
        }
        if (enabled) UiIcon("chevron-right", 16.dp, palette.text3)
    }
}

@Composable
private fun MgmtEmptyHint(text: String) {
    val palette = LocalPalette.current
    Row(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 16.dp)) {
        AppText(text, color = palette.text3, size = 13.sp)
    }
}

@Composable
internal fun MgmtConfirmDialog(
    title: String,
    detail: String,
    confirmText: String,
    busy: Boolean,
    onDismiss: () -> Unit,
    onConfirm: () -> Unit,
) {
    val palette = LocalPalette.current
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(palette.scrim)
            .pointerInput(Unit) { detectTapGestures { if (!busy) onDismiss() } }
            .padding(horizontal = 32.dp),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(24.dp))
                .background(palette.surface)
                .border(1.dp, palette.hairline, RoundedCornerShape(24.dp))
                .pointerInput(Unit) { detectTapGestures { } }
                .padding(top = 20.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            AppText(title, color = palette.text, size = 17.sp, weight = FontWeight.SemiBold)
            AppText(detail, color = palette.text2, size = 13.5.sp, lineHeight = 20.sp, textAlign = TextAlign.Center, modifier = Modifier.padding(horizontal = 18.dp, vertical = 10.dp))
            Spacer(Modifier.height(6.dp))
            HLine()
            Row(Modifier.fillMaxWidth()) {
                Box(Modifier.weight(1f).height(46.dp).tap(enabled = !busy) { onDismiss() }, contentAlignment = Alignment.Center) {
                    AppText(Loc.t("取消", "Cancel"), color = palette.text2, size = 15.sp, weight = FontWeight.Medium)
                }
                Box(Modifier.width(1.dp).height(46.dp).background(palette.hairline))
                Box(Modifier.weight(1f).height(46.dp).tap(enabled = !busy) { onConfirm() }, contentAlignment = Alignment.Center) {
                    AppText(if (busy) Loc.t("处理中…", "Working…") else confirmText, color = palette.red, size = 15.sp, weight = FontWeight.SemiBold)
                }
            }
        }
    }
}
