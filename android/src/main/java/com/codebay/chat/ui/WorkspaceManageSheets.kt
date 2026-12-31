package com.codebay.chat.ui

import android.content.Context
import android.net.Uri
import android.provider.OpenableColumns
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.horizontalScroll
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
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Switch
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect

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
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.AvatarLogic
import com.codebay.chat.core.ChatFormat
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.GroupDto
import com.codebay.chat.core.Loc
import com.codebay.chat.core.MemberConstants
import com.codebay.chat.core.MemberDto
import com.codebay.chat.core.MemberSheetState

import com.codebay.chat.core.MemberView
import com.codebay.chat.core.Screen
import com.codebay.chat.core.TopicView
import com.codebay.chat.core.WorkspaceConstants
import com.codebay.chat.core.WorkspaceOutputsTab
import com.codebay.chat.core.WorkspaceSheetState
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.ByteArrayOutputStream

/** Reads a picked document strictly off the main thread and enforces the 16 MiB cap. */
suspend fun readUploadDocument(context: Context, uri: Uri): Result<Pair<String, ByteArray>> = withContext(Dispatchers.IO) {
    runCatching {
        val resolver = context.contentResolver
        var fileName = "upload.bin"
        resolver.query(uri, arrayOf(OpenableColumns.DISPLAY_NAME), null, null, null)?.use { cursor ->
            if (cursor.moveToFirst()) {
                val idx = cursor.getColumnIndex(OpenableColumns.DISPLAY_NAME)
                if (idx >= 0) {
                    cursor.getString(idx)?.takeIf { it.isNotBlank() }?.let { fileName = it }
                }
            }
        }
        val bytes = resolver.openInputStream(uri)?.use { input ->
            val out = ByteArrayOutputStream()
            val buf = ByteArray(8192)
            while (true) {
                val n = input.read(buf)
                if (n < 0) break
                if (out.size() + n > WorkspaceConstants.MAX_UPLOAD_BYTES) {
                    error("file_too_large")
                }
                out.write(buf, 0, n)
            }
            out.toByteArray()
        } ?: error("empty")
        require(bytes.isNotEmpty()) { "empty" }
        WorkspaceConstants.sanitizeUploadName(fileName) to bytes
    }
}

// ---------- Injected sections inside existing sheets / screens ----------

@Composable
fun SearchContextBanner(state: ChatUiState, vm: ChatViewModel) {
    val key = ChatHelpers.currentChatKey(state)
    if (!vm.workspaceActions.isAnchored(key)) return
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .background(palette.primarySoft)
            .padding(horizontal = 14.dp, vertical = 8.dp)
            .testTag("search-context-banner"),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.SpaceBetween,
    ) {
        AppText(
            Loc.t("正在查看搜索定位上下文", "Viewing search context"),
            color = palette.primary,
            size = 12.5.sp,
            weight = FontWeight.Medium,
            modifier = Modifier.weight(1f),
        )
        Box(
            modifier = Modifier
                .clip(RoundedCornerShape(50))
                .background(palette.primary)
                .testTag("return-to-latest")
                .tap { vm.workspaceActions.returnToLatestMessages() }
                .padding(horizontal = 11.dp, vertical = 4.dp),
        ) {
            AppText(Loc.t("回到最新消息", "Latest"), color = palette.onPrimary, size = 11.5.sp, weight = FontWeight.SemiBold)
        }
    }
    HLine()
}

@Composable
fun NewTopicOptionsSection(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val mgmt = state.workspaceMgmt
    Spacer(Modifier.height(12.dp))
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(18.dp))
            .background(palette.surface)
            .border(1.dp, palette.line, RoundedCornerShape(18.dp))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        AppText(Loc.t("话题类型", "Topic type"), color = palette.text2, size = 12.5.sp, weight = FontWeight.Medium)
        Row(
            modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            WorkspaceConstants.TOPIC_KINDS.forEach { kind ->
                val active = mgmt.newTopicKind == kind
                Box(
                    modifier = Modifier
                        .testTag("new-topic-kind-$kind")
                        .clip(RoundedCornerShape(50))
                        .background(if (active) palette.primary else palette.surface2)
                        .tap { vm.workspaceActions.setNewTopicKind(kind) }
                        .padding(horizontal = 13.dp, vertical = 6.dp),
                ) {
                    AppText(
                        WorkspaceConstants.topicKindLabel(kind),
                        color = if (active) palette.onPrimary else palette.text2,
                        size = 12.5.sp,
                        weight = if (active) FontWeight.SemiBold else FontWeight.Medium,
                    )
                }
            }
        }
        HLine()
        AppText(Loc.t("完成标准（可选）", "Definition of done (optional)"), color = palette.text2, size = 12.5.sp, weight = FontWeight.Medium)
        WorkspaceTextField(
            value = mgmt.newTopicDoneMeans,
            onValueChange = vm.workspaceActions::setNewTopicDoneMeans,
            placeholder = Loc.t("例如：定向单测通过且接口文档更新", "e.g. Unit tests green and docs updated"),
            minHeight = 64.dp,
            tag = "new-topic-done-means",
        )
    }
}

