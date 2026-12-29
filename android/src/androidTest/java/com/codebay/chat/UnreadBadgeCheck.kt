package com.codebay.chat

import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.padding
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.unit.Density
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.test.ext.junit.runners.AndroidJUnit4
import com.codebay.chat.ui.UnreadBadge
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class UnreadBadgeCheck {
    @get:Rule
    val rule = createComposeRule()

    private val counts = listOf(1, 9, 10, 99, 100)

    private fun assertGeometry(tagOf: (Int) -> String) {
        val d = rule.density.density
        for (count in counts) {
            val badge = rule.onNodeWithTag(tagOf(count)).fetchSemanticsNode().boundsInRoot
            val message = "count=$count size=${badge.width / d}x${badge.height / d}dp"
            check(badge.width >= badge.height - 0.5f) { "stretched vertically: $message" }
            if (count < 10) {
                check(kotlin.math.abs(badge.width - badge.height) <= 1f) { "single digit not circular: $message" }
            } else {
                check(badge.width > badge.height) { "multi digit not capsule: $message" }
            }
        }
    }

    @Test
    fun badgeGeometryAtDefaultFontScale() {
        rule.setContent {
            Row(Modifier.padding(8.dp), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                for (count in counts) {
                    UnreadBadge(
                        count = count,
                        size = 18.dp,
                        fontSize = 11.sp,
                        background = Color.Red,
                        contentColor = Color.White,
                        modifier = Modifier.testTag("badge-$count"),
                    )
                }
            }
        }
        assertGeometry { "badge-$it" }
    }

    @Test
    fun badgeGeometryWithEnlargedFont() {
        rule.setContent {
            val density = LocalDensity.current
            CompositionLocalProvider(LocalDensity provides Density(density.density, fontScale = 2f)) {
                Row(Modifier.padding(8.dp), horizontalArrangement = Arrangement.spacedBy(4.dp)) {
                    for (count in counts) {
                        UnreadBadge(
                            count = count,
                            size = 18.dp,
                            fontSize = 11.sp,
                            background = Color.Red,
                            contentColor = Color.White,
                            modifier = Modifier.testTag("badge-$count"),
                        )
                    }
                }
            }
        }
        assertGeometry { "badge-$it" }
    }
}
