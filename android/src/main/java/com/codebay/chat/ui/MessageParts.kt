package com.codebay.chat.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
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
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import com.codebay.chat.core.ChatFormat
import com.codebay.chat.core.Loc
import com.codebay.chat.core.MessageDto
import com.codebay.chat.core.MessageImageDto
import com.codebay.chat.core.ToolDto
import com.codebay.chat.core.TurnContextDto

fun copyText(context: Context, text: String) {
    val manager = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
    manager.setPrimaryClip(ClipData.newPlainText("CodeBay", text))
}

private fun toolColor(status: String, palette: Palette): Color = when (status.lowercase()) {
    "completed", "done", "success" -> palette.green
    "failed", "error" -> palette.red
    "pending", "running", "in_progress" -> palette.warning
    else -> palette.text3
}

private fun toolKindLabel(kind: String): String = when (kind.lowercase()) {
    "read" -> Loc.t("读取", "read")
    "edit" -> Loc.t("编辑", "edit")
    "delete" -> Loc.t("删除", "delete")
    "move" -> Loc.t("移动", "move")
    "execute" -> Loc.t("执行", "execute")
    "search" -> Loc.t("搜索", "search")
    "fetch" -> Loc.t("抓取", "fetch")
    "think" -> Loc.t("思考", "think")
    "other" -> Loc.t("其他", "other")
    else -> kind
}

private fun coreCommand(command: String): String {
    val trimmed = command.trim()
    if (trimmed.startsWith("cd ")) {
        val idx = trimmed.indexOf(" && ")
        if (idx >= 0) return trimmed.substring(idx + 4)
    }
    return trimmed
}

private fun firstLine(value: String): String =
    value.lineSequence().map { it.trim() }.firstOrNull { it.isNotEmpty() } ?: ""

private data class ToolPhase(val idx: Int, val narration: String, val items: List<IndexedValue<ToolDto>>)

private fun buildToolPhases(tools: List<ToolDto>): Pair<List<ToolPhase>, Boolean> {
    val hasNarration = tools.any { it.phase.isNotBlank() }
    val distinct = tools.mapNotNull { it.phaseIdx.takeIf { idx -> idx > 0 } }.toSet()
    if (!hasNarration && distinct.size <= 1) return emptyList<ToolPhase>() to false
    val phases = mutableListOf<ToolPhase>()
    var lastRaw = 0
    val currentItems = mutableListOf<IndexedValue<ToolDto>>()
    var currentNarration = ""
    var currentIdx = 0
    fun flush() {
        if (currentItems.isNotEmpty() || currentNarration.isNotEmpty()) {
            phases.add(ToolPhase(phases.size + 1, currentNarration, currentItems.toList()))
            currentItems.clear()
            currentNarration = ""
        }
    }
    tools.forEachIndexed { index, tool ->
        val raw = tool.phaseIdx.takeIf { it > 0 } ?: if (lastRaw > 0) lastRaw else 1
        if (raw != lastRaw) {
            flush()
            lastRaw = raw
        }
        if (currentNarration.isEmpty() && tool.phase.isNotBlank()) currentNarration = tool.phase.trim()
        currentItems.add(IndexedValue(index, tool))
    }
    flush()
    return phases to (phases.isNotEmpty() && (hasNarration || phases.size > 1))
}

