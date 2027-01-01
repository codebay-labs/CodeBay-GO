package com.codebay.chat.ui

import android.net.Uri
import android.webkit.WebResourceRequest
import android.webkit.WebResourceResponse
import android.webkit.WebView
import android.webkit.WebViewClient
import android.webkit.WebChromeClient
import android.webkit.PermissionRequest
import android.webkit.WebSettings
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.material3.AlertDialog
import androidx.compose.material3.TextButton
import androidx.compose.material3.OutlinedTextField
import androidx.compose.material3.Checkbox
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.DropdownMenuItem
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.compose.material3.Text
import com.codebay.chat.core.*
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import java.io.ByteArrayInputStream

@Composable
private fun DeliveryHeader(title: String, subtitle: String, vm: ChatViewModel, busy: Boolean = false, refresh: (() -> Unit)? = null) {
    val p = LocalPalette.current
    Row(Modifier.fillMaxWidth().height(60.dp).background(p.bg).padding(horizontal = 10.dp), verticalAlignment = Alignment.CenterVertically) {
        GlassAction("chevron-left", modifier = Modifier.testTag("delivery-back"), onClick = vm::goBack)
        Column(Modifier.weight(1f), horizontalAlignment = Alignment.CenterHorizontally) {
            AppText(title, size = 16.sp, weight = FontWeight.Bold, color = p.text, maxLines = 1, overflow = TextOverflow.Ellipsis)
            if (subtitle.isNotBlank()) AppText(subtitle, size = 11.5.sp, color = p.text3, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
        if (refresh != null) GlassAction("refresh", busy = busy, onClick = refresh) else Spacer(Modifier.width(40.dp))
    }
    HLine()
}

@Composable
private fun DeliveryFilter(label: String, selected: String, options: List<String>, tag: String, change: (String) -> Unit) {
    var open by remember { mutableStateOf(false) }
    val p = LocalPalette.current
    Box {
        NightRailChip(if (selected.isEmpty()) label else "$label · $selected", { open = true }, Modifier.testTag(tag))
        DropdownMenu(expanded = open, onDismissRequest = { open = false }, modifier = Modifier.background(p.surface)) {
            (listOf("") + options).forEach { option -> DropdownMenuItem(text = { AppText(option.ifEmpty { Loc.t("全部", "All") }, color = p.text, size = 13.sp) }, onClick = { open = false; change(option) }) }
        }
    }
}

private fun deliveryStatus(status: String): String = when (status) {
    "published" -> Loc.t("已发布", "Published")
    "completed", "success", "done", "passed", "ok" -> Loc.t("已完成", "Completed")
    "failed", "error" -> Loc.t("失败", "Failed")
    "running", "pending", "streaming", "in_progress" -> Loc.t("进行中", "In progress")
    "cancelled", "canceled" -> Loc.t("已中断", "Cancelled")
    "queued" -> Loc.t("等待执行", "Queued")
    "partial" -> Loc.t("部分完成", "Partial")
    "awaiting_approval" -> Loc.t("待审批", "Approval needed")
    "decision_needed" -> Loc.t("待决策", "Decision needed")
    "blocked" -> Loc.t("已阻塞", "Blocked")
    "awaiting_response" -> Loc.t("待回复", "Awaiting response")
    "answered" -> Loc.t("已回复", "Answered")
    else -> status.ifBlank { Loc.t("未知", "Unknown") }
}

private fun deliveryCoverage(value: String): String = when (value) {
    "complete", "workspace_delta", "complete_git_tree" -> Loc.t("完整变更证据", "Complete change evidence")
    "partial", "partial_evidence_rejected", "partial_nested_repositories" -> Loc.t("部分变更证据", "Partial change evidence")
    "baseline_pending" -> Loc.t("正在收集基线", "Collecting baseline")
    "baseline_unavailable" -> Loc.t("缺少改动前基线", "Baseline unavailable")
    "not_applicable" -> Loc.t("无需文件变更", "No file changes required")
    "best_effort" -> Loc.t("尽力记录，可能不完整", "Best-effort evidence")
    "selected_results" -> Loc.t("用户选定阶段范围", "User-defined milestone scope")
    "request_stage" -> Loc.t("需求及完整协作链路", "Request and collaboration chain")
    "causal_unknown" -> Loc.t("历史成果，需求归属未知", "Historical result; request unlinked")
    else -> if (value.isBlank()) "" else Loc.t("覆盖范围待确认", "Coverage unverified")
}
private fun deliveryOperation(value: String) = when (value) {
    "modify", "modified", "M" -> Loc.t("修改", "Modified")
    "add", "added", "A" -> Loc.t("新增", "Added")
    "delete", "deleted", "D" -> Loc.t("删除", "Deleted")
    "rename", "renamed", "R" -> Loc.t("重命名", "Renamed")
    else -> Loc.t("变更", "Changed")
}
private fun deliveryAttribution(value: String) = when (value) {
    "tracked", "attributed", "agent", "observed" -> Loc.t("已记录归属", "Attributed")
    "ambiguous", "shared", "concurrent", "unattributed" -> Loc.t("并发修改，归属不确定", "Concurrent, attribution uncertain")
    else -> if (value.isBlank()) "" else Loc.t("归属待确认", "Attribution unverified")
}

private fun deliveryArtifactSubtitle(artifact: DeliveryArtifact): String = listOfNotNull(
    if (artifact.version > 1) "v${artifact.version}" else null,
    WorkspaceConstants.formatBytes(artifact.size),
    if (artifact.sourceOnly) Loc.t("预览需来源节点在线", "Preview requires origin online") else null
).joinToString(" · ")

@Composable
private fun DeliveryCard(item: DeliveryItem, click: () -> Unit) {
    val p = LocalPalette.current
    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(p.surface).border(1.dp, p.line, RoundedCornerShape(20.dp)).tap(onClick = click).testTag("delivery-card-${item.id}").padding(16.dp), verticalArrangement = Arrangement.spacedBy(9.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Box(Modifier.size(34.dp).clip(RoundedCornerShape(10.dp)).background(p.primarySoft), contentAlignment = Alignment.Center) { UiIcon(if (item.kind == "milestone") "star" else "code", 18.dp, p.primary) }
            Column(Modifier.weight(1f)) {
                AppText(item.title.ifBlank { Loc.t("未命名成果", "Untitled deliverable") }, color = p.text, size = 15.sp, weight = FontWeight.Bold, maxLines = 2, overflow = TextOverflow.Ellipsis)
                val identity = if (item.kind == "stage") item.contributors.take(3) else listOf(item.author)
                if (identity.any(String::isNotBlank)) AppText(identity.filter(String::isNotBlank).joinToString(" · "), color = p.text2, size = 11.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
                if (item.createdAt > 0) AppText(java.time.format.DateTimeFormatter.ofPattern("MM-dd HH:mm").withZone(java.time.ZoneId.systemDefault()).format(java.time.Instant.ofEpochMilli(item.createdAt)), color = p.text3, size = 10.sp)
            }
            AppText(deliveryStatus(item.taskStatus.ifBlank { item.status }), color = if (item.status in setOf("failed", "error")) p.red else p.primary, size = 11.sp, weight = FontWeight.Bold)
        }
        val description = if (item.kind == "stage") item.requestExcerpt.ifBlank { item.summary } else item.summary
        if (description.isNotBlank()) AppText(description, color = p.text2, size = 13.sp, maxLines = 3, overflow = TextOverflow.Ellipsis)
        Row(horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.CenterVertically) {
            if (item.kind == "stage") {
                AppText(Loc.t("${item.turnCount} 轮协作", "${item.turnCount} turns"), color = p.text2, size = 11.sp)
                if (item.fileCount > 0) AppText(Loc.t("${item.fileCount} 个改动文件", "${item.fileCount} changed files"), color = p.text3, size = 11.sp)
                if (item.testCount > 0) AppText(Loc.t("${item.testCount} 项验证", "${item.testCount} tests"), color = p.text3, size = 11.sp)
            } else if (item.kind == "milestone") AppText(Loc.t("关联 ${item.resultIds.size} 项成果", "${item.resultIds.size} linked results"), color = p.text2, size = 11.sp)
            else if (item.kind != "artifact") {
                AppText(Loc.t("${item.changes.size} 个文件", "${item.changes.size} files"), color = p.text3, size = 11.sp)
                AppText("+${item.changes.sumOf { it.added }}", color = p.green, size = 11.sp)
                AppText("−${item.changes.sumOf { it.removed }}", color = p.red, size = 11.sp)
            }
            val artifacts = if (item.kind == "stage") item.artifactCount else item.artifacts.size.toLong()
            if (artifacts > 0) AppText(Loc.t("$artifacts 个交付文件", "$artifacts delivered files"), color = p.text3, size = 11.sp)
        }
        if (item.kind == "stage") item.artifacts.take(4).forEach { artifact ->
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                UiIcon("folder", 16.dp, p.text3)
                AppText(artifact.name, color = p.text, size = 13.sp, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
                if (artifact.version > 1) AppText("v${artifact.version}", color = p.text3, size = 11.sp)
            }
        }
        if (item.syncState == "source_only") AppText(Loc.t("部分文件需来源节点在线", "Some files require origin online"), color = p.warning, size = 11.sp)
        else if (item.syncState == "partial") AppText(Loc.t("部分内容暂不可读取", "Some content unavailable"), color = p.warning, size = 11.sp)
    }
}

@Composable
fun DeliverablesScreen(state: ChatUiState, vm: ChatViewModel) {
    val p = LocalPalette.current; val d = state.delivery; val actions = vm.deliveryActions
    val context = LocalContext.current; val scope = rememberCoroutineScope()
    val upload = rememberLauncherForActivityResult(ActivityResultContracts.OpenDocument()) { uri ->
        if (uri != null) scope.launch {
            readUploadDocument(context, uri).onSuccess { (name, bytes) -> actions.uploadArtifact(name, bytes) }.onFailure { vm.notify(Loc.t("无法读取所选文件或超过大小限制", "Cannot read file or file too large")) }
        }
    }
    Column(Modifier.fillMaxSize().background(p.bg).testTag("screen-deliverables")) {
        DeliveryHeader(Loc.t("成果中心", "Deliverables"), d.title, vm, d.loading) { actions.refresh() }
        Column(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(8.dp)) {
            AppText(if (d.messageId > 0) Loc.t("当前消息 · 精确关联成果", "Selected message · linked results") else if (d.topicId.isEmpty()) Loc.t("整个群聊 · 所有话题", "Entire group · all topics") else Loc.t("当前会话", "Current conversation"), color = p.primary, size = 12.sp, weight = FontWeight.Bold)
            AppText(Loc.t("每项需求，一个完整成果阶段", "One result stage per request"), color = p.text, size = 18.sp, weight = FontWeight.Bold)
            Row(Modifier.horizontalScroll(rememberScrollState()), horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                DeliveryFilter(Loc.t("成员", "Author"), d.authorFilter, d.items.flatMap { if (it.kind == "stage") it.contributors else listOf(it.author) }.filter(String::isNotBlank).distinct().sorted(), "delivery-filter-author") { actions.filter(author = it) }
                DeliveryFilter(Loc.t("节点", "Node"), d.nodeFilter, d.items.flatMap { if (it.kind == "stage") it.hosts else listOf(it.node) }.filter(String::isNotBlank).distinct().sorted(), "delivery-filter-node") { actions.filter(node = it) }
                DeliveryFilter(Loc.t("状态", "Status"), d.statusFilter, d.items.map { it.status }.filter(String::isNotBlank).distinct().sorted(), "delivery-filter-status") { actions.filter(status = it) }
            }
            if (d.messageId == 0L && (d.topicId.isNotEmpty() || state.routes["group:${d.groupId}"]?.topicId.orEmpty().isNotEmpty())) NightRailChip(if (d.uploading) Loc.t("共享中…", "Sharing…") else Loc.t("+ 共享文件", "+ Share file"), { if (!d.uploading) upload.launch(arrayOf("*/*")) }, Modifier.testTag("delivery-share"), "folder")
            if (d.error.isNotEmpty()) AppText(d.error, color = p.warning, size = 12.sp)
        }
        if (d.loading && d.items.isEmpty()) Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator(color = p.primary) }
        else LazyColumn(Modifier.weight(1f), contentPadding = PaddingValues(start = 18.dp, end = 18.dp, bottom = 24.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) {
            if (d.visibleItems().isEmpty()) item { AppText(Loc.t("暂无已记录成果", "No recorded deliverables yet"), color = p.text3, size = 14.sp, modifier = Modifier.padding(16.dp)) }
            items(d.visibleItems(), key = { "${it.id}:${it.version}" }) { item -> DeliveryCard(item) { actions.detail(item) } }
            if (d.nextBefore > 0) item { NightRailChip(if (d.loading) Loc.t("加载中…", "Loading…") else Loc.t("加载更多", "Load more"), { actions.refresh(true) }, Modifier.testTag("delivery-more")) }
        }
    }
}

@Composable
private fun DeliveryRow(title: String, subtitle: String, icon: String, tag: String, click: () -> Unit) {
    val p = LocalPalette.current
    Row(Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(p.surface).tap(onClick = click).testTag(tag).padding(12.dp), horizontalArrangement = Arrangement.spacedBy(10.dp), verticalAlignment = Alignment.CenterVertically) {
        UiIcon(icon, 19.dp, p.primary)
        Column(Modifier.weight(1f)) { AppText(title, color = p.text, size = 13.sp, weight = FontWeight.SemiBold, maxLines = 2, overflow = TextOverflow.Ellipsis); if (subtitle.isNotBlank()) AppText(subtitle, color = p.text3, size = 11.sp, maxLines = 2, overflow = TextOverflow.Ellipsis) }
        UiIcon("chevron-right", 14.dp, p.text3)
    }
}

@Composable
fun DeliverableDetailScreen(state: ChatUiState, vm: ChatViewModel) {
    val p = LocalPalette.current; val item = state.delivery.selected ?: return; val actions = vm.deliveryActions
    var requestExpanded by remember(item.id) { mutableStateOf(false) }
    Column(Modifier.fillMaxSize().background(p.bg).testTag("screen-deliverable-detail")) {
        DeliveryHeader(if (item.kind == "stage") Loc.t("需求阶段详情", "Request stage") else Loc.t("成果详情", "Deliverable detail"), item.title, vm, state.delivery.stageLoading, if (item.kind == "stage") ({ actions.refreshStage() }) else null)
        LazyColumn(Modifier.weight(1f).testTag("delivery-detail-content"), contentPadding = PaddingValues(18.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            if (item.kind == "stage") {
                item {
                    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(20.dp)).background(p.surface).border(1.dp, p.line, RoundedCornerShape(20.dp)).padding(16.dp), verticalArrangement = Arrangement.spacedBy(9.dp)) {
                        AppText(Loc.t("原始需求", "Original request"), size = 12.sp, color = p.primary, weight = FontWeight.Bold)
                        val request = item.requestText.ifBlank { item.requestExcerpt.ifBlank { item.title } }
                        SelectionContainer { AppText(request, size = 15.sp, color = p.text, maxLines = if (requestExpanded) Int.MAX_VALUE else 3, overflow = TextOverflow.Ellipsis, modifier = Modifier.testTag("delivery-request-text")) }
                        Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                            NightRailChip(if (requestExpanded) Loc.t("收起", "Collapse") else Loc.t("展开", "Expand"), { requestExpanded = !requestExpanded }, Modifier.testTag("delivery-request-expand"))
                            NightRailChip(Loc.t("定位原消息", "Locate original"), { actions.locateOriginal(item) }, Modifier.testTag("delivery-request-locate"))
                        }
                        if (requestExpanded && item.requestTextTruncated) AppText(Loc.t("完整内容请查看原消息", "See original message for full text"), color = p.text3, size = 11.sp)
                        if (item.initiator.isNotBlank()) AppText(Loc.t("发起人：${item.initiator}", "Initiator: ${item.initiator}"), color = p.text3, size = 11.sp)
                    }
                }
                item { AppText(Loc.t("处理状态与成果", "Progress and results"), color = p.text, size = 15.sp, weight = FontWeight.Bold) }
                item {
                    Row(Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(p.surface).padding(12.dp), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                        Column(Modifier.weight(1f)) {
                            AppText(deliveryStatus(item.taskStatus.ifBlank { item.status }), color = if (item.status == "error") p.red else p.primary, size = 15.sp, weight = FontWeight.Bold)
                            AppText(Loc.t("${item.turnCount} 轮协作 · ${item.fileCount} 个文件 · ${item.artifactCount} 个产物 · ${item.testCount} 项验证", "${item.turnCount} turns · ${item.fileCount} files · ${item.artifactCount} artifacts · ${item.testCount} tests"), color = p.text3, size = 11.sp)
                            if (item.syncState == "source_only") AppText(Loc.t("大文件仅保留于来源节点", "Large files remain on origin"), color = p.warning, size = 11.sp)
                            else if (item.syncState !in setOf("available", "replicated")) AppText(Loc.t("部分同步 / 内容待确认", "Partially synced / unverified"), color = p.warning, size = 11.sp)
                        }
                    }
                }
                if (item.taskResult.isNotBlank() || item.summary.isNotBlank() || item.assignees.isNotEmpty() || item.verifiers.isNotEmpty() || item.verdict.isNotBlank()) item {
                    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(p.surface).padding(12.dp), verticalArrangement = Arrangement.spacedBy(6.dp)) {
                        if (item.assignees.isNotEmpty()) AppText(Loc.t("处理：", "Assignees: ") + item.assignees.joinToString(" · "), color = p.text2, size = 12.sp)
                        if (item.verifiers.isNotEmpty()) AppText(Loc.t("验证：", "Verifiers: ") + item.verifiers.joinToString(" · "), color = p.text2, size = 12.sp)
                        if (item.verdict.isNotBlank()) AppText(Loc.t("验收：", "Verdict: ") + deliveryStatus(item.verdict), color = p.text, size = 12.sp)
                        val result = item.taskResult.ifBlank { item.summary }
                        if (result.isNotBlank()) SelectionContainer { AppText(result, color = p.text, size = 13.sp) }
                    }
                }
                if (item.pendingNotes.isNotEmpty()) item { AppText(Loc.t("待决与阻塞", "Pending decisions and blockers"), color = p.text, size = 15.sp, weight = FontWeight.Bold) }
                items(item.pendingNotes) { note ->
                    DeliveryRow(note.text, note.kind, "code", "delivery-note-${note.source}") { if (note.source > 0) actions.locateOriginal(item, note.source) }
                }
                if (item.runtimeMembers.isNotEmpty()) item { AppText(Loc.t("当前处理", "Current work"), color = p.text, size = 15.sp, weight = FontWeight.Bold) }
                items(item.runtimeMembers, key = { "${it.memberId}:${it.messageId}:${it.queueId}" }) { member ->
                    val live = RuntimeHelpers.memberRuntimeInTopic(state, item.groupId, item.topicId, member.memberId)
                    val activeMatches = member.messageId > 0 && live?.activeMsgId == member.messageId && member.state != "queued"
                    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(p.surface).padding(12.dp), verticalArrangement = Arrangement.spacedBy(7.dp)) {
                        AppText(member.name.ifBlank { member.memberId } + " · " + deliveryStatus(member.state), color = p.text, size = 13.sp, weight = FontWeight.Bold)
                        AppText(listOf(member.host, member.agentKind).filter(String::isNotBlank).joinToString(" · "), color = p.text3, size = 11.sp)
                        if (activeMatches) {
                            NightRailChip(Loc.t("当前执行控制", "Current execution"), { vm.runtimeActions.openMemberActions(item.groupId, item.topicId, member.memberId) }, Modifier.testTag("delivery-runtime-${member.memberId}"))
                            val pending = RuntimeHelpers.pendingForTopic(state, item.groupId, item.topicId).filter { it.memberId == member.memberId }
                            pending.forEach { RuntimePendingCard(state, vm, item.groupId, it, showStageLink = false) }
                        }
                        if (member.state == "queued" && member.queueId.isNotBlank() && live?.queue?.any { it.id == member.queueId } == true && !state.runtime.busy) Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                            NightRailChip(Loc.t("优先执行", "Promote"), { vm.runtimeActions.queueOp(item.groupId, item.topicId, member.memberId, "promote", member.queueId); actions.refreshStage() })
                            NightRailChip(Loc.t("移除此项", "Remove"), { vm.runtimeActions.queueOp(item.groupId, item.topicId, member.memberId, "remove", member.queueId); actions.refreshStage() })
                        }
                    }
                }
                val files = (item.artifacts.map { item to it } + state.delivery.stageItems.flatMap { child -> child.artifacts.map { child to it } }).distinctBy { (_, artifact) -> artifact.id to artifact.version }
                if (files.isNotEmpty()) item { AppText(Loc.t("交付文件", "Delivered files"), color = p.text, size = 15.sp, weight = FontWeight.Bold) }
                items(files, key = { (_, artifact) -> "stage-file:${artifact.id}:${artifact.version}" }) { (owner, artifact) ->
                    DeliveryRow(artifact.name, deliveryArtifactSubtitle(artifact), "folder", "delivery-stage-artifact-${owner.id}-${artifact.id}") { actions.openArtifact(owner, artifact) }
                }
                item { AppText(Loc.t("协作过程 · ${item.turnCount} 轮", "Collaboration · ${item.turnCount} turns"), color = p.text, size = 15.sp, weight = FontWeight.Bold) }
                if (state.delivery.stageError.isNotEmpty()) item { AppText(state.delivery.stageError, color = p.warning, size = 12.sp) }
                if (state.delivery.stageLoading && state.delivery.stageItems.isEmpty()) item { Box(Modifier.fillMaxWidth().padding(12.dp), contentAlignment = Alignment.Center) { CircularProgressIndicator(color = p.primary) } }
                if (!state.delivery.stageLoading && state.delivery.stageItems.isEmpty()) item { AppText(Loc.t("暂无已记录的协作成果", "No recorded collaboration results yet"), color = p.text3, size = 13.sp) }
                items(state.delivery.stageItems.filter { it.kind != "artifact" }, key = { "${it.id}:${it.version}" }) { result ->
                    Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                        DeliveryCard(result.copy(artifacts = emptyList())) { actions.detail(result) }
                        result.changes.take(3).forEach { change ->
                            DeliveryRow(change.path, "${deliveryOperation(change.operation)} · +${change.added} −${change.removed}", "code", "delivery-stage-change-${result.id}-${change.path}") {
                                if (validDigest(change.patch)) actions.openChange(result, change) else actions.detail(result)
                            }
                        }
                        result.tests.take(3).forEach { test ->
                            AppText("${test.name} · ${deliveryStatus(test.status)}", color = p.text2, size = 12.sp, modifier = Modifier.padding(horizontal = 12.dp))
                        }
                    }
                }
                if (state.delivery.stageNextBefore > 0) item { NightRailChip(Loc.t("加载更多", "Load more"), { actions.refreshStage(true) }, Modifier.testTag("delivery-stage-more")) }
            } else {
            item { DeliveryCard(item) {} }
            if (item.messageId > 0) item { NightRailChip(Loc.t("定位原消息", "Locate original"), { actions.locateOriginal(item, item.messageId) }, Modifier.testTag("delivery-child-locate")) }
            if (item.workdir.isNotBlank()) item { AppText(item.workdir, color = p.text3, size = 11.sp) }
            if (item.kind != "artifact" && item.coverage.isNotBlank()) item { AppText(deliveryCoverage(item.coverage), color = p.text3, size = 11.sp) }
            if (item.resultIds.isNotEmpty()) item { AppText(Loc.t("包含成果 · ${item.resultIds.size}", "Included results · ${item.resultIds.size}"), color = p.text, size = 15.sp, weight = FontWeight.Bold) }
            items(item.resultIds) { id -> val child = state.delivery.items.firstOrNull { it.id == id }; DeliveryRow(child?.title ?: id, child?.author.orEmpty(), "code", "delivery-result-$id") { if (child != null) actions.detail(child) else vm.notify(Loc.t("请先加载完整成果列表", "Load more results first")) } }
            item { AppText(Loc.t("改动文件 · ${item.changes.size}", "Changed files · ${item.changes.size}"), color = p.text, size = 15.sp, weight = FontWeight.Bold) }
            items(item.changes) { change ->
                Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                    DeliveryRow(change.path, "${deliveryOperation(change.operation)}   +${change.added}  −${change.removed}  ${deliveryAttribution(change.attribution)}" + if (change.beforeSourceOnly || change.afterSourceOnly || change.patchSourceOnly) Loc.t(" · 部分内容仅来源节点", " · some content origin only") else "", "code", "delivery-change-${change.path}") { actions.openChange(item, change) }
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        if (validDigest(change.before)) NightRailChip(Loc.t("修改前", "Before"), { actions.openChange(item, change, "before") })
                        if (validDigest(change.after)) NightRailChip(Loc.t("修改后", "After"), { actions.openChange(item, change, "after") })
                        if (validDigest(change.patch)) NightRailChip(Loc.t("Diff", "Diff"), { actions.openChange(item, change) })
                    }
                }
            }
            if (item.artifacts.isNotEmpty()) item { AppText(Loc.t("交付文件", "Delivered files"), color = p.text, size = 15.sp, weight = FontWeight.Bold) }
            items(item.artifacts.sortedWith(compareBy<DeliveryArtifact> { it.name }.thenByDescending { it.version })) { artifact ->
                DeliveryRow(artifact.name, deliveryArtifactSubtitle(artifact), "folder", "delivery-artifact-${artifact.id}-${artifact.version}") { actions.openArtifact(item, artifact) }
            }
            if (item.tests.isNotEmpty()) item { AppText(Loc.t("验证记录", "Test evidence"), color = p.text, size = 15.sp, weight = FontWeight.Bold) }
            items(item.tests) { test -> Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(p.surface).padding(12.dp)) { AppText("${test.name} · ${deliveryStatus(test.status)}", color = p.text, size = 13.sp); if (test.output.isNotBlank()) SelectionContainer { AppText(test.output, color = p.text2, size = 11.sp) } } }
            }
        }
    }
}

