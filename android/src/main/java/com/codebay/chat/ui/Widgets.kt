package com.codebay.chat.ui

import android.graphics.Bitmap
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.BorderStroke
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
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
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Text
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.remember
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.drawBehind
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.painter.BitmapPainter
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import com.codebay.chat.core.AvatarLogic
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatKeys
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Conversation
import com.codebay.chat.core.GroupDto
import com.codebay.chat.core.HomeFilter
import com.codebay.chat.core.Loc
import com.codebay.chat.core.MdBlock
import com.codebay.chat.core.MdInline
import com.codebay.chat.core.Markdown
import com.codebay.chat.core.MemberView
import com.codebay.chat.core.MessageDto
import com.codebay.chat.core.Overlay
import com.codebay.chat.core.PageState
import com.codebay.chat.core.Route
import com.codebay.chat.core.Screen
import com.codebay.chat.core.ThemeMode
import com.codebay.chat.core.TopicView
import com.codebay.chat.core.Variant
import kotlinx.coroutines.delay

@Composable
fun Modifier.tap(enabled: Boolean = true, onClick: () -> Unit): Modifier {
    val interaction = remember { MutableInteractionSource() }
    return clickable(
        interactionSource = interaction,
        indication = null,
        enabled = enabled,
        onClick = onClick,
    )
}

@Composable
fun AppText(
    text: String,
    modifier: Modifier = Modifier,
    color: Color = LocalPalette.current.text,
    size: TextUnit = 14.5.sp,
    weight: FontWeight = FontWeight.Normal,
    lineHeight: TextUnit = TextUnit.Unspecified,
    maxLines: Int = Int.MAX_VALUE,
    overflow: TextOverflow = TextOverflow.Clip,
    textAlign: TextAlign? = null,
    fontFamily: FontFamily? = null,
    letterSpacing: TextUnit = TextUnit.Unspecified,
) {
    Text(
        text = text,
        modifier = modifier,
        color = color,
        fontSize = size,
        fontWeight = weight,
        lineHeight = lineHeight,
        maxLines = maxLines,
        overflow = overflow,
        textAlign = textAlign,
        fontFamily = fontFamily,
        letterSpacing = letterSpacing,
    )
}

@Composable
fun HLine(color: Color = LocalPalette.current.hairline, modifier: Modifier = Modifier) {
    Box(modifier.fillMaxWidth().height(1.dp).background(color))
}

