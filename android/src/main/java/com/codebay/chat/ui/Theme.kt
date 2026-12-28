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
    grouped = Color(0xFFF4F4F7),
    surface = Color(0xFFFFFFFF),
    surface2 = Color(0xFFF2F2F6),
    text = Color(0xFF101014),
    text2 = Color(0xFF505058),
    text3 = Color(0xFF707078),
    line = Color(0xFFDADAE0),
    hairline = Color(0xFFE7E7EC),
    primary = Color(0xFF007AFF),
    primaryPress = Color(0xFF0062CE),
    primarySoft = Color(0xFFEAF3FF),
    onPrimary = Color(0xFFFFFFFF),
    green = Color(0xFF24AD57),
    greenSoft = Color(0xFFE8F7EE),
    red = Color(0xFFFF3B30),
    redSoft = Color(0xFFFFF0EF),
    mention = Color(0xFF007AFF),
    bubbleOther = Color(0xFFFFFFFF),
    bubbleMe = Color(0xFFE1EFFF),
    bubbleMeText = Color(0xFF132C49),
    chatBg = Color(0xFFF4F4F7),
    composerBg = Color(0xFFFFFFFF),
    warning = Color(0xFFE37318),
    warningSoft = Color(0xFFFFF3E8),
    scrim = Color(0x47101018),
)

val DarkPalette = Palette(
    dark = true,
    bg = Color(0xFF0A0A0C),
    grouped = Color(0xFF0A0A0C),
    surface = Color(0xFF1C1C1E),
    surface2 = Color(0xFF2C2C2E),
    text = Color(0xFFE7E7EC),
    text2 = Color(0xFFC1C5CC),
    text3 = Color(0xFF868C96),
    line = Color(0xFF2E323A),
    hairline = Color(0xFF252830),
    primary = Color(0xFF409CFF),
    primaryPress = Color(0xFF3B76E0),
    primarySoft = Color(0x29409CFF),
    onPrimary = Color(0xFFFFFFFF),
    green = Color(0xFF4CC38A),
    greenSoft = Color(0x244CC38A),
    red = Color(0xFFFF6B66),
    redSoft = Color(0x24FF6B66),
    mention = Color(0xFF8FB4FF),
    bubbleOther = Color(0xFF242426),
    bubbleMe = Color(0xFF193758),
    bubbleMeText = Color(0xFFFFFFFF),
    chatBg = Color(0xFF0A0A0C),
    composerBg = Color(0xFF171719),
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
