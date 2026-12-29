package com.codebay.chat.ui

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.material3.Switch
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.ChatFormat
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.ChoiceOptionDto
import com.codebay.chat.core.Loc
import com.codebay.chat.core.MemberConstants
import com.codebay.chat.core.MemberDraft
import com.codebay.chat.core.MemberEditorMode
import com.codebay.chat.core.MemberEditorTab
import com.codebay.chat.core.MemberOptionsDto
import com.codebay.chat.core.MemberSheetState
import com.codebay.chat.core.MemberView
import com.codebay.chat.core.SyncConfirmAction
import com.codebay.chat.core.SyncPreviewBuilder
import kotlinx.coroutines.launch

private enum class EditorPicker {
    None,
    Workspace,
    Host,
    Model,
    Thought,
    Permission,
    Compact,
    Avatar,
    Skills,
}

@Composable
fun MemberEditorScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val mgmt = state.memberMgmt
    val draft = mgmt.editor ?: return
    val actions = vm.memberActions
    var activePicker by remember { mutableStateOf(EditorPicker.None) }
    var menuOpen by remember { mutableStateOf(false) }

    val overrideKeys: Set<String> = remember(draft.mode, draft.profileId, draft.overrides, mgmt.members) {
        if (draft.mode.isProfileOnly) SyncPreviewBuilder.profileOverrideKeys(draft.profileId, mgmt.members)
        else draft.overrides
    }

    val title = when (draft.mode) {
        MemberEditorMode.AddMember -> Loc.t("添加成员", "Add member")
        MemberEditorMode.EditMember -> Loc.t("编辑成员", "Edit member")
        MemberEditorMode.CreateProfile -> Loc.t("新建机器人档案", "New bot profile")
        MemberEditorMode.EditProfile -> Loc.t("编辑机器人档案", "Edit bot profile")
    }
    val saveLabel = when {
        draft.saving -> Loc.t("保存中…", "Saving…")
        draft.loadingAvatar -> Loc.t("处理头像中…", "Loading…")
        draft.mode == MemberEditorMode.CreateProfile -> Loc.t("创建档案", "Create")
        draft.mode == MemberEditorMode.EditProfile -> Loc.t("保存档案", "Save")
        draft.mode == MemberEditorMode.EditMember -> Loc.t("保存更新", "Save")
        else -> Loc.t("添加成员", "Add")
    }

    Box(Modifier.fillMaxSize().background(palette.grouped).testTag("screen-member-editor")) {
        Column(Modifier.fillMaxSize()) {
            // Top bar.
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(palette.surface)
                    .padding(horizontal = 8.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                RoundIconButton("xmark", { actions.closeEditor() }, tint = palette.text)
                AppText(
                    title,
                    color = palette.text,
                    size = 17.sp,
                    weight = FontWeight.SemiBold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f).padding(horizontal = 6.dp),
                )
                Box {
                    RoundIconButton("ellipsis", { menuOpen = true }, tint = palette.text)
                    DropdownMenu(expanded = menuOpen, onDismissRequest = { menuOpen = false }) {
                        when (draft.mode) {
                            MemberEditorMode.EditProfile -> {
                                DropdownMenuItem(
                                    text = { AppText(Loc.t("复制为新档案", "Duplicate profile"), color = palette.text) },
                                    onClick = {
                                        menuOpen = false
                                        actions.duplicateProfile(draft.profileId, switchEditor = true)
                                    },
                                )
                                DropdownMenuItem(
                                    text = { AppText(Loc.t("加入群聊…", "Add to group…"), color = palette.text) },
                                    onClick = {
                                        menuOpen = false
                                        actions.openSheet(MemberSheetState.JoinGroupPicker(draft.profileId))
                                    },
                                )
                                DropdownMenuItem(
                                    text = { AppText(Loc.t("重置为已保存", "Reset edits"), color = palette.text) },
                                    onClick = {
                                        menuOpen = false
                                        actions.resetEditor()
                                    },
                                )
                                DropdownMenuItem(
                                    text = { AppText(Loc.t("删除档案", "Delete profile"), color = palette.red) },
                                    onClick = {
                                        menuOpen = false
                                        actions.openSheet(MemberSheetState.DeleteProfileConfirm(draft.profileId, draft.name))
                                    },
                                )
                            }
                            MemberEditorMode.EditMember -> {
                                DropdownMenuItem(
                                    text = { AppText(Loc.t("复制到群聊…", "Copy to group…"), color = palette.text) },
                                    onClick = {
                                        menuOpen = false
                                        actions.openSheet(MemberSheetState.CopyMemberToGroup(draft.memberId, draft.groupId))
                                    },
                                )
                                if (draft.profileId.isEmpty()) {
                                    DropdownMenuItem(
                                        text = { AppText(Loc.t("存为全局档案", "Save as global profile"), color = palette.text) },
                                        onClick = {
                                            menuOpen = false
                                            mgmt.memberById(draft.memberId, draft.groupId)?.let {
                                                actions.promoteMember(it, fromEditor = true)
                                            }
                                        },
                                    )
                                }
                                DropdownMenuItem(
                                    text = { AppText(Loc.t("重置当前会话", "Reset session"), color = palette.text) },
                                    onClick = {
                                        menuOpen = false
                                        actions.openSheet(
                                            MemberSheetState.ResetMemberConfirm(draft.groupId, draft.memberId, "", draft.name),
                                        )
                                    },
                                )
                                DropdownMenuItem(
                                    text = { AppText(Loc.t("重置为已保存", "Reset edits"), color = palette.text) },
                                    onClick = {
                                        menuOpen = false
                                        actions.resetEditor()
                                    },
                                )
                                if (!draft.isDmMember) {
                                    DropdownMenuItem(
                                        text = { AppText(Loc.t("移除成员", "Remove member"), color = palette.red) },
                                        onClick = {
                                            menuOpen = false
                                            actions.openSheet(MemberSheetState.DeleteMemberConfirm(draft.memberId, draft.groupId, draft.name))
                                        },
                                    )
                                }
                            }
                            MemberEditorMode.AddMember -> {
                                DropdownMenuItem(
                                    text = { AppText(Loc.t("从全局档案导入", "Import from profile"), color = palette.text) },
                                    onClick = {
                                        menuOpen = false
                                        actions.openSheet(MemberSheetState.PickProfileToAdd(draft.groupId))
                                    },
                                )
                                DropdownMenuItem(
                                    text = { AppText(Loc.t("复用已有群成员", "Reuse existing member"), color = palette.text) },
                                    onClick = {
                                        menuOpen = false
                                        actions.openSheet(MemberSheetState.PickMemberToReuse(draft.groupId))
                                    },
                                )
                            }
                            MemberEditorMode.CreateProfile -> {
                                DropdownMenuItem(
                                    text = { AppText(Loc.t("重置表单", "Reset form"), color = palette.text) },
                                    onClick = {
                                        menuOpen = false
                                        actions.resetEditor()
                                    },
                                )
                            }
                        }
                    }
                }
                Box(
                    modifier = Modifier
                        .padding(start = 2.dp, end = 6.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .background(if (draft.saving || draft.loadingAvatar) palette.surface2 else palette.primary)
                        .testTag("member-editor-save")
                        .tap(enabled = !draft.saving && !draft.loadingAvatar) { actions.saveEditor() }
                        .padding(horizontal = 12.dp, vertical = 7.dp),
                ) {
                    AppText(
                        saveLabel,
                        color = if (draft.saving || draft.loadingAvatar) palette.text3 else palette.onPrimary,
                        size = 13.5.sp,
                        weight = FontWeight.SemiBold,
                    )
                }
            }
            HLine()

            // Sticky sync status bar.
            if (draft.mode == MemberEditorMode.EditProfile && draft.profileId.isNotEmpty()) {
                val linked = mgmt.linkedMembersOfProfile(draft.profileId)
                val groupCount = linked.count { !it.isDm() }
                val hasDm = linked.any { it.isDm() }
                val summary = when {
                    groupCount > 0 && hasDm -> Loc.t("全局档案 · 已关联 $groupCount 个群聊与私聊", "Global profile · $groupCount groups & DM")
                    hasDm -> Loc.t("全局档案 · 已关联私聊", "Global profile · linked to DM")
                    groupCount > 0 -> Loc.t("全局档案 · 已关联 $groupCount 个群聊", "Global profile · $groupCount groups")
                    else -> Loc.t("全局档案 · 尚未关联群聊或私聊", "Global profile · not linked yet")
                }
                val ovLabels = MemberConstants.syncFieldLabels(overrideKeys)
                val detail = when {
                    linked.isEmpty() -> Loc.t("保存仅更新档案本身。", "Saving updates only this profile.")
                    ovLabels.isNotEmpty() -> Loc.t(
                        "以下字段在部分成员存在本地覆写：${ovLabels.joinToString("、")}",
                        "Locally overridden on some members: ${ovLabels.joinToString(", ")}",
                    )
                    else -> Loc.t("保存后所有关联成员会跟随更新。", "Linked members follow profile changes on save.")
                }
                SyncStatusBar(
                    title = summary,
                    subtitle = detail,
                    actions = if (linked.isNotEmpty()) {
                        listOf(
                            Loc.t("覆盖关联成员", "Overwrite linked") to { actions.requestSyncConfirm(SyncConfirmAction.OverwriteLinked) },
                            Loc.t("解除全部关联", "Unlink all") to { actions.unlinkAllProfileMembers(draft.profileId) },
                        )
                    } else {
                        listOf(Loc.t("发起私聊", "Start DM") to { actions.openDmByProfile(draft.profileId) })
                    },
                )
            } else if (draft.mode == MemberEditorMode.EditMember && draft.profileId.isNotEmpty()) {
                val ovLabels = MemberConstants.syncFieldLabels(draft.overrides)
                val detail = if (ovLabels.isNotEmpty()) {
                    Loc.t("已本地覆写：${ovLabels.joinToString("、")}", "Local overrides: ${ovLabels.joinToString(", ")}")
                } else {
                    Loc.t("全部字段跟随全局档案；修改保存后将成为本地覆写。", "All fields follow the global profile until edited locally.")
                }
                val barActions = buildList {
                    if (draft.overrides.isNotEmpty()) {
                        add(Loc.t("恢复跟随档案", "Follow profile") to { actions.requestSyncConfirm(SyncConfirmAction.FollowProfile) })
                    }
                    add(Loc.t("写回全局档案", "Save to profile") to { actions.requestSyncConfirm(SyncConfirmAction.PushProfile) })
                    add(Loc.t("断开关联", "Unlink") to {
                        actions.updateDraft { it.copy(profileId = "", overrides = emptySet()) }
                    })
                }
                SyncStatusBar(
                    title = Loc.t("同步自全局档案", "Synced from global profile"),
                    subtitle = detail,
                    actions = barActions,
                )
            }

            if (draft.reuseNotice.isNotEmpty()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(palette.primarySoft)
                        .padding(horizontal = 16.dp, vertical = 8.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Box(Modifier.size(6.dp).clip(CircleShape).background(palette.primary))
                    AppText(draft.reuseNotice, color = palette.primary, size = 12.sp, lineHeight = 17.sp)
                }
            }
            if (draft.error.isNotEmpty()) {
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(palette.redSoft)
                        .padding(horizontal = 16.dp, vertical = 8.dp),
                ) {
                    AppText(draft.error, color = palette.red, size = 12.5.sp, lineHeight = 17.sp)
                }
            }

            // Three-segment capsule tabs.
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .background(palette.surface)
                    .padding(horizontal = 14.dp, vertical = 10.dp)
                    .clip(RoundedCornerShape(12.dp))
                    .background(palette.surface2)
                    .padding(3.dp),
                horizontalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                listOf(
                    MemberEditorTab.Environment to Loc.t("环境与引擎", "Environment"),
                    MemberEditorTab.Identity to Loc.t("身份与工种", "Identity"),
                    MemberEditorTab.Duties to Loc.t("职责与技能", "Duties"),
                ).forEach { (tab, label) ->
                    val active = draft.tab == tab
                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .height(34.dp)
                            .clip(RoundedCornerShape(9.dp))
                            .background(if (active) palette.surface else Color.Transparent)
                            .testTag("editor-tab-${tab.name.lowercase()}")
                            .tap { actions.setEditorTab(tab) },
                        contentAlignment = Alignment.Center,
                    ) {
                        AppText(
                            label,
                            color = if (active) palette.text else palette.text2,
                            size = 12.5.sp,
                            weight = if (active) FontWeight.SemiBold else FontWeight.Medium,
                            maxLines = 1,
                        )
                    }
                }
            }
            HLine()

            // Scrollable form body.
            Column(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = 16.dp, vertical = 14.dp),
                verticalArrangement = Arrangement.spacedBy(14.dp),
            ) {
                when (draft.tab) {
                    MemberEditorTab.Environment -> EnvironmentTab(
                        draft = draft,
                        options = mgmt.options,
                        optionsLoading = mgmt.optionsLoading,
                        optionsRefreshing = mgmt.optionsRefreshing,
                        optionsError = mgmt.optionsError,
                        overrideKeys = overrideKeys,
                        onUpdate = actions::updateDraft,
                        onRefresh = actions::refreshOptions,
                        onOpenPicker = { activePicker = it },
                    )
                    MemberEditorTab.Identity -> IdentityTab(
                        state = state,
                        draft = draft,
                        overrideKeys = overrideKeys,
                        onUpdate = actions::updateDraft,
                        onSelectRole = actions::selectRoleKind,
                        onOpenAvatarPicker = { activePicker = EditorPicker.Avatar },
                    )
                    MemberEditorTab.Duties -> DutiesTab(
                        draft = draft,
                        options = mgmt.options,
                        overrideKeys = overrideKeys,
                        onUpdate = actions::updateDraft,
                        onToggleAdvanced = actions::toggleEditorAdvanced,
                        onOpenSkillPicker = { activePicker = EditorPicker.Skills },
                        onRefreshSkills = actions::refreshOptions,
                    )
                }
                Spacer(Modifier.height(18.dp))
            }
        }

        // Editor-local picker sheets.
        when (activePicker) {
            EditorPicker.None -> Unit
            EditorPicker.Workspace -> WorkspacePickerSheet(
                options = mgmt.options,
                selectedRemote = draft.remote,
                selectedPath = draft.workDir,
                onDismiss = { activePicker = EditorPicker.None },
                onSelect = { ws ->
                    actions.updateDraft { it.copy(remote = ws.remote, workDir = ws.path) }
                    activePicker = EditorPicker.None
                },
            )
            EditorPicker.Host -> HostPickerSheet(
                options = mgmt.options,
                currentHost = draft.remote,
                onDismiss = { activePicker = EditorPicker.None },
                onSelect = { host ->
                    actions.updateDraft { it.copy(remote = host) }
                    activePicker = EditorPicker.None
                },
            )
            EditorPicker.Model -> ChoiceInputSheet(
                title = Loc.t("默认模型配置", "Default model"),
                currentValue = draft.model,
                defaultLabel = Loc.t("跟随默认设置", "Use default"),
                choices = mgmt.options?.models.orEmpty(),
                manualPlaceholder = Loc.t("手动输入模型标识", "Enter model identifier"),
                onDismiss = { activePicker = EditorPicker.None },
                onSelect = { value ->
                    actions.updateDraft { it.copy(model = value) }
                    activePicker = EditorPicker.None
                },
            )
            EditorPicker.Thought -> {
                val opts = mgmt.options
                val thoughtChoices = if (draft.model.isNotBlank() && !opts?.modelThoughts?.get(draft.model).isNullOrEmpty()) {
                    opts!!.modelThoughts[draft.model]!!
                } else opts?.thoughts.orEmpty()
                ChoiceInputSheet(
                    title = Loc.t("思考等级", "Thinking level"),
                    currentValue = draft.thoughtLevel,
                    defaultLabel = Loc.t("跟随默认设置", "Use default"),
                    choices = thoughtChoices,
                    manualPlaceholder = Loc.t("手动输入思考等级", "Enter thinking level"),
                    onDismiss = { activePicker = EditorPicker.None },
                    onSelect = { value ->
                        actions.updateDraft { it.copy(thoughtLevel = value) }
                        activePicker = EditorPicker.None
                    },
                )
            }
            EditorPicker.Permission -> PermissionPickerSheet(
                draft = draft,
                modes = mgmt.options?.modes.orEmpty(),
                onDismiss = { activePicker = EditorPicker.None },
                onSelectDefault = {
                    actions.updateDraft { it.copy(permissionMode = "", autoApprove = false) }
                    activePicker = EditorPicker.None
                },
                onSelectAutoApprove = {
                    actions.updateDraft { it.copy(permissionMode = "", autoApprove = true) }
                    activePicker = EditorPicker.None
                },
                onSelectMode = { modeId ->
                    actions.updateDraft { it.copy(permissionMode = modeId, autoApprove = false) }
                    activePicker = EditorPicker.None
                },
            )
            EditorPicker.Compact -> CompactPercentSheet(
                current = draft.compactPercent,
                onDismiss = { activePicker = EditorPicker.None },
                onSelect = { pct ->
                    actions.updateDraft { it.copy(compactPercent = pct) }
                    activePicker = EditorPicker.None
                },
            )
            EditorPicker.Avatar -> AvatarPickerSheet(
                state = state,
                draft = draft,
                onLoadingChange = actions::setAvatarLoading,
                onDismiss = { activePicker = EditorPicker.None },
                onSelect = { key ->
                    actions.updateDraft { it.copy(avatar = key) }
                    activePicker = EditorPicker.None
                },
            )
            EditorPicker.Skills -> SkillPickerSheet(
                options = mgmt.options,
                selectedSkills = draft.skills,
                onRefresh = actions::refreshOptions,
                onDismiss = { activePicker = EditorPicker.None },
                onApply = { skills ->
                    actions.updateDraft { it.copy(skills = MemberConstants.cleanSkills(skills)) }
                    activePicker = EditorPicker.None
                },
            )
        }
    }
}

