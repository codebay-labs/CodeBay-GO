package com.codebay.chat.ui

import android.graphics.LinearGradient
import android.graphics.Paint
import android.graphics.Path
import android.graphics.RectF
import android.graphics.Shader
import android.util.Xml
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.drawscope.DrawScope
import androidx.compose.ui.graphics.drawscope.drawIntoCanvas
import androidx.compose.ui.graphics.nativeCanvas
import androidx.compose.ui.graphics.toArgb
import androidx.core.graphics.PathParser
import org.xmlpull.v1.XmlPullParser
import java.io.InputStream

sealed class PaintRef {
    data object None : PaintRef()
    data object CurrentColor : PaintRef()
    data class Solid(val color: Int) : PaintRef()
    data class Gradient(val id: String) : PaintRef()
}

data class SvgStop(val offset: Float, val color: Int, val alpha: Float)

data class SvgGradient(
    val x1: Float,
    val y1: Float,
    val x2: Float,
    val y2: Float,
    val userSpace: Boolean,
    val stops: List<SvgStop>,
)

data class SvgOp(
    val path: Path,
    val fill: PaintRef,
    val fillAlpha: Float,
    val stroke: PaintRef,
    val strokeWidth: Float,
    val strokeAlpha: Float,
    val cap: Paint.Cap,
    val join: Paint.Join,
)

data class SvgGraphic(
    val viewBox: RectF,
    val ops: List<SvgOp>,
    val gradients: Map<String, SvgGradient>,
)

object SvgParser {
    private data class PendingGradient(
        val id: String,
        val userSpace: Boolean,
        val coords: FloatArray,
        val stops: MutableList<SvgStop>,
    )

    private data class Inherited(
        val fill: PaintRef = PaintRef.Solid(0xff000000.toInt()),
        val stroke: PaintRef = PaintRef.None,
        val strokeWidth: Float = 1f,
        val fillAlpha: Float = 1f,
        val strokeAlpha: Float = 1f,
        val cap: Paint.Cap = Paint.Cap.BUTT,
        val join: Paint.Join = Paint.Join.MITER,
        val fillEvenOdd: Boolean = false,
    )

    fun parse(stream: InputStream, monochrome: Boolean): SvgGraphic? {
        return try {
            val parser = Xml.newPullParser()
            parser.setInput(stream, "UTF-8")
            val ops = mutableListOf<SvgOp>()
            val gradients = mutableMapOf<String, SvgGradient>()
            var viewBox = RectF(0f, 0f, 24f, 24f)
            var rootStyle = Inherited()
            var currentGradient: PendingGradient? = null
            var depth = 0
            var event = parser.eventType
            while (event != XmlPullParser.END_DOCUMENT) {
                when (event) {
                    XmlPullParser.START_TAG -> {
                        depth++
                        val name = parser.name.lowercase()
                        if (name == "svg") {
                            parser.attr("viewBox")?.trim()?.split(Regex("[\\s,]+"))?.mapNotNull { it.toFloatOrNull() }
                                ?.takeIf { it.size == 4 }?.let {
                                    viewBox = RectF(it[0], it[1], it[0] + it[2], it[1] + it[3])
                                }
                            rootStyle = styleFrom(parser, rootStyle, monochrome)
                        } else if (name == "lineargradient") {
                            val id = parser.attr("id") ?: ""
                            val userSpace = (parser.attr("gradientUnits") ?: "objectBoundingBox") != "objectBoundingBox"
                            currentGradient = PendingGradient(
                                id = id,
                                userSpace = userSpace,
                                coords = floatArrayOf(
                                    numberAttr(parser, "x1", 0f),
                                    numberAttr(parser, "y1", 0f),
                                    numberAttr(parser, "x2", 1f),
                                    numberAttr(parser, "y2", 0f),
                                ),
                                stops = mutableListOf(),
                            )
                        } else if (name == "stop") {
                            val grad = currentGradient
                            if (grad != null) {
                                val offset = parseFraction(parser.attr("offset") ?: "0")
                                val colorText = parser.attr("stop-color") ?: "#000000"
                                val opacity = parseFraction(parser.attr("stop-opacity") ?: "1")
                                val color = parseColor(colorText) ?: 0xff000000.toInt()
                                grad.stops.add(
                                    SvgStop(offset.coerceIn(0f, 1f), color, opacity.coerceIn(0f, 1f)),
                                )
                            }
                        } else if (name == "path" || name == "rect" || name == "circle" || name == "line") {
                            val style = styleFrom(parser, rootStyle, monochrome)
                            val path = when (name) {
                                "path" -> parser.attr("d")?.let { PathParser.createPathFromPathData(it) }
                                "rect" -> {
                                    val left = numberAttr(parser, "x", 0f)
                                    val top = numberAttr(parser, "y", 0f)
                                    val width = numberAttr(parser, "width", 0f)
                                    val height = numberAttr(parser, "height", 0f)
                                    val rx = numberAttr(parser, "rx", 0f).coerceAtMost(width / 2f)
                                    val ry = numberAttr(parser, "ry", rx).coerceAtMost(height / 2f)
                                    Path().apply {
                                        if (rx > 0f || ry > 0f) {
                                            addRoundRect(RectF(left, top, left + width, top + height), rx, ry, Path.Direction.CW)
                                        } else {
                                            addRect(left, top, left + width, top + height, Path.Direction.CW)
                                        }
                                    }
                                }
                                "circle" -> Path().apply {
                                    addCircle(
                                        numberAttr(parser, "cx", 0f),
                                        numberAttr(parser, "cy", 0f),
                                        numberAttr(parser, "r", 0f),
                                        Path.Direction.CW,
                                    )
                                }
                                else -> Path().apply {
                                    moveTo(numberAttr(parser, "x1", 0f), numberAttr(parser, "y1", 0f))
                                    lineTo(numberAttr(parser, "x2", 0f), numberAttr(parser, "y2", 0f))
                                }
                            }
                            if (path != null) {
                                if (style.fillEvenOdd) path.fillType = Path.FillType.EVEN_ODD
                                ops.add(
                                    SvgOp(
                                        path = path,
                                        fill = style.fill,
                                        fillAlpha = style.fillAlpha,
                                        stroke = style.stroke,
                                        strokeWidth = style.strokeWidth,
                                        strokeAlpha = style.strokeAlpha,
                                        cap = style.cap,
                                        join = style.join,
                                    ),
                                )
                            }
                        }
                    }
                    XmlPullParser.END_TAG -> {
                        val name = parser.name.lowercase()
                        if (name == "lineargradient") {
                            currentGradient?.let { grad ->
                                gradients[grad.id] = SvgGradient(
                                    grad.coords[0],
                                    grad.coords[1],
                                    grad.coords[2],
                                    grad.coords[3],
                                    grad.userSpace,
                                    grad.stops.toList(),
                                )
                            }
                            currentGradient = null
                        }
                        depth--
                    }
                }
                event = parser.next()
            }
            return SvgGraphic(viewBox, ops, gradients)
        } catch (_: Exception) {
            null
        }
    }