@Composable
fun RoundIconButton(
    icon: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    tint: Color = LocalPalette.current.text2,
    background: Color = Color.Transparent,
    size: Dp = 36.dp,
    iconSize: Dp = 20.dp,
    strokeWidth: Float? = null,
    enabled: Boolean = true,
    contentDescription: String? = null,
) {
    Box(
        modifier = modifier
            .size(size)
            .clip(CircleShape)
            .background(background)
            .tap(enabled = enabled, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        UiIcon(icon, iconSize, if (enabled) tint else LocalPalette.current.text3, strokeWidth = strokeWidth)
    }
}

@Composable
fun PrimaryButton(
    text: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    icon: String? = null,
    enabled: Boolean = true,
    height: Dp = 52.dp,
) {
    val palette = LocalPalette.current
    val bg = if (enabled) palette.primary else palette.surface2
    val fg = if (enabled) palette.onPrimary else palette.text3
    Row(
        modifier = modifier
            .height(height)
            .clip(RoundedCornerShape(14.dp))
            .background(bg)
            .tap(enabled = enabled, onClick = onClick)
            .padding(horizontal = 18.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.Center,
    ) {
        if (icon != null) {
            UiIcon(icon, 20.dp, fg)
            Spacer(Modifier.width(9.dp))
        }
        AppText(text, color = fg, size = 16.sp, weight = FontWeight.SemiBold, letterSpacing = 0.1.sp)
    }
}

@Composable
fun SearchBox(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    modifier: Modifier = Modifier,
    focusId: String? = null,
    vm: ChatViewModel? = null,
) {
    val palette = LocalPalette.current
    Row(
        modifier = modifier
            .fillMaxWidth()
            .height(38.dp)
            .clip(RoundedCornerShape(10.dp))
            .background(palette.surface2)
            .padding(horizontal = 11.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(7.dp),
    ) {
        UiIcon("search", 17.dp, palette.text3)
        Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
            if (value.isEmpty()) {
                AppText(placeholder, color = palette.text3, size = 14.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
            }
            BasicTextField(
                value = value,
                onValueChange = onValueChange,
                modifier = Modifier
                    .fillMaxWidth()
                    .then(
                        if (focusId != null && vm != null) {
                            Modifier.onFocusChanged { vm.onInputFocus(focusId, it.isFocused) }
                        } else Modifier,
                    ),
                singleLine = true,
                textStyle = TextStyle(color = palette.text, fontSize = 14.sp),
                cursorBrush = SolidColor(palette.primary),
                keyboardOptions = KeyboardOptions(keyboardType = KeyboardType.Text, imeAction = ImeAction.Search),
            )
        }
    }
}

@Composable
fun Avatar(
    type: String,
    ref: String,
    size: Dp,
    state: ChatUiState,
    modifier: Modifier = Modifier,
    modelOverride: MemberView? = null,
) {
    val palette = LocalPalette.current
    if (type == "topic") {
        Box(
            modifier = modifier.size(size).clip(CircleShape).background(palette.primarySoft),
            contentAlignment = Alignment.Center,
        ) {
            UiIcon("hash", size * 0.5f, palette.primary, strokeWidth = 2f)
        }
        return
    }
    val group = type == "group"
    val model = when {
        group -> {
            val g = ChatHelpers.findGroup(state, ref)
            MemberView(
                key = "group:$ref",
                id = g?.id ?: ref,
                name = g?.name ?: "",
                avatar = g?.avatar ?: "",
            )
        }
        type == "self" -> MemberView(
            key = "self",
            name = "CodeBay",
            avatar = state.selfAvatar.ifEmpty { "portrait:14" },
        )
        else -> modelOverride ?: ChatHelpers.memberOf(state, ref)
    }
    val key = model.avatar
    val photo = AvatarLogic.photoBase64(key)
    if (photo != null) {
        val bitmap = remember(photo) { AppAssets.photoBitmap(photo) }
        if (bitmap != null) {
            AvatarBitmap(bitmap, size, modifier)
            return
        }
    }
    AvatarLogic.portraitOrdinal(key)?.let { ordinal ->
        val tile = remember(ordinal) { AppAssets.portraitTile(ordinal) }
        if (tile != null) {
            AvatarBitmap(tile, size, modifier)
            return
        }
    }
    if (!group) {
        val name = model.name.ifEmpty { model.handle.ifEmpty { "?" } }
        val agent = model.agent
        val colorHex = AvatarLogic.paletteColor(AvatarLogic.paletteIndex("$name|$agent"))
        val accent = Color(0xff000000L or colorHex)
        val iconFile = AvatarLogic.agentIconName(agent)
        val hasAsset = iconFile in setOf("claudecode", "codex", "deepseek", "omp", "opencode", "antigravity")
        Box(
            modifier = modifier
                .size(size)
                .clip(CircleShape)
                .background(accent.copy(alpha = 0.14f))
                .border(1.5.dp, accent.copy(alpha = 0.42f), CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            if (hasAsset) {
                AssetIcon("agents/$iconFile.svg", size * 0.56f, palette.text)
            } else {
                AppText(
                    text = name.codePoints().toArray().firstOrNull()?.let { String(Character.toChars(it)).uppercase() } ?: "?",
                    color = palette.text,
                    size = (size.value * 0.37f).sp,
                    weight = FontWeight.SemiBold,
                )
            }
        }
        return
    }
    val preset = AvatarLogic.groupPresetIndex(key)
    val textSpec = AvatarLogic.groupTextSpec(key)
    val hash = AvatarLogic.hash("${model.id}|${model.name}")
    val nameLength = model.name.trim().codePoints().count()
    val label = textSpec != null || (preset == null && (hash % 3u).toInt() == 1 && nameLength >= 2)
    val solid = textSpec?.solid ?: (preset != null && preset >= 8)
    val colorKey: Long = when {
        preset != null -> AvatarLogic.groupColors.getOrElse(preset) { 0x3370FFL }
        textSpec != null -> AvatarLogic.paletteColor(textSpec.colorKey)
        else -> AvatarLogic.paletteColor((hash % AvatarLogic.palette.size.toUInt()).toInt())
    }
    val accent = Color((0xff000000L or colorKey).toInt())
    val background = if (solid) accent else palette.surface
    val contentColor = if (solid) Color.White else accent
    Box(
        modifier = modifier
            .size(size)
            .clip(CircleShape)
            .background(background)
            .then(if (solid) Modifier else Modifier.border(2.dp, accent, CircleShape)),
        contentAlignment = Alignment.Center,
    ) {
        if (label) {
            val (first, second) = AvatarLogic.groupLabel(model.name)
            val fallbackFirst = first.ifEmpty { Loc.t("群", "Group") }
            val fontSize = when {
                size >= 58.dp -> 15.sp
                size >= 44.dp -> 12.sp
                size >= 32.dp -> 8.sp
                else -> 13.sp
            }
            Column(horizontalAlignment = Alignment.CenterHorizontally) {
                AppText(fallbackFirst, color = contentColor, size = fontSize, weight = FontWeight.Bold, lineHeight = fontSize)
                if (second.isNotEmpty()) {
                    AppText(second, color = contentColor, size = fontSize, weight = FontWeight.Bold, lineHeight = fontSize)
                }
            }
        } else {
            val iconName = AvatarLogic.groupIcons.getOrElse(preset ?: 0) { "feishu-group" }
            AssetIcon("uiicons/$iconName.svg", size * 0.56f, contentColor)
        }
    }
}

@Composable
private fun AvatarBitmap(bitmap: Bitmap, size: Dp, modifier: Modifier) {
    Image(
        painter = remember(bitmap) { BitmapPainter(bitmap.asImageBitmap()) },
        contentDescription = null,
        contentScale = ContentScale.Crop,
        modifier = modifier.size(size).clip(CircleShape),
    )
}

@Composable
fun VerifyBadge(verify: String, modifier: Modifier = Modifier) {
    val palette = LocalPalette.current
    val (text, bg, fg) = when (verify) {
        "pass" -> Triple("PASS", palette.greenSoft, palette.green)
        "fail" -> Triple("FAIL", palette.redSoft, palette.red)
        "run" -> Triple(Loc.t("验收中", "Verifying"), palette.primarySoft, palette.primary)
        else -> return
    }
    Box(
        modifier = modifier
            .height(18.dp)
            .clip(RoundedCornerShape(5.dp))
            .background(bg)
            .padding(horizontal = 6.dp),
        contentAlignment = Alignment.Center,
    ) {
        AppText(text, color = fg, size = 10.sp, weight = FontWeight.SemiBold, fontFamily = FontFamily.Monospace)
    }
}

@Composable
fun TagLabel(text: String, kind: String, modifier: Modifier = Modifier) {
    val palette = LocalPalette.current
    val (bg, fg) = when (kind) {
        "dm" -> palette.greenSoft to palette.green
        "topic" -> palette.primarySoft to palette.primary
        else -> palette.surface2 to palette.text3
    }
    Box(
        modifier = modifier
            .height(18.dp)
            .clip(RoundedCornerShape(5.dp))
            .background(bg)
            .padding(horizontal = 6.dp),
        contentAlignment = Alignment.Center,
    ) {
        AppText(
            text,
            color = fg,
            size = if (kind == "host") 10.sp else 10.5.sp,
            weight = if (kind == "host") FontWeight.Medium else FontWeight.SemiBold,
            fontFamily = if (kind == "host") FontFamily.Monospace else null,
        )
    }
}

@Composable
fun TypingDots(color: Color, modifier: Modifier = Modifier) {
    val transition = rememberInfiniteTransition(label = "typing")
    val phase by transition.animateFloat(
        initialValue = 0f,
        targetValue = 3f,
        animationSpec = infiniteRepeatable(
            animation = tween(1200, easing = LinearEasing),
            repeatMode = RepeatMode.Restart,
        ),
        label = "phase",
    )
    Row(modifier, horizontalArrangement = Arrangement.spacedBy(2.dp), verticalAlignment = Alignment.CenterVertically) {
        repeat(3) { index ->
            val distance = kotlin.math.abs(phase - index)
            val alpha = if (distance < 0.5f) 1f else 0.35f
            Box(Modifier.size(4.dp).clip(CircleShape).background(color.copy(alpha = alpha)))
        }
    }
}

// ---------- Markdown rendering ----------

private fun inlinePlain(nodes: List<MdInline>): String = buildString {
    fun append(nodes: List<MdInline>) {
        for (node in nodes) {
            when (node) {
                is MdInline.Text -> append(node.value)
                is MdInline.Bold -> append(node.children)
                is MdInline.Italic -> append(node.children)
                is MdInline.Link -> append(node.children)
                is MdInline.Code -> append(node.value)
                is MdInline.Br -> append('\n')
            }
        }
    }
    append(nodes)
}

@Composable
private fun InlineText(
    nodes: List<MdInline>,
    palette: Palette,
    ownBubble: Boolean,
    fontSize: TextUnit,
    color: Color,
    modifier: Modifier = Modifier,
) {
    val annotated = remember(nodes, palette, ownBubble, fontSize, color) {
        buildAnnotatedString {
            fun append(nodes: List<MdInline>) {
                for (node in nodes) {
                    when (node) {
                        is MdInline.Text -> {
                            if (node.mention) {
                                pushStyle(
                                    SpanStyle(
                                        color = if (ownBubble) Color.White else palette.mention,
                                        fontWeight = FontWeight.SemiBold,
                                        textDecoration = if (ownBubble) TextDecoration.Underline else null,
                                    ),
                                )
                                append(node.value)
                                pop()
                            } else {
                                append(node.value)
                            }
                        }
                        is MdInline.Bold -> {
                            pushStyle(SpanStyle(fontWeight = FontWeight.Bold))
                            append(node.children)
                            pop()
                        }
                        is MdInline.Italic -> {
                            pushStyle(SpanStyle(fontStyle = FontStyle.Italic))
                            append(node.children)
                            pop()
                        }
                        is MdInline.Code -> {
                            pushStyle(
                                SpanStyle(
                                    fontFamily = FontFamily.Monospace,
                                    fontSize = fontSize * 0.86f,
                                    background = if (ownBubble) Color.White.copy(alpha = 0.18f) else palette.surface2,
                                ),
                            )
                            append(node.value)
                            pop()
                        }
                        is MdInline.Link -> {
                            pushStyle(
                                SpanStyle(
                                    color = if (ownBubble) color else palette.primary,
                                    textDecoration = TextDecoration.Underline,
                                ),
                            )
                            append(node.children)
                            pop()
                        }
                        is MdInline.Br -> append('\n')
                    }
                }
            }
            append(nodes)
        }
    }
    Text(
        text = annotated,
        modifier = modifier,
        color = color,
        fontSize = fontSize,
        lineHeight = fontSize * 1.6f,
        softWrap = true,
    )
}

@Composable
private fun MarkdownBlocks(
    blocks: List<MdBlock>,
    palette: Palette,
    ownBubble: Boolean,
    baseSize: TextUnit,
    color: Color,
    modifier: Modifier = Modifier,
) {
    Column(modifier, verticalArrangement = Arrangement.spacedBy(6.dp)) {
        for (block in blocks) {
            when (block) {
                is MdBlock.Paragraph -> InlineText(block.inline, palette, ownBubble, baseSize, color)
                is MdBlock.Heading -> {
                    val scale = when (block.level) {
                        1 -> 1.3f
                        2 -> 1.17f
                        else -> 1.06f
                    }
                    InlineText(
                        block.inline,
                        palette,
                        ownBubble,
                        baseSize * scale,
                        color,
                        Modifier.fillMaxWidth(),
                    )
                }
                is MdBlock.ListBlock -> {
                    Column(verticalArrangement = Arrangement.spacedBy(3.dp)) {
                        block.items.forEachIndexed { index, item ->
                            Row(Modifier.fillMaxWidth()) {
                                AppText(
                                    if (block.ordered) "${block.start + index}." else "•",
                                    color = color,
                                    size = baseSize,
                                    modifier = Modifier.width(20.dp),
                                    lineHeight = baseSize * 1.6f,
                                )
                                MarkdownBlocks(
                                    item,
                                    palette,
                                    ownBubble,
                                    baseSize,
                                    color,
                                    Modifier.weight(1f),
                                )
                            }
                        }
                    }
                }
                is MdBlock.Quote -> {
                    Row(Modifier.fillMaxWidth()) {
                        Box(
                            Modifier
                                .width(3.dp)
                                .heightIn(min = 18.dp)
                                .background(color.copy(alpha = 0.45f)),
                        )
                        MarkdownBlocks(
                            block.blocks,
                            palette,
                            ownBubble,
                            baseSize,
                            color.copy(alpha = 0.86f),
                            Modifier.padding(start = 10.dp),
                        )
                    }
                }
                is MdBlock.CodeBlock -> {
                    val bg = if (ownBubble) Color.Black.copy(alpha = 0.16f) else palette.surface2
                    Box(
                        Modifier
                            .fillMaxWidth()
                            .clip(RoundedCornerShape(9.dp))
                            .background(bg)
                            .horizontalScroll(rememberScrollState())
                            .padding(horizontal = 12.dp, vertical = 10.dp),
                    ) {
                        AppText(
                            block.text,
                            color = color,
                            size = baseSize * 0.88f,
                            lineHeight = baseSize * 1.45f,
                            fontFamily = FontFamily.Monospace,
                            modifier = Modifier.widthIn(min = 0.dp),
                            maxLines = Int.MAX_VALUE,
                        )
                    }
                }
                is MdBlock.Table -> {
                    val columns = block.headers.size
                    val widths = List(columns) { col ->
                        var maxLen = inlinePlain(block.headers.getOrElse(col) { emptyList() }).length
                        for (row in block.rows) {
                            maxLen = maxOf(maxLen, inlinePlain(row.getOrElse(col) { emptyList() }).length)
                        }
                        (maxLen * 8 + 24).coerceIn(86, 220).dp
                    }
                    Column(
                        Modifier
                            .fillMaxWidth()
                            .horizontalScroll(rememberScrollState())
                            .border(1.dp, palette.line, RoundedCornerShape(4.dp)),
                    ) {
                        Row {
                            block.headers.forEachIndexed { col, cell ->
                                Box(
                                    Modifier
                                        .width(widths[col])
                                        .background(color.copy(alpha = 0.12f))
                                        .border(0.5.dp, palette.line)
                                        .padding(horizontal = 8.dp, vertical = 5.dp),
                                ) {
                                    InlineText(cell, palette, ownBubble, baseSize * 0.92f, color)
                                }
                            }
                        }
                        block.rows.forEach { row ->
                            Row {
                                row.forEachIndexed { col, cell ->
                                    Box(
                                        Modifier
                                            .width(widths[col])
                                            .border(0.5.dp, palette.line)
                                            .padding(horizontal = 8.dp, vertical = 5.dp),
                                    ) {
                                        InlineText(cell, palette, ownBubble, baseSize * 0.92f, color)
                                    }
                                }
                            }
                        }
                    }
                }
                MdBlock.Rule -> Box(
                    Modifier
                        .fillMaxWidth()
                        .padding(vertical = 4.dp)
                        .height(1.dp)
                        .background(color.copy(alpha = 0.24f)),
                )
            }
        }
    }
}

@Composable
fun MarkdownView(
    text: String,
    ownBubble: Boolean,
    modifier: Modifier = Modifier,
) {
    val palette = LocalPalette.current
    val blocks = remember(text) { Markdown.parse(text) }
    val color = if (ownBubble) palette.bubbleMeText else palette.text
    MarkdownBlocks(blocks, palette, ownBubble, 14.5.sp, color, modifier)
}

// ---------- Message list ----------

private sealed class DisplayItem {
    data class Time(val key: String, val text: String) : DisplayItem()
    data class Message(
        val message: MessageDto,
        val senderKey: String,
        val sender: MemberView,
        val thread: TopicView?,
    ) : DisplayItem()
}

@Composable
private fun ThinkingStatus(tools: Boolean) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier.padding(vertical = 2.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        TypingDots(palette.text3)
        AppText(
            if (tools) Loc.t("正在处理…", "Working…") else Loc.t("思考中…", "Thinking…"),
            color = palette.text3,
            size = 12.5.sp,
        )
    }
}

@Composable
private fun MessageItem(
    item: DisplayItem.Message,
    state: ChatUiState,
    vm: ChatViewModel,
    chatKey: String,
    mode: String,
    palette: Palette,
) {
    val message = item.message
    val mine = message.kind == "user"
    if (mine) {
        Column(
            modifier = Modifier.fillMaxWidth(),
            horizontalAlignment = Alignment.End,
            verticalArrangement = Arrangement.spacedBy(3.dp),
        ) {
            BoxWithConstraints(Modifier.fillMaxWidth(), contentAlignment = Alignment.CenterEnd) {
                val bubbleMax = maxWidth * 0.84f
                Column(
                    modifier = Modifier.widthIn(max = bubbleMax),
                    horizontalAlignment = Alignment.End,
                ) {
                    Box(
                        Modifier
                            .clip(RoundedCornerShape(14.dp, 4.dp, 14.dp, 14.dp))
                            .background(palette.bubbleMe)
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                    ) {
                        MarkdownView(message.text, ownBubble = true)
                    }
                    if (message.status == "failed") {
                        AppText(
                            Loc.t("发送失败", "Send failed"),
                            color = palette.red,
                            size = 11.5.sp,
                            modifier = Modifier.padding(top = 2.dp),
                        )
                    }
                }
            }
            if (item.thread != null) ThreadChip(item.thread, vm)
        }
        return
    }
    val hasText = message.text.trim().isNotEmpty()
    val tools = message.toolNames
    val toolKey = "$chatKey:${message.id}"
    val opened = state.openTools[toolKey] == true
    val status = when (message.status) {
        "running" -> if (hasText) {
            AppText(
                Loc.t("回复中…", "Replying…"),
                color = palette.text3,
                size = 11.5.sp,
            )
        } else null
        "failed" -> AppText(Loc.t("发送失败", "Send failed"), color = palette.red, size = 11.5.sp)
        "canceled" -> AppText(Loc.t("已取消", "Canceled"), color = palette.text3, size = 11.5.sp)
        else -> null
    }
    val showBubbleOrStatus = hasText || message.status == "running" || message.status == "failed" ||
        message.status == "canceled" || tools.isNotEmpty() || item.thread != null
    if (!showBubbleOrStatus) return
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val maxColumn = maxWidth * 0.86f
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.Top,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Avatar("dm", item.senderKey, 32.dp, state, modelOverride = item.sender)
            Column(
                modifier = Modifier.widthIn(max = maxColumn - 40.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                if (mode != "dm") {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                        AppText(item.sender.name, color = palette.text3, size = 11.5.sp)
                        if (item.sender.host.isNotEmpty()) {
                            Box(
                                Modifier
                                    .clip(RoundedCornerShape(4.dp))
                                    .background(palette.surface2)
                                    .padding(horizontal = 4.dp, vertical = 1.dp),
                            ) {
                                AppText(
                                    item.sender.host,
                                    color = palette.text3,
                                    size = 10.sp,
                                    fontFamily = FontFamily.Monospace,
                                )
                            }
                        }
                    }
                }
                if (tools.isNotEmpty()) {
                    val summary = "${Loc.t("工具调用", "Tools")} · ${tools.size}"
                    Box(
                        Modifier
                            .clip(RoundedCornerShape(7.dp))
                            .background(palette.surface)
                            .border(1.dp, palette.hairline, RoundedCornerShape(7.dp))
                            .testTag("tool-toggle")
                            .tap { vm.toggleTool(toolKey) }
                            .padding(horizontal = 8.dp, vertical = 3.dp),
                    ) {
                        AppText(
                            (if (opened) "▾ " else "▸ ") + summary,
                            color = if (opened) palette.primary else palette.text3,
                            size = 11.sp,
                            fontFamily = FontFamily.Monospace,
                        )
                    }
                    if (opened) {
                        Box(
                            Modifier
                                .clip(RoundedCornerShape(9.dp))
                                .background(palette.surface)
                                .border(1.dp, palette.hairline, RoundedCornerShape(9.dp))
                                .testTag("tool-box")
                                .padding(horizontal = 9.dp, vertical = 7.dp),
                        ) {
                            AppText(
                                tools.joinToString("\n"),
                                color = palette.text2,
                                size = 11.sp,
                                lineHeight = 17.sp,
                                fontFamily = FontFamily.Monospace,
                            )
                        }
                    }
                }
                if (hasText) {
                    Box(
                        Modifier
                            .clip(RoundedCornerShape(4.dp, 14.dp, 14.dp, 14.dp))
                            .background(palette.bubbleOther)
                            .padding(horizontal = 12.dp, vertical = 9.dp),
                    ) {
                        MarkdownView(message.text, ownBubble = false)
                    }
                }
                if (message.status == "running") {
                    if (hasText) {
                        Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                            TypingDots(palette.text3)
                            AppText(Loc.t("回复中…", "Replying…"), color = palette.text3, size = 11.5.sp)
                        }
                    } else {
                        ThinkingStatus(tools.isNotEmpty())
                    }
                } else if (status != null) {
                    status
                }
                if (mode != "dm" && item.thread != null) ThreadChip(item.thread, vm)
            }
        }
    }
}

