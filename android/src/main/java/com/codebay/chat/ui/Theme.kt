package com.codebay.chat.ui

import androidx.compose.foundation.isSystemInDarkTheme
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.darkColorScheme
import androidx.compose.material3.lightColorScheme
import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import com.codebay.chat.core.ThemeMode

data class Palette(
    val dark: Boolean,
    val bg: Color,
    val grouped: Color,
    val surface: Color,
    val surface2: Color,
    val text: Color,
    val text2: Color,
    val text3: Color,
    val line: Color,
    val hairline: Color,
    val primary: Color,
    val primaryPress: Color,
    val primarySoft: Color,
    val onPrimary: Color,
    val green: Color,
    val greenSoft: Color,
    val red: Color,
    val redSoft: Color,
    val mention: Color,
    val bubbleOther: Color,
    val bubbleMe: Color,
    val bubbleMeText: Color,
    val chatBg: Color,
    val composerBg: Color,
    val warning: Color,
    val warningSoft: Color,
    val scrim: Color,
)

val LightPalette = Palette(
    dark = false,
    bg = Color(0xFFF7F9F5),
    grouped = Color(0xFFF7F9F5),
    surface = Color(0xFFE8EEE7),
    surface2 = Color(0xFFDDE7DF),
    text = Color(0xFF1B2621),
    text2 = Color(0xFF547066),
    text3 = Color(0xFF64796F),
    line = Color(0xFFD8E2DC),
    hairline = Color(0xFFD8E2DC),
    primary = Color(0xFF285E3A),
    primaryPress = Color(0xFF1E492C),
    primarySoft = Color(0xFFDDEBDD),
    onPrimary = Color(0xFFFFFFFF),
    green = Color(0xFF28774A),
    greenSoft = Color(0xFFDCEADC),
    red = Color(0xFFC93F40),
    redSoft = Color(0xFFF9E5E5),
    mention = Color(0xFF285E3A),
    bubbleOther = Color(0xFFE8EEE7),
    bubbleMe = Color(0xFF285E3A),
    bubbleMeText = Color(0xFFFFFFFF),
    chatBg = Color(0xFFF7F9F5),
    composerBg = Color(0xFFE8EEE7),
    warning = Color(0xFF986719),
    warningSoft = Color(0xFFF3EBD8),
    scrim = Color(0x47101018),
)

val DarkPalette = Palette(
    dark = true,
    bg = Color(0xFF101515),
    grouped = Color(0xFF101515),
    surface = Color(0xFF1C2424),
    surface2 = Color(0xFF26302F),
    text = Color(0xFFF4F8F7),
    text2 = Color(0xFFA3B0AE),
    text3 = Color(0xFF81928F),
    line = Color(0xFF2B3333),
    hairline = Color(0xFF2B3333),
    primary = Color(0xFFCBFA76),
    primaryPress = Color(0xFFAEDD61),
    primarySoft = Color(0xFF283B2B),
    onPrimary = Color(0xFF162214),
    green = Color(0xFFAEF172),
    greenSoft = Color(0xFF283B2B),
    red = Color(0xFFFF7776),
    redSoft = Color(0xFF46292A),
    mention = Color(0xFFCBFA76),
    bubbleOther = Color(0xFF1C2424),
    bubbleMe = Color(0xFFCBFA76),
    bubbleMeText = Color(0xFF162214),
    chatBg = Color(0xFF101515),
    composerBg = Color(0xFF1C2424),
    warning = Color(0xFFF4C978),
    warningSoft = Color(0xFF40382A),
    scrim = Color(0x9E000000),
)

val LocalPalette = staticCompositionLocalOf { LightPalette }

fun ThemeMode.isDark(systemDark: Boolean): Boolean = when (this) {
    ThemeMode.System -> systemDark
    ThemeMode.Light -> false
    ThemeMode.Dark -> true
}

@Composable
fun CodeBayTheme(mode: ThemeMode, content: @Composable () -> Unit) {
    val dark = mode.isDark(isSystemInDarkTheme())
    val palette = if (dark) DarkPalette else LightPalette
    val scheme = if (dark) {
        darkColorScheme(
            primary = palette.primary,
            onPrimary = palette.onPrimary,
            background = palette.bg,
            surface = palette.surface,
            onSurface = palette.text,
            onBackground = palette.text,
        )
    } else {
        lightColorScheme(
            primary = palette.primary,
            onPrimary = palette.onPrimary,
            background = palette.bg,
            surface = palette.surface,
            onSurface = palette.text,
            onBackground = palette.text,
        )
    }
    CompositionLocalProvider(
        LocalPalette provides palette,
        androidx.compose.material3.LocalContentColor provides palette.text,
    ) {
        MaterialTheme(colorScheme = scheme, content = content)
    }
}
