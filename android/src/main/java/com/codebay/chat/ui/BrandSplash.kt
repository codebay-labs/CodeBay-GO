package com.codebay.chat.ui

import androidx.compose.animation.core.StartOffset
import androidx.compose.animation.core.StartOffsetType
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.keyframes
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.safeDrawing
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.withFrameNanos
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.alpha
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.layout.ContentScale
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.res.painterResource
import androidx.compose.ui.semantics.ProgressBarRangeInfo
import androidx.compose.ui.semantics.progressBarRangeInfo
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.dp
import com.codebay.chat.R

internal const val BRAND_SPLASH_MIN_MILLIS = 1200L

private val nightSplashBackground = Color(0xFF101515)
private val loadingColors = listOf(Color(0xFFCBFA76), Color(0xFF9DBA60), Color(0xFF627840))

/**
 * Show the approved branding before expensive local state restoration, then
 * start local initialization immediately after the splash has drawn. Keep
 * the branding visible for a minimum of 1.2 seconds, overlapping initialization
 * rather than adding a fixed delay afterward. No network/pairing dependency.
 */
@Composable
internal fun <T : Any> BrandStartup(initialize: () -> T, content: @Composable (T) -> Unit) {
    var initialized by remember { mutableStateOf<T?>(null) }
    val latestInitialize by rememberUpdatedState(initialize)
    val ready = initialized
    if (ready == null) {
        BrandSplash()
        LaunchedEffect(Unit) {
            // The first frame callback runs before drawing; the next one
            // guarantees the branding had a frame to paint before initialize().
            withFrameNanos {}
            val firstPaintedFrame = withFrameNanos { it }
            val result = latestInitialize()
            val earliestTransition = firstPaintedFrame + BRAND_SPLASH_MIN_MILLIS * 1_000_000L
            while (withFrameNanos { it } < earliestTransition) {
                // The loading animation keeps drawing during the minimum hold.
            }
            initialized = result
        }
    } else {
        content(ready)
    }
}

@Composable
internal fun BrandSplash() {
    Box(Modifier.fillMaxSize().background(nightSplashBackground).testTag("brand-splash")) {
        BoxWithConstraints(Modifier.fillMaxSize().windowInsetsPadding(WindowInsets.safeDrawing)) {
            // Preserve the approved Night artwork's aspect ratio and center it
            // on the same dark surface used by the rest of the app.
            val scale = minOf(maxWidth.value / 934f, maxHeight.value / 1684f)
            Image(
                painterResource(R.drawable.brand_splash_art),
                contentDescription = "CodeBay. You’re the captain. AI is your crew.",
                modifier = Modifier
                    .align(Alignment.Center)
                    .size((934f * scale).dp, (1684f * scale).dp)
                    .testTag("brand-splash-art"),
                contentScale = ContentScale.Fit,
            )
            LoadingDots(
                scale = scale,
                modifier = Modifier
                    .align(Alignment.Center)
                    .offset(y = (526f * scale).dp),
            )
        }
    }
}

@Composable
private fun LoadingDots(scale: Float, modifier: Modifier = Modifier) {
    val transition = rememberInfiniteTransition(label = "brand-loading")
    Row(
        modifier = modifier
            .testTag("brand-splash-loading")
            .semantics { progressBarRangeInfo = ProgressBarRangeInfo.Indeterminate },
        horizontalArrangement = Arrangement.spacedBy((25f * scale).dp),
        verticalAlignment = Alignment.CenterVertically,
    ) {
        loadingColors.forEachIndexed { index, color ->
            val opacity by transition.animateFloat(
                initialValue = 1f,
                targetValue = 1f,
                animationSpec = infiniteRepeatable(
                    animation = keyframes {
                        durationMillis = 1200
                        1f at 0
                        0.52f at 400
                        1f at 850
                        1f at 1200
                    },
                    initialStartOffset = StartOffset(index * 180, StartOffsetType.FastForward),
                ),
                label = "dot-$index",
            )
            Box(
                Modifier
                    .size((16f * scale).dp)
                    .alpha(opacity)
                    .background(color, CircleShape),
            )
        }
    }
}