@Composable
fun GroupWorkspaceActionsSection(state: ChatUiState, group: GroupDto, vm: ChatViewModel) {
    val activeTopic = if (state.screen == Screen.TopicChat) ChatHelpers.topicOf(state, state.topicId) else null
    val mainTopicId = state.routes["group:${group.id}"]?.topicId.orEmpty()
    val outputTopicId = activeTopic?.rawId ?: mainTopicId
    val outputTitle = activeTopic?.title ?: group.name

    WorkspaceSheetDivider()
    WorkspaceSheetRow(
        text = if (group.pinned) Loc.t("取消置顶群聊", "Unpin group") else Loc.t("置顶群聊", "Pin group"),
        icon = "arrow-up",
        tag = "group-action-pin",
        onClick = {
            vm.closeOverlay()
            vm.workspaceActions.togglePinGroup(group.id, group.pinned)
        },
    )
    WorkspaceSheetRow(
        text = Loc.t("编辑群聊设置", "Group settings"),
        icon = "users",
        tag = "group-action-settings",
        onClick = { vm.workspaceActions.openEditGroup(group.id, state.screen) },
    )
    WorkspaceSheetRow(
        text = Loc.t("搜索消息记录", "Search messages"),
        icon = "search",
        tag = "group-action-search",
        onClick = { vm.workspaceActions.openSearch(group.id, activeTopic?.rawId.orEmpty(), state.screen) },
    )
    if (outputTopicId.isNotEmpty()) {
        WorkspaceSheetRow(
            text = Loc.t("共享产物与代码 Diff", "Shared outputs & Diff"),
            icon = "code",
            tag = "group-action-outputs",
            onClick = {
                vm.workspaceActions.openWorkspaceOutputs(
                    groupId = group.id,
                    topicId = outputTopicId,
                    topicTitle = outputTitle,
                    tab = WorkspaceOutputsTab.Artifacts,
                    returnScreen = state.screen,
                )
            },
        )
    }
    if (activeTopic != null) {
        WorkspaceSheetDivider()
        WorkspaceSheetRow(
            text = Loc.t("话题设置与机器验收", "Topic settings & verify"),
            icon = "hash",
            tag = "topic-action-settings",
            onClick = { vm.workspaceActions.openTopicSettings(group.id, activeTopic.rawId, Screen.TopicChat) },
        )
        WorkspaceSheetRow(
            text = Loc.t("清空 / 归档清空话题", "Clear / Archive topic"),
            icon = "refresh",
            tag = "topic-action-clear",
            onClick = { vm.workspaceActions.openClearTopic(group.id, activeTopic.rawId, activeTopic.title, false) },
        )
        WorkspaceSheetRow(
            text = Loc.t("删除话题", "Delete topic"),
            icon = "alert",
            danger = true,
            tag = "topic-action-delete",
            onClick = { vm.workspaceActions.confirmDeleteTopic(group.id, activeTopic.rawId, activeTopic.title) },
        )
    }
    WorkspaceSheetDivider()
    WorkspaceSheetRow(
        text = Loc.t("删除群聊", "Delete group"),
        icon = "alert",
        danger = true,
        tag = "group-action-delete",
        onClick = { vm.workspaceActions.confirmDeleteGroup(group.id, group.name, false) },
    )
}

@Composable
fun DmManagementActionsSection(state: ChatUiState, peer: MemberView, vm: ChatViewModel) {
    val resolvedKey = ChatHelpers.memberKeyOf(state, state.dmKey)
    val route = state.routes["dm:$resolvedKey"]
    val dmGroup = route?.let { r -> state.groups.firstOrNull { it.id == r.groupId } }
    val pinned = dmGroup?.pinned ?: false

    WorkspaceSheetDivider()
    if (route != null) {
        WorkspaceSheetRow(
            text = if (pinned) Loc.t("取消置顶私聊", "Unpin chat") else Loc.t("置顶私聊", "Pin chat"),
            icon = "arrow-up",
            tag = "dm-action-pin",
            onClick = {
                vm.closeOverlay()
                vm.workspaceActions.togglePinGroup(route.groupId, pinned)
            },
        )
        WorkspaceSheetRow(
            text = Loc.t("搜索私聊消息", "Search messages"),
            icon = "search",
            tag = "dm-action-search",
            onClick = { vm.workspaceActions.openSearch(route.groupId, route.topicId, Screen.DmChat) },
        )
    }
    WorkspaceSheetRow(
        text = Loc.t("快捷编辑机器人档案", "Edit bot profile"),
        icon = "user",
        tag = "dm-action-edit-profile",
        onClick = { vm.workspaceActions.editDmBotProfile(resolvedKey) },
    )
    if (route != null) {
        WorkspaceSheetRow(
            text = Loc.t("重置私聊会话", "Reset DM session"),
            icon = "refresh",
            tag = "dm-action-reset",
            onClick = { vm.workspaceActions.confirmResetDm(resolvedKey) },
        )
        WorkspaceSheetRow(
            text = Loc.t("清空私聊消息", "Clear messages"),
            icon = "refresh",
            tag = "dm-action-clear",
            onClick = { vm.workspaceActions.openClearTopic(route.groupId, route.topicId, peer.name, true) },
        )
        WorkspaceSheetRow(
            text = Loc.t("删除私聊", "Delete DM"),
            icon = "alert",
            danger = true,
            tag = "dm-action-delete",
            onClick = { vm.workspaceActions.confirmDeleteGroup(route.groupId, peer.name, true) },
        )
    }
}

// ---------- Full screens: Group settings & Topic settings ----------

private enum class GroupEditorSheet { None, Name, Project, Lead, Collab, Isolation, Instructions }

