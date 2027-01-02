package com.codebay.chat.ui

import android.content.ClipData
import android.content.ClipboardManager
import android.content.Context
import android.graphics.drawable.ColorDrawable
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.ui.draw.rotate
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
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
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DropdownMenu
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.toArgb
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalView
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import androidx.compose.ui.window.DialogProperties
import androidx.compose.ui.window.DialogWindowProvider
import androidx.core.view.WindowCompat
import com.codebay.chat.core.ChatFormat
import com.codebay.chat.core.Loc
import com.codebay.chat.core.MessageDto
import com.codebay.chat.core.MessageImageDto
import com.codebay.chat.core.ToolDto
import com.codebay.chat.core.TurnPresentation
import com.codebay.chat.core.ToolWindows
import com.codebay.chat.core.TurnContextDto

fun copyText(context: Context, text: String) {
    val manager = context.getSystemService(Context.CLIPBOARD_SERVICE) as? ClipboardManager ?: return
    manager.setPrimaryClip(ClipData.newPlainText("CodeBay", text))
}

// Ordered by display priority for mixed tool groups.
private enum class ToolState(val icon: String, val label: String) {
    Failed("xmark", Loc.t("失败", "Failed")),
    Running("refresh", Loc.t("执行中", "Running")),
    Pending("clock", Loc.t("等待中", "Pending")),
    Canceled("pause", Loc.t("已取消", "Canceled")),
    Unknown("ellipsis", Loc.t("状态未知", "Unknown")),
    Done("check", Loc.t("已完成", "Completed"));

    fun tint(p: Palette) = when (this) {
        Failed -> p.red
        Running -> p.primary
        Pending -> p.warning
        Done -> p.green
        else -> p.text3
    }
}

private fun ToolDto.toolState() = when (status.lowercase()) {
    "completed", "done", "success" -> ToolState.Done
    "failed", "error" -> ToolState.Failed
    "running", "in_progress" -> ToolState.Running
    "pending" -> ToolState.Pending
    "canceled", "cancelled", "interrupted" -> ToolState.Canceled
    else -> ToolState.Unknown
}

private fun toolIcon(kind: String) = when (kind.lowercase()) {
    "execute" -> "terminal"
    "read" -> "note"
    "edit" -> "pencil"
    "move" -> "folder"
    "delete" -> "trash"
    "search" -> "search"
    "fetch" -> "link"
    "think" -> "sparkles"
    else -> "wrench"
}

@Composable
private fun ToolChevron(expanded: Boolean) {
    val angle by animateFloatAsState(if (expanded) 90f else 0f, tween(160), label = "Tool disclosure")
    UiIcon("chevron-right", 16.dp, LocalPalette.current.text3, Modifier.rotate(angle), strokeWidth = 2f)
}

@Composable
private fun Modifier.disclosure(expanded: Boolean, onToggle: () -> Unit): Modifier =
    semantics {
        stateDescription = if (expanded) Loc.t("已展开", "Expanded") else Loc.t("已折叠", "Collapsed")
    }.tap(onClick = onToggle)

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

private fun toolGroupSummary(tools: List<ToolDto>): List<String> {
    var reads = 0
    var edits = 0
    var execs = 0
    var searches = 0
    var others = 0
    var failed = 0
    for (tool in tools) {
        if (tool.toolState() == ToolState.Failed) failed++
        when (tool.kind.lowercase()) {
            "read" -> reads++
            "edit", "delete", "move" -> edits++
            "execute" -> execs++
            "search", "fetch" -> searches++
            else -> others++
        }
    }
    if (tools.size == 1) {
        val tool = tools.first()
        return listOf(when (tool.kind.lowercase()) {
            "execute" -> Loc.t("执行命令", "Run command")
            "read" -> Loc.t("读取文件", "Read file")
            "edit" -> Loc.t("编辑文件", "Edit file")
            "search" -> Loc.t("搜索", "Search")
            else -> toolKindLabel(tool.kind).ifBlank { Loc.t("工具调用", "Tool call") }
        })
    }
    val parts = mutableListOf<String>()
    if (reads > 0) parts.add(Loc.t("读取 $reads", "read $reads"))
    if (edits > 0) parts.add(Loc.t("修改 $edits", "edit $edits"))
    if (execs > 0) parts.add(Loc.t("执行 $execs", "run $execs"))
    if (searches > 0) parts.add(Loc.t("搜索 $searches", "search $searches"))
    if (others > 0) parts.add(Loc.t("工具 $others", "tools $others"))
    if (failed > 0) parts.add(0, Loc.t("$failed 项失败", "$failed failed"))
    return parts
}

