package com.codebay.chat.ui

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.util.Base64
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.layout.size
import androidx.compose.runtime.Composable
import androidx.compose.runtime.remember
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import com.codebay.chat.core.AvatarLogic
import java.io.ByteArrayInputStream

object AppAssets {
    @Volatile
    private var appContext: Context? = null
    private val svgCache = HashMap<String, SvgGraphic?>()
    private val iconCache = HashMap<String, SvgGraphic?>()
    private val portraitTiles = HashMap<Int, Bitmap?>()
    private val photoCache = object : LinkedHashMap<String, Bitmap?>(24, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, Bitmap?>?): Boolean =
            size > 24
    }
    private val imageCache = object : LinkedHashMap<String, Bitmap?>(32, 0.75f, true) {
        override fun removeEldestEntry(eldest: MutableMap.MutableEntry<String, Bitmap?>?): Boolean =
            size > 32
    }

    @Volatile
    private var people: Bitmap? = null

    fun init(context: Context) {
        if (appContext == null) appContext = context.applicationContext
    }

    private fun context(): Context? = appContext

    fun assetSvg(path: String, monochrome: Boolean = path.startsWith("uiicons/")): SvgGraphic? {
        val cacheKey = "$monochrome:$path"
        synchronized(svgCache) {
            if (svgCache.containsKey(cacheKey)) return svgCache[cacheKey]
        }
        val graphic = try {
            context()?.assets?.open(path)?.use { SvgParser.parse(it, monochrome) }
        } catch (_: Exception) {
            null
        } ?: fallbackGraphic()
        synchronized(svgCache) { svgCache[cacheKey] = graphic }
        return graphic
    }

    private fun fallbackGraphic(): SvgGraphic =
        SvgParser.parse(
            ByteArrayInputStream(
                """<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="#000" stroke-width="1.75"><circle cx="12" cy="12" r="8"/></svg>""".toByteArray(),
            ),
            true,
        ) ?: SvgGraphic(android.graphics.RectF(0f, 0f, 24f, 24f), emptyList(), emptyMap())

    fun uiIcon(name: String): SvgGraphic? = synchronized(iconCache) {
        iconCache.getOrPut(name) {
            val inner = UI_ICONS[name]
            if (inner != null) {
                val xml = """<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 24 24" fill="none" stroke="#000" stroke-width="1.75" stroke-linecap="round" stroke-linejoin="round">$inner</svg>"""
                SvgParser.parse(ByteArrayInputStream(xml.toByteArray()), true) ?: fallbackGraphic()
            } else {
                assetSvg("uiicons/$name.svg", true) ?: fallbackGraphic()
            }
        }
    }

    fun portraitTile(ordinal: Int): Bitmap? {
        if (ordinal !in 0..15) return null
        synchronized(portraitTiles) {
            portraitTiles[ordinal]?.let { return it }
        }
        val source = synchronized(this) {
            if (people == null) {
                people = try {
                    context()?.assets?.open("avatars/people.jpg")?.use {
                        BitmapFactory.decodeStream(it)
                    }
                } catch (_: Exception) {
                    null
                }
            }
            people
        } ?: return null
        val col = ordinal % 4
        val row = ordinal / 4
        val tileSize = source.width / 4
        val inset = (tileSize * 2f / 256f).toInt()
        val tile = try {
            Bitmap.createBitmap(
                source,
                col * tileSize + inset,
                row * tileSize + inset,
                tileSize - inset * 2,
                tileSize - inset * 2,
            )
        } catch (_: Exception) {
            null
        }
        synchronized(portraitTiles) { portraitTiles[ordinal] = tile }
        return tile
    }

    fun photoBitmap(base64: String): Bitmap? {
        synchronized(photoCache) {
            if (photoCache.containsKey(base64)) return photoCache[base64]
        }
        val bitmap = try {
            val bytes = Base64.decode(base64, Base64.DEFAULT)
            if (bytes.size > 2 * 1024 * 1024) null else BitmapFactory.decodeByteArray(bytes, 0, bytes.size)
        } catch (_: Exception) {
            null
        }
        synchronized(photoCache) { photoCache[base64] = bitmap }
        return bitmap
    }

    fun base64Bitmap(data: String): Bitmap? {
        synchronized(imageCache) {
            if (imageCache.containsKey(data)) return imageCache[data]
        }
        val bitmap = try {
            val bytes = Base64.decode(data, Base64.DEFAULT)
            if (bytes.size > 3 * 1024 * 1024) null else BitmapFactory.decodeByteArray(bytes, 0, bytes.size)
        } catch (_: Exception) {
            null
        }
        synchronized(imageCache) { imageCache[data] = bitmap }
        return bitmap
    }

    private val UI_ICONS = mapOf(
        // Topic glyphs share a 24-unit grid with rounded strokes, optimized for small list rows.
        "topic-channels" to """<path d="M13.4 4H6.6A2.6 2.6 0 0 0 4 6.6V15l3.2-2.5h6.2a2.6 2.6 0 0 0 2.6-2.6V6.6A2.6 2.6 0 0 0 13.4 4Z"/><path d="M18.5 9.1A2.4 2.4 0 0 1 20 11.4V20l-3.1-2.5H12a2.6 2.6 0 0 1-2.4-1.6"/>""",
        "topic-sparkles" to """<path d="m10 3 1.9 5.6L17.5 11l-5.6 2.1L10 19l-2.1-5.9L2.5 11l5.4-2.4L10 3Z"/><path d="m18.5 14.5.9 2.3 2.1.8-2.1.9-.9 2.2-.8-2.2-2.2-.9 2.2-.8.8-2.3Z"/>""",
        "topic-bug" to """<rect x="7" y="6.5" width="10" height="13" rx="5"/><path d="m9 4 1.4 2.8M15 4l-1.4 2.8M7 10.5l-3-1.8M7 13.5H3.5M7.6 16.5l-2.7 2M17 10.5l3-1.8M17 13.5h3.5m-4.1 3 2.7 2M7.5 11h9M12 11v5"/>""",
        "topic-search" to """<circle cx="10.5" cy="10.5" r="6.4"/><path d="m15.3 15.3 4.8 4.8"/>""",
        "topic-clock" to """<circle cx="12" cy="12" r="8.2"/><path d="M12 7.1v5.1l3.6 2.1"/>""",
        "message-filled" to """<path stroke="none" fill="#000" fill-rule="evenodd" d="M22 11.2c0 4.9-4.5 8.8-10 8.8-1.5 0-2.9-.3-4.2-.8L2.6 21l1.5-4.6A8 8 0 0 1 2 11.2C2 6.3 6.5 2.5 12 2.5s10 3.8 10 8.7ZM6.5 13l3.3-4 2.2 2.4 2.8-3.2 3.3 4.8Z"/>""",
        "contacts-filled" to """<path stroke="none" fill="#000" d="M1 19c0-3.6 3.6-5.6 7.4-5.6s7.4 2 7.4 5.6q0 1.6-2 1.6H3Q1 20.6 1 19ZM14.5 13.5c4.8-.6 8.5 2.1 8.5 5.4q0 1.7-2 1.7h-4c1.2-3.3-.6-5.7-2.5-7.1Z"/><circle fill="#000" stroke="none" cx="8.4" cy="7.4" r="4.2"/><circle fill="#000" stroke="none" cx="17" cy="8.1" r="3.5"/>""",
        "user-filled" to """<circle fill="#000" stroke="none" cx="12" cy="7.4" r="4.5"/><path fill="#000" stroke="none" d="M3.4 19.5c0-3.7 3.9-6.1 8.6-6.1s8.6 2.4 8.6 6.1q0 1.6-2.4 1.6H5.8q-2.4 0-2.4-1.6Z"/>""",
        "system" to """<rect x="2.5" y="4" width="19" height="13" rx="3"/><path d="M12 17v3m-4 0h8"/>""",
        "sun" to """<circle cx="12" cy="12" r="4.3"/><path d="M12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5"/>""",
        "moon" to """<path d="M20.8 14.2A9.1 9.1 0 0 1 9.8 3.1a9.1 9.1 0 1 0 11 11.1Z"/>""",
        "qr" to """<rect x="3" y="3" width="7" height="7" rx="1.5"/><rect x="14" y="3" width="7" height="7" rx="1.5"/><rect x="3" y="14" width="7" height="7" rx="1.5"/><path d="M14 14h3v3h-3z"/><path d="M20 14v3M14 20h.01M17 20h.01M20 20h.01"/>""",
        "xmark" to """<path d="M6.5 6.5l11 11M17.5 6.5l-11 11"/>""",
        "chevron-left" to """<path d="M14.5 5.5L8 12l6.5 6.5"/>""",
        "chevron-right" to """<path d="M9.5 5.5L16 12l-6.5 6.5"/>""",
        "chevron-down" to """<path d="M6 9.5l6 6 6-6"/>""",
        "plus" to """<path d="M12 5v14M5 12h14"/>""",
        "refresh" to """<path d="M20 9a8.4 8.4 0 1 0-.4 7M20 4v5h-5"/>""",
        "ellipsis" to """<circle cx="5" cy="12" r="1.4" fill="currentColor" stroke="none"/><circle cx="12" cy="12" r="1.4" fill="currentColor" stroke="none"/><circle cx="19" cy="12" r="1.4" fill="currentColor" stroke="none"/>""",
        "search" to """<circle cx="11" cy="11" r="6.5"/><path d="M20 20l-4.2-4.2"/>""",
        "camera-off" to """<path d="M4 8.8A2.8 2.8 0 0 1 6.8 6h1.5l1.2-2h5l1.2 2h1.5A2.8 2.8 0 0 1 20 8.8v7.4a2.8 2.8 0 0 1-2.8 2.8H6.8A2.8 2.8 0 0 1 4 16.2z"/><circle cx="12" cy="12.5" r="3.3"/><path d="M3 3l18 18"/>""",
        "arrow-up" to """<path d="M12 19V5M6 11l6-6 6 6"/>""",
        "logout" to """<path d="M10 5H6.5A2.5 2.5 0 0 0 4 7.5v9A2.5 2.5 0 0 0 6.5 19H10M15 8l4 4-4 4M19 12H9"/>""",
        "shield" to """<path d="M12 3l7.5 3v5.2c0 4.6-3.1 8.1-7.5 10-4.4-1.9-7.5-5.4-7.5-10V6z"/><path d="M9 12l2.2 2.2L15.2 10"/>""",
        "alert" to """<circle cx="12" cy="12" r="8.5"/><path d="M12 7.5v5.5M12 16.5v.01"/>""",
        "message" to """<path d="M20.8 11.5c0 4.6-3.9 8.2-8.8 8.2-1.4 0-2.7-.3-3.9-.8L3.5 20l1.2-4.1a7.7 7.7 0 0 1-1.5-4.4C3.2 7 7.1 3.4 12 3.4s8.8 3.6 8.8 8.1Z"/><path d="M8.4 10h7.2m-7.2 3.5H13"/>""",
        "lock" to """<rect x="5" y="10.5" width="14" height="9.5" rx="2.2"/><path d="M8 10.5V8a4 4 0 0 1 8 0v2.5"/>""",
        "users" to """<circle cx="9" cy="8" r="3"/><path d="M3.5 19v-1.3A3.7 3.7 0 0 1 7.2 14h3.6a3.7 3.7 0 0 1 3.7 3.7V19"/><path d="M16 5.2a3 3 0 0 1 0 5.6M17.6 14.2a3.7 3.7 0 0 1 2.9 3.6V19"/>""",
        "contacts" to """<circle cx="9.5" cy="8" r="3.7"/><path d="M2.7 19.5c.1-3.5 3-5.3 6.8-5.3s6.7 1.8 6.8 5.3M16 4.6a3.6 3.6 0 0 1 0 6.8m2 3.3c2.1.7 3.2 2.3 3.3 4.6"/>""",
        "user" to """<circle cx="12" cy="7.6" r="4"/><path d="M4.5 19c0-3.2 3.3-5.1 7.5-5.1s7.5 1.9 7.5 5.1c0 1-1 1.5-2.1 1.5H6.6c-1.1 0-2.1-.5-2.1-1.5Z"/>""",
        "hash" to """<path d="M9.8 4 6.9 20M17 4l-2.9 16M5 9h15M4 15h15"/>""",
        "image" to """<rect x="3" y="4.5" width="18" height="15" rx="2.5"/><circle cx="8.5" cy="9.5" r="1.5"/><path d="M4 17l5-5 4 4 2.5-2.5L20 18"/>""",
        "gauge" to """<path d="M4.8 18.2A8.5 8.5 0 1 1 19.2 18.2"/><path d="M12 13l4-4"/><circle cx="12" cy="13" r="1.5"/>""",
        "clock" to """<circle cx="12" cy="12" r="8.5"/><path d="M12 7.5v4.8l3.2 1.8"/>""",
        "trash" to """<path d="M4.5 7h15M9.5 7V4.8h5V7M7 7l.8 12.2a1.8 1.8 0 0 0 1.8 1.7h4.8a1.8 1.8 0 0 0 1.8-1.7L17 7"/>""",
        "edit" to """<path d="M4 20h4.2L19 9.2a1.8 1.8 0 0 0 0-2.5l-1.7-1.7a1.8 1.8 0 0 0-2.5 0L4 15.8V20z"/><path d="M13.5 6.5l4 4"/>""",
        "info" to """<circle cx="12" cy="12" r="8.5"/><path d="M12 11v5.5M12 7.8v.01"/>""",
        "download" to """<path d="M12 4v11M7.5 11l4.5 4.5L16.5 11M5 19.5h14"/>""",
        "palette" to """<path d="M12 3a9 9 0 1 0 0 18c1.5 0 2.2-.9 2.2-1.9 0-1.2-.7-1.6-.7-2.5 0-1 .8-1.6 1.9-1.6H17a4 4 0 0 0 4-4c0-4.4-4-8-9-8Z"/><circle cx="7.8" cy="11.2" r="1"/><circle cx="10.4" cy="7.4" r="1"/><circle cx="14.6" cy="7.6" r="1"/><circle cx="17" cy="10.7" r="1"/>""",
    )
}