@Composable
fun GroupSettingsScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val draft = state.workspaceMgmt.groupForm ?: return
    val actions = vm.workspaceActions
    var sheet by remember { mutableStateOf(GroupEditorSheet.None) }
    BackHandler(enabled = sheet != GroupEditorSheet.None) { sheet = GroupEditorSheet.None }
    val previewState = state.copy(
        groups = listOf(
            GroupDto(
                id = draft.groupId.ifEmpty { "new-group" },
                name = draft.name.ifEmpty { Loc.t("群", "Group") },
                avatar = draft.avatar,
            ),
        ),
    )
    val normalizedCollab = WorkspaceConstants.normalizeCollabMode(draft.collabMode)
    val autoCollab = normalizedCollab == "normal"
    val hops = draft.maxAutoHops.coerceIn(1, WorkspaceConstants.MAX_AUTO_HOPS)
    val leadMember = draft.members.firstOrNull { it.id == draft.leadMemberId }
    fun memberLabel(member: MemberDto): String =
        MemberConstants.memberDisplayName(member.name, member.handle, member.id)
            .ifEmpty { Loc.t("未命名成员", "Unnamed member") }
    val leadLabel = when {
        draft.leadMemberId.isEmpty() -> Loc.t("不指定", "Unspecified")
        leadMember != null -> memberLabel(leadMember)
        else -> draft.leadMemberId
    }
    Box(Modifier.fillMaxSize().background(palette.grouped).testTag("screen-group-settings")) {
        Column(Modifier.fillMaxSize()) {
            IosSettingsBar(if (draft.editing) Loc.t("管理群聊", "Manage group") else Loc.t("新建群聊", "New group"), vm::goBack)
            if (draft.loading) {
                Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
                    CircularProgressIndicator(Modifier.size(24.dp), color = palette.primary, strokeWidth = 2.dp)
                }
            } else {
                Column(
                    modifier = Modifier
                        .weight(1f)
                        .fillMaxWidth()
                        .verticalScroll(rememberScrollState())
                        .padding(bottom = 28.dp),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    Column(Modifier.fillMaxWidth().padding(horizontal = 17.dp, vertical = 12.dp)) {
                        WorkspaceTextField(draft.name, { name -> actions.updateGroupForm { it.copy(name = name) } }, Loc.t("群聊名称", "Group name"), "group-name-row", minHeight = 52.dp, nightField = true)
                    }
                    if (draft.editing) {
                        val existingGroup = state.groups.firstOrNull { it.id == draft.groupId }
                        val selected = existingGroup?.memberKeys?.mapNotNull { state.members[it] }.orEmpty()
                        LaunchedEffect(draft.groupId) { vm.memberActions.ensureDirectoryLoaded() }
                        SectionLabel(Loc.t("群成员 · ${selected.size}", "Members · ${selected.size}"))
                        ListCard {
                            selected.forEachIndexed { index, member ->
                                if (index > 0) HLine()
                                val detail = state.memberMgmt.membersOfGroup(draft.groupId).firstOrNull { it.id == member.id }
                                IosRow(title = member.name, subtitle = detail?.role?.ifBlank { member.model } ?: member.model, titleWeight = FontWeight.Bold,
                                    leading = { Avatar("dm", member.key, 35.dp, state, modelOverride = member) }, value = if (member.enabled) Loc.t("✓ 已加入", "Joined") else Loc.t("已停用", "Disabled"),
                                    valueColor = if (member.enabled) palette.green else palette.text3,
                                    onClick = { vm.memberActions.openSheet(MemberSheetState.MemberQuickActions(member.id, draft.groupId)) })
                            }
                            if (selected.isNotEmpty()) HLine()
                            IosRow(title = Loc.t("添加成员", "Add member"), subtitle = Loc.t("成员调整即时生效", "Membership changes apply immediately"), leadingIcon = "plus", titleWeight = FontWeight.Bold, onClick = { vm.memberActions.openSheet(MemberSheetState.AddMemberMode(draft.groupId)) })
                        }
                    }
                    PrimaryButton(if (draft.editing) Loc.t("保存修改", "Save changes") else Loc.t("创建群聊", "Create group"), actions::saveGroup,
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 17.dp, vertical = 12.dp).testTag("group-settings-save"), enabled = !draft.saving && !draft.loading)
                    SectionLabel(Loc.t("详细配置", "Detailed configuration"))
                    ListCard {
                        IosRow(
                            title = Loc.t("群头像", "Group avatar"),
                            modifier = Modifier.testTag("group-avatar-row"),
                            trailing = { Avatar("group", draft.groupId.ifEmpty { "new-group" }, 34.dp, previewState) },
                            onClick = {
                                vm.updateMemberState { st ->
                                    st.copy(workspaceMgmt = st.workspaceMgmt.copy(sheet = WorkspaceSheetState.GroupAvatarPicker))
                                }
                            },
                        )
                        HLine(modifier = Modifier.padding(start = 16.dp))
                        IosRow(
                            title = Loc.t("所属项目", "Project"),
                            value = draft.projectKey.trim().ifEmpty { Loc.t("未填写", "Not set") },
                            modifier = Modifier.testTag("group-project-row"),
                            onClick = { sheet = GroupEditorSheet.Project },
                        )
                        HLine(modifier = Modifier.padding(start = 16.dp))
                        IosRow(
                            title = Loc.t("置顶群聊", "Pin group"),
                            showChevron = false,
                            modifier = Modifier.testTag("group-pinned-row"),
                            trailing = {
                                IosSwitch(
                                    checked = draft.pinned,
                                    onCheckedChange = { checked -> actions.updateGroupForm { it.copy(pinned = checked) } },
                                    modifier = Modifier.testTag("group-pinned-toggle"),
                                )
                            },
                        )
                    }
                    SectionLabel(Loc.t("协作", "Collaboration"))
                    ListCard {
                        if (draft.editing) {
                            IosRow(
                                title = Loc.t("默认主理人", "Lead member"),
                                value = leadLabel,
                                modifier = Modifier.testTag("group-lead-row"),
                                onClick = { sheet = GroupEditorSheet.Lead },
                            )
                            HLine(modifier = Modifier.padding(start = 16.dp))
                        }
                        IosRow(
                            title = Loc.t("协作模式", "Collaboration mode"),
                            value = WorkspaceConstants.collabModeLabel(draft.collabMode),
                            modifier = Modifier.testTag("group-collab-row"),
                            onClick = { sheet = GroupEditorSheet.Collab },
                        )
                        if (autoCollab) {
                            HLine(modifier = Modifier.padding(start = 16.dp))
                            IosRow(
                                title = Loc.t("自动接力上限", "Auto-relay limit"),
                                showChevron = false,
                                modifier = Modifier.testTag("group-hops-row"),
                                trailing = {
                                    Row(
                                        verticalAlignment = Alignment.CenterVertically,
                                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                                    ) {
                                        StepperButton("−", hops > 1) {
                                            actions.updateGroupForm {
                                                it.copy(maxAutoHops = (it.maxAutoHops - 1).coerceIn(1, WorkspaceConstants.MAX_AUTO_HOPS))
                                            }
                                        }
                                        AppText(
                                            Loc.t("$hops 轮", "$hops"),
                                            color = palette.text,
                                            size = 14.5.sp,
                                            weight = FontWeight.SemiBold,
                                            modifier = Modifier.testTag("group-hops-value"),
                                        )
                                        StepperButton("+", hops < WorkspaceConstants.MAX_AUTO_HOPS) {
                                            actions.updateGroupForm {
                                                it.copy(maxAutoHops = (it.maxAutoHops + 1).coerceIn(1, WorkspaceConstants.MAX_AUTO_HOPS))
                                            }
                                        }
                                    }
                                },
                            )
                        }
                        HLine(modifier = Modifier.padding(start = 16.dp))
                        IosRow(
                            title = Loc.t("并发写入隔离", "Write isolation"),
                            value = WorkspaceConstants.isolationModeLabel(draft.isolationMode),
                            modifier = Modifier.testTag("group-isolation-row"),
                            onClick = { sheet = GroupEditorSheet.Isolation },
                        )
                        HLine(modifier = Modifier.padding(start = 16.dp))
                        IosRow(
                            title = Loc.t("群聊约定", "Group instructions"),
                            value = draft.instructions.trim().ifEmpty { Loc.t("未填写", "Not set") },
                            modifier = Modifier.testTag("group-instructions-row"),
                            onClick = { sheet = GroupEditorSheet.Instructions },
                        )
                    }
                    if (autoCollab) {
                        IosFootnote(Loc.t("自动接力上限可设为 1–20 轮。", "Auto-relay can be set from 1 to 20 hops."))
                    }
                    if (draft.error.isNotEmpty()) {
                        AppText(
                            draft.error,
                            color = palette.red,
                            size = 12.5.sp,
                            lineHeight = 18.sp,
                            modifier = Modifier.padding(horizontal = 20.dp, vertical = 10.dp),
                        )
                    }
                    if (draft.editing) {
                        Spacer(Modifier.height(10.dp))
                        ListCard {
                            IosRow(
                                title = Loc.t("删除群聊", "Delete group"),
                                danger = true,
                                centered = true,
                                showChevron = false,
                                titleWeight = FontWeight.Medium,
                                modifier = Modifier.testTag("group-settings-delete"),
                                onClick = { actions.confirmDeleteGroup(draft.groupId, draft.name, false) },
                            )
                        }
                    }
                }
            }
        }
        when (sheet) {
            GroupEditorSheet.None -> Unit
            GroupEditorSheet.Name -> IosSheet(
                title = Loc.t("群聊名称", "Group name"),
                onDismiss = { sheet = GroupEditorSheet.None },
            ) {
                Column(
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    WorkspaceTextField(
                        value = draft.name,
                        onValueChange = { value -> actions.updateGroupForm { it.copy(name = value, error = "") } },
                        placeholder = Loc.t("例如：协作小组", "e.g. Core team"),
                        tag = "group-name-input",
                        minHeight = 44.dp,
                    )
                    IosActionButton(Loc.t("完成", "Done"), { sheet = GroupEditorSheet.None })
                }
            }
            GroupEditorSheet.Project -> IosSheet(
                title = Loc.t("所属项目", "Project"),
                onDismiss = { sheet = GroupEditorSheet.None },
            ) {
                Column(Modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(2.dp)) {
                    if (draft.projects.isNotEmpty()) {
                        IosSheetGroupLabel(Loc.t("选择已有项目", "Choose existing project"))
                        draft.projects.forEachIndexed { index, project ->
                            if (index > 0) HLine(modifier = Modifier.padding(start = 16.dp))
                            IosRow(
                                title = project,
                                selected = draft.projectKey.trim() == project,
                                showChevron = false,
                                modifier = Modifier.testTag("group-project-option-$project"),
                                onClick = {
                                    actions.updateGroupForm { it.copy(projectKey = project, error = "") }
                                    sheet = GroupEditorSheet.None
                                },
                            )
                        }
                        HLine(modifier = Modifier.padding(top = 6.dp))
                    }
                    Column(
                        modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
                        verticalArrangement = Arrangement.spacedBy(10.dp),
                    ) {
                        IosSheetGroupLabel(Loc.t("或手动输入项目", "Or enter a project"), modifier = Modifier.padding(0.dp))
                        WorkspaceTextField(
                            value = draft.projectKey,
                            onValueChange = { value -> actions.updateGroupForm { it.copy(projectKey = value, error = "") } },
                            placeholder = Loc.t("例如：my-app", "e.g. my-app"),
                            tag = "group-project-input",
                            minHeight = 44.dp,
                        )
                        IosActionButton(Loc.t("完成", "Done"), { sheet = GroupEditorSheet.None })
                    }
                }
            }
            GroupEditorSheet.Lead -> IosSheet(
                title = Loc.t("默认主理人", "Lead member"),
                onDismiss = { sheet = GroupEditorSheet.None },
            ) {
                Column(Modifier.fillMaxWidth()) {
                    IosRow(
                        title = Loc.t("不指定", "Unspecified"),
                        selected = draft.leadMemberId.isEmpty(),
                        showChevron = false,
                        modifier = Modifier.testTag("group-lead-none"),
                        onClick = {
                            actions.updateGroupForm { it.copy(leadMemberId = "") }
                            sheet = GroupEditorSheet.None
                        },
                    )
                    draft.members.filter { it.enabled }.forEach { member ->
                        HLine(modifier = Modifier.padding(start = 16.dp))
                        val label = memberLabel(member)
                        val preview = MemberView(
                            key = "lead-${member.id}",
                            profile = member.profileId,
                            group = draft.groupId,
                            id = member.id,
                            avatar = member.avatar,
                            agent = member.agentKind,
                            name = label,
                            handle = member.handle,
                            host = MemberConstants.envLabel(member.remote),
                            model = member.model,
                        )
                        IosRow(
                            title = label,
                            subtitle = if (member.handle.isNotBlank() && !member.handle.equals(label, ignoreCase = true)) "@${member.handle}" else null,
                            selected = draft.leadMemberId == member.id,
                            showChevron = false,
                            leading = { Avatar("dm", preview.key, 34.dp, state, modelOverride = preview) },
                            modifier = Modifier.testTag("group-lead-${member.id}"),
                            onClick = {
                                actions.updateGroupForm { it.copy(leadMemberId = member.id) }
                                sheet = GroupEditorSheet.None
                            },
                        )
                    }
                }
            }
            GroupEditorSheet.Collab -> IosSheet(
                title = Loc.t("协作模式", "Collaboration mode"),
                onDismiss = { sheet = GroupEditorSheet.None },
            ) {
                Column(Modifier.fillMaxWidth()) {
                    WorkspaceConstants.COLLAB_MODES.forEachIndexed { index, mode ->
                        if (index > 0) HLine(modifier = Modifier.padding(start = 16.dp))
                        IosRow(
                            title = WorkspaceConstants.collabModeLabel(mode),
                            selected = normalizedCollab == mode,
                            showChevron = false,
                            modifier = Modifier.testTag("group-collab-$mode"),
                            onClick = {
                                actions.updateGroupForm { it.copy(collabMode = mode) }
                                sheet = GroupEditorSheet.None
                            },
                        )
                    }
                }
            }
            GroupEditorSheet.Isolation -> IosSheet(
                title = Loc.t("并发写入隔离", "Write isolation"),
                onDismiss = { sheet = GroupEditorSheet.None },
            ) {
                Column(Modifier.fillMaxWidth()) {
                    WorkspaceConstants.ISOLATION_MODES.forEachIndexed { index, mode ->
                        if (index > 0) HLine(modifier = Modifier.padding(start = 16.dp))
                        IosRow(
                            title = WorkspaceConstants.isolationModeLabel(mode),
                            selected = WorkspaceConstants.normalizeIsolationMode(draft.isolationMode) == mode,
                            showChevron = false,
                            modifier = Modifier.testTag("group-isolation-$mode"),
                            onClick = {
                                actions.updateGroupForm { it.copy(isolationMode = mode) }
                                sheet = GroupEditorSheet.None
                            },
                        )
                    }
                }
            }
            GroupEditorSheet.Instructions -> IosSheet(
                title = Loc.t("群聊约定", "Group instructions"),
                onDismiss = { sheet = GroupEditorSheet.None },
            ) {
                Column(
                    modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 6.dp),
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    WorkspaceTextField(
                        value = draft.instructions,
                        onValueChange = { value -> actions.updateGroupForm { it.copy(instructions = value) } },
                        placeholder = Loc.t("所有成员共用的协作规则与分工说明", "Shared collaboration notes for all members"),
                        tag = "group-instructions-input",
                        minHeight = 140.dp,
                    )
                    IosActionButton(Loc.t("完成", "Done"), { sheet = GroupEditorSheet.None })
                }
            }
        }
    }
}

