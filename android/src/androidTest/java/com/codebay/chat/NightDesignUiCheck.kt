package com.codebay.chat

import android.content.Context
import android.graphics.Bitmap
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.*
import androidx.compose.runtime.*
import androidx.compose.ui.Modifier
import androidx.compose.ui.Alignment
import androidx.compose.ui.unit.dp
import androidx.compose.ui.platform.testTag
import androidx.compose.ui.graphics.asAndroidBitmap
import androidx.compose.ui.test.captureToImage
import androidx.compose.ui.test.performTouchInput
import androidx.compose.ui.test.longClick
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.test.assertIsDisplayed
import androidx.compose.ui.test.junit4.createComposeRule
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithContentDescription
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.onNodeWithText
import androidx.test.ext.junit.runners.AndroidJUnit4
import androidx.test.platform.app.InstrumentationRegistry
import com.codebay.chat.core.*
import com.codebay.chat.ui.*
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.File

@RunWith(AndroidJUnit4::class)
class NightDesignUiCheck {
    @get:Rule val rule = createComposeRule()

    @Test fun avatarIdentityFallbacksRespectExplicitPhotos() {
        val photo = java.io.ByteArrayOutputStream().use { out ->
            Bitmap.createBitmap(8, 8, Bitmap.Config.ARGB_8888).also {
                it.eraseColor(android.graphics.Color.CYAN)
                it.compress(Bitmap.CompressFormat.PNG, 100, out)
                it.recycle()
            }
            "photo:" + android.util.Base64.encodeToString(out.toByteArray(), android.util.Base64.NO_WRAP)
        }
        val group = GroupDto(id = "fixture", name = "移动开发")
        val member = MemberView(key = "m", name = "Nova", agent = "codex")
        val currentGroup = mutableStateOf(group)
        val currentMember = mutableStateOf(member)
        rule.setContent {
            AppAssets.init(LocalContext.current)
            val s = ChatUiState(groups = listOf(currentGroup.value), members = mapOf("m" to currentMember.value))
            CodeBayTheme(ThemeMode.Dark) {
                Row {
                    Avatar("group", "fixture", 41.dp, s)
                    Avatar("dm", "m", 41.dp, s)
                    Avatar("self", "self", 41.dp, s)
                }
            }
        }
        val useLabel = AvatarLogic.hash("fixture|移动开发") % 3u == 1u
        rule.onNodeWithTag(if (useLabel) "avatar-group-label" else "avatar-group-icon", true).assertIsDisplayed()
        rule.onNodeWithTag("avatar-agent-codex", true).assertIsDisplayed()
        rule.onNodeWithTag("avatar-portrait-14", true).assertIsDisplayed()
        rule.runOnIdle { currentGroup.value = group.copy(avatar = photo); currentMember.value = member.copy(avatar = "portrait:8") }
        rule.onNodeWithTag("avatar-photo", true).assertIsDisplayed()
        rule.onNodeWithTag("avatar-portrait-8", true).assertIsDisplayed()
        rule.runOnIdle { currentGroup.value = group.copy(avatar = "text:solid:1"); currentMember.value = member.copy(avatar = photo) }
        rule.onNodeWithTag("avatar-group-label", true).assertIsDisplayed()
        rule.onNodeWithTag("avatar-photo", true).assertIsDisplayed()
        rule.runOnIdle { currentMember.value = member.copy(avatar = "photo:QQ==", agent = "unknown") }
        rule.onNodeWithTag("avatar-initial", true).assertIsDisplayed()
    }