private fun toolGroupSummary(tools: List<ToolDto>): Pair<String, Boolean> {
    var reads = 0
    var edits = 0
    var execs = 0
    var searches = 0
    var others = 0
    var failed = 0
    var active = false
    for (tool in tools) {
        val status = tool.status.lowercase()
        if (status in setOf("failed", "error")) failed++
        if (status in setOf("pending", "running", "in_progress")) active = true
        when (tool.kind.lowercase()) {
            "read" -> reads++
            "edit", "delete", "move" -> edits++
            "execute" -> execs++
            "search", "fetch" -> searches++
            else -> others++
        }
    }
    val parts = mutableListOf<String>()
    if (reads > 0) parts.add(Loc.t("读 $reads", "read $reads"))
    if (edits > 0) parts.add(Loc.t("改 $edits", "edit $edits"))
    if (execs > 0) parts.add(Loc.t("执行 $execs", "run $execs"))
    if (searches > 0) parts.add(Loc.t("搜索 $searches", "search $searches"))
    if (others > 0) parts.add(Loc.t("工具 $others", "tools $others"))
    if (failed > 0) parts.add(Loc.t("$failed 失败", "$failed failed"))
    val text = if (parts.isEmpty()) {
        if (active) Loc.t("正在执行 · ${tools.size} 步", "Working · ${tools.size} steps")
        else Loc.t("调用了 ${tools.size} 个工具", "${tools.size} tool call(s)")
    } else {
        (if (active) Loc.t("正在执行 · ", "Working · ") else "") + parts.joinToString(" · ")
    }
    return text to active
}