@Composable
private fun SyncStatusBar(
    title: String,
    subtitle: String,
    actions: List<Pair<String, () -> Unit>>,
) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .background(palette.primarySoft)
            .padding(horizontal = 16.dp, vertical = 10.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        AppText(title, color = palette.primary, size = 12.5.sp, weight = FontWeight.SemiBold)
        AppText(subtitle, color = palette.text2, size = 11.5.sp, lineHeight = 16.sp)
        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            actions.forEach { (label, onClick) ->
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .background(palette.surface)
                        .border(1.dp, palette.primary.copy(alpha = 0.25f), RoundedCornerShape(8.dp))
                        .tap(onClick = onClick)
                        .padding(horizontal = 10.dp, vertical = 6.dp),
                ) {
                    AppText(label, color = palette.primary, size = 12.sp, weight = FontWeight.SemiBold)
                }
            }
        }
    }
}

@Composable
private fun OverrideBadge() {
    val palette = LocalPalette.current
    Box(
        modifier = Modifier
            .clip(RoundedCornerShape(5.dp))
            .background(palette.warningSoft)
            .padding(horizontal = 6.dp, vertical = 2.dp),
    ) {
        AppText(Loc.t("本地覆写", "local override"), color = palette.warning, size = 10.sp, weight = FontWeight.SemiBold)
    }
}

