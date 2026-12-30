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
internal fun InkHeader() {
    val palette = LocalPalette.current
    val resources = LocalContext.current.resources
    val id = if (palette.dark) R.drawable.ink_dark else R.drawable.ink_light
    val image by produceState<androidx.compose.ui.graphics.ImageBitmap?>(null, id) {
        value = null
        value = withContext(Dispatchers.Default) {
            BitmapFactory.decodeResource(resources, id, BitmapFactory.Options().apply { inSampleSize = 2 })?.asImageBitmap()
        }
    }
    image?.let { art ->
        Box(Modifier.fillMaxWidth().height(108.dp)) {
            Image(
                art, null, Modifier.matchParentSize(),
                contentScale = ContentScale.Crop,
                alpha = if (palette.dark) 0.16f else 0.11f,
            )
            Box(
                Modifier.matchParentSize().background(
                    Brush.verticalGradient(0f to palette.bg, 0.25f to Color.Transparent, 1f to palette.bg),
                ),
            )
        }
    }
}

@Composable
private fun Modifier.glass(elevation: Dp): Modifier {
    val p = LocalPalette.current
    val rim = Color.White.copy(alpha = if (p.dark) 0.14f else 0.92f)
    return dropShadow(
        CircleShape,
        Shadow(radius = elevation * 2, color = Color.Black.copy(alpha = 0.11f), offset = DpOffset(0.dp, elevation / 2)),
    )
        .background(
            Brush.verticalGradient(listOf(p.surface.copy(alpha = 0.96f), p.surface2.copy(alpha = 0.48f))),
            CircleShape,
        )
        .border(1.dp, rim, CircleShape)
}

@Composable
internal fun GlassAction(icon: String, busy: Boolean = false, modifier: Modifier = Modifier, onClick: () -> Unit) {
    val palette = LocalPalette.current
    Box(modifier.size(44.dp).clip(CircleShape).tap(onClick = onClick), contentAlignment = Alignment.Center) {
        Box(Modifier.size(38.dp).glass(2.dp), contentAlignment = Alignment.Center) {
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
    size: Dp = 40.dp,
    iconSize: Dp = 19.dp,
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
                .background(Brush.verticalGradient(listOf(Color(0xFF1594FF), palette.primary)), CircleShape)
                .border(1.dp, palette.primary, CircleShape)
        } else {
            Modifier.matchParentSize().glass(2.dp)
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
                .background(Brush.verticalGradient(listOf(Color(0xFF1594FF), palette.primary)), CircleShape)
                .border(1.dp, palette.primary, CircleShape),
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
    Box(Modifier.fillMaxWidth().padding(horizontal = 18.dp, vertical = 10.dp), contentAlignment = Alignment.Center) {
        Box(
            Modifier.widthIn(max = 480.dp).fillMaxWidth().glass(7.dp).padding(4.dp)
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
            Box(Modifier.matchParentSize()) {
                Box(
                    Modifier.fillMaxHeight().fillMaxWidth(1f / tabs.size)
                        .graphicsLayer {
                            translationX = position * size.width * if (rtl) -1f else 1f
                            scaleY = if (drag == null) 1f else 1.06f
                        }
                        .testTag("tab-lens")
                        .background(palette.text.copy(alpha = if (palette.dark) 0.14f else 0.07f), CircleShape),
                )
            }
            Row(Modifier.fillMaxWidth(), verticalAlignment = Alignment.CenterVertically) {
                tabs.forEachIndexed { index, tab ->
                    val selected = index == active
                    val source = remember { MutableInteractionSource() }
                    val pressed by source.collectIsPressedAsState()
                    val scale by animateFloatAsState(
                        if (pressed) 0.90f else 1f, spring(0.72f, 750f), label = "Tab press",
                    )
                    val tint by animateColorAsState(if (selected) palette.primary else palette.text, label = "Tab tint")
                    Column(
                        Modifier.weight(1f).heightIn(min = 54.dp).testTag("tab-${tab.key}")
                            .selectable(selected, source, null, role = Role.Tab) { select(index) }
                            .graphicsLayer { scaleX = scale; scaleY = scale }
                            .padding(vertical = 5.dp),
                        horizontalAlignment = Alignment.CenterHorizontally,
                        verticalArrangement = Arrangement.Center,
                    ) {
                        Box {
                            UiIcon(if (selected) "${tab.icon}-filled" else tab.icon, 24.dp, tint, strokeWidth = 1.65f)
                            if (tab.screen == Screen.Home && total > 0) {
                                UnreadBadge(
                                    count = total,
                                    size = 16.dp,
                                    fontSize = 10.sp,
                                    background = palette.red,
                                    contentColor = Color.White,
                                    modifier = Modifier
                                        .align(Alignment.TopEnd)
                                        .offset(x = 10.dp, y = (-3).dp)
                                        .testTag("unread-badge-tab"),
                                )
                            }
                        }
                        AppText(tab.label, color = tint, size = 11.sp, weight = FontWeight.Medium, maxLines = 1)
                    }
                }
            }
        }
    }
}