    @Test fun renderNightScreensWithFixture() {
        java.util.Locale.setDefault(java.util.Locale.SIMPLIFIED_CHINESE)
        val names = listOf("Nova", "Atlas", "Pico", "Echo", "Milo")
        val roles = listOf("界面设计", "自动化测试", "移动端开发", "需求分析", "文档维护")
        val avatars = listOf("portrait:12", "portrait:14", "", "portrait:3", "portrait:8")
        val people = names.mapIndexed { i, name -> MemberView(key = "g:m$i", group = "g", id = "m$i", name = name, handle = name, agent = "codex", model = roles[i], dmId = "fixture-dm-$i", profile = "p$i", avatar = avatars[i]) }
        val member = people[0]
        val group = GroupDto(id = "g", name = "界面改版小组", memberKeys = people.take(4).map { it.key }, avatar = "text:ring:5")
        val group2 = GroupDto(id = "g2", name = "移动端开发", memberKeys = people.drop(2).map { it.key }, avatar = "group:9")
        val route = Route(group.id, "main")
        val profiles = people.mapIndexed { i, m -> ProfileDto(id = "p$i", name = m.name, agentKind = "codex", role = roles[i], avatar = m.avatar) }
        val profile = profiles.first()
        val detailMembers = people.take(4).mapIndexed { i, m -> MemberDetailDto(id = m.id, groupId = group.id, groupName = group.name, profileId = profiles[i].id, avatar = m.avatar, handle = m.handle, name = m.name, agentKind = m.agent, role = roles[i], model = m.model) }
        val now = java.time.LocalDate.now().atTime(9,41).atZone(java.time.ZoneId.systemDefault()).toInstant().toEpochMilli()
        fun msg(id: Long, sender: Int, text: String, tools: List<ToolDto> = emptyList()) = MessageDto(id = id, senderId = if (sender < 0) "" else people[sender].id, sender = if (sender < 0) "我" else people[sender].name, text = text, kind = if (sender < 0) "user" else "member", createdAt = now + id * 1000, status = "done", tools = tools, toolCount = tools.size)
        val messages = PageState(loaded = true, list = listOf(msg(1,-1,"先把首页的消息列表调得更容易扫读。"),msg(2,0,"@Atlas 请确认紧凑模式下的最小触控范围。"),msg(3,1,"@Nova 头像可以缩小，行高建议保留 64。"),msg(4,0,"新的首页布局已整理好，等你确认间距。"),msg(5,0,"我先检查首页列表的间距和头像圆角。首次检查有 4 项失败。应用补丁后，复测全部通过。",listOf(ToolDto("Read","read","done","ui/Home.kt"), ToolDto("Test","exec","failed","4 项失败"), ToolDto("Search","search","done")))))
        val dmMessages = PageState(loaded = true, list = listOf(msg(11,-1,"帮我优化一下首页列表。"),msg(12,0,"先检查首页布局。"),msg(13,0,"已读取 86 行，定位到列表间距和头像样式。", listOf(ToolDto("Read","read","done","ui/Home.kt"))),msg(14,0,"我建议加大列表间距，统一头像圆角。"),msg(15,0,"首页布局调整",listOf(ToolDto("Edit","edit","running","ui/Home.kt")))))
        val topicMessages = PageState(loaded = true, list = listOf(msg(21,0,"本轮只修改间距和头像圆角。")))
        val previews = listOf("首页布局调整 · 待审批","全部 24 项测试已通过。","新图标已经导出了。","已整理本周的反馈。","文档已同步。")
        val dmConvs = people.mapIndexed { i,m -> Conversation("dm", m.key, title = m.name, preview = previews[i], time = listOf("09:36","09:28","08:31","昨天","昨天")[i], unread = if(i==0) 1 else 0, channelId = m.dmId.orEmpty()) }
        val convs = listOf(Conversation("group", "g", title = group.name, preview = "Nova：验收通过 · 首页布局调整", time = "14:00", channelId = "g"),dmConvs[0],dmConvs[1],Conversation("group", "g2", title = group2.name, preview = "Milo：已补充自动聚焦说明。", time = "09:12", unread = 2, channelId = "g2"),Conversation("topic", "notice", title = "通知权限适配", preview = "Pico：我来调整触发时机。", time="08:52", channelId="g2", groupId="g2", topicRaw="notice"),dmConvs[2],dmConvs[3],dmConvs[4])
        val quotaProviders = listOf(
            QuotaProviderDto("codex","codex","Codex",plan="Pro",status="ok",windows=listOf(QuotaWindowDto("5 小时",42.0,System.currentTimeMillis()/1000+8280),QuotaWindowDto("本周",68.0,System.currentTimeMillis()/1000+259200))),
            QuotaProviderDto("claude","claudeCode","Claude Code",plan="Max",status="ok",windows=listOf(QuotaWindowDto("5 小时",76.0,System.currentTimeMillis()/1000+2880),QuotaWindowDto("本周",58.0,System.currentTimeMillis()/1000+345600),QuotaWindowDto("本周 · Sonnet",19.0,System.currentTimeMillis()/1000+345600),QuotaWindowDto("本周 · Opus",42.0,System.currentTimeMillis()/1000+345600))),
            QuotaProviderDto("agy","antigravity","Antigravity",plan="模型窗口",status="ok",windows=listOf(QuotaWindowDto("窗口",32.0))),
            QuotaProviderDto("other","openCode","OpenCode",status="not_configured"),
        )
        val initial = ChatUiState(lanServices = listOf(LanService("dev-server", "192.0.2.1:8787"), LanService("studio-pc", "192.0.2.2:8787")), screen = Screen.Home, groupId = group.id, inboxLoaded = true,
            computer = "dev-server", selfAvatar = "portrait:14", groups = listOf(group,group2), members = people.associateBy { it.key }, memberList = people,
            topicId = "topic", dmKey = member.key, newTopicGroup = group.id,
            routes = mapOf("group:g" to route, "topic:topic" to Route(group.id, "topic"), "dm:${member.key}" to Route(member.dmId.orEmpty(), "main")),
            pages = mapOf("group:g" to messages, "topic:topic" to topicMessages, "dm:${member.key}" to dmMessages), convs = convs,
            memberMgmt = MemberManagementState(loaded = true, profiles = profiles, members = detailMembers, selectedProfileId = profile.id, editor = MemberDraft.fromMember(detailMembers.first(), Screen.Contacts)),
            workspaceMgmt = WorkspaceManageState(groupForm = GroupFormDraft(editing = true, groupId = group.id, name = group.name, projectKey = "CodeBay-GO", avatar = group.avatar), topicForm = TopicFormDraft(groupId = group.id, topicId = "topic", title = "首页布局调整")),
            topics = mapOf(group.id to listOf(TopicView("topic", "topic", group.id, "首页布局调整")),group2.id to listOf(TopicView("notice","notice",group2.id,"通知权限适配"))),
            runtime = RuntimeUiState(snapshots = mapOf(member.dmId.orEmpty() to RuntimeSnapshotDto(pending = listOf(
                RuntimePendingDto(groupId = member.dmId.orEmpty(), topicId = "main", memberId = member.id, kind = "permission", requestId = 7, title = "首页布局调整", detail = "修改 ui/Home.kt（测试资料）", options = listOf(RuntimePendingOptionDto("allow_once", "允许一次", "allow_once"), RuntimePendingOptionDto("deny", "拒绝", "deny")))
            )))),
            quota = QuotaUiState(hosts=listOf("","dev-server","build-node"),snapshot = QuotaSnapshotDto(hosts=listOf("","dev-server","build-node"),providers=quotaProviders,peakPercent = 76.0, peakKnown = true)),
        )
        val state = mutableStateOf(initial)
        val theme = mutableStateOf(ThemeMode.Dark)
        rule.setContent {
            val context = LocalContext.current
            AppAssets.init(context)
            val vm = remember {
                val sessions = object : SessionStore {
                    override fun save(endpoint: String, token: String, tlsFingerprint: String?) = false
                    override fun load(): SavedSession? = null
                    override fun clear() = Unit
                }
                ChatViewModel(context.getSharedPreferences("night_fixture", Context.MODE_PRIVATE), sessions)
            }
            CodeBayTheme(theme.value) {
                val s = state.value
                Box(Modifier.fillMaxSize(), contentAlignment = Alignment.TopCenter) {
                Column(Modifier.size(390.dp,844.dp).background(LocalPalette.current.bg).testTag("night-fixture-root")) {
                    Box(Modifier.weight(1f)) {
                        when(s.screen) {
                            Screen.Home -> HomeScreen(s, vm)
                            Screen.Contacts -> ContactsScreen(s, vm)
                            Screen.Me -> MeScreen(s, vm)
                            Screen.Group -> GroupScreen(s, vm)
                            Screen.Quota -> QuotaScreen(s, vm)
                            Screen.Pairing -> PairingScreen(vm)
                            Screen.Connect -> ConnectScreen(s, vm)
                            Screen.Failed -> FailedScreen(vm)
                            Screen.Denied -> DeniedScreen(vm)
                            Screen.TopicChat -> TopicChatScreen(s, vm)
                            Screen.DmChat -> DmChatScreen(s, vm)
                            Screen.AppSettings -> AppSettingsScreen(s, vm)
                            Screen.ConnectionSettings -> ConnectionSettingsScreen(s, vm)
                            Screen.AboutUpdate -> AboutUpdateScreen(s, vm)
                            Screen.ProfileDetail -> ProfileDetailScreen(s, vm)
                            Screen.MemberEditor -> MemberEditorScreen(s, vm)
                            Screen.GroupSettings -> GroupSettingsScreen(s, vm)
                            Screen.TopicSettings -> TopicSettingsScreen(s, vm)
                            Screen.NewTopic -> NewTopicScreen(s, vm)
                            Screen.ManualRelay -> ManualRelayScreen(s, vm)
                            Screen.MessageSearch -> MessageSearchScreen(s, vm)
                            else -> Unit
                        }
                        RuntimeOverlayHost(s, vm)
                    }
                    if (s.screen in listOf(Screen.Home, Screen.Contacts, Screen.Me)) TabBar(s, vm)
                }
                }
            }
        }
        rule.onNodeWithTag("night-task-card").assertIsDisplayed()
        rule.onNodeWithTag("conv-group-g").assertIsDisplayed()
        capture("night-home")
        val avatarTopics = listOf(
            "general" to "日常讨论", "investigate" to "接口超时排查", "feature" to "首页布局调整",
            "bug" to "修复消息重复", "general" to "[定时] 每日检查",
        ).mapIndexed { i, (kind, title) -> TopicView("sample-$i", "sample-$i", group.id, title, kind = kind) }
        val pinned = listOf(convs[0], dmConvs[0], convs[3], dmConvs[1]).map { it.copy(pinned = true, hiddenInAll = true) }
        val sample = initial.copy(
            convs = avatarTopics.mapIndexed { i, t -> Conversation("topic", t.id, title = t.title,
                preview = listOf("同步今天的开发进度", "确认超时出现在哪一步", "对齐移动端与桌面端", "复测并记录结果", "查看本次检查结果")[i],
                time = "09:3${5-i}", channelId = group.id, groupId = group.id, topicRaw = t.rawId) } + pinned,
            topics = mapOf(group.id to avatarTopics), runtime = RuntimeUiState(),
        )
        rule.runOnIdle { state.value = sample }
        for (tag in listOf("topic-avatar-channels", "topic-avatar-search", "topic-avatar-sparkles", "topic-avatar-bug",
            "avatar-group-label", "avatar-portrait-12", "avatar-group-icon")) {
            rule.onNodeWithTag(tag, useUnmergedTree = true).assertIsDisplayed()
        }
        capture("avatars-home-dark")
        rule.runOnIdle { theme.value = ThemeMode.Light }
        capture("avatars-home-light")
        rule.runOnIdle { state.value = initial; theme.value = ThemeMode.Dark }
        rule.onNodeWithTag("conv-group-g").performTouchInput { longClick() }
        rule.onNodeWithTag("conv-hide-group-g").assertIsDisplayed()
        InstrumentationRegistry.getInstrumentation().sendKeyDownUpSync(android.view.KeyEvent.KEYCODE_BACK)
        rule.onNodeWithText(Loc.t("查看申请", "Review approvals")).performClick()
        rule.onNodeWithTag("runtime-pending-permission-7").assertIsDisplayed()
        rule.onNodeWithTag("runtime-approve-7-allow_once").assertIsDisplayed()
        capture("night-approvals")
        rule.onNodeWithContentDescription(Loc.t("关闭", "Close")).performClick()
        for (screen in listOf(Screen.Contacts, Screen.Me, Screen.Group, Screen.Quota)) {
            rule.runOnIdle { state.value = initial.copy(screen = screen) }
            rule.waitForIdle()
            capture("night-${screen.name.lowercase()}")
        }
        rule.onNodeWithTag("quota-peak-card").assertIsDisplayed()
        rule.runOnIdle { state.value = initial.copy(screen = Screen.Group) }
        rule.waitForIdle()
        val density = rule.density.density
        val placeholder = rule.onNodeWithTag("composer-placeholder", useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        val addButton = rule.onNodeWithTag("pick-image", useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        val sendButton = rule.onNodeWithTag("send-btn", useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
        check(kotlin.math.abs(placeholder.center.y - addButton.center.y) <= 1.5f * density) { "Placeholder and attachment centers differ: $placeholder vs $addButton" }
        check(kotlin.math.abs(placeholder.center.y - sendButton.center.y) <= 2f * density) { "Placeholder and send centers differ: $placeholder vs $sendButton" }
        check(kotlin.math.abs(placeholder.left - addButton.right) <= 1f * density) { "Unexpected placeholder horizontal gap: $placeholder vs $addButton" }
        rule.runOnIdle { state.value = initial.copy(screen = Screen.Group, drafts = mapOf("group:g" to "正在输入消息")) }
        rule.waitForIdle()
        rule.onNodeWithTag("composer-input").assertIsDisplayed()
        rule.onNodeWithTag("composer-placeholder", useUnmergedTree = true).assertDoesNotExist()
        rule.runOnIdle { state.value = initial.copy(screen = Screen.Group, drafts = mapOf("group:g" to "第一行\n第二行\n第三行")) }
        rule.waitForIdle()
        rule.onNodeWithTag("composer-input").assertIsDisplayed()
        rule.onNodeWithTag("send-btn").assertIsDisplayed()
        rule.runOnIdle { state.value = initial.copy(screen = Screen.Group) }
        rule.waitForIdle()
        rule.onNodeWithTag("message-bubble-2").performTouchInput { longClick() }
        rule.onNodeWithTag("msg-quote-2").assertIsDisplayed()
        rule.onNodeWithTag("night-mention-toggle").performClick()
        rule.onNodeWithTag("mention-Nova").assertIsDisplayed()
        for (screen in listOf(Screen.TopicChat, Screen.DmChat, Screen.AppSettings, Screen.ConnectionSettings, Screen.AboutUpdate, Screen.ProfileDetail, Screen.MemberEditor, Screen.GroupSettings, Screen.TopicSettings, Screen.NewTopic, Screen.ManualRelay, Screen.MessageSearch, Screen.Connect, Screen.Failed, Screen.Denied, Screen.Pairing)) {
            rule.runOnIdle { state.value = initial.copy(screen = screen) }
            rule.waitForIdle()
            capture("night-${screen.name.lowercase()}")
        }
        rule.runOnIdle { state.value = initial.copy(screen = Screen.AppSettings) }
        rule.onNodeWithTag("screen-app-settings").assertIsDisplayed()
        rule.onNodeWithTag("settings-theme").performClick()
        rule.onNodeWithTag("theme-dark").assertIsDisplayed()
        capture("night-theme-settings")
        rule.runOnIdle { state.value = initial.copy(screen = Screen.MemberEditor) }
        rule.onNodeWithTag("member-editor-name").assertIsDisplayed()
        rule.onNodeWithTag("member-editor-role").assertIsDisplayed()
        rule.onNodeWithTag("member-editor-save").assertIsDisplayed()
        fun assertMemberLinkMargins() {
            val save = rule.onNodeWithTag("member-editor-save", useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
            val link = rule.onNodeWithTag("member-links-manage", useUnmergedTree = true).fetchSemanticsNode().boundsInRoot
            check(kotlin.math.abs(save.left - link.left) <= 1f && kotlin.math.abs(save.right - link.right) <= 1f) {
                "Member link card must align with form action: $link vs $save"
            }
        }
        assertMemberLinkMargins()
        rule.runOnIdle { state.value = initial.copy(screen = Screen.MemberEditor, memberMgmt = initial.memberMgmt.copy(editor = initial.memberMgmt.editor?.copy(tab = MemberEditorTab.Identity))) }
        rule.waitForIdle(); assertMemberLinkMargins(); capture("night-member-identity")
        rule.runOnIdle { state.value = initial.copy(screen = Screen.MemberEditor, memberMgmt = initial.memberMgmt.copy(editor = initial.memberMgmt.editor?.copy(tab = MemberEditorTab.Duties))) }
        rule.waitForIdle(); assertMemberLinkMargins(); capture("night-member-duties")
        rule.runOnIdle { state.value = initial.copy(screen = Screen.Group, runtime = initial.runtime.copy(sheet = RuntimeSheet.Actions, sheetGroupId = group.id, sheetTopicId = "main")) }
        rule.onNodeWithTag("screen-runtime-actions").assertIsDisplayed()
        rule.onNodeWithTag("runtime-pause").assertIsDisplayed()
        capture("night-runtime-control")
        rule.runOnIdle { state.value = initial.copy(screen = Screen.Group, groupTab = GroupTab.Topics) }
        rule.waitForIdle()
        capture("night-topics")
        rule.runOnIdle { state.value = initial; theme.value = ThemeMode.Light }
        rule.waitForIdle()
        capture("night-home-light")
    }

    private fun capture(name: String) {
        if (InstrumentationRegistry.getArguments().getString("screenshots") != "1") return
        val instrumentation = InstrumentationRegistry.getInstrumentation()
        val bitmap = rule.onNodeWithTag("night-fixture-root").captureToImage().asAndroidBitmap()
        val dir = File(instrumentation.targetContext.getExternalFilesDir(null), "shots").apply { mkdirs() }
        File(dir, "$name.png").outputStream().use { bitmap.compress(Bitmap.CompressFormat.PNG, 100, it) }
        bitmap.recycle()
    }
}
