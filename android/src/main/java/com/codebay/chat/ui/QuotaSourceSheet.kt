package com.codebay.chat.ui

import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.material3.CircularProgressIndicator
import androidx.compose.runtime.Composable
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.PasswordVisualTransformation
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Loc
import com.codebay.chat.core.QuotaConstants
import com.codebay.chat.core.QuotaHelpers
import com.codebay.chat.core.QuotaSheetState
import com.codebay.chat.core.QuotaSourceDraft

@Composable
fun QuotaOverlayHost(state: ChatUiState, vm: ChatViewModel) {
    val quota = state.quota
    val actions = vm.quotaActions
    when (val sheet = quota.sheet) {
        QuotaSheetState.None -> Unit
        is QuotaSheetState.EditSource -> QuotaSourceEditSheet(
            draft = sheet.draft,
            hosts = quota.hosts,
            busy = quota.busy,
            testing = quota.testing,
            testError = quota.testError,
            testResult = quota.testResult?.let { snap ->
                when {
                    snap.balance != null -> if (snap.balance.unlimited) {
                        Loc.t("连接成功 · 不限额度", "Connected · Unlimited")
                    } else {
                        Loc.t(
                            "连接成功 · 余额 ${QuotaHelpers.formatCurrency(snap.balance.remaining, snap.balance.currency)}",
                            "Connected · Balance ${QuotaHelpers.formatCurrency(snap.balance.remaining, snap.balance.currency)}",
                        )
                    }
                    snap.status == QuotaConstants.STATUS_OK -> Loc.t("连接成功", "Connected")
                    else -> QuotaHelpers.statusLabel(snap.status, snap.stale)
                }
            }.orEmpty(),
            onUpdate = actions::updateDraft,
            onTest = actions::testDraft,
            onSave = actions::saveDraft,
            onDismiss = actions::closeSheet,
        )
        is QuotaSheetState.ConfirmDelete -> MgmtConfirmDialog(
            title = Loc.t("删除自定义来源", "Delete custom source"),
            detail = Loc.t(
                "确认删除「${sheet.source.name}」吗？同时会清理已缓存的额度卡片。",
                "Delete \"${sheet.source.name}\"? Cached quota cards will also be cleared.",
            ),
            confirmText = Loc.t("删除", "Delete"),
            busy = quota.busy,
            onDismiss = actions::closeSheet,
            onConfirm = actions::confirmDeleteSource,
        )
    }
}