@Composable
fun ContextBadge(ctx: TurnContextDto) {
    val palette = LocalPalette.current
    val pct = ChatFormat.contextPercent(ctx)
    var ringPct = pct.toFloat()
    var ink = when {
        pct >= 90 -> palette.red
        pct >= 75 -> palette.warning
        else -> palette.text3
    }
    var prefix = ChatFormat.contextSource(ctx)
    if (ChatFormat.contextWarning(ctx) && pct < 90) ink = palette.warning
    var extra = ""
    when (ctx.compact) {
        "compacted" -> if (ctx.afterSize > 0L) {
            ringPct = 100f * ctx.afterUsed / ctx.afterSize
            ink = palette.green
            prefix = Loc.t("客户端 ", "Client ")
            val pct0 = (100.0 * ctx.used / ctx.size).toInt()
            val pct1 = ringPct.toInt()
            extra = "\n" + Loc.t(
                "已自动压缩（客户端记录）：$pct0% → $pct1%（${ChatFormat.tokenCount(ctx.used)} → ${ChatFormat.tokenCount(ctx.afterUsed)} / ${ChatFormat.tokenCount(ctx.afterSize)} tokens）",
                "Auto-compacted (client record): $pct0% → $pct1% (${ChatFormat.tokenCount(ctx.used)} → ${ChatFormat.tokenCount(ctx.afterUsed)} / ${ChatFormat.tokenCount(ctx.afterSize)} tokens)",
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
    val details = ChatFormat.contextDetails(ctx) + extra
    var visible by remember { mutableStateOf(false) }
    Box {
        Row(
            modifier = Modifier
                .clip(CircleShape)
                .testTag("context-badge")
                .semantics { contentDescription = label }
                .tap { visible = !visible }
                .padding(vertical = 6.dp, horizontal = 2.dp),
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
            AppText(prefix + "${ringPct.toInt()}%", color = ink, size = 10.5.sp, maxLines = 1)
        }
        DropdownMenu(
            expanded = visible,
            onDismissRequest = { visible = false },
            modifier = Modifier.widthIn(max = 268.dp).testTag("context-details"),
            shape = RoundedCornerShape(14.dp),
            containerColor = palette.surface,
            shadowElevation = 6.dp,
        ) {
            AppText(
                details, color = palette.text, size = 13.sp, lineHeight = 19.sp,
                modifier = Modifier.padding(horizontal = 14.dp, vertical = 4.dp),
            )
        }
    }
}

/** Input receipts and failures are important outcomes, not execution noise.
 * Pending actions remain available in the existing runtime approval cards. */
@Composable
fun MessageEssentialToolStatus(message: MessageDto) {
    val palette = LocalPalette.current
    val receipts = TurnPresentation.inputReceipts(message)
    for (tool in receipts) {
        val question = tool.kind == "channel_question"
        val label = when (tool.status) {
            "allow_once" -> Loc.t("已允许一次", "Allowed once")
            "allow_always" -> Loc.t("已允许后续操作", "Always allowed")
            "reject_once" -> Loc.t("已拒绝", "Rejected")
            "reject_always" -> Loc.t("已拒绝后续操作", "Always rejected")
            "answered" -> Loc.t("已提交回答", "Answered")
            "selected" -> Loc.t("已选择选项", "Option selected")
            "decline" -> Loc.t("已跳过", "Declined")
            "cancel", "cancelled" -> Loc.t("已取消或过期", "Cancelled or expired")
            "pending" -> if (TurnPresentation.isRunning(message)) Loc.t("等待处理", "Awaiting input") else Loc.t("未记录处理结果", "Outcome unavailable")
            else -> Loc.t("已结束 · 未记录结果", "Closed · outcome unavailable")
        }
        val color = if (tool.status == "pending" && TurnPresentation.isRunning(message)) palette.warning else palette.text2
        Column(
            Modifier.fillMaxWidth().clip(RoundedCornerShape(8.dp)).background(palette.surface2)
                .padding(horizontal = 9.dp, vertical = 6.dp).testTag("input-receipt-${message.id}-${tool.seq}"),
            verticalArrangement = Arrangement.spacedBy(3.dp),
        ) {
            AppText((if (question) Loc.t("追问", "Question") else Loc.t("权限审批", "Approval")) + " · " + label, color = color, size = 11.5.sp, weight = FontWeight.SemiBold)
            AppText(tool.name, color = palette.text2, size = 12.sp)
            if (tool.output.isNotBlank()) AppText(tool.output, color = palette.text2, size = 12.sp)
        }
    }
    val earlier = TurnPresentation.inputReceiptCount(message) - receipts.size
    if (earlier > 0) {
        AppText(Loc.t("另有 $earlier 条较早审批与追问记录，展开执行过程查看", "$earlier earlier approvals or questions in execution details"), color = palette.text3, size = 11.sp,
            modifier = Modifier.testTag("input-receipt-more-${message.id}"))
    }
    val errors = TurnPresentation.failedToolCount(message)
    if (errors > 0) {
        AppText(Loc.t("$errors 项执行失败", "$errors tool calls failed"), color = palette.red, size = 11.5.sp,
            modifier = Modifier.testTag("execution-error-${message.id}"))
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
    totalCount: Int = tools.size,
    loadingOlder: Boolean = false,
    latestDetailsLoaded: Boolean = tools.isNotEmpty(),
    onLoadOlder: (() -> Unit)? = null,
) {
    val palette = LocalPalette.current
    val items = ToolWindows.normalize(tools)
    val total = maxOf(totalCount, items.size)
    if (total == 0) return
    if (!expanded) {
        Row(
            modifier = modifier.testTag("tool-toggle").disclosure(false, onToggle)
                .heightIn(min = 32.dp).padding(horizontal = 2.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(5.dp),
        ) {
            AppText(Loc.t("执行过程 · $total 次", "Execution details · $total calls"), color = palette.text3, size = 11.5.sp)
            ToolChevron(false)
        }
        return
    }
    // An unfinished or failed step must never produce a success mark.
    val status = items.minOfOrNull { it.toolState() } ?: ToolState.Unknown
    val summary = if (total > items.size) {
        listOf(Loc.t("共 $total 次", "$total calls"))
    } else {
        toolGroupSummary(items)
    }
    val phases = buildToolPhases(items)
    val phased = phases.second
    val startMs = items.filter { it.startedMs > 0L }.minOfOrNull { it.startedMs } ?: 0L
    val endMs = items.maxOfOrNull { it.endedMs } ?: 0L
    val dur = if (startMs > 0L && endMs > startMs) ChatFormat.duration(endMs - startMs) else ""
    val title = buildList {
        if (status != ToolState.Done && (status != ToolState.Failed || total == 1)) add(status.label)
        if (phased && phases.first.size > 1) add(Loc.t("${phases.first.size} 个阶段", "${phases.first.size} phases"))
        addAll(summary)
    }
    Column(
        modifier.fillMaxWidth().clip(RoundedCornerShape(14.dp)).background(if (palette.dark) palette.surface2 else palette.surface2.copy(alpha = 0.78f)),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth().testTag("tool-toggle")
                .disclosure(expanded, onToggle)
                .heightIn(min = 40.dp).padding(horizontal = 10.dp, vertical = 7.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(7.dp),
        ) {
            val tint = status.tint(palette)
            Box(
                Modifier.size(18.dp).background(tint.copy(alpha = 0.14f), CircleShape),
                contentAlignment = Alignment.Center,
            ) {
                UiIcon(status.icon, 14.dp, tint, Modifier.semantics { contentDescription = status.label })
            }
            FlowRow(
                modifier = Modifier.weight(1f),
                horizontalArrangement = Arrangement.spacedBy(9.dp),
                verticalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                title.forEach { part ->
                    AppText(part, color = palette.text2, size = 12.sp, weight = FontWeight.SemiBold)
                }
            }
            if (dur.isNotEmpty()) AppText(dur, color = palette.text3, size = 11.sp)
            ToolChevron(expanded)
        }
        if (expanded) {
            Column(Modifier.fillMaxWidth().testTag("tool-box").padding(horizontal = 10.dp).padding(bottom = 5.dp)) {
                if ((!latestDetailsLoaded || total > items.size) && onLoadOlder != null) {
                    val remaining = (total - items.size).coerceAtLeast(0)
                    Box(
                        Modifier.fillMaxWidth()
                            .testTag("tool-load-older-$messageId")
                            .tap(enabled = !loadingOlder) { onLoadOlder() }
                            .heightIn(min = 36.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        AppText(
                            if (loadingOlder) {
                                Loc.t("正在加载更早记录…", "Loading earlier calls…")
                            } else if (!latestDetailsLoaded) {
                                Loc.t("加载执行记录", "Load execution details")
                            } else {
                                Loc.t("加载更早记录（还有 $remaining 条）", "Load earlier calls ($remaining more)")
                            },
                            color = palette.primary,
                            size = 12.sp,
                            weight = FontWeight.SemiBold,
                        )
                    }
                }
                HLine(palette.line)
                if (phased) {
                    phases.first.forEach { phase ->
                        if (phase.idx > 1) HLine(palette.line)
                        val label = phase.narration.ifBlank { Loc.t("阶段 ${phase.idx}", "Phase ${phase.idx}") }
                        AppText(label, color = palette.text2, size = 12.sp, weight = FontWeight.SemiBold,
                            modifier = Modifier.padding(top = 9.dp, bottom = 2.dp))
                        phase.items.forEach { indexed ->
                            ToolCard(messageId, indexed.value, indexed.value.seq, items.size > 1, onCopy)
                        }
                    }
                } else {
                    items.forEach { tool -> ToolCard(messageId, tool, tool.seq, items.size > 1, onCopy) }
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
    multiple: Boolean,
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
    val status = tool.toolState()
    val accent = if (status == ToolState.Done || status == ToolState.Unknown) palette.text2 else status.tint(palette)
    Column(Modifier.fillMaxWidth().testTag("tool-item-$messageId-$index")) {
        Row(
            modifier = Modifier.fillMaxWidth().clip(RoundedCornerShape(9.dp))
                .testTag("tool-item-toggle-$messageId-$index")
                .then(if (hasDrawer) Modifier.disclosure(open) { open = !open } else Modifier)
                .heightIn(min = 40.dp).padding(vertical = 5.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(7.dp),
        ) {
            Box(
                Modifier.size(24.dp).background(palette.surface, RoundedCornerShape(7.dp)),
                contentAlignment = Alignment.Center,
            ) {
                UiIcon(toolIcon(tool.kind), 14.dp, accent, Modifier.semantics {
                    contentDescription = listOf(kindLabel, status.label).filter { it.isNotBlank() }.joinToString(", ")
                })
            }
            Column(Modifier.weight(1f)) {
                AppText(
                    core.ifEmpty { headline }.ifBlank { Loc.t("工具调用", "Tool call") },
                    color = palette.text, size = 12.sp,
                    fontFamily = if (core.isNotEmpty()) FontFamily.Monospace else null,
                    maxLines = if (hasDrawer) 2 else Int.MAX_VALUE, overflow = TextOverflow.Ellipsis,
                )
                if (multiple) {
                    val subtitle = listOfNotNull(
                        kindLabel.takeIf { it.isNotBlank() && !it.equals(core.ifEmpty { headline }, ignoreCase = true) },
                        status.label.takeIf { status != ToolState.Done },
                    )
                    if (subtitle.isNotEmpty()) AppText(subtitle.joinToString(" · "), color = accent, size = 11.sp)
                }
            }
            if (multiple && dur.isNotEmpty()) AppText(dur, color = palette.text3, size = 11.sp)
            if (hasDrawer) ToolChevron(open)
        }
        if (open && hasDrawer) {
            Column(Modifier.fillMaxWidth().padding(bottom = 5.dp), verticalArrangement = Arrangement.spacedBy(3.dp)) {
                if (cmd.isNotEmpty()) {
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        AppText(Loc.t("完整执行命令", "Full command"), color = palette.text3, size = 11.sp, modifier = Modifier.weight(1f))
                        FooterIconAction("copy", Loc.t("复制命令", "Copy command"), "tool-copy-cmd-$messageId-$index") {
                            onCopy(cmd, Loc.t("命令已复制", "Command copied"))
                        }
                    }
                    Column(
                        Modifier
                            .fillMaxWidth()
                            .heightIn(max = 130.dp)
                            .clip(RoundedCornerShape(9.dp))
                            .background(palette.surface)
                            .verticalScroll(rememberScrollState())
                            .padding(horizontal = 9.dp, vertical = 7.dp),
                    ) {
                        Row(horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                            AppText("$", color = palette.text3, size = 11.5.sp, fontFamily = FontFamily.Monospace)
                            AppText(cmd, color = palette.text2, size = 11.5.sp, lineHeight = 17.sp, fontFamily = FontFamily.Monospace, modifier = Modifier.testTag("tool-command"))
                        }
                    }
                }
                if (tool.output.isNotBlank()) {
                    val out = tool.output.trimEnd('\n')
                    val lines = 1 + out.count { it == '\n' }
                    Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                        AppText(Loc.t("输出 ($lines 行)", "Output ($lines lines)"), color = palette.text3, size = 11.sp, modifier = Modifier.weight(1f))
                        FooterIconAction("copy", Loc.t("复制输出", "Copy output"), "tool-copy-out-$messageId-$index") {
                            onCopy(out, Loc.t("输出已复制", "Output copied"))
                        }
                    }
                    Column(
                        Modifier
                            .fillMaxWidth()
                            .heightIn(max = 180.dp)
                            .clip(RoundedCornerShape(9.dp))
                            .background(palette.surface)
                            .verticalScroll(rememberScrollState())
                            .padding(horizontal = 9.dp, vertical = 7.dp),
                    ) {
                        AppText(out, color = palette.text2, size = 11.5.sp, lineHeight = 17.sp, fontFamily = FontFamily.Monospace, modifier = Modifier.testTag("tool-output"))
                    }
                }
            }
        }
        if (tool.savedTokens > 0L) {
            AppText(
                Loc.t("已压缩上下文，节省约 ${ChatFormat.tokenCount(tool.savedTokens)} tokens", "Context compressed · ~${ChatFormat.tokenCount(tool.savedTokens)} tokens saved"),
                color = palette.text3,
                size = 11.sp,
                modifier = Modifier.padding(start = 31.dp, bottom = 5.dp),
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
            .semantics { contentDescription = label }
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
                    .clip(RoundedCornerShape(13.dp))
                    .background(palette.surface2)
                    .border(1.dp, palette.hairline, RoundedCornerShape(13.dp))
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
        ImagePreviewDialog(img) { preview = null }
    }
}

@Composable
private fun ImagePreviewDialog(img: MessageImageDto, onDismiss: () -> Unit) {
    val bitmap = remember(img.data) { AppAssets.base64Bitmap(img.data) }
    Dialog(
        onDismissRequest = onDismiss,
        properties = DialogProperties(
            usePlatformDefaultWidth = false,
            decorFitsSystemWindows = false,
        ),
    ) {
        val view = LocalView.current
        SideEffect {
            (view.parent as? DialogWindowProvider)?.window?.let { window ->
                WindowCompat.setDecorFitsSystemWindows(window, false)
                window.setBackgroundDrawable(ColorDrawable(Color.Black.toArgb()))
                WindowCompat.getInsetsController(window, view).apply {
                    isAppearanceLightStatusBars = false
                    isAppearanceLightNavigationBars = false
                }
            }
        }
        Box(
            modifier = Modifier
                .fillMaxSize()
                .background(Color.Black)
                .testTag("image-preview")
                .tap { onDismiss() },
            contentAlignment = Alignment.Center,
        ) {
            if (bitmap != null) {
                Image(
                    bitmap = bitmap.asImageBitmap(),
                    contentDescription = Loc.t("图片预览", "Image preview"),
                    contentScale = ContentScale.Fit,
                    modifier = Modifier
                        .fillMaxSize()
                        .testTag("image-preview-image"),
                )
            }
        }
    }
}

internal fun quoteTitle(author: String): String =
    if (author.isBlank()) Loc.t("引用消息", "Quoted message") else Loc.t("引用 $author", "Quoting $author")

@Composable
fun QuoteCard(
    author: String,
    preview: String,
    ownBubble: Boolean,
    modifier: Modifier = Modifier,
) {
    val palette = LocalPalette.current
    val title = quoteTitle(author)
    val accent = palette.mention
    Row(
        modifier = modifier
            .clip(RoundedCornerShape(10.dp))
            .background(if (ownBubble) palette.surface.copy(alpha = 0.52f) else palette.surface2)
            .padding(horizontal = 9.dp, vertical = 6.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(7.dp),
    ) {
        Box(Modifier.width(2.dp).height(28.dp).background(accent.copy(alpha = 0.65f), RoundedCornerShape(1.dp)))
        Column(Modifier.weight(1f, fill = false)) {
            AppText(title, color = accent, size = 11.sp, weight = FontWeight.SemiBold, maxLines = 1, overflow = TextOverflow.Ellipsis)
            AppText(preview, color = palette.text2, size = 12.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}

@Composable
fun StatusRowCard(message: MessageDto, senderLabel: String, targetLabel: String, onPreview: (() -> Unit)? = null) {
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
                .clip(RoundedCornerShape(14.dp))
                .background(tint.copy(alpha = 0.07f))
                .border(1.dp, tint.copy(alpha = 0.22f), RoundedCornerShape(14.dp))
                .then(if (onPreview != null) Modifier.tap(onClick = onPreview).testTag("message-delivery-preview-${message.id}") else Modifier)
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
            if (onPreview != null) UiIcon("chevron-right", 13.dp, tint)
        }
    }
}