@Composable
fun TopicSettingsScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val draft = state.workspaceMgmt.topicForm ?: return
    val actions = vm.workspaceActions

    Column(Modifier.fillMaxSize().background(palette.grouped).testTag("screen-topic-settings")) {
        IosFormBar(
            title = Loc.t("话题设置", "Topic settings"),
            onClose = vm::goBack,
            onSave = actions::saveTopicSettings,
            saveEnabled = !draft.saving && !draft.loading,
            saveBusy = draft.saving,
            saveLabel = Loc.t("保存", "Save"),
            saveTag = "topic-settings-save",
        )
        if (draft.loading) {
            Box(Modifier.weight(1f).fillMaxWidth(), contentAlignment = Alignment.Center) {
                CircularProgressIndicator(Modifier.size(24.dp), color = palette.primary, strokeWidth = 2.dp)
            }
            return@Column
        }
        Column(
            modifier = Modifier
                .weight(1f)
                .fillMaxWidth()
                .verticalScroll(rememberScrollState())
                .padding(14.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            FormCard {
                FieldLabel(Loc.t("话题标题", "Topic title"))
                WorkspaceTextField(
                    value = draft.title,
                    onValueChange = { v -> actions.updateTopicForm { it.copy(title = v, error = "") } },
                    placeholder = Loc.t("输入话题标题", "Enter topic title"),
                    tag = "topic-settings-title",
                )
                HLine()
                FieldLabel(Loc.t("话题类型", "Topic type"))
                Row(
                    modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    WorkspaceConstants.TOPIC_KINDS.forEach { kind ->
                        OptionPill(
                            WorkspaceConstants.topicKindLabel(kind),
                            draft.kind == kind,
                        ) {
                            actions.updateTopicForm { it.copy(kind = kind) }
                        }
                    }
                }
                HLine()
                FieldLabel(Loc.t("完成标准（done_means）", "Definition of done"))
                WorkspaceTextField(
                    value = draft.doneMeans,
                    onValueChange = { v -> actions.updateTopicForm { it.copy(doneMeans = v) } },
                    placeholder = Loc.t("描述话题验收通过的标准", "Describe when this topic is done"),
                    minHeight = 76.dp,
                    tag = "topic-settings-done-means",
                )
                HLine()
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    Column(Modifier.weight(1f).padding(end = 12.dp)) {
                        AppText(Loc.t("只读模式", "Read-only mode"), color = palette.text, size = 13.5.sp, weight = FontWeight.Medium)
                        AppText(Loc.t("开启后限制成员写入工作区", "Restrict member writes in this topic"), color = palette.text3, size = 11.5.sp)
                    }
                    IosSwitch(
                        checked = draft.readOnly,
                        onCheckedChange = { checked -> actions.updateTopicForm { it.copy(readOnly = checked) } },
                        modifier = Modifier.testTag("topic-settings-readonly"),
                    )
                }
            }

            // Read-only machine verification card
            FormCard {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.SpaceBetween,
                ) {
                    AppText(Loc.t("机器验收", "Machine verify"), color = palette.text, size = 14.sp, weight = FontWeight.SemiBold)
                    if (draft.verify.state.isNotEmpty()) {
                        VerifyBadge(com.codebay.chat.core.ChatKeys.verifyState(draft.verify.state))
                    }
                }
                if (draft.verifyCommand.isEmpty()) {
                    AppText(
                        Loc.t("尚未配置验收命令（请在桌面端配置）", "No verify command configured (set on desktop)"),
                        color = palette.text3,
                        size = 12.5.sp,
                    )
                } else {
                    AppText(
                        draft.verifyCommand,
                        color = palette.text,
                        size = 12.5.sp,
                        fontFamily = FontFamily.Monospace,
                        modifier = Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(10.dp))
                            .background(palette.surface2)
                            .padding(10.dp),
                    )
                    val hostLabel = draft.verifyRemote.ifEmpty { Loc.t("本机", "Local") }
                    val dirLabel = draft.verifyWorkDir.ifEmpty { Loc.t("成员默认目录", "Member default dir") }
                    AppText("$hostLabel · $dirLabel", color = palette.text3, size = 11.5.sp)
                    if (!draft.canVerify && draft.verifyDisabledReason.isNotEmpty()) {
                        val reasonText = when (draft.verifyDisabledReason) {
                            "remote_desktop_only" -> Loc.t("远端验收仅支持在桌面端执行", "Remote verification requires desktop")
                            "no_workdir" -> Loc.t("未找到可用的本机工作目录", "No local working directory available")
                            else -> Loc.t("当前无法执行验收", "Verification unavailable")
                        }
                        AppText(reasonText, color = palette.warning, size = 12.sp)
                    }
                    Box(
                        modifier = Modifier
                            .fillMaxWidth()
                            .height(42.dp)
                            .clip(RoundedCornerShape(11.dp))
                            .background(if (draft.canVerify && !draft.verifying) palette.primary else palette.surface2)
                            .testTag("topic-run-verify")
                            .tap(enabled = draft.canVerify && !draft.verifying) {
                                actions.runTopicVerify(draft.groupId, draft.topicId)
                            },
                        contentAlignment = Alignment.Center,
                    ) {
                        AppText(
                            if (draft.verifying) Loc.t("验收执行中…", "Running verification…") else Loc.t("执行机器验收", "Run verification"),
                            color = if (draft.canVerify && !draft.verifying) palette.onPrimary else palette.text3,
                            size = 13.5.sp,
                            weight = FontWeight.SemiBold,
                        )
                    }
                }
                if (draft.verify.output.isNotEmpty() || draft.verify.at > 0L) {
                    HLine()
                    val meta = buildString {
                        if (draft.verify.at > 0L) append(ChatHelpers.stamp(draft.verify.at))
                        if (draft.verify.durationMs > 0L) {
                            if (isNotEmpty()) append(" · ")
                            append(ChatFormat.duration(draft.verify.durationMs))
                        }
                        if (draft.verify.state.isNotEmpty()) {
                            if (isNotEmpty()) append(" · ")
                            append("exit ${draft.verify.exitCode}")
                        }
                    }
                    if (meta.isNotEmpty()) {
                        AppText(meta, color = palette.text3, size = 11.5.sp)
                    }
                    if (draft.verify.output.isNotEmpty()) {
                        AppText(
                            draft.verify.output.takeLast(1200),
                            color = palette.text2,
                            size = 11.5.sp,
                            fontFamily = FontFamily.Monospace,
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(10.dp))
                                .background(palette.surface2)
                                .padding(10.dp),
                        )
                    }
                }
            }

            if (draft.error.isNotEmpty()) {
                AppText(draft.error, color = palette.red, size = 12.5.sp, modifier = Modifier.padding(horizontal = 4.dp))
            }

            FormCard {
                WorkspaceSheetRow(
                    text = Loc.t("清空 / 归档清空话题", "Clear / Archive topic"),
                    icon = "refresh",
                    tag = "topic-settings-clear",
                    onClick = { actions.openClearTopic(draft.groupId, draft.topicId, draft.title, false) },
                )
                if (!draft.isMain) {
                    HLine()
                    WorkspaceSheetRow(
                        text = Loc.t("删除话题", "Delete topic"),
                        icon = "alert",
                        danger = true,
                        tag = "topic-settings-delete",
                        onClick = { actions.confirmDeleteTopic(draft.groupId, draft.topicId, draft.title) },
                    )
                }
            }
        }
    }
}