@Composable
fun ContextBadge(ctx: TurnContextDto, onClick: (String) -> Unit) {
    val palette = LocalPalette.current
    val pct = ChatFormat.contextPercent(ctx)
    val used = ChatFormat.contextUsed(ctx)
    var ringPct = pct.toFloat()
    var ink = when {
        pct >= 90 -> palette.red
        pct >= 75 -> palette.warning
        else -> palette.text3
    }
    var prefix = ""
    if (ctx.proxyInput > 0L) prefix = "Bili "
    else if (ctx.managed) {
        prefix = "ACP "
        ink = palette.text3
    }
    var extra = ""
    when (ctx.compact) {
        "compacted" -> if (ctx.afterSize > 0L) {
            ringPct = 100f * ctx.afterUsed / ctx.afterSize
            ink = palette.green
            val pct0 = pct
            val pct1 = ringPct.toInt()
            extra = "\n" + Loc.t(
                "已自动压缩：$pct0% → $pct1%（${ChatFormat.tokenCount(ctx.used)} → ${ChatFormat.tokenCount(ctx.afterUsed)} / ${ChatFormat.tokenCount(ctx.afterSize)} tokens）",
                "Auto-compacted: $pct0% → $pct1% (${ChatFormat.tokenCount(ctx.used)} → ${ChatFormat.tokenCount(ctx.afterUsed)} / ${ChatFormat.tokenCount(ctx.afterSize)} tokens)",
            )
        }
        "sent" -> extra = "\n" + Loc.t("已发送 /compact，尚未确认用量下降", "/compact sent. No reduction reported yet.")
        "unsupported" -> extra = "\n" + Loc.t("此成员未声明支持 /compact，已跳过自动压缩", "Auto-compaction skipped. This agent did not advertise /compact.")
        "failed" -> {
            ink = palette.warning
            extra = "\n" + Loc.t("/compact 执行失败，已保留本轮回复", "/compact failed. The reply was preserved.")
        }
    }
    val label = prefix + Loc.t("上下文 ", "Context ") + "${ringPct.toInt()}%"
    val details = buildString {
        append(Loc.t("上下文 ", "Context "))
        append("${pct}% (${ChatFormat.tokenCount(used)} / ${ChatFormat.tokenCount(ctx.size)} tokens)")
        if (ctx.proxyInput > 0L) {
            append("\n")
            append(Loc.t("代理实际输入 ${ctx.proxyInput}，输出 ${ctx.proxyOutput}。客户端记录 ${ctx.used} tokens。",
                "Proxy input ${ctx.proxyInput}, output ${ctx.proxyOutput}. Client history ${ctx.used} tokens."))
        } else if (ctx.managed) {
            append("\n")
            append(Loc.t("本轮缺少代理用量，仅显示客户端记录。", "No proxy sample for this turn. Showing client history."))
        }
        append(extra)
    }
    Row(
        modifier = Modifier
            .clip(RoundedCornerShape(5.dp))
            .tap { onClick(details) }
            .padding(vertical = 1.dp, horizontal = 1.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        Canvas(Modifier.size(14.dp)) {
            val stroke = 1.9.dp.toPx()
            drawCircle(palette.text3.copy(alpha = 0.32f), radius = size.minDimension / 2f - stroke / 2f, style = Stroke(stroke))
            val fraction = (ringPct / 100f).coerceIn(0f, 1f)
            if (fraction > 0f) {
                drawArc(
                    color = ink,
                    startAngle = -90f,
                    sweepAngle = 360f * fraction,
                    useCenter = false,
                    topLeft = Offset(stroke / 2f, stroke / 2f),
                    size = Size(size.width - stroke, size.height - stroke),
                    style = Stroke(stroke, cap = StrokeCap.Round),
                )
            }
        }
        AppText(label, color = ink, size = 10.5.sp, maxLines = 1)
    }
}

@Composable
fun ToolGroup(
    messageId: Long,
    tools: List<ToolDto>,
    expanded: Boolean,
    onToggle: () -> Unit,
    onCopy: (String, String) -> Unit,
    modifier: Modifier = Modifier,
) {
    val palette = LocalPalette.current
    if (tools.isEmpty()) return
    val (summary, active) = toolGroupSummary(tools)
    val phases = buildToolPhases(tools)
    val phased = phases.second
    val startMs = tools.filter { it.startedMs > 0L }.minOfOrNull { it.startedMs } ?: 0L
    val endMs = tools.maxOfOrNull { it.endedMs } ?: 0L
    val dur = if (startMs > 0L && endMs > startMs) ChatFormat.duration(endMs - startMs) else ""
    val hasFailed = tools.any { it.status.lowercase() in setOf("failed", "error") }
    val marker = when {
        active -> palette.primary
        hasFailed -> palette.red
        else -> palette.green
    }
    val fullSummary = if (phased) Loc.t("${phases.first.size} 个阶段 · ", "${phases.first.size} phases · ") + summary else summary
    Column(modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(4.dp)) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(7.dp))
                .testTag("tool-toggle")
                .tap { onToggle() }
                .padding(horizontal = 2.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            AppText(if (expanded) "▾" else "▸", color = palette.text3, size = 11.sp, fontFamily = FontFamily.Monospace)
            AppText(fullSummary, color = palette.text2, size = 11.5.sp, weight = FontWeight.Medium, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
            Box(Modifier.size(5.dp).clip(androidx.compose.foundation.shape.CircleShape).background(marker))
            if (dur.isNotEmpty()) {
                AppText(dur, color = palette.text3, size = 10.5.sp, fontFamily = FontFamily.Monospace)
            }
        }
        if (expanded) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(9.dp))
                    .background(palette.surface2)
                    .border(1.dp, palette.hairline, RoundedCornerShape(9.dp))
                    .testTag("tool-box")
                    .padding(horizontal = 8.dp, vertical = 7.dp),
                verticalArrangement = Arrangement.spacedBy(3.dp),
            ) {
                if (phased) {
                    phases.first.forEach { phase ->
                        val label = phase.narration.ifBlank { Loc.t("阶段 ${phase.idx}", "Phase ${phase.idx}") }
                        AppText(label, color = palette.text3, size = 10.5.sp, weight = FontWeight.SemiBold, modifier = Modifier.padding(top = 2.dp, bottom = 1.dp))
                        phase.items.forEach { indexed ->
                            ToolCard(messageId, indexed.value, indexed.index, onCopy)
                        }
                    }
                } else {
                    tools.forEachIndexed { index, tool -> ToolCard(messageId, tool, index, onCopy) }
                }
            }
        }
    }
}