@Composable
fun UiIcon(
    name: String,
    size: androidx.compose.ui.unit.Dp,
    tint: Color,
    modifier: Modifier = Modifier,
    strokeWidth: Float? = null,
) {
    val graphic = remember(name) { AppAssets.uiIcon(name) }
    val scale = if (strokeWidth != null) strokeWidth / 1.75f else 1f
    if (graphic == null) return
    Canvas(modifier.then(Modifier.size(size))) {
        drawSvg(graphic, tint, scale)
    }
}

@Composable
fun AssetIcon(
    path: String,
    size: androidx.compose.ui.unit.Dp,
    tint: Color,
    modifier: Modifier = Modifier,
) {
    val graphic = remember(path) { AppAssets.assetSvg(path) }
    if (graphic == null) return
    Canvas(modifier.then(Modifier.size(size))) {
        drawSvg(graphic, tint, 1f)
    }
}

@Composable
fun EngineIcon(
    kind: String,
    size: androidx.compose.ui.unit.Dp,
    tint: Color = LocalPalette.current.text,
) {
    val iconName = AvatarLogic.agentIconName(kind)
    val known = iconName == "claudecode" || iconName == "codex" || iconName == "opencode" ||
        iconName == "deepseek" || iconName == "antigravity" || iconName == "omp"
    if (known) {
        AssetIcon("agents/$iconName.svg", size, tint)
    } else {
        UiIcon("cpu", size, tint, strokeWidth = 1.8f)
    }
}