// ---------- Overlays & Confirm Dialogs ----------

@Composable
fun WorkspaceManageOverlayHost(state: ChatUiState, vm: ChatViewModel) {
    val sheet = state.workspaceMgmt.sheet
    if (sheet == WorkspaceSheetState.None) return
    val close: () -> Unit = {
        vm.updateMemberState { st ->
            st.copy(workspaceMgmt = st.workspaceMgmt.copy(sheet = WorkspaceSheetState.None))
        }
    }
    when (sheet) {
        is WorkspaceSheetState.ConfirmDeleteGroup -> WorkspaceConfirmDialog(
            title = if (sheet.isDm) Loc.t("删除私聊？", "Delete DM?") else Loc.t("删除群聊？", "Delete group?"),
            detail = if (sheet.isDm) {
                Loc.t("将移除与「${sheet.name}」的私聊记录，不影响项目文件。", "Removes DM history with \"${sheet.name}\". Project files stay untouched.")
            } else {
                Loc.t("将清除群聊「${sheet.name}」的全部话题与消息，不影响项目文件。", "Removes all topics and messages in \"${sheet.name}\". Project files stay untouched.")
            },
            confirmLabel = Loc.t("删除", "Delete"),
            confirmTag = "ws-confirm-delete-group",
            onCancel = close,
            onConfirm = { vm.workspaceActions.executeDeleteGroup(sheet.groupId, sheet.isDm) },
        )
        is WorkspaceSheetState.ConfirmDeleteTopic -> WorkspaceConfirmDialog(
            title = Loc.t("删除话题？", "Delete topic?"),
            detail = Loc.t("仅清除话题「${sheet.title}」的聊天记录与会话上下文。", "Removes messages and sessions for \"${sheet.title}\" only."),
            confirmLabel = Loc.t("删除", "Delete"),
            confirmTag = "ws-confirm-delete-topic",
            onCancel = close,
            onConfirm = { vm.workspaceActions.executeDeleteTopic(sheet.groupId, sheet.topicId) },
        )
        is WorkspaceSheetState.ConfirmResetDm -> WorkspaceConfirmDialog(
            title = Loc.t("重置私聊会话？", "Reset DM session?"),
            detail = Loc.t("将重置「${sheet.name}」的当前对话上下文，下次发消息会开启新会话。", "Resets the active agent session for \"${sheet.name}\"."),
            confirmLabel = Loc.t("重置", "Reset"),
            confirmTag = "ws-confirm-reset-dm",
            danger = false,
            onCancel = close,
            onConfirm = { vm.workspaceActions.executeResetDm(sheet) },
        )
        is WorkspaceSheetState.ConfirmClearTopic -> ClearTopicDialog(sheet, vm, close)
        WorkspaceSheetState.GroupAvatarPicker -> GroupAvatarPickerSheet(state, vm, close)
        WorkspaceSheetState.None -> Unit
    }
}

