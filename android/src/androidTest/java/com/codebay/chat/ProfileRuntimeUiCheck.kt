package com.codebay.chat

import androidx.compose.foundation.background
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.assertHasClickAction
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.assertIsNotSelected
import androidx.compose.ui.test.assertIsSelected
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.test.ext.junit.runners.AndroidJUnit4
import com.codebay.chat.core.Loc
import com.codebay.chat.core.ChatUiState
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.GroupDto
import com.codebay.chat.core.PageState
import com.codebay.chat.core.Screen
import com.codebay.chat.core.SessionStore
import com.codebay.chat.core.SavedSession
import com.codebay.chat.ui.GroupScreen
import com.codebay.chat.ui.OverlayHost
import com.codebay.chat.ui.RuntimeOverlayHost
import android.content.Context
import com.codebay.chat.core.MemberView
import com.codebay.chat.core.Route
import com.codebay.chat.core.RuntimeMemberDto
import com.codebay.chat.core.RuntimeTopicDto
import com.codebay.chat.core.RuntimeUiState
import com.codebay.chat.core.RuntimeSnapshotDto
import com.codebay.chat.ui.Avatar
import com.codebay.chat.ui.SegTabs
import androidx.compose.ui.unit.dp
import com.codebay.chat.core.ThemeMode
import com.codebay.chat.ui.AppAssets
import com.codebay.chat.ui.CodeBayTheme
import com.codebay.chat.ui.IosSegmented
import com.codebay.chat.ui.LocalPalette
import com.codebay.chat.ui.NavBar
import com.codebay.chat.ui.ProfileMoreActionsSheet
import com.codebay.chat.ui.RuntimeStatusChip
import org.junit.Assert.assertEquals
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith

@RunWith(AndroidJUnit4::class)
class ProfileRuntimeUiCheck {
    @get:Rule
    val rule = createComposeRule()

    @Test
    fun groupScreenHasNoStatusCardAndMoreMenuOpensRuntimeControls() {
        val route = Route("g1", "main")
        val member = MemberView(key = "g1:m1", group = "g1", id = "m1", name = "Agent", host = "dev-server")
        val initial = ChatUiState(
            screen = Screen.Group, groupId = "g1", inboxLoaded = true,
            groups = listOf(GroupDto(id = "g1", name = "Sample group", memberKeys = listOf(member.key))),
            members = mapOf(member.key to member), memberList = listOf(member),
            routes = mapOf("group:g1" to route),
            pages = mapOf("group:g1" to PageState(loaded = true)),
            runtime = RuntimeUiState(snapshots = mapOf("g1" to RuntimeSnapshotDto(topics = mapOf(
                "main" to RuntimeTopicDto(members = mapOf("m1" to RuntimeMemberDto(state = "error"))),
            )))),
        )
        rule.setContent {
            val context = LocalContext.current
            AppAssets.init(context)
            val vm = remember {
                // The runtime menu refreshes its data. A missing session makes the
                // fixture correctly transition to Unauthorized, not a UI failure.
                val sessions = object : SessionStore {
                    override fun save(endpoint: String, token: String, tlsFingerprint: String?) = false
                    override fun load() = SavedSession("https://relay.example.com/r/device-12345678", "a".repeat(64), "b".repeat(64))
                    override fun clear() = Unit
                }
                val transport = com.codebay.chat.core.ChatTransport { _, action, _ ->
                    com.codebay.chat.core.Json.parse(when (action) {
                        "runtime" -> """{"group_id":"g1","topics":{"main":{"members":{"m1":{"state":"error"}}}}}"""
                        "inbox" -> """{"groups":[{"id":"g1","kind":"group","name":"Sample group","members":[{"id":"m1","name":"Agent","remote":"dev-server","enabled":true}]}],"topics":{"g1":[{"id":"main","title":"Main","is_main":true}]},"previews":{}}"""
                        else -> """{}"""
                    })
                }
                val noPairing = object : com.codebay.chat.core.PairingOperations {
                    override fun pairQr(qr: String, proof: PairingProof?): Bridge = error("Fixture must not pair")
                    override fun pairLan(endpoint: String, password: String, fingerprint: String, proof: PairingProof?): Bridge = error("Fixture must not pair")
                }
                ChatViewModel(context.getSharedPreferences("group_layout_fixture", Context.MODE_PRIVATE), sessions,
                    null, null, null, null, com.codebay.chat.core.HttpUpdateClient(), transport, noPairing,
                    null, kotlinx.coroutines.Dispatchers.Default, null).also { it.updateMemberState { initial } }
            }
            CodeBayTheme(ThemeMode.Light) {
                Box(Modifier.fillMaxSize()) {
                    GroupScreen(vm.state, vm)
                    OverlayHost(vm.state, vm)
                    RuntimeOverlayHost(vm.state, vm)
                }
            }
        }
        rule.onNodeWithText("Sample group").assertIsDisplayed()
        rule.onAllNodesWithTag("runtime-status", useUnmergedTree = true).assertCountEquals(0)
        rule.onAllNodesWithTag("runtime-bar", useUnmergedTree = true).assertCountEquals(0)
        rule.onNodeWithContentDescription(Loc.t("更多", "More")).performClick()
        rule.onNodeWithTag("group-runtime-menu").assertIsDisplayed().performClick()
        rule.onNodeWithTag("runtime-pause").assertIsDisplayed()
    }

