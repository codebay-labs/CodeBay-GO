package com.codebay.chat.ui

import android.graphics.BitmapFactory
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.animateFloatAsState
import androidx.compose.animation.core.snap
import androidx.compose.animation.core.spring
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.interaction.MutableInteractionSource
import androidx.compose.foundation.interaction.collectIsPressedAsState
import androidx.compose.foundation.layout.*
import androidx.compose.foundation.selection.selectable
import androidx.compose.foundation.selection.selectableGroup
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.*
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.dropShadow
import androidx.compose.ui.graphics.shadow.Shadow
import androidx.compose.ui.unit.DpOffset
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import androidx.compose.ui.graphics.Brush
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.asImageBitmap
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.platform.LocalLayoutDirection
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.role
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.LayoutDirection
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import com.codebay.chat.R
import com.codebay.chat.core.ChatHelpers
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.Loc
import com.codebay.chat.core.Screen
import kotlin.math.roundToInt

@Composable
private fun Modifier.nightSurface(): Modifier {
    val p = LocalPalette.current
    return background(p.surface, CircleShape)
}

@Composable
internal fun GlassAction(icon: String, busy: Boolean = false, modifier: Modifier = Modifier, onClick: () -> Unit) {
    val palette = LocalPalette.current
    Box(modifier.size(44.dp).clip(CircleShape).tap(onClick = onClick), contentAlignment = Alignment.Center) {
        Box(Modifier.size(38.dp).nightSurface(), contentAlignment = Alignment.Center) {
            if (busy) {
                androidx.compose.material3.CircularProgressIndicator(
                    Modifier.size(18.dp).testTag("inbox-refresh"), color = palette.primary, strokeWidth = 2.dp,
                )
            } else {
                UiIcon(icon, 19.dp, palette.text, strokeWidth = 1.65f)
            }
        }
    }
}

@Composable
internal fun GlassNavButton(
    icon: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    tint: Color = LocalPalette.current.text,
    filled: Boolean = false,
    enabled: Boolean = true,
    size: Dp = 39.dp,
    iconSize: Dp = 22.dp,
    contentDescription: String? = null,
) {
    val palette = LocalPalette.current
    var buttonModifier: Modifier = modifier
        .size(size)
        .clip(CircleShape)
        .graphicsLayer { alpha = if (enabled) 1f else 0.42f }
        .semantics {
            role = Role.Button
            if (contentDescription != null) this.contentDescription = contentDescription
        }
        .tap(enabled = enabled, onClick = onClick)
    Box(buttonModifier, contentAlignment = Alignment.Center) {
        val surface = if (filled) {
            Modifier
                .matchParentSize()
                .background(palette.primary, CircleShape)
        } else {
            Modifier.matchParentSize().nightSurface()
        }
        Box(surface, contentAlignment = Alignment.Center) {
            UiIcon(
                icon,
                iconSize,
                if (filled) palette.onPrimary else tint,
                strokeWidth = if (filled) 2.25f else 1.75f,
            )
        }
    }
}

