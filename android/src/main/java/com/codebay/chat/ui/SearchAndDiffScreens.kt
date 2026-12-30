package com.codebay.chat.ui

import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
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
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.itemsIndexed
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.ArtifactItemDto
import com.codebay.chat.core.ChatFormat
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.DiffLineKind
import com.codebay.chat.core.Loc
import com.codebay.chat.core.SnapshotItemDto
import com.codebay.chat.core.UnifiedDiffParser
import com.codebay.chat.core.WorkspaceConstants
import com.codebay.chat.core.WorkspaceOutputsTab
import kotlinx.coroutines.launch

// ---------- Message Search Screen ----------

@Composable
fun MessageSearchScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val search = state.workspaceMgmt.search
    val actions = vm.workspaceActions

    Column(Modifier.fillMaxSize().background(palette.grouped).testTag("screen-message-search")) {
        Row(
            modifier = Modifier.fillMaxWidth().height(56.dp).background(palette.bg).padding(horizontal = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            GlassAction("chevron-left", modifier = Modifier.testTag("search-back"), onClick = vm::goBack)
            Row(
                modifier = Modifier
                    .weight(1f)
                    .height(38.dp)
                    .clip(RoundedCornerShape(50))
                    .background(palette.surface2)
                    .padding(horizontal = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                UiIcon("search", 15.dp, palette.text3)
                BasicTextField(
                    value = search.query,
                    onValueChange = actions::setSearchQuery,
                    singleLine = true,
                    textStyle = TextStyle(color = palette.text, fontSize = 14.sp),
                    cursorBrush = SolidColor(palette.primary),
                    keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                    keyboardActions = KeyboardActions(onSearch = { actions.submitSearch() }),
                    modifier = Modifier.weight(1f).testTag("workspace-search-input"),
                    decorationBox = { inner ->
                        Box {
                            if (search.query.isEmpty()) {
                                AppText(
                                    Loc.t("关键词或 #消息编号", "Keyword or #message_id"),
                                    color = palette.text3,
                                    size = 13.5.sp,
                                )
                            }
                            inner()
                        }
                    },
                )
                if (search.query.isNotEmpty()) {
                    Box(Modifier.tap { actions.setSearchQuery("") }) {
                        UiIcon("xmark", 14.dp, palette.text3)
                    }
                }
            }
            AppText(
                Loc.t("搜索", "Go"),
                color = if (search.query.isNotBlank()) palette.primary else palette.text3,
                size = 14.sp,
                weight = FontWeight.SemiBold,
                modifier = Modifier
                    .testTag("workspace-search-submit")
                    .tap(enabled = search.query.isNotBlank()) { actions.submitSearch() }
                    .padding(horizontal = 8.dp, vertical = 6.dp),
            )
        }
        if (search.topicId.isNotEmpty()) {
            Row(
                modifier = Modifier.fillMaxWidth().background(palette.bg).padding(horizontal = 14.dp, vertical = 8.dp),
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                ScopeChip(
                    label = Loc.t("当前话题", "This topic"),
                    selected = !search.scopeAllTopics,
                    tag = "search-scope-topic",
                    onClick = { actions.setSearchScopeAll(false) },
                )
                ScopeChip(
                    label = Loc.t("全部话题", "All topics"),
                    selected = search.scopeAllTopics,
                    tag = "search-scope-all",
                    onClick = { actions.setSearchScopeAll(true) },
                )
            }
        }
        HLine()
        Box(Modifier.weight(1f).fillMaxWidth()) {
            when {
                search.searching -> CenteredStatus(Loc.t("正在搜索…", "Searching…"), loading = true)
                search.disabled -> CenteredStatus(Loc.t("当前群聊已关闭共享聊天记录，无法搜索", "Shared chat history is disabled in this group"))
                search.error.isNotEmpty() -> CenteredStatus(search.error, isError = true)
                search.submittedQuery.isEmpty() -> CenteredStatus(Loc.t("输入关键词或 #编号 开始搜索", "Enter a keyword or #id to search"))
                search.hits.isEmpty() -> CenteredStatus(Loc.t("未找到匹配消息", "No matching messages"))
                else -> LazyColumn(
                    modifier = Modifier.fillMaxSize().testTag("workspace-search-results"),
                    contentPadding = PaddingValues(12.dp),
                    verticalArrangement = Arrangement.spacedBy(9.dp),
                ) {
                    items(search.hits, key = { "${it.topicId}:${it.messageId}" }) { hit ->
                        val highlight = remember(hit.snippet, search.submittedQuery) {
                            highlightedSnippet(hit.snippet, search.submittedQuery, palette.primary, palette.primarySoft)
                        }
                        Column(
                            modifier = Modifier
                                .fillMaxWidth()
                                .clip(RoundedCornerShape(14.dp))
                                .background(palette.surface)
                                .border(Dp.Hairline, palette.line, RoundedCornerShape(14.dp))
                                .testTag("search-hit-${hit.messageId}")
                                .tap { actions.openSearchHit(hit) }
                                .padding(12.dp),
                            verticalArrangement = Arrangement.spacedBy(5.dp),
                        ) {
                            Row(
                                modifier = Modifier.fillMaxWidth(),
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                AppText(
                                    "#${hit.messageId}",
                                    color = palette.primary,
                                    size = 11.5.sp,
                                    fontFamily = FontFamily.Monospace,
                                    weight = FontWeight.SemiBold,
                                )
                                AppText(
                                    hit.sender.ifEmpty { Loc.t("成员", "Member") },
                                    color = palette.text,
                                    size = 13.sp,
                                    weight = FontWeight.SemiBold,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.weight(1f),
                                )
                                if (hit.topicTitle.isNotEmpty()) {
                                    TagLabel(hit.topicTitle, "topic")
                                }
                            }
                            Text(
                                text = highlight,
                                color = palette.text2,
                                fontSize = 13.sp,
                                lineHeight = 19.sp,
                                maxLines = 3,
                                overflow = TextOverflow.Ellipsis,
                            )
                        }
                    }
                }
            }
        }
    }
}

private fun highlightedSnippet(text: String, query: String, fg: Color, bg: Color) = buildAnnotatedString {
    append(text)
    val q = query.trim().removePrefix("#")
    if (q.isEmpty()) return@buildAnnotatedString
    val lower = text.lowercase()
    val target = q.lowercase()
    var from = 0
    while (from < lower.length) {
        val idx = lower.indexOf(target, from)
        if (idx < 0) break
        addStyle(SpanStyle(color = fg, background = bg, fontWeight = FontWeight.SemiBold), idx, idx + target.length)
        from = idx + target.length
    }
}

// ---------- Workspace Outputs & Snapshots Screen ----------

@Composable
fun WorkspaceOutputsScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val out = state.workspaceMgmt.outputs
    val actions = vm.workspaceActions
    val data = out.artifactsData

    val uploadLauncher = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        scope.launch {
            readUploadDocument(context, uri).onSuccess { (name, bytes) ->
                actions.uploadArtifactFile(name, bytes)
            }.onFailure { err ->
                if (err.message == "file_too_large") {
                    vm.notify(Loc.t("文件超过 16 MiB 上限", "File exceeds 16 MiB limit"))
                } else {
                    vm.notify(Loc.t("无法读取所选文件", "Could not read selected file"))
                }
            }
        }
    }

    Column(Modifier.fillMaxSize().background(palette.grouped).testTag("screen-workspace-outputs")) {
        Row(
            modifier = Modifier.fillMaxWidth().height(56.dp).background(palette.bg).padding(horizontal = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            GlassAction("chevron-left", modifier = Modifier.testTag("outputs-back"), onClick = vm::goBack)
            Column(Modifier.weight(1f), horizontalAlignment = Alignment.CenterHorizontally) {
                AppText(Loc.t("协作产出", "Workspace outputs"), color = palette.text, size = 16.sp, weight = FontWeight.SemiBold, maxLines = 1)
                AppText(out.topicTitle, color = palette.text3, size = 11.5.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            GlassAction(
                "refresh",
                busy = out.loadingArtifacts || out.loadingSnapshots,
                onClick = { actions.refreshOutputs() },
            )
        }
        // Stats summary bar
        val stats = data.stats
        if (stats.tools > 0 || stats.tokens > 0L || stats.pendingNotes > 0 || stats.goal.isNotEmpty()) {
            Column(
                modifier = Modifier.fillMaxWidth().background(palette.bg).padding(horizontal = 14.dp, vertical = 6.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                if (stats.goal.isNotEmpty()) {
                    AppText(stats.goal, color = palette.text2, size = 12.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
                }
                Row(horizontalArrangement = Arrangement.spacedBy(12.dp)) {
                    AppText("${Loc.t("工具", "Tools")} ${stats.tools}", color = palette.text3, size = 11.5.sp)
                    AppText("${Loc.t("Token", "Tokens")} ${ChatFormat.tokenCount(stats.tokens)}", color = palette.text3, size = 11.5.sp)
                    if (stats.millis > 0L) {
                        AppText(ChatFormat.duration(stats.millis), color = palette.text3, size = 11.5.sp)
                    }
                    if (stats.pendingNotes > 0) {
                        AppText("${Loc.t("待决", "Pending")} ${stats.pendingNotes}", color = palette.warning, size = 11.5.sp)
                    }
                }
            }
        }
        // Tab bar
        Row(
            modifier = Modifier.fillMaxWidth().background(palette.bg).padding(horizontal = 14.dp, vertical = 8.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            ScopeChip(
                label = "${Loc.t("共享产物", "Artifacts")} (${data.artifacts.size})",
                selected = out.tab == WorkspaceOutputsTab.Artifacts,
                tag = "outputs-tab-artifacts",
                onClick = { actions.switchOutputsTab(WorkspaceOutputsTab.Artifacts) },
            )
            ScopeChip(
                label = "${Loc.t("代码快照", "Snapshots")} (${out.snapshots.size})",
                selected = out.tab == WorkspaceOutputsTab.Snapshots,
                tag = "outputs-tab-snapshots",
                onClick = { actions.switchOutputsTab(WorkspaceOutputsTab.Snapshots) },
            )
        }
        HLine()

        if (out.tab == WorkspaceOutputsTab.Artifacts) {
            val canUpload = data.sharedFilesEnabled && !data.topicResolved && !out.uploading
            Row(
                modifier = Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                val hint = when {
                    !data.sharedFilesEnabled -> Loc.t("当前群聊已禁用共享文件", "Shared files disabled")
                    data.topicResolved -> Loc.t("话题已解决，暂不可上传", "Topic resolved; upload disabled")
                    else -> Loc.t("单文件上限 16 MiB", "Max 16 MiB per file")
                }
                AppText(hint, color = palette.text3, size = 12.sp, modifier = Modifier.weight(1f))
                Box(
                    modifier = Modifier
                        .testTag("outputs-upload-button")
                        .clip(RoundedCornerShape(50))
                        .background(if (canUpload) palette.primary else palette.surface2)
                        .tap(enabled = canUpload) { uploadLauncher.launch(arrayOf("*/*")) }
                        .padding(horizontal = 14.dp, vertical = 7.dp),
                ) {
                    AppText(
                        if (out.uploading) Loc.t("上传中…", "Uploading…") else Loc.t("上传文件", "Upload file"),
                        color = if (canUpload) palette.onPrimary else palette.text3,
                        size = 12.5.sp,
                        weight = FontWeight.SemiBold,
                    )
                }
            }
            Box(Modifier.weight(1f).fillMaxWidth()) {
                when {
                    out.loadingArtifacts && data.artifacts.isEmpty() -> CenteredStatus(Loc.t("加载产物中…", "Loading artifacts…"), loading = true)
                    out.error.isNotEmpty() && data.artifacts.isEmpty() -> CenteredStatus(out.error, isError = true)
                    data.artifacts.isEmpty() -> CenteredStatus(Loc.t("暂无共享产物", "No shared artifacts yet"))
                    else -> LazyColumn(
                        modifier = Modifier.fillMaxSize().testTag("outputs-artifacts-list"),
                        contentPadding = PaddingValues(start = 12.dp, end = 12.dp, bottom = 24.dp),
                        verticalArrangement = Arrangement.spacedBy(9.dp),
                    ) {
                        items(data.artifacts, key = { "${it.id}:${it.version}" }) { item ->
                            ArtifactRow(item) { actions.openArtifactPreview(item) }
                        }
                    }
                }
            }
        } else {
            AppText(
                Loc.t("只读代码变更预览 · 为避免误触，暂不开放手机端一键回滚", "Read-only diff preview · Revert is desktop-only"),
                color = palette.text3,
                size = 12.sp,
                modifier = Modifier.padding(horizontal = 14.dp, vertical = 10.dp),
            )
            Box(Modifier.weight(1f).fillMaxWidth()) {
                when {
                    out.loadingSnapshots && out.snapshots.isEmpty() -> CenteredStatus(Loc.t("加载快照中…", "Loading snapshots…"), loading = true)
                    out.error.isNotEmpty() && out.snapshots.isEmpty() -> CenteredStatus(out.error, isError = true)
                    out.snapshots.isEmpty() -> CenteredStatus(Loc.t("暂无代码变更快照", "No snapshots recorded"))
                    else -> LazyColumn(
                        modifier = Modifier.fillMaxSize().testTag("outputs-snapshots-list"),
                        contentPadding = PaddingValues(start = 12.dp, end = 12.dp, bottom = 24.dp),
                        verticalArrangement = Arrangement.spacedBy(9.dp),
                    ) {
                        items(out.snapshots, key = { it.messageId }) { item ->
                            SnapshotRow(item) { actions.openSnapshotDiff(item) }
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun ArtifactRow(item: ArtifactItemDto, onClick: () -> Unit) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(palette.surface)
            .border(Dp.Hairline, palette.line, RoundedCornerShape(14.dp))
            .testTag("artifact-item-${item.id}")
            .tap(onClick = onClick)
            .padding(12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Box(
            modifier = Modifier.size(38.dp).clip(RoundedCornerShape(10.dp)).background(palette.primarySoft),
            contentAlignment = Alignment.Center,
        ) {
            UiIcon(if (item.mime.startsWith("image/")) "image" else "code", 18.dp, palette.primary)
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                AppText(item.name, color = palette.text, size = 14.sp, weight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f, fill = false))
                AppText("v${item.version}", color = palette.text3, size = 11.sp, fontFamily = FontFamily.Monospace)
            }
            AppText(
                "${item.author.ifEmpty { Loc.t("成员", "Member") }} · ${WorkspaceConstants.formatBytes(item.size.toLong())}",
                color = palette.text3,
                size = 11.5.sp,
            )
            if (item.description.isNotEmpty()) {
                AppText(item.description, color = palette.text2, size = 12.sp, maxLines = 2, overflow = TextOverflow.Ellipsis)
            }
        }
        UiIcon("chevron-right", 16.dp, palette.text3)
    }
}

@Composable
private fun SnapshotRow(item: SnapshotItemDto, onClick: () -> Unit) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(14.dp))
            .background(palette.surface)
            .border(Dp.Hairline, palette.line, RoundedCornerShape(14.dp))
            .testTag("snapshot-item-${item.messageId}")
            .tap(onClick = onClick)
            .padding(12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(3.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                AppText("#${item.messageId}", color = palette.primary, size = 12.sp, fontFamily = FontFamily.Monospace, weight = FontWeight.SemiBold)
                AppText(
                    item.memberName.ifEmpty { item.memberHandle.ifEmpty { Loc.t("成员", "Member") } },
                    color = palette.text,
                    size = 14.sp,
                    weight = FontWeight.SemiBold,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
                if (item.remote.isNotEmpty()) {
                    TagLabel(item.remote, "host")
                }
            }
            val hashes = if (item.hasAfter) "${item.beforeShort} → ${item.afterShort}" else "${item.beforeShort} → ${Loc.t("当前", "HEAD")}"
            AppText(hashes, color = palette.text3, size = 11.5.sp, fontFamily = FontFamily.Monospace)
            if (item.workDir.isNotEmpty()) {
                AppText(item.workDir, color = palette.text3, size = 11.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
        }
        Column(horizontalAlignment = Alignment.End, verticalArrangement = Arrangement.spacedBy(4.dp)) {
            if (item.createdAt > 0L) {
                AppText(ChatHelpers.stamp(item.createdAt), color = palette.text3, size = 11.sp)
            }
            UiIcon("chevron-right", 16.dp, palette.text3)
        }
    }
}

// ---------- Read-only Unified Diff Screen ----------

@Composable
fun SnapshotDiffScreen(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val diffState = state.workspaceMgmt.diff
    val actions = vm.workspaceActions
    val diff = diffState.diff
    val parsedLines = remember(diff?.patch) { UnifiedDiffParser.parse(diff?.patch.orEmpty()) }
    val addBg = if (palette.dark) Color(0x284CC38A) else Color(0xFFE6F9EE)
    val addFg = if (palette.dark) Color(0xFF7BE0A9) else Color(0xFF1A7A43)
    val delBg = if (palette.dark) Color(0x28FF6B66) else Color(0xFFFFEEEC)
    val delFg = if (palette.dark) Color(0xFFFF9A96) else Color(0xFFB3261E)
    val hunkBg = if (palette.dark) Color(0x24409CFF) else Color(0xFFEBF3FF)

    Column(Modifier.fillMaxSize().background(palette.bg).testTag("screen-snapshot-diff")) {
        Row(
            modifier = Modifier.fillMaxWidth().height(56.dp).background(palette.bg).padding(horizontal = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            GlassAction("chevron-left", modifier = Modifier.testTag("diff-back"), onClick = vm::goBack)
            Column(Modifier.weight(1f), horizontalAlignment = Alignment.CenterHorizontally) {
                AppText(Loc.t("只读 Diff · #${diffState.messageId}", "Read-only Diff · #${diffState.messageId}"), color = palette.text, size = 15.5.sp, weight = FontWeight.SemiBold)
                if (diffState.memberName.isNotEmpty()) {
                    AppText(diffState.memberName, color = palette.text3, size = 11.5.sp, maxLines = 1)
                }
            }
            Spacer(Modifier.width(44.dp))
        }
        Row(
            modifier = Modifier.fillMaxWidth().padding(horizontal = 12.dp, vertical = 6.dp),
            horizontalArrangement = Arrangement.spacedBy(8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            ScopeChip(
                label = Loc.t("本轮变更", "Turn diff"),
                selected = !diffState.toCurrent,
                tag = "diff-mode-turn",
                onClick = { actions.toggleSnapshotDiffMode(false) },
            )
            ScopeChip(
                label = Loc.t("对比当前工作区", "vs Current"),
                selected = diffState.toCurrent,
                tag = "diff-mode-current",
                onClick = { actions.toggleSnapshotDiffMode(true) },
            )
            Spacer(Modifier.weight(1f))
            ScopeChip(
                label = if (diffState.wrap) Loc.t("不换行", "No wrap") else Loc.t("换行", "Wrap"),
                selected = diffState.wrap,
                tag = "diff-wrap-toggle",
                onClick = actions::toggleSnapshotDiffWrap,
            )
        }
        if (diff != null && diffState.error.isEmpty()) {
            Row(
                modifier = Modifier.fillMaxWidth().background(palette.surface2).padding(horizontal = 14.dp, vertical = 7.dp),
                horizontalArrangement = Arrangement.spacedBy(12.dp),
                verticalAlignment = Alignment.CenterVertically,
            ) {
                AppText("${diff.filesChanged} ${Loc.t("文件", "files")}", color = palette.text2, size = 12.sp, weight = FontWeight.Medium)
                AppText("+${diff.additions}", color = addFg, size = 12.sp, fontFamily = FontFamily.Monospace, weight = FontWeight.SemiBold)
                AppText("-${diff.deletions}", color = delFg, size = 12.sp, fontFamily = FontFamily.Monospace, weight = FontWeight.SemiBold)
                if (diff.truncated) {
                    AppText(
                        Loc.t("已截断（总 ${WorkspaceConstants.formatBytes(diff.totalBytes.toLong())}）", "Truncated (${WorkspaceConstants.formatBytes(diff.totalBytes.toLong())})"),
                        color = palette.warning,
                        size = 11.5.sp,
                    )
                }
            }
        }
        HLine()
        Box(Modifier.weight(1f).fillMaxWidth()) {
            when {
                diffState.loading -> CenteredStatus(Loc.t("正在计算 Diff…", "Loading diff…"), loading = true)
                diffState.error.isNotEmpty() -> Column(
                    modifier = Modifier.fillMaxSize().padding(24.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.Center,
                ) {
                    AppText(diffState.error, color = palette.red, size = 13.5.sp)
                    Box(
                        modifier = Modifier
                            .padding(top = 12.dp)
                            .clip(RoundedCornerShape(50))
                            .background(palette.primarySoft)
                            .tap { actions.retrySnapshotDiff() }
                            .padding(horizontal = 16.dp, vertical = 7.dp),
                    ) {
                        AppText(Loc.t("重试", "Retry"), color = palette.primary, size = 13.sp, weight = FontWeight.SemiBold)
                    }
                }
                parsedLines.isEmpty() -> CenteredStatus(Loc.t("无文件变更", "No changes"))
                else -> {
                    val hScroll = rememberScrollState()
                    LazyColumn(
                        modifier = Modifier.fillMaxSize().testTag("diff-lines-list"),
                        contentPadding = PaddingValues(vertical = 8.dp),
                    ) {
                        itemsIndexed(parsedLines, key = { idx, _ -> idx }) { _, line ->
                            val bg = when (line.kind) {
                                DiffLineKind.Add -> addBg
                                DiffLineKind.Remove -> delBg
                                DiffLineKind.Hunk -> hunkBg
                                DiffLineKind.FileHeader -> palette.surface2
                                DiffLineKind.Context -> Color.Transparent
                            }
                            val fg = when (line.kind) {
                                DiffLineKind.Add -> addFg
                                DiffLineKind.Remove -> delFg
                                DiffLineKind.Hunk -> palette.primary
                                DiffLineKind.FileHeader -> palette.text
                                DiffLineKind.Context -> palette.text2
                            }
                            val gutter = when {
                                line.kind == DiffLineKind.Add -> line.newLine?.toString().orEmpty()
                                line.kind == DiffLineKind.Remove -> line.oldLine?.toString().orEmpty()
                                line.kind == DiffLineKind.Context && line.newLine != null -> line.newLine.toString()
                                else -> ""
                            }
                            Row(
                                modifier = Modifier
                                    .fillMaxWidth()
                                    .background(bg)
                                    .padding(horizontal = 8.dp, vertical = if (line.kind == DiffLineKind.FileHeader) 5.dp else 1.5.dp),
                                verticalAlignment = Alignment.Top,
                            ) {
                                AppText(
                                    gutter.padStart(4, ' '),
                                    color = palette.text3,
                                    size = 10.5.sp,
                                    fontFamily = FontFamily.Monospace,
                                    modifier = Modifier.width(38.dp),
                                )
                                val weight = if (line.kind == DiffLineKind.FileHeader) FontWeight.SemiBold else FontWeight.Normal
                                if (diffState.wrap) {
                                    Text(
                                        text = line.text,
                                        color = fg,
                                        fontSize = 12.sp,
                                        lineHeight = 17.sp,
                                        fontFamily = FontFamily.Monospace,
                                        fontWeight = weight,
                                        softWrap = true,
                                        modifier = Modifier.weight(1f),
                                    )
                                } else {
                                    Box(
                                        modifier = Modifier
                                            .weight(1f)
                                            .horizontalScroll(hScroll),
                                    ) {
                                        Text(
                                            text = line.text,
                                            color = fg,
                                            fontSize = 12.sp,
                                            lineHeight = 17.sp,
                                            fontFamily = FontFamily.Monospace,
                                            fontWeight = weight,
                                            softWrap = false,
                                            maxLines = 1,
                                        )
                                    }
                                }
                            }
                        }
                    }
                }
            }
        }
    }
}

// ---------- Shared helpers ----------

@Composable
private fun ScopeChip(label: String, selected: Boolean, tag: String, onClick: () -> Unit) {
    val palette = LocalPalette.current
    Box(
        modifier = Modifier
            .testTag(tag)
            .clip(RoundedCornerShape(50))
            .background(if (selected) palette.primarySoft else palette.surface2)
            .tap(onClick = onClick)
            .padding(horizontal = 12.dp, vertical = 6.dp),
    ) {
        AppText(
            label,
            color = if (selected) palette.primary else palette.text2,
            size = 12.sp,
            weight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
        )
    }
}

@Composable
private fun CenteredStatus(text: String, loading: Boolean = false, isError: Boolean = false) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier.fillMaxSize().padding(24.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        if (loading) {
            CircularProgressIndicator(Modifier.size(22.dp), color = palette.primary, strokeWidth = 2.dp)
            Spacer(Modifier.height(10.dp))
        }
        AppText(
            text,
            color = if (isError) palette.red else palette.text3,
            size = 13.sp,
        )
    }
}
