package com.codebay.chat.ui

import androidx.activity.compose.BackHandler
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.AvatarLogic
import com.codebay.chat.core.ChatFormat
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Loc
import com.codebay.chat.core.MemberConstants
import com.codebay.chat.core.MemberSheetState
import com.codebay.chat.core.MemberView

@Composable
fun ProfileDetailScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val mgmt = state.memberMgmt
    val actions = vm.memberActions
    val profile = mgmt.profileById(mgmt.selectedProfileId)
    var menuOpen by remember { mutableStateOf(false) }
    BackHandler(enabled = menuOpen && profile != null) { menuOpen = false }

    Box(Modifier.fillMaxSize().background(palette.grouped).testTag("screen-profile-detail")) {
        Column(Modifier.fillMaxSize()) {
            NavBar(
                title = Loc.t("机器人档案", "Bot profile"),
                subtitle = "",
                onBack = vm::goBack,
                onMenu = { if (profile != null) menuOpen = true },
                backLabel = Loc.t("返回", "Back"),
            )

            if (profile == null) {
                Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
                    AppText(
                        if (mgmt.loading) Loc.t("正在加载档案…", "Loading profile…")
                        else Loc.t("未找到该机器人档案", "Profile not found"),
                        color = palette.text3,
                        size = 14.sp,
                    )
                }
            } else {
                val dmMember = mgmt.dmMemberOfProfile(profile.id)
                val groupLinks = mgmt.linkedMembersOfProfile(profile.id).filterNot { it.isDm() }
                val modelText = buildString {
                    val m = ChatFormat.modelDisplay(profile.model).ifEmpty { Loc.t("默认", "Default") }
                    append(m)
                    val th = ChatFormat.modelDisplay(profile.thoughtLevel)
                    if (th.isNotEmpty()) append(" · ").append(th)
                }
                val ctxText = when {
                    profile.billionContext -> Loc.t("内置上下文引擎", "Built-in context engine")
                    profile.compactPercent > 0 -> Loc.t("自动压缩 ${profile.compactPercent}%", "Auto-compact ${profile.compactPercent}%")
                    else -> Loc.t("关闭自动压缩", "Compaction off")
                }
                val approveText = if (profile.autoApprove) Loc.t("自动审批", "Auto-approve") else Loc.t("手动确认", "Ask before tools")
                val permText = "$approveText · ${MemberConstants.skillModeLabel(profile.skillMode, profile.skills.size)}"
                val avatarModel = MemberView(
                    key = "prof:${profile.id}",
                    profile = profile.id,
                    avatar = profile.avatar,
                    agent = profile.agentKind,
                    name = profile.name,
                    handle = profile.handle,
                    host = MemberConstants.envLabel(profile.remote),
                    model = profile.model,
                )

                LazyColumn(
                    modifier = Modifier.weight(1f).fillMaxWidth(),
                    contentPadding = PaddingValues(bottom = 28.dp),
                ) {
                    // Identity card.
                    item {
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .padding(horizontal = 16.dp, vertical = 14.dp)
                                .clip(RoundedCornerShape(18.dp))
                                .background(palette.surface)
                                .border(1.dp, palette.hairline, RoundedCornerShape(18.dp))
                                .padding(16.dp),
                            verticalArrangement = Arrangement.spacedBy(14.dp),
                        ) {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
                                Avatar("dm", avatarModel.key, 56.dp, state, modelOverride = avatarModel)
                                Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                                    AppText(
                                        profile.name,
                                        color = palette.text,
                                        size = 19.sp,
                                        weight = FontWeight.Bold,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                    if (profile.handle.isNotEmpty()) {
                                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                                            UiIcon("lock", 12.dp, palette.text3)
                                            AppText(
                                                "@${profile.handle}",
                                                color = palette.text3,
                                                size = 12.sp,
                                                fontFamily = FontFamily.Monospace,
                                            )
                                        }
                                    }
                                    AppText(
                                        listOf(
                                            MemberConstants.envLabel(profile.remote),
                                            MemberConstants.engineName(profile.agentKind),
                                            MemberConstants.memberKindLabel(profile.kind),
                                        ).joinToString(" · "),
                                        color = palette.text2,
                                        size = 12.sp,
                                        maxLines = 1,
                                        overflow = TextOverflow.Ellipsis,
                                    )
                                }
                            }
                            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                                Box(
                                    modifier = Modifier
                                        .weight(1f)
                                        .height(42.dp)
                                        .clip(RoundedCornerShape(12.dp))
                                        .background(palette.primary)
                                        .tap(enabled = !mgmt.busy) { actions.openDmByProfile(profile.id) },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    AppText(
                                        if (dmMember != null) Loc.t("打开私聊", "Open DM") else Loc.t("发私聊", "Message"),
                                        color = palette.onPrimary,
                                        size = 14.5.sp,
                                        weight = FontWeight.SemiBold,
                                    )
                                }
                                Box(
                                    modifier = Modifier
                                        .weight(1f)
                                        .height(42.dp)
                                        .clip(RoundedCornerShape(12.dp))
                                        .background(palette.surface2)
                                        .testTag("profile-detail-edit")
                                        .tap { actions.openEditProfile(profile, state.screen) },
                                    contentAlignment = Alignment.Center,
                                ) {
                                    AppText(Loc.t("编辑", "Edit"), color = palette.text, size = 14.5.sp, weight = FontWeight.SemiBold)
                                }
                            }
                        }
                    }

                    // Config summary card.
                    item {
                        SectionLabel(Loc.t("配置摘要", "Configuration"))
                        ListCard {
                            ProfileInfoRow(Loc.t("工作目录", "Working dir"), profile.workDir.ifEmpty { "—" }, mono = true)
                            HLine(modifier = Modifier.padding(start = 14.dp))
                            ProfileInfoRow(Loc.t("模型与推理", "Model & effort"), modelText, mono = true)
                            HLine(modifier = Modifier.padding(start = 14.dp))
                            ProfileInfoRow(Loc.t("上下文", "Context"), ctxText)
                            HLine(modifier = Modifier.padding(start = 14.dp))
                            ProfileInfoRow(Loc.t("权限与技能", "Permissions"), permText)
                        }
                    }

                    // Role & persona.
                    item {
                        SectionLabel(Loc.t("职责与指令", "Role & instructions"))
                        ListCard {
                            Column(Modifier.fillMaxWidth().padding(14.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
                                AppText(
                                    profile.role.trim().ifEmpty { Loc.t("暂未填写职责说明。", "No role description yet.") },
                                    color = if (profile.role.isBlank()) palette.text3 else palette.text,
                                    size = 13.5.sp,
                                    lineHeight = 20.sp,
                                )
                                if (profile.persona.isNotBlank()) {
                                    Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                                        Box(Modifier.width(2.dp).height(36.dp).background(palette.line))
                                        AppText(
                                            profile.persona.trim(),
                                            color = palette.text2,
                                            size = 12.5.sp,
                                            lineHeight = 18.sp,
                                            modifier = Modifier.weight(1f),
                                        )
                                    }
                                }
                                if (profile.skills.isNotEmpty()) {
                                    val label = if (mgmt.profileSkillsExpanded) Loc.t("收起技能", "Hide skills")
                                    else Loc.t("查看已关联技能 (${profile.skills.size})", "Show linked skills (${profile.skills.size})")
                                    AppText(
                                        label,
                                        color = palette.primary,
                                        size = 12.5.sp,
                                        weight = FontWeight.Medium,
                                        modifier = Modifier.tap { actions.toggleProfileSkills() },
                                    )
                                    if (mgmt.profileSkillsExpanded) {
                                        AppText(
                                            profile.skills.joinToString("  ·  "),
                                            color = palette.text2,
                                            size = 12.sp,
                                            fontFamily = FontFamily.Monospace,
                                            lineHeight = 18.sp,
                                        )
                                    }
                                }
                            }
                        }
                    }

                    // Groups & DM links.
                    item {
                        Row(
                            modifier = Modifier.fillMaxWidth().padding(start = 18.dp, end = 18.dp, top = 16.dp, bottom = 6.dp),
                            verticalAlignment = Alignment.CenterVertically,
                        ) {
                            AppText(
                                Loc.t("已加入群聊", "Groups & chats"),
                                color = palette.text3,
                                size = 12.sp,
                                weight = FontWeight.SemiBold,
                                modifier = Modifier.weight(1f),
                            )
                            AppText(
                                Loc.t("+ 加入群聊", "+ Add to group"),
                                color = palette.primary,
                                size = 12.5.sp,
                                weight = FontWeight.SemiBold,
                                modifier = Modifier.tap { actions.openSheet(MemberSheetState.JoinGroupPicker(profile.id)) },
                            )
                        }
                        ListCard {
                            if (dmMember != null) {
                                ProfileLinkRow(
                                    dot = palette.green,
                                    title = Loc.t("私聊 · ${profile.name}", "DM · ${profile.name}"),
                                    subtitle = Loc.t("点击打开会话", "Open chat"),
                                    warning = false,
                                    onOpen = { actions.openDmByProfile(profile.id) },
                                    onAction = {
                                        actions.openSheet(
                                            MemberSheetState.ResetMemberConfirm("", "", profile.id, profile.name),
                                        )
                                    },
                                    actionIcon = "rotate-back",
                                )
                                if (groupLinks.isNotEmpty()) HLine(modifier = Modifier.padding(start = 34.dp))
                            }
                            if (groupLinks.isEmpty()) {
                                Row(Modifier.fillMaxWidth().padding(14.dp)) {
                                    AppText(Loc.t("尚未加入任何群聊", "Not in any group chats yet"), color = palette.text3, size = 12.5.sp)
                                }
                            } else {
                                groupLinks.forEachIndexed { idx, mem ->
                                    if (idx > 0) HLine(modifier = Modifier.padding(start = 34.dp))
                                    val dotHex = AvatarLogic.paletteColor(AvatarLogic.paletteIndex(mem.groupId))
                                    val note = MemberConstants.overrideSummary(mem.profileOverrides)
                                    ProfileLinkRow(
                                        dot = Color(0xff000000L or dotHex),
                                        title = mem.groupName.ifEmpty { mem.groupId },
                                        subtitle = note.ifEmpty { "@${mem.handle}" },
                                        warning = note.isNotEmpty(),
                                        onOpen = { actions.openGroup(mem.groupId) },
                                        onAction = {
                                            actions.openSheet(
                                                MemberSheetState.DeleteMemberConfirm(mem.id, mem.groupId, "${mem.label()} · #${mem.groupName}"),
                                            )
                                        },
                                        actionIcon = "xmark",
                                    )
                                }
                            }
                        }
                    }
                }
            }
        }

        if (menuOpen && profile != null) {
            ProfileMoreActionsSheet(
                hasDmMember = mgmt.dmMemberOfProfile(profile.id) != null,
                onDismiss = { menuOpen = false },
                onDuplicate = {
                    menuOpen = false
                    actions.duplicateProfile(profile.id, switchEditor = false)
                },
                onJoinGroup = {
                    menuOpen = false
                    actions.openSheet(MemberSheetState.JoinGroupPicker(profile.id))
                },
                onResetDm = {
                    menuOpen = false
                    actions.openSheet(
                        MemberSheetState.ResetMemberConfirm(
                            groupId = "",
                            memberId = "",
                            profileId = profile.id,
                            label = profile.name,
                        ),
                    )
                },
                onDelete = {
                    menuOpen = false
                    actions.openSheet(MemberSheetState.DeleteProfileConfirm(profile.id, profile.name))
                },
            )
        }
    }
}