@Composable
private fun ThreadChip(thread: TopicView, vm: ChatViewModel) {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier
            .clip(RoundedCornerShape(8.dp))
            .background(palette.primarySoft)
            .tap { vm.openTopicChat(thread.id) }
            .padding(horizontal = 9.dp, vertical = 4.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        AppText("↳ ${thread.title}", color = palette.primary, size = 11.5.sp, weight = FontWeight.SemiBold)
        AppText(
            Loc.t("进入话题", "Open topic") + " ›",
            color = palette.text2,
            size = 11.sp,
        )
    }
}

@Composable
fun MessageArea(
    state: ChatUiState,
    vm: ChatViewModel,
    route: Route,
    chatKey: String,
    mode: String,
    modifier: Modifier = Modifier,
) {
    val palette = LocalPalette.current
    val page = state.pages[chatKey]
    val messages = page?.list ?: emptyList()
    val items = remember(messages, state.members, state.topics, route.groupId, chatKey, state.pages[chatKey]?.busy) {
        buildDisplayItems(state, route, chatKey, messages)
    }
    if (messages.isEmpty()) {
        if (state.variant == Variant.Offline) {
            Box(modifier.fillMaxSize().background(palette.chatBg))
        } else {
            ChatEmpty(mode, modifier)
        }
        return
    }
    key(chatKey) {
        val listState = remember(chatKey) { LazyListState() }
        val newestId = messages.lastOrNull()?.id
        LaunchedEffect(newestId) {
            if (newestId != null && listState.firstVisibleItemIndex <= 1) {
                listState.animateScrollToItem(0)
            }
        }
        LazyColumn(
            state = listState,
            reverseLayout = true,
            modifier = modifier.fillMaxSize().background(palette.chatBg),
            contentPadding = PaddingValues(horizontal = 12.dp, vertical = 12.dp),
            verticalArrangement = Arrangement.spacedBy(13.dp),
        ) {
            items(items.asReversed(), key = { item ->
                when (item) {
                    is DisplayItem.Time -> item.key
                    is DisplayItem.Message -> "m-${item.message.id}"
                }
            }) { item ->
                when (item) {
                    is DisplayItem.Time -> Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                        AppText(item.text, color = palette.text3, size = 11.sp)
                    }
                    is DisplayItem.Message -> MessageItem(item, state, vm, chatKey, mode, palette)
                }
            }
            item(key = "older") {
                if (page?.hasMore == true) {
                    Box(Modifier.fillMaxWidth(), contentAlignment = Alignment.Center) {
                        Box(
                            Modifier
                                .clip(RoundedCornerShape(999.dp))
                                .testTag("load-older")
                                .tap { vm.loadMessages(older = true) }
                                .padding(horizontal = 12.dp, vertical = 8.dp),
                        ) {
                            AppText(Loc.t("加载更早消息", "Load earlier messages"), color = palette.primary, size = 13.sp)
                        }
                    }
                }
            }
        }
    }
}

