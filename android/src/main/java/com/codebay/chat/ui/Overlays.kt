package com.codebay.chat.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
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
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Loc
import com.codebay.chat.core.Overlay

@Composable
fun OverlayHost(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    when (state.overlay) {
        Overlay.None -> Unit
        Overlay.Confirm -> ConfirmDialog(state, vm)
        else -> {
            BoxWithConstraints(Modifier.fillMaxSize()) {
                val maxSheet = maxHeight * 0.84f
                Box(
                    Modifier
                        .fillMaxSize()
                        .background(palette.scrim)
                        .pointerInput(Unit) { detectTapGestures { vm.closeOverlay() } },
                )
                Column(
                    modifier = Modifier
                        .align(Alignment.BottomCenter)
                        .fillMaxWidth()
                        .heightIn(max = maxSheet)
                        .clip(RoundedCornerShape(topStart = 30.dp, topEnd = 30.dp))
                        .background(palette.surface)
                        .pointerInput(Unit) { detectTapGestures { } },
                ) {
                    Box(Modifier.fillMaxWidth().padding(top = 8.dp, bottom = 10.dp), contentAlignment = Alignment.Center) {
                        Box(Modifier.size(38.dp, 5.dp).clip(RoundedCornerShape(2.dp)).background(palette.line))
                    }
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .weight(1f, fill = false)
                            .verticalScroll(rememberScrollState())
                            .padding(bottom = 24.dp),
                    ) {
                        when (state.overlay) {
                            Overlay.Groups -> GroupsSheet(state, vm)
                            Overlay.Menu -> MenuSheet(state, vm)
                            Overlay.DmPicker -> DmPickerSheet(state, vm)
                            Overlay.GroupInfo -> GroupInfoSheet(state, vm)
                            Overlay.DmInfo -> DmInfoSheet(state, vm)
                            else -> Unit
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun SheetHeader(title: String, subtitle: String? = null, divider: Boolean = false) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 18.dp, end = 18.dp, top = 8.dp, bottom = 12.dp),
    ) {
        AppText(title, color = palette.text, size = 17.sp, weight = FontWeight.SemiBold)
        if (subtitle != null) {
            AppText(subtitle, color = palette.text3, size = 12.5.sp, modifier = Modifier.padding(top = 3.dp))
        }
        if (divider) HLine(modifier = Modifier.padding(top = 12.dp))
    }
}

@Composable
private fun SheetAction(
    text: String,
    onClick: () -> Unit,
    icon: String? = null,
    danger: Boolean = false,
    trailing: Boolean = true,
) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .tap { onClick() }
            .padding(horizontal = 18.dp, vertical = 13.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        if (icon != null) {
            UiIcon(icon, 18.dp, if (danger) palette.red else palette.text)
        }
        AppText(text, color = if (danger) palette.red else palette.text, size = 14.5.sp, weight = FontWeight.Medium)
        if (trailing) {
            Spacer(Modifier.weight(1f))
            UiIcon("chevron-right", 16.dp, palette.text3)
        }
    }
}

@Composable
private fun SheetCancel(onClick: () -> Unit) {
    val palette = LocalPalette.current
    Box(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 14.dp, end = 14.dp, top = 8.dp)
            .height(46.dp)
            .clip(RoundedCornerShape(13.dp))
            .background(palette.surface2)
            .testTag("sheet-cancel")
            .tap { onClick() },
        contentAlignment = Alignment.Center,
    ) {
        AppText(Loc.t("取消", "Cancel"), color = palette.text, size = 15.sp, weight = FontWeight.SemiBold)
    }
}

@Composable
private fun SheetDivider() {
    val palette = LocalPalette.current
    Box(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 5.dp)) {
        HLine()
    }
}

@Composable
private fun GroupsSheet(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    SheetHeader(Loc.t("选择群聊", "Select group"), divider = true)
    Column(Modifier.padding(vertical = 5.dp)) {
        state.groups.forEach { group ->
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .tap { vm.openNewTopic(group.id) }
                    .padding(horizontal = 18.dp, vertical = 10.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Avatar("group", group.id, 32.dp, state)
                AppText(group.name, color = palette.text, size = 14.5.sp, weight = FontWeight.Medium)
            }
        }
    }
}