@Composable
private fun ToolCard(
    messageId: Long,
    tool: ToolDto,
    index: Int,
    onCopy: (String, String) -> Unit,
) {
    val palette = LocalPalette.current
    var open by remember(messageId, index) { mutableStateOf(false) }
    val cmd = tool.command.trim().ifEmpty {
        if ('\n' in tool.name) tool.name.trim() else ""
    }.ifEmpty { if (tool.detail.isNotEmpty() && tool.detail != tool.name) tool.detail.trim() else "" }
    val core = coreCommand(cmd)
    val headline = firstLine(tool.name).ifEmpty { toolKindLabel(tool.kind) }
    val kindLabel = toolKindLabel(tool.kind)
    val dur = if (tool.startedMs > 0L && tool.endedMs > tool.startedMs) ChatFormat.duration(tool.endedMs - tool.startedMs) else ""
    val hasDrawer = cmd.isNotEmpty() || tool.output.isNotBlank()
    val color = toolColor(tool.status, palette)
    Column(Modifier.fillMaxWidth().testTag("tool-item-$messageId-$index"), verticalArrangement = Arrangement.spacedBy(2.dp)) {
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(5.dp))
                .testTag("tool-item-toggle-$messageId-$index")
                .tap(enabled = hasDrawer) { open = !open }
                .padding(vertical = 3.dp, horizontal = 2.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (hasDrawer) AppText(if (open) "▾" else "▸", color = palette.text3, size = 10.sp) else Box(Modifier.width(8.dp))
            Box(Modifier.size(6.dp).clip(androidx.compose.foundation.shape.CircleShape).background(color))
            AppText(
                if (core.isNotEmpty()) core else headline,
                color = palette.text,
                size = 11.5.sp,
                fontFamily = if (core.isNotEmpty()) FontFamily.Monospace else null,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
                modifier = Modifier.weight(1f),
            )
            if (tool.kind.isNotBlank() && kindLabel.isNotBlank() && !headline.equals(kindLabel, ignoreCase = true)) {
                AppText("· $kindLabel", color = palette.text3, size = 10.sp, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.widthIn(max = 72.dp))
            }
            if (dur.isNotEmpty()) {
                AppText(dur, color = palette.text3, size = 10.sp, fontFamily = FontFamily.Monospace)
            }
        }
        if (open && hasDrawer) {
            Column(Modifier.fillMaxWidth().padding(start = 14.dp), verticalArrangement = Arrangement.spacedBy(4.dp)) {
                if (cmd.isNotEmpty()) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        AppText(Loc.t("完整执行命令", "Full command"), color = palette.text3, size = 10.sp, modifier = Modifier.weight(1f))
                        FooterIconAction("copy", Loc.t("复制命令", "Copy command"), "tool-copy-cmd-$messageId-$index") {
                            onCopy(cmd, Loc.t("命令已复制", "Command copied"))
                        }
                    }
                    Column(
                        Modifier
                            .fillMaxWidth()
                            .heightIn(max = 130.dp)
                            .clip(RoundedCornerShape(6.dp))
                            .background(palette.surface)
                            .border(1.dp, palette.hairline, RoundedCornerShape(6.dp))
                            .verticalScroll(rememberScrollState())
                            .padding(horizontal = 6.dp, vertical = 5.dp),
                    ) {
                        Row(horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                            AppText("$", color = palette.text3, size = 10.5.sp, fontFamily = FontFamily.Monospace)
                            AppText(cmd, color = palette.text2, size = 10.5.sp, lineHeight = 15.sp, fontFamily = FontFamily.Monospace, modifier = Modifier.testTag("tool-command"))
                        }
                    }
                }
                if (tool.output.isNotBlank()) {
                    val out = tool.output.trimEnd('\n')
                    val lines = out.split('\n').size
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        AppText(Loc.t("输出 ($lines 行)", "Output ($lines lines)"), color = palette.text3, size = 10.sp, modifier = Modifier.weight(1f))
                        FooterIconAction("copy", Loc.t("复制输出", "Copy output"), "tool-copy-out-$messageId-$index") {
                            onCopy(out, Loc.t("输出已复制", "Output copied"))
                        }
                    }
                    Column(
                        Modifier
                            .fillMaxWidth()
                            .heightIn(max = 180.dp)
                            .clip(RoundedCornerShape(6.dp))
                            .background(palette.surface)
                            .verticalScroll(rememberScrollState())
                            .padding(horizontal = 6.dp, vertical = 5.dp),
                    ) {
                        AppText(out, color = palette.text2, size = 10.5.sp, lineHeight = 15.sp, fontFamily = FontFamily.Monospace, modifier = Modifier.testTag("tool-output"))
                    }
                }
            }
        }
        if (tool.savedTokens > 0L) {
            AppText(
                Loc.t("已压缩上下文，节省约 ${ChatFormat.tokenCount(tool.savedTokens)} tokens", "Context compressed · ~${ChatFormat.tokenCount(tool.savedTokens)} tokens saved"),
                color = palette.text3,
                size = 10.sp,
                modifier = Modifier.padding(start = 14.dp),
            )
        }
    }
}

