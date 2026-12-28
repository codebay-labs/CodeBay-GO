package com.codebay.chat.ui

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Color
import android.net.Uri
import com.codebay.chat.core.DraftImage
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.ByteArrayOutputStream
import java.util.Base64

private const val MAX_IMAGE_SIDE = 1280
private const val MAX_INPUT_BYTES = 12 * 1024 * 1024
private const val MAX_OUTPUT_BYTES = 460_000

suspend fun loadChatImage(context: Context, uri: Uri): Result<DraftImage> = withContext(Dispatchers.IO) {
    runCatching {
        val resolver = context.contentResolver
        val bytes = resolver.openInputStream(uri)?.use { input ->
            val out = ByteArrayOutputStream()
            val buf = ByteArray(16 * 1024)
            while (true) {
                val n = input.read(buf)
                if (n < 0) break
                require(out.size() + n <= MAX_INPUT_BYTES) { "image too large" }
                out.write(buf, 0, n)
            }
            out.toByteArray()
        } ?: error("empty")
        require(bytes.isNotEmpty())
        val mime = (resolver.getType(uri) ?: "").lowercase()
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
        require(bounds.outWidth > 0 && bounds.outHeight > 0) { "decode" }
        val maxSide = maxOf(bounds.outWidth, bounds.outHeight)
        var sample = 1
        while (maxSide / (sample * 2) >= MAX_IMAGE_SIDE) sample *= 2
        val decoded = BitmapFactory.decodeByteArray(
            bytes, 0, bytes.size,
            BitmapFactory.Options().apply { inSampleSize = sample },
        ) ?: error("decode")
        val side = maxOf(decoded.width, decoded.height)
        val scaled = if (side > MAX_IMAGE_SIDE) {
            val scale = MAX_IMAGE_SIDE.toFloat() / side
            Bitmap.createScaledBitmap(
                decoded,
                maxOf(1, (decoded.width * scale).toInt()),
                maxOf(1, (decoded.height * scale).toInt()),
                true,
            )
        } else decoded
        if (mime in setOf("image/png", "image/jpeg") && bytes.size <= 350_000 &&
            maxOf(scaled.width, scaled.height) <= MAX_IMAGE_SIDE
        ) {
            return@runCatching DraftImage(
                name = "image",
                mimeType = mime,
                data = Base64.getEncoder().encodeToString(bytes),
            )
        }
        var quality = 82
        var outBytes: ByteArray
        while (true) {
            val flat = Bitmap.createBitmap(scaled.width, scaled.height, Bitmap.Config.ARGB_8888)
            val canvas = Canvas(flat)
            canvas.drawColor(Color.WHITE)
            canvas.drawBitmap(scaled, 0f, 0f, null)
            val out = ByteArrayOutputStream()
            flat.compress(Bitmap.CompressFormat.JPEG, quality, out)
            outBytes = out.toByteArray()
            if (outBytes.size <= MAX_OUTPUT_BYTES || quality <= 45) break
            quality -= 10
        }
        require(outBytes.size <= MAX_OUTPUT_BYTES) { "image too large" }
        DraftImage(
            name = "image",
            mimeType = "image/jpeg",
            data = Base64.getEncoder().encodeToString(outBytes),
        )
    }
}