@Composable
private fun FieldLabelRow(label: String, overrideKeys: Set<String>, vararg keys: String) {
    val palette = LocalPalette.current
    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
        AppText(label, color = palette.text2, size = 12.sp, weight = FontWeight.Medium)
        if (keys.any { it in overrideKeys }) OverrideBadge()
    }
}

@Composable
private fun EditorCard(content: @Composable () -> Unit) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(16.dp))
            .background(palette.surface)
            .border(1.dp, palette.hairline, RoundedCornerShape(16.dp))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        content()
    }
}

@Composable
private fun EditorTextInput(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    mono: Boolean = false,
    singleLine: Boolean = true,
    minLines: Int = 1,
) {
    val palette = LocalPalette.current
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(11.dp))
            .background(palette.surface2)
            .padding(horizontal = 12.dp, vertical = if (singleLine) 10.dp else 10.dp),
    ) {
        if (value.isEmpty()) {
            AppText(placeholder, color = palette.text3, size = 13.5.sp)
        }
        BasicTextField(
            value = value,
            onValueChange = onValueChange,
            singleLine = singleLine,
            minLines = minLines,
            textStyle = TextStyle(
                color = palette.text,
                fontSize = 13.5.sp,
                fontFamily = if (mono) FontFamily.Monospace else FontFamily.Default,
                lineHeight = 19.sp,
            ),
            cursorBrush = SolidColor(palette.primary),
            modifier = Modifier.fillMaxWidth(),
        )
    }
}

@Composable
private fun EditorSelectRow(
    label: String,
    value: String,
    overrideKeys: Set<String>,
    vararg keys: String,
    enabled: Boolean = true,
    onClick: () -> Unit,
) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(11.dp))
            .background(palette.surface2)
            .tap(enabled = enabled, onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            FieldLabelRow(label, overrideKeys, *keys)
            AppText(
                value,
                color = if (enabled) palette.text else palette.text3,
                size = 13.5.sp,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
        }
        if (enabled) UiIcon("chevron-right", 16.dp, palette.text3)
    }
}