private fun buildDisplayItems(
    state: ChatUiState,
    route: Route,
    chatKey: String,
    messages: List<MessageDto>,
): List<DisplayItem> {
    val out = mutableListOf<DisplayItem>()
    var last = 0L
    for (message in messages) {
        if (message.createdAt - last > 300_000L) {
            out.add(DisplayItem.Time("t-${message.id}", ChatHelpers.stamp(message.createdAt)))
        }
        last = message.createdAt
        if (message.kind == "system") {
            out.add(DisplayItem.Time("s-${message.id}", message.text))
            continue
        }
        val member = state.members[ChatKeys.identity(route.groupId, message.senderId)]
            ?: state.members.values.firstOrNull {
                it.group == route.groupId && (it.name == message.sender || it.handle == message.sender)
            }
        val senderKey = member?.key ?: ChatKeys.identity(message.sender, message.senderRemote)
        val sender = state.members[senderKey] ?: member ?: MemberView(
            key = senderKey,
            name = message.sender,
            host = message.senderRemote,
            color = "c1",
        )
        val thread = if (chatKey.startsWith("group:")) {
            state.topics[route.groupId]?.firstOrNull { it.parent == message.id }
        } else null
        out.add(DisplayItem.Message(message, senderKey, sender, thread))
    }
    return out
}

