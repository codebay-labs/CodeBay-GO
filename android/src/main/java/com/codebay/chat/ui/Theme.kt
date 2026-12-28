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
    bg = Color(0xFFFFFFFF),
    grouped = Color(0xFFF5F6F7),
    surface = Color(0xFFFFFFFF),
    surface2 = Color(0xFFF2F3F5),
    text = Color(0xFF1F2329),
    text2 = Color(0xFF51565D),
    text3 = Color(0xFF8F959E),
    line = Color(0xFFE5E6EB),
    hairline = Color(0xFFF0F1F3),
    primary = Color(0xFF3370FF),
    primaryPress = Color(0xFF245BDB),
    primarySoft = Color(0xFFEAF1FF),
    onPrimary = Color(0xFFFFFFFF),
    green = Color(0xFF2FA36B),
    greenSoft = Color(0xFFE8F7EE),
    red = Color(0xFFF54A45),
    redSoft = Color(0xFFFFF0EF),
    mention = Color(0xFF3370FF),
    bubbleOther = Color(0xFFFFFFFF),
    bubbleMe = Color(0xFF3370FF),
    bubbleMeText = Color(0xFFFFFFFF),
    chatBg = Color(0xFFF5F6F7),
    composerBg = Color(0xFFFFFFFF),
    warning = Color(0xFFE37318),
    warningSoft = Color(0xFFFFF3E8),
    scrim = Color(0x6B111827),
)

val DarkPalette = Palette(
    dark = true,
    bg = Color(0xFF131418),
    grouped = Color(0xFF131418),
    surface = Color(0xFF1C1E23),
    surface2 = Color(0xFF262930),
    text = Color(0xFFF0F1F3),
    text2 = Color(0xFFC1C5CC),
    text3 = Color(0xFF868C96),
    line = Color(0xFF2E323A),
    hairline = Color(0xFF252830),
    primary = Color(0xFF4C8DFF),
    primaryPress = Color(0xFF3B76E0),
    primarySoft = Color(0x294C8DFF),
    onPrimary = Color(0xFFFFFFFF),
    green = Color(0xFF4CC38A),
    greenSoft = Color(0x244CC38A),
    red = Color(0xFFFF6B66),
    redSoft = Color(0x24FF6B66),
    mention = Color(0xFF8FB4FF),
    bubbleOther = Color(0xFF23262D),
    bubbleMe = Color(0xFF2F62D8),
    bubbleMeText = Color(0xFFFFFFFF),
    chatBg = Color(0xFF131418),
    composerBg = Color(0xFF1A1C21),
    warning = Color(0xFFF0A35C),
    warningSoft = Color(0x24F0A35C),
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
            background = palette.bg,
            surface = palette.surface,
            onSurface = palette.text,
            onBackground = palette.text,
        )
    } else {
        lightColorScheme(
            primary = palette.primary,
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