@Composable
private fun EnvironmentTab(
    draft: MemberDraft,
    options: MemberOptionsDto?,
    optionsLoading: Boolean,
    optionsRefreshing: Boolean,
    optionsError: String,
    overrideKeys: Set<String>,
    onUpdate: ((MemberDraft) -> MemberDraft) -> Unit,
    onRefresh: () -> Unit,
    onOpenPicker: (EditorPicker) -> Unit,
) {
    val palette = LocalPalette.current

    if (!draft.mode.isEditing) {
        EditorCard {
            FieldLabelRow(
                if (draft.mode.isProfileOnly) Loc.t("机器人名称", "Bot name") else Loc.t("成员名称", "Member name"),
                overrideKeys,
                "display_name",
            )
            EditorTextInput(
                value = draft.name,
                onValueChange = { name -> onUpdate { it.copy(name = name) } },
                placeholder = Loc.t("例如：开发主力 / 代码评审", "e.g. Builder / Reviewer"),
            )
            AppText(
                Loc.t("@标识将由系统自动生成且不可修改", "@Handle is auto-generated and immutable"),
                color = palette.text3,
                size = 11.5.sp,
            )
        }
    }

    // Workspace, Host, WorkDir.
    EditorCard {
        Row(verticalAlignment = Alignment.CenterVertically) {
            AppText(Loc.t("工作环境与目录", "Environment & directory"), color = palette.text, size = 14.sp, weight = FontWeight.SemiBold, modifier = Modifier.weight(1f))
            if (!options?.workspaces.isNullOrEmpty()) {
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(8.dp))
                        .background(palette.primarySoft)
                        .tap { onOpenPicker(EditorPicker.Workspace) }
                        .padding(horizontal = 10.dp, vertical = 5.dp),
                ) {
                    AppText(Loc.t("快选工作区", "Workspace"), color = palette.primary, size = 12.sp, weight = FontWeight.SemiBold)
                }
            }
        }
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically) {
                FieldLabelRow(Loc.t("SSH 主机", "SSH host"), overrideKeys, "remote")
                Spacer(Modifier.weight(1f))
                if (draft.remote.isNotBlank()) {
                    AppText(
                        Loc.t("切换本地", "Use local"),
                        color = palette.primary,
                        size = 12.sp,
                        modifier = Modifier.padding(end = 10.dp).tap { onUpdate { it.copy(remote = "") } },
                    )
                }
                if (!options?.hosts.isNullOrEmpty()) {
                    AppText(
                        Loc.t("选择主机", "Pick host"),
                        color = palette.primary,
                        size = 12.sp,
                        modifier = Modifier.tap { onOpenPicker(EditorPicker.Host) },
                    )
                }
            }
            EditorTextInput(
                value = draft.remote,
                onValueChange = { host -> onUpdate { it.copy(remote = host) } },
                placeholder = Loc.t("留空表示本机，或填 dev-server", "Blank for local, or dev-server"),
                mono = true,
            )
        }
        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            FieldLabelRow(Loc.t("项目目录", "Project directory"), overrideKeys, "work_dir")
            EditorTextInput(
                value = draft.workDir,
                onValueChange = { dir -> onUpdate { it.copy(workDir = dir) } },
                placeholder = Loc.t("如 /srv/my-app 或 backend/api", "e.g. /srv/my-app or backend/api"),
                mono = true,
            )
        }
    }

    // 2-column engine grid.
    EditorCard {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            AppText(Loc.t("执行引擎", "Agent engine"), color = palette.text, size = 14.sp, weight = FontWeight.SemiBold)
            if ("agent_kind" in overrideKeys) OverrideBadge()
            Spacer(Modifier.weight(1f))
            val statusText = when {
                optionsLoading -> Loc.t("检测中…", "Checking…")
                options?.enginesCached == true -> Loc.t("已缓存", "Cached")
                else -> ""
            }
            if (statusText.isNotEmpty()) AppText(statusText, color = palette.text3, size = 11.5.sp)
        }
        val engineMap = options?.engines?.associateBy { it.kind }.orEmpty()
        MemberConstants.builtinEngines.chunked(2).forEach { pair ->
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                pair.forEach { info ->
                    val selected = draft.agentKind == info.kind
                    val installed = engineMap[info.kind]?.installed
                    val iconFile = com.codebay.chat.core.AvatarLogic.agentIconName(info.kind)
                    Column(
                        modifier = Modifier
                            .weight(1f)
                            .clip(RoundedCornerShape(12.dp))
                            .background(if (selected) palette.primarySoft else palette.surface2)
                            .border(
                                width = if (selected) 1.5.dp else 1.dp,
                                color = if (selected) palette.primary else palette.hairline,
                                shape = RoundedCornerShape(12.dp),
                            )
                            .tap {
                                onUpdate { d ->
                                    if (d.agentKind == info.kind) d
                                    else d.copy(agentKind = info.kind, model = "", thoughtLevel = "", permissionMode = "")
                                }
                            }
                            .padding(10.dp),
                        verticalArrangement = Arrangement.spacedBy(4.dp),
                    ) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            AssetIcon("agents/$iconFile.svg", 18.dp, if (installed == false) palette.text3 else palette.text)
                            AppText(
                                info.name,
                                color = if (installed == false) palette.text3 else palette.text,
                                size = 13.sp,
                                weight = FontWeight.SemiBold,
                                maxLines = 1,
                                overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f),
                            )
                            if (selected) UiIcon("check", 14.dp, palette.primary)
                        }
                        AppText(
                            when {
                                installed == false -> Loc.t("未检测到安装", "Not installed")
                                else -> Loc.t(info.zhDesc, info.enDesc)
                            },
                            color = palette.text3,
                            size = 11.sp,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                if (pair.size == 1) Spacer(Modifier.weight(1f))
            }
        }
    }

    // Model, thought, permission, compact, billion-context.
    EditorCard {
        Row(verticalAlignment = Alignment.CenterVertically) {
            AppText(Loc.t("模型与权限", "Model & permissions"), color = palette.text, size = 14.sp, weight = FontWeight.SemiBold, modifier = Modifier.weight(1f))
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(8.dp))
                    .background(palette.surface2)
                    .tap(enabled = !optionsRefreshing && draft.workDir.isNotBlank()) { onRefresh() }
                    .padding(horizontal = 10.dp, vertical = 5.dp),
            ) {
                AppText(
                    if (optionsRefreshing) Loc.t("刷新中…", "Refreshing…") else Loc.t("刷新选项", "Refresh"),
                    color = if (optionsRefreshing || draft.workDir.isBlank()) palette.text3 else palette.primary,
                    size = 12.sp,
                    weight = FontWeight.SemiBold,
                )
            }
        }

        val modelLabel = ChatFormat.modelDisplay(draft.model).ifEmpty { Loc.t("跟随默认设置", "Use default") }
        EditorSelectRow(Loc.t("默认模型配置", "Default model"), modelLabel, overrideKeys, "model") {
            onOpenPicker(EditorPicker.Model)
        }
        val thoughtLabel = ChatFormat.modelDisplay(draft.thoughtLevel).ifEmpty { Loc.t("跟随默认设置", "Use default") }
        EditorSelectRow(Loc.t("思考等级", "Thinking level"), thoughtLabel, overrideKeys, "thought_level") {
            onOpenPicker(EditorPicker.Thought)
        }
        val permLabel = when {
            draft.permissionMode.isNotEmpty() -> {
                val match = options?.modes?.firstOrNull { it.value == draft.permissionMode }
                MemberConstants.permissionModeLabel(draft.permissionMode, match?.name.orEmpty())
            }
            draft.autoApprove -> Loc.t("自动放行单次工具调用", "Auto-approve tool calls")
            else -> Loc.t("跟随默认设置", "Use default")
        }
        EditorSelectRow(Loc.t("运行权限模式", "Permission mode"), permLabel, overrideKeys, "permission_mode", "auto_approve") {
            onOpenPicker(EditorPicker.Permission)
        }
        val compactLabel = if (draft.billionContext) Loc.t("由上下文引擎接管", "Managed by context engine")
        else MemberConstants.compactPercentLabel(draft.compactPercent)
        EditorSelectRow(
            Loc.t("自动压缩上下文", "Auto-compact context"),
            compactLabel,
            overrideKeys,
            "compact_percent",
            enabled = !draft.billionContext,
        ) {
            onOpenPicker(EditorPicker.Compact)
        }

        // Long context / billion-context switch.
        val bili = options?.bili
        val biliSub = when {
            bili?.unknown == true -> Loc.t("远端机器上下文引擎状态未知，可在电脑端机器设置查看", "Remote context-engine status is unknown; check on desktop")
            bili?.contextEngine == "builtin" -> Loc.t("使用内置引擎折叠历史，容量不足时可用 /compact 兜底", "Uses built-in folding with /compact fallback")
            bili?.effectiveReady == true -> Loc.t("使用已安装的 billion-context 代理增量折叠历史", "Uses billion-context proxy for incremental folding")
            else -> Loc.t("请在电脑机器设置中选择内置引擎，或安装 billion-context", "Select built-in engine or install billion-context on desktop")
        }
        Row(
            modifier = Modifier.fillMaxWidth().padding(top = 2.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                FieldLabelRow(Loc.t("超长上下文 (billion-context)", "Long context"), overrideKeys, "billion_context")
                AppText(
                    biliSub,
                    color = if (draft.billionContext && bili?.unknown == false && !bili.effectiveReady) palette.warning else palette.text3,
                    size = 11.5.sp,
                    lineHeight = 16.sp,
                )
            }
            Switch(
                checked = draft.billionContext,
                onCheckedChange = { checked -> onUpdate { it.copy(billionContext = checked) } },
            )
        }

        if (optionsError.isNotEmpty()) {
            AppText(optionsError, color = palette.warning, size = 11.5.sp)
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun IdentityTab(
    state: ChatUiState,
    draft: MemberDraft,
    overrideKeys: Set<String>,
    onUpdate: ((MemberDraft) -> MemberDraft) -> Unit,
    onSelectRole: (String) -> Unit,
    onOpenAvatarPicker: () -> Unit,
) {
    val palette = LocalPalette.current
    val avatarModel = MemberView(
        key = "draft-avatar",
        avatar = draft.avatar,
        agent = draft.agentKind,
        name = draft.name.ifEmpty { "?" },
    )

    EditorCard {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(14.dp)) {
            Box(Modifier.tap(onClick = onOpenAvatarPicker)) {
                Avatar("dm", "draft-avatar", 60.dp, state, modelOverride = avatarModel)
            }
            Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                FieldLabelRow(Loc.t("头像", "Avatar"), overrideKeys, "avatar")
                AppText(
                    if (draft.loadingAvatar) Loc.t("正在裁切压缩头像…", "Processing photo…")
                    else Loc.t("点击更换内置头像或上传相册图片", "Tap to choose preset or album photo"),
                    color = palette.text3,
                    size = 12.sp,
                )
            }
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(8.dp))
                    .background(palette.primarySoft)
                    .tap(onClick = onOpenAvatarPicker)
                    .padding(horizontal = 10.dp, vertical = 6.dp),
            ) {
                AppText(Loc.t("更换", "Change"), color = palette.primary, size = 12.sp, weight = FontWeight.SemiBold)
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            AppText(Loc.t("@标识 · 系统生成（不可修改）", "@Handle · auto-generated (immutable)"), color = palette.text2, size = 12.sp, weight = FontWeight.Medium)
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(11.dp))
                    .background(palette.surface2)
                    .border(1.dp, palette.hairline, RoundedCornerShape(11.dp))
                    .padding(horizontal = 12.dp, vertical = 11.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                UiIcon("lock", 14.dp, palette.text3)
                val text = if (draft.mode.isEditing && draft.originalHandle.isNotEmpty()) "@${draft.originalHandle}"
                else Loc.t("保存后自动生成", "Generated on save")
                AppText(
                    text,
                    color = if (draft.mode.isEditing && draft.originalHandle.isNotEmpty()) palette.text else palette.text3,
                    size = 13.5.sp,
                    fontFamily = FontFamily.Monospace,
                )
            }
        }

        Column(verticalArrangement = Arrangement.spacedBy(6.dp)) {
            FieldLabelRow(Loc.t("显示名", "Display name"), overrideKeys, "display_name")
            EditorTextInput(
                value = draft.name,
                onValueChange = { v -> onUpdate { it.copy(name = v) } },
                placeholder = Loc.t("如 开发主力 / 代码评审", "e.g. Builder / Reviewer"),
            )
        }
    }

    EditorCard {
        FieldLabelRow(Loc.t("工种 · 决定默认模型与分工", "Trade"), overrideKeys, "role_kind")
        FlowRow(
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            MemberConstants.builtinRoles.forEach { role ->
                val active = draft.roleKind == role.key
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(9.dp))
                        .background(if (active) palette.primarySoft else palette.surface2)
                        .border(1.dp, if (active) palette.primary else palette.hairline, RoundedCornerShape(9.dp))
                        .tap { onSelectRole(role.key) }
                        .padding(horizontal = 12.dp, vertical = 7.dp),
                ) {
                    AppText(
                        Loc.t(role.zhLabel, role.enLabel),
                        color = if (active) palette.primary else palette.text,
                        size = 12.5.sp,
                        weight = if (active) FontWeight.SemiBold else FontWeight.Medium,
                    )
                }
            }
            if (draft.roleKind.isNotBlank() && MemberConstants.builtinRoles.none { it.key == draft.roleKind }) {
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(9.dp))
                        .background(palette.primarySoft)
                        .border(1.dp, palette.primary, RoundedCornerShape(9.dp))
                        .padding(horizontal = 12.dp, vertical = 7.dp),
                ) {
                    AppText(draft.roleKind, color = palette.primary, size = 12.5.sp, weight = FontWeight.SemiBold)
                }
            }
        }
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Box(Modifier.weight(1f)) {
                EditorTextInput(
                    value = draft.customRoleInput,
                    onValueChange = { v -> onUpdate { it.copy(customRoleInput = v) } },
                    placeholder = Loc.t("自定义工种，如 编译验证", "Custom trade"),
                )
            }
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(10.dp))
                    .background(palette.primarySoft)
                    .tap {
                        val custom = draft.customRoleInput.trim()
                        if (custom.isNotEmpty()) onUpdate { it.copy(roleKind = custom, customRoleInput = "") }
                    }
                    .padding(horizontal = 12.dp, vertical = 10.dp),
            ) {
                AppText(Loc.t("添加", "Add"), color = palette.primary, size = 13.sp, weight = FontWeight.SemiBold)
            }
        }
        AppText(
            Loc.t("此类活通常用：${MemberConstants.roleHint(draft.roleKind)}", "Usually wants: ${MemberConstants.roleHint(draft.roleKind)}"),
            color = palette.text3,
            size = 11.5.sp,
        )
    }

    EditorCard {
        FieldLabelRow(Loc.t("成员类型", "Member type"), overrideKeys, "kind")
        listOf("exec", "design", "judge").forEach { mk ->
            val active = MemberConstants.normalizeMemberKind(draft.kind) == mk
            val accent = when (mk) {
                "judge" -> palette.primary
                "design" -> Color(0xFF0096B4)
                else -> palette.green
            }
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(12.dp))
                    .background(if (active) accent.copy(alpha = 0.10f) else palette.surface2)
                    .border(if (active) 1.5.dp else 1.dp, if (active) accent else palette.hairline, RoundedCornerShape(12.dp))
                    .tap { onUpdate { it.copy(kind = mk) } }
                    .padding(12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    modifier = Modifier
                        .size(16.dp)
                        .clip(CircleShape)
                        .border(1.5.dp, if (active) accent else palette.text3, CircleShape),
                    contentAlignment = Alignment.Center,
                ) {
                    if (active) Box(Modifier.size(7.dp).clip(CircleShape).background(accent))
                }
                Column(Modifier.weight(1f)) {
                    AppText(MemberConstants.memberKindLabel(mk), color = palette.text, size = 13.5.sp, weight = FontWeight.SemiBold)
                    AppText(MemberConstants.memberKindDesc(mk), color = palette.text3, size = 11.5.sp)
                }
            }
        }
        AppText(MemberConstants.memberKindHint(draft.kind), color = palette.text3, size = 11.5.sp, lineHeight = 16.sp)
    }

    if (!draft.mode.isProfileOnly && !draft.isDmMember) {
        EditorCard {
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                Column(Modifier.weight(1f)) {
                    AppText(Loc.t("群内启用", "Enabled in group"), color = palette.text, size = 14.sp, weight = FontWeight.Medium)
                    AppText(Loc.t("停用后不参与本群 @ 分派，仅影响当前群聊", "Channel-local; disabled members are skipped"), color = palette.text3, size = 11.5.sp)
                }
                Switch(
                    checked = draft.enabled,
                    onCheckedChange = { enabled -> onUpdate { it.copy(enabled = enabled) } },
                )
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun DutiesTab(
    draft: MemberDraft,
    options: MemberOptionsDto?,
    overrideKeys: Set<String>,
    onUpdate: ((MemberDraft) -> MemberDraft) -> Unit,
    onToggleAdvanced: () -> Unit,
    onOpenSkillPicker: () -> Unit,
    onRefreshSkills: () -> Unit,
) {
    val palette = LocalPalette.current

    EditorCard {
        FieldLabelRow(Loc.t("职责描述", "Role description"), overrideKeys, "role")
        EditorTextInput(
            value = draft.role,
            onValueChange = { v -> onUpdate { it.copy(role = v) } },
            placeholder = Loc.t("例如：负责编写与重构代码 / 编译验证与排查", "e.g. Code implementation / build verification"),
            singleLine = false,
            minLines = 3,
        )
    }

    EditorCard {
        FieldLabelRow(Loc.t("技能来源", "Skill source"), overrideKeys, "skill_mode", "skills")
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(10.dp))
                .background(palette.surface2)
                .padding(3.dp),
            horizontalArrangement = Arrangement.spacedBy(4.dp),
        ) {
            listOf(
                "auto" to Loc.t("自动发现", "Auto"),
                "manual" to Loc.t("指定技能", "Manual"),
                "off" to Loc.t("不推荐", "Off"),
            ).forEach { (mode, label) ->
                val active = draft.skillMode == mode
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(34.dp)
                        .clip(RoundedCornerShape(8.dp))
                        .background(if (active) palette.surface else Color.Transparent)
                        .tap { onUpdate { it.copy(skillMode = mode) } },
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(
                        label,
                        color = if (active) palette.text else palette.text2,
                        size = 12.5.sp,
                        weight = if (active) FontWeight.SemiBold else FontWeight.Medium,
                    )
                }
            }
        }
        when (draft.skillMode) {
            "off" -> AppText(
                Loc.t("群聊不推荐该成员的技能。Agent 自身工具和权限不变。", "Group recommendations are off. Agent tools stay unchanged."),
                color = palette.text3,
                size = 12.sp,
            )
            "auto" -> {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    AppText(
                        Loc.t("当前环境发现 ${options?.skills?.size ?: 0} 项技能", "${options?.skills?.size ?: 0} skills discovered"),
                        color = palette.text2,
                        size = 12.sp,
                        modifier = Modifier.weight(1f),
                    )
                    AppText(Loc.t("刷新", "Refresh"), color = palette.primary, size = 12.sp, modifier = Modifier.tap(onClick = onRefreshSkills))
                }
                if (!options?.skills.isNullOrEmpty()) {
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        options!!.skills.take(12).forEach { sk ->
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(7.dp))
                                    .background(palette.surface2)
                                    .padding(horizontal = 8.dp, vertical = 4.dp),
                            ) {
                                AppText(sk.name, color = palette.text2, size = 11.sp, fontFamily = FontFamily.Monospace)
                            }
                        }
                    }
                }
            }
            else -> {
                Row(verticalAlignment = Alignment.CenterVertically) {
                    AppText(
                        Loc.t("已指定 ${draft.skills.size} 项技能", "${draft.skills.size} selected"),
                        color = palette.text2,
                        size = 12.sp,
                        modifier = Modifier.weight(1f),
                    )
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(8.dp))
                            .background(palette.primarySoft)
                            .tap(onClick = onOpenSkillPicker)
                            .padding(horizontal = 10.dp, vertical = 5.dp),
                    ) {
                        AppText(Loc.t("选择技能", "Choose skills"), color = palette.primary, size = 12.sp, weight = FontWeight.SemiBold)
                    }
                }
                if (draft.skills.isNotEmpty()) {
                    FlowRow(horizontalArrangement = Arrangement.spacedBy(6.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        draft.skills.forEach { sk ->
                            Row(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(palette.surface2)
                                    .border(1.dp, palette.hairline, RoundedCornerShape(10.dp))
                                    .padding(start = 8.dp, end = 4.dp, top = 4.dp, bottom = 4.dp),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(4.dp),
                            ) {
                                AppText(sk, color = palette.text, size = 11.5.sp, fontFamily = FontFamily.Monospace)
                                UiIcon("xmark", 12.dp, palette.text3, modifier = Modifier.tap {
                                    onUpdate { it.copy(skills = it.skills.filterNot { name -> name.equals(sk, ignoreCase = true) }) }
                                })
                            }
                        }
                    }
                }
            }
        }
    }

    // Collapsible persona / additional instructions.
    EditorCard {
        Row(
            modifier = Modifier.fillMaxWidth().tap(onClick = onToggleAdvanced),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            FieldLabelRow(Loc.t("补充指令（高级）", "Additional instructions"), overrideKeys, "persona")
            Spacer(Modifier.weight(1f))
            AppText(
                if (draft.persona.isNotBlank()) Loc.t("已配置", "Saved") else Loc.t("可选", "Optional"),
                color = palette.text3,
                size = 11.5.sp,
                modifier = Modifier.padding(end = 6.dp),
            )
            UiIcon(if (draft.advancedOpen) "chevron-down" else "chevron-right", 16.dp, palette.text3)
        }
        if (draft.advancedOpen) {
            EditorTextInput(
                value = draft.persona,
                onValueChange = { v -> onUpdate { it.copy(persona = v) } },
                placeholder = Loc.t("例如：列出原始证据，注明还未验证的推测。", "Example: Cite evidence and mark unverified assumptions."),
                singleLine = false,
                minLines = 4,
            )
        }
    }
}