    private fun styleFrom(parser: XmlPullParser, parent: Inherited, monochrome: Boolean): Inherited {
        var style = parent
        parser.attr("fill")?.let { style = style.copy(fill = parsePaint(it, monochrome) ?: style.fill) }
        parser.attr("stroke")?.let { style = style.copy(stroke = parsePaint(it, monochrome) ?: style.stroke) }
        parser.attr("stroke-width")?.toFloatOrNull()?.let { style = style.copy(strokeWidth = it) }
        parser.attr("fill-opacity")?.let { parseFraction(it) }?.let { style = style.copy(fillAlpha = it) }
        parser.attr("stroke-opacity")?.let { parseFraction(it) }?.let { style = style.copy(strokeAlpha = it) }
        parser.attr("stroke-linecap")?.let {
            style = style.copy(
                cap = when (it) {
                    "round" -> Paint.Cap.ROUND
                    "square" -> Paint.Cap.SQUARE
                    else -> Paint.Cap.BUTT
                },
            )
        }
        parser.attr("stroke-linejoin")?.let {
            style = style.copy(
                join = when (it) {
                    "round" -> Paint.Join.ROUND
                    "bevel" -> Paint.Join.BEVEL
                    else -> Paint.Join.MITER
                },
            )
        }
        parser.attr("fill-rule")?.let { style = style.copy(fillEvenOdd = it == "evenodd") }
        return style
    }

    private fun XmlPullParser.attr(name: String): String? = getAttributeValue(null, name)

    private fun numberAttr(parser: XmlPullParser, name: String, fallback: Float): Float {
        val raw = parser.attr(name)?.trim() ?: return fallback
        return if (raw.endsWith("%")) {
            raw.dropLast(1).toFloatOrNull()?.div(100f) ?: fallback
        } else {
            raw.toFloatOrNull() ?: fallback
        }
    }

    private fun parseFraction(raw: String): Float {
        val value = raw.trim()
        return if (value.endsWith("%")) {
            (value.dropLast(1).toFloatOrNull() ?: 0f) / 100f
        } else {
            value.toFloatOrNull() ?: 0f
        }
    }

    private fun parsePaint(raw: String, monochrome: Boolean): PaintRef? {
        val value = raw.trim()
        val lower = value.lowercase()
        if (lower == "none" || lower == "transparent") return PaintRef.None
        if (lower == "currentcolor") return PaintRef.CurrentColor
        if (lower.startsWith("url(")) {
            val id = value.substringAfter('#').substringBefore(')')
            return PaintRef.Gradient(id)
        }
        if (monochrome && (lower == "#000" || lower == "#000000" || lower == "black")) {
            return PaintRef.CurrentColor
        }
        val color = parseColor(lower) ?: return null
        return PaintRef.Solid(color)
    }