@Composable
private fun ClearTopicDialog(
    sheet: WorkspaceSheetState.ConfirmClearTopic,
    vm: ChatViewModel,
    onCancel: () -> Unit,
) {
    val palette = LocalPalette.current
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(palette.scrim)
            .pointerInput(Unit) { detectTapGestures { onCancel() } }
            .padding(horizontal = 24.dp),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(24.dp))
                .background(palette.surface)
                .border(1.dp, palette.hairline, RoundedCornerShape(24.dp))
                .pointerInput(Unit) { detectTapGestures { } }
                .padding(20.dp),
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            AppText(
                if (sheet.isDm) Loc.t("清空私聊消息", "Clear DM messages") else Loc.t("清空 / 归档清空话题", "Clear / Archive topic"),
                color = palette.text,
                size = 17.sp,
                weight = FontWeight.SemiBold,
            )
            AppText(
                Loc.t("清空会删除「${sheet.title}」的当前消息并重置成员会话。", "Clears messages and resets member sessions for \"${sheet.title}\"."),
                color = palette.text2,
                size = 13.sp,
            )
            Row(
                modifier = Modifier.fillMaxWidth(),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                AppText(Loc.t("清空前归档备份", "Archive before clearing"), color = palette.text, size = 13.5.sp, weight = FontWeight.Medium)
                IosSwitch(
                    checked = sheet.backup,
                    onCheckedChange = { checked ->
                        vm.workspaceActions.updateClearSheet { it.copy(backup = checked) }
                    },
                )
            }
            if (sheet.backup) {
                WorkspaceTextField(
                    value = sheet.archiveTitle,
                    onValueChange = { v -> vm.workspaceActions.updateClearSheet { it.copy(archiveTitle = v) } },
                    placeholder = Loc.t("归档标题（可选）", "Archive title (optional)"),
                    tag = "clear-archive-title",
                )
            }
            HLine()
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(42.dp)
                        .clip(RoundedCornerShape(11.dp))
                        .background(palette.surface2)
                        .tap(onClick = onCancel),
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(Loc.t("取消", "Cancel"), color = palette.text2, size = 14.sp, weight = FontWeight.Medium)
                }
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(42.dp)
                        .clip(RoundedCornerShape(11.dp))
                        .background(palette.redSoft)
                        .testTag("ws-confirm-clear-topic")
                        .tap { vm.workspaceActions.executeClearTopic(sheet) },
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(
                        if (sheet.backup) Loc.t("归档并清空", "Archive & clear") else Loc.t("确认清空", "Clear"),
                        color = palette.red,
                        size = 14.sp,
                        weight = FontWeight.SemiBold,
                    )
                }
            }
        }
    }
}

