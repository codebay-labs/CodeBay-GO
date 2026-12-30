package com.codebay.chat.ui

import androidx.activity.compose.BackHandler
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
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.BuiltinEngineInfo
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
    Directory,
    Engine,
    Advanced,
    MoreActions,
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
    BackHandler(enabled = activePicker != EditorPicker.None) {
        activePicker = EditorPicker.None
    }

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
            // Top bar: glass close on the left, glass save check on the right.
            IosFormBar(
                title = title,
                onClose = actions::closeEditor,
                onSave = actions::saveEditor,
                saveEnabled = !draft.saving && !draft.loadingAvatar,
                saveBusy = draft.saving || draft.loadingAvatar,
                saveLabel = saveLabel,
                saveTag = "member-editor-save",
            )

            // Sticky sync status bar.
            if (draft.mode == MemberEditorMode.EditProfile && draft.profileId.isNotEmpty()) {
                val linked = mgmt.linkedMembersOfProfile(draft.profileId)
                val groupCount = linked.count { !it.isDm() }
                val hasDm = linked.any { it.isDm() }
                val summary = when {
                    groupCount > 0 && hasDm -> Loc.t("全局档案 · $groupCount 个群聊及私聊", "Global profile · $groupCount groups & chats")
                    hasDm -> Loc.t("全局档案 · 私聊", "Global profile · DM")
                    groupCount > 0 -> Loc.t("全局档案 · $groupCount 个群聊", "Global profile · $groupCount groups")
                    else -> Loc.t("全局档案 · 尚未关联", "Global profile · not linked")
                }
                val ovLabels = MemberConstants.syncFieldLabels(overrideKeys)
                val detail = when {
                    linked.isEmpty() -> Loc.t("保存仅更新档案本身。", "Saving updates only this profile.")
                    ovLabels.isNotEmpty() -> Loc.t(
                        "部分成员已单独设置${ovLabels.joinToString("、")}",
                        "Some members override ${ovLabels.joinToString(", ")}",
                    )
                    else -> Loc.t("保存后所有关联成员会跟随更新。", "Linked members follow profile changes on save.")
                }
                LinkSummaryCard(
                    title = summary,
                    subtitle = detail,
                    actionLabel = if (linked.isEmpty()) Loc.t("发起私聊", "Start DM") else Loc.t("管理", "Manage"),
                    tag = "profile-links-manage",
                    onClick = {
                        if (linked.isEmpty()) actions.openDmByProfile(draft.profileId)
                        else actions.openSheet(MemberSheetState.ManageProfileLinks(draft.profileId))
                    },
                )
            } else if (draft.mode == MemberEditorMode.EditMember && draft.profileId.isNotEmpty()) {
                val ovLabels = MemberConstants.syncFieldLabels(draft.overrides)
                val detail = if (ovLabels.isNotEmpty()) {
                    Loc.t("已本地覆写：${ovLabels.joinToString("、")}", "Local overrides: ${ovLabels.joinToString(", ")}")
                } else {
                    Loc.t("全部字段跟随全局档案；修改保存后将成为本地覆写。", "All fields follow the global profile until edited locally.")
                }
                LinkSummaryCard(
                    title = Loc.t("同步自全局档案", "Synced from global profile"),
                    subtitle = detail,
                    actionLabel = Loc.t("管理", "Manage"),
                    tag = "member-links-manage",
                    onClick = {
                        actions.openSheet(
                            MemberSheetState.ManageMemberLinks(
                                draft.groupId,
                                draft.memberId,
                                draft.profileId,
                                draft.name.trim().ifEmpty { draft.originalHandle },
                            ),
                        )
                    },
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

            // Three-segment iOS control.
            IosSegmented(
                options = listOf(
                    MemberEditorTab.Environment.name.lowercase() to Loc.t("环境与引擎", "Environment"),
                    MemberEditorTab.Identity.name.lowercase() to Loc.t("身份与工种", "Identity"),
                    MemberEditorTab.Duties.name.lowercase() to Loc.t("职责与技能", "Duties"),
                ),
                selectedKey = draft.tab.name.lowercase(),
                onSelect = { key ->
                    MemberEditorTab.entries.firstOrNull { it.name.lowercase() == key }?.let(actions::setEditorTab)
                },
                modifier = Modifier.padding(horizontal = 14.dp, vertical = 8.dp),
                tagFor = { key -> "editor-tab-$key" },
            )

            // Scrollable form body.
            Column(
                modifier = Modifier
                    .weight(1f)
                    .fillMaxWidth()
                    .verticalScroll(rememberScrollState())
                    .padding(start = 14.dp, end = 14.dp, top = 4.dp, bottom = 24.dp),
                verticalArrangement = Arrangement.spacedBy(10.dp),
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
                ListCard {
                    IosRow(
                        title = Loc.t("更多档案操作", "More actions"),
                        modifier = Modifier.testTag("editor-more-actions"),
                        onClick = { activePicker = EditorPicker.MoreActions },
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
            EditorPicker.Directory -> DirectoryEditorSheet(
                current = draft.workDir,
                onChange = { dir -> actions.updateDraft { it.copy(workDir = dir) } },
                onDismiss = { activePicker = EditorPicker.None },
            )
            EditorPicker.Engine -> EnginePickerSheet(
                options = mgmt.options,
                currentKind = draft.agentKind,
                onDismiss = { activePicker = EditorPicker.None },
                onSelect = { kind ->
                    actions.updateDraft { d ->
                        if (d.agentKind == kind) d
                        else d.copy(agentKind = kind, model = "", thoughtLevel = "", permissionMode = "")
                    }
                    activePicker = EditorPicker.None
                },
            )
            EditorPicker.Advanced -> AdvancedOptionsSheet(
                draft = draft,
                options = mgmt.options,
                overrideKeys = overrideKeys,
                optionsLoading = mgmt.optionsLoading,
                optionsRefreshing = mgmt.optionsRefreshing,
                optionsError = mgmt.optionsError,
                onUpdate = actions::updateDraft,
                onRefresh = actions::refreshOptions,
                onOpenPicker = { activePicker = it },
                onDismiss = { activePicker = EditorPicker.None },
            )
            EditorPicker.MoreActions -> IosSheet(
                title = Loc.t("更多档案操作", "More actions"),
                onDismiss = { activePicker = EditorPicker.None },
            ) {
                Column(Modifier.fillMaxWidth()) {
                    when (draft.mode) {
                        MemberEditorMode.EditProfile -> {
                            IosRow(
                                title = Loc.t("复制为新档案", "Duplicate profile"),
                                modifier = Modifier.testTag("editor-action-duplicate"),
                                onClick = {
                                    activePicker = EditorPicker.None
                                    actions.duplicateProfile(draft.profileId, switchEditor = true)
                                },
                            )
                            HLine(modifier = Modifier.padding(start = 16.dp))
                            IosRow(
                                title = Loc.t("加入群聊…", "Add to group…"),
                                modifier = Modifier.testTag("editor-action-join-group"),
                                onClick = {
                                    activePicker = EditorPicker.None
                                    actions.openSheet(MemberSheetState.JoinGroupPicker(draft.profileId))
                                },
                            )
                            HLine(modifier = Modifier.padding(start = 16.dp))
                            IosRow(
                                title = Loc.t("重置为已保存", "Reset edits"),
                                modifier = Modifier.testTag("editor-action-reset"),
                                onClick = {
                                    activePicker = EditorPicker.None
                                    actions.resetEditor()
                                },
                            )
                            HLine(modifier = Modifier.padding(start = 16.dp))
                            IosRow(
                                title = Loc.t("删除档案", "Delete profile"),
                                danger = true,
                                showChevron = false,
                                modifier = Modifier.testTag("editor-action-delete"),
                                onClick = {
                                    activePicker = EditorPicker.None
                                    actions.openSheet(MemberSheetState.DeleteProfileConfirm(draft.profileId, draft.name))
                                },
                            )
                        }
                        MemberEditorMode.EditMember -> {
                            IosRow(
                                title = Loc.t("复制到群聊…", "Copy to group…"),
                                modifier = Modifier.testTag("editor-action-copy"),
                                onClick = {
                                    activePicker = EditorPicker.None
                                    actions.openSheet(MemberSheetState.CopyMemberToGroup(draft.memberId, draft.groupId))
                                },
                            )
                            if (draft.profileId.isEmpty()) {
                                HLine(modifier = Modifier.padding(start = 16.dp))
                                IosRow(
                                    title = Loc.t("存为全局档案", "Save as global profile"),
                                    onClick = {
                                        activePicker = EditorPicker.None
                                        mgmt.memberById(draft.memberId, draft.groupId)?.let {
                                            actions.promoteMember(it, fromEditor = true)
                                        }
                                    },
                                )
                            }
                            HLine(modifier = Modifier.padding(start = 16.dp))
                            IosRow(
                                title = Loc.t("重置当前会话", "Reset session"),
                                onClick = {
                                    activePicker = EditorPicker.None
                                    actions.openSheet(
                                        MemberSheetState.ResetMemberConfirm(draft.groupId, draft.memberId, "", draft.name),
                                    )
                                },
                            )
                            HLine(modifier = Modifier.padding(start = 16.dp))
                            IosRow(
                                title = Loc.t("重置为已保存", "Reset edits"),
                                onClick = {
                                    activePicker = EditorPicker.None
                                    actions.resetEditor()
                                },
                            )
                            if (!draft.isDmMember) {
                                HLine(modifier = Modifier.padding(start = 16.dp))
                                IosRow(
                                    title = Loc.t("移除成员", "Remove member"),
                                    danger = true,
                                    showChevron = false,
                                    onClick = {
                                        activePicker = EditorPicker.None
                                        actions.openSheet(MemberSheetState.DeleteMemberConfirm(draft.memberId, draft.groupId, draft.name))
                                    },
                                )
                            }
                        }
                        MemberEditorMode.AddMember -> {
                            IosRow(
                                title = Loc.t("从全局档案导入", "Import from profile"),
                                onClick = {
                                    activePicker = EditorPicker.None
                                    actions.openSheet(MemberSheetState.PickProfileToAdd(draft.groupId))
                                },
                            )
                            HLine(modifier = Modifier.padding(start = 16.dp))
                            IosRow(
                                title = Loc.t("复用已有群成员", "Reuse existing member"),
                                onClick = {
                                    activePicker = EditorPicker.None
                                    actions.openSheet(MemberSheetState.PickMemberToReuse(draft.groupId))
                                },
                            )
                        }
                        MemberEditorMode.CreateProfile -> {
                            IosRow(
                                title = Loc.t("重置表单", "Reset form"),
                                onClick = {
                                    activePicker = EditorPicker.None
                                    actions.resetEditor()
                                },
                            )
                        }
                    }
                }
            }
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
private fun LinkSummaryCard(
    title: String,
    subtitle: String,
    actionLabel: String,
    tag: String,
    onClick: () -> Unit,
) {
    val palette = LocalPalette.current
    Box(Modifier.padding(top = 4.dp, bottom = 2.dp)) {
        ListCard {
            IosRow(
                title = title,
                subtitle = subtitle,
                value = actionLabel,
                valueColor = palette.primary,
                titleWeight = FontWeight.SemiBold,
                showChevron = false,
                modifier = Modifier.testTag(tag),
                onClick = onClick,
            )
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
            .clip(RoundedCornerShape(20.dp))
            .background(palette.surface)
            .border(Dp.Hairline, palette.hairline, RoundedCornerShape(20.dp))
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
    tag: String = "",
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
            modifier = Modifier
                .fillMaxWidth()
                .then(if (tag.isNotEmpty()) Modifier.testTag(tag) else Modifier),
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

@OptIn(ExperimentalLayoutApi::class)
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
    val hostPreview = MemberConstants.tailPreview(MemberConstants.envLabel(draft.remote), 24)
    val dirPreview = MemberConstants.pathPreview(draft.workDir, maxSegments = 2, maxChars = 28)
        .ifEmpty { Loc.t("未填写", "Not set") }
    val engineLabel = MemberConstants.engineName(draft.agentKind)
    val modelLabel = ChatFormat.modelDisplay(draft.model).ifEmpty { Loc.t("跟随引擎", "Follow engine") }
    val advancedKeys = setOf(
        "thought_level", "permission_mode", "auto_approve", "compact_percent", "billion_context",
    )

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
                tag = "editor-name-input",
            )
            AppText(
                Loc.t("@标识将由系统自动生成且不可修改", "@Handle is auto-generated and immutable"),
                color = palette.text3,
                size = 11.5.sp,
            )
        }
    }

    SectionLabel(Loc.t("工作环境", "Work environment"))
    ListCard {
        IosRow(
            title = Loc.t("快速选择工作区", "Quick workspace"),
            enabled = !options?.workspaces.isNullOrEmpty(),
            modifier = Modifier.testTag("editor-workspace-row"),
            onClick = { onOpenPicker(EditorPicker.Workspace) },
        )
        HLine(modifier = Modifier.padding(start = 16.dp))
        IosRow(
            title = Loc.t("SSH 主机", "SSH host"),
            value = hostPreview,
            badge = "remote" in overrideKeys,
            modifier = Modifier.testTag("editor-host-row"),
            onClick = { onOpenPicker(EditorPicker.Host) },
        )
        HLine(modifier = Modifier.padding(start = 16.dp))
        IosRow(
            title = Loc.t("项目目录", "Project directory"),
            value = dirPreview,
            badge = "work_dir" in overrideKeys,
            modifier = Modifier.testTag("editor-workdir-row"),
            onClick = { onOpenPicker(EditorPicker.Directory) },
        )
    }

    SectionLabel(Loc.t("执行配置", "Execution"))
    ListCard {
        IosRow(
            title = Loc.t("执行引擎", "Agent engine"),
            value = engineLabel,
            badge = "agent_kind" in overrideKeys,
            modifier = Modifier.testTag("editor-engine-row"),
            onClick = { onOpenPicker(EditorPicker.Engine) },
        )
        HLine(modifier = Modifier.padding(start = 16.dp))
        IosRow(
            title = Loc.t("默认模型", "Default model"),
            value = modelLabel,
            badge = "model" in overrideKeys,
            modifier = Modifier.testTag("editor-model-row"),
            onClick = { onOpenPicker(EditorPicker.Model) },
        )
        HLine(modifier = Modifier.padding(start = 16.dp))
        IosRow(
            title = Loc.t("高级选项", "Advanced options"),
            badge = advancedKeys.any { it in overrideKeys },
            modifier = Modifier.testTag("editor-advanced-row"),
            onClick = { onOpenPicker(EditorPicker.Advanced) },
        )
    }
    IosFootnote(
        Loc.t(
            "保存后，已单独设置的字段保留原值。",
            "Saving keeps fields already customized on linked members.",
        ),
    )
    if (optionsError.isNotEmpty()) {
        AppText(
            optionsError,
            color = palette.warning,
            size = 11.5.sp,
            lineHeight = 16.sp,
            modifier = Modifier.fillMaxWidth().padding(horizontal = 26.dp, vertical = 6.dp),
        )
    }
}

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
                IosSwitch(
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
    IosSheet(
        title = title,
        onDismiss = onDismiss,
        maxHeightFraction = if (fullHeight) 0.90f else 0.80f,
        scrollable = false,
    ) {
        content()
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
    var manual by remember(currentHost) { mutableStateOf(currentHost) }
    IosSheet(title = Loc.t("SSH 主机", "SSH host"), onDismiss = onDismiss) {
        Column(Modifier.fillMaxWidth()) {
            Column(
                modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp),
                verticalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AppText(
                    Loc.t("手动输入主机", "Manual host"),
                    color = palette.text2,
                    size = 12.5.sp,
                    weight = FontWeight.Medium,
                )
                EditorTextInput(
                    value = manual,
                    onValueChange = { manual = it },
                    placeholder = Loc.t("留空表示本机，或填 dev-server", "Blank for local, or dev-server"),
                    mono = true,
                    tag = "editor-host-input",
                )
                IosActionButton(Loc.t("使用此主机", "Use this host"), { onSelect(manual.trim()) })
            }
            HLine(modifier = Modifier.padding(top = 6.dp))
            IosRow(
                title = Loc.t("本机", "Local"),
                selected = currentHost.isBlank(),
                showChevron = false,
                modifier = Modifier.testTag("editor-host-local"),
                onClick = { onSelect("") },
            )
            options?.hosts.orEmpty().forEach { h ->
                HLine(modifier = Modifier.padding(start = 16.dp))
                IosRow(
                    title = h.host,
                    subtitle = when {
                        h.reconnecting -> Loc.t("重连中…", "Reconnecting…")
                        h.connected -> Loc.t("已连接", "Connected")
                        else -> Loc.t("未连接", "Offline")
                    },
                    selected = currentHost == h.host,
                    showChevron = false,
                    modifier = Modifier.testTag("editor-host-${h.host}"),
                    onClick = { onSelect(h.host) },
                )
            }
        }
    }
}

@Composable
private fun DirectoryEditorSheet(
    current: String,
    onChange: (String) -> Unit,
    onDismiss: () -> Unit,
) {
    val palette = LocalPalette.current
    IosSheet(title = Loc.t("项目目录", "Project directory"), onDismiss = onDismiss) {
        Column(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            AppText(
                Loc.t("完整路径", "Full path"),
                color = palette.text2,
                size = 12.5.sp,
                weight = FontWeight.Medium,
            )
            EditorTextInput(
                value = current,
                onValueChange = onChange,
                placeholder = Loc.t("如 /srv/my-app 或 backend/api", "e.g. /srv/my-app or backend/api"),
                mono = true,
                singleLine = false,
                minLines = 2,
                tag = "editor-workdir-input",
            )
            IosFootnote(
                Loc.t(
                    "预览仅显示路径尾部，保存前请确认完整路径。",
                    "The preview shows the tail only; verify the full path before saving.",
                ),
            )
            IosActionButton(Loc.t("完成", "Done"), onDismiss)
        }
    }
}

@Composable
private fun EngineRow(
    kind: String,
    name: String,
    desc: String,
    installed: Boolean?,
    selected: Boolean,
    onClick: () -> Unit,
) {
    val palette = LocalPalette.current
    val subtitle = when {
        installed == false -> Loc.t("未检测到安装", "Not installed")
        desc.isNotBlank() -> desc
        else -> null
    }
    IosRow(
        title = name,
        subtitle = subtitle,
        selected = selected,
        showChevron = false,
        leading = {
            Box(
                Modifier
                    .size(34.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(palette.surface2),
                contentAlignment = Alignment.Center,
            ) {
                EngineIcon(kind, 22.dp)
            }
        },
        modifier = Modifier.testTag("editor-engine-$kind"),
        onClick = onClick,
    )
}

@Composable
private fun EnginePickerSheet(
    options: MemberOptionsDto?,
    currentKind: String,
    onDismiss: () -> Unit,
    onSelect: (String) -> Unit,
) {
    val engineMap = options?.engines?.associateBy { it.kind }.orEmpty()
    val extras = options?.engines.orEmpty().filter { e ->
        MemberConstants.builtinEngines.none { it.kind == e.kind }
    }
    IosSheet(title = Loc.t("选择执行引擎", "Choose execution engine"), onDismiss = onDismiss) {
        Column(Modifier.fillMaxWidth()) {
            MemberConstants.builtinEngines.forEachIndexed { index, info ->
                if (index > 0) HLine(modifier = Modifier.padding(start = 16.dp))
                val installed = engineMap[info.kind]?.installed
                EngineRow(
                    kind = info.kind,
                    name = info.name,
                    desc = Loc.t(info.zhDesc, info.enDesc),
                    installed = installed,
                    selected = currentKind == info.kind,
                    onClick = { onSelect(info.kind) },
                )
            }
            extras.forEach { engine ->
                HLine(modifier = Modifier.padding(start = 16.dp))
                EngineRow(
                    kind = engine.kind,
                    name = engine.name.ifEmpty { MemberConstants.engineName(engine.kind) },
                    desc = MemberConstants.engineDesc(engine.kind),
                    installed = engine.installed,
                    selected = currentKind == engine.kind,
                    onClick = { onSelect(engine.kind) },
                )
            }
        }
    }
}

@Composable
private fun AdvancedOptionsSheet(
    draft: MemberDraft,
    options: MemberOptionsDto?,
    overrideKeys: Set<String>,
    optionsLoading: Boolean,
    optionsRefreshing: Boolean,
    optionsError: String,
    onUpdate: ((MemberDraft) -> MemberDraft) -> Unit,
    onRefresh: () -> Unit,
    onOpenPicker: (EditorPicker) -> Unit,
    onDismiss: () -> Unit,
) {
    val palette = LocalPalette.current
    val thoughtLabel = ChatFormat.modelDisplay(draft.thoughtLevel).ifEmpty { Loc.t("跟随默认设置", "Use default") }
    val permLabel = when {
        draft.permissionMode.isNotEmpty() -> {
            val match = options?.modes?.firstOrNull { it.value == draft.permissionMode }
            MemberConstants.permissionModeLabel(draft.permissionMode, match?.name.orEmpty())
        }
        draft.autoApprove -> Loc.t("自动放行单次工具调用", "Auto-approve tool calls")
        else -> Loc.t("跟随默认设置", "Use default")
    }
    val compactLabel = if (draft.billionContext) {
        Loc.t("由上下文引擎接管", "Managed by context engine")
    } else {
        MemberConstants.compactPercentLabel(draft.compactPercent)
    }
    val bili = options?.bili
    val biliSub = when {
        bili?.unknown == true -> Loc.t(
            "远端机器上下文引擎状态未知，可在电脑端机器设置查看",
            "Remote context-engine status is unknown; check on desktop",
        )
        bili?.contextEngine == "builtin" -> Loc.t(
            "使用内置引擎折叠历史，容量不足时可用 /compact 兜底",
            "Uses built-in folding with /compact fallback",
        )
        bili?.effectiveReady == true -> Loc.t(
            "使用已安装的 billion-context 代理增量折叠历史",
            "Uses billion-context proxy for incremental folding",
        )
        else -> Loc.t(
            "请在电脑机器设置中选择内置引擎，或安装 billion-context",
            "Select built-in engine or install billion-context on desktop",
        )
    }
    val statusText = when {
        optionsLoading -> Loc.t("检测中…", "Checking…")
        optionsRefreshing -> Loc.t("刷新中…", "Refreshing…")
        options?.enginesCached == true -> Loc.t("已缓存", "Cached")
        else -> ""
    }
    IosSheet(
        title = Loc.t("高级选项", "Advanced options"),
        onDismiss = onDismiss,
        maxHeightFraction = 0.88f,
    ) {
        Column(Modifier.fillMaxWidth()) {
            IosRow(
                title = Loc.t("思考等级", "Thinking level"),
                value = thoughtLabel,
                badge = "thought_level" in overrideKeys,
                modifier = Modifier.testTag("editor-advanced-thought"),
                onClick = { onOpenPicker(EditorPicker.Thought) },
            )
            HLine(modifier = Modifier.padding(start = 16.dp))
            IosRow(
                title = Loc.t("运行权限模式", "Permission mode"),
                value = permLabel,
                badge = "permission_mode" in overrideKeys || "auto_approve" in overrideKeys,
                modifier = Modifier.testTag("editor-advanced-permission"),
                onClick = { onOpenPicker(EditorPicker.Permission) },
            )
            HLine(modifier = Modifier.padding(start = 16.dp))
            IosRow(
                title = Loc.t("自动压缩上下文", "Auto-compact context"),
                value = compactLabel,
                badge = "compact_percent" in overrideKeys,
                enabled = !draft.billionContext,
                modifier = Modifier.testTag("editor-advanced-compact"),
                onClick = { onOpenPicker(EditorPicker.Compact) },
            )
            HLine(modifier = Modifier.padding(start = 16.dp))
            Column(
                modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
                verticalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    AppText(
                        Loc.t("超长上下文 (billion-context)", "Long context"),
                        color = palette.text,
                        size = 15.sp,
                        weight = FontWeight.Medium,
                        modifier = Modifier.weight(1f),
                    )
                    if ("billion_context" in overrideKeys) IosOverrideBadge()
                    IosSwitch(
                        checked = draft.billionContext,
                        onCheckedChange = { checked -> onUpdate { it.copy(billionContext = checked) } },
                        modifier = Modifier.testTag("editor-advanced-billion"),
                    )
                }
                AppText(
                    biliSub,
                    color = if (draft.billionContext && bili?.unknown == false && !bili.effectiveReady) {
                        palette.warning
                    } else {
                        palette.text3
                    },
                    size = 12.sp,
                    lineHeight = 17.sp,
                )
            }
            HLine(modifier = Modifier.padding(start = 16.dp))
            IosRow(
                title = Loc.t("刷新模型与权限选项", "Refresh model & permission options"),
                value = statusText,
                valueColor = if (optionsRefreshing || draft.workDir.isBlank()) palette.text3 else palette.primary,
                showChevron = false,
                enabled = !optionsRefreshing && draft.workDir.isNotBlank(),
                modifier = Modifier.testTag("editor-advanced-refresh"),
                onClick = onRefresh,
            )
            if (optionsError.isNotEmpty()) {
                AppText(
                    optionsError,
                    color = palette.warning,
                    size = 12.sp,
                    lineHeight = 17.sp,
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 8.dp),
                )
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