    private fun parseColor(raw: String): Int? {
        val value = raw.trim().lowercase()
        return try {
            when {
                value.startsWith("#") -> {
                    val hex = value.drop(1)
                    when (hex.length) {
                        3 -> {
                            val r = hex[0].digitToInt(16) * 17
                            val g = hex[1].digitToInt(16) * 17
                            val b = hex[2].digitToInt(16) * 17
                            0xff000000.toInt() or (r shl 16) or (g shl 8) or b
                        }
                        4 -> {
                            val r = hex[0].digitToInt(16) * 17
                            val g = hex[1].digitToInt(16) * 17
                            val b = hex[2].digitToInt(16) * 17
                            val a = hex[3].digitToInt(16) * 17
                            (a shl 24) or (r shl 16) or (g shl 8) or b
                        }
                        6 -> 0xff000000.toInt() or hex.toInt(16)
                        8 -> hex.toLong(16).toInt()
                        else -> null
                    }
                }
                else -> android.graphics.Color.parseColor(value)
            }
        } catch (_: Exception) {
            null
        }
    }
}

fun DrawScope.drawSvg(graphic: SvgGraphic, tint: Color, strokeScale: Float = 1f) {
    val box = graphic.viewBox
    if (box.width() <= 0f || box.height() <= 0f) return
    val scale = minOf(size.width / box.width(), size.height / box.height())
    val dx = (size.width - box.width() * scale) / 2f - box.left * scale
    val dy = (size.height - box.height() * scale) / 2f - box.top * scale
    drawIntoCanvas { canvas ->
        val native = canvas.nativeCanvas
        val save = native.save()
        native.translate(dx, dy)
        native.scale(scale, scale)
        val paint = Paint().apply { isAntiAlias = true }
        val tintArgb = tint.toArgb()
        fun applyPaint(ref: PaintRef, alpha: Float, op: SvgOp, style: Paint.Style) {
            paint.reset()
            paint.isAntiAlias = true
            paint.style = style
            paint.strokeCap = op.cap
            paint.strokeJoin = op.join
            if (style == Paint.Style.STROKE) paint.strokeWidth = op.strokeWidth * strokeScale
            paint.alpha = (alpha.coerceIn(0f, 1f) * 255f).toInt()
            when (ref) {
                PaintRef.CurrentColor -> paint.color = tintArgb
                is PaintRef.Solid -> paint.color = ref.color
                is PaintRef.Gradient -> {
                    val gradient = graphic.gradients[ref.id]
                    if (gradient != null && gradient.stops.size >= 2) {
                        val colors = gradient.stops.map { it.color }.toIntArray()
                        val alphas = gradient.stops.map { it.alpha }.toFloatArray()
                        val positions = gradient.stops.map { it.offset }.toFloatArray()
                        val bounds = RectF()
                        op.path.computeBounds(bounds, true)
                        val x1: Float
                        val y1: Float
                        val x2: Float
                        val y2: Float
                        if (gradient.userSpace) {
                            x1 = gradient.x1; y1 = gradient.y1; x2 = gradient.x2; y2 = gradient.y2
                        } else {
                            x1 = bounds.left + gradient.x1 * bounds.width()
                            y1 = bounds.top + gradient.y1 * bounds.height()
                            x2 = bounds.left + gradient.x2 * bounds.width()
                            y2 = bounds.top + gradient.y2 * bounds.height()
                        }
                        // Fold stop-opacity into the shader colors by drawing with alpha per stop.
                        val argb = IntArray(colors.size) { index ->
                            val c = colors[index]
                            val baseAlpha = (c ushr 24) and 0xff
                            val a = (baseAlpha * alphas[index]).toInt().coerceIn(0, 255)
                            (a shl 24) or (c and 0x00ffffff)
                        }
                        paint.shader = LinearGradient(
                            x1, y1, x2, y2, argb, positions, Shader.TileMode.CLAMP,
                        )
                        paint.alpha = (alpha.coerceIn(0f, 1f) * 255f).toInt()
                    } else {
                        paint.color = tintArgb
                    }
                }
                PaintRef.None -> Unit
            }
        }
        for (op in graphic.ops) {
            if (op.fill != PaintRef.None) {
                applyPaint(op.fill, op.fillAlpha, op, Paint.Style.FILL)
                native.drawPath(op.path, paint)
            }
            if (op.stroke != PaintRef.None && op.strokeWidth > 0f) {
                applyPaint(op.stroke, op.strokeAlpha, op, Paint.Style.STROKE)
                native.drawPath(op.path, paint)
            }
        }
        native.restoreToCount(save)
    }
}
