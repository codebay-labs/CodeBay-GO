package com.codebay.chat

import android.content.Context
import androidx.compose.ui.test.assertCountEquals
import androidx.compose.ui.test.junit4.createAndroidComposeRule
import androidx.compose.ui.test.onAllNodesWithTag
import androidx.compose.ui.test.onAllNodesWithText
import androidx.compose.ui.test.onNodeWithTag
import androidx.compose.ui.test.onNodeWithText
import androidx.compose.ui.test.performClick
import androidx.compose.ui.test.performScrollTo
import androidx.compose.ui.test.performTextInput
import androidx.lifecycle.ViewModelProvider
import androidx.test.ext.junit.runners.AndroidJUnit4
import com.codebay.chat.core.ChatViewModel
import com.codebay.chat.core.DraftImage
import com.codebay.chat.core.Loc
import com.codebay.chat.core.Overlay
import com.codebay.chat.core.Screen
import com.codebay.chat.core.ThemeMode
import com.codebay.chat.ui.decodeQr
import com.google.zxing.BarcodeFormat
import com.google.zxing.qrcode.QRCodeWriter
import org.junit.Assert.assertEquals
import org.junit.Assert.assertThrows
import org.junit.Before
import org.junit.BeforeClass
import org.junit.Rule
import org.junit.Test
import org.junit.runner.RunWith
import java.io.ByteArrayOutputStream
import java.io.InputStream
import java.net.HttpURLConnection
import java.net.Proxy
import java.net.URL
import java.net.URLStreamHandler
import java.util.Base64
import java.util.concurrent.atomic.AtomicBoolean

private object FakeServer {
    const val CODE = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
    const val TOKEN = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
    const val QR = """{"type":"codebay.chat.pair","v":1,"endpoint":"100.64.0.1:8787","code":"$CODE"}"""

    @Volatile var status = 200
    @Volatile var sent = ""
    @Volatile var sentImages = 0
    @Volatile var sentReplyTo = 0L

    private val modelJson = com.codebay.chat.core.Json.stringify("[\"deepseek-official\",\"deepseek-v4.1-flash\"]")
    private val group = """{"id":"g","name":"Team","avatar":"group:9","members":[{"id":"m","profile_id":"agent1","name":"Dev","avatar":"portrait:12","handle":"dev"},{"id":"m2","profile_id":"agent2","name":"Mac1","avatar":"portrait:14","handle":"local-02","model":$modelJson}]}"""
    private val second = """{"id":"g2","name":"Review","members":[{"id":"r1","profile_id":"agent1","name":"Dev","handle":"review"}]}"""
    private val dm = """{"id":"d","kind":"dm","members":[{"id":"p","profile_id":"agent1","name":"Dev","avatar":"portrait:12","handle":"dev"}]}"""
    private val toolsJson = """[{"name":"bash","kind":"execute","status":"completed","command":"cd /tmp && ls -la","output":"file-a\nfile-b","started_ms":1000,"ended_ms":2500,"phase_idx":1,"phase":"检查文件"}]"""

    fun reset() {
        status = 200
        sent = ""
        sentImages = 0
        sentReplyTo = 0L
    }