@Composable
fun ProfileMoreActionsSheet(
    hasDmMember: Boolean,
    onDismiss: () -> Unit,
    onDuplicate: () -> Unit,
    onJoinGroup: () -> Unit,
    onResetDm: () -> Unit,
    onDelete: () -> Unit,
) {
    MgmtSheetContainer(
        title = Loc.t("更多档案操作", "More actions"),
        onDismiss = onDismiss,
    ) {
        IosRow(
            title = Loc.t("复制为新档案", "Duplicate profile"),
            modifier = Modifier.testTag("profile-more-duplicate"),
            onClick = onDuplicate,
        )
        HLine(modifier = Modifier.padding(start = 16.dp))
        IosRow(
            title = Loc.t("加入群聊…", "Add to group…"),
            modifier = Modifier.testTag("profile-more-join-group"),
            onClick = onJoinGroup,
        )
        if (hasDmMember) {
            HLine(modifier = Modifier.padding(start = 16.dp))
            IosRow(
                title = Loc.t("重置私聊会话", "Reset DM session"),
                modifier = Modifier.testTag("profile-more-reset-dm"),
                onClick = onResetDm,
            )
        }
        HLine(modifier = Modifier.padding(start = 16.dp))
        IosRow(
            title = Loc.t("删除档案", "Delete profile"),
            danger = true,
            showChevron = false,
            modifier = Modifier.testTag("profile-more-delete"),
            onClick = onDelete,
        )
    }
}

@Composable
private fun ProfileInfoRow(label: String, value: String, mono: Boolean = false) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        AppText(label, color = palette.text3, size = 13.sp)
        Spacer(Modifier.weight(1f))
        AppText(
            value,
            color = palette.text,
            size = 13.sp,
            fontFamily = if (mono) FontFamily.Monospace else null,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun ProfileLinkRow(
    dot: Color,
    title: String,
    subtitle: String,
    warning: Boolean,
    onOpen: () -> Unit,
    onAction: () -> Unit,
    actionIcon: String,
) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .tap(onClick = onOpen)
            .padding(horizontal = 14.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(Modifier.size(8.dp).clip(CircleShape).background(dot))
        Column(Modifier.weight(1f)) {
            AppText(title, color = palette.text, size = 14.sp, weight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (subtitle.isNotEmpty()) {
                AppText(
                    subtitle,
                    color = if (warning) palette.warning else palette.text3,
                    size = 11.5.sp,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.padding(top = 1.dp),
                )
            }
        }
        RoundIconButton(actionIcon, onAction, tint = palette.text3, size = 30.dp, iconSize = 15.dp)
    }
}