    @Test
    fun groupTabsUseNightPillsAndRetainActualTopicCount() {
        rule.setContent {
            AppAssets.init(LocalContext.current)
            CodeBayTheme(ThemeMode.Dark) {
                var selected by remember { mutableStateOf("messages") }
                SegTabs(selected, 18) { selected = it }
            }
        }
        rule.onNodeWithTag("seg-messages").assertIsSelected()
        rule.onNodeWithTag("seg-topics").assertIsNotSelected()
        rule.onNodeWithText("18").assertIsDisplayed()
        rule.onAllNodesWithTag("group-tab-indicator", useUnmergedTree = true).assertCountEquals(1)
        rule.onNodeWithTag("seg-topics").performClick()
        rule.onNodeWithTag("seg-topics").assertIsSelected()
        rule.onNodeWithTag("seg-messages").assertIsNotSelected()
        rule.onAllNodesWithTag("group-tab-indicator", useUnmergedTree = true).assertCountEquals(1)
    }

    @Test
    fun currentGroupMemberOnlyShowsItsOwnErrorDot() {
        val bad = MemberView(key = "g1:m1", group = "g1", id = "m1", name = "Agent A")
        val good = MemberView(key = "g1:m2", group = "g1", id = "m2", name = "Agent B")
        val route = Route("g1", "main")
        val state = ChatUiState(runtime = RuntimeUiState(snapshots = mapOf(
            "g1" to RuntimeSnapshotDto(topics = mapOf(
                "main" to RuntimeTopicDto(members = mapOf("m1" to RuntimeMemberDto(state = "error"))),
                "other" to RuntimeTopicDto(members = mapOf("m2" to RuntimeMemberDto(state = "error"))),
            )),
        )))
        rule.setContent {
            AppAssets.init(LocalContext.current)
            CodeBayTheme(ThemeMode.Light) {
                Column {
                    Avatar("dm", bad.key, 32.dp, state, modelOverride = bad, runtimeRoute = route)
                    Avatar("dm", bad.key, 17.dp, state, modelOverride = bad, runtimeRoute = route)
                    Avatar("dm", good.key, 32.dp, state, modelOverride = good, runtimeRoute = route)
                }
            }
        }
        rule.onAllNodesWithTag("avatar-runtime-m1", useUnmergedTree = true).assertCountEquals(2)
        rule.onAllNodesWithTag("avatar-runtime-m2", useUnmergedTree = true).assertCountEquals(0)
    }

    @Test
    fun segmentedControlKeepsSinglePillDuringRapidSwitching() {
        rule.setContent {
            AppAssets.init(LocalContext.current)
            CodeBayTheme(ThemeMode.Light) {
                var selected by remember { mutableStateOf("environment") }
                Box(Modifier.fillMaxSize().background(LocalPalette.current.grouped)) {
                    IosSegmented(
                        options = listOf(
                            "environment" to Loc.t("环境与引擎", "Environment"),
                            "identity" to Loc.t("身份与工种", "Identity"),
                            "duties" to Loc.t("职责与技能", "Duties"),
                        ),
                        selectedKey = selected,
                        onSelect = { selected = it },
                        tagFor = { "segment-$it" },
                    )
                }
            }
        }
        rule.waitForIdle()
        rule.onNodeWithTag("segment-environment").assertIsSelected()
        rule.onAllNodesWithTag("ios-segmented-pill", useUnmergedTree = true).assertCountEquals(1)

        rule.mainClock.autoAdvance = false
        try {
            rule.onNodeWithTag("segment-identity").performClick()
            rule.mainClock.advanceTimeBy(90)
            rule.onNodeWithTag("segment-identity").assertIsSelected()
            rule.onNodeWithTag("segment-environment").assertIsNotSelected()
            rule.onAllNodesWithTag("ios-segmented-pill", useUnmergedTree = true).assertCountEquals(1)

            rule.onNodeWithTag("segment-duties").performClick()
            rule.mainClock.advanceTimeBy(16)
            rule.onAllNodesWithTag("ios-segmented-pill", useUnmergedTree = true).assertCountEquals(1)
            rule.onNodeWithTag("segment-environment").performClick()
            rule.mainClock.advanceTimeBy(16)
            rule.onAllNodesWithTag("ios-segmented-pill", useUnmergedTree = true).assertCountEquals(1)

            rule.mainClock.advanceTimeBy(320)
            rule.onNodeWithTag("segment-environment").assertIsSelected()
            rule.onNodeWithTag("segment-duties").assertIsNotSelected()
            rule.onAllNodesWithTag("ios-segmented-pill", useUnmergedTree = true).assertCountEquals(1)
        } finally {
            rule.mainClock.autoAdvance = true
        }
    }