@Composable
private fun GroupAvatarPickerSheet(state: ChatUiState, vm: ChatViewModel, onClose: () -> Unit) {
    val palette = LocalPalette.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val draft = state.workspaceMgmt.groupForm ?: return
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        scope.launch {
            val result = loadAvatarPhoto(context, uri)
            result.onSuccess { encoded ->
                vm.workspaceActions.updateGroupForm { it.copy(avatar = encoded) }
                onClose()
            }.onFailure {
                vm.notify(Loc.t("头像图片处理失败", "Could not process avatar image"))
            }
        }
    }
    val groupName = draft.name.ifEmpty { Loc.t("群", "Group") }

    IosSheet(
        title = Loc.t("选择群头像", "Choose group avatar"),
        onDismiss = onClose,
        maxHeightFraction = 0.84f,
    ) {
        Column(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 6.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(40.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .background(palette.primarySoft)
                        .tap { picker.launch("image/*") },
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(Loc.t("从相册上传", "Upload photo"), color = palette.primary, size = 13.sp, weight = FontWeight.SemiBold)
                }
                Box(
                    modifier = Modifier
                        .height(40.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .background(palette.surface2)
                        .tap {
                            vm.workspaceActions.updateGroupForm { it.copy(avatar = "") }
                            onClose()
                        }
                        .padding(horizontal = 14.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(Loc.t("默认", "Default"), color = palette.text2, size = 13.sp)
                }
            }
            AppText(Loc.t("预设图标", "Presets"), color = palette.text3, size = 12.sp)
            for (row in 0 until 4) {
                Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.SpaceBetween) {
                    for (col in 0 until 4) {
                        val idx = row * 4 + col + 1
                        val key = "group:$idx"
                        val selected = draft.avatar == key
                        val itemState = state.copy(groups = listOf(GroupDto(id = "av-$idx", name = groupName, avatar = key)))
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(14.dp))
                                .border(if (selected) 2.dp else 0.dp, if (selected) palette.primary else Color.Transparent, RoundedCornerShape(14.dp))
                                .tap {
                                    vm.workspaceActions.updateGroupForm { it.copy(avatar = key) }
                                    onClose()
                                }
                                .padding(4.dp),
                        ) {
                            Avatar("group", "av-$idx", 46.dp, itemState)
                        }
                    }
                }
            }
            AppText(Loc.t("文字头像（实心 / 浅底）", "Text badges"), color = palette.text3, size = 12.sp)
            listOf("solid", "ring").forEach { style ->
                Row(
                    modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                    horizontalArrangement = Arrangement.spacedBy(8.dp),
                ) {
                    for (colorIdx in 0..6) {
                        val key = "text:$style:$colorIdx"
                        val selected = draft.avatar == key
                        val itemState = state.copy(groups = listOf(GroupDto(id = "tx-$style-$colorIdx", name = groupName, avatar = key)))
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(14.dp))
                                .border(if (selected) 2.dp else 0.dp, if (selected) palette.primary else Color.Transparent, RoundedCornerShape(14.dp))
                                .tap {
                                    vm.workspaceActions.updateGroupForm { it.copy(avatar = key) }
                                    onClose()
                                }
                                .padding(3.dp),
                        ) {
                            Avatar("group", "tx-$style-$colorIdx", 42.dp, itemState)
                        }
                    }
                }
            }
            Spacer(Modifier.height(8.dp))
        }
    }
}

