package com.codebay.chat.ui

import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.slideInVertically
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.detectVerticalDragGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.imePadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.toggleable
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.dropShadow
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.shadow.Shadow
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.DpOffset
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.foundation.layout.defaultMinSize
import com.codebay.chat.core.Loc
import kotlin.math.roundToInt

@Composable
fun IosFootnote(text: String, modifier: Modifier = Modifier) {
    val palette = LocalPalette.current
    AppText(
        text,
        color = palette.text3,
        size = 12.5.sp,
        lineHeight = 18.sp,
        modifier = modifier.fillMaxWidth().padding(start = 26.dp, end = 26.dp, top = 8.dp, bottom = 4.dp),
    )
}

@Composable
fun IosSwitch(
    checked: Boolean,
    onCheckedChange: ((Boolean) -> Unit)?,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
) {
    val palette = LocalPalette.current
    val trackWidth = 50.dp
    val trackHeight = 30.dp
    val thumbSize = 26.dp
    val thumbOffset by animateDpAsState(
        targetValue = if (checked) trackWidth - thumbSize - 3.dp else 3.dp,
        animationSpec = spring(dampingRatio = 0.82f, stiffness = 520f),
        label = "iOS switch thumb",
    )
    val track by animateColorAsState(
        targetValue = when {
            !enabled -> palette.surface2
            checked -> palette.green
            else -> palette.text3.copy(alpha = 0.28f)
        },
        animationSpec = tween(180),
        label = "iOS switch track",
    )
    val interaction = remember { MutableInteractionSource() }
    val base = modifier
        .size(trackWidth, trackHeight)
        .clip(CircleShape)
        .background(track)
        .then(
            if (onCheckedChange != null) {
                Modifier.toggleable(
                    value = checked,
                    interactionSource = interaction,
                    indication = null,
                    enabled = enabled,
                    role = Role.Switch,
                    onValueChange = onCheckedChange,
                )
            } else {
                Modifier
            },
        )
    Box(base, contentAlignment = Alignment.CenterStart) {
        Box(
            Modifier
                .offset { IntOffset(thumbOffset.roundToPx(), 0) }
                .size(thumbSize)
                .dropShadow(
                    CircleShape,
                    Shadow(radius = 3.dp, color = Color.Black.copy(alpha = 0.18f), offset = DpOffset(0.dp, 1.dp)),
                )
                .background(Color.White, CircleShape),
        )
    }
}

