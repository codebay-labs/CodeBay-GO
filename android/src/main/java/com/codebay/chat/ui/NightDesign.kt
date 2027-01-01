package com.codebay.chat.ui

import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.drawscope.rotate
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.platform.testTag
import com.codebay.chat.core.Loc
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Screen
import kotlin.math.sin

/** Orbit artwork from the supplied night prototype, drawn in native Compose. */
@Composable
internal fun NightOrbit(modifier: Modifier = Modifier, glow: Boolean = false, inkOverride: Color? = null) {
    val p = LocalPalette.current
    val ink = inkOverride ?: if (p.dark) Color(0xFFCEFF85) else Color(0xFF285E3A)
    Canvas(modifier) {
        val unit = size.minDimension / 180f
        if (glow) {
            drawCircle(Brush.radialGradient(listOf(ink.copy(alpha = 0.16f), Color.Transparent), center, size.minDimension / 2), radius = size.minDimension / 2)
            for (angle in listOf(-18f, 18f)) rotate(angle, center) {
                val width = size.width * 0.90f
                val height = size.height * 0.40f
                drawOval(ink.copy(alpha = 0.25f), Offset(center.x - width / 2, center.y - height / 2), Size(width, height), style = Stroke(unit))
            }
        }
        repeat(42) { i ->
            rotate(i * 4.3f, center) {
                drawOval(ink, Offset(center.x - 68 * unit + 13 * sin(i * 0.151).toFloat() * unit, center.y - 29 * unit), Size(136 * unit, 58 * unit), style = Stroke(0.85f * unit))
            }
        }
    }
}

@Composable
internal fun NightTaskCard(pending: Int, pendingTitle: String, onClick: () -> Unit) {
    val p = LocalPalette.current
    val shape = RoundedCornerShape(23.dp)
    Box(Modifier.fillMaxWidth().padding(top = 4.dp).height(132.dp).clip(shape)
        .background(Color(0xFF23382E))
        .border(1.dp, Color(0xFF405742), shape).testTag("night-task-card")) {
        NightOrbit(Modifier.align(Alignment.TopEnd).requiredSize(176.dp).offset(x = 32.dp, y = 12.dp), glow = false, inkOverride = Color(0xFFCEFF85))
        Column(Modifier.align(Alignment.CenterStart).offset(y = 5.dp).fillMaxWidth(0.68f).padding(horizontal = 18.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                if (pending > 0) Box(Modifier.size(7.dp).background(Color(0xFFAEF172), CircleShape))
                AppText(if (pending > 0) Loc.t("$pending 项待确认", "$pending pending") else Loc.t("暂无待审批事项", "No pending approvals"), color = Color(0xFFCAFA78), size = 12.sp, modifier = Modifier.testTag("runtime-pending-home"))
            }
            AppText(pendingTitle.ifBlank { Loc.t("任务与审批", "Tasks & approvals") }, color = Color(0xFFF4F8F7), size = 19.sp, weight = FontWeight.Bold, maxLines = 1, overflow = androidx.compose.ui.text.style.TextOverflow.Ellipsis, modifier = Modifier.padding(top = 6.dp, bottom = 12.dp))
            Row(Modifier.clip(CircleShape).background(Color(0xFFCBFA76)).tap(onClick = onClick).padding(horizontal = 12.dp, vertical = 6.dp), horizontalArrangement = Arrangement.spacedBy(8.dp), verticalAlignment = Alignment.CenterVertically) {
                AppText(if (pending > 0) Loc.t("查看申请", "Review approvals") else Loc.t("查看任务", "View tasks"), color = Color(0xFF162214), size = 12.sp, weight = FontWeight.Bold)
                AppText("→", color = Color(0xFF162214), size = 14.sp, weight = FontWeight.Bold)
            }
        }
    }
}

/** All pending requests already delivered by the daemon, without synthetic jobs. */
@Composable
internal fun NightApprovalCenter(state: ChatUiState, vm: ChatViewModel, onDismiss: () -> Unit) {
    val p = LocalPalette.current
    val pending = state.runtime.snapshots.flatMap { (group, snapshot) -> snapshot.pending.map { group to it } }
        .distinctBy { (_, item) -> listOf(item.groupId, item.topicId, item.memberId, item.kind, item.requestId.toString()) }
    IosSheet(Loc.t("任务与审批", "Tasks & approvals"), onDismiss = onDismiss, subtitle = Loc.t("${pending.size} 项待确认", "${pending.size} pending"), modifier = Modifier.testTag("night-approval-center")) {
        Column(Modifier.fillMaxWidth().padding(horizontal = 17.dp, vertical = 8.dp), verticalArrangement = Arrangement.spacedBy(10.dp)) {
            val active = state.runtime.snapshots.flatMap { (group, snapshot) -> snapshot.topics.flatMap { (topic, runtime) -> runtime.members.map { (member, work) -> Triple(group, topic, member to work) } } }
                .filter { (_, _, entry) -> entry.second.activeMsgId > 0 && entry.second.state in setOf("running", "needs_input", "error", "quota_exhausted") || entry.second.queue.isNotEmpty() }
            if (active.isNotEmpty()) AppText(Loc.t("任务与成果", "Tasks and results"), color = p.text, size = 15.sp, weight = FontWeight.Bold)
            active.forEach { (group, topic, entry) ->
                val (member, work) = entry
                val name = state.members.values.firstOrNull { (it.group == group || it.dmId == group) && it.id == member }?.name ?: member
                if (work.activeMsgId > 0 && work.state in setOf("running", "needs_input", "error", "quota_exhausted")) {
                    IosRow(title = work.activeTask.ifBlank { name }, subtitle = name, modifier = Modifier.testTag("home-task-stage-${work.activeMsgId}"), onClick = { onDismiss(); vm.deliveryActions.openRequest(group, topic, work.activeMsgId, name, Screen.Home) })
                }
                work.queue.forEach { queued ->
                    IosRow(title = queued.text.ifBlank { Loc.t("排队任务", "Queued task") }, subtitle = "$name · " + Loc.t("排队中", "Queued"), modifier = Modifier.testTag("home-queue-stage-${queued.id}"), onClick = { onDismiss(); vm.deliveryActions.openQueuedRequest(group, topic, member, queued.id, name, Screen.Home) })
                }
            }
            if (pending.isEmpty()) AppText(Loc.t("暂无待审批事项", "No pending approvals"), color = p.text2, size = 14.sp, modifier = Modifier.padding(vertical = 12.dp))
            pending.forEach { (group, item) ->
                RuntimePendingCard(state, vm, item.groupId.ifEmpty { group }, item, beforeElicit = onDismiss)
            }
        }
    }
}

@Composable
internal fun NightRailChip(label: String, onClick: () -> Unit, modifier: Modifier = Modifier, icon: String? = null) {
    val p = LocalPalette.current
    Row(modifier.heightIn(min = 35.dp).clip(CircleShape).background(p.surface).border(1.dp, p.line, CircleShape)
        .tap(onClick = onClick).padding(horizontal = 12.dp, vertical = 6.dp), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(4.dp)) {
        if (icon != null) UiIcon(icon, 17.dp, p.text)
        AppText(label, size = 12.sp, color = p.text, weight = FontWeight.SemiBold)
    }
}