@Composable
private fun PickerSheetFrame(
    title: String,
    fullHeight: Boolean = false,
    onDismiss: () -> Unit,
    content: @Composable ColumnScope.() -> Unit,
) {
    val palette = LocalPalette.current
    BoxWithConstraints(Modifier.fillMaxSize()) {
        val maxH = maxHeight * if (fullHeight) 0.90f else 0.78f
        Box(
            Modifier
                .fillMaxSize()
                .background(palette.scrim)
                .pointerInput(Unit) { detectTapGestures { onDismiss() } },
        )
        Column(
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .fillMaxWidth()
                .heightIn(max = maxH)
                .clip(RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp))
                .background(palette.surface)
                .pointerInput(Unit) { detectTapGestures { } }
                .padding(bottom = 24.dp),
        ) {
            Box(Modifier.fillMaxWidth().padding(top = 8.dp, bottom = 8.dp), contentAlignment = Alignment.Center) {
                Box(Modifier.size(38.dp, 5.dp).clip(RoundedCornerShape(2.dp)).background(palette.line))
            }
            Row(
                modifier = Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                AppText(title, color = palette.text, size = 16.5.sp, weight = FontWeight.SemiBold, modifier = Modifier.weight(1f))
                RoundIconButton("xmark", onDismiss, tint = palette.text3, size = 30.dp, iconSize = 16.dp)
            }
            HLine(modifier = Modifier.padding(top = 6.dp))
            content()
        }
    }
}

