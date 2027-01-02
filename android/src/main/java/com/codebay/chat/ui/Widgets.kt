package com.codebay.chat.ui

import android.graphics.Bitmap
import android.content.Context
import android.content.Intent
import android.net.Uri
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
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Column
import androidx.compose.ui.draw.dropShadow
import androidx.compose.ui.graphics.shadow.Shadow
import androidx.compose.ui.unit.DpOffset
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.defaultMinSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.LazyListState
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.lazy.rememberLazyListState
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.material3.Text
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.compose.runtime.Composable
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.key
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.draw.clip
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.PathEffect
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.painter.BitmapPainter
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.layout.Layout
import androidx.compose.ui.layout.layout
import androidx.compose.ui.platform.LocalConfiguration
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.text.AnnotatedString
import androidx.compose.ui.text.LinkAnnotation
import androidx.compose.ui.text.PlatformTextStyle
import androidx.compose.ui.text.SpanStyle
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.TextLinkStyles
import androidx.compose.ui.text.buildAnnotatedString
import androidx.compose.ui.text.font.FontFamily
import androidx.compose.ui.text.font.FontStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.input.OffsetMapping
import androidx.compose.ui.text.input.TransformedText
import androidx.compose.ui.text.input.VisualTransformation
import androidx.compose.ui.text.input.KeyboardType
import androidx.compose.ui.text.withLink
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextDecoration
import androidx.compose.ui.text.style.LineHeightStyle
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.TextUnit
import androidx.compose.ui.unit.constrainWidth
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.window.Dialog
import com.codebay.chat.core.AvatarLogic
import com.codebay.chat.core.ChatFormat
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatKeys
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Conversation
import com.codebay.chat.core.DraftImage
import com.codebay.chat.core.GroupDto
import com.codebay.chat.core.HomeFilter
import com.codebay.chat.core.LinkParser
import com.codebay.chat.core.LinkTarget
import com.codebay.chat.core.Loc
import com.codebay.chat.core.MdBlock
import com.codebay.chat.core.MdInline
import com.codebay.chat.core.Markdown
import com.codebay.chat.core.MentionLogic
import com.codebay.chat.core.MemberView
import com.codebay.chat.core.MessageDto
import com.codebay.chat.core.TurnPresentation
import com.codebay.chat.core.ToolWindows
import com.codebay.chat.core.Overlay
import com.codebay.chat.core.PageState
import com.codebay.chat.core.Route
import com.codebay.chat.core.QuoteTarget
import com.codebay.chat.core.Screen
import com.codebay.chat.core.ThemeMode
import com.codebay.chat.core.TopicView
import com.codebay.chat.core.ToolDto
import com.codebay.chat.core.Variant
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch

internal fun openExternalUrl(context: Context, raw: String): Boolean {
    val target = raw.trim()
    val lower = target.lowercase()
    val allowed = lower.startsWith("http://") || lower.startsWith("https://") || lower.startsWith("mailto:")
    if (!allowed) return false
    return runCatching {
        context.startActivity(
            Intent(Intent.ACTION_VIEW, Uri.parse(target)).addFlags(Intent.FLAG_ACTIVITY_NEW_TASK),
        )
        true
    }.getOrDefault(false)
}

