package com.codebay.chat.ui

import android.content.Context
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.graphics.Canvas
import android.graphics.Color
import android.graphics.Rect
import android.net.Uri
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.withContext
import java.io.ByteArrayOutputStream
import java.util.Base64

private const val AVATAR_SIDE = 160
private const val AVATAR_MAX_INPUT_BYTES = 12 * 1024 * 1024
private const val AVATAR_MAX_BASE64_BYTES = 128 * 1024

/**
 * Loads, center-crops to a square, scales to 160x160 JPEG, and encodes as
 * `photo:<base64>` matching chatbridge's strict `safeAvatar` validator.
 */
suspend fun loadAvatarPhoto(context: Context, uri: Uri): Result<String> = withContext(Dispatchers.IO) {
    runCatching {
        val resolver = context.contentResolver
        val bytes = resolver.openInputStream(uri)?.use { input ->
            val out = ByteArrayOutputStream()
            val buf = ByteArray(16 * 1024)
            while (true) {
                val n = input.read(buf)
                if (n < 0) break
                require(out.size() + n <= AVATAR_MAX_INPUT_BYTES) { "avatar too large" }
                out.write(buf, 0, n)
            }
            out.toByteArray()
        } ?: error("empty")
        require(bytes.isNotEmpty())
        val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeByteArray(bytes, 0, bytes.size, bounds)
        require(bounds.outWidth > 0 && bounds.outHeight > 0) { "decode" }
        val minSide = minOf(bounds.outWidth, bounds.outHeight)
        var sample = 1
        while (minSide / (sample * 2) >= AVATAR_SIDE * 2) sample *= 2
        val decoded = BitmapFactory.decodeByteArray(
            bytes,
            0,
            bytes.size,
            BitmapFactory.Options().apply { inSampleSize = sample },
        ) ?: error("decode")
        val cropSide = minOf(decoded.width, decoded.height)
        val left = (decoded.width - cropSide) / 2
        val top = (decoded.height - cropSide) / 2
        val square = Bitmap.createBitmap(AVATAR_SIDE, AVATAR_SIDE, Bitmap.Config.ARGB_8888)
        val canvas = Canvas(square)
        canvas.drawColor(Color.WHITE)
        canvas.drawBitmap(
            decoded,
            Rect(left, top, left + cropSide, top + cropSide),
            Rect(0, 0, AVATAR_SIDE, AVATAR_SIDE),
            null,
        )
        var quality = 88
        var encoded = ""
        while (true) {
            val out = ByteArrayOutputStream()
            square.compress(Bitmap.CompressFormat.JPEG, quality, out)
            val candidate = Base64.getEncoder().encodeToString(out.toByteArray())
            if (candidate.length <= AVATAR_MAX_BASE64_BYTES || quality <= 45) {
                encoded = candidate
                break
            }
            quality -= 10
        }
        require(encoded.isNotEmpty() && encoded.length <= AVATAR_MAX_BASE64_BYTES) { "avatar too large" }
        "photo:$encoded"
    }
}