@Composable
private fun WorkspaceConfirmDialog(
    title: String,
    detail: String,
    confirmLabel: String,
    confirmTag: String,
    danger: Boolean = true,
    onCancel: () -> Unit,
    onConfirm: () -> Unit,
) {
    val palette = LocalPalette.current
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(palette.scrim)
            .pointerInput(Unit) { detectTapGestures { onCancel() } }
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
                .padding(top = 22.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            AppText(title, color = palette.text, size = 17.sp, weight = FontWeight.SemiBold)
            AppText(
                detail,
                color = palette.text2,
                size = 13.5.sp,
                lineHeight = 20.sp,
                textAlign = TextAlign.Center,
                modifier = Modifier.padding(horizontal = 18.dp, vertical = 10.dp),
            )
            Spacer(Modifier.height(8.dp))
            HLine()
            Row(Modifier.fillMaxWidth()) {
                Box(
                    Modifier.weight(1f).height(48.dp).tap(onClick = onCancel),
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(Loc.t("取消", "Cancel"), color = palette.text2, size = 15.sp, weight = FontWeight.Medium)
                }
                Box(Modifier.width(1.dp).height(48.dp).background(palette.hairline))
                Box(
                    Modifier.weight(1f).height(48.dp).testTag(confirmTag).tap(onClick = onConfirm),
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(
                        confirmLabel,
                        color = if (danger) palette.red else palette.primary,
                        size = 15.sp,
                        weight = FontWeight.SemiBold,
                    )
                }
            }
        }
    }
}

// ---------- Shared mini components ----------

@Composable
private fun WorkspaceSheetDivider() {
    Box(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 5.dp)) {
        HLine()
    }
}

@Composable
private fun WorkspaceSheetRow(
    text: String,
    icon: String,
    tag: String,
    danger: Boolean = false,
    onClick: () -> Unit,
) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .testTag(tag)
            .tap(onClick = onClick)
            .padding(horizontal = 18.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        UiIcon(icon, 18.dp, if (danger) palette.red else palette.text)
        AppText(text, color = if (danger) palette.red else palette.text, size = 14.5.sp, weight = FontWeight.Medium)
        Spacer(Modifier.weight(1f))
        UiIcon("chevron-right", 16.dp, palette.text3)
    }
}

@Composable
private fun FormCard(content: @Composable () -> Unit) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(20.dp))
            .background(palette.surface)
            .border(Dp.Hairline, palette.hairline, RoundedCornerShape(20.dp))
            .padding(14.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        content()
    }
}

@Composable
private fun FieldLabel(text: String) {
    val palette = LocalPalette.current
    AppText(text, color = palette.text2, size = 12.sp, weight = FontWeight.Medium)
}

@Composable
private fun WorkspaceTextField(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    tag: String,
    minHeight: Dp = 36.dp,
    nightField: Boolean = false,
) {
    val palette = LocalPalette.current
    BasicTextField(
        value = value,
        onValueChange = onValueChange,
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = minHeight)
            .clip(RoundedCornerShape(if (nightField) 15.dp else 10.dp))
            .background(if (nightField) palette.surface else palette.surface2)
            .then(if (nightField) Modifier.border(1.dp, palette.line, RoundedCornerShape(15.dp)) else Modifier)
            .padding(horizontal = if (nightField) 15.dp else 10.dp, vertical = if (nightField) 12.dp else 8.dp)
            .testTag(tag),
        textStyle = TextStyle(color = palette.text, fontSize = if (nightField) 15.sp else 14.sp, lineHeight = 20.sp),
        cursorBrush = SolidColor(palette.primary),
        decorationBox = { inner ->
            Box {
                if (value.isEmpty()) {
                    AppText(placeholder, color = palette.text3, size = 13.5.sp)
                }
                inner()
            }
        },
    )
}

@Composable
private fun OptionPill(
    label: String,
    selected: Boolean,
    modifier: Modifier = Modifier,
    onClick: () -> Unit,
) {
    val palette = LocalPalette.current
    Box(
        modifier = modifier
            .clip(RoundedCornerShape(10.dp))
            .background(if (selected) palette.primarySoft else palette.surface2)
            .border(1.dp, if (selected) palette.primary else Color.Transparent, RoundedCornerShape(10.dp))
            .tap(onClick = onClick)
            .padding(horizontal = 10.dp, vertical = 7.dp),
        contentAlignment = Alignment.Center,
    ) {
        AppText(
            label,
            color = if (selected) palette.primary else palette.text2,
            size = 12.5.sp,
            weight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

@Composable
private fun StepperButton(glyph: String, enabled: Boolean, onClick: () -> Unit) {
    val palette = LocalPalette.current
    Box(
        modifier = Modifier
            .size(32.dp)
            .clip(CircleShape)
            .background(palette.surface2)
            .tap(enabled = enabled, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        AppText(glyph, color = if (enabled) palette.text else palette.text3.copy(alpha = 0.4f), size = 17.sp, weight = FontWeight.SemiBold)
    }
}