@Composable
private fun MenuSheet(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    SheetHeader(
        Loc.t("新建", "New"),
        Loc.t("发起单聊、创建话题或刷新会话", "Start a chat, create a topic or refresh"),
        divider = true,
    )
    Spacer(Modifier.height(4.dp))
    SheetAction(Loc.t("发起私聊", "Start chat"), { vm.openDmPicker() }, icon = "message", trailing = false)
    SheetAction(Loc.t("新建话题", "New topic"), { vm.goNewTopic() }, icon = "hash", trailing = false)
    SheetDivider()
    SheetAction(Loc.t("刷新列表", "Refresh chats"), { vm.refreshAction() }, icon = "refresh", trailing = false)
    SheetCancel { vm.closeOverlay() }
}

@Composable
private fun DmPickerSheet(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val members = state.memberList.filter { it.enabled }
    SheetHeader(
        Loc.t("发起私聊", "Start chat"),
        Loc.t("选择一位成员开始单聊", "Choose a member"),
        divider = true,
    )
    Column(Modifier.padding(vertical = 5.dp)) {
        if (members.isEmpty()) {
            AppText(
                Loc.t("暂无可私聊的启用成员", "No enabled members yet"),
                color = palette.text3,
                size = 13.5.sp,
                modifier = Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 16.dp).testTag("dm-picker-empty"),
            )
        }
        members.forEach { member ->
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .testTag("dm-pick-${member.key}")
                    .tap { vm.openDmChat(member.key) }
                    .padding(horizontal = 18.dp, vertical = 9.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(11.dp),
            ) {
                Avatar("dm", member.key, 44.dp, state, modelOverride = member)
                Column(Modifier.weight(1f)) {
                    AppText(
                        member.name,
                        color = palette.text,
                        size = 14.5.sp,
                        weight = FontWeight.Medium,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    AppText(
                        "${member.host} · ${member.model}",
                        color = palette.text3,
                        size = 12.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.padding(top = 1.dp),
                    )
                }
                UiIcon("chevron-right", 16.dp, palette.text3)
            }
        }
    }
    SheetCancel { vm.closeOverlay() }
}