@Composable
fun IosRow(
    title: String,
    modifier: Modifier = Modifier,
    subtitle: String? = null,
    value: String = "",
    valueColor: Color = LocalPalette.current.text3,
    leading: (@Composable () -> Unit)? = null,
    leadingIcon: String? = null,
    iconTint: Color = Color.White,
    iconBackground: Color = LocalPalette.current.primary,
    badge: Boolean = false,
    selected: Boolean? = null,
    showChevron: Boolean = true,
    danger: Boolean = false,
    enabled: Boolean = true,
    centered: Boolean = false,
    titleWeight: FontWeight = FontWeight.Medium,
    titleSize: TextUnit = 15.sp,
    onClick: (() -> Unit)? = null,
    trailing: (@Composable () -> Unit)? = null,
) {
    val palette = LocalPalette.current
    val interaction = remember { MutableInteractionSource() }
    val actionModifier = when {
        onClick == null -> Modifier
        selected != null -> Modifier.selectable(
            selected = selected,
            interactionSource = interaction,
            indication = null,
            enabled = enabled,
            role = Role.RadioButton,
            onClick = onClick,
        )
        else -> Modifier.semantics { role = Role.Button }.tap(enabled = enabled, onClick = onClick)
    }
    val rowModifier = modifier
        .fillMaxWidth()
        .alpha(if (enabled) 1f else 0.45f)
        .then(actionModifier)
        .padding(horizontal = 16.dp, vertical = 11.dp)
    if (centered) {
        Box(rowModifier, contentAlignment = Alignment.Center) {
            AppText(
                title,
                color = if (danger) palette.red else palette.text,
                size = titleSize,
                weight = titleWeight,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
                textAlign = TextAlign.Center,
            )
        }
        return
    }
    Row(
        modifier = rowModifier,
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        if (leading != null) {
            leading()
        } else if (leadingIcon != null) {
            Box(
                Modifier
                    .size(30.dp)
                    .clip(RoundedCornerShape(8.dp))
                    .background(iconBackground),
                contentAlignment = Alignment.Center,
            ) {
                UiIcon(leadingIcon, 17.dp, iconTint, strokeWidth = 1.9f)
            }
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(2.dp)) {
            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(6.dp)) {
                AppText(
                    title,
                    color = if (danger) palette.red else palette.text,
                    size = titleSize,
                    weight = titleWeight,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.weight(1f, fill = false),
                )
                if (badge) IosOverrideBadge()
            }
            if (!subtitle.isNullOrBlank()) {
                AppText(
                    subtitle,
                    color = palette.text3,
                    size = 12.sp,
                    lineHeight = 17.sp,
                    maxLines = 2,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        if (value.isNotEmpty()) {
            AppText(
                value,
                color = valueColor,
                size = 14.sp,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
                textAlign = TextAlign.End,
                modifier = Modifier.widthIn(max = 156.dp),
            )
        }
        trailing?.invoke()
        if (trailing == null && selected == true) {
            UiIcon("check", 16.dp, palette.primary, strokeWidth = 2f)
        }
        if (showChevron && onClick != null) {
            UiIcon("chevron-right", 16.dp, palette.text3.copy(alpha = 0.65f))
        }
    }
}

@Composable
fun IosInfoRow(
    label: String,
    value: String,
    modifier: Modifier = Modifier,
    valueColor: Color = LocalPalette.current.text3,
    dotColor: Color? = null,
    valueMaxLines: Int = 2,
) {
    val palette = LocalPalette.current
    Row(
        modifier = modifier.fillMaxWidth().padding(horizontal = 16.dp, vertical = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        AppText(label, color = palette.text, size = 15.sp, weight = FontWeight.Medium, maxLines = 2, overflow = TextOverflow.Ellipsis)
        Spacer(Modifier.weight(1f))
        Row(
            modifier = Modifier.weight(1f, fill = false),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.End),
        ) {
            if (dotColor != null) {
                Box(Modifier.size(7.dp).clip(CircleShape).background(dotColor))
            }
            AppText(
                value,
                color = valueColor,
                size = 14.sp,
                maxLines = valueMaxLines,
                overflow = TextOverflow.Ellipsis,
                textAlign = TextAlign.End,
            )
        }
    }
}

@Composable
fun IosOverrideBadge() {
    val palette = LocalPalette.current
    Box(
        modifier = Modifier
            .clip(RoundedCornerShape(5.dp))
            .background(palette.warningSoft)
            .padding(horizontal = 6.dp, vertical = 2.dp),
    ) {
        AppText(Loc.t("本地覆写", "local override"), color = palette.warning, size = 10.sp, weight = FontWeight.SemiBold)
    }
}

@Composable
fun IosFormBar(
    title: String,
    onClose: () -> Unit,
    onSave: (() -> Unit)? = null,
    saveEnabled: Boolean = true,
    saveBusy: Boolean = false,
    saveLabel: String = Loc.t("保存", "Save"),
    saveTag: String = "",
    closeDescription: String = Loc.t("关闭", "Close"),
) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .height(58.dp)
            .padding(horizontal = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        GlassNavButton("xmark", onClose, contentDescription = closeDescription, size = 40.dp, iconSize = 18.dp)
        AppText(
            title,
            color = palette.text,
            size = 17.sp,
            weight = FontWeight.SemiBold,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            textAlign = TextAlign.Center,
            modifier = Modifier.weight(1f).padding(horizontal = 8.dp),
        )
        if (onSave != null) {
            GlassSaveButton(
                label = saveLabel,
                onClick = onSave,
                enabled = saveEnabled,
                busy = saveBusy,
                modifier = if (saveTag.isNotEmpty()) Modifier.testTag(saveTag) else Modifier,
            )
        } else {
            Spacer(Modifier.size(40.dp))
        }
    }
}

@Composable
fun IosSettingsBar(
    title: String,
    onBack: () -> Unit,
    modifier: Modifier = Modifier,
) {
    val palette = LocalPalette.current
    Row(
        modifier = modifier.fillMaxWidth().height(56.dp).padding(horizontal = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        GlassNavButton(
            "chevron-left",
            onBack,
            contentDescription = Loc.t("返回", "Back"),
            size = 40.dp,
            iconSize = 19.dp,
        )
        AppText(
            title,
            color = palette.text,
            size = 17.sp,
            weight = FontWeight.SemiBold,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            textAlign = TextAlign.Center,
            modifier = Modifier.weight(1f).padding(horizontal = 8.dp),
        )
        Spacer(Modifier.size(40.dp))
    }
}

@Composable
fun IosSheet(
    title: String,
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
    subtitle: String? = null,
    maxHeightFraction: Float = 0.86f,
    scrollable: Boolean = true,
    content: @Composable ColumnScope.() -> Unit,
) {
    val palette = LocalPalette.current
    var shown by remember { mutableStateOf(false) }
    var dragOffset by remember { mutableFloatStateOf(0f) }
    LaunchedEffect(Unit) { shown = true }
    val sheetShape = RoundedCornerShape(topStart = 32.dp, topEnd = 32.dp)
    BoxWithConstraints(modifier.fillMaxSize()) {
        val maxSheet = maxHeight * maxHeightFraction
        Box(
            Modifier
                .fillMaxSize()
                .background(palette.scrim)
                .pointerInput(Unit) { detectTapGestures { onDismiss() } },
        )
        AnimatedVisibility(
            visible = shown,
            enter = slideInVertically(
                initialOffsetY = { height -> height / 2 },
                animationSpec = tween(240),
            ) + fadeIn(animationSpec = tween(180)),
            modifier = Modifier.align(Alignment.BottomCenter).fillMaxWidth(),
        ) {
            Column(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(max = maxSheet)
                    .offset { IntOffset(0, dragOffset.roundToInt()) }
                    .clip(sheetShape)
                    .background(
                        Brush.verticalGradient(
                            listOf(
                                palette.surface.copy(alpha = if (palette.dark) 0.98f else 0.97f),
                                palette.surface.copy(alpha = if (palette.dark) 0.94f else 0.92f),
                            ),
                        ),
                    )
                    .border(
                        1.dp,
                        Color.White.copy(alpha = if (palette.dark) 0.10f else 0.72f),
                        sheetShape,
                    )
                    .pointerInput(Unit) { detectTapGestures { } }
                    .imePadding()
                    .padding(bottom = 18.dp),
            ) {
                Box(
                    Modifier
                        .fillMaxWidth()
                        .padding(top = 8.dp, bottom = 4.dp)
                        .pointerInput(onDismiss) {
                            detectVerticalDragGestures(
                                onDragEnd = {
                                    if (dragOffset > 140f) onDismiss() else dragOffset = 0f
                                },
                                onDragCancel = { dragOffset = 0f },
                            ) { change, dragAmount ->
                                change.consume()
                                dragOffset = (dragOffset + dragAmount).coerceAtLeast(0f)
                            }
                        },
                    contentAlignment = Alignment.Center,
                ) {
                    Box(Modifier.size(36.dp, 5.dp).clip(RoundedCornerShape(3.dp)).background(palette.line))
                }
                Box(
                    Modifier.fillMaxWidth().padding(horizontal = 14.dp, vertical = 4.dp),
                    contentAlignment = Alignment.Center,
                ) {
                    AppText(
                        title,
                        color = palette.text,
                        size = 17.sp,
                        weight = FontWeight.SemiBold,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                        textAlign = TextAlign.Center,
                        modifier = Modifier.padding(horizontal = 46.dp),
                    )
                    Box(Modifier.align(Alignment.CenterEnd)) {
                        GlassNavButton(
                            "xmark",
                            onDismiss,
                            size = 34.dp,
                            iconSize = 15.dp,
                            contentDescription = Loc.t("关闭", "Close"),
                        )
                    }
                }
                if (!subtitle.isNullOrBlank()) {
                    AppText(
                        subtitle,
                        color = palette.text3,
                        size = 12.sp,
                        textAlign = TextAlign.Center,
                        maxLines = 2,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.fillMaxWidth().padding(start = 24.dp, end = 24.dp, top = 1.dp, bottom = 2.dp),
                    )
                }
                if (scrollable) {
                    Column(
                        modifier = Modifier
                            .fillMaxWidth()
                            .weight(1f, fill = false)
                            .verticalScroll(rememberScrollState())
                            .padding(top = 8.dp),
                        content = content,
                    )
                } else {
                    Spacer(Modifier.height(4.dp))
                    content()
                }
            }
        }
    }
}

@Composable
fun IosSheetDivider(start: Dp = 0.dp) {
    HLine(modifier = Modifier.padding(start = start))
}

@Composable
fun IosSheetGroupLabel(text: String, modifier: Modifier = Modifier) {
    val palette = LocalPalette.current
    AppText(
        text,
        color = palette.text3,
        size = 12.5.sp,
        weight = FontWeight.Medium,
        modifier = modifier.fillMaxWidth().padding(start = 20.dp, end = 20.dp, top = 12.dp, bottom = 6.dp),
    )
}

@Composable
fun IosSegmented(
    options: List<Pair<String, String>>,
    selectedKey: String,
    onSelect: (String) -> Unit,
    modifier: Modifier = Modifier,
    tagFor: (String) -> String? = { null },
    selectedTextColor: Color = LocalPalette.current.text,
) {
    val palette = LocalPalette.current
    val gap = 3.dp
    val selectedIndex = options.indexOfFirst { it.first == selectedKey }
    Box(
        modifier = modifier
            .fillMaxWidth()
            .clip(RoundedCornerShape(11.dp))
            .background(palette.surface2.copy(alpha = if (palette.dark) 0.9f else 1f))
            .padding(3.dp),
    ) {
        BoxWithConstraints(Modifier.fillMaxWidth().height(34.dp)) {
            val count = options.size
            val segmentWidth = if (count > 0) {
                ((maxWidth - gap * (count - 1)) / count).coerceAtLeast(0.dp)
            } else {
                0.dp
            }
            val pillOffset by animateDpAsState(
                targetValue = if (selectedIndex >= 0) (segmentWidth + gap) * selectedIndex else 0.dp,
                animationSpec = tween(180),
                label = "segment pill",
            )
            if (selectedIndex >= 0 && segmentWidth > 0.dp) {
                Box(
                    modifier = Modifier
                        .offset(x = pillOffset)
                        .width(segmentWidth)
                        .height(34.dp)
                        .clip(RoundedCornerShape(9.dp))
                        .background(palette.surface)
                        .border(0.5.dp, palette.hairline, RoundedCornerShape(9.dp))
                        .testTag("ios-segmented-pill"),
                )
            }
            Row(
                modifier = Modifier.fillMaxSize(),
                horizontalArrangement = Arrangement.spacedBy(gap),
            ) {
                options.forEachIndexed { index, (key, label) ->
                    val active = index == selectedIndex
                    val interaction = remember { MutableInteractionSource() }
                    val pressed by interaction.collectIsPressedAsState()
                    val tag = tagFor(key)
                    Box(
                        modifier = Modifier
                            .weight(1f)
                            .height(34.dp)
                            .then(if (tag != null) Modifier.testTag(tag) else Modifier)
                            .clip(RoundedCornerShape(9.dp))
                            .selectable(active, interaction, null, role = Role.Tab) { onSelect(key) },
                        contentAlignment = Alignment.Center,
                    ) {
                        AppText(
                            label,
                            color = if (active) selectedTextColor else palette.text2,
                            size = 13.sp,
                            weight = if (active) FontWeight.SemiBold else FontWeight.Medium,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            textAlign = TextAlign.Center,
                            modifier = Modifier.alpha(if (pressed) 0.62f else 1f),
                        )
                    }
                }
            }
        }
    }
}

@Composable
fun IosHero(
    icon: String,
    title: String,
    subtitle: String,
    modifier: Modifier = Modifier,
    iconBackground: Brush? = null,
) {
    val palette = LocalPalette.current
    val resolvedBackground = iconBackground ?: Brush.linearGradient(listOf(Color(0xFF71C8FF), palette.primary))
    Row(
        modifier = modifier.fillMaxWidth().padding(start = 22.dp, end = 22.dp, top = 28.dp, bottom = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(14.dp),
    ) {
        Box(
            Modifier
                .size(52.dp)
                .clip(RoundedCornerShape(15.dp))
                .background(resolvedBackground),
            contentAlignment = Alignment.Center,
        ) {
            UiIcon(icon, 27.dp, Color.White, strokeWidth = 1.9f)
        }
        Column(Modifier.weight(1f), verticalArrangement = Arrangement.spacedBy(4.dp)) {
            AppText(
                title,
                color = palette.text,
                size = 22.sp,
                weight = FontWeight.Bold,
                letterSpacing = (-0.3f).sp,
                maxLines = 2,
                overflow = TextOverflow.Ellipsis,
            )
            if (subtitle.isNotBlank()) {
                AppText(
                    subtitle,
                    color = palette.text2,
                    size = 13.sp,
                    lineHeight = 19.sp,
                    maxLines = 3,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}

@Composable
fun IosActionButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    height: Dp = 48.dp,
    danger: Boolean = false,
    secondary: Boolean = false,
) {
    val palette = LocalPalette.current
    val background = when {
        !enabled -> palette.surface2
        danger -> palette.redSoft
        secondary -> palette.surface2
        else -> palette.primary
    }
    val contentColor = when {
        !enabled -> palette.text3
        danger -> palette.red
        secondary -> palette.text
        else -> palette.onPrimary
    }
    Box(
        modifier = modifier
            .fillMaxWidth()
            .defaultMinSize(minHeight = height)
            .height(height)
            .clip(RoundedCornerShape(14.dp))
            .background(background)
            .semantics { role = Role.Button }
            .tap(enabled = enabled, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        AppText(
            text,
            color = contentColor,
            size = 15.5.sp,
            weight = FontWeight.SemiBold,
            maxLines = 2,
            overflow = TextOverflow.Ellipsis,
            textAlign = TextAlign.Center,
        )
    }
}