@Composable
private fun SafeBundleView(bundle: DeliveryBundle, digest: String, modifier: Modifier = Modifier) {
    val host = "${digest.take(24)}.preview.invalid"
    val wrapperPath = "__codebay_preview_root__.html"
    // Some WebView versions resolve percentage/vh iframe height against a zero layout viewport.
    // The trusted wrapper sizes its opaque iframe from the actual visual viewport, never from child data.
    val fitScript = """function fitPreview(){const f=document.getElementById('preview');const v=window.visualViewport;const h=Math.max(window.innerHeight,v?v.height:0);const w=Math.max(window.innerWidth,v?v.width:0);if(h>0)f.style.height=h+'px';if(w>0)f.style.width=w+'px';}window.addEventListener('resize',fitPreview);if(window.visualViewport)window.visualViewport.addEventListener('resize',fitPreview);window.addEventListener('load',fitPreview);fitPreview();requestAnimationFrame(fitPreview);"""
    val fitHash = java.util.Base64.getEncoder().encodeToString(java.security.MessageDigest.getInstance("SHA-256").digest(fitScript.toByteArray(Charsets.UTF_8)))
    val wrapper = """<!doctype html><html><head><meta name="viewport" content="width=device-width,initial-scale=1"><style>html,body{margin:0;overflow:hidden}iframe{position:fixed;inset:0;width:100vw;height:100vh;border:0;display:block}</style></head><body><iframe id="preview" sandbox="allow-scripts" src="/${Uri.encode(bundle.entry, "/")}"></iframe><script>$fitScript</script></body></html>""".toByteArray()
    val wrapperCsp = "default-src 'none'; script-src 'sha256-$fitHash'; style-src 'unsafe-inline'; frame-src 'self'; base-uri 'none'; form-action 'none'"
    val csp = "default-src 'none'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self' data:; media-src 'self'; connect-src 'none'; frame-src 'none'; worker-src 'none'; object-src 'none'; form-action 'none'; base-uri 'none'"
    var ready by remember(digest) { mutableStateOf(false) }
    var failure by remember(digest) { mutableStateOf(false) }
    key(digest) {
        Box(modifier) {
        AndroidView(factory = { context -> WebView(context).apply {
            // The frame is opaque-origin, cannot navigate the wrapper, and exposes no native bridge.
            // Local scripts work for both immutable HTML bundles and self-contained single HTML files.
            settings.javaScriptEnabled = true
            settings.domStorageEnabled = false
            settings.allowFileAccess = false; settings.allowContentAccess = false
            settings.blockNetworkLoads = true; settings.blockNetworkImage = true
            settings.javaScriptCanOpenWindowsAutomatically = false; settings.setSupportMultipleWindows(false)
            settings.mixedContentMode = WebSettings.MIXED_CONTENT_NEVER_ALLOW
            settings.setGeolocationEnabled(false)
            webChromeClient = object : WebChromeClient() { override fun onPermissionRequest(request: PermissionRequest) { request.deny() } }
            webViewClient = object : WebViewClient() {
                override fun onPageFinished(view: WebView, url: String) {
                    if (url == "https://$host/$wrapperPath") view.evaluateJavascript("fitPreview()") { view.postVisualStateCallback(1, object : WebView.VisualStateCallback() { override fun onComplete(requestId: Long) { ready = true } }) }
                }
                override fun onReceivedError(view: WebView, request: WebResourceRequest, error: android.webkit.WebResourceError) { if (request.isForMainFrame) { failure = true; ready = false } }
                private fun path(uri: Uri): String? = if (uri.scheme == "https" && uri.host == host && uri.port == -1 && uri.userInfo == null) uri.path?.removePrefix("/")?.takeIf(DeliveryHtmlBundle::validPath) else null
                override fun shouldOverrideUrlLoading(view: WebView, request: WebResourceRequest) = request.isForMainFrame || (path(request.url)?.let { it !in bundle.files } ?: true)
                override fun shouldInterceptRequest(view: WebView, request: WebResourceRequest): WebResourceResponse {
                    val local = if (request.method == "GET") path(request.url) else null
                    if (local == wrapperPath && request.isForMainFrame) return WebResourceResponse("text/html", "UTF-8", 200, "OK", mapOf("Content-Security-Policy" to wrapperCsp, "Cache-Control" to "no-store"), ByteArrayInputStream(wrapper))
                    val file = local?.let(bundle.files::get)
                    return if (file == null) WebResourceResponse("text/plain", "UTF-8", 403, "Blocked", mapOf("Cache-Control" to "no-store"), ByteArrayInputStream(ByteArray(0)))
                    else WebResourceResponse(file.mime, if (file.mime.startsWith("text/") || file.mime.contains("javascript")) "UTF-8" else null, 200, "OK", mapOf("Content-Security-Policy" to csp, "Cache-Control" to "no-store", "X-Content-Type-Options" to "nosniff", "Access-Control-Allow-Origin" to "*"), ByteArrayInputStream(file.bytes))
                }
            }
            loadUrl("https://$host/$wrapperPath")
        } }, modifier = Modifier.fillMaxSize(), onRelease = { view -> view.stopLoading(); view.removeAllViews(); view.destroy() }, update = {})
        if (failure) AppText(Loc.t("离线预览无法加载", "Offline preview failed"), color = LocalPalette.current.red, size = 13.sp, modifier = Modifier.align(Alignment.Center))
        else if (!ready) CircularProgressIndicator(color = LocalPalette.current.primary, modifier = Modifier.align(Alignment.Center))
        else Spacer(Modifier.size(1.dp).testTag("delivery-html-ready"))
        }
    }
}