    private class Fixture(url: URL) : HttpURLConnection(url) {
        val body = ByteArrayOutputStream()
        override fun usingProxy() = false
        override fun disconnect() {}
        override fun connect() {}
        override fun getResponseCode() = status
        override fun getHeaderField(name: String) = if (name == "Cache-Control") "no-store" else null
        override fun getOutputStream() = body
        override fun getInputStream(): InputStream {
            val op = url.path.removePrefix("/v1/")
            check(url.host == "100.64.0.1" && url.port == 8787)
            check(getRequestProperty("Authorization") == "Bearer " + if (op == "pair") CODE else TOKEN)
            val payload = body.toString("UTF-8")
            val result = when (op) {
                "pair" -> {
                    check(payload == "{}" && requestMethod == "POST")
                    """{"token":"$TOKEN"}"""
                }
                "unpair" -> {
                    check(payload == "{}" && requestMethod == "POST")
                    """{"ok":true}"""
                }
                "inbox" -> """{"self_avatar":"portrait:14","groups":[$group,$second],"topics":{"g":[{"id":"a","kind":"feature","is_main":true},{"id":"t0","title":"Feature topic","kind":"feature","status":"open"}]},"previews":{"a":{"id":1,"text":"hello","created_at":1700000000000}}}"""
                "messages" -> if (requestMethod == "POST") {
                    val json = com.codebay.chat.core.Json.parse(payload) as com.codebay.chat.core.JValue.Obj
                    sent = json.string("text")
                    sentImages = (json.get("images") as? com.codebay.chat.core.JValue.Arr)?.items?.size ?: 0
                    sentReplyTo = json.optLong("reply_to", 0L)
                    """{"ok":true}"""
                } else if (url.query.contains("part=next")) {
                    """{"id":3,"text":"body"}"""
                } else if (url.query.contains("before=3")) {
                    """{"has_more":true,"messages":[{"id":2,"kind":"user","text":"batch","trigger_id":3,"created_at":1700000000000}]}"""
                } else if (url.query.contains("before=2")) {
                    """{"messages":[{"id":1,"kind":"member","sender":"Mac1","sender_id":"m2","text":"older","work_action":"member_assign","dispatch_mode":"assign_review","mentions":["dev"],"created_at":1699999990000}]}"""
                } else {
                    """{"split":true,"has_more":true,"next_part":"next","messages":[{"id":3,"kind":"member","sender":"Other","sender_id":"m","text":"<img src=x>","tools":$toolsJson,"duration_ms":1500,"mentions":["dev"],"context":{"used":1200,"size":4000},"created_at":1700000000000}]}"""
                }
                "topics" -> if (requestMethod == "POST") {
                    val json = com.codebay.chat.core.Json.parse(payload) as com.codebay.chat.core.JValue.Obj
                    check(json.string("title") == "Test")
                    """{"id":"t","title":"Test","kind":"general","status":"open"}"""
                } else """{"topics":[{"id":"b","is_main":true},{"id":"t0","title":"Feature topic","kind":"feature","status":"open"}]}"""
                "groups" -> """{"groups":[$group,$dm]}"""
                "dm" -> {
                    val json = com.codebay.chat.core.Json.parse(payload) as com.codebay.chat.core.JValue.Obj
                    check(json.string("member_id") == "m")
                    """{"id":"d"}"""
                }
                else -> error("unexpected endpoint")
            }
            return result.byteInputStream()
        }
    }

    fun connection(url: URL): HttpURLConnection = Fixture(url)
}

@RunWith(AndroidJUnit4::class)
class ChatCheck {
    @get:Rule
    val rule = createAndroidComposeRule<MainActivity>()

    private val vm: ChatViewModel
        get() = ViewModelProvider(rule.activity)[ChatViewModel::class.java]

    companion object {
        private val installed = AtomicBoolean(false)

        @JvmStatic
        @BeforeClass
        fun installTransport() {
            if (!installed.compareAndSet(false, true)) return
            URL.setURLStreamHandlerFactory { protocol ->
                if (protocol != "http") null else object : URLStreamHandler() {
                    override fun openConnection(url: URL) = FakeServer.connection(url)
                    override fun openConnection(url: URL, proxy: Proxy) = FakeServer.connection(url)
                }
            }
        }
    }

    @Before
    fun setUp() {
        FakeServer.reset()
        rule.runOnIdle {
            KeystoreSessionStore(rule.activity.applicationContext).clear()
            vm.openConnect()
        }
        rule.waitForIdle()
    }

    private fun waitTag(tag: String) {
        try {
            rule.waitUntil(8000) {
                rule.onAllNodesWithTag(tag).fetchSemanticsNodes().isNotEmpty()
            }
        } catch (failure: Throwable) {
            val s = vm.state
            throw AssertionError(
                "waiting $tag; screen=${s.screen} active=${s.active} variant=${s.variant} toast=${s.toast}",
                failure,
            )
        }
    }

