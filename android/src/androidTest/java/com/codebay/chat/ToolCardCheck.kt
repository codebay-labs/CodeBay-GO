package com.codebay.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.ui.Alignment
import com.codebay.chat.ui.LocalPalette
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.verticalScroll
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.test.assertHasNoClickAction
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.unit.dp
import com.codebay.chat.core.MessageDto
import com.codebay.chat.core.Loc
import com.codebay.chat.core.ThemeMode
import com.codebay.chat.core.ToolDto
import com.codebay.chat.ui.AppAssets
import com.codebay.chat.ui.CodeBayTheme
import com.codebay.chat.ui.MessageEssentialToolStatus
import com.codebay.chat.ui.ToolGroup
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test

class ToolCardCheck {
    @get:Rule val rule = createComposeRule()

    @Test
    fun defaultFoldedPreservesEssentialOutcomesWithoutToolDetails() {
        val tools = listOf(
            ToolDto("Choose plan", "channel_question", "answered", output = "Option B", seq = 0),
            ToolDto("Run command", "execute", "failed", command = "hidden diagnostic command", output = "hidden tool output", seq = 1),
        )
        rule.setContent {
            AppAssets.init(LocalContext.current)
            CodeBayTheme(ThemeMode.Dark) {
                var expanded by remember { mutableStateOf(false) }
                Column(Modifier.fillMaxSize().background(LocalPalette.current.chatBg).verticalScroll(rememberScrollState())) {
                    MessageEssentialToolStatus(MessageDto(id = 8, status = "done", tools = tools))
                    ToolGroup(8, tools, expanded, { expanded = !expanded }, { _, _ -> })
                }
            }
        }
        rule.onNodeWithTag("input-receipt-8-0").assertIsDisplayed()
        rule.onNodeWithText("Option B").assertIsDisplayed()
        rule.onNodeWithTag("execution-error-8").assertIsDisplayed()
        rule.onNodeWithTag("tool-box").assertDoesNotExist()
        rule.onNodeWithText("hidden diagnostic command").assertDoesNotExist()
        rule.onNodeWithTag("tool-toggle").performClick()
        rule.onNodeWithTag("tool-box").assertIsDisplayed()
        rule.onNodeWithTag("tool-item-toggle-8-1").performScrollTo().performClick()
        rule.onNodeWithText("hidden tool output").performScrollTo().assertIsDisplayed()
    }

    @Test
    fun narrowMixedPhases() {
        val command = "ls " + "sample/".repeat(35)
        val output = (1..40).joinToString("\n") { "line $it" }
        val tools = listOf(
            ToolDto("README.md", "read", "completed", phaseIdx = 1, phase = "Files"),
            ToolDto("search", "search", "running", phaseIdx = 1),
            ToolDto("shell", "execute", "error", command = command, output = output, phaseIdx = 2, phase = "Checks"),
            ToolDto("notes.md", "edit", "pending", phaseIdx = 2),
            ToolDto("preview", "other", "canceled", phaseIdx = 2),
        )
        val copied = mutableListOf<String>()
        rule.setContent {
            AppAssets.init(LocalContext.current)
            CodeBayTheme(ThemeMode.Dark) {
                var expanded by remember { mutableStateOf(true) }
                Box(Modifier.fillMaxSize().background(LocalPalette.current.chatBg), contentAlignment = Alignment.Center) {
                    Box(Modifier.width(248.dp).verticalScroll(rememberScrollState())) {
                        ToolGroup(7, tools, expanded, { expanded = !expanded }, { text, _ -> copied.add(text) })
                    }
                }
            }
        }
        rule.onNodeWithTag("tool-item-toggle-7-0").assertHasNoClickAction()
        rule.onNodeWithText(Loc.t("执行中", "Running"), substring = true).assertIsDisplayed()
        rule.onNodeWithText(Loc.t("已取消", "Canceled"), substring = true).performScrollTo().assertIsDisplayed()
        rule.onNodeWithTag("tool-item-toggle-7-2").performScrollTo().performClick()
        rule.onNodeWithTag("tool-copy-cmd-7-2").performScrollTo().performClick()
        rule.onNodeWithTag("tool-copy-out-7-2").performScrollTo().performClick()
        rule.runOnIdle { assertEquals(listOf(command, output), copied) }
        rule.onNodeWithTag("tool-item-toggle-7-2").performScrollTo().performClick()
        rule.onNodeWithTag("tool-output").assertDoesNotExist()
        rule.onNodeWithTag("tool-toggle").performScrollTo().performClick()
        rule.onNodeWithTag("tool-box").assertDoesNotExist()
    }
}