@Composable
fun DeliverablePreviewScreen(state: ChatUiState, vm: ChatViewModel) {
    val p = LocalPalette.current; val preview = state.delivery.preview ?: return; val bytes = preview.bytes
    val context = LocalContext.current; val scope = rememberCoroutineScope()
    val download = rememberLauncherForActivityResult(ActivityResultContracts.CreateDocument("application/octet-stream")) { uri ->
        if (uri != null && bytes != null) scope.launch {
            val ok = withContext(Dispatchers.IO) { runCatching { context.contentResolver.openOutputStream(uri, "w")?.use { it.write(bytes) } ?: error("output") }.isSuccess }
            vm.notify(if (ok) Loc.t("文件已保存", "File saved") else Loc.t("保存失败", "Save failed"))
        }
    }
    Column(Modifier.fillMaxSize().background(p.bg).testTag("screen-deliverable-preview")) {
        DeliveryHeader(if (preview.kind == "patch") Loc.t("代码 Diff", "Code diff") else Loc.t("成果预览", "Preview"), preview.name, vm)
        if (preview.sourceOnly) AppText(Loc.t("来源节点 ${preview.sourceNode} · 按需读取，未同步大文件", "Origin ${preview.sourceNode} · on-demand read, no large-file sync"), color = p.warning, size = 11.sp, modifier = Modifier.padding(12.dp))
        when {
            preview.loading -> Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator(color = p.primary) }
            preview.error.isNotEmpty() || bytes == null -> Column(Modifier.padding(18.dp), verticalArrangement = Arrangement.spacedBy(12.dp)) { AppText(preview.error, color = p.warning, size = 13.sp); NightRailChip(Loc.t("重试", "Retry"), vm.deliveryActions::retryPreview) }
            else -> {
                Row(Modifier.fillMaxWidth().padding(12.dp), horizontalArrangement = Arrangement.SpaceBetween, verticalAlignment = Alignment.CenterVertically) {
                    AppText(Loc.t("已校验 · ${bytes.size} B", "Verified · ${bytes.size} B"), color = p.green, size = 12.sp)
                    NightRailChip(Loc.t("下载", "Download"), { download.launch(preview.name.substringAfterLast('/').substringAfterLast('\\').ifBlank { "artifact" }) }, Modifier.testTag("delivery-download"), "download")
                }
                val mime = preview.mime.substringBefore(';').lowercase()
                val html = preview.kind != "patch" && (mime == "text/html" || preview.name.endsWith(".html", true))
                if (mime == DELIVERY_BUNDLE_MIME || html) {
                    var bundle by remember(bytes) { mutableStateOf<DeliveryBundle?>(null) }; var invalid by remember(bytes) { mutableStateOf(false) }
                    LaunchedEffect(bytes) { val result = withContext(Dispatchers.Default) { runCatching { if (mime == DELIVERY_BUNDLE_MIME) DeliveryHtmlBundle.decode(bytes) else DeliveryHtmlBundle.single(bytes) } }; bundle = result.getOrNull(); invalid = result.isFailure }
                    AppText(Loc.t("仅预览已保存内容，外部资源与本机文件不可用", "Saved content only · external resources and device files blocked"), color = p.text3, size = 11.sp, modifier = Modifier.padding(horizontal = 12.dp, vertical = 6.dp))
                    if (invalid) AppText(Loc.t("HTML 包校验失败，无法预览", "Invalid HTML bundle"), color = p.red, size = 13.sp)
                    bundle?.let { verified ->
                        if (verified.warnings.isNotEmpty()) AppText(Loc.t("${verified.warnings.size} 项资源未包含在包中", "${verified.warnings.size} resources omitted"), color = p.warning, size = 11.sp, modifier = Modifier.padding(horizontal = 12.dp))
                        SafeBundleView(verified, preview.hash, Modifier.weight(1f).fillMaxWidth().testTag("delivery-html-webview"))
                    }
                } else if (preview.kind == "patch") {
                    val lines = remember(bytes) { UnifiedDiffParser.parse(bytes.toString(Charsets.UTF_8)) }
                    LazyColumn(Modifier.weight(1f).fillMaxWidth().testTag("delivery-native-diff"), contentPadding = PaddingValues(bottom = 12.dp)) { items(lines) { line ->
                        val bg = when (line.kind) { DiffLineKind.Add -> p.greenSoft; DiffLineKind.Remove -> p.redSoft; else -> p.bg }
                        val ink = when (line.kind) { DiffLineKind.Add -> p.green; DiffLineKind.Remove -> p.red; else -> p.text }
                        Row(Modifier.fillMaxWidth().background(bg).padding(horizontal = 8.dp, vertical = 3.dp)) { AppText("${line.oldLine ?: ""} ${line.newLine ?: ""}", color = p.text3, size = 10.sp, modifier = Modifier.width(54.dp)); Text(line.text, color = ink, fontFamily = FontFamily.Monospace, fontSize = 11.sp) }
                    } }
                } else if (mime.startsWith("text/") || mime == "application/json") {
                    val lines = remember(bytes) { bytes.toString(Charsets.UTF_8).split('\n') }
                    LazyColumn(Modifier.weight(1f).fillMaxWidth(), contentPadding = PaddingValues(12.dp)) { items(lines) { line -> SelectionContainer { Text(line, color = p.text, fontFamily = FontFamily.Monospace, fontSize = 12.sp) } } }
                } else AppText(Loc.t("该文件格式不支持在线预览，请下载查看", "Download this file to view it"), color = p.text2, size = 13.sp, modifier = Modifier.padding(18.dp))
            }
        }
    }
}