@Composable
fun FooterIconAction(
    icon: String,
    label: String,
    tag: String,
    tint: Color = LocalPalette.current.text3,
    onClick: () -> Unit,
) {
    Box(
        modifier = Modifier
            .size(28.dp)
            .clip(RoundedCornerShape(6.dp))
            .testTag(tag)
            .tap { onClick() },
        contentAlignment = Alignment.Center,
    ) {
        UiIcon(icon, 15.dp, tint)
    }
}

@Composable
fun MessageImages(messageId: Long, images: List<MessageImageDto>) {
    if (images.isEmpty()) return
    val palette = LocalPalette.current
    var preview by remember { mutableStateOf<MessageImageDto?>(null) }
    val single = images.size == 1
    Row(
        modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        images.forEachIndexed { index, img ->
            val bitmap = remember(img.data) { AppAssets.base64Bitmap(img.data) }
            val tileW = if (single) 196.dp else 104.dp
            val tileH = if (single) 140.dp else 82.dp
            Box(
                modifier = Modifier
                    .size(tileW, tileH)
                    .clip(RoundedCornerShape(8.dp))
                    .background(palette.surface2)
                    .border(1.dp, palette.hairline, RoundedCornerShape(8.dp))
                    .testTag("msg-image-$messageId-$index")
                    .tap { preview = img },
                contentAlignment = Alignment.Center,
            ) {
                if (bitmap != null) {
                    Image(
                        bitmap = bitmap.asImageBitmap(),
                        contentDescription = Loc.t("图片 ${index + 1}", "Image ${index + 1}"),
                        contentScale = ContentScale.Crop,
                        modifier = Modifier.fillMaxSize(),
                    )
                } else {
                    UiIcon("image", 20.dp, palette.text3)
                }
            }
        }
    }
    preview?.let { img ->
        val bitmap = remember(img.data) { AppAssets.base64Bitmap(img.data) }
        Dialog(onDismissRequest = { preview = null }) {
            Box(
                Modifier
                    .fillMaxSize()
                    .background(Color.Black)
                    .tap { preview = null }
                    .padding(12.dp),
                contentAlignment = Alignment.Center,
            ) {
                if (bitmap != null) {
                    Image(
                        bitmap = bitmap.asImageBitmap(),
                        contentDescription = null,
                        contentScale = ContentScale.Fit,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
            }
        }
    }
}

@Composable
fun QuoteCard(
    author: String,
    messageId: Long,
    preview: String,
    ownBubble: Boolean,
    modifier: Modifier = Modifier,
) {
    val palette = LocalPalette.current
    val title = if (author.isNotBlank()) {
        Loc.t("引用 $author · #$messageId", "Quoting $author · #$messageId")
    } else {
        Loc.t("引用 #$messageId", "Quote #$messageId")
    }
    val bg = if (ownBubble) Color.White.copy(alpha = 0.16f) else palette.primary.copy(alpha = 0.08f)
    val accent = if (ownBubble) Color.White else palette.primary
    val ink = if (ownBubble) Color.White else palette.primary
    val muted = if (ownBubble) Color.White.copy(alpha = 0.78f) else palette.text3
    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(7.dp))
            .background(bg)
            .padding(horizontal = 8.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Box(Modifier.width(3.dp).height(28.dp).clip(RoundedCornerShape(2.dp)).background(accent))
        Column(Modifier.weight(1f)) {
            AppText(title, color = ink, size = 10.5.sp, weight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
            AppText(preview, color = muted, size = 10.5.sp, maxLines = 1, overflow = TextOverflow.Ellipsis, modifier = Modifier.padding(top = 2.dp))
        }
    }
}

@Composable
fun StatusRowCard(message: MessageDto, senderLabel: String, targetLabel: String) {
    val palette = LocalPalette.current
    val detail = message.text.trim()
    var icon = "note"
    var badge = Loc.t("协作", "Update")
    var tint = palette.text3
    when (message.workAction) {
        "verify_request" -> {
            icon = "workflow"
            tint = palette.warning
            badge = if (targetLabel.isNotBlank()) Loc.t("派发给 @$targetLabel · 等待验收", "Verify by @$targetLabel") else Loc.t("派发验收", "Verify")
        }
        "member_assign", "member_ask" -> {
            icon = "workflow"
            tint = palette.primary
            badge = if (targetLabel.isNotBlank()) Loc.t("派发给 @$targetLabel", "Assigned to @$targetLabel") else Loc.t("派发任务", "Dispatched")
            badge = when (message.dispatchMode) {
                "followup" -> Loc.t("追加指令 · 忙时排队", "Follow-up · Queues if busy")
                "assign_review" -> Loc.t("派单 · 回复后自动验收", "Assignment · Review on reply")
                else -> badge
            }
        }
        "member_notify" -> {
            icon = "bell"
            tint = palette.text3
            badge = Loc.t("仅通知 · 不唤醒", "Notification only · No wake-up")
        }
        "verify_report" -> when {
            detail.contains(" · fail · ") -> {
                icon = "alert"
                tint = palette.red
                badge = Loc.t("验收未通过", "Verification failed")
            }
            detail.contains(" · blocked · ") -> {
                icon = "alert"
                tint = palette.warning
                badge = Loc.t("验收阻塞", "Verification blocked")
            }
            else -> {
                icon = "check"
                tint = palette.green
                badge = Loc.t("验收通过", "Verified pass")
            }
        }
        "task_complete" -> {
            icon = "check"
            tint = palette.green
            badge = Loc.t("已完成", "Completed")
        }
        "task_block" -> {
            icon = "alert"
            tint = palette.warning
            badge = Loc.t("已阻塞", "Blocked")
        }
        "task_request_decision" -> {
            icon = "alert"
            tint = palette.warning
            badge = Loc.t("需要你处理", "Needs decision")
        }
        "change_publish" -> {
            icon = "folder"
            tint = palette.warning
            badge = Loc.t("共享补丁", "Shared patch")
        }
        "artifact_publish" -> {
            icon = "folder"
            tint = palette.primary
            badge = Loc.t("共享文件", "Shared file")
        }
        else -> if (message.workAction == "verify_report") icon = "check"
    }
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 42.dp)
            .testTag("status-row-${message.id}"),
    ) {
        Row(
            modifier = Modifier
                .weight(1f)
                .clip(RoundedCornerShape(9.dp))
                .background(tint.copy(alpha = 0.07f))
                .border(1.dp, tint.copy(alpha = 0.22f), RoundedCornerShape(9.dp))
                .padding(horizontal = 9.dp, vertical = 7.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            UiIcon(icon, 13.dp, tint)
            AppText(badge, color = tint, size = 11.sp, weight = FontWeight.SemiBold, maxLines = 1)
            if (senderLabel.isNotBlank()) {
                AppText(senderLabel, color = palette.text3, size = 11.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            if (detail.isNotEmpty()) {
                AppText(detail, color = palette.text, size = 11.5.sp, maxLines = 2, overflow = TextOverflow.Ellipsis, modifier = Modifier.weight(1f))
            } else {
                Spacer(Modifier.weight(1f))
            }
            AppText("#${message.id}", color = palette.text3, size = 10.sp, fontFamily = FontFamily.Monospace)
        }
    }
}