@Composable
fun ChatEmpty(mode: String, modifier: Modifier = Modifier) {
    val palette = LocalPalette.current
    Column(
        modifier = modifier.fillMaxSize().background(palette.chatBg).padding(horizontal = 34.dp, vertical = 30.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.Center,
    ) {
        Box(
            Modifier
                .size(60.dp)
                .clip(CircleShape)
                .background(palette.surface)
                .border(1.dp, palette.hairline, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            UiIcon("message", 25.dp, palette.text3, strokeWidth = 1.6f)
        }
        AppText(
            Loc.t("还没有消息", "No messages yet"),
            color = palette.text2,
            size = 15.sp,
            weight = FontWeight.SemiBold,
            modifier = Modifier.padding(top = 14.dp),
        )
        AppText(
            if (mode == "dm") Loc.t("发一条消息，开始和对方的私聊。", "Send a message to start chatting.")
            else Loc.t("发一条消息，开始这个话题。", "Send the first message in this topic."),
            color = palette.text3,
            size = 12.5.sp,
            lineHeight = 19.sp,
            textAlign = TextAlign.Center,
            modifier = Modifier.padding(top = 4.dp),
        )
    }
}

// ---------- Composer ----------

@Composable
fun Composer(
    state: ChatUiState,
    vm: ChatViewModel,
    chatKey: String,
    mode: String,
    group: GroupDto?,
    modifier: Modifier = Modifier,
) {
    val palette = LocalPalette.current
    Column(
        modifier = modifier
            .fillMaxWidth()
            .background(palette.composerBg)
            .drawBehind {
                drawLine(palette.hairline, Offset(0f, 0f), Offset(size.width, 0f), 1.dp.toPx())
            }
            .padding(start = 10.dp, end = 10.dp, top = 7.dp, bottom = 10.dp),
    ) {
        if (state.variant == Variant.Unauthorized) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(19.dp))
                    .background(palette.surface2)
                    .padding(start = 13.dp, end = 10.dp, top = 9.dp, bottom = 9.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                AppText(
                    Loc.t("重新配对后可继续发送消息", "Pair again to send messages"),
                    color = palette.text3,
                    size = 13.sp,
                    modifier = Modifier.weight(1f),
                )
                Box(
                    Modifier.size(30.dp).clip(CircleShape).background(palette.surface2),
                    contentAlignment = Alignment.Center,
                ) {
                    UiIcon("arrow-up", 17.dp, palette.text3)
                }
            }
            return@Column
        }
        if (mode != "dm" && group != null) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(start = 2.dp, end = 2.dp, bottom = 7.dp),
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                group.memberKeys.forEach { key ->
                    val member = ChatHelpers.memberOf(state, key)
                    Box(
                        Modifier
                            .height(26.dp)
                            .clip(RoundedCornerShape(13.dp))
                            .background(palette.surface2)
                            .testTag("mention-${member.handle}")
                            .tap { vm.insertMention(member.handle) }
                            .padding(horizontal = 10.dp),
                        contentAlignment = Alignment.Center,
                    ) {
                        AppText("@${member.handle}", color = palette.text2, size = 11.5.sp, weight = FontWeight.Medium)
                    }
                }
            }
        }
        if (state.failedKey == chatKey) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 2.dp, end = 2.dp, bottom = 7.dp)
                    .clip(RoundedCornerShape(11.dp))
                    .background(palette.redSoft)
                    .padding(horizontal = 10.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                UiIcon("alert", 14.dp, palette.red)
                AppText(Loc.t("发送失败，草稿已保留", "Send failed. Draft saved."), color = palette.red, size = 12.sp)
            }
        }
        val draft = state.drafts[chatKey] ?: ""
        val hasDraft = draft.trim().isNotEmpty() && !state.sending.contains(chatKey)
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.Bottom,
            horizontalArrangement = Arrangement.spacedBy(7.dp),
        ) {
            Box(
                Modifier
                    .size(34.dp)
                    .clip(CircleShape)
                    .background(palette.surface2)
                    .tap { vm.openComposerSheet() },
                contentAlignment = Alignment.Center,
            ) {
                UiIcon("plus", 20.dp, palette.text2)
            }
            Row(
                modifier = Modifier
                    .weight(1f)
                    .heightIn(min = 36.dp)
                    .clip(RoundedCornerShape(19.dp))
                    .background(palette.surface2)
                    .padding(start = 13.dp, end = 4.dp, top = 3.dp, bottom = 3.dp),
                verticalAlignment = Alignment.Bottom,
            ) {
                BasicTextField(
                    value = draft,
                    onValueChange = { vm.setDraft(chatKey, it) },
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(max = 96.dp)
                        .testTag("composer-input")
                        .onFocusChanged { vm.onInputFocus("composer:$chatKey", it.isFocused) },
                    textStyle = TextStyle(
                        color = palette.text,
                        fontSize = 14.5.sp,
                        lineHeight = 21.sp,
                    ),
                    cursorBrush = SolidColor(palette.primary),
                    maxLines = 5,
                    keyboardOptions = KeyboardOptions(
                        keyboardType = KeyboardType.Text,
                        imeAction = ImeAction.Send,
                    ),
                    keyboardActions = KeyboardActions(onSend = { vm.sendMessage() }),
                    decorationBox = { inner ->
                        Box(contentAlignment = Alignment.CenterStart) {
                            if (draft.isEmpty()) {
                                AppText(
                                    Loc.t("发消息…", "Message…"),
                                    color = palette.text3,
                                    size = 14.5.sp,
                                    maxLines = 1,
                                )
                            }
                            inner()
                        }
                    },
                )
                Box(
                    Modifier
                        .padding(1.dp)
                        .size(30.dp)
                        .clip(CircleShape)
                        .background(if (hasDraft) palette.primary else palette.surface2)
                        .testTag("send-btn")
                        .tap(enabled = hasDraft) { vm.sendMessage() },
                    contentAlignment = Alignment.Center,
                ) {
                    UiIcon("arrow-up", 17.dp, if (hasDraft) Color.White else palette.text3)
                }
            }
        }
    }
}