@Composable
private fun WorkspacePickerSheet(
    options: MemberOptionsDto?,
    selectedRemote: String,
    selectedPath: String,
    onDismiss: () -> Unit,
    onSelect: (com.codebay.chat.core.WorkspaceOptionDto) -> Unit,
) {
    val palette = LocalPalette.current
    PickerSheetFrame(Loc.t("选择工作区", "Choose workspace"), onDismiss = onDismiss) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(vertical = 6.dp)) {
            options?.workspaces.orEmpty().forEach { ws ->
                val active = ws.remote.equals(selectedRemote, ignoreCase = true) && ws.path.trimEnd('/') == selectedPath.trimEnd('/')
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .background(if (active) palette.primarySoft else Color.Transparent)
                        .tap { onSelect(ws) }
                        .padding(horizontal = 18.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(Modifier.weight(1f)) {
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                            AppText(ws.name, color = palette.text, size = 14.sp, weight = FontWeight.Medium)
                            TagLabel(MemberConstants.envLabel(ws.remote), "host")
                        }
                        AppText(ws.path, color = palette.text3, size = 11.5.sp, fontFamily = FontFamily.Monospace, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                    if (active) UiIcon("check", 16.dp, palette.primary)
                }
            }
        }
    }
}

@Composable
private fun HostPickerSheet(
    options: MemberOptionsDto?,
    currentHost: String,
    onDismiss: () -> Unit,
    onSelect: (String) -> Unit,
) {
    val palette = LocalPalette.current
    PickerSheetFrame(Loc.t("选择执行主机", "Choose host"), onDismiss = onDismiss) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(vertical = 6.dp)) {
            Row(
                modifier = Modifier.fillMaxWidth().tap { onSelect("") }.padding(horizontal = 18.dp, vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                AppText(Loc.t("本机", "Local"), color = palette.text, size = 14.sp, weight = FontWeight.Medium, modifier = Modifier.weight(1f))
                if (currentHost.isBlank()) UiIcon("check", 16.dp, palette.primary)
            }
            options?.hosts.orEmpty().forEach { h ->
                HLine(modifier = Modifier.padding(start = 18.dp))
                Row(
                    modifier = Modifier.fillMaxWidth().tap { onSelect(h.host) }.padding(horizontal = 18.dp, vertical = 12.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Box(Modifier.size(8.dp).clip(CircleShape).background(if (h.connected) palette.green else palette.text3))
                    AppText(h.host, color = palette.text, size = 14.sp, fontFamily = FontFamily.Monospace, modifier = Modifier.weight(1f))
                    if (currentHost == h.host) UiIcon("check", 16.dp, palette.primary)
                }
            }
        }
    }
}