@Composable
fun Modifier.tap(enabled: Boolean = true, onClick: () -> Unit): Modifier {
    val interaction = remember { MutableInteractionSource() }
    val pressed = interaction.collectIsPressedAsState()
    return this.graphicsLayer {
        alpha = if (pressed.value) 0.62f else 1f
    }.clickable(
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
    letterSpacing: TextUnit = 0.sp,
) {
    Text(
        text = text,
        modifier = modifier,
        color = color,
        fontSize = size,
        fontWeight = weight,
        lineHeight = if (lineHeight == TextUnit.Unspecified) (size.value * 1.28f).sp else lineHeight,
        maxLines = maxLines,
        overflow = overflow,
        textAlign = textAlign,
        fontFamily = fontFamily,
        letterSpacing = letterSpacing,
    )
}

@Composable
fun UnreadBadge(
    count: Int,
    size: Dp,
    fontSize: TextUnit,
    background: Color,
    contentColor: Color,
    fontWeight: FontWeight = FontWeight.SemiBold,
    modifier: Modifier = Modifier,
) {
    val label = ChatHelpers.unreadBadgeText(count)
    val horizontalPadding = if (label.length > 1) 5.dp else 0.dp
    val textStyle = TextStyle(
        fontSize = fontSize,
        lineHeight = fontSize,
        fontWeight = fontWeight,
        color = contentColor,
        platformStyle = PlatformTextStyle(includeFontPadding = false),
        lineHeightStyle = LineHeightStyle(
            alignment = LineHeightStyle.Alignment.Center,
            trim = LineHeightStyle.Trim.Both,
        ),
    )
    Box(
        modifier = modifier
            .defaultMinSize(minWidth = size, minHeight = size)
            .clip(CircleShape)
            .background(background)
            .layout { measurable, constraints ->
                val placeable = measurable.measure(constraints)
                val w = constraints.constrainWidth(maxOf(placeable.width, placeable.height))
                layout(w, placeable.height) {
                    placeable.place((w - placeable.width) / 2, 0)
                }
            }
            .padding(horizontal = horizontalPadding),
        contentAlignment = Alignment.Center,
    ) {
        Text(
            text = label,
            style = textStyle,
            maxLines = 1,
            softWrap = false,
        )
    }
}

@Composable
fun HLine(color: Color = LocalPalette.current.hairline, modifier: Modifier = Modifier) {
    Box(modifier.fillMaxWidth().height(with(LocalDensity.current) { 1.toDp() }).background(color))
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
    height: Dp = 46.dp,
) {
    val palette = LocalPalette.current
    val bg = if (enabled) palette.primary else palette.surface2
    val fg = if (enabled) palette.onPrimary else palette.text3
    Row(
        modifier = modifier
            .height(height)
            .clip(CircleShape)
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
            .height(44.dp)
            .clip(CircleShape)
            .background(palette.surface).border(1.dp, palette.line, CircleShape)
            .padding(horizontal = 14.dp),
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
    runtimeRoute: Route? = null,
) {
    val model = when (type) {
        "group", "self", "topic" -> null
        else -> modelOverride ?: ChatHelpers.memberOf(state, ref)
    }
    Box(modifier = modifier.size(size), contentAlignment = Alignment.TopEnd) {
        AvatarCore(type, ref, size, state, Modifier, modelOverride)
        if (model != null) RuntimeAvatarBadge(state, model, size, runtimeRoute)
    }
}

@Composable
private fun AvatarCore(
    type: String,
    ref: String,
    size: Dp,
    state: ChatUiState,
    modifier: Modifier = Modifier,
    modelOverride: MemberView? = null,
) {
    val palette = LocalPalette.current
    if (type == "topic") {
        val topic = ChatHelpers.topicOf(state, ref)
        val style = ChatFormat.topicKind(topic?.kind ?: "", topic?.title ?: "")
        val (ink, ground) = when (style.icon) {
            "bug" -> palette.red to palette.redSoft
            "search" -> palette.warning to palette.warningSoft
            "sparkles" -> if (palette.dark) Color(0xff94baff) to Color(0xff233249) else Color(0xff235da7) to Color(0xffe3edfb)
            "clock" -> palette.green to palette.greenSoft
            else -> palette.text2 to palette.surface2
        }
        Box(
            modifier.size(size).clip(RoundedCornerShape(32)).background(ground)
                .testTag("topic-avatar-${style.icon}"),
            contentAlignment = Alignment.Center,
        ) {
            UiIcon("topic-${style.icon}", size * 0.57f, ink, strokeWidth = 1.8f)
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
            avatar = state.selfAvatar,
        )
        else -> modelOverride ?: ChatHelpers.memberOf(state, ref)
    }
    val key = model.avatar.ifBlank { if (type == "self") "portrait:14" else "" }
    val photo = AvatarLogic.photoBase64(key)
    if (photo != null) {
        val bitmap = remember(photo) { AppAssets.photoBitmap(photo) }
        if (bitmap != null) {
            AvatarBitmap(bitmap, size, modifier.testTag("avatar-photo"))
            return
        }
    }
    AvatarLogic.portraitOrdinal(key)?.let { ordinal ->
        val tile = remember(ordinal) { AppAssets.portraitTile(ordinal) }
        if (tile != null) {
            AvatarBitmap(tile, size, modifier.testTag("avatar-portrait-${ordinal + 1}"))
            return
        }
    }
    if (!group) {
        val name = model.name.trim().ifEmpty { model.handle.trim() }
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
                .border(1.5.dp, accent.copy(alpha = 0.42f), CircleShape)
                .testTag(if (hasAsset) "avatar-agent-$iconFile" else "avatar-initial"),
            contentAlignment = Alignment.Center,
        ) {
            if (hasAsset) {
                EngineIcon(agent, size * 0.56f, palette.text)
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
    val ground = if (palette.dark) palette.surface else Color.White
    val background = if (solid) accent else if (label) androidx.compose.ui.graphics.lerp(ground, accent, 0.12f) else ground
    val contentColor = if (solid) Color.White else accent
    Box(
        modifier = modifier
            .size(size)
            .clip(CircleShape)
            .background(background)
            .then(if (solid) Modifier else Modifier.border((size * 0.045f).coerceIn(1.dp, 2.dp), accent, CircleShape))
            .testTag(if (label) "avatar-group-label" else "avatar-group-icon"),
        contentAlignment = Alignment.Center,
    ) {
        if (label) {
            val (first, second) = AvatarLogic.groupLabel(model.name)
            val fallbackFirst = first.ifEmpty { Loc.t("群", "Group") }
            val fontSize = (size.value * 0.26f).sp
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
    mentionMembers: List<MemberView> = emptyList(),
    modifier: Modifier = Modifier,
    onTargetClick: ((LinkTarget) -> Unit)? = null,
) {
    val mentionKey = mentionMembers.joinToString("|") { "${it.key}:${it.name}:${it.handle}" }
    val enabledKey = mentionMembers.filter { it.enabled }.joinToString("|") { it.key }
    val clickState = rememberUpdatedState(onTargetClick)
    val clickable = onTargetClick != null
    val annotated = remember(nodes, palette, ownBubble, fontSize, color, mentionKey, enabledKey, clickable) {
        buildAnnotatedString {
            val primaryColor = if (ownBubble) color else palette.primary
            val linkStyle = SpanStyle(color = primaryColor, textDecoration = TextDecoration.Underline)
            val mentionStyle = SpanStyle(
                color = color,
                fontWeight = FontWeight.SemiBold,
                textDecoration = if (ownBubble) TextDecoration.Underline else null,
            )
            fun appendLinked(target: LinkTarget, style: SpanStyle, onAppend: () -> Unit) {
                if (clickable) {
                    withLink(
                        LinkAnnotation.Clickable(
                            tag = "cb:" + LinkParser.describe(target),
                            styles = TextLinkStyles(style = style),
                            linkInteractionListener = { clickState.value?.invoke(target) },
                        ),
                    ) {
                        pushStyle(style)
                        onAppend()
                        pop()
                    }
                } else {
                    pushStyle(style)
                    onAppend()
                    pop()
                }
            }
            fun appendPlain(value: String, fallbackMention: Boolean, inLink: Boolean) {
                if (inLink) {
                    append(value)
                    return
                }
                if (fallbackMention && mentionMembers.isEmpty()) {
                    pushStyle(mentionStyle)
                    append(value)
                    pop()
                    return
                }
                val urls = LinkParser.urlMatches(value)
                val refs = LinkParser.messageRefs(value)
                if (urls.isEmpty() && refs.isEmpty()) {
                    append(value)
                    return
                }
                val spans = ArrayList<Pair<IntRange, LinkTarget>>()
                for ((range, url) in urls) spans.add(range to LinkTarget.Url(url))
                for ((range, id) in refs) spans.add(range to LinkTarget.MessageRef(id))
                spans.sortBy { it.first.first }
                var position = 0
                for ((range, target) in spans) {
                    if (range.first < position) continue
                    if (range.first > position) append(value.substring(position, range.first))
                    val label = value.substring(range.first, range.last + 1)
                    appendLinked(target, linkStyle) { append(label) }
                    position = range.last + 1
                }
                if (position < value.length) append(value.substring(position))
            }
            fun appendMentionStyled(value: String, fallbackMention: Boolean, inLink: Boolean) {
                if (inLink) {
                    append(value)
                    return
                }
                val ranges = if (mentionMembers.isNotEmpty()) MentionLogic.ranges(value, mentionMembers) else emptyList()
                if (ranges.isNotEmpty()) {
                    var position = 0
                    for (range in ranges) {
                        if (range.start > position) appendPlain(value.substring(position, range.start), false, false)
                        val label = value.substring(range.start, range.end)
                        val member = mentionMembers.firstOrNull { it.key == range.memberKey }
                        if (member != null && member.enabled) {
                            val handle = member.handle.ifBlank { member.name.trim().trimStart('@') }
                            appendLinked(LinkTarget.Mention(handle), mentionStyle) { append(label) }
                        } else {
                            pushStyle(mentionStyle)
                            append(label)
                            pop()
                        }
                        position = range.end
                    }
                    if (position < value.length) appendPlain(value.substring(position), false, false)
                } else {
                    appendPlain(value, fallbackMention, false)
                }
            }
            fun append(nodes: List<MdInline>, inLink: Boolean = false) {
                for (node in nodes) {
                    when (node) {
                        is MdInline.Text -> if (inLink) append(node.value) else appendMentionStyled(node.value, node.mention, false)
                        is MdInline.Bold -> {
                            pushStyle(SpanStyle(fontWeight = FontWeight.Bold))
                            append(node.children, inLink)
                            pop()
                        }
                        is MdInline.Italic -> {
                            pushStyle(SpanStyle(fontStyle = FontStyle.Italic))
                            append(node.children, inLink)
                            pop()
                        }
                        is MdInline.Code -> {
                            val style = SpanStyle(
                                fontFamily = FontFamily.Monospace,
                                fontSize = fontSize * 0.86f,
                                background = if (ownBubble) palette.bubbleMeText.copy(alpha = 0.07f) else palette.surface2,
                            )
                            val target = if (inLink) null else LinkParser.parseInlinePath(node.value)
                            if (target != null && clickable) {
                                appendLinked(target, style) { append(node.value) }
                            } else {
                                pushStyle(style)
                                append(node.value)
                                pop()
                            }
                        }
                        is MdInline.Link -> {
                            val target = if (inLink) null else LinkParser.parseTarget(node.url)
                            if (target != null && clickable) {
                                appendLinked(target, linkStyle) { append(node.children, true) }
                            } else {
                                pushStyle(linkStyle)
                                append(node.children, inLink)
                                pop()
                            }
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
    mentionMembers: List<MemberView> = emptyList(),
    modifier: Modifier = Modifier,
    onTargetClick: ((LinkTarget) -> Unit)? = null,
) {
    Column(modifier, verticalArrangement = Arrangement.spacedBy(6.dp)) {
        for (block in blocks) {
            when (block) {
                is MdBlock.Paragraph -> InlineText(block.inline, palette, ownBubble, baseSize, color, mentionMembers, onTargetClick = onTargetClick)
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
                        mentionMembers,
                        Modifier.fillMaxWidth(),
                        onTargetClick = onTargetClick,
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
                                    mentionMembers,
                                    Modifier.weight(1f),
                                    onTargetClick = onTargetClick,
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
                            mentionMembers,
                            Modifier.padding(start = 10.dp),
                            onTargetClick = onTargetClick,
                        )
                    }
                }
                is MdBlock.CodeBlock -> {
                    val bg = if (ownBubble) palette.bubbleMeText.copy(alpha = 0.06f) else palette.surface2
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
                                    InlineText(cell, palette, ownBubble, baseSize * 0.92f, color, mentionMembers, onTargetClick = onTargetClick)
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
                                        InlineText(cell, palette, ownBubble, baseSize * 0.92f, color, mentionMembers, onTargetClick = onTargetClick)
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
    mentionMembers: List<MemberView> = emptyList(),
    onTargetClick: ((LinkTarget) -> Unit)? = null,
) {
    val palette = LocalPalette.current
    val blocks = remember(text) { Markdown.parse(text) }
    val color = if (ownBubble) palette.bubbleMeText else palette.text
    MarkdownBlocks(blocks, palette, ownBubble, 14.sp, color, mentionMembers, modifier, onTargetClick)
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

private fun Modifier.messageSurface(color: Color, highlight: Color? = null, outgoing: Boolean = false): Modifier {
    val shape = if (outgoing) RoundedCornerShape(19.dp, 19.dp, 4.dp, 19.dp) else RoundedCornerShape(4.dp, 19.dp, 19.dp, 19.dp)
    return clip(shape)
        .background(color)
        .then(if (highlight != null) Modifier.border(1.5.dp, highlight, shape) else Modifier)
        .padding(horizontal = 15.dp, vertical = 12.dp)
}

@Composable
private fun OutgoingContent(
    quote: QuoteTarget?,
    body: @Composable () -> Unit,
    actions: @Composable () -> Unit,
) {
    if (quote == null) {
        Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
            body()
            Box(Modifier.align(Alignment.End)) { actions() }
        }
        return
    }
    // Measure rich text at its full available width before deciding where the actions fit.
    Layout(content = {
        QuoteCard(quote.author, quote.preview, ownBubble = true)
        Column(verticalArrangement = Arrangement.spacedBy(5.dp)) { body() }
        Box { actions() }
    }) { children, constraints ->
        val content = children[1].measure(constraints)
        val buttons = children[2].measure(constraints)
        val minWidth = maxOf(content.width, buttons.width, 196.dp.roundToPx()).coerceAtMost(constraints.maxWidth)
        val preview = children[0].measure(constraints.copy(minWidth = minWidth))
        val inline = content.width + 10.dp.roundToPx() + buttons.width <= preview.width
        val top = preview.height + 5.dp.roundToPx()
        val height = if (inline) maxOf(content.height, buttons.height)
            else content.height + 5.dp.roundToPx() + buttons.height
        layout(preview.width, top + height) {
            preview.placeRelative(0, 0)
            content.placeRelative(0, top + if (inline) (height - content.height) / 2 else 0)
            buttons.placeRelative(
                preview.width - buttons.width,
                top + if (inline) (height - buttons.height) / 2 else height - buttons.height,
            )
        }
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
    routeGroupId: String,
    routeTopicId: String,
    messagesById: Map<Long, MessageDto>,
) {
    val message = item.message
    var actionsVisible by remember(message.id) { mutableStateOf(false) }
    val context = LocalContext.current
    val highlighted = state.highlightMessageId == message.id
    val mentionMembers = remember(state.members, routeGroupId) {
        state.members.values.filter { it.group == routeGroupId }.sortedBy { it.name }
    }
    val onTargetClick: (LinkTarget) -> Unit = { target ->
        when (target) {
            is LinkTarget.File -> vm.openFilePreview(target.path, target.line, target.endLine, message.id)
            is LinkTarget.Url -> {
                if (!openExternalUrl(context, target.url)) {
                    vm.notify(Loc.t("无法打开该链接", "Could not open link"))
                }
            }
            is LinkTarget.Mention -> vm.insertMention(target.handle)
            is LinkTarget.MessageRef -> {
                if (messagesById.containsKey(target.id)) {
                    vm.jumpToMessage(target.id)
                } else {
                    vm.notify(Loc.t("未找到该消息", "Message not found"))
                }
            }
        }
    }
    if ((message.kind == "member" && message.workAction.isNotEmpty()) || message.workAction in setOf("artifact_publish", "change_publish")) {
        val target = message.mentions.firstOrNull()?.let { handle ->
            mentionMembers.firstOrNull { it.handle == handle || it.name == handle }?.name
                ?: ChatHelpers.memberLabel(handle)
        } ?: ""
        StatusRowCard(message, item.sender.name, target, if (message.workAction in setOf("artifact_publish", "change_publish") && message.id > 0L && routeGroupId.isNotBlank() && routeTopicId.isNotBlank()) { { vm.deliveryActions.openMessage(routeGroupId, routeTopicId, message.id, ChatHelpers.chatTitle(state), state.screen) } } else null)
        return
    }
    val quoted = if (message.triggerId > 0L) {
        val source = messagesById[message.triggerId]
        val author = when {
            source == null -> ""
            source.kind == "user" -> Loc.t("你", "You")
            source.kind == "member" -> {
                val sender = mentionMembers.firstOrNull { it.id == source.senderId }
                    ?: mentionMembers.firstOrNull { it.name == source.sender || it.handle == source.sender }
                sender?.name ?: source.sender
            }
            else -> source.sender
        }
        val preview = source?.let { ChatFormat.quotePreview(it.text, it.images.isNotEmpty()) }
            ?: Loc.t("原消息不可用", "Original message unavailable")
        QuoteTarget(message.triggerId, author, preview)
    } else null
    if (message.kind == "user") {
        val hasText = message.text.trim().isNotEmpty()
        val images = message.images
        Column(
            modifier = Modifier.fillMaxWidth(),
            horizontalAlignment = Alignment.End,
            verticalArrangement = Arrangement.spacedBy(3.dp),
        ) {
            Row(
                modifier = Modifier.fillMaxWidth(),
                horizontalArrangement = Arrangement.End,
                verticalAlignment = Alignment.Top,
            ) {
                BoxWithConstraints(Modifier.weight(1f, fill = false), contentAlignment = Alignment.CenterEnd) {
                    val bubbleMax = maxWidth * 0.88f
                    Column(
                        modifier = Modifier.widthIn(max = bubbleMax),
                        horizontalAlignment = Alignment.End,
                    ) {
                        Box(
                            Modifier
                                .testTag("message-bubble-${message.id}")
                                .combinedClickable(onClick = { actionsVisible = !actionsVisible }, onLongClick = { actionsVisible = !actionsVisible })
                                .messageSurface(
                                    palette.bubbleMe,
                                    outgoing = true,
                                    highlight = if (highlighted) palette.primary else null,
                                ),
                        ) {
                            Column(verticalArrangement = Arrangement.spacedBy(5.dp)) {
                                OutgoingContent(
                                    quote = quoted,
                                    body = {
                                        if (images.isNotEmpty()) MessageImages(message.id, images)
                                        if (hasText) {
                                            MarkdownView(
                                                message.text,
                                                ownBubble = true,
                                                mentionMembers = mentionMembers,
                                                onTargetClick = onTargetClick,
                                            )
                                        }
                                    },
                                    actions = {
                                        if (actionsVisible || message.status == "failed") {
                                            Row(
                                                horizontalArrangement = Arrangement.spacedBy(5.dp),
                                                verticalAlignment = Alignment.CenterVertically,
                                            ) {
                                                if (hasText) {
                                                    FooterIconAction(
                                                        "copy",
                                                        Loc.t("复制", "Copy"),
                                                        "msg-copy-${message.id}",
                                                        palette.bubbleMeText.copy(alpha = 0.62f),
                                                    ) {
                                                        copyText(context, message.text)
                                                        vm.notify(Loc.t("消息已复制", "Message copied"))
                                                    }
                                                }
                                                if (message.id > 0L) {
                                                    if (routeGroupId.isNotBlank() && routeTopicId.isNotBlank()) FooterIconAction("code", Loc.t("需求成果", "Request results"), "msg-delivery-${message.id}", palette.bubbleMeText.copy(alpha = 0.62f)) { vm.deliveryActions.openMessage(routeGroupId, routeTopicId, message.id, ChatHelpers.chatTitle(state), state.screen) }
                                                    FooterIconAction(
                                                        "quote",
                                                        Loc.t("引用", "Quote"),
                                                        "msg-quote-${message.id}",
                                                        palette.bubbleMeText.copy(alpha = 0.62f),
                                                    ) { vm.quoteMessage(message) }
                                                }
                                                if (message.editable && message.id > 0L) {
                                                    FooterIconAction(
                                                        "pencil",
                                                        Loc.t("编辑并重跑", "Edit & rerun"),
                                                        "msg-edit-${message.id}",
                                                        palette.bubbleMeText.copy(alpha = 0.62f),
                                                    ) { vm.runtimeActions.openEdit(routeGroupId, routeTopicId, message) }
                                                }
                                                if (message.deletable && message.id > 0L) {
                                                    FooterIconAction(
                                                        "trash",
                                                        Loc.t("删除", "Delete"),
                                                        "msg-delete-${message.id}",
                                                        palette.bubbleMeText.copy(alpha = 0.62f),
                                                    ) { vm.runtimeActions.requestDelete(routeGroupId, routeTopicId, message.id) }
                                                }
                                                if (message.status in setOf("sending", "deferred", "unconfirmed")) {
                                                    AppText(
                                                        when (message.status) {
                                                            "deferred" -> Loc.t("等待执行节点上线", "Waiting for execution node")
                                                            "unconfirmed" -> Loc.t("发送未确认，请检查会话", "Send unconfirmed. Check the conversation.")
                                                            else -> Loc.t("发送中…", "Sending…")
                                                        },
                                                        color = palette.bubbleMeText.copy(alpha = 0.62f),
                                                        size = 11.sp,
                                                    )
                                                    if (message.status == "unconfirmed" && message.id < 0L) {
                                                        FooterIconAction(
                                                            "xmark",
                                                            Loc.t("移除本地记录", "Dismiss local record"),
                                                            "msg-dismiss-${message.id}",
                                                            palette.bubbleMeText.copy(alpha = 0.62f),
                                                        ) { vm.dismissUnconfirmedSend(chatKey, message.id) }
                                                    }
                                                }
                                            }
                                        }
                                    },
                                )
                                if (message.status == "failed") {
                                    AppText(
                                        Loc.t("发送失败", "Send failed"),
                                        color = palette.red,
                                        size = 11.5.sp,
                                    )
                                }
                            }
                        }
                    }
                }
                if (actionsVisible) {
                    Spacer(Modifier.width(6.dp))
                    Avatar("self", "self", 30.dp, state, Modifier.testTag("self-avatar"))
                }
            }
            if (item.thread != null) ThreadChip(item.thread, vm)
        }
        return
    }
    val visibleText = TurnPresentation.visibleText(message)
    val hasText = visibleText.isNotBlank()
    val running = TurnPresentation.isRunning(message)
    val images = message.images
    val tools = message.tools
    val toolKey = "$chatKey:${message.id}"
    val opened = state.openTools[toolKey] ?: state.showExecutionDetails
    val showBubbleOrStatus = hasText || running || message.status == "failed" ||
        message.status == "canceled" || tools.isNotEmpty() || message.toolCount > 0 || images.isNotEmpty() ||
        TurnPresentation.inputReceiptCount(message) > 0 || TurnPresentation.failedToolCount(message) > 0 ||
        item.thread != null || quoted != null
    if (!showBubbleOrStatus) return
    BoxWithConstraints(Modifier.fillMaxWidth()) {
        val maxColumn = maxWidth
        Row(
            modifier = Modifier.fillMaxWidth(),
            verticalAlignment = Alignment.Top,
            horizontalArrangement = Arrangement.spacedBy(8.dp),
        ) {
            Avatar("dm", item.senderKey, 28.dp, state, modelOverride = item.sender,
                runtimeRoute = if (mode == "group") Route(routeGroupId, routeTopicId) else null)
            Column(
                modifier = Modifier.widthIn(max = maxColumn - 35.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                run {
                    Row(
                        Modifier.heightIn(min = 24.dp).testTag("message-meta-${message.id}"),
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        run {
                            AppText(
                                item.sender.name, size = 12.sp, weight = FontWeight.SemiBold,
                                maxLines = 1, overflow = TextOverflow.Ellipsis,
                                modifier = Modifier.weight(1f, fill = false),
                            )
                            if (message.createdAt > 0L) {
                                AppText(ChatHelpers.stamp(message.createdAt), color = palette.text2, size = 12.sp)
                            }
                            if (actionsVisible && item.sender.host.isNotEmpty()) {
                                AppText(
                                    item.sender.host, color = palette.text2, size = 10.sp,
                                    maxLines = 1, overflow = TextOverflow.Ellipsis,
                                    modifier = Modifier.widthIn(max = 56.dp)
                                        .background(palette.text.copy(alpha = 0.055f), CircleShape)
                                        .padding(horizontal = 6.dp, vertical = 2.dp),
                                )
                            }
                        }
                        message.context?.let { ContextBadge(it) }
                        if (message.durationMs > 0L) {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(3.dp)) {
                                UiIcon("clock", 11.dp, palette.text3)
                                AppText(ChatFormat.duration(message.durationMs), color = palette.text3, size = 10.5.sp, maxLines = 1)
                            }
                        }
                        if (message.hop > 0) {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(3.dp)) {
                                UiIcon("workflow", 11.dp, palette.text3)
                                AppText("${message.hop}", color = palette.text3, size = 10.5.sp, maxLines = 1)
                            }
                        }
                    }
                }
                Column(
                    modifier = Modifier
                        .testTag("message-bubble-${message.id}")
                        .combinedClickable(onClick = { actionsVisible = !actionsVisible }, onLongClick = { actionsVisible = !actionsVisible })
                        .messageSurface(
                            palette.bubbleOther,
                            highlight = if (highlighted) palette.primary else null,
                        ),
                    verticalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    if (quoted != null) {
                        QuoteCard(quoted.author, quoted.preview, ownBubble = false)
                    }
                    if (images.isNotEmpty()) MessageImages(message.id, images)
                    if (hasText) {
                        MarkdownView(
                            visibleText,
                            ownBubble = false,
                            mentionMembers = mentionMembers,
                            onTargetClick = onTargetClick,
                        )
                    }
                    if (running) {
                        if (message.text.isNotBlank()) {
                            Row(verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.spacedBy(5.dp)) {
                                TypingDots(palette.text3)
                                AppText(Loc.t("回复中…", "Replying…"), color = palette.text3, size = 11.5.sp)
                            }
                        } else {
                            ThinkingStatus(tools.isNotEmpty() || message.toolCount > 0)
                        }
                    } else if (message.status == "canceled") {
                        AppText(Loc.t("已中断", "Cancelled"), color = palette.text3, size = 11.5.sp)
                    } else if (message.status == "failed") {
                        AppText(Loc.t("回复失败", "Reply failed"), color = palette.red, size = 11.5.sp)
                    }
                    MessageEssentialToolStatus(message)
                    if (tools.isNotEmpty() || message.toolCount > 0) {
                        ToolGroup(
                            messageId = message.id,
                            tools = tools,
                            expanded = opened,
                            onToggle = { vm.toggleTool(toolKey, message.id) },
                            onCopy = { text, messageText ->
                                copyText(context, text)
                                vm.notify(messageText)
                            },
                            totalCount = message.toolCount,
                            loadingOlder = state.loadingTools.contains(toolKey),
                            latestDetailsLoaded = ToolWindows.nextLoadCursor(message) != 0,
                            onLoadOlder = { vm.loadOlderTools(message.id) },
                        )
                    }
                    if (!running && (actionsVisible || message.retryable)) {
                        Row(
                            modifier = Modifier.fillMaxWidth(),
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(5.dp),
                        ) {
                            val mentions = message.mentions.map { handle ->
                                mentionMembers.firstOrNull { it.handle == handle || it.name == handle }?.name
                                    ?: ChatHelpers.memberLabel(handle)
                            }.filter { it.isNotBlank() }
                            Row(
                                Modifier.weight(1f).horizontalScroll(rememberScrollState()),
                                horizontalArrangement = Arrangement.spacedBy(4.dp),
                            ) {
                                mentions.take(3).forEach { label ->
                                    AppText(
                                        "@$label", color = palette.mention, size = 11.sp, weight = FontWeight.Medium,
                                        maxLines = 1,
                                        modifier = Modifier.background(palette.primarySoft, CircleShape)
                                            .padding(horizontal = 7.dp, vertical = 3.dp),
                                    )
                                }
                            }
                            if (hasText) {
                                FooterIconAction(
                                    "copy",
                                    Loc.t("复制", "Copy"),
                                    "msg-copy-${message.id}",
                                ) {
                                    copyText(context, message.text)
                                    vm.notify(Loc.t("消息已复制", "Message copied"))
                                }
                            }
                            if (message.id > 0L && routeGroupId.isNotBlank() && routeTopicId.isNotBlank()) FooterIconAction("code", Loc.t("本轮成果", "Turn results"), "msg-delivery-${message.id}") { vm.deliveryActions.openMessage(routeGroupId, routeTopicId, message.id, ChatHelpers.chatTitle(state), state.screen) }
                            FooterIconAction(
                                "quote",
                                Loc.t("引用", "Quote"),
                                "msg-quote-${message.id}",
                            ) { vm.quoteMessage(message) }
                            if (mode != "dm" && item.sender.enabled && item.sender.handle.isNotBlank()) {
                                FooterIconAction(
                                    "reply",
                                    Loc.t("回复 @", "Reply @") + item.sender.name,
                                    "msg-reply-${message.id}",
                                ) { vm.insertMention(item.sender.handle) }
                            }
                            if (message.retryable && message.id > 0L) {
                                FooterIconAction(
                                    "refresh",
                                    Loc.t("重新发送", "Resend"),
                                    "msg-resend-${message.id}",
                                ) { vm.runtimeActions.resend(routeGroupId, routeTopicId, message.id) }
                            }
                            if (message.deletable && message.id > 0L) {
                                FooterIconAction(
                                    "trash",
                                    Loc.t("删除", "Delete"),
                                    "msg-delete-${message.id}",
                                ) { vm.runtimeActions.requestDelete(routeGroupId, routeTopicId, message.id) }
                            }
                        }
                    }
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
    val pending = state.pendingMessages[chatKey].orEmpty()
    val messages = remember(page?.list, pending) { page?.list.orEmpty() + pending }
    val items = remember(messages, state.members, state.topics, route.groupId, chatKey) {
        buildDisplayItems(state, route, chatKey, messages)
    }
    val messagesById = remember(messages) { messages.associateBy { it.id } }
    if (messages.isEmpty()) {
        if (page?.loaded != true) {
            val label = if (state.variant == Variant.Offline && page?.busy != true) {
                Loc.t("连接中断，正在重连…", "Reconnecting…")
            } else {
                null
            }
            LoadingMessages(modifier, label)
        } else {
            ChatEmpty(mode, modifier)
        }
        return
    }
    key(chatKey) {
        val listState = remember(chatKey) { LazyListState() }
        val newestId = messages.lastOrNull()?.id
        LaunchedEffect(newestId) {
            // A local echo and its timestamp can shift the old anchor by two rows.
            if (newestId != null && newestId < 0L) {
                listState.scrollToItem(0)
            } else if (newestId != null && listState.firstVisibleItemIndex <= 1) {
                listState.animateScrollToItem(0)
            }
        }
        LazyColumn(
            state = listState,
            reverseLayout = true,
            modifier = modifier.fillMaxSize().testTag("message-list").background(palette.chatBg),
            contentPadding = PaddingValues(horizontal = 17.dp, vertical = 18.dp),
            verticalArrangement = Arrangement.spacedBy(14.dp),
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
                    is DisplayItem.Message -> MessageItem(item, state, vm, chatKey, mode, palette, route.groupId, route.topicId, messagesById)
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
        val targetId = state.highlightMessageId
        val highlightSeq = state.highlightSeq
        LaunchedEffect(targetId, highlightSeq) {
            if (targetId > 0L) {
                val reversed = items.asReversed()
                val index = reversed.indexOfFirst { it is DisplayItem.Message && it.message.id == targetId }
                if (index >= 0) listState.animateScrollToItem(index)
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
        ChatHelpers.chatTimeLabel(last, message.createdAt)?.let { label ->
            // Individual incoming bubbles already show their time; only insert a day/date break.
            if (label.contains("/") || label.contains(Loc.t("昨天", "Yesterday"))) out.add(DisplayItem.Time("t-${message.id}", label))
        }
        if (message.createdAt > 0L) last = message.createdAt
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
internal fun LoadingMessages(modifier: Modifier, label: String? = null) {
    val palette = LocalPalette.current
    Column(
        modifier.fillMaxSize().testTag("loading-messages"),
        horizontalAlignment = Alignment.CenterHorizontally,
        verticalArrangement = Arrangement.spacedBy(10.dp, Alignment.CenterVertically),
    ) {
        androidx.compose.material3.CircularProgressIndicator(Modifier.size(22.dp), color = palette.primary, strokeWidth = 2.dp)
        AppText(label ?: Loc.t("正在加载消息…", "Loading messages…"), color = palette.text2, size = 13.sp)
    }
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
    val context = LocalContext.current
    val scope = rememberCoroutineScope()
    val rawMembers = remember(group?.id, group?.memberKeys, state.members) {
        group?.memberKeys?.mapNotNull { state.members[it] }?.sortedBy { it.name } ?: emptyList()
    }
    val members = remember(rawMembers) { rawMembers.filter { it.enabled } }
    val draft = state.drafts[chatKey] ?: ""
    val draftImages = state.draftImages[chatKey].orEmpty()
    val quote = state.quotes[chatKey]
    val picker = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri ->
        if (uri != null) {
            scope.launch {
                loadChatImage(context, uri)
                    .onSuccess { vm.addDraftImage(it) }
                    .onFailure {
                        vm.notify(Loc.t("图片读取失败或超过大小限制", "Could not read image or image too large"))
                    }
            }
        }
    }
    Column(
        modifier = modifier
            .fillMaxWidth()
            .background(palette.chatBg)
            .padding(start = 13.dp, end = 13.dp, top = 7.dp, bottom = 10.dp),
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
        if (quote != null) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 2.dp, end = 2.dp, bottom = 7.dp)
                    .clip(RoundedCornerShape(8.dp))
                    .background(palette.surface2)
                    .border(1.dp, palette.hairline, RoundedCornerShape(8.dp))
                    .testTag("quote-bar")
                    .padding(horizontal = 8.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(7.dp),
            ) {
                Box(Modifier.width(3.dp).height(26.dp).clip(RoundedCornerShape(2.dp)).background(palette.primary))
                Column(Modifier.weight(1f)) {
                    AppText(
                        quoteTitle(quote.author),
                        color = palette.primary,
                        size = 11.sp,
                        weight = FontWeight.SemiBold,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                    AppText(
                        quote.preview,
                        color = palette.text3,
                        size = 11.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                        modifier = Modifier.padding(top = 2.dp),
                    )
                }
                Box(
                    Modifier.size(24.dp).clip(CircleShape).testTag("quote-cancel").tap { vm.clearQuote() },
                    contentAlignment = Alignment.Center,
                ) {
                    UiIcon("xmark", 13.dp, palette.text3)
                }
            }
        }
        var mentionExpanded by remember(chatKey) { mutableStateOf(false) }
        val activeRoute = state.routes[chatKey]
        Row(Modifier.fillMaxWidth().horizontalScroll(rememberScrollState()).padding(bottom = 8.dp), horizontalArrangement = Arrangement.spacedBy(5.dp), verticalAlignment = Alignment.CenterVertically) {
            if (mode != "dm" && group != null && members.isNotEmpty()) NightRailChip(Loc.t("@ 成员", "@ Members"), onClick = { mentionExpanded = !mentionExpanded }, modifier = Modifier.testTag("night-mention-toggle"))
            if (mode != "dm" && group != null) NightRailChip(Loc.t("成员协作", "Collaborate"), onClick = { vm.openOverlay(Overlay.GroupInfo) })
            if (activeRoute != null) {
                NightRailChip(Loc.t("成果中心", "Deliverables"), onClick = { vm.deliveryActions.open(activeRoute.groupId, if (state.screen == Screen.Group) "" else activeRoute.topicId, ChatHelpers.chatTitle(state), state.screen) }, modifier = Modifier.testTag("delivery-entry"), icon = "code")
                NightRailChip(Loc.t("运行控制", "Runtime"), onClick = { vm.runtimeActions.openActions(activeRoute.groupId, activeRoute.topicId) })
            }
        }
        if (mode != "dm" && group != null && members.isNotEmpty() && mentionExpanded) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(start = 2.dp, end = 2.dp, bottom = 7.dp),
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                members.forEach { member ->
                    val selected = MentionLogic.isMentioned(draft, member, members)
                    val shape = RoundedCornerShape(13.dp)
                    Row(
                        modifier = Modifier
                            .heightIn(min = 35.dp)
                            .clip(shape)
                            .background(if (selected) palette.primarySoft else palette.surface2)
                            .then(
                                if (selected) Modifier.border(1.dp, palette.primary.copy(alpha = 0.45f), shape)
                                else Modifier,
                            )
                            .testTag("mention-${member.handle}")
                            .tap { vm.toggleMention(member.key) }
                            .padding(horizontal = 8.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                    ) {
                        Avatar("dm", member.key, 22.dp, state, modelOverride = member,
                            runtimeRoute = if (mode == "group") state.routes[chatKey] else null)
                        AppText(
                            "@${member.name}",
                            color = if (selected) palette.primary else palette.text2,
                            size = 11.5.sp,
                            weight = FontWeight.Medium,
                            maxLines = 1,
                        )
                    }
                }
            }
        }
        if (mode != "dm" && group != null && rawMembers.isNotEmpty() && members.isEmpty()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .padding(start = 2.dp, end = 2.dp, bottom = 7.dp)
                    .testTag("mention-all-disabled"),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(5.dp),
            ) {
                AppText(
                    Loc.t("成员均已停用，暂不可 @", "All members are disabled"),
                    color = palette.text3,
                    size = 11.5.sp,
                )
            }
        }
        if (draftImages.isNotEmpty()) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .horizontalScroll(rememberScrollState())
                    .padding(start = 2.dp, end = 2.dp, bottom = 7.dp),
                horizontalArrangement = Arrangement.spacedBy(6.dp),
            ) {
                draftImages.forEachIndexed { index, image ->
                    val bitmap = remember(image.data) { AppAssets.base64Bitmap(image.data) }
                    Box(
                        modifier = Modifier
                            .size(66.dp)
                            .clip(RoundedCornerShape(10.dp))
                            .background(palette.surface2)
                            .border(1.dp, palette.hairline, RoundedCornerShape(10.dp))
                            .testTag("draft-image-$index"),
                    ) {
                        if (bitmap != null) {
                            Image(
                                bitmap = bitmap.asImageBitmap(),
                                contentDescription = Loc.t("已选图片 ${index + 1}", "Selected image ${index + 1}"),
                                contentScale = ContentScale.Crop,
                                modifier = Modifier.fillMaxSize(),
                            )
                        } else {
                            Box(Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                                UiIcon("image", 22.dp, palette.text3)
                            }
                        }
                        Box(
                            modifier = Modifier
                                .align(Alignment.TopEnd)
                                .padding(2.dp)
                                .size(18.dp)
                                .clip(CircleShape)
                                .background(Color.Black.copy(alpha = 0.58f))
                                .testTag("draft-image-remove-$index")
                                .tap { vm.removeDraftImage(chatKey, index) },
                            contentAlignment = Alignment.Center,
                        ) {
                            UiIcon("xmark", 10.dp, Color.White)
                        }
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
                AppText(
                    if (state.pendingMessages[chatKey].orEmpty().any { it.status == "unconfirmed" })
                        Loc.t("发送结果未确认，请检查会话", "Send unconfirmed. Check the conversation.")
                    else Loc.t("发送失败，草稿已保留", "Send failed. Draft saved."),
                    color = palette.red, size = 12.sp,
                )
            }
        }
        val hasDraft = (draft.trim().isNotEmpty() || draftImages.isNotEmpty()) && !state.sending.contains(chatKey)
        val mentionKey = members.joinToString("|") { "${it.key}:${it.name}:${it.handle}" }
        val transformer = remember(mentionKey, palette.primary) {
            MentionVisualTransformation(members, palette.primary)
        }
        Row(
            modifier = Modifier.fillMaxWidth().heightIn(min = 51.dp).clip(RoundedCornerShape(28.dp)).background(palette.surface).padding(horizontal = 6.dp, vertical = 4.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.Start,
        ) {
            Box(
                Modifier
                    .size(38.dp)
                    .clip(CircleShape)
                    .testTag("pick-image")
                    .tap { picker.launch("image/*") },
                contentAlignment = Alignment.Center,
            ) {
                UiIcon("plus", 23.dp, palette.text)
            }
            Row(
                modifier = Modifier
                    .weight(1f)
                    .heightIn(min = 43.dp)
                    .padding(end = 1.dp),
                verticalAlignment = Alignment.Bottom,
            ) {
                BasicTextField(
                    value = draft,
                    onValueChange = { vm.setDraft(chatKey, it) },
                    modifier = Modifier
                        .weight(1f)
                        .align(Alignment.CenterVertically)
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
                    visualTransformation = transformer,
                    keyboardOptions = KeyboardOptions(
                        keyboardType = KeyboardType.Text,
                        imeAction = ImeAction.Send,
                    ),
                    keyboardActions = KeyboardActions(onSend = { vm.sendMessage() }),
                    decorationBox = { inner ->
                        Box(Modifier.heightIn(min = 32.dp), contentAlignment = Alignment.CenterStart) {
                            if (draft.isEmpty()) {
                                AppText(
                                    Loc.t("输入消息", "Message…"),
                                    modifier = Modifier.testTag("composer-placeholder"),
                                    color = palette.text3,
                                    size = 16.sp,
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
                        .size(39.dp)
                        .clip(CircleShape)
                        .background(palette.primary)
                        .testTag("send-btn")
                        .tap(enabled = hasDraft) { vm.sendMessage() },
                    contentAlignment = Alignment.Center,
                ) {
                    UiIcon("arrow-up", 23.dp, palette.onPrimary)
                }
            }
        }
    }
}

private class MentionVisualTransformation(
    private val members: List<MemberView>,
    private val color: Color,
) : VisualTransformation {
    override fun filter(text: AnnotatedString): TransformedText {
        if (text.text.isEmpty() || members.isEmpty()) return TransformedText(text, OffsetMapping.Identity)
        val ranges = MentionLogic.ranges(text.text, members)
        if (ranges.isEmpty()) return TransformedText(text, OffsetMapping.Identity)
        val styled = buildAnnotatedString {
            append(text)
            for (range in ranges) {
                addStyle(SpanStyle(color = color, fontWeight = FontWeight.Medium), range.start, range.end)
            }
        }
        return TransformedText(styled, OffsetMapping.Identity)
    }
}

// ---------- Navigation & common chrome ----------

@Composable
fun NavBar(
    title: String,
    subtitle: String,
    onBack: () -> Unit,
    onMenu: () -> Unit,
    modifier: Modifier = Modifier,
    backIcon: String = "chevron-left",
    backLabel: String = Loc.t("返回消息", "Back to chats"),
    subtitleAccessory: (@Composable () -> Unit)? = null,
) {
    val palette = LocalPalette.current
    Column(modifier.fillMaxWidth()) {
    Row(
        modifier = Modifier
            .fillMaxWidth()
            .heightIn(min = 63.dp)
            .background(palette.bg)
            .padding(horizontal = 17.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        GlassNavButton(
            backIcon,
            onBack,
            contentDescription = backLabel,
            size = 39.dp,
            iconSize = 22.dp,
        )
        Column(
            modifier = Modifier.weight(1f),
            horizontalAlignment = Alignment.Start,
            verticalArrangement = Arrangement.Center,
        ) {
            AppText(
                title,
                color = palette.text,
                size = 16.sp,
                weight = FontWeight.Bold,
                maxLines = 1,
                overflow = TextOverflow.Ellipsis,
            )
            if (subtitleAccessory == null) {
                if (subtitle.isNotEmpty()) {
                    AppText(
                        subtitle,
                        color = palette.text2,
                        size = 12.sp,
                        maxLines = 1,
                        overflow = TextOverflow.Ellipsis,
                    )
                }
            } else {
                Row(
                    modifier = Modifier.fillMaxWidth(),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.Start,
                ) {
                    if (subtitle.isNotEmpty()) {
                        AppText(
                            subtitle,
                            color = palette.text3,
                            size = 12.sp,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                            modifier = Modifier.weight(1f, fill = false),
                        )
                    }
                    Box(Modifier.padding(start = if (subtitle.isNotEmpty()) 6.dp else 0.dp)) {
                        subtitleAccessory()
                    }
                }
            }
        }
        GlassNavButton(
            "ellipsis",
            onMenu,
            contentDescription = Loc.t("更多", "More"),
            size = 39.dp,
            iconSize = 22.dp,
        )
    }
    HLine()
    }
}

@Composable
fun SegTabs(tab: String, topicCount: Int, onSelect: (String) -> Unit) {
    val palette = LocalPalette.current
    Column(Modifier.fillMaxWidth().background(palette.bg).padding(start = 17.dp, end = 17.dp, top = 14.dp, bottom = 8.dp)) {
        Row(
            modifier = Modifier.fillMaxWidth().selectableGroup(),
            horizontalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            listOf(
                "messages" to Loc.t("群消息", "Chats"),
                "topics" to Loc.t("话题", "Topic"),
            ).forEach { (key, label) ->
                val active = tab == key
                val interaction = remember { MutableInteractionSource() }
                Box(
                    modifier = Modifier
                        .weight(1f)
                        .heightIn(min = 38.dp)
                        .clip(CircleShape)
                        .border(1.dp, if (active) palette.primary else palette.line, CircleShape)
                        .testTag("seg-$key")
                        .selectable(active, interaction, null, role = Role.Tab) { onSelect(key) },
                    contentAlignment = Alignment.Center,
                ) {
                    if (active) Box(Modifier.matchParentSize().background(palette.primary, CircleShape).testTag("group-tab-indicator"))
                    Row(
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(6.dp),
                    ) {
                        AppText(
                            label,
                            color = if (active) palette.onPrimary else palette.text2,
                            size = 13.sp,
                            weight = FontWeight.SemiBold,
                            maxLines = 1,
                        )
                        if (key == "topics" && topicCount > 0) {
                            AppText("$topicCount", color = if (active) palette.onPrimary else palette.text2, size = 13.sp, weight = FontWeight.SemiBold, modifier = Modifier.testTag("group-topic-count"))
                        }
                    }

                }
            }
        }
    }
}

@Composable
fun ThemePicker(mode: ThemeMode, onSelect: (ThemeMode) -> Unit) {
    val options = listOf(
        Triple(ThemeMode.System, Loc.t("跟随系统", "System"), "system"),
        Triple(ThemeMode.Light, Loc.t("浅色", "Light"), "sun"),
        Triple(ThemeMode.Dark, Loc.t("深色", "Dark"), "moon"),
    )
    IosSegmented(
        options = options.map { (option, label, _) -> option.key to label },
        selectedKey = mode.key,
        onSelect = { key -> onSelect(ThemeMode.fromKey(key)) },
        tagFor = { key -> "theme-$key" },
    )
}

@Composable
fun SectionLabel(left: String, right: String = "") {
    val palette = LocalPalette.current
    Row(
        modifier = Modifier.fillMaxWidth().padding(start = 25.dp, end = 25.dp, top = 18.dp, bottom = 7.dp),
        horizontalArrangement = Arrangement.SpaceBetween,
        verticalAlignment = Alignment.CenterVertically,
    ) {
        AppText(left, color = palette.text3, size = 13.sp, weight = FontWeight.Medium)
        if (right.isNotEmpty()) {
            AppText(right, color = palette.text3, size = 12.5.sp)
        }
    }
}

@Composable
fun ListCard(horizontalPadding: Dp = 17.dp, content: @Composable () -> Unit) {
    val palette = LocalPalette.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = horizontalPadding)
            .clip(RoundedCornerShape(19.dp))
            .background(palette.surface)
            .border(1.dp, palette.line, RoundedCornerShape(19.dp)),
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
            .clip(RoundedCornerShape(20.dp))
            .background(palette.surface)
            .border(Dp.Hairline, palette.line, RoundedCornerShape(20.dp))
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