// ---------- Navigation & common chrome ----------

@Composable
fun TabBar(active: String, state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val total = ChatHelpers.unreadTotal(state)
    val tabs = listOf(
        Triple("messages", "message", Loc.t("消息", "Chats")),
        Triple("contacts", "contacts", Loc.t("通讯录", "Contacts")),
        Triple("me", "user", Loc.t("我的", "Me")),
    )
    Column(Modifier.fillMaxWidth().background(palette.bg)) {
        HLine()
        Row(
            modifier = Modifier.fillMaxWidth().height(64.dp).padding(start = 10.dp, end = 10.dp, top = 6.dp, bottom = 6.dp),
        ) {
            tabs.forEach { (key, icon, label) ->
                val selected = active == key
                Column(
                    modifier = Modifier
                        .weight(1f)
                        .testTag("tab-$key")
                        .tap {
                            when (key) {
                                "messages" -> vm.openHome()
                                "contacts" -> vm.openContacts()
                                else -> vm.openMe()
                            }
                        },
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.Center,
                ) {
                    Box(contentAlignment = Alignment.TopEnd) {
                        UiIcon(
                            icon,
                            24.dp,
                            if (selected) palette.primary else palette.text3,
                            strokeWidth = if (selected) 2.1f else 1.8f,
                        )
                        if (key == "messages" && total > 0) {
                            Box(
                                Modifier
                                    .padding(top = 0.dp, end = 14.dp)
                                    .height(16.dp)
                                    .widthIn(min = 16.dp)
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(palette.red)
                                    .padding(horizontal = 4.dp),
                                contentAlignment = Alignment.Center,
                            ) {
                                AppText("$total", color = Color.White, size = 10.sp, weight = FontWeight.SemiBold)
                            }
                        }
                    }
                    AppText(
                        label,
                        color = if (selected) palette.primary else palette.text3,
                        size = 10.5.sp,
                        weight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
                        modifier = Modifier.padding(top = 2.dp),
                    )
                }
            }
        }
    }
}