@Composable
private fun ChoiceInputSheet(
    title: String,
    currentValue: String,
    defaultLabel: String,
    choices: List<ChoiceOptionDto>,
    manualPlaceholder: String,
    onDismiss: () -> Unit,
    onSelect: (String) -> Unit,
) {
    val palette = LocalPalette.current
    var manual by remember(currentValue) { mutableStateOf(currentValue) }
    PickerSheetFrame(title, onDismiss = onDismiss) {
        Column(
            modifier = Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 18.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(10.dp))
                    .background(if (currentValue.isEmpty()) palette.primarySoft else palette.surface2)
                    .tap { onSelect("") }
                    .padding(horizontal = 12.dp, vertical = 11.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                AppText(defaultLabel, color = palette.text, size = 14.sp, modifier = Modifier.weight(1f))
                if (currentValue.isEmpty()) UiIcon("check", 16.dp, palette.primary)
            }
            choices.forEach { item ->
                val active = currentValue == item.value
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(if (active) palette.primarySoft else palette.surface2)
                        .tap { onSelect(item.value) }
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                ) {
                    Column(Modifier.weight(1f)) {
                        AppText(item.name, color = palette.text, size = 13.5.sp, weight = FontWeight.Medium)
                        if (item.description.isNotEmpty()) {
                            AppText(item.description, color = palette.text3, size = 11.5.sp, maxLines = 2, overflow = TextOverflow.Ellipsis)
                        }
                    }
                    if (active) UiIcon("check", 16.dp, palette.primary)
                }
            }
            HLine()
            AppText(Loc.t("手动输入兜底", "Manual input"), color = palette.text3, size = 12.sp)
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                Box(Modifier.weight(1f)) {
                    EditorTextInput(manual, { manual = it }, manualPlaceholder, mono = true)
                }
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(10.dp))
                        .background(palette.primary)
                        .tap { onSelect(manual.trim()) }
                        .padding(horizontal = 14.dp, vertical = 10.dp),
                ) {
                    AppText(Loc.t("确定", "Use"), color = palette.onPrimary, size = 13.sp, weight = FontWeight.SemiBold)
                }
            }
        }
    }
}

@Composable
private fun PermissionPickerSheet(
    draft: MemberDraft,
    modes: List<ChoiceOptionDto>,
    onDismiss: () -> Unit,
    onSelectDefault: () -> Unit,
    onSelectAutoApprove: () -> Unit,
    onSelectMode: (String) -> Unit,
) {
    val palette = LocalPalette.current
    PickerSheetFrame(Loc.t("运行权限模式", "Permission mode"), onDismiss = onDismiss) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 18.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            PermissionChoiceItem(Loc.t("跟随默认设置", "Use default"), draft.permissionMode.isEmpty() && !draft.autoApprove, onSelectDefault)
            PermissionChoiceItem(Loc.t("自动放行单次工具调用", "Auto-approve tool calls"), draft.permissionMode.isEmpty() && draft.autoApprove, onSelectAutoApprove)
            modes.forEach { m ->
                PermissionChoiceItem(MemberConstants.permissionModeLabel(m.value, m.name), draft.permissionMode == m.value) {
                    onSelectMode(m.value)
                }
            }
            if (draft.permissionMode.isNotEmpty() && modes.none { it.value == draft.permissionMode }) {
                PermissionChoiceItem(MemberConstants.permissionModeLabel(draft.permissionMode), true) {
                    onSelectMode(draft.permissionMode)
                }
            }
            AppText(
                Loc.t("运行中的权限变更在下轮生效。", "Permission changes during a turn take effect next turn."),
                color = palette.text3,
                size = 11.5.sp,
                modifier = Modifier.padding(top = 4.dp),
            )
        }
    }
}