    private fun waitText(text: String) {
        try {
            rule.waitUntil(8000) {
                rule.onAllNodesWithText(text, substring = true).fetchSemanticsNodes().isNotEmpty()
            }
        } catch (failure: Throwable) {
            val s = vm.state
            throw AssertionError(
                "waiting text=$text; screen=${s.screen} active=${s.active} variant=${s.variant} " +
                    "drafts=${s.drafts} failedKey=${s.failedKey} sending=${s.sending} toast=${s.toast}",
                failure,
            )
        }
    }

    @Test
    fun exercise() {
        val qr = FakeServer.QR
        for (invalid in listOf(
            qr.replace("100.64", "127.0"),
            qr.replace("1,", "1,\"v\":1,"),
            qr.replace(FakeServer.CODE, "x"),
        )) {
            assertThrows(IllegalArgumentException::class.java) { Bridge.parseInvite(invalid) }
        }
        val matrix = QRCodeWriter().encode(qr, BarcodeFormat.QR_CODE, 480, 480)
        val frame = ByteArray(512 * 480) { i ->
            if (i % 512 < 480 && matrix[i % 512, i / 512]) 0 else -1
        }
        assertEquals(qr, decodeQr(frame, 512, 480, 480))

        waitTag("screen-connect")
        rule.runOnIdle {
            vm.openScan()
            vm.submitQr(qr)
        }
        waitTag("screen-home")
        waitText("hello")
        val store = KeystoreSessionStore(rule.activity.applicationContext)
        val saved = store.load()
        check(saved?.endpoint == "100.64.0.1:8787" && saved.token == FakeServer.TOKEN)
        val encrypted = rule.activity.getSharedPreferences("session", Context.MODE_PRIVATE)
            .getString("session_v1", null)
        check(encrypted != null && FakeServer.TOKEN !in encrypted && "100.64.0.1" !in encrypted)

        rule.onNodeWithTag("tab-me").performClick()
        waitTag("screen-me")
        waitText("100.64.0.1:8787")
        for (mode in listOf(ThemeMode.Dark, ThemeMode.Light, ThemeMode.System)) {
            rule.onNodeWithTag("theme-${mode.key}").performClick()
            rule.waitForIdle()
            assertEquals(mode, vm.state.themeMode)
        }
        rule.onNodeWithText(Loc.t("重新配对", "Pair again")).performScrollTo().performClick()
        waitText(Loc.t("更换配对电脑？", "Change computer?"))
        rule.onNodeWithTag("dialog-cancel").performClick()
        rule.waitForIdle()
        assertEquals(Overlay.None, vm.state.overlay)

        rule.onNodeWithTag("tab-messages").performClick()
        waitTag("screen-home")
        rule.onNodeWithTag("conv-group-g").performClick()
        waitTag("screen-group")
        waitText("batch")
        waitText("<img src=x>body")
        waitText(Loc.t("上下文 ", "Context ") + "30%")
        waitTag("mention-dev")
        waitTag("mention-local-02")
        waitText("@Mac1")
        rule.onNodeWithTag("tool-toggle").performClick()
        waitTag("tool-box")
        waitText("检查文件")
        waitText("1.5s")
        rule.onNodeWithTag("tool-item-toggle-3-0").performClick()
        waitTag("tool-output")
        waitText("file-b")
        rule.onNodeWithTag("load-older").performClick()
        waitText("older")
        waitText(Loc.t("派单 · 回复后自动验收", "Assignment · Review on reply"))
        waitTag("self-avatar")
        waitText(Loc.t("引用 Dev · #3", "Quoting Dev · #3"))
        rule.onNodeWithTag("mention-dev").performClick()
        rule.waitForIdle()
        rule.onNodeWithTag("msg-quote-3").performClick()
        waitTag("quote-bar")
        rule.runOnIdle {
            vm.addDraftImage(DraftImage("image", "image/png", Base64.getEncoder().encodeToString(byteArrayOf(1, 2, 3))))
        }
        waitTag("draft-image-0")
        rule.onNodeWithTag("send-btn").performClick()
        rule.waitUntil(5000) {
            FakeServer.sent == "@Dev" && FakeServer.sentImages == 1 && FakeServer.sentReplyTo == 3L
        }
        rule.waitForIdle()
        check(!vm.state.quotes.containsKey("group:g"))
        check(vm.state.draftImages["group:g"].orEmpty().isEmpty())

        rule.onNodeWithText(Loc.t("话题", "Topic")).performClick()
        waitText(Loc.t("新建话题", "New topic"))
        rule.onNodeWithText(Loc.t("新建话题", "New topic")).performClick()
        waitTag("screen-new-topic")
        rule.onNodeWithTag("topic-input").performTextInput("Test")
        rule.onNodeWithText(Loc.t("创建", "Create")).performClick()
        waitTag("screen-topic-chat")
        waitText("Test")

        rule.runOnIdle { vm.openHome() }
        waitTag("screen-home")
        rule.waitUntil(8000) {
            rule.onAllNodesWithTag("topic-avatar-sparkles", useUnmergedTree = true).fetchSemanticsNodes().isNotEmpty()
        }
        check(vm.state.topics.getValue("g").any { it.title == "Feature topic" && it.kind == "feature" })
        rule.onNodeWithTag("tab-contacts").performClick()
        waitTag("screen-contacts")
        waitText("Mac1")
        waitText("deepseek-official / deepseek-v4.1-flash")
        rule.onNodeWithText("Dev").performClick()
        waitTag("screen-dm-chat")
        FakeServer.status = 503
        rule.onNodeWithTag("composer-input").performTextInput("draft")
        rule.onNodeWithTag("send-btn").performClick()
        waitText(Loc.t("发送失败，草稿已保留", "Send failed. Draft saved."))
        check(vm.state.drafts.values.any { it == "draft" })
        FakeServer.status = 200
        rule.runOnIdle { vm.openHome() }
        waitTag("screen-home")
        rule.onNodeWithTag("tab-me").performClick()
        waitTag("screen-me")
        rule.onNodeWithText(Loc.t("取消配对", "Unpair")).performScrollTo().performClick()
        waitText(Loc.t("取消配对？", "Unpair this phone?"))
        FakeServer.status = 503
        rule.onNodeWithTag("confirm-unpair").performClick()
        waitText(Loc.t("电脑未确认解除", "The computer did not confirm"))
        waitTag("forget-local")
        FakeServer.status = 200
        rule.onNodeWithTag("confirm-unpair").performClick()
        waitTag("screen-connect")
        check(!vm.state.pairedBefore)
        check(store.load() == null)

        FakeServer.reset()
        rule.runOnIdle {
            vm.openScan()
            vm.submitQr(qr)
        }
        waitTag("screen-home")
        waitText("hello")
        rule.onNodeWithTag("conv-group-g").performClick()
        waitTag("screen-group")
        waitText("batch")
        FakeServer.status = 401
        rule.runOnIdle { vm.loadMessages(false, true) }
        waitText(Loc.t("会话已失效，需要重新扫码配对", "Session expired. Pair again."))
        rule.onNodeWithText(Loc.t("重新配对", "Pair again")).performClick()
        waitTag("screen-connect")
        rule.onAllNodesWithTag("screen-connect").assertCountEquals(1)
        check(store.load() == null)

        FakeServer.reset()
        rule.activity.getSharedPreferences("session", Context.MODE_PRIVATE)
            .edit().putString("session_v1", "corrupt").commit()
        check(store.load() == null)
        check(store.save("100.64.0.1:8787", FakeServer.TOKEN))
        val prefs = rule.activity.getSharedPreferences("appearance", Context.MODE_PRIVATE)
        var restored: ChatViewModel? = null
        rule.runOnIdle {
            restored = ChatViewModel(prefs, store)
        }
        rule.waitUntil(8000) {
            val model = restored
            model != null && model.state.screen == Screen.Home && model.state.active &&
                model.state.computer == "100.64.0.1:8787" && model.state.groups.isNotEmpty()
        }
        store.clear()
        check(store.load() == null)
    }
}