@Composable
private fun QuotaSourceEditSheet(
    draft: QuotaSourceDraft,
    hosts: List<String>,
    busy: Boolean,
    testing: Boolean,
    testError: String,
    testResult: String,
    onUpdate: ((QuotaSourceDraft) -> QuotaSourceDraft) -> Unit,
    onTest: () -> Unit,
    onSave: () -> Unit,
    onDismiss: () -> Unit,
) {
    val palette = LocalPalette.current
    MgmtSheetContainer(
        title = if (draft.isEdit) Loc.t("编辑自定义来源", "Edit custom source") else Loc.t("添加自定义来源", "Add custom source"),
        subtitle = Loc.t("密钥仅加密保存在电脑端，不会回显", "Secrets stay stored on your desktop and are never echoed back"),
        onDismiss = onDismiss,
    ) {
        Column(
            modifier = Modifier.padding(horizontal = 16.dp, vertical = 8.dp),
            verticalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            QuotaField(
                label = Loc.t("名称", "Name"),
                value = draft.name,
                placeholder = Loc.t("例如：Team Relay", "e.g. Team Relay"),
                tag = "quota-form-name",
                onValueChange = { v -> onUpdate { it.copy(name = v) } },
            )
            // Protocol selector
            Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                AppText(Loc.t("协议", "Protocol"), size = 12.sp, color = palette.text2, weight = FontWeight.Medium)
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    listOf(
                        QuotaConstants.KIND_NEWAPI to "New API",
                        QuotaConstants.KIND_APIKEY to "API Key",
                    ).forEach { (proto, label) ->
                        val active = draft.protocol == proto
                        Box(
                            modifier = Modifier
                                .clip(RoundedCornerShape(10.dp))
                                .background(if (active) palette.primary else palette.surface2)
                                .tap { onUpdate { it.copy(protocol = proto) } }
                                .padding(horizontal = 14.dp, vertical = 8.dp),
                        ) {
                            AppText(
                                label,
                                size = 12.5.sp,
                                color = if (active) palette.onPrimary else palette.text2,
                                weight = FontWeight.SemiBold,
                            )
                        }
                    }
                }
            }
            QuotaField(
                label = Loc.t("服务地址", "Base URL"),
                value = draft.baseUrl,
                placeholder = "https://api.example.com",
                tag = "quota-form-url",
                onValueChange = { v -> onUpdate { it.copy(baseUrl = v) } },
            )
            if (draft.protocol == QuotaConstants.KIND_NEWAPI) {
                QuotaField(
                    label = Loc.t("用户 ID（可选）", "User ID (optional)"),
                    value = draft.userId,
                    placeholder = "1001",
                    tag = "quota-form-userid",
                    onValueChange = { v -> onUpdate { it.copy(userId = v) } },
                )
            }
            // Currency + Quota per unit
            Row(horizontalArrangement = Arrangement.spacedBy(10.dp), modifier = Modifier.fillMaxWidth()) {
                Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                    AppText(Loc.t("货币", "Currency"), size = 12.sp, color = palette.text2, weight = FontWeight.Medium)
                    Row(horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                        listOf("$", "¥").forEach { cur ->
                            val active = draft.currency == cur
                            Box(
                                modifier = Modifier
                                    .height(40.dp)
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(if (active) palette.primary else palette.surface2)
                                    .tap { onUpdate { it.copy(currency = cur) } }
                                    .padding(horizontal = 14.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                AppText(cur, size = 14.sp, weight = FontWeight.Bold, color = if (active) palette.onPrimary else palette.text2)
                            }
                        }
                    }
                }
                Box(Modifier.weight(1f)) {
                    QuotaField(
                        label = Loc.t("换算系数（可选）", "Quota per unit (optional)"),
                        value = draft.quotaPerUnit,
                        placeholder = "500000",
                        tag = "quota-form-qpu",
                        onValueChange = { v -> onUpdate { it.copy(quotaPerUnit = v) } },
                    )
                }
            }
            // Remote host tag
            if (hosts.size > 1) {
                Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                    AppText(Loc.t("归属主机", "Host"), size = 12.sp, color = palette.text2, weight = FontWeight.Medium)
                    Row(
                        modifier = Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        hosts.forEach { host ->
                            val active = draft.remoteHost == host
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(if (active) palette.primary else palette.surface2)
                                    .tap { onUpdate { it.copy(remoteHost = host) } }
                                    .padding(horizontal = 11.dp, vertical = 7.dp),
                            ) {
                                AppText(
                                    QuotaHelpers.hostLabel(host),
                                    size = 12.sp,
                                    color = if (active) palette.onPrimary else palette.text2,
                                    weight = FontWeight.SemiBold,
                                )
                            }
                        }
                    }
                }
            }
            // Secret input (never prefilled)
            if (draft.isEdit && draft.hasExistingSecret) {
                Row(horizontalArrangement = Arrangement.spacedBy(8.dp)) {
                    listOf(false to Loc.t("保留现有密钥", "Keep existing secret"), true to Loc.t("替换密钥", "Replace secret"))
                        .forEach { (replace, label) ->
                            val active = draft.replaceSecret == replace
                            Box(
                                modifier = Modifier
                                    .clip(RoundedCornerShape(10.dp))
                                    .background(if (active) palette.primarySoft else palette.surface2)
                                    .border(Dp.Hairline, if (active) palette.primary else palette.line, RoundedCornerShape(10.dp))
                                    .tap { onUpdate { it.copy(replaceSecret = replace, secret = if (replace) it.secret else "") } }
                                    .padding(horizontal = 11.dp, vertical = 7.dp),
                            ) {
                                AppText(label, size = 12.sp, color = if (active) palette.primary else palette.text2, weight = FontWeight.Medium)
                            }
                        }
                }
            }
            if (!draft.isEdit || draft.replaceSecret || !draft.hasExistingSecret) {
                QuotaField(
                    label = Loc.t("密钥 / Access Token", "API Key / Access Token"),
                    value = draft.secret,
                    placeholder = "sk-...",
                    secret = true,
                    tag = "quota-form-secret",
                    onValueChange = { v -> onUpdate { it.copy(secret = v) } },
                )
            }

            if (testResult.isNotEmpty()) {
                AppText(testResult, size = 12.sp, color = palette.green, weight = FontWeight.Medium)
            }
            if (testError.isNotEmpty()) {
                AppText(testError, size = 12.sp, color = palette.red)
            }

            Row(
                modifier = Modifier.fillMaxWidth().padding(top = 4.dp),
                horizontalArrangement = Arrangement.spacedBy(10.dp),
            ) {
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(42.dp)
                        .clip(RoundedCornerShape(11.dp))
                        .background(palette.surface2)
                        .testTag("quota-form-test")
                        .tap(enabled = !testing && !busy, onClick = onTest),
                    contentAlignment = Alignment.Center,
                ) {
                    if (testing) {
                        CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 2.dp, color = palette.primary)
                    } else {
                        AppText(Loc.t("测试连接", "Test"), size = 13.5.sp, weight = FontWeight.SemiBold, color = palette.text)
                    }
                }
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .height(42.dp)
                        .clip(RoundedCornerShape(11.dp))
                        .background(palette.primary)
                        .testTag("quota-form-save")
                        .tap(enabled = !busy && !testing, onClick = onSave),
                    contentAlignment = Alignment.Center,
                ) {
                    if (busy) {
                        CircularProgressIndicator(modifier = Modifier.size(16.dp), strokeWidth = 2.dp, color = palette.onPrimary)
                    } else {
                        AppText(Loc.t("保存", "Save"), size = 13.5.sp, weight = FontWeight.SemiBold, color = palette.onPrimary)
                    }
                }
            }
        }
    }
}

@Composable
private fun QuotaField(
    label: String,
    value: String,
    placeholder: String,
    secret: Boolean = false,
    tag: String = "",
    onValueChange: (String) -> Unit,
) {
    val palette = LocalPalette.current
    Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
        AppText(label, size = 12.sp, color = palette.text2, weight = FontWeight.Medium)
        Box(
            modifier = Modifier
                .fillMaxWidth()
                .height(40.dp)
                .clip(RoundedCornerShape(10.dp))
                .background(palette.surface2)
                .border(Dp.Hairline, palette.line, RoundedCornerShape(10.dp))
                .padding(horizontal = 11.dp),
            contentAlignment = Alignment.CenterStart,
        ) {
            if (value.isEmpty()) {
                AppText(placeholder, size = 13.sp, color = palette.text3)
            }
            BasicTextField(
                value = value,
                onValueChange = onValueChange,
                singleLine = true,
                textStyle = TextStyle(color = palette.text, fontSize = 13.sp),
                cursorBrush = SolidColor(palette.primary),
                visualTransformation = if (secret) PasswordVisualTransformation() else VisualTransformation.None,
                modifier = Modifier.fillMaxWidth().let { if (tag.isNotEmpty()) it.testTag(tag) else it },
            )
        }
    }
}