@Composable
private fun PermissionChoiceItem(label: String, selected: Boolean, onClick: () -> Unit) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(10.dp))
            .background(if (selected) palette.primarySoft else palette.surface2)
            .tap(onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        AppText(label, color = palette.text, size = 14.sp, modifier = Modifier.weight(1f))
        if (selected) UiIcon("check", 16.dp, palette.primary)
    }
}

@Composable
private fun CompactPercentSheet(
    current: Int,
    onDismiss: () -> Unit,
    onSelect: (Int) -> Unit,
) {
    val palette = LocalPalette.current
    PickerSheetFrame(Loc.t("自动压缩上下文", "Auto-compact context"), onDismiss = onDismiss) {
        Column(Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 18.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            val normalized = MemberConstants.normalizeCompactPercent(current)
            MemberConstants.compactPercentOptions.forEach { pct ->
                PermissionChoiceItem(MemberConstants.compactPercentLabel(pct), normalized == pct) { onSelect(pct) }
            }
        }
    }
}

@Composable
private fun AvatarPickerSheet(
    state: ChatUiState,
    draft: MemberDraft,
    onLoadingChange: (Boolean) -> Unit,
    onDismiss: () -> Unit,
    onSelect: (String) -> Unit,
) {
    val palette = LocalPalette.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    var error by remember { mutableStateOf("") }
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        error = ""
        onLoadingChange(true)
        scope.launch {
            val res = loadAvatarPhoto(context, uri)
            onLoadingChange(false)
            res.onSuccess { key -> onSelect(key) }
                .onFailure { error = Loc.t("头像处理失败，请选择其他图片", "Could not process photo") }
        }
    }

    PickerSheetFrame(Loc.t("选择头像", "Choose avatar"), onDismiss = onDismiss) {
        Column(
            modifier = Modifier.verticalScroll(rememberScrollState()).padding(horizontal = 18.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .clip(RoundedCornerShape(11.dp))
                        .background(palette.primarySoft)
                        .tap { picker.launch("image/*") }
                        .padding(vertical = 11.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(Loc.t("从相册选择（自动裁切 160×160）", "Choose from album"), color = palette.primary, size = 13.sp, weight = FontWeight.SemiBold)
                }
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(11.dp))
                        .background(palette.surface2)
                        .tap { onSelect("") }
                        .padding(horizontal = 14.dp, vertical = 11.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(Loc.t("默认", "Default"), color = palette.text, size = 13.sp)
                }
            }
            if (error.isNotEmpty()) AppText(error, color = palette.red, size = 12.sp)
            (1..16).chunked(4).forEach { row ->
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                    row.forEach { idx ->
                        val key = "portrait:$idx"
                        val active = draft.avatar == key
                        val preview = MemberView(key = key, avatar = key, agent = draft.agentKind, name = draft.name)
                        Box(
                            modifier = Modifier
                                .weight(1f)
                                .clip(RoundedCornerShape(12.dp))
                                .background(if (active) palette.primarySoft else palette.surface2)
                                .border(if (active) 2.dp else 1.dp, if (active) palette.primary else palette.hairline, RoundedCornerShape(12.dp))
                                .tap { onSelect(key) }
                                .padding(vertical = 10.dp),
                            contentAlignment = Alignment.Center,
                        ) {
                            Avatar("dm", key, 48.dp, state, modelOverride = preview)
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun SkillPickerSheet(
    options: MemberOptionsDto?,
    selectedSkills: List<String>,
    onRefresh: () -> Unit,
    onDismiss: () -> Unit,
    onApply: (List<String>) -> Unit,
) {
    val palette = LocalPalette.current
    var search by remember { mutableStateOf("") }
    var customInput by remember { mutableStateOf("") }
    var picked by remember(selectedSkills) { mutableStateOf(selectedSkills) }
    val query = search.trim().lowercase()
    val filtered = options?.skills.orEmpty().filter {
        query.isEmpty() || it.name.lowercase().contains(query) || it.description.lowercase().contains(query)
    }

    PickerSheetFrame(Loc.t("选择指定技能", "Choose skills"), fullHeight = true, onDismiss = onDismiss) {
        Column(Modifier.padding(horizontal = 18.dp, vertical = 10.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                Box(Modifier.weight(1f)) {
                    SearchBox(search, { search = it }, Loc.t("搜索技能名称或说明", "Search skills"))
                }
                RoundIconButton("refresh", onRefresh, tint = palette.primary, background = palette.surface2, size = 38.dp, iconSize = 18.dp)
            }
            Row(horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                Box(Modifier.weight(1f)) {
                    EditorTextInput(customInput, { customInput = it }, Loc.t("手动添加技能名", "Add custom skill"), mono = true)
                }
                Box(
                    modifier = Modifier
                        .clip(RoundedCornerShape(10.dp))
                        .background(palette.primarySoft)
                        .tap {
                            val name = customInput.trim()
                            if (name.isNotEmpty() && picked.none { it.equals(name, ignoreCase = true) }) {
                                picked = picked + name
                                customInput = ""
                            }
                        }
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                ) {
                    AppText(Loc.t("添加", "Add"), color = palette.primary, size = 12.5.sp, weight = FontWeight.SemiBold)
                }
            }
        }
        Column(
            modifier = Modifier
                .weight(1f, fill = false)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 18.dp, vertical = 4.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            filtered.forEach { sk ->
                val isSelected = picked.any { it.equals(sk.name, ignoreCase = true) }
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .clip(RoundedCornerShape(10.dp))
                        .background(if (isSelected) palette.primarySoft else palette.surface2)
                        .tap {
                            picked = if (isSelected) picked.filterNot { it.equals(sk.name, ignoreCase = true) }
                            else picked + sk.name
                        }
                        .padding(horizontal = 12.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    Column(Modifier.weight(1f)) {
                        AppText(sk.name, color = palette.text, size = 13.sp, fontFamily = FontFamily.Monospace, weight = FontWeight.Medium)
                        if (sk.description.isNotEmpty()) {
                            AppText(sk.description, color = palette.text3, size = 11.5.sp, maxLines = 2, overflow = TextOverflow.Ellipsis)
                        }
                    }
                    if (isSelected) UiIcon("check", 16.dp, palette.primary)
                }
            }
            if (filtered.isEmpty()) {
                AppText(Loc.t("未发现匹配技能", "No matching skills"), color = palette.text3, size = 13.sp, modifier = Modifier.padding(vertical = 12.dp))
            }
        }
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .padding(horizontal = 18.dp, vertical = 8.dp)
                .height(44.dp)
                .clip(RoundedCornerShape(12.dp))
                .background(palette.primary)
                .tap { onApply(picked) },
            contentAlignment = Alignment.Center,
        ) {
            AppText(Loc.t("确定（${picked.size} 项）", "Apply (${picked.size})"), color = palette.onPrimary, size = 14.5.sp, weight = FontWeight.SemiBold)
        }
    }
}