@Composable
internal fun GlassSaveButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    busy: Boolean = false,
) {
    val palette = LocalPalette.current
    Box(
        modifier
            .size(40.dp)
            .clip(CircleShape)
            .graphicsLayer { alpha = if (enabled && !busy) 1f else 0.42f }
            .semantics {
                role = Role.Button
                contentDescription = label
            }
            .tap(enabled = enabled && !busy, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        Box(
            Modifier
                .matchParentSize()
                .background(palette.primary, CircleShape),
            contentAlignment = Alignment.Center,
        ) {
            if (busy) {
                androidx.compose.material3.CircularProgressIndicator(
                    Modifier.size(18.dp),
                    color = palette.onPrimary,
                    strokeWidth = 2.dp,
                )
            } else {
                UiIcon("check", 19.dp, palette.onPrimary, strokeWidth = 2.25f)
            }
        }
    }
}

private data class Tab(val screen: Screen, val key: String, val icon: String, val label: String)

@Composable
internal fun TabBar(state: ChatUiState, vm: ChatViewModel) {
    val palette = LocalPalette.current
    val total = ChatHelpers.unreadTotal(state)
    val tabs = listOf(
        Tab(Screen.Home, "messages", "message", Loc.t("消息", "Chats")),
        Tab(Screen.Contacts, "contacts", "contacts", Loc.t("通讯录", "Contacts")),
        Tab(Screen.Me, "me", "user", Loc.t("我的", "Me")),
    )
    val active = tabs.indexOfFirst { it.screen == state.screen }
    fun select(index: Int) {
        when (tabs[index].screen) {
            Screen.Home -> vm.openHome()
            Screen.Contacts -> vm.openContacts()
            Screen.Me -> vm.openMe()
            else -> Unit
        }
    }

    // Keep the lens in tab units so a resize never leaves it between destinations.
    val rtl = LocalLayoutDirection.current == LayoutDirection.Rtl
    var drag by remember { mutableStateOf<Float?>(null) }
    val position by animateFloatAsState(
        drag ?: active.toFloat(),
        if (drag == null) spring(dampingRatio = 0.84f, stiffness = 480f) else snap(),
        label = "Tab position",
    )
    Box(Modifier.fillMaxWidth().padding(start = 17.dp, end = 17.dp, top = 5.dp, bottom = 11.dp), contentAlignment = Alignment.Center) {
        BoxWithConstraints(
            Modifier.widthIn(max = 480.dp).fillMaxWidth().nightSurface().padding(5.dp)
                .testTag("tab-bar").selectableGroup()
                .pointerInput(vm, rtl) {
                    detectHorizontalDragGestures(
                        onDragCancel = { drag = null },
                        onDragEnd = {
                            val index = drag?.roundToInt()
                            drag = null
                            if (index != null) select(index)
                        },
                    ) { change, _ ->
                        val fraction = change.position.x / size.width
                        drag = ((if (rtl) 1f - fraction else fraction) * tabs.size - 0.5f)
                            .coerceIn(0f, tabs.lastIndex.toFloat())
                    }
                },
        ) {
            val lens = minOf(105.dp, maxWidth / 3)
            val inactive = minOf(80.dp, (maxWidth - lens) / 2)
            val gap = (maxWidth - lens - inactive * 2) / 3
            Box(Modifier.matchParentSize()) {
                Box(
                    Modifier.fillMaxHeight().width(lens)
                        .graphicsLayer {
                            translationX = (gap.toPx() / 2f + position * (inactive + gap).toPx()) * if (rtl) -1f else 1f
                            scaleY = if (drag == null) 1f else 1.06f
                        }
                        .testTag("tab-lens")
                        .background(palette.primary, CircleShape),
                )
            }
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically, horizontalArrangement = Arrangement.SpaceAround) {
                tabs.forEachIndexed { index, tab ->
                    val selected = index == active
                    val source = remember { MutableInteractionSource() }
                    val pressed by source.collectIsPressedAsState()
                    val scale by animateFloatAsState(
                        if (pressed) 0.90f else 1f, spring(0.72f, 750f), label = "Tab press",
                    )
                    val tint by animateColorAsState(if (selected) palette.onPrimary else palette.text2, label = "Tab tint")
                    val tabModifier = Modifier.width(if (selected) lens else inactive).heightIn(min = 43.dp).testTag("tab-${tab.key}")
                        .selectable(selected, source, null, role = Role.Tab) { select(index) }
                        .graphicsLayer { scaleX = scale; scaleY = scale }
                        .padding(vertical = 3.dp)
                    val glyph: @Composable () -> Unit = {
                        Box {
                            UiIcon(tab.icon, 22.dp, tint, strokeWidth = 1.65f)
                            if (!selected && tab.screen == Screen.Home && total > 0) {
                                UnreadBadge(total, size = 16.dp, fontSize = 10.sp, background = if (selected) palette.onPrimary else palette.primary, contentColor = if (selected) palette.primary else palette.onPrimary,
                                    modifier = Modifier.align(Alignment.TopEnd).offset(x = 10.dp, y = (-3).dp).testTag("unread-badge-tab"))
                            }
                        }
                    }
                    if (selected) {
                        Row(tabModifier, horizontalArrangement = Arrangement.spacedBy(5.dp, Alignment.CenterHorizontally), verticalAlignment = Alignment.CenterVertically) {
                            glyph()
                            AppText(tab.label, color = tint, size = 11.sp, weight = FontWeight.Bold, maxLines = 1)
                            if (tab.screen == Screen.Home && total > 0) {
                                UnreadBadge(total, size = 15.dp, fontSize = 9.sp, background = palette.onPrimary, contentColor = palette.primary,
                                    modifier = Modifier.testTag("unread-badge-tab"))
                            }
                        }
                    } else {
                        Column(tabModifier, horizontalAlignment = Alignment.CenterHorizontally, verticalArrangement = Arrangement.Center) {
                            glyph()
                            AppText(tab.label, color = tint, size = 11.sp, weight = FontWeight.Medium, maxLines = 1)
                        }
                    }
                }
            }
        }
    }
}
