package com.codebay.chat.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ExperimentalLayoutApi
import androidx.compose.foundation.layout.FlowRow
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.Loc
import com.codebay.chat.core.SyncConfirmAction
import com.codebay.chat.core.SyncConfirmOverrideRow
import com.codebay.chat.core.SyncConfirmPreview

@OptIn(ExperimentalLayoutApi::class)
@Composable
fun SyncConfirmSheet(
    preview: SyncConfirmPreview,
    busy: Boolean,
    onDismiss: () -> Unit,
    onConfirm: () -> Unit,
) {
    val palette = LocalPalette.current
    val (title, intro, confirmLabel) = when (preview.action) {
        SyncConfirmAction.OverwriteLinked -> Triple(
            Loc.t("覆盖关联成员", "Overwrite linked members"),
            Loc.t(
                "将用当前档案覆盖 ${preview.linkedCount} 个关联成员（${preview.profileName}），并清除它们的本地覆写。",
                "Will overwrite ${preview.linkedCount} linked members with profile \"${preview.profileName}\" and clear their local overrides.",
            ),
            Loc.t("覆盖 ${preview.linkedCount} 个成员", "Overwrite ${preview.linkedCount}"),
        )
        SyncConfirmAction.PushProfile -> Triple(
            Loc.t("写回全局档案", "Save to global profile"),
            Loc.t(
                "将把当前成员配置写入全局档案「${preview.profileName}」，并清除本成员的本地覆写；其他关联成员会跟随档案更新（有本地覆写的字段除外）。",
                "Write this member's settings to global profile \"${preview.profileName}\" and clear this member's local overrides; other linked members follow except locally overridden fields.",
            ),
            Loc.t("写回档案", "Save to profile"),
        )
        SyncConfirmAction.FollowProfile -> Triple(
            Loc.t("恢复跟随档案", "Follow global profile"),
            Loc.t(
                "将丢弃本成员的本地覆写，并按全局档案「${preview.profileName}」恢复以下字段：",
                "Discard this member's local overrides and restore these fields from global profile \"${preview.profileName}\":",
            ),
            Loc.t("恢复跟随", "Follow profile"),
        )
    }

    BoxWithConstraints(Modifier.fillMaxSize().testTag("sheet-sync-confirm")) {
        val maxSheet = maxHeight * 0.84f
        Box(
            Modifier
                .fillMaxSize()
                .background(palette.scrim)
                .pointerInput(Unit) { detectTapGestures { if (!busy) onDismiss() } },
        )
        Column(
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .fillMaxWidth()
                .heightIn(max = maxSheet)
                .clip(RoundedCornerShape(topStart = 28.dp, topEnd = 28.dp))
                .background(palette.surface)
                .pointerInput(Unit) { detectTapGestures { } }
                .padding(bottom = 24.dp),
        ) {
            Box(Modifier.fillMaxWidth().padding(top = 8.dp, bottom = 10.dp), contentAlignment = Alignment.Center) {
                Box(Modifier.size(38.dp, 5.dp).clip(RoundedCornerShape(2.dp)).background(palette.line))
            }
            Column(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 6.dp)) {
                AppText(title, color = palette.text, size = 17.sp, weight = FontWeight.SemiBold)
                AppText(intro, color = palette.text2, size = 13.sp, lineHeight = 19.sp, modifier = Modifier.padding(top = 6.dp))
            }
            HLine(modifier = Modifier.padding(top = 8.dp))
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .weight(1f, fill = false)
                    .verticalScroll(rememberScrollState())
                    .padding(horizontal = 18.dp, vertical = 14.dp),
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                when (preview.action) {
                    SyncConfirmAction.OverwriteLinked -> {
                        if (preview.changedFields.isNotEmpty()) {
                            AppText(Loc.t("将同步的字段", "Fields to sync"), color = palette.text, size = 12.5.sp, weight = FontWeight.SemiBold)
                            SyncFieldChips(preview.changedFields)
                        } else {
                            AppText(
                                Loc.t("关联成员的配置已与档案一致，无需更新字段。", "Linked members already match the profile; no fields will change."),
                                color = palette.text3,
                                size = 12.5.sp,
                            )
                        }
                        if (preview.overrides.isNotEmpty()) {
                            AppText(
                                Loc.t("将清除 ${preview.overrides.size} 个成员的本地覆写：", "Local overrides to clear on ${preview.overrides.size} members:"),
                                color = palette.warning,
                                size = 12.5.sp,
                                weight = FontWeight.SemiBold,
                            )
                            SyncOverrideList(preview.overrides, warning = true)
                        }
                    }
                    SyncConfirmAction.PushProfile -> {
                        if (preview.changedFields.isNotEmpty()) {
                            AppText(Loc.t("将写入档案的字段", "Fields to write to the profile"), color = palette.text, size = 12.5.sp, weight = FontWeight.SemiBold)
                            SyncFieldChips(preview.changedFields)
                        } else {
                            AppText(Loc.t("全局档案没有字段变化。", "No profile fields will change."), color = palette.text3, size = 12.5.sp)
                        }
                        if (preview.ownOverrides.isNotEmpty()) {
                            AppText(
                                Loc.t("将清除本成员的本地覆写：${preview.ownOverrides.joinToString("、")}", "Local overrides to clear on this member: ${preview.ownOverrides.joinToString(", ")}"),
                                color = palette.warning,
                                size = 12.5.sp,
                            )
                        }
                        if (preview.otherCount > 0) {
                            AppText(
                                Loc.t("其他 ${preview.otherCount} 个关联成员会跟随档案更新。", "${preview.otherCount} other linked members will follow the profile."),
                                color = palette.text3,
                                size = 12.5.sp,
                            )
                        }
                        if (preview.otherOverrides.isNotEmpty()) {
                            AppText(Loc.t("以下成员的本地覆写字段保持不变：", "Local overrides kept on other members:"), color = palette.text, size = 12.5.sp, weight = FontWeight.SemiBold)
                            SyncOverrideList(preview.otherOverrides, warning = false)
                        }
                    }
                    SyncConfirmAction.FollowProfile -> {
                        if (preview.ownOverrides.isNotEmpty()) {
                            AppText(Loc.t("将按全局档案恢复的字段", "Fields restored from the profile"), color = palette.text, size = 12.5.sp, weight = FontWeight.SemiBold)
                            SyncFieldChips(preview.ownOverrides)
                        } else {
                            AppText(Loc.t("该成员没有本地覆写。", "This member has no local overrides."), color = palette.text3, size = 12.5.sp)
                        }
                        AppText(
                            Loc.t("本页尚未保存的修改也会一并丢弃。", "Unsaved edits on this page will also be discarded."),
                            color = palette.text3,
                            size = 12.sp,
                        )
                    }
                }
                AppText(
                    Loc.t("成员 @标识与启用状态仅在本群聊生效，不随档案同步。", "Member @handles and enabled state are channel-local and never synced by the profile."),
                    color = palette.text3,
                    size = 11.5.sp,
                )
            }
            Row(
                modifier = Modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(46.dp)
                        .clip(RoundedCornerShape(13.dp))
                        .background(palette.surface2)
                        .tap(enabled = !busy) { onDismiss() },
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(Loc.t("取消", "Cancel"), color = palette.text, size = 15.sp, weight = FontWeight.SemiBold)
                }
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(46.dp)
                        .clip(RoundedCornerShape(13.dp))
                        .background(if (busy) palette.surface2 else palette.primary)
                        .testTag("sync-confirm-submit")
                        .tap(enabled = !busy) { onConfirm() },
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(
                        if (busy) Loc.t("处理中…", "Working…") else confirmLabel,
                        color = if (busy) palette.text3 else palette.onPrimary,
                        size = 15.sp,
                        weight = FontWeight.SemiBold,
                    )
                }
            }
        }
    }
}

@OptIn(ExperimentalLayoutApi::class)
@Composable
private fun SyncFieldChips(labels: List<String>) {
    val palette = LocalPalette.current
    FlowRow(
        horizontalArrangement = Arrangement.spacedBy(6.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        labels.forEach { label ->
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(7.dp))
                    .background(palette.primarySoft)
                    .padding(horizontal = 8.dp, vertical = 4.dp),
            ) {
                AppText(label, color = palette.primary, size = 12.sp, weight = FontWeight.Medium)
            }
        }
    }
}

@Composable
private fun SyncOverrideList(rows: List<SyncConfirmOverrideRow>, warning: Boolean) {
    val palette = LocalPalette.current
    val color = if (warning) palette.warning else palette.text2
    Column(verticalArrangement = Arrangement.spacedBy(4.dp)) {
        rows.forEach { row ->
            AppText(
                Loc.t("${row.member}：${row.fields.joinToString("、")}", "${row.member}: ${row.fields.joinToString(", ")}"),
                color = color,
                size = 12.sp,
                lineHeight = 18.sp,
            )
        }
    }
}