@Composable
private fun GroupInfoSheet(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val group = ChatHelpers.findGroup(state, state.groupId) ?: return
    val topics = state.topics[group.id] ?: emptyList()
    val enabledCount = group.memberKeys.count { ChatHelpers.memberOf(state, it).enabled }
    Column(Modifier.fillMaxWidth().padding(top = 10.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        Avatar("group", group.id, 58.dp, state)
        AppText(group.name, color = palette.text, size = 17.sp, weight = FontWeight.SemiBold, modifier = Modifier.padding(top = 10.dp))
        AppText(
            "$enabledCount ${Loc.t("位成员 · ", "members · ")}${topics.size} ${Loc.t("个话题", "topics")}",
            color = palette.text3,
            size = 12.sp,
            modifier = Modifier.padding(top = 3.dp),
        )
    }
    Column(Modifier.fillMaxWidth().padding(start = 14.dp, end = 14.dp, top = 12.dp, bottom = 4.dp)) {
        group.memberKeys.chunked(4).forEach { row ->
            Row(Modifier.fillMaxWidth(), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                row.forEach { key ->
                    val member = ChatHelpers.memberOf(state, key)
                    Column(
                        modifier = Modifier
                            .weight(1f)
                            .testTag("group-member-${member.key}")
                            .tap(enabled = member.enabled) { vm.openDmChat(key) }
                            .padding(vertical = 6.dp),
                        horizontalAlignment = Alignment.CenterHorizontally,
                    ) {
                        Avatar(
                            "dm",
                            key,
                            44.dp,
                            state,
                            modelOverride = member,
                            modifier = Modifier.alpha(if (member.enabled) 1f else 0.4f),
                        )
                        AppText(
                            member.name,
                            color = if (member.enabled) palette.text2 else palette.text3,
                            size = 11.sp,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            textAlign = TextAlign.Center,
                            modifier = Modifier.padding(top = 6.dp),
                        )
                        if (!member.enabled) {
                            AppText(
                                Loc.t("已停用", "Disabled"),
                                color = palette.text3,
                                size = 9.5.sp,
                                maxLines = 1,
                                modifier = Modifier.padding(top = 1.dp).testTag("member-disabled-${member.key}"),
                            )
                        }
                    }
                }
                repeat(4 - row.size) { Spacer(Modifier.weight(1f)) }
            }
        }
    }
    SheetDivider()
    SheetAction(Loc.t("群内话题", "Group topics"), { vm.openGroupTopics(state.groupId) }, icon = "hash")
    SheetAction(Loc.t("新建话题", "New topic"), { vm.goNewTopic() }, icon = "plus")
    SheetCancel { vm.closeOverlay() }
}

@Composable
private fun DmInfoSheet(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val peer = ChatHelpers.memberOf(state, state.dmKey)
    Column(Modifier.fillMaxWidth().padding(top = 10.dp), horizontalAlignment = Alignment.CenterHorizontally) {
        Avatar("dm", state.dmKey, 58.dp, state, modelOverride = peer)
        AppText(peer.name, color = palette.text, size = 17.sp, weight = FontWeight.SemiBold, modifier = Modifier.padding(top = 10.dp))
        AppText(
            "${peer.host} · ${peer.model}",
            color = palette.text3,
            size = 12.sp,
            modifier = Modifier.padding(top = 3.dp),
        )
    }
    SheetDivider()
    SheetAction(Loc.t("查看通讯录", "View contacts"), { vm.openContacts() }, icon = "contacts")
    SheetAction(Loc.t("连接状态", "Status"), { vm.openMe() }, icon = "shield")
    SheetCancel { vm.closeOverlay() }
}

@Composable
private fun ConfirmDialog(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val title = if (state.repair) Loc.t("更换配对电脑？", "Change computer?") else Loc.t("取消配对？", "Unpair this phone?")
    val detail = if (state.unpairFailed) {
        Loc.t(
            "电脑未确认解除。可以重试，或仅清除此手机的连接，然后在电脑端取消配对。",
            "The computer did not confirm. Retry or forget locally and remove this device on the computer.",
        )
    } else {
        Loc.t(
            "将撤销此手机的访问权限。其他设备不受影响，再次连接需要扫码。",
            "This phone will lose access. Other devices stay paired. Scan again to reconnect.",
        )
    }
    Box(
        modifier = Modifier
            .fillMaxSize()
            .background(palette.scrim)
            .pointerInput(Unit) { detectTapGestures { vm.closeOverlay() } }
            .padding(horizontal = 32.dp),
        contentAlignment = Alignment.Center,
    ) {
        Column(
            modifier = Modifier
                .fillMaxWidth()
                .clip(RoundedCornerShape(26.dp))
                .background(palette.surface)
                .border(1.dp, palette.hairline, RoundedCornerShape(26.dp))
                .pointerInput(Unit) { detectTapGestures { } }
                .padding(top = 22.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
        ) {
            AppText(title, color = palette.text, size = 17.sp, weight = FontWeight.SemiBold)
            AppText(
                detail,
                color = palette.text2,
                size = 13.5.sp,
                lineHeight = 21.sp,
                textAlign = TextAlign.Center,
                modifier = Modifier.padding(start = 18.dp, end = 18.dp, top = 8.dp),
            )
            if (state.unpairFailed) {
                AppText(
                    Loc.t("仅清除此手机", "Forget locally"),
                    color = palette.primary,
                    size = 14.sp,
                    weight = FontWeight.Medium,
                    modifier = Modifier
                        .padding(top = 14.dp)
                        .testTag("forget-local")
                        .tap { vm.forgetLocal() }
                        .padding(horizontal = 12.dp, vertical = 8.dp),
                )
            }
            Spacer(Modifier.height(20.dp))
            HLine()
            Row(Modifier.fillMaxWidth()) {
                Box(
                    Modifier
                        .weight(1f)
                        .height(48.dp)
                        .testTag("dialog-cancel")
                        .tap { vm.closeOverlay() },
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(Loc.t("取消", "Cancel"), color = palette.text2, size = 15.sp, weight = FontWeight.Medium)
                }
                Box(Modifier.width(1.dp).height(48.dp).background(palette.hairline))
                Box(
                    Modifier
                        .weight(1f)
                        .height(48.dp)
                        .testTag("confirm-unpair")
                        .tap(enabled = !state.unpairing) { vm.unpair() },
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(
                        when {
                            state.unpairing -> Loc.t("处理中…", "Working…")
                            state.unpairFailed -> Loc.t("重试", "Retry")
                            state.repair -> Loc.t("解除并扫码", "Unpair and scan")
                            else -> Loc.t("取消配对", "Unpair")
                        },
                        color = palette.red,
                        size = 15.sp,
                        weight = FontWeight.SemiBold,
                    )
                }
            }
        }
    }
}