@Composable
fun NavBar(
    title: String,
    subtitle: String,
    onBack: () -> Unit,
    onMenu: () -> Unit,
    modifier: Modifier = Modifier,
    backIcon: String = "chevron-left",
    backLabel: String = Loc.t("返回消息", "Back to chats"),
) {
    val palette = LocalPalette.current
    Row(
        modifier = modifier
            .fillMaxWidth()
            .height(50.dp)
            .background(palette.bg)
            .padding(horizontal = 10.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        RoundIconButton(backIcon, onBack, size = 36.dp, iconSize = 21.dp)
        Column(
            modifier = Modifier.weight(1f),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.Center,
        ) {
            AppText(
                title,
                color = palette.text,
                size = 16.sp,
                weight = FontWeight.SemiBold,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (subtitle.isNotEmpty()) {
                AppText(
                    subtitle,
                    color = palette.text3,
                    size = 11.sp,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
        RoundIconButton("ellipsis", onMenu, size = 36.dp, iconSize = 19.dp)
    }
}

@Composable
fun SegTabs(tab: String, topicCount: Int, onSelect: (String) -> Unit) {
    val palette = LocalPalette.current
    Column(Modifier.fillMaxWidth().background(palette.bg)) {
        Row(
            modifier = Modifier.fillMaxWidth().height(40.dp),
            horizontalArrangement = Arrangement.Center,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            listOf(
                "messages" to Loc.t("消息", "Chats"),
                "topics" to Loc.t("话题", "Topic"),
            ).forEach { (key, label) ->
                val active = tab == key
                Column(
                    modifier = Modifier.height(40.dp).tap { onSelect(key) }.padding(horizontal = 10.dp),
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.Center,
                ) {
                    Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                        AppText(
                            label,
                            color = if (active) palette.text else palette.text3,
                            size = 14.sp,
                            weight = if (active) FontWeight.SemiBold else FontWeight.Medium,
                        )
                        if (key == "topics" && topicCount > 0) {
                            Box(
                                Modifier
                                    .clip(RoundedCornerShape(8.dp))
                                    .background(palette.primarySoft)
                                    .padding(horizontal = 6.dp, vertical = 1.dp),
                            ) {
                                AppText("$topicCount", color = palette.primary, size = 11.sp, weight = FontWeight.SemiBold)
                            }
                        }
                    }
                    Box(
                        Modifier
                            .padding(top = 4.dp)
                            .width(22.dp)
                            .height(2.5.dp)
                            .clip(RoundedCornerShape(2.dp))
                            .background(if (active) palette.primary else Color.Transparent),
                    )
                }
            }
        }
        HLine()
    }
}

@Composable
fun ThemePicker(mode: ThemeMode, onSelect: (ThemeMode) -> Unit) {
    val palette = LocalPalette.current
    val options = listOf(
        Triple(ThemeMode.System, Loc.t("跟随系统", "System"), "system"),
        Triple(ThemeMode.Light, Loc.t("浅色", "Light"), "sun"),
        Triple(ThemeMode.Dark, Loc.t("深色", "Dark"), "moon"),
    )
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp)
            .clip(RoundedCornerShape(15.dp))
            .background(palette.surface2)
            .border(1.dp, palette.hairline, RoundedCornerShape(15.dp))
            .padding(4.dp),
        horizontalArrangement = Arrangement.spacedBy(4.dp),
    ) {
        options.forEach { (option, label, icon) ->
            val active = mode == option
            Row(
                    modifier = Modifier
                        .weight(1f)
                        .height(42.dp)
                        .testTag("theme-${option.key}")
                        .clip(RoundedCornerShape(11.dp))
                    .background(
                        when {
                            !active -> Color.Transparent
                            palette.dark -> palette.primarySoft
                            else -> palette.surface
                        },
                    )
                    .tap { onSelect(option) }
                    .padding(horizontal = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.Center,
            ) {
                UiIcon(icon, 17.dp, if (active) palette.primary else palette.text2)
                Spacer(Modifier.width(6.dp))
                AppText(
                    label,
                    color = if (active) palette.primary else palette.text2,
                    size = 13.sp,
                    weight = if (active) FontWeight.SemiBold else FontWeight.Normal,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}

@Composable
fun SectionLabel(left: String, right: String = "") {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier.fillMaxWidth().padding(start = 18.dp, end = 18.dp, top = 18.dp, bottom = 8.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        AppText(left, color = palette.text3, size = 12.sp, weight = FontWeight.SemiBold)
        if (right.isNotEmpty()) {
            AppText(right, color = palette.text3, size = 12.sp)
        }
    }
}

@Composable
fun ListCard(content: @Composable () -> Unit) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 12.dp)
            .clip(RoundedCornerShape(14.dp))
            .background(palette.surface)
            .border(1.dp, palette.hairline, RoundedCornerShape(14.dp)),
    ) {
        content()
    }
}

@Composable
fun ChatBanner(variant: Variant, pageError: Int, onRetry: () -> Unit, onPairAgain: () -> Unit) {
    val palette = LocalPalette.current
    when (variant) {
        Variant.Offline -> Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 12.dp, end = 12.dp, top = 8.dp)
                .clip(RoundedCornerShape(11.dp))
                .background(palette.warningSoft)
                .padding(horizontal = 10.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(7.dp),
        ) {
            Box(Modifier.size(7.dp).clip(CircleShape).background(palette.warning))
            AppText(
                if (pageError > 0) {
                    Loc.t("消息加载失败，正在重试", "Retrying messages") + " ($pageError)"
                } else {
                    Loc.t("连接中断，正在重连…", "Disconnected. Reconnecting…")
                },
                color = palette.warning,
                size = 12.sp,
                modifier = Modifier.weight(1f),
            )
            Box(
                Modifier
                    .height(26.dp)
                    .clip(RoundedCornerShape(13.dp))
                    .background(palette.primary)
                    .tap { onRetry() }
                    .padding(horizontal = 10.dp),
                contentAlignment = Alignment.Center,
            ) {
                AppText(Loc.t("重试", "Retry"), color = Color.White, size = 11.5.sp, weight = FontWeight.SemiBold)
            }
        }
        Variant.Unauthorized -> Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 12.dp, end = 12.dp, top = 8.dp)
                .clip(RoundedCornerShape(11.dp))
                .background(palette.redSoft)
                .padding(horizontal = 10.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(7.dp),
        ) {
            UiIcon("alert", 14.dp, palette.red)
            AppText(
                Loc.t("会话已失效，需要重新扫码配对", "Session expired. Pair again."),
                color = palette.red,
                size = 12.sp,
                modifier = Modifier.weight(1f),
            )
            Box(
                Modifier
                    .height(26.dp)
                    .clip(RoundedCornerShape(13.dp))
                    .background(palette.primary)
                    .tap { onPairAgain() }
                    .padding(horizontal = 10.dp),
                contentAlignment = Alignment.Center,
            ) {
                AppText(Loc.t("重新配对", "Pair again"), color = Color.White, size = 11.5.sp, weight = FontWeight.SemiBold)
            }
        }
        Variant.Normal -> Unit
    }
}

@Composable
fun EmptyListCard(title: String, subtitle: String) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 18.dp, vertical = 22.dp)
            .clip(RoundedCornerShape(14.dp))
            .background(palette.surface)
            .border(1.dp, palette.hairline, RoundedCornerShape(14.dp))
            .padding(horizontal = 16.dp, vertical = 30.dp),
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        AppText(title, color = palette.text2, size = 14.5.sp, weight = FontWeight.SemiBold)
        AppText(
            subtitle,
            color = palette.text3,
            size = 13.5.sp,
            lineHeight = 21.sp,
            textAlign = TextAlign.Center,
            modifier = Modifier.padding(top = 4.dp),
        )
    }
}

@Composable
fun ToastHost(state: ChatUiState, vm: ChatViewModel) {
    val toast = state.toast ?: return
    LaunchedEffect(toast.id) {
        delay(1900)
        vm.clearToast(toast.id)
    }
    Box(
        modifier = Modifier.fillMaxSize().padding(bottom = 30.dp),
        contentAlignment = Alignment.BottomCenter,
    ) {
        Box(
            modifier = Modifier
                .clip(RoundedCornerShape(999.dp))
                .background(Color(0xFF1F2329))
                .padding(horizontal = 16.dp, vertical = 10.dp),
        ) {
            AppText(toast.text, color = Color.White, size = 13.sp, maxLines = 1, overflow = TextOverflow.Ellipsis)
        }
    }
}
