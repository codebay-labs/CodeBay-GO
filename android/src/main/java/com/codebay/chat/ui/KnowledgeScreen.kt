package com.codebay.chat.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.text.selection.SelectionContainer
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.LocalFocusManager
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.*

private val knowledgeArtifactMachineRef = Regex(""" *\(kn-auto-artifact-[a-f0-9]+\)""")

internal fun visibleKnowledgeContent(content: String) = knowledgeArtifactMachineRef.replace(content, "")

private fun knowledgeKind(kind: String) = when (kind) {
    "decision" -> Loc.t("决策", "Decision")
    "architecture" -> Loc.t("架构", "Architecture")
    "convention" -> Loc.t("规范", "Convention")
    "artifact", "demo" -> Loc.t("产物", "Artifact")
    "fact" -> Loc.t("知识", "Knowledge")
    else -> Loc.t("知识", "Knowledge")
}

private fun knowledgeSize(bytes: Long): String = when {
    bytes >= 1048576 -> String.format(java.util.Locale.ROOT, "%.1f MB", bytes / 1048576.0)
    bytes >= 1024 -> String.format(java.util.Locale.ROOT, "%.1f KB", bytes / 1024.0)
    else -> "$bytes B"
}

@Composable
fun GroupKnowledgeScreen(state: ChatUiState, vm: ChatViewModel) {
    val p = LocalPalette.current
    val knowledge = state.knowledge
    val actions = vm.knowledgeActions
    val focus = LocalFocusManager.current
    val submit = { focus.clearFocus(); actions.refresh() }
    Column(Modifier.fillMaxSize().background(p.bg).testTag("screen-group-knowledge")) {
        Row(Modifier.fillMaxWidth().height(60.dp).background(p.bg).padding(horizontal = 10.dp), verticalAlignment = Alignment.CenterVertically) {
            GlassAction("chevron-left", modifier = Modifier.testTag("knowledge-back"), onClick = vm::goBack)
            Column(Modifier.weight(1f), horizontalAlignment = Alignment.CenterHorizontally) {
                AppText(Loc.t("群知识库", "Group knowledge"), color = p.text, size = 16.sp, weight = FontWeight.Bold)
                AppText(knowledge.title, color = p.text3, size = 11.5.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            GlassAction("refresh", busy = knowledge.loading, onClick = submit)
        }
        HLine()
        Column(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 12.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            AppText(Loc.t("群聊共用 · 跨话题复用", "Shared across this group's topics"), color = p.primary, size = 12.sp, weight = FontWeight.Bold)
            AppText(Loc.t("自动沉淀可复用的结论与产物", "Reusable conclusions and artifacts, saved automatically"), color = p.text, size = 18.sp, weight = FontWeight.Bold)
            Row(Modifier.fillMaxWidth().height(44.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                Row(Modifier.weight(1f).fillMaxHeight().clip(RoundedCornerShape(22.dp)).background(p.surface).border(1.dp, p.line, RoundedCornerShape(22.dp)).padding(horizontal = 12.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    UiIcon("search", 16.dp, p.text3)
                    BasicTextField(value = knowledge.query, onValueChange = actions::query, singleLine = true, textStyle = TextStyle(color = p.text, fontSize = 14.sp), cursorBrush = SolidColor(p.primary), keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search), keyboardActions = KeyboardActions(onSearch = { submit() }), modifier = Modifier.weight(1f).testTag("knowledge-search-input"), decorationBox = { inner -> Box { if (knowledge.query.isEmpty()) AppText(Loc.t("搜索用途、文件或结论", "Search use, filename or conclusion"), color = p.text3, size = 13.sp); inner() } })
                    if (knowledge.query.isNotEmpty()) Box(Modifier.tap { actions.query(""); submit() }.testTag("knowledge-clear-search")) { UiIcon("xmark", 16.dp, p.text3) }
                }
                AppText(Loc.t("搜索", "Search"), color = p.primary, size = 13.sp, weight = FontWeight.Bold, modifier = Modifier.testTag("knowledge-search-submit").tap(onClick = submit).padding(vertical = 8.dp))
            }
            NightRailChip(if (knowledge.includeHistory) Loc.t("包含历史版本", "Including history") else Loc.t("当前知识 · 查看历史", "Current · Show history"), actions::toggleHistory, Modifier.testTag("knowledge-history"))
            if (knowledge.error.isNotBlank()) AppText(knowledge.error, color = p.warning, size = 12.sp)
            AppText(if (knowledge.submittedQuery.isBlank()) Loc.t("已加载 ${knowledge.items.size} 条知识", "${knowledge.items.size} items loaded") else Loc.t("“${knowledge.submittedQuery}” · ${knowledge.items.size} 条结果", "“${knowledge.submittedQuery}” · ${knowledge.items.size} results"), color = p.text3, size = 11.sp)
        }
        if (knowledge.loading && knowledge.items.isEmpty()) Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) { CircularProgressIndicator(color = p.primary) }
        else LazyColumn(Modifier.weight(1f).testTag("knowledge-list"), contentPadding = PaddingValues(horizontal = 18.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            if (knowledge.items.isEmpty()) item { AppText(if (knowledge.submittedQuery.isBlank()) Loc.t("暂无群知识。完成协作并发布可复用产物后，将自动沉淀到这里。", "No group knowledge yet. Reusable completed results will appear here.") else Loc.t("未找到匹配的群知识", "No matching group knowledge"), color = p.text3, size = 14.sp, modifier = Modifier.padding(12.dp)) }
            items(knowledge.items, key = { it.id }) { item -> KnowledgeCard(state, item, actions) }
        }
    }
}

@Composable
private fun KnowledgeCard(state: ChatUiState, item: KnowledgeItem, actions: KnowledgeController) {
    val p = LocalPalette.current
    var expanded by remember(item.id) { mutableStateOf(false) }
    val topicName = item.sourceTopicTitle.ifBlank { state.topics[item.groupId].orEmpty().firstOrNull { it.rawId == item.topicId }?.title.orEmpty() }.ifBlank { item.topicId }
    Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(18.dp)).background(p.surface).border(1.dp, p.line, RoundedCornerShape(18.dp)).padding(14.dp).testTag("knowledge-item-${item.id}"), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(8.dp)) {
            Box(Modifier.size(34.dp).clip(RoundedCornerShape(10.dp)).background(p.primarySoft), contentAlignment = Alignment.Center) { UiIcon(if (item.artifact != null) "folder" else "star", 18.dp, p.primary) }
            Column(Modifier.weight(1f)) {
                AppText(item.title.ifBlank { knowledgeKind(item.kind) }, color = p.text, size = 15.sp, weight = FontWeight.Bold, maxLines = 2, overflow = TextOverflow.Ellipsis)
                AppText(listOf(knowledgeKind(item.kind), if (item.automatic) Loc.t("自动沉淀", "Automatic") else Loc.t("历史手工", "Legacy manual"), if (item.status == "superseded") Loc.t("已替代", "Superseded") else "").filter(String::isNotBlank).joinToString(" · "), color = if (item.automatic) p.primary else p.text3, size = 11.sp)
            }
        }
        val visibleContent = remember(item.content) { visibleKnowledgeContent(item.content) }
        if (visibleContent.isNotBlank()) {
            SelectionContainer { AppText(visibleContent, color = p.text2, size = 13.sp, maxLines = if (expanded) Int.MAX_VALUE else 3, overflow = TextOverflow.Ellipsis) }
            if (visibleContent.length > 100 || visibleContent.count { it == '\n' } > 2) NightRailChip(if (expanded) Loc.t("收起摘要", "Collapse") else Loc.t("展开用途摘要", "Expand summary"), { expanded = !expanded }, Modifier.testTag("knowledge-expand-${item.id}"))
            if (expanded && item.contentTruncated) AppText(Loc.t("完整内容见来源成果", "Full content in source result"), color = p.text3, size = 11.sp)
        }
        if (topicName.isNotBlank()) AppText(Loc.t("来源话题：$topicName", "Source topic: $topicName"), color = p.text3, size = 11.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
        item.artifact?.let { artifact ->
            Column(Modifier.fillMaxWidth().clip(RoundedCornerShape(12.dp)).background(p.surface2).padding(10.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                AppText(artifact.name, color = p.text, size = 13.sp, weight = FontWeight.SemiBold, maxLines = 2, overflow = TextOverflow.Ellipsis)
                AppText("v${artifact.version} · ${knowledgeSize(artifact.size)} · " + if (artifact.sourceNode > 0) Loc.t("节点 ${artifact.sourceNode}", "Node ${artifact.sourceNode}") else Loc.t("原始节点", "Origin"), color = p.text3, size = 11.sp)
                AppText(when { artifact.sourceOnly -> Loc.t("仅来源节点保存，离线时不可预览", "Origin only. Preview requires it online."); artifact.localAvailable -> Loc.t("当前节点内容可用", "Available at current node"); else -> Loc.t("内容可能尚未同步", "Content may still be syncing") }, color = if (artifact.sourceOnly || !artifact.localAvailable) p.warning else p.green, size = 11.sp)
            }
        }
        Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
            if (item.artifact != null) {
                if (item.artifact.size <= DELIVERABLE_MAX_BYTES) NightRailChip(Loc.t("预览原始版本", "Preview exact version"), { actions.preview(item) }, Modifier.testTag("knowledge-preview-${item.id}"))
                else AppText(Loc.t("超出移动端预览上限", "Exceeds mobile preview limit"), color = p.warning, size = 11.sp)
            }
            if (item.requestMessageId > 0 || item.sourceMessageId > 0 || (item.artifact?.messageId ?: 0L) > 0L) NightRailChip(if (item.automatic) Loc.t("来源成果", "Source result") else Loc.t("原消息", "Original message"), { actions.source(item) }, Modifier.testTag("knowledge-source-${item.id}"))
        }
    }
}