    @Test
    fun segmentedInstancesStayIndependent() {
        rule.setContent {
            AppAssets.init(LocalContext.current)
            CodeBayTheme(ThemeMode.Dark) {
                var first by remember { mutableStateOf("a") }
                var second by remember { mutableStateOf("x") }
                Column(Modifier.fillMaxSize().background(LocalPalette.current.grouped)) {
                    IosSegmented(
                        options = listOf("a" to "A", "b" to "B"),
                        selectedKey = first,
                        onSelect = { first = it },
                        tagFor = { "first-$it" },
                    )
                    IosSegmented(
                        options = listOf("x" to "X", "y" to "Y"),
                        selectedKey = second,
                        onSelect = { second = it },
                        tagFor = { "second-$it" },
                    )
                }
            }
        }
        rule.waitForIdle()
        rule.onNodeWithTag("first-b").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("first-b").assertIsSelected()
        rule.onNodeWithTag("second-x").assertIsSelected()
        rule.onAllNodesWithTag("ios-segmented-pill", useUnmergedTree = true).assertCountEquals(2)
    }

    @Test
    fun profileMoreActionsSheetKeepsActionsAndClose() {
        val events = mutableListOf<String>()
        rule.setContent {
            AppAssets.init(LocalContext.current)
            CodeBayTheme(ThemeMode.Light) {
                Box(Modifier.fillMaxSize().background(LocalPalette.current.grouped)) {
                    ProfileMoreActionsSheet(
                        hasDmMember = true,
                        onDismiss = { events += "dismiss" },
                        onDuplicate = { events += "duplicate" },
                        onJoinGroup = { events += "join" },
                        onResetDm = { events += "reset-dm" },
                        onDelete = { events += "delete" },
                    )
                }
            }
        }
        rule.waitForIdle()
        rule.onNodeWithTag("profile-more-duplicate").performClick()
        rule.onNodeWithTag("profile-more-join-group").performClick()
        rule.onNodeWithTag("profile-more-reset-dm").performClick()
        rule.onNodeWithTag("profile-more-delete").performClick()
        rule.onNodeWithContentDescription(Loc.t("关闭", "Close")).performClick()
        rule.runOnIdle {
            assertEquals(listOf("duplicate", "join", "reset-dm", "delete", "dismiss"), events)
        }
    }

    @Test
    fun profileMoreActionsSheetHidesResetWhenNoDmMember() {
        rule.setContent {
            AppAssets.init(LocalContext.current)
            CodeBayTheme(ThemeMode.Light) {
                Box(Modifier.fillMaxSize().background(LocalPalette.current.grouped)) {
                    ProfileMoreActionsSheet(
                        hasDmMember = false,
                        onDismiss = {},
                        onDuplicate = {},
                        onJoinGroup = {},
                        onResetDm = {},
                        onDelete = {},
                    )
                }
            }
        }
        rule.waitForIdle()
        rule.onNodeWithTag("profile-more-duplicate").assertIsDisplayed()
        rule.onNodeWithTag("profile-more-join-group").assertIsDisplayed()
        rule.onNodeWithTag("profile-more-delete").assertIsDisplayed()
        rule.onAllNodesWithTag("profile-more-reset-dm").assertCountEquals(0)
    }

    @Test
    fun runtimeStatusChipFitsLongDarkHeaderAndStaysClickable() {
        var clicks = 0
        val title = Loc.t("跨端协作开发负责人 Alexander Chen", "Cross-platform lead Alexander Chen")
        val subtitle = "3 ${Loc.t("位成员 · ", "members · ")}dev-workstation-01.local"
        val description = Loc.t("运行控制：运行中 · 12 人", "Runtime controls: Running · 12")
        rule.setContent {
            AppAssets.init(LocalContext.current)
            CodeBayTheme(ThemeMode.Dark) {
                Box(Modifier.fillMaxSize().background(LocalPalette.current.bg)) {
                    NavBar(
                        title = title,
                        subtitle = subtitle,
                        onBack = {},
                        onMenu = {},
                        subtitleAccessory = {
                            RuntimeStatusChip(
                                label = Loc.t("运行中 · 12 人", "Running · 12"),
                                dotColor = LocalPalette.current.green,
                                description = description,
                                onClick = { clicks += 1 },
                            )
                        },
                    )
                }
            }
        }
        rule.waitForIdle()
        rule.onNodeWithText(title).assertIsDisplayed()
        rule.onNodeWithText(subtitle).assertIsDisplayed()
        rule.onNodeWithTag("runtime-status")
            .assertIsDisplayed()
            .assertHasClickAction()
            .performClick()
        rule.onNodeWithContentDescription(description).assertIsDisplayed()
        rule.runOnIdle { assertEquals(1, clicks) }

        val density = rule.density.density
        val titleBounds = rule.onNodeWithText(title).fetchSemanticsNode().boundsInRoot
        val chipBounds = rule.onNodeWithTag("runtime-status").fetchSemanticsNode().boundsInRoot
        check(titleBounds.bottom <= chipBounds.top + 1f) {
            "title overlapped status chip: title=$titleBounds chip=$chipBounds"
        }
        check(chipBounds.height <= 38f * density) {
            "status chip too tall: ${chipBounds.height / density}dp"
        }
    }
}
